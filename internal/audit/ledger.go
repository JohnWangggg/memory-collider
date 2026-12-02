package audit

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// LedgerPath is the audit verdict ledger. Unlike the report, which answers one
// week's question, the ledger is the memory that lets several independent audits
// corroborate each other.
func LedgerPath(home string) string {
	return filepath.Join(home, "state", "audit_verdicts.jsonl")
}

// LedgerRow is one rule's aggregate verdict in one audit run. The run id is the
// batch boundary: five threads in one run are five observations of one week, not
// five independent weeks.
type LedgerRow struct {
	TS       string `json:"ts"`
	Run      string `json:"run"`
	Skill    string `json:"skill"`
	Section  string `json:"section"`
	RuleHash string `json:"rule_hash"`
	RuleText string `json:"rule_text"`
	Verdict  string `json:"verdict"`
	Threads  int    `json:"threads"`
	// ThreadEnd is the latest timestamp among the threads behind this verdict.
	// Consumers deciding a trial rule's fate use it to discount behavior that
	// predates the rule's adoption: that behavior is baseline, not evidence.
	ThreadEnd string `json:"thread_end,omitempty"`
	// Judge is the gateway that produced this verdict, when the run recorded it.
	Judge string `json:"judge,omitempty"`
	// ViolatedEnd is the latest timestamp among the threads the violation was
	// seen in — the only timestamp admissible for rollback decisions.
	ViolatedEnd string `json:"violated_end,omitempty"`
	// Source is the file the rule was extracted from, when the extraction
	// recorded it — the join key back to the shadow version history.
	Source string `json:"source,omitempty"`
}

// NormalizeRuleText is the identity function for a rule as evidence cares about
// it: whitespace is typography, while any real edit makes a new rule. The hash
// deliberately does not semantic-match, because "almost the same rule" is a
// judgement a string function must not make.
func NormalizeRuleText(text string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
}

// RuleHash is the first 16 hex digits of the normalized text's SHA-1. Editing a
// rule breaks the chain on purpose: the edited rule has never been exercised,
// however small the edit looks to a human.
func RuleHash(text string) string {
	sum := sha1.Sum([]byte(NormalizeRuleText(text)))
	return hex.EncodeToString(sum[:])[:16]
}

// LedgerRows renders one run into ledger rows. Every rule is recorded, including
// compliant and violated verdicts: those rows are what later disqualify a rule
// from the dead-weight set, because a rule that was exercised even once is not
// unobserved noise.
func LedgerRows(report Report, now time.Time) []LedgerRow {
	ts := now.UTC().Truncate(time.Second).Format(time.RFC3339)
	rows := make([]LedgerRow, 0, len(report.Rules))
	for _, rule := range report.Rules {
		rows = append(rows, LedgerRow{
			TS:          ts,
			Run:         ts,
			Skill:       rule.Skill,
			Section:     rule.Section,
			RuleHash:    RuleHash(rule.Text),
			RuleText:    rule.Text,
			Verdict:     rule.Verdict,
			Threads:     report.Threads,
			ThreadEnd:   rule.ThreadEnd,
			Judge:       report.Judge,
			ViolatedEnd: rule.ViolatedEnd,
			Source:      rule.Source,
		})
	}
	return rows
}

// AppendLedger appends one audit run to the verdict ledger. Losing these rows
// silently would make the next run look like the first observation again, so a
// write failure is an error rather than a warning hidden under the report.
func AppendLedger(home string, report Report, now time.Time) error {
	rows := LedgerRows(report, now)
	if len(rows) == 0 {
		return nil
	}
	path := LedgerPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open audit verdict ledger: %w", err)
	}
	defer file.Close()
	for _, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := file.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("write audit verdict ledger: %w", err)
		}
	}
	return nil
}

// LoadLedger reads the verdict ledger. A missing ledger is the normal first-run
// case; a corrupt line is an error because treating it as empty would manufacture
// a shorter observation history than the user actually paid for.
func LoadLedger(home string) ([]LedgerRow, error) {
	path := LedgerPath(home)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open audit verdict ledger: %w", err)
	}
	defer file.Close()

	var rows []LedgerRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	line := 0
	for scanner.Scan() {
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var row LedgerRow
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read audit verdict ledger: %w", err)
	}
	return rows, nil
}

// NoiseRule is a rule whose only repeated audit outcome is absence: independent
// runs had the chance to exercise it and none did.
type NoiseRule struct {
	RuleText string
	RuleHash string
	Runs     int
	First    time.Time
	Last     time.Time
}

// UnobservedNoise returns the dead-weight candidates for each skill. A rule
// qualifies only when at least minRuns distinct audit runs called it unobserved,
// the first and last observations span at least minSpanDays, and no run ever
// called it compliant or violated. One exercise ends the question: whatever else
// the rule is, it is not dead weight. Unverified rows neither qualify nor
// disqualify it — they are information about the judge, not about the rule.
func UnobservedNoise(rows []LedgerRow, minRuns int, minSpanDays int) map[string][]NoiseRule {
	type aggregate struct {
		text      string
		hash      string
		runs      map[string]time.Time
		exercised bool
	}
	byRule := map[string]*aggregate{}
	skills := map[string]string{}
	for _, row := range rows {
		skill := strings.TrimSpace(row.Skill)
		hash := strings.TrimSpace(row.RuleHash)
		if skill == "" {
			continue
		}
		if hash == "" {
			hash = RuleHash(row.RuleText)
		}
		key := skill + "\x00" + hash
		agg, ok := byRule[key]
		if !ok {
			agg = &aggregate{text: row.RuleText, hash: hash, runs: map[string]time.Time{}}
			byRule[key] = agg
			skills[key] = skill
		}
		switch row.Verdict {
		case Compliant, Violated:
			agg.exercised = true
		case Unobserved:
			at, err := time.Parse(time.RFC3339, row.TS)
			if err != nil {
				continue
			}
			run := strings.TrimSpace(row.Run)
			if run == "" {
				run = row.TS
			}
			if prior, seen := agg.runs[run]; !seen || at.Before(prior) {
				agg.runs[run] = at
			}
		}
	}

	out := map[string][]NoiseRule{}
	for key, agg := range byRule {
		if agg.exercised || len(agg.runs) < minRuns {
			continue
		}
		var first, last time.Time
		for _, at := range agg.runs {
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if last.IsZero() || at.After(last) {
				last = at
			}
		}
		if last.Sub(first) < time.Duration(minSpanDays)*24*time.Hour {
			continue
		}
		skill := skills[key]
		out[skill] = append(out[skill], NoiseRule{
			RuleText: agg.text,
			RuleHash: agg.hash,
			Runs:     len(agg.runs),
			First:    first,
			Last:     last,
		})
	}
	for skill := range out {
		sort.Slice(out[skill], func(i, j int) bool {
			if out[skill][i].RuleText != out[skill][j].RuleText {
				return out[skill][i].RuleText < out[skill][j].RuleText
			}
			return out[skill][i].RuleHash < out[skill][j].RuleHash
		})
	}
	return out
}

// NoiseByLowerSkill rekeys noise for the collision pipeline, whose lookups are
// lowercase skill names. Keeping the rekeying explicit preserves the ledger's
// original skill casing in the audit package.
func NoiseByLowerSkill(noise map[string][]NoiseRule) map[string][]NoiseRule {
	if len(noise) == 0 {
		return nil
	}
	out := make(map[string][]NoiseRule, len(noise))
	for skill, rules := range noise {
		out[strings.ToLower(strings.TrimSpace(skill))] = rules
	}
	return out
}

// ViolationsPath is the per-verdict detail log for violated rulings. The
// aggregate ledger answers "which rules are broken"; this log answers the
// reviewer's next question — "is each broken verdict actually right" — which
// only the verbatim quote, the thread it came from, and the judge's note can
// settle. It is append-only for the same reason the ledger is: a violation
// once recorded is evidence, and evidence does not get edited.
func ViolationsPath(home string) string {
	return filepath.Join(home, "state", "audit_violations.jsonl")
}

// ViolationRow is one violated verdict in one thread: the detail the aggregate
// ledger row cannot carry. RuleText is a hundred-rune summary, not the full
// rule, because the row's job is to point the reviewer at the evidence — the
// full rule is one hash lookup away in the ledger.
type ViolationRow struct {
	TS       string `json:"ts"`
	Run      string `json:"run"`
	Skill    string `json:"skill"`
	RuleHash string `json:"rule_hash"`
	RuleText string `json:"rule_text"`
	ThreadID string `json:"thread_id"`
	SpaceID  string `json:"space_id,omitempty"`
	Quote    string `json:"verbatim_quote,omitempty"`
	Note     string `json:"note,omitempty"`
}

// ViolationRows renders the violated verdicts of one run into detail rows.
// Only violated verdicts qualify: compliant is a rule working, unobserved is
// absence, unverified is the judge failing to prove itself — none of those
// needs a human rechecking the judgement the way a violation does.
func ViolationRows(rules []Rule, verdicts []Verdict, now time.Time) []ViolationRow {
	ts := now.UTC().Truncate(time.Second).Format(time.RFC3339)
	var rows []ViolationRow
	for _, verdict := range verdicts {
		if verdict.Verdict != Violated {
			continue
		}
		if verdict.RuleIndex < 0 || verdict.RuleIndex >= len(rules) {
			continue
		}
		rule := rules[verdict.RuleIndex]
		rows = append(rows, ViolationRow{
			TS:       ts,
			Run:      ts,
			Skill:    rule.Skill,
			RuleHash: RuleHash(rule.Text),
			RuleText: truncateRunes(rule.Text, 100),
			ThreadID: verdict.ThreadID,
			SpaceID:  verdict.SpaceID,
			Quote:    verdict.Quote,
			Note:     verdict.Note,
		})
	}
	return rows
}

// AppendViolations appends one run's violated verdict details to the violation
// log, alongside the aggregate ledger write. A run with no violations writes
// nothing: an empty log is the honest record of a clean week.
func AppendViolations(home string, rules []Rule, verdicts []Verdict, now time.Time) error {
	rows := ViolationRows(rules, verdicts, now)
	if len(rows) == 0 {
		return nil
	}
	path := ViolationsPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open audit violation log: %w", err)
	}
	defer file.Close()
	for _, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := file.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("write audit violation log: %w", err)
		}
	}
	return nil
}

// LoadViolations reads the per-verdict violation detail log. As with the
// aggregate ledger, absence is the normal first-run case while corruption fails
// closed: collision feedback consumes this file as evidence, and guessing at a
// truncated evidence log is how a rewrite proposal loses its provenance.
func LoadViolations(home string) ([]ViolationRow, error) {
	path := ViolationsPath(home)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open audit violation log: %w", err)
	}
	defer file.Close()

	var rows []ViolationRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	line := 0
	for scanner.Scan() {
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var row ViolationRow
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read audit violation log: %w", err)
	}
	return rows, nil
}

// ResolveViolationRuleTexts restores the full rule text behind each violation
// row from the aggregate ledger. ViolationRow deliberately stores only a short
// summary, but rewrite feedback needs to know whether the exact rule is still
// present; the hash join is safe because RuleHash is defined over the normalized
// full text, so two different rules cannot share the same key by accident.
func ResolveViolationRuleTexts(rows []ViolationRow, ledger []LedgerRow) []ViolationRow {
	if len(rows) == 0 || len(ledger) == 0 {
		return rows
	}
	full := make(map[string]string, len(ledger))
	for _, row := range ledger {
		key := row.Skill + "\x00" + row.RuleHash
		if row.RuleText != "" {
			full[key] = row.RuleText
		}
	}
	out := make([]ViolationRow, len(rows))
	copy(out, rows)
	for index := range out {
		key := out[index].Skill + "\x00" + out[index].RuleHash
		if text := full[key]; text != "" {
			out[index].RuleText = text
		}
	}
	return out
}
