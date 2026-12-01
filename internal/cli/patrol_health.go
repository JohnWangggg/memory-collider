package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

// Instruction-budget constants. IFScale (July 2025) measured instruction
// following degrading uniformly as count grows — not the newest instructions
// being dropped, all of them together. Frontier reasoning models hold roughly
// 150–200 instructions; the harness system prompt and tool definitions spend
// about half of that before the user's files are even read, leaving a user
// budget near 100. Crossing the threshold is not a style issue: every rule in
// the file becomes less reliable at once, so the warning fires early enough to
// act before the degradation is visible in verdicts.
const (
	budgetWarnInstructions = 80
	budgetWarnTokens       = 6000
	// duplicateCoverage is the cross-project consolidation threshold: rules
	// whose character 4-gram overlap exceeds it are the same lesson wearing
	// two wordings. Distillations of one memory routinely land above 0.5;
	// genuinely different rules in the same domain rarely pass 0.3.
	duplicateCoverage = 0.5
)

// ruleSurface is one injected instruction surface: a project AGENTS.md (the
// whole file is context, not just the rules block) or one canonical global
// skill.
type ruleSurface struct {
	Label        string
	Path         string
	Instructions int
	Tokens       int
	Rules        []audit.Rule
	Trial        map[string]bool // rule hashes currently on probation
}

// collectRuleSurfaces scans every surface an agent actually reads: canonical
// global skills plus the AGENTS.md of every project the trial ledger or the
// adopt pipeline has ever touched. Surfaces that vanish are skipped silently —
// a deleted project is not a health problem.
func collectRuleSurfaces(home string) []ruleSurface {
	var surfaces []ruleSurface
	globalDir := filepath.Join(home, "canonical", "global")
	if entries, err := os.ReadDir(globalDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(globalDir, entry.Name(), "SKILL.md")
			if s, ok := loadSurface("global/"+entry.Name(), path); ok {
				surfaces = append(surfaces, s)
			}
		}
	}
	seen := map[string]bool{}
	if rows, err := trial.ReadLedger(home); err == nil {
		for _, row := range rows {
			if row.Skill == "" || seen[row.Skill] || !strings.HasSuffix(row.Skill, "AGENTS.md") {
				continue
			}
			seen[row.Skill] = true
			label := filepath.Base(filepath.Dir(row.Skill))
			if s, ok := loadSurface(label, row.Skill); ok {
				surfaces = append(surfaces, s)
			}
		}
	}
	return surfaces
}

func loadSurface(label, path string) (ruleSurface, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ruleSurface{}, false
	}
	body := string(data)
	rules := audit.ExtractRules(label, body)
	s := ruleSurface{
		Label:        label,
		Path:         path,
		Instructions: len(rules),
		Tokens:       len([]rune(body))/3 + 1,
		Rules:        rules,
		Trial:        map[string]bool{},
	}
	return s, true
}

// markProbation annotates which rules on each surface are still on trial, so
// consolidation does not recommend merging away a rule whose evidence is
// mid-collection.
func markProbation(home string, surfaces []ruleSurface) {
	rows, err := trial.ReadLedger(home)
	if err != nil {
		return
	}
	state := trial.State(rows)
	for i := range surfaces {
		for _, row := range state {
			if row.Action == trial.Added && row.Skill == surfaces[i].Path {
				surfaces[i].Trial[trial.Hash(row.RuleText)] = true
			}
		}
	}
}

// ruleHealthPass is the patrol's consolidation and budget accounting pass —
// the slow half of the two-timescale memory design. Online acquisition writes
// rules fast and locally; this pass looks across all of them at once and asks
// the questions no single adoption can answer: is the instruction budget
// intact, and is the same lesson being paid for twice. It recommends; it never
// rewrites, because merging a rule mid-trial would orphan the evidence already
// collected against its hash.
func ruleHealthPass(home string, errOut io.Writer) []string {
	surfaces := collectRuleSurfaces(home)
	if len(surfaces) == 0 {
		return nil
	}
	markProbation(home, surfaces)
	var digest []string

	for _, s := range surfaces {
		if s.Instructions >= budgetWarnInstructions || s.Tokens >= budgetWarnTokens {
			line := fmt.Sprintf("budget: %s carries %d instructions (~%d tokens) — past the point where instruction following degrades uniformly; prune or consolidate",
				s.Label, s.Instructions, s.Tokens)
			digest = append(digest, line)
			fmt.Fprintf(errOut, "patrol: %s\n", line)
		}
	}

	// Consolidation scan: compare rules across surfaces. Within one surface a
	// duplicate is a merge candidate; across surfaces it is a cross-project
	// lesson — evidence in two independent projects is exactly what earns a
	// rule its place in the global layer, and that emergence should be
	// surfaced, not silently acted on.
	type hit struct {
		surface int
		rule    audit.Rule
	}
	var all []hit
	for i, s := range surfaces {
		for _, r := range s.Rules {
			if len([]rune(r.Text)) < 20 {
				continue
			}
			all = append(all, hit{i, r})
		}
	}
	type pair struct {
		a, b hit
		cov  float64
	}
	var dupes []pair
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			shorter, longer := all[i].rule.Text, all[j].rule.Text
			if len(longer) < len(shorter) {
				shorter, longer = longer, shorter
			}
			cov := gramCoverage(shorter, longer)
			if cov >= duplicateCoverage {
				dupes = append(dupes, pair{all[i], all[j], cov})
			}
		}
	}
	// One recommendation per cluster, cross-project pairs first: they are the
	// emergence signal. Pairs involving probation rules are reported but
	// flagged, because their evidence is still being earned.
	sort.Slice(dupes, func(i, j int) bool {
		xi := surfaces[dupes[i].a.surface].Label != surfaces[dupes[i].b.surface].Label
		xj := surfaces[dupes[j].a.surface].Label != surfaces[dupes[j].b.surface].Label
		if xi != xj {
			return xi
		}
		return dupes[i].cov > dupes[j].cov
	})
	reported := map[string]bool{}
	for _, d := range dupes {
		if len(reported) >= 5 {
			break
		}
		la, lb := surfaces[d.a.surface].Label, surfaces[d.b.surface].Label
		key := la + "|" + lb + "|" + d.a.rule.Text[:minInt(30, len(d.a.rule.Text))]
		if reported[key] {
			continue
		}
		reported[key] = true
		onTrial := surfaces[d.a.surface].Trial[trial.Hash(d.a.rule.Text)] || surfaces[d.b.surface].Trial[trial.Hash(d.b.rule.Text)]
		kind := "merge candidate"
		where := la + " and " + lb
		if la != lb {
			kind = "cross-project lesson — candidate for the global layer"
		} else {
			where = la
		}
		note := ""
		if onTrial {
			note = " (still on probation — let the evidence finish first)"
		}
		line := fmt.Sprintf("consolidation: %s in %s (%.0f%% overlap)%s: %s",
			kind, where, d.cov*100, note, truncate(d.a.rule.Text, 60))
		digest = append(digest, line)
		fmt.Fprintf(errOut, "patrol: %s\n", line)
	}
	return digest
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
