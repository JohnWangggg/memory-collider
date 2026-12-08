package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleTextKeepsFullCopy(t *testing.T) {
	long := "标题: # 标题\n\n第一段规则。\n\n" + strings.Repeat("细节。", 200)
	full := fullRuleText(long)
	if !strings.Contains(full, "第一段规则。") || !strings.HasSuffix(full, "细节。") {
		t.Fatalf("full text lost the body or its ending: %q", full)
	}
	if strings.Contains(full, "标题: # 标题") {
		t.Fatalf("full text kept the harvesting title: %q", full)
	}
	if len(full) <= 400 {
		t.Fatalf("test input did not exercise the long-rule path: %d", len(full))
	}
	if summary := shortRuleText(long); len(summary) <= 400 || !strings.HasSuffix(summary, "…") {
		t.Fatalf("summary should be the truncated row form, got length %d", len(summary))
	}
}

func TestVerdictProject(t *testing.T) {
	if got := verdictProject("project:/tmp/demo-project"); got != "demo-project" {
		t.Fatalf("project basename: %q", got)
	}
	if got := verdictProject("plain-skill"); got != "skills" {
		t.Fatalf("skill bucket: %q", got)
	}
}

func TestLoadSnapshotUsesExplicitHome(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	row := `{"ts":"2026-01-01T00:00:00Z","action":"added","rule_hash":"hash-1","rule_text":"标题: # 标题\n\n必须先看日志。","skill":"demo","source":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(state, "trials.jsonl"), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := LoadSnapshot(home)
	if snap.Home != state || len(snap.Rules) != 1 || snap.Rules[0].Hash != "hash-1" {
		t.Fatalf("explicit home was not honored: %+v", snap)
	}
	empty := LoadSnapshot(t.TempDir())
	if len(empty.Rules) != 0 {
		t.Fatalf("an empty explicit home must not fall back to the user's real ledger: %+v", empty)
	}
}

func TestUIPrefsUseExplicitHome(t *testing.T) {
	home := t.TempDir()
	if err := saveUIPrefs(home, uiPreferences{Skin: skinPaperOrangeName}); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	if got := loadUIPrefs(home); got.Skin != skinPaperOrangeName {
		t.Fatalf("explicit home prefs not loaded: %+v", got)
	}
	if got := loadUIPrefs(t.TempDir()); got.Skin != skinObsidianName {
		t.Fatalf("empty explicit home must not inherit the user's real prefs: %+v", got)
	}
}

func TestLoadSnapshotBuildsSignalPanelModel(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	trialRows := []string{
		`{"ts":"2026-01-01T00:00:00Z","action":"proposed","rule_hash":"p1","rule_text":"待审规则","skill":"demo"}`,
		`{"ts":"2026-01-01T00:01:00Z","action":"added","rule_hash":"a1","rule_text":"试用规则","skill":"demo"}`,
		`{"ts":"2026-01-01T00:02:00Z","action":"promoted","rule_hash":"p2","rule_text":"晋升规则","skill":"demo"}`,
		`{"ts":"2026-01-01T00:03:00Z","action":"rolled_back","rule_hash":"r1","rule_text":"回滚规则","skill":"demo"}`,
		`{"ts":"2026-01-01T00:04:00Z","action":"rejected","rule_hash":"x1","rule_text":"拒绝规则","skill":"demo"}`,
		`{"ts":"2026-01-01T00:05:00Z","action":"distilled","rule_hash":"d1","rule_text":"蒸馏规则","skill":"demo"}`,
	}
	if err := os.WriteFile(filepath.Join(state, "trials.jsonl"), []byte(strings.Join(trialRows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	verdictRows := []string{
		`{"ts":"2026-01-01T10:00:00Z","skill":"demo","rule_hash":"a1","rule_text":"试用规则","verdict":"compliant","threads":1}`,
		`{"ts":"2026-01-01T11:00:00Z","skill":"demo","rule_hash":"a1","rule_text":"试用规则","verdict":"violated","threads":1}`,
		`{"ts":"2026-01-02T10:00:00Z","skill":"project:/tmp/demo-project","rule_hash":"other","rule_text":"项目规则","verdict":"unobserved","threads":0}`,
	}
	if err := os.WriteFile(filepath.Join(state, "audit_verdicts.jsonl"), []byte(strings.Join(verdictRows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reports := filepath.Join(home, "reports")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	highValue := `{"generated_at":"2026-01-02T12:00:00Z","collisions":[{}],"recurrences":[{"skill":"demo"}],"usage":{"calls":1,"in_tokens":1000,"out_tokens":200,"cost_usd":0.02,"cost_known":true}}`
	quiet := `{"generated_at":"2026-01-01T12:00:00Z","collisions":[],"recurrences":[],"usage":{"calls":1,"in_tokens":500,"out_tokens":100,"cost_usd":0.01,"cost_known":true}}`
	if err := os.WriteFile(filepath.Join(reports, "collide-20260102T120000Z.json"), []byte(highValue), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reports, "collide-20260101T120000Z.json"), []byte(quiet), 0o600); err != nil {
		t.Fatal(err)
	}

	snap := LoadSnapshot(home)
	if snap.Funnel != (TrialFunnel{Proposed: 1, Active: 1, Promoted: 1, RolledBack: 1, Rejected: 1, Distilled: 1}) {
		t.Fatalf("funnel = %+v", snap.Funnel)
	}
	if len(snap.Trend) != 2 || snap.Trend[0].Day != "2026-01-01" || snap.Trend[0].Compliant != 1 || snap.Trend[0].Violated != 1 || snap.Trend[1].Unobserved != 1 {
		t.Fatalf("trend = %+v", snap.Trend)
	}
	if len(snap.Skills) == 0 || snap.Skills[0].Skill != "demo" || snap.Skills[0].Violated != 1 || snap.Skills[0].Recurrences != 1 {
		t.Fatalf("skills = %+v", snap.Skills)
	}
	if snap.Patrol.Runs != 2 || snap.Patrol.HighValueRuns != 1 || snap.Patrol.Collisions != 1 || snap.Patrol.Recurrences != 1 || snap.Patrol.InTokens != 1500 || snap.Patrol.OutTokens != 300 || snap.Patrol.CostUSD != 0.03 || snap.Patrol.CostKnownRuns != 2 || snap.Patrol.CostUnknownRuns != 0 || snap.Patrol.LatestAt != "2026-01-02T12:00:00Z" {
		t.Fatalf("patrol = %+v", snap.Patrol)
	}
}

func TestPatrolSummaryMarksLegacyUnpricedReportsAsUnknownCost(t *testing.T) {
	home := t.TempDir()
	reports := filepath.Join(home, "reports")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"generated_at":"2026-01-02T12:00:00Z","collisions":[],"usage":{"calls":1,"in_tokens":100,"out_tokens":20,"cost_usd":0}}`
	empty := `{"generated_at":"2026-01-01T12:00:00Z","collisions":[],"usage":{}}`
	if err := os.WriteFile(filepath.Join(reports, "collide-20260102T120000Z.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reports, "collide-20260101T120000Z.json"), []byte(empty), 0o600); err != nil {
		t.Fatal(err)
	}

	patrol := loadPatrolSummary(home)
	if patrol.CostKnownRuns != 0 || patrol.CostUnknownRuns != 1 {
		t.Fatalf("legacy called reports must stay unknown; zero-call reports are neutral: %+v", patrol)
	}
	if patrolCostLabel(patrol) != "未知" {
		t.Fatalf("unknown cost label = %q", patrolCostLabel(patrol))
	}
}

func TestPatrolCostLabelDoesNotPresentUnknownCostAsZero(t *testing.T) {
	if got := patrolCostLabel(PatrolSummary{Runs: 1, CostUnknownRuns: 1}); got != "未知" {
		t.Fatalf("unknown-only label = %q", got)
	}
	if got := patrolCostLabel(PatrolSummary{Runs: 1, CostKnownRuns: 1, CostUSD: 0.02}); got != "$0.0200" {
		t.Fatalf("known label = %q", got)
	}
	if got := patrolCostLabel(PatrolSummary{Runs: 2, CostKnownRuns: 1, CostUnknownRuns: 1, CostUSD: 0.02}); got != "≥$0.0200" {
		t.Fatalf("mixed label = %q", got)
	}
	if got := patrolCostLabel(PatrolSummary{}); got != "—" {
		t.Fatalf("empty label = %q", got)
	}
}

// The window is a read-only evidence view. Showing zero trials because trials.jsonl is
// corrupt is the same lie as a quiet week on a machine where nothing ran, so the
// snapshot carries the files it could not read in full.
func TestSnapshotNamesLedgersItCouldNotRead(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(state, "trials.jsonl"), []byte("not json\n"), 0o600); err != nil {
		t.Fatalf("write trials: %v", err)
	}
	if err := os.WriteFile(filepath.Join(state, "audit_verdicts.jsonl"), []byte("{\"broken\n"), 0o600); err != nil {
		t.Fatalf("write verdicts: %v", err)
	}

	snapshot := LoadSnapshot(home)
	if len(snapshot.Warnings) != 2 {
		t.Fatalf("warnings = %v, want one per unreadable ledger", snapshot.Warnings)
	}
	joined := strings.Join(snapshot.Warnings, "\n")
	for _, want := range []string{"trials.jsonl", "audit_verdicts.jsonl", "could not be read"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings must name %q: %v", want, snapshot.Warnings)
		}
	}

	// A healthy home says nothing: the warning is for a state, not for decoration.
	clean := t.TempDir()
	if err := os.MkdirAll(filepath.Join(clean, "state"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if warnings := LoadSnapshot(clean).Warnings; len(warnings) != 0 {
		t.Fatalf("a fresh home must not warn: %v", warnings)
	}
}

// A row whose timestamp does not parse still counts in the per-rule totals and appears
// in the log, but cannot be placed on a day or attributed to a skill. Before this it
// vanished from the trend chart and the skill table silently: two counts of the same
// ledger disagreeing, with nothing saying why.
func TestATimestampThatDoesNotParseIsReported(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	rows := strings.Join([]string{
		`{"ts":"2026-12-01T00:00:00Z","skill":"demo","rule_hash":"h1","verdict":"violated"}`,
		`{"ts":"not-a-time","skill":"demo","rule_hash":"h2","verdict":"compliant"}`,
		`{"skill":"demo","rule_hash":"h3","verdict":"unobserved"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(state, "audit_verdicts.jsonl"), []byte(rows), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	snapshot := LoadSnapshot(home)

	// The cause first: every row is still in the log, and only the timed one reached
	// the trend. Without this the warning below could be right for the wrong reason.
	if len(snapshot.Verdicts) != 3 {
		t.Fatalf("all three rows belong in the log, got %d", len(snapshot.Verdicts))
	}
	if len(snapshot.Trend) != 1 || snapshot.Trend[0].Day != "2026-12-01" {
		t.Fatalf("only the timed row can be placed on a day: %+v", snapshot.Trend)
	}

	joined := strings.Join(snapshot.Warnings, "\n")
	if !strings.Contains(joined, "2 row(s) have no readable timestamp") {
		t.Fatalf("the two unplaceable rows must be reported:\n%s", joined)
	}
	if !strings.Contains(joined, "trend and skill tables") {
		t.Fatalf("the warning must say where the rows are missing from:\n%s", joined)
	}

	// A fully timed ledger says nothing.
	clean := t.TempDir()
	if err := os.MkdirAll(filepath.Join(clean, "state"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(clean, "state", "audit_verdicts.jsonl"),
		[]byte(`{"ts":"2026-12-01T00:00:00Z","skill":"demo","rule_hash":"h1","verdict":"violated"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if w := LoadSnapshot(clean).Warnings; len(w) != 0 {
		t.Fatalf("a clean ledger must not warn: %v", w)
	}
}
