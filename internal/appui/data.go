// Package appui is the native desktop window behind `collider ui`. It reads
// the same state files the CLI owns and never writes any of them: the window is
// a viewer for the evidence machine, not a second writer. Its one write is its
// own appearance preference file.
package appui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// RuleState is one trial rule with its lifecycle position and the evidence
// the audits have recorded about it, all derived by replaying the ledgers.
type RuleState struct {
	Hash       string
	Text       string // full rule body, never truncated
	Summary    string // compact row form
	Skill      string
	Source     string
	Action     string // latest lifecycle action: added, adopted, promoted, rolled_back, ...
	TS         string
	Compliant  int
	Violated   int
	Unobserved int
}

// VerdictRow is one audit verdict as recorded in the ledger.
type VerdictRow struct {
	TS       string `json:"ts"`
	Skill    string `json:"skill"`
	RuleHash string `json:"rule_hash"`
	RuleText string `json:"rule_text"`
	Verdict  string `json:"verdict"`
	Threads  int    `json:"threads"`
}

// TrialFunnel is the latest lifecycle position of every proposed rule. It is
// deliberately not event volume: re-reading the ledger must answer "where are
// rules now", not "how many times did the machine touch them".
type TrialFunnel struct {
	Proposed   int
	Active     int
	Promoted   int
	RolledBack int
	Rejected   int
	Distilled  int
}

// VerdictTrendPoint is one UTC day of audit outcomes.
type VerdictTrendPoint struct {
	Day        string
	Compliant  int
	Violated   int
	Unobserved int
}

// SkillSignal aggregates the audit evidence for one skill or project bucket.
type SkillSignal struct {
	Skill       string
	Label       string
	Compliant   int
	Violated    int
	Unobserved  int
	Recurrences int
}

func (s SkillSignal) evidence() int { return s.Compliant + s.Violated + s.Unobserved }

// PatrolSummary is the cost-versus-interruption roll-up over the newest
// collide reports. Reports are the only durable record of both model cost and
// whether a run met the notification bar.
type PatrolSummary struct {
	Runs              int
	HighValueRuns     int
	Collisions        int
	Recurrences       int
	InTokens          int
	OutTokens         int
	CostUSD           float64
	CostKnownRuns     int
	CostUnknownRuns   int
	LatestAt          string
	RecurrenceBySkill map[string]int
}

// Snapshot is everything the window shows, loaded once at startup.
type Snapshot struct {
	Rules    []RuleState
	Verdicts []VerdictRow            // newest first
	History  map[string][]VerdictRow // per rule hash, newest first
	Funnel   TrialFunnel
	Trend    []VerdictTrendPoint // oldest first, at most seven measured days
	Skills   []SkillSignal       // highest-signal first, at most five
	Patrol   PatrolSummary
	Home     string
	// Warnings name the files this snapshot could not read in full. The window is a
	// read-only evidence view: showing zero trials because trials.jsonl is corrupt is
	// the same lie as a quiet week on a machine where nothing ran, so the window has
	// to be able to say which one it is looking at.
	Warnings []string
}

func stateDir(home string) string {
	if home == "" {
		var err error
		home, err = paths.Home()
		if err != nil {
			return ""
		}
	}
	return filepath.Join(home, "state")
}

// LoadSnapshot replays trials.jsonl into per-rule state and joins the audit
// verdict counts onto each rule. Missing files are not errors: a fresh
// machine simply has an empty snapshot.
func LoadSnapshot(home string) *Snapshot {
	s := &Snapshot{Home: stateDir(home)}
	baseHome := home
	if baseHome == "" {
		baseHome, _ = paths.Home()
	}
	dir := stateDir(home)

	type event struct {
		TS       string `json:"ts"`
		Action   string `json:"action"`
		RuleHash string `json:"rule_hash"`
		RuleText string `json:"rule_text"`
		Skill    string `json:"skill"`
		Source   string `json:"source"`
	}
	latest := map[string]event{}
	order := []string{}
	if f, err := os.Open(filepath.Join(dir, "trials.jsonl")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		skippedLines := 0
		for sc.Scan() {
			var e event
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.RuleHash == "" {
				skippedLines++
				continue
			}
			if _, seen := latest[e.RuleHash]; !seen {
				order = append(order, e.RuleHash)
			}
			latest[e.RuleHash] = e
		}
		if skippedLines > 0 {
			s.Warnings = append(s.Warnings, fmt.Sprintf("trials.jsonl: %d line(s) could not be read and were skipped", skippedLines))
		}
	}

	for _, e := range latest {
		switch e.Action {
		case "proposed":
			s.Funnel.Proposed++
		case "added", "adopted":
			s.Funnel.Active++
		case "promoted":
			s.Funnel.Promoted++
		case "rolled_back":
			s.Funnel.RolledBack++
		case "rejected":
			s.Funnel.Rejected++
		case "distilled":
			s.Funnel.Distilled++
		}
	}

	// Verdicts: count per rule and keep the most recent rows for the log view.
	// The signal aggregates are built before the display cap, so a busy ledger
	// does not make old evidence disappear from the trend.
	counts := map[string][3]int{} // hash -> [compliant, violated, unobserved]
	trendByDay := map[string]*VerdictTrendPoint{}
	skillByName := map[string]*SkillSignal{}
	if f, err := os.Open(filepath.Join(dir, "audit_verdicts.jsonl")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		skippedLines := 0
		untimedVerdicts := 0
		for sc.Scan() {
			var v VerdictRow
			if json.Unmarshal(sc.Bytes(), &v) != nil {
				skippedLines++
				continue
			}
			c := counts[v.RuleHash]
			switch v.Verdict {
			case "compliant":
				c[0]++
			case "violated":
				c[1]++
			default:
				c[2]++
			}
			counts[v.RuleHash] = c
			// A row whose timestamp does not parse still counts toward the per-rule
			// totals and the log, but it cannot be placed on a day or attributed to a
			// skill signal. Left silent, the trend chart and the skill table would
			// quietly under-report while the log above them showed every row — two
			// counts of the same ledger that disagree, with nothing saying why.
			ts, tsErr := time.Parse(time.RFC3339, v.TS)
			if tsErr != nil {
				untimedVerdicts++
			} else {
				day := ts.UTC().Format("2006-01-02")
				point := trendByDay[day]
				if point == nil {
					point = &VerdictTrendPoint{Day: day}
					trendByDay[day] = point
				}
				sig := skillByName[v.Skill]
				if sig == nil {
					sig = &SkillSignal{Skill: v.Skill, Label: shortSkill(v.Skill)}
					skillByName[v.Skill] = sig
				}
				switch v.Verdict {
				case "compliant":
					point.Compliant++
					sig.Compliant++
				case "violated":
					point.Violated++
					sig.Violated++
				default:
					point.Unobserved++
					sig.Unobserved++
				}
			}
			s.Verdicts = append(s.Verdicts, v)
		}
		if skippedLines > 0 {
			s.Warnings = append(s.Warnings, fmt.Sprintf("audit_verdicts.jsonl: %d line(s) could not be read and were skipped", skippedLines))
		}
		if untimedVerdicts > 0 {
			s.Warnings = append(s.Warnings, fmt.Sprintf("audit_verdicts.jsonl: %d row(s) have no readable timestamp and are missing from the trend and skill tables", untimedVerdicts))
		}
	}
	// Ledger is append-only chronological; the view wants newest first.
	for i, j := 0, len(s.Verdicts)-1; i < j; i, j = i+1, j-1 {
		s.Verdicts[i], s.Verdicts[j] = s.Verdicts[j], s.Verdicts[i]
	}
	if len(s.Verdicts) > 500 {
		s.Verdicts = s.Verdicts[:500]
	}
	days := make([]string, 0, len(trendByDay))
	for day := range trendByDay {
		days = append(days, day)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	if len(days) > 7 {
		days = days[:7]
	}
	sort.Strings(days)
	for _, day := range days {
		s.Trend = append(s.Trend, *trendByDay[day])
	}

	s.Patrol = loadPatrolSummary(baseHome)
	for skillName, n := range s.Patrol.RecurrenceBySkill {
		sig := skillByName[skillName]
		if sig == nil {
			sig = &SkillSignal{Skill: skillName, Label: shortSkill(skillName)}
			skillByName[skillName] = sig
		}
		sig.Recurrences += n
	}
	for _, sig := range skillByName {
		s.Skills = append(s.Skills, *sig)
	}
	sort.SliceStable(s.Skills, func(i, j int) bool {
		a, b := s.Skills[i], s.Skills[j]
		if a.Violated != b.Violated {
			return a.Violated > b.Violated
		}
		if a.Recurrences != b.Recurrences {
			return a.Recurrences > b.Recurrences
		}
		if a.evidence() != b.evidence() {
			return a.evidence() > b.evidence()
		}
		return a.Skill < b.Skill
	})
	if len(s.Skills) > 5 {
		s.Skills = s.Skills[:5]
	}

	s.History = map[string][]VerdictRow{}
	for _, v := range s.Verdicts {
		h := s.History[v.RuleHash]
		if len(h) < 50 {
			s.History[v.RuleHash] = append(h, v)
		}
	}

	for _, h := range order {
		e := latest[h]
		c := counts[h]
		s.Rules = append(s.Rules, RuleState{
			Hash: h, Text: fullRuleText(e.RuleText), Summary: shortRuleText(e.RuleText), Skill: shortSkill(e.Skill),
			Source: e.Source, Action: e.Action, TS: e.TS,
			Compliant: c[0], Violated: c[1], Unobserved: c[2],
		})
	}
	// Active rules first, then by evidence volume: the rows a reviewer cares
	// about are the ones alive and measured.
	sort.SliceStable(s.Rules, func(i, j int) bool {
		ai, aj := s.Rules[i].Action == "added" || s.Rules[i].Action == "adopted", s.Rules[j].Action == "added" || s.Rules[j].Action == "adopted"
		if ai != aj {
			return ai
		}
		return s.Rules[i].Compliant+s.Rules[i].Violated > s.Rules[j].Compliant+s.Rules[j].Violated
	})
	return s
}

// fullRuleText strips the harvesting title prefix ("标题: # 标题\n\n正文")
// but keeps the whole body. The detail pane is the one place truncation is a
// lie: a reviewer approving a rule has to be able to read all of it.
func fullRuleText(t string) string {
	if i := strings.Index(t, "\n\n"); i >= 0 && i < 200 {
		t = t[i+2:]
	}
	return strings.TrimSpace(t)
}

// shortRuleText is the one-line row form. It may truncate because the detail
// pane carries the full copy; a row may not.
func shortRuleText(t string) string {
	t = strings.Join(strings.Fields(fullRuleText(t)), " ")
	if len(t) > 400 {
		t = t[:400] + "…"
	}
	return t
}

func shortSkill(s string) string {
	s = strings.TrimPrefix(s, "project:")
	// File paths reduce to their base name; bare skill names pass through.
	if strings.Contains(s, "/") {
		if i := strings.LastIndex(s, "/"); i >= 0 && i+1 < len(s) {
			return s[i+1:]
		}
	}
	return s
}

// loadPatrolSummary scans the newest collide reports, capped at thirty so a
// long-lived installation does not make opening the window quadratic in its
// own history. The cap is a deliberate "recent operating picture", not global
// accounting.
func loadPatrolSummary(home string) PatrolSummary {
	out := PatrolSummary{RecurrenceBySkill: map[string]int{}}
	if home == "" {
		return out
	}
	entries, err := os.ReadDir(filepath.Join(home, "reports"))
	if err != nil {
		return out
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, "collide-") && strings.HasSuffix(name, ".json") {
			names = append(names, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if len(names) > 30 {
		names = names[:30]
	}
	type recurrence struct {
		Skill string `json:"skill"`
	}
	type report struct {
		GeneratedAt string       `json:"generated_at"`
		Collisions  []any        `json:"collisions"`
		Recurrences []recurrence `json:"recurrences"`
		Usage       struct {
			Calls     int     `json:"calls"`
			InTokens  int     `json:"in_tokens"`
			OutTokens int     `json:"out_tokens"`
			CostUSD   float64 `json:"cost_usd"`
			CostKnown bool    `json:"cost_known"`
		} `json:"usage"`
	}
	for i, name := range names {
		raw, err := os.ReadFile(filepath.Join(home, "reports", name))
		if err != nil {
			continue
		}
		var r report
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		out.Runs++
		out.Collisions += len(r.Collisions)
		out.Recurrences += len(r.Recurrences)
		out.InTokens += r.Usage.InTokens
		out.OutTokens += r.Usage.OutTokens
		out.CostUSD += r.Usage.CostUSD
		// Once calls happened, only an explicit cost_known lets the panel treat the
		// dollar figure as a total; reports from before the field existed stay
		// unknown rather than free. A zero-call report is neutral evidence: it costs
		// nothing, but it is not a priced contribution that can form a lower bound.
		if r.Usage.CostKnown && r.Usage.Calls > 0 {
			out.CostKnownRuns++
		} else if r.Usage.Calls > 0 {
			out.CostUnknownRuns++
		}
		if len(r.Collisions)+len(r.Recurrences) > 0 {
			out.HighValueRuns++
		}
		for _, recurrence := range r.Recurrences {
			if recurrence.Skill != "" {
				out.RecurrenceBySkill[recurrence.Skill]++
			}
		}
		if i == 0 {
			out.LatestAt = r.GeneratedAt
		}
	}
	return out
}
