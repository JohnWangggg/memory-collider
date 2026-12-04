// Package appui is the native desktop window behind `collider ui`. It reads
// the same state files the CLI owns and never writes any of them: the window is
// a viewer for the evidence machine, not a second writer. Its one write is its
// own appearance preference file.
package appui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

// Snapshot is everything the window shows, loaded once at startup.
type Snapshot struct {
	Rules    []RuleState
	Verdicts []VerdictRow            // newest first
	History  map[string][]VerdictRow // per rule hash, newest first
	Home     string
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
		for sc.Scan() {
			var e event
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.RuleHash == "" {
				continue
			}
			if _, seen := latest[e.RuleHash]; !seen {
				order = append(order, e.RuleHash)
			}
			latest[e.RuleHash] = e
		}
	}

	// Verdicts: count per rule and keep the most recent rows for the log view.
	counts := map[string][3]int{} // hash -> [compliant, violated, unobserved]
	if f, err := os.Open(filepath.Join(dir, "audit_verdicts.jsonl")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var v VerdictRow
			if json.Unmarshal(sc.Bytes(), &v) != nil {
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
			s.Verdicts = append(s.Verdicts, v)
		}
	}
	// Ledger is append-only chronological; the view wants newest first.
	for i, j := 0, len(s.Verdicts)-1; i < j; i, j = i+1, j-1 {
		s.Verdicts[i], s.Verdicts[j] = s.Verdicts[j], s.Verdicts[i]
	}
	if len(s.Verdicts) > 500 {
		s.Verdicts = s.Verdicts[:500]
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
