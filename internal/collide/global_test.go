package collide

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/trace"
)

// writeRulesFile seeds a project root with an AGENTS.md whose marker block
// carries the given rules.
func writeRulesFile(t *testing.T, root, name, body string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func markerDoc(rules ...string) string {
	return "# Project rules\n\n## Memory Collider Rules\n\n" + RulesSectionStart + "\n" +
		strings.Join(rules, "\n") + "\n" + RulesSectionEnd + "\n"
}

func TestMarkerBlockRulesExtractsOnlyOwnedLines(t *testing.T) {
	content := "# user prose\n- a hand-written rule the user owns\n" + markerDoc("- collider rule one", "- collider rule two")
	got := MarkerBlockRules(content)
	if !strings.Contains(got, "collider rule one") || !strings.Contains(got, "collider rule two") {
		t.Fatalf("owned rules missing: %q", got)
	}
	if strings.Contains(got, "hand-written") {
		t.Fatalf("user prose must not leave the machine for a summary: %q", got)
	}
	if strings.Contains(got, RulesSectionStart) {
		t.Fatalf("markers themselves are not rules: %q", got)
	}
}

func TestCrossProjectRulesGroupsPerProjectAndSkipsEmpty(t *testing.T) {
	withRules := t.TempDir()
	writeRulesFile(t, withRules, "AGENTS.md", markerDoc("- 先验证再收工"))
	empty := t.TempDir()
	writeRulesFile(t, empty, "AGENTS.md", "# no marker block here\n")

	rows := crossProjectRules([]ProjectRoot{
		{Scope: "project:alpha", Root: withRules},
		{Scope: "project:beta", Root: empty},
		{Scope: "project:missing", Root: filepath.Join(t.TempDir(), "nope")},
	}, nil)

	if len(rows) != 1 {
		t.Fatalf("only projects with owned rules contribute: %+v", rows)
	}
	if rows[0].Project != "project:alpha" {
		t.Fatalf("label = %q", rows[0].Project)
	}
	if !strings.Contains(rows[0].Excerpt, "先验证再收工") {
		t.Fatalf("excerpt = %q", rows[0].Excerpt)
	}
}

func TestCrossProjectRulesTruncatesAndCaps(t *testing.T) {
	root := t.TempDir()
	huge := "- " + strings.Repeat("长", crossProjectExcerptRunes+100)
	writeRulesFile(t, root, "AGENTS.md", markerDoc(huge))

	rows := crossProjectRules([]ProjectRoot{{Scope: "project:big", Root: root}}, nil)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if runes := len([]rune(rows[0].Excerpt)); runes > crossProjectExcerptRunes+5 {
		t.Fatalf("excerpt kept %d runes beyond the cap", runes)
	}

	// The total cap drops later projects rather than inflating the payload: a
	// user with many projects must not pay for the union of all their rules on
	// every Stage 2 call.
	many := make([]ProjectRoot, 0, 12)
	for range 12 {
		r := t.TempDir()
		writeRulesFile(t, r, "CLAUDE.md", markerDoc("- "+strings.Repeat("x", crossProjectExcerptRunes)))
		many = append(many, ProjectRoot{Root: r})
	}
	rows = crossProjectRules(many, nil)
	total := 0
	for _, row := range rows {
		total += len(row.Excerpt)
	}
	if total > crossProjectTotalRunes {
		t.Fatalf("total excerpt bytes %d exceed cap %d", total, crossProjectTotalRunes)
	}
	if len(rows) >= 12 {
		t.Fatalf("the cap must drop projects once full: %d rows", len(rows))
	}
}

// The payload half of 设计规格 §11 mechanism 1: Stage 2 cannot recognise a
// cross-project recurrence it cannot see, so the other projects' owned rules
// and the global file's own rules must both be in the request.
func TestStage2PayloadCarriesCrossProjectAndGlobalRules(t *testing.T) {
	projectRoot := t.TempDir()
	writeRulesFile(t, projectRoot, "AGENTS.md", markerDoc("- 跨项目证据规则"))
	globalFile := filepath.Join(t.TempDir(), "CLAUDE.md")
	if err := os.WriteFile(globalFile, []byte(markerDoc("- 全局已有规则")), 0o600); err != nil {
		t.Fatal(err)
	}

	var payload string
	capture := StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
		if strings.Contains(userPayload, `"skills"`) {
			payload = userPayload
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}
		return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
	})
	runner := &Runner{
		Stage1:  capture,
		Stage2:  capture,
		Options: Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, GlobalRulesPath: globalFile, ProjectRoots: []ProjectRoot{{Scope: "project:alpha", Root: projectRoot}}},
		// Options wired explicitly rather than through withDefaults gaps:
		// the run needs ProjectRoots and the global path, nothing else.
		Redactor: testEngine(t),
	}

	if _, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(payload, "other_project_rules") {
		t.Fatalf("payload missing other_project_rules:\n%s", payload)
	}
	if !strings.Contains(payload, "跨项目证据规则") {
		t.Fatalf("payload missing the other project's rule text:\n%s", payload)
	}
	if !strings.Contains(payload, "global_rules") || !strings.Contains(payload, "全局已有规则") {
		t.Fatalf("payload missing the global excerpt:\n%s", payload)
	}
	if strings.Contains(payload, projectRoot) {
		t.Fatalf("grouping labels must not leak absolute paths:\n%s", payload)
	}
}

// newGlobalRuleGate wires a gatekeeper whose global file lives in a temp dir,
// with the same evidence chain newRuleGate establishes for project rules.
func newGlobalRuleGate(t *testing.T, globalContent string) (Gatekeeper, string) {
	t.Helper()
	globalPath := filepath.Join(t.TempDir(), "CLAUDE.md")
	exists := globalContent != ""
	if exists {
		if err := os.WriteFile(globalPath, []byte(globalContent), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gate, _ := newRuleGate(t, "$ROOT", "")
	gate.GlobalRulesPath = globalPath
	if exists {
		gate.GlobalRulesExcerpt = truncateRunes(MarkerBlockExcerpt(globalContent), rulesContextPromptRunes)
	}
	return gate, globalPath
}

func globalCandidate(quote, rule string) Candidate {
	candidate := newRuleCandidate(quote, rule)
	candidate.NewRule.Scope = RuleScopeGlobal
	return candidate
}

func TestGlobalScopeLandsInGlobalFileWithWarning(t *testing.T) {
	existing := "# user-level memory\n\nsome user prose\n"
	gate, globalPath := newGlobalRuleGate(t, existing)
	rule := "- 收工前必须用可观测证据验证结果，禁止仅凭推测宣布完成。"

	accepted, rejected, _ := gate.Verify([]Candidate{globalCandidate(frictionQuote, rule)})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("global rule must pass: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	if item.Path != globalPath || item.RuleTarget != RuleTargetGlobal {
		t.Fatalf("target = %q/%q, want %q/%q", item.Path, item.RuleTarget, globalPath, RuleTargetGlobal)
	}
	if item.TargetScope != "global" {
		t.Fatalf("target scope = %q", item.TargetScope)
	}
	if !strings.Contains(item.Patched, rule) || !strings.HasPrefix(item.Patched, existing[:len(existing)-1]) {
		t.Fatalf("patched global file wrong:\n%s", item.Patched)
	}
	// 设计规格 §11 反滥用: the warning travels with the item so every review
	// surface shows it.
	found := false
	for _, warning := range item.Warnings {
		if strings.Contains(warning, "所有项目") {
			found = true
		}
	}
	if !found {
		t.Fatalf("global warning missing: %v", item.Warnings)
	}
}

func TestGlobalScopePurityRejectsPathsProjectsAndSecrets(t *testing.T) {
	projectRoot := t.TempDir()
	gate, _ := newGlobalRuleGate(t, "# memory\n")
	gate.ProjectRoots = []ProjectRoot{{Scope: "project:memory-collider", Root: projectRoot}}
	// The root's base name is random in a temp dir; the scope id is the stable
	// project name the purity gate must catch.
	cases := map[string]string{
		"absolute_path": "- 修改前先查看 /Users/dev/code 下的文件。",
		"home_path":     "- 配置写进 ~/.claude 目录前先备份。",
		"project_name":  "- 在 memory-collider 项目里先跑测试再收工。",
		"token_shape":   "- 用 sk-abcdef1234567890 调用网关前确认配额。",
		"long_hex":      "- 提交 0123456789abcdef0123456789abcdef 之前先验证。",
	}
	for name, rule := range cases {
		t.Run(name, func(t *testing.T) {
			_, rejected, _ := gate.Verify([]Candidate{globalCandidate(frictionQuote, rule)})
			if len(rejected) != 1 {
				t.Fatalf("impure global rule must reject: %+v", rejected)
			}
			if !hasPrefixReason(rejected[0].Reasons, "global_rule_impure:") {
				t.Fatalf("reasons = %v, want global_rule_impure", rejected[0].Reasons)
			}
		})
	}
}

func TestGlobalScopePurityAllowsPureBehaviouralLesson(t *testing.T) {
	gate, _ := newGlobalRuleGate(t, "# memory\n")
	gate.ProjectRoots = []ProjectRoot{{Scope: "project:memory-collider", Root: t.TempDir()}}
	rule := "- 执行不可逆操作前必须先向用户确认后果，禁止凭推测动手。"

	accepted, rejected, _ := gate.Verify([]Candidate{globalCandidate(frictionQuote, rule)})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("pure lesson must pass: rejected=%+v", rejected)
	}
}

func TestInvalidScopeValueRejected(t *testing.T) {
	gate, _ := newGlobalRuleGate(t, "# memory\n")
	candidate := newRuleCandidate(frictionQuote, "- 收工前必须验证结果。")
	candidate.NewRule.Scope = "universe"

	_, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "invalid_rule_scope:") {
		t.Fatalf("unknown scope must reject: %+v", rejected)
	}
}

func TestGlobalScopeRejectedWithoutConfiguredGlobalFile(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "")
	// No GlobalRulesPath wired: a promotion with nowhere verified to land must
	// not silently degrade into a project rule.

	_, rejected, _ := gate.Verify([]Candidate{globalCandidate(frictionQuote, "- 收工前必须验证结果。")})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "global_scope_without_global_rules_file") {
		t.Fatalf("unwired global scope must reject: %+v", rejected)
	}
}

func TestGlobalDuplicateRejected(t *testing.T) {
	rule := "- 收工前必须用可观测证据验证结果。"
	existing := markerDoc(rule)
	gate, _ := newGlobalRuleGate(t, existing)

	_, rejected, _ := gate.Verify([]Candidate{globalCandidate(frictionQuote, rule)})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "duplicate_rule_in_target") {
		t.Fatalf("global duplicate must reject: %+v", rejected)
	}
}

// A global supersede is the same lineage discipline as the project layer,
// answered against the global file's own excerpt: the quoted prefix must match
// exactly one marker-block rule there, and the replacement is verified end to
// end before it reaches the report.
func TestGlobalSupersedeReplacesOwnedRule(t *testing.T) {
	oldRule := "- 收工前注意验证。"
	existing := "# memory\n\n" + markerDoc(oldRule, "- 无关的另一条规则。")
	gate, globalPath := newGlobalRuleGate(t, existing)

	newRule := "- 收工前必须用可观测证据验证结果，禁止仅凭推测宣布完成。"
	candidate := globalCandidate(frictionQuote, newRule)
	candidate.NewRule.Supersedes = oldRule

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("global supersede must pass: rejected=%+v", rejected)
	}
	item := accepted[0]
	if item.Path != globalPath {
		t.Fatalf("path = %q", item.Path)
	}
	if strings.Contains(item.Patched, oldRule) {
		t.Fatalf("superseded rule still present:\n%s", item.Patched)
	}
	if !strings.Contains(item.Patched, newRule) || !strings.Contains(item.Patched, "无关的另一条规则") {
		t.Fatalf("replacement wrong:\n%s", item.Patched)
	}
	if item.RuleTarget != RuleTargetGlobal {
		t.Fatalf("rule target = %q", item.RuleTarget)
	}
}

func TestGlobalSupersedeRejectsQuoteOutsideExcerpt(t *testing.T) {
	existing := "# memory\n\n" + markerDoc("- 收工前注意验证。")
	gate, _ := newGlobalRuleGate(t, existing)
	// The model claims to replace a rule the global file does not carry: without
	// the excerpt check this is how a promotion would silently invent lineage.
	candidate := globalCandidate(frictionQuote, "- 收工前必须用可观测证据验证结果。")
	candidate.NewRule.Supersedes = "- 一条全局文件里根本不存在的规则。"

	_, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "superseded_rule_not_in_excerpt") {
		t.Fatalf("phantom supersede must reject: %+v", rejected)
	}
}

// Project-scope proposals must keep landing in the project file even when a
// global file is wired: the scope is a routing decision, not a default the
// mechanism can drift away from.
func TestProjectScopeUnaffectedByGlobalWiring(t *testing.T) {
	// One gatekeeper, both layers wired: the global file exists and a project
	// target resolvable. A proposal that says nothing about scope must still
	// land in the project file — global is a decision, never a default.
	gate, _ := newGlobalRuleGate(t, "# memory\n")
	root := t.TempDir()
	writeRulesFile(t, root, "AGENTS.md", "# Team rules\n")
	gate.Clusters[0].ProjectHint = root

	accepted, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, "- 项目层规则照常落地。")})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("project rule must pass: rejected=%+v", rejected)
	}
	if accepted[0].RuleTarget == RuleTargetGlobal || accepted[0].Path == "" {
		t.Fatalf("project rule misrouted: %+v", accepted[0])
	}
	wantPrefix := filepath.Join(root, "AGENTS.md")
	if accepted[0].Path != wantPrefix {
		t.Fatalf("path = %q, want %q", accepted[0].Path, wantPrefix)
	}
}
