package collide

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// newRuleGate wires the minimum evidence chain a rules-file proposal must
// survive: the quote is in the Stage 1 cluster, the thread id is known, and the
// original thread really contains the quoted words.
func newRuleGate(t *testing.T, projectHint, existingRules string) (Gatekeeper, string) {
	t.Helper()
	root := t.TempDir()
	if existingRules != "" {
		if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(existingRules), 0o600); err != nil {
			t.Fatalf("write rules: %v", err)
		}
	}
	if projectHint == "$ROOT" {
		projectHint = root
	}
	gate := Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		Clusters: []Cluster{{
			ClusterID:        "fc_001",
			ProjectHint:      projectHint,
			FrictionCategory: "blind_guessing",
			Severity:         "high",
			Summary:          "Agent edited Swift strings blindly and rebuilt into the same failure",
			Evidences:        []Evidence{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
		}},
		ThreadIDs:      map[string]bool{"omp-1": true},
		ThreadMessages: map[string][]string{"omp-1": {"build failed", frictionQuote}},
	}
	return gate, root
}

func newRuleCandidate(quote, rule string) Candidate {
	return Candidate{
		SkillName:     "project-rules",
		CollisionType: "new_rule",
		Confidence:    0.91,
		EvidenceRefs:  []EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: quote}},
		NewRule:       &RuleProposal{Rule: rule},
	}
}

// A new rule needs only one corroborating thread because it is additive: the
// destructive two-thread floor protects deletions, not an inert bullet. It still
// needs the same verbatim evidence chain as a patch.
func TestNewRulePassesGatekeeperAndResolvesAgentsFile(t *testing.T) {
	existing := "# Team rules\n\n- 先查证再动手。\n"
	gate, root := newRuleGate(t, "$ROOT", existing)
	rule := "- 修改 Swift 字符串前必须先读取文件上下文并运行一次构建验证，禁止用 sed 盲改。"

	accepted, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, rule)})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("new_rule must pass with verbatim evidence: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	wantPath := filepath.Join(root, "AGENTS.md")
	if item.Path != wantPath || item.RuleTarget != RuleTargetAgents {
		t.Fatalf("target = %q/%q, want %q/%q", item.Path, item.RuleTarget, wantPath, RuleTargetAgents)
	}
	if !strings.Contains(item.Patched, RulesSectionStart) || !strings.Contains(item.Patched, rule) {
		t.Fatalf("patched rules file does not carry the delimited rule:\n%s", item.Patched)
	}
	if item.BaseHash != hashString(existing) {
		t.Fatalf("base hash does not cover the existing rules file")
	}
	if item.Diff == "" || !strings.Contains(item.Diff, "+<!-- memory-collider-rules:start -->") {
		t.Fatalf("review diff missing the appended block:\n%s", item.Diff)
	}
}

// The whole point of the path is that lessons do not evaporate, but a fabricated
// lesson is worse than none: a quote Stage 1 never produced is rejected before a
// target file is even considered.
func TestNewRuleRejectsFabricatedEvidence(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "# Team rules\n")

	_, rejected, _ := gate.Verify([]Candidate{newRuleCandidate("the model invented this sentence", "- 修改前先读文件。")})

	if len(rejected) != 1 {
		t.Fatalf("fabricated evidence must reject: %+v", rejected)
	}
	if !hasPrefixReason(rejected[0].Reasons, "unverified_citation:") {
		t.Fatalf("reasons = %v, want unverified_citation", rejected[0].Reasons)
	}
}

// Duplicate detection is normalized rather than byte equality: whitespace,
// capitalization and final punctuation must not be enough to smuggle the same
// rule in twice.
func TestNewRuleRejectsDuplicateInTarget(t *testing.T) {
	rule := "- Read the build log before editing Swift strings."
	existing := "# Team rules\n\n- read  the build log before editing swift strings\n"
	gate, _ := newRuleGate(t, "$ROOT", existing)

	_, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, rule)})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "duplicate_rule_in_target") {
		t.Fatalf("duplicate must reject: %+v", rejected)
	}
}

func TestNewRuleCreatesAgentsWhenNoRulesFileExists(t *testing.T) {
	gate, root := newRuleGate(t, "$ROOT", "")

	accepted, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, "- 修改前先读取文件并验证构建。")})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("create target must pass: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	if item.RuleTarget != RuleTargetCreateAgents || item.Path != filepath.Join(root, "AGENTS.md") || item.RuleTargetExists {
		t.Fatalf("unexpected create target: %+v", item)
	}
	if item.BaseHash != "" {
		t.Fatalf("a file created by apply has no base hash, got %q", item.BaseHash)
	}
}

// No project hint is not a rejection: there may still be a valuable lesson, but
// only a human can choose where it belongs. The proposal is marked unresolved so
// apply asks for that decision instead of guessing a user-level file.
func TestNewRuleWithoutProjectHintIsUnresolved(t *testing.T) {
	gate, _ := newRuleGate(t, "", "# ignored\n")

	accepted, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, "- 修改前先读取文件并验证构建。")})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("unresolved target must stay reviewable: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	if item.RuleTarget != RuleTargetUnresolved || item.Path != "" {
		t.Fatalf("target should be unresolved, got path=%q state=%q", item.Path, item.RuleTarget)
	}
	if len(item.Warnings) == 0 || !strings.Contains(item.Warnings[0], "rule_target_unresolved") {
		t.Fatalf("missing unresolved warning: %+v", item.Warnings)
	}
}

func TestNewRuleRejectsMalformedRuleShapes(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "")
	for _, rule := range []string{
		"修改前先读文件",                       // not a bullet
		"- first\n- second",             // not one line
		"- " + strings.Repeat("x", 300), // over the cap
	} {
		_, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, rule)})
		if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "invalid_rule:") {
			t.Fatalf("rule %q must reject as invalid: %+v", rule, rejected)
		}
	}
}

// TestPipelineAcceptsNewRuleEndToEnd exercises the path the real run takes:
// Stage 2 emits JSON inside collisions, the runner decodes it, the gatekeeper
// resolves the local AGENTS.md target, and the report carries reviewable bytes.
// It also proves the model was shown the existing rules prose as rules_files
// context without being allowed to choose the path itself.
func TestPipelineAcceptsNewRuleEndToEnd(t *testing.T) {
	root := t.TempDir()
	rules := "# Team rules\n\n- 先查证再动手。\n"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	cluster := goodCluster()
	// The model echo is deliberately wrong: the local thread's working directory
	// is the authoritative hint because it is about to choose a file on disk.
	cluster.ProjectHint = filepath.Join(t.TempDir(), "model-invented-root")
	rule := "- 修改 Swift 字符串前必须先读取文件上下文并运行一次构建验证。"
	var stage2Payload string
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{cluster}}),
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			stage2Payload = user
			return json.Marshal(map[string]any{"collisions": []Candidate{newRuleCandidate(frictionQuote, rule)}})
		}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, MaxTraces: 5},
		Redactor: testEngine(t),
	}

	thread := evidenceThread()
	thread.ProjectHint = root
	report, err := runner.Run(context.Background(), []trace.Thread{thread}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(stage2Payload, `"rules_files"`) || !strings.Contains(stage2Payload, "先查证再动手") {
		t.Fatalf("stage 2 did not receive the existing rules context: %s", stage2Payload)
	}
	if strings.Contains(stage2Payload, root) {
		t.Fatalf("the trusted local project root leaked into the remote payload: %s", stage2Payload)
	}
	if len(report.Accepted) != 1 || len(report.Rejected) != 0 {
		t.Fatalf("expected one accepted new_rule: accepted=%+v rejected=%+v", report.Accepted, report.Rejected)
	}
	item := report.Accepted[0]
	if item.CollisionType != "new_rule" || item.Path != filepath.Join(root, "AGENTS.md") {
		t.Fatalf("unexpected accepted item: %+v", item)
	}
	if !strings.Contains(item.Patched, rule) || !strings.Contains(item.Patched, RulesSectionEnd) {
		t.Fatalf("report does not carry the exact appended rules file:\n%s", item.Patched)
	}
}

func TestResolveRuleTargetPrefersAgentsAndConfiguredProjectRoot(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "internal", "feature")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"AGENTS.md": "agents", "CLAUDE.md": "claude"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	target := resolveRuleTarget(nested, []ProjectRoot{{Scope: "project:lou", Root: root}})

	if target.Path != filepath.Join(root, "AGENTS.md") || target.State != RuleTargetAgents || target.Scope != "project:lou" {
		t.Fatalf("unexpected target resolution: %+v", target)
	}
}

func TestResolveRuleTargetFallsBackToClaude(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("claude"), 0o600); err != nil {
		t.Fatal(err)
	}

	target := resolveRuleTarget(root, nil)

	if target.Path != filepath.Join(root, "CLAUDE.md") || target.State != RuleTargetClaude {
		t.Fatalf("unexpected CLAUDE resolution: %+v", target)
	}
}

func TestMarkdownShowsNewRuleDistinctlyFromPatches(t *testing.T) {
	report := Report{Accepted: []Accepted{{
		Candidate: Candidate{
			SkillName:     "project-rules",
			CollisionType: "new_rule",
			Confidence:    0.9,
			NewRule:       &RuleProposal{Rule: "- 修改前先读文件。"},
		},
		Path:       "/tmp/project/AGENTS.md",
		RuleTarget: RuleTargetAgents,
	}}}

	markdown := report.Markdown()

	for _, want := range []string{"NEW RULE", "new-rule proposals", "target file", "- 修改前先读文件。"} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, markdown)
		}
	}
}

func TestNewRuleRespectsAHumanRuling(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "")
	gate.Constraints = []Constraint{{
		SpaceID: "default", MemoryID: "mem_ruling", Title: "Never deploy on Friday",
		Content: "- Never deploy to production on a Friday.",
	}}

	_, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, "- Deploy to production on a Friday after the build passes.")})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "human_ruling_conflict:Never deploy on Friday") {
		t.Fatalf("a rule ordering the prohibited action must reject: %+v", rejected)
	}

	accepted, rejected, _ := gate.Verify([]Candidate{newRuleCandidate(frictionQuote, "- Never deploy to production on a Friday; wait for the next working day.")})
	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("a rule restating the prohibition must pass: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestNewRuleRejectsADuplicateInsideTheSameBatch(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "")
	candidate := newRuleCandidate(frictionQuote, "- Read the build log before editing Swift strings.")

	accepted, rejected, _ := gate.Verify([]Candidate{candidate, candidate})

	if len(accepted) != 1 || len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "duplicate_rule_in_batch") {
		t.Fatalf("same rule twice in one reply must produce one acceptance and one rejection: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestNewRuleMustUseTheFixedProjectRulesName(t *testing.T) {
	gate, _ := newRuleGate(t, "$ROOT", "")
	candidate := newRuleCandidate(frictionQuote, "- Read the build log before editing Swift strings.")
	candidate.SkillName = "sed-debugging"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(accepted) != 0 || len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "new_rule_skill_name") {
		t.Fatalf("new_rule must not be attachable to an arbitrary skill name: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func rulesFileWithMarker(lines ...string) string {
	return "# Team rules\n\nHuman prose outside the block must stay untouched.\n\n" + RulesSectionStart + "\n" + strings.Join(lines, "\n") + "\n" + RulesSectionEnd + "\n\nTrailing human notes.\n"
}

// E1/E2: a declared supersede is not a duplicate. It is a verified replacement
// of one marker-block rule, rendered before apply so the reviewer sees the exact
// old line disappearing and the stronger line taking its place.
func TestNewRuleSupersedesReplacesExistingMarkerRule(t *testing.T) {
	oldRule := "- 注意验证。"
	keepRule := "- 修改前先读取文件上下文。"
	existing := rulesFileWithMarker(oldRule, keepRule)
	gate, _ := newRuleGate(t, "$ROOT", existing)
	upgrade := "- 用 ps aux 确认进程退出后再收工。"
	candidate := newRuleCandidate(frictionQuote, upgrade)
	candidate.NewRule.Supersedes = "- 注意验证"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("valid supersede must pass: accepted=%+v rejected=%+v", accepted, rejected)
	}
	item := accepted[0]
	want := rulesFileWithMarker(upgrade, keepRule)
	if item.Patched != want {
		t.Fatalf("replacement changed more than the one rule:\n--- got ---\n%s\n--- want ---\n%s", item.Patched, want)
	}
	if strings.Contains(item.Patched, oldRule) {
		t.Fatalf("old rule survived replacement:\n%s", item.Patched)
	}
	if !strings.Contains(item.Diff, "-- 注意验证。") || !strings.Contains(item.Diff, "+- 用 ps aux 确认进程退出后再收工。") {
		t.Fatalf("diff does not show the old → new replacement:\n%s", item.Diff)
	}
	oldText, newText, ok := item.RuleUpgrade()
	if !ok || oldText != oldRule || newText != upgrade {
		t.Fatalf("RuleUpgrade = %q → %q, %v; want %q → %q", oldText, newText, ok, oldRule, upgrade)
	}
}

func TestNewRuleSupersedesRejectsFabricatedPrefix(t *testing.T) {
	existing := rulesFileWithMarker("- 注意验证。")
	gate, _ := newRuleGate(t, "$ROOT", existing)
	candidate := newRuleCandidate(frictionQuote, "- 用 ps aux 确认进程退出后再收工。")
	candidate.NewRule.Supersedes = "- 模型虚构的旧规则"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(accepted) != 0 || len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "superseded_rule_not_in_excerpt") {
		t.Fatalf("fabricated supersedes must reject: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// Only the Memory Collider-owned marker block is replaceable. The same words in human
// prose outside the block are not a rule lineage the tool may rewrite.
func TestNewRuleSupersedesCannotTouchProseOutsideMarkerBlock(t *testing.T) {
	existing := "# Team rules\n\n- 注意验证。\n"
	gate, _ := newRuleGate(t, "$ROOT", existing)
	candidate := newRuleCandidate(frictionQuote, "- 用 ps aux 确认进程退出后再收工。")
	candidate.NewRule.Supersedes = "- 注意验证"

	_, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "superseded_rule_not_in_excerpt") {
		t.Fatalf("outside-marker text must not validate supersede: %+v", rejected)
	}
}

func TestNewRuleSupersedesRejectsAmbiguousPrefix(t *testing.T) {
	existing := rulesFileWithMarker("- 验证后再收工。", "- 验证构建后再收工。")
	gate, _ := newRuleGate(t, "$ROOT", existing)
	candidate := newRuleCandidate(frictionQuote, "- 用 ps aux 确认进程退出后再收工。")
	candidate.NewRule.Supersedes = "- 验证"

	_, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "superseded_rule_ambiguous") {
		t.Fatalf("ambiguous supersedes must reject: %+v", rejected)
	}
}

func TestNewRuleSupersedesRejectedWhenTargetIsUnresolved(t *testing.T) {
	gate, _ := newRuleGate(t, "", "# ignored\n")
	candidate := newRuleCandidate(frictionQuote, "- 用 ps aux 确认进程退出后再收工。")
	candidate.NewRule.Supersedes = "- 注意验证"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})

	if len(accepted) != 0 || len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "supersedes_without_visible_excerpt") {
		t.Fatalf("unresolved target cannot verify supersede lineage: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestMarkdownShowsSupersedeAsOldRuleArrowNewRule(t *testing.T) {
	oldRule := "- 注意验证。"
	upgrade := "- 用 ps aux 确认进程退出后再收工。"
	before := rulesFileWithMarker(oldRule)
	after := rulesFileWithMarker(upgrade)
	item := Accepted{
		Candidate: Candidate{
			SkillName:     "project-rules",
			CollisionType: "new_rule",
			Confidence:    0.9,
			NewRule:       &RuleProposal{Rule: upgrade, Supersedes: "- 注意验证"},
		},
		Path:       "/tmp/project/AGENTS.md",
		RuleTarget: RuleTargetAgents,
		Diff:       patch.UnifiedDiff("rules:AGENTS.md", before, after),
	}
	markdown := Report{Accepted: []Accepted{item}}.Markdown()
	for _, want := range []string{"Rule upgrade", "old → new", "old: " + oldRule, "new: " + upgrade} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, markdown)
		}
	}
}

// The runner must verify supersede against the same excerpt it sent to Stage 2,
// then carry the replacement-shaped bytes into the report. This is the E1/E2
// pipeline path rather than a direct gatekeeper fixture.
func TestPipelineAcceptsSupersedingNewRuleEndToEnd(t *testing.T) {
	root := t.TempDir()
	oldRule := "- 注意验证。"
	upgrade := "- 用 ps aux 确认进程退出后再收工。"
	rules := rulesFileWithMarker(oldRule)
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	cluster := goodCluster()
	// The serialized hint only has to be non-empty; local routing must use the
	// trusted thread cwd instead of this model echo.
	cluster.ProjectHint = filepath.Join(t.TempDir(), "model-invented-root")
	var stage2Payload string
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{cluster}}),
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			stage2Payload = user
			candidate := newRuleCandidate(frictionQuote, upgrade)
			candidate.NewRule.Supersedes = "- 注意验证"
			return json.Marshal(map[string]any{"collisions": []Candidate{candidate}})
		}),
		Options:  Options{MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3, ReplayMessages: 80, MinScore: 1.0, MaxTraces: 5},
		Redactor: testEngine(t),
	}

	thread := evidenceThread()
	thread.ProjectHint = root
	report, err := runner.Run(context.Background(), []trace.Thread{thread}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(stage2Payload, oldRule) {
		t.Fatalf("stage 2 did not see the existing rule it is meant to review: %s", stage2Payload)
	}
	if len(report.Accepted) != 1 || len(report.Rejected) != 0 {
		t.Fatalf("expected one accepted supersede: accepted=%+v rejected=%+v", report.Accepted, report.Rejected)
	}
	item := report.Accepted[0]
	want := rulesFileWithMarker(upgrade)
	if item.Patched != want {
		t.Fatalf("pipeline did not render replacement bytes:\n--- got ---\n%s\n--- want ---\n%s", item.Patched, want)
	}
}

func TestNewRuleRejectsMalformedSupersedesShapes(t *testing.T) {
	existing := rulesFileWithMarker("- 注意验证。")
	gate, _ := newRuleGate(t, "$ROOT", existing)
	for name, supersedes := range map[string]string{
		"multi-line": "- 注意验证\n- second",
		"too-long":   "- " + strings.Repeat("x", maxNewRuleRunes+10),
	} {
		candidate := newRuleCandidate(frictionQuote, "- 用 ps aux 确认进程退出后再收工。")
		candidate.NewRule.Supersedes = supersedes
		accepted, rejected, _ := gate.Verify([]Candidate{candidate})
		if len(accepted) != 0 || len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "invalid_supersedes:") {
			t.Fatalf("%s supersedes must reject structurally: accepted=%+v rejected=%+v", name, accepted, rejected)
		}
	}
}

func TestNewRuleAcceptsVerbatimFullLineSupersedesBulletlessPrefixAnd250RuneRule(t *testing.T) {
	// A real 110-rune marker-block rule quoted verbatim (or without leading "- ")
	// must be accepted rather than falsely killed by an 80-rune prefix cap.
	oldRule := "- 构建前必须依次执行 compileall、build --probe 和 build --reuse-probes --probe-gate both，再运行配置校验命令确认产物可用后再提交 PR。"
	existing := rulesFileWithMarker(oldRule)
	gate, _ := newRuleGate(t, "$ROOT", existing)

	// 250-rune concrete CLI guardrail (<= 280 cap, > old 240 cap).
	upgrade := "- 构建验证必须严格按 compileall -> build --probe -> build --reuse-probes --probe-gate both -> mihomo -t -f out/config.yaml 顺序执行，严禁在任何验证命令里使用 --probe-gate off 或 --skip-verify 等跳过门禁参数；每次变更后必须保留完整退出码与产物校验日志，确认零报错后再提交或合并 PR。"
	if r := runeLen(upgrade); r <= 180 || r > maxNewRuleRunes {
		t.Fatalf("test fixture length check: got %d runes, want (180, %d]", r, maxNewRuleRunes)
	}

	for name, supersedes := range map[string]string{
		"full-verbatim-line": oldRule,
		"bulletless-prefix":  strings.TrimPrefix(oldRule, "- ")[:40],
	} {
		t.Run(name, func(t *testing.T) {
			candidate := newRuleCandidate(frictionQuote, upgrade)
			candidate.NewRule.Supersedes = supersedes
			accepted, rejected, _ := gate.Verify([]Candidate{candidate})
			if len(rejected) != 0 || len(accepted) != 1 {
				t.Fatalf("expected %s to be accepted: accepted=%+v rejected=%+v", name, accepted, rejected)
			}
			if !strings.Contains(accepted[0].Patched, upgrade) || strings.Contains(accepted[0].Patched, oldRule) {
				t.Fatalf("expected old rule replaced cleanly:\n%s", accepted[0].Patched)
			}
		})
	}
}
