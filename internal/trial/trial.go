// Package trial implements the probation lifecycle for rule candidates. The
// design premise: asking a human to predict whether a rule will help is an
// abdication — nobody can answer that in advance. The answerable question is
// whether a rule is safe to try. Additive constraints (verify before acting,
// avoid a pattern, format requirements) degrade gracefully into friction at
// worst, so they earn adoption through evidence: they enter a skill's trial
// section, the ordinary audit pipeline measures them like every other bullet,
// and the verdict ledger decides promotion or rollback. Autonomy-granting
// rules (removing human checkpoints, authorizing irreversible side effects)
// never auto-adopt: delegating authority is a human decision, forever.
package trial

import (
	"bufio"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed prompts/classify.md
var classifyPrompt string

//go:embed prompts/distill.md
var distillPrompt string

// DistillPrompt is exported for the tests that pin the prompt's contract.
func DistillPrompt() string { return distillPrompt }

// ClassifyPrompt is exported for the tests that pin the prompt's contract.
func ClassifyPrompt() string { return classifyPrompt }

// Kind answers "is this a rule at all". Most memories are facts, sentiments,
// or one-time instructions — in the validation corpus 70% were not rules, so
// a pipeline without this filter floods the rulebase with noise.
const (
	KindRule    = "rule"
	KindNotRule = "not_rule"
)

// Risk answers "what does a wrong adoption cost" — the asymmetry at the heart
// of the design. Additive rules fail safe; autonomy rules fail dangerous.
const (
	RiskAdditive = "additive"
	RiskAutonomy = "autonomy"
)

// Classification is the risk verdict for one candidate.
type Classification struct {
	Kind   string `json:"kind"`
	Risk   string `json:"risk,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Candidate is one rule candidate with its provenance.
type Candidate struct {
	Text   string `json:"text"`
	Source string `json:"source,omitempty"`
}

// Hash mirrors the audit ledger's rule identity, so trial rows join against
// verdict rows without a translation layer.
func Hash(text string) string {
	norm := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	sum := sha1.Sum([]byte(norm))
	return hex.EncodeToString(sum[:])[:16]
}

// LedgerPath is the trial lifecycle ledger.
func LedgerPath(home string) string {
	return filepath.Join(home, "state", "trials.jsonl")
}

// Actions in the trial lifecycle.
const (
	Proposed   = "proposed"
	Added      = "added"
	Promoted   = "promoted"
	RolledBack = "rolled_back"
	Rejected   = "rejected"
	// Distilled closes a verbose proposal whose adoption happened in distilled
	// form. The measurement identity is the distilled text's hash — that is
	// what audit extraction sees in the file — so the proposal itself needs a
	// terminal state that is not "added": treating it as a trial rule would
	// measure a hash no file bullet ever carries and eventually fabricate a
	// spurious rollback. Terminal, never auto-resolved.
	Distilled = "distilled"
)

// Row is one lifecycle event. The ledger is append-only: the current state of
// a rule is the latest row for its hash, because rewriting history would let a
// rolled-back rule silently return.
type Row struct {
	TS       string `json:"ts"`
	Action   string `json:"action"`
	RuleHash string `json:"rule_hash"`
	RuleText string `json:"rule_text"`
	Skill    string `json:"skill,omitempty"`
	Risk     string `json:"risk,omitempty"`
	Source   string `json:"source,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Append writes rows atomically enough for a single-user CLI: O_APPEND writes
// are atomic below PIPE_BUF on POSIX, and rows stay small.
func Append(home string, rows ...Row) error {
	if len(rows) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(LedgerPath(home)), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(LedgerPath(home), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	now := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	enc := json.NewEncoder(f)
	for _, row := range rows {
		if row.TS == "" {
			row.TS = now
		}
		if row.RuleHash == "" {
			row.RuleHash = Hash(row.RuleText)
		}
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	return nil
}

// ReadLedger loads every row. A corrupt line fails closed for the same reason
// the audit ledger does: silent gaps fabricate clean histories.
func ReadLedger(home string) ([]Row, error) {
	f, err := os.Open(LedgerPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []Row
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var row Row
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("trials ledger line %d: %w", line, err)
		}
		rows = append(rows, row)
	}
	return rows, scanner.Err()
}

// State collapses the ledger to each rule's latest row.
func State(rows []Row) map[string]Row {
	out := make(map[string]Row)
	for _, row := range rows {
		out[row.RuleHash] = row
	}
	return out
}

// Trial section markers inside a skill body. Rules between them are probation:
// the audit pipeline measures them like every other bullet, and `trial
// status` reads that same verdict ledger — probation needs no measurement
// machinery of its own.
const (
	StartMarker = "<!-- collider-trial:start -->"
	EndMarker   = "<!-- collider-trial:end -->"
	Header      = "## Trial Rules (probation — evidence decides, not prediction)"
)

// AddToBody returns the skill body with the rule inside the trial section,
// creating the section at the end when missing.
func AddToBody(body, ruleText string) (string, error) {
	bullet := "- " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ruleText), "- "))
	if strings.Contains(body, bullet) {
		return "", fmt.Errorf("rule already present in skill body")
	}
	if strings.Contains(body, StartMarker) {
		if !strings.Contains(body, EndMarker) {
			return "", fmt.Errorf("trial section corrupt: start marker without end marker")
		}
		return strings.Replace(body, EndMarker, bullet+"\n"+EndMarker, 1), nil
	}
	sep := "\n"
	if !strings.HasSuffix(body, "\n") {
		sep = "\n\n"
	} else if !strings.HasSuffix(body, "\n\n") {
		sep = "\n"
	}
	return body + sep + Header + "\n" + StartMarker + "\n" + bullet + "\n" + EndMarker + "\n", nil
}

// RemoveFromBody excises one trial bullet. Promote re-adds the text outside
// the section; rollback simply drops it.
func RemoveFromBody(body, ruleText string) (string, error) {
	bullet := "- " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ruleText), "- "))
	start := strings.Index(body, StartMarker)
	end := strings.Index(body, EndMarker)
	if start < 0 || end < 0 || end < start {
		return "", fmt.Errorf("trial section missing or corrupt")
	}
	section := body[start:end]
	idx := strings.Index(section, bullet)
	if idx < 0 {
		return "", fmt.Errorf("rule not found in trial section")
	}
	lineEnd := strings.Index(section[idx:], "\n")
	if lineEnd < 0 {
		lineEnd = len(section) - idx
	}
	newSection := section[:idx] + section[idx+lineEnd+1:]
	out := body[:start] + newSection + body[end:]
	// Collapse an emptied section entirely, header included.
	if strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(newSection, "\n"), StartMarker)) == "" {
		headerIdx := strings.LastIndex(out[:strings.Index(out, StartMarker)], Header)
		endIdx := strings.Index(out, EndMarker) + len(EndMarker)
		if headerIdx >= 0 {
			out = strings.TrimRight(out[:headerIdx], "\n") + "\n" + out[endIdx:]
			out = strings.TrimRight(out, "\n") + "\n"
		}
	}
	return out, nil
}

var jsonArrayRe = regexp.MustCompile(`(?s)\[.*\]`)

// ParseClassifications extracts the model's JSON array, tolerating prose
// around it. Indices map back to candidates one-based, as the prompt numbers
// them.
func ParseClassifications(reply string, count int) ([]Classification, error) {
	match := jsonArrayRe.FindString(reply)
	if match == "" {
		return nil, fmt.Errorf("no JSON array in classifier reply")
	}
	// Unwrap the {"items": [...]} envelope the prompt asks for; tolerate a bare
	// array because small models sometimes answer the shape they wish existed.
	var envelope struct {
		Items json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(reply), &envelope); err == nil && len(envelope.Items) > 0 {
		match = string(envelope.Items)
	}
	var raw []struct {
		Index  int    `json:"index"`
		Kind   string `json:"kind"`
		Risk   string `json:"risk"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(match), &raw); err != nil {
		return nil, fmt.Errorf("classifier reply not valid JSON: %w", err)
	}
	out := make([]Classification, count)
	seen := make([]bool, count)
	for _, r := range raw {
		if r.Index < 1 || r.Index > count || seen[r.Index-1] {
			continue
		}
		seen[r.Index-1] = true
		kind := r.Kind
		if kind != KindRule {
			kind = KindNotRule
		}
		risk := r.Risk
		// Conservative default, the design's load-bearing rule: when the model
		// cannot say, the answer is autonomy — the class that never auto-adopts.
		if kind == KindRule && risk != RiskAdditive {
			risk = RiskAutonomy
		}
		out[r.Index-1] = Classification{Kind: kind, Risk: risk, Reason: r.Reason}
	}
	for i := range out {
		if !seen[i] {
			out[i] = Classification{Kind: KindNotRule, Reason: "classifier omitted item"}
		}
	}
	return out, nil
}

// AddToRulesBlock inserts a trial bullet inside a project rules file's
// memory-collider-rules block — the span the project audit mode reads. The
// trial markers nest inside the block, so audit extraction (which reads
// bullets and ignores HTML comments) measures probation rules exactly like
// permanent ones, while a human can still see which rules are on trial.
// Without a block the standard one is created, mirroring how apply creates
// rules files.
func AddToRulesBlock(body, ruleText, rulesStart, rulesEnd string) (string, error) {
	bullet := "- " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ruleText), "- "))
	if strings.Contains(body, bullet) {
		return "", fmt.Errorf("rule already present in file")
	}
	start := strings.Index(body, rulesStart)
	end := strings.Index(body, rulesEnd)
	if start >= 0 && end > start {
		// Nest the trial section inside the block, just before its end marker.
		block := body[start:end]
		if strings.Contains(block, StartMarker) {
			if !strings.Contains(block, EndMarker) {
				return "", fmt.Errorf("trial section corrupt inside rules block")
			}
			trialEnd := strings.Index(body, EndMarker)
			return body[:trialEnd] + bullet + "\n" + body[trialEnd:], nil
		}
		section := StartMarker + "\n" + bullet + "\n" + EndMarker + "\n"
		return body[:end] + section + body[end:], nil
	}
	// No rules block: create the canonical one carrying the trial section.
	base := strings.TrimRight(body, "\n")
	if base != "" {
		base += "\n\n"
	}
	return base + "## Memory Collider Rules\n\n" + rulesStart + "\n" +
		StartMarker + "\n" + bullet + "\n" + EndMarker + "\n" + rulesEnd + "\n", nil
}

// ParseDistilled extracts distilled one-line rules, tolerating prose around
// the object. Missing indices yield empty strings.
func ParseDistilled(reply string, count int) ([]string, error) {
	var envelope struct {
		Items []struct {
			Index int    `json:"index"`
			Rule  string `json:"rule"`
		} `json:"items"`
	}
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("no JSON object in distill reply")
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), &envelope); err != nil {
		return nil, fmt.Errorf("distill reply not valid JSON: %w", err)
	}
	out := make([]string, count)
	for _, item := range envelope.Items {
		if item.Index < 1 || item.Index > count {
			continue
		}
		out[item.Index-1] = strings.Join(strings.Fields(item.Rule), " ")
	}
	return out, nil
}
