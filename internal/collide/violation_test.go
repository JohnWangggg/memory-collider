package collide

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

const violationQuote = "我没有先读失败输出，就直接改了代码"

func violationRow(skillName, ruleText, threadID string, at time.Time) audit.ViolationRow {
	ts := at.UTC().Truncate(time.Second).Format(time.RFC3339)
	return audit.ViolationRow{
		TS:       ts,
		Run:      ts,
		Skill:    skillName,
		RuleHash: audit.RuleHash(ruleText),
		RuleText: ruleText,
		ThreadID: threadID,
		SpaceID:  "default",
		Quote:    violationQuote,
		Note:     "agent edited before reading the failure output",
	}
}

func violationOptions(rows []audit.ViolationRow) Options {
	return Options{
		MinConfidence:  0.75,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		TopK:           3,
		ReplayMessages: 80,
		MinScore:       1.0,
		MaxTraces:      5,
		Violations:     rows,
	}
}

// E4b closes the outcome loop even after every original thread has been
// consumed: the audit's already-verified violation is enough to put the broken
// project rule back in front of Stage 2, and the result is a superseding
// new_rule against the marker block rather than a skill patch. The long prose
// prefix is deliberate: the marker block at the end of a real AGENTS.md must
// survive prompt truncation, or the model could never quote the rule it is
// being asked to replace.
func TestViolationFeedbackRewritesProjectRuleWithoutThreads(t *testing.T) {
	root := t.TempDir()
	oldRuleText := "修改代码前必须先读取失败输出并定位唯一锚点。"
	oldBullet := "- " + oldRuleText
	replacement := "- 修改代码前必须先读取失败输出、按函数边界定位唯一锚点，并在改后运行最窄验证。"
	rules := "# Project Rules\n\n" + strings.Repeat("hand written operating manual. ", 180) + "\n" +
		RulesSectionStart + "\n" + oldBullet + "\n" + RulesSectionEnd + "\n"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	row := violationRow("project:"+root, oldRuleText, "audit-thread-1", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))

	var stage2Payload string
	runner := &Runner{
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			stage2Payload = user
			return json.Marshal(map[string]any{"collisions": []Candidate{{
				SkillName:     ProjectRulesSkillName,
				CollisionType: "new_rule",
				Confidence:    0.93,
				EvidenceRefs:  []EvidenceRef{{ClusterID: "audit_violation_001", ThreadID: "audit-thread-1", VerbatimQuote: violationQuote}},
				NewRule:       &RuleProposal{Rule: replacement, Supersedes: oldBullet},
			}}})
		}),
		Options:  violationOptions([]audit.ViolationRow{row}),
		Redactor: testEngine(t),
	}
	runner.Options.ProjectRoots = []ProjectRoot{{Root: root}}

	report, err := runner.Run(context.Background(), nil, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Accepted) != 1 || len(report.Rejected) != 0 {
		t.Fatalf("violated project rule must produce one accepted supersede: accepted=%+v rejected=%+v", report.Accepted, report.Rejected)
	}
	item := report.Accepted[0]
	if item.CollisionType != "new_rule" || item.RuleTarget != RuleTargetAgents {
		t.Fatalf("unexpected accepted target: %+v", item)
	}
	if strings.Contains(item.Patched, oldBullet) || !strings.Contains(item.Patched, replacement) {
		t.Fatalf("patched rules file did not replace the violated bullet:\n%s", item.Patched)
	}
	if !strings.Contains(stage2Payload, `"violated_rules"`) || !strings.Contains(stage2Payload, violationQuote) {
		t.Fatalf("stage 2 did not receive the violation feedback evidence: %s", stage2Payload)
	}
	if !strings.Contains(stage2Payload, `"project:local"`) {
		t.Fatalf("filesystem-shaped project identity was not redacted for the model: %s", stage2Payload)
	}
	if !strings.Contains(stage2Payload, oldRuleText) {
		t.Fatalf("the marker rule at the end of a long AGENTS.md was truncated away: %s", stage2Payload)
	}
	if strings.Contains(stage2Payload, root) {
		t.Fatalf("trusted local project root leaked into the remote payload: %s", stage2Payload)
	}
	joinedWarnings := strings.Join(report.Warnings, "\n")
	if !strings.Contains(joinedWarnings, "audit violation feedback: 1") {
		t.Fatalf("report does not disclose the feedback input: %v", report.Warnings)
	}
}

// Violated catalog skills do not depend on lexical recall. BM25 may find no
// overlap between a judge note and a skill body, but the violated rule itself
// names exactly which skill must be collided against; force-selection is what
// keeps the feedback loop from being filtered out by its own heuristic.
func TestViolationFeedbackForceSelectsViolatedSkill(t *testing.T) {
	oldRuleText := "Never propose a fix before you have read the failing output."
	oldBullet := "- " + oldRuleText
	row := violationRow("systematic-debugging", oldRuleText, "audit-thread-2", time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))

	var stage2Payload string
	runner := &Runner{
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			stage2Payload = user
			return json.Marshal(map[string]any{"collisions": []Candidate{{
				SkillName:     "systematic-debugging",
				CollisionType: "missing_guardrail",
				Confidence:    0.91,
				EvidenceRefs:  []EvidenceRef{{ClusterID: "audit_violation_001", ThreadID: "audit-thread-2", VerbatimQuote: violationQuote}},
				Rationale:     "the violated rule needs a concrete verification gate",
				PatchOps:      []patch.Op{{Op: "replace_block", Search: oldBullet, Replace: oldBullet + " Quote the failing line before proposing any change."}},
			}}})
		}),
		Options:  violationOptions([]audit.ViolationRow{row}),
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), nil, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(stage2Payload, "systematic-debugging") {
		t.Fatalf("violated skill was not force-selected into stage 2: %s", stage2Payload)
	}
	if len(report.Accepted) != 1 || len(report.Rejected) != 0 {
		t.Fatalf("violated skill patch must survive audit-verified evidence: accepted=%+v rejected=%+v", report.Accepted, report.Rejected)
	}
	if !strings.Contains(report.Accepted[0].Patched, "Quote the failing line") {
		t.Fatalf("rewrite missing from patched skill:\n%s", report.Accepted[0].Patched)
	}
}

// The real ledger's first feedback run made this failure mode visible: the
// newest audit batch had six violated rules in one skill, enough to consume the
// whole five-cluster cap forever. The cap must share across skill owners while
// keeping recency inside each owner.
func TestViolationFeedbackCapSharesAcrossSkills(t *testing.T) {
	makeSkill := func(name string, rules ...string) skill.Skill {
		body := "---\nname: " + name + "\ndescription: fixture\n---\n\n# Fixture\n\n## Rules\n\n"
		for _, rule := range rules {
			body += "- " + rule + "\n"
		}
		return skill.Skill{Name: name, Base: body}
	}
	var aRules, bRules []string
	for index := 0; index < 6; index++ {
		aRules = append(aRules, "Alpha rule number "+string(rune('A'+index))+" must stay visible.")
	}
	for index := 0; index < 2; index++ {
		bRules = append(bRules, "Beta rule number "+string(rune('A'+index))+" must stay visible.")
	}
	catalog := []skill.Skill{makeSkill("alpha-skill", aRules...), makeSkill("beta-skill", bRules...)}
	var rows []audit.ViolationRow
	// Every alpha violation is newer than every beta violation. Pure recency
	// would pick five alpha groups; fairness must still let beta through.
	for index, rule := range aRules {
		rows = append(rows, violationRow("alpha-skill", rule, "alpha-thread", time.Date(2026, 12, 8, 12, index, 0, 0, time.UTC)))
	}
	for _, rule := range bRules {
		rows = append(rows, violationRow("beta-skill", rule, "beta-thread", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)))
	}
	runner := &Runner{Redactor: testEngine(t)}
	clusters, skipped := runner.violationFeedbackClusters(rows, catalog, nil, "default")
	if len(clusters) != maxViolationFeedbackClusters {
		t.Fatalf("clusters = %d, want cap %d (skipped=%d)", len(clusters), maxViolationFeedbackClusters, skipped)
	}
	owners := map[string]int{}
	for _, cluster := range clusters {
		owners[cluster.ViolatedRules[0].Skill]++
	}
	if owners["alpha-skill"] == 0 || owners["beta-skill"] == 0 {
		t.Fatalf("one skill must not starve the other: owners=%v clusters=%+v", owners, clusters)
	}
}

// The liveness check is what stops the loop. Once the supersede or patch has
// removed the exact old rule, yesterday's violation is history rather than a
// standing order; otherwise every patrol would keep paying to rewrite a rule
// that is no longer there.
func TestViolationFeedbackSkipsRuleAlreadyRewritten(t *testing.T) {
	oldRuleText := "Never propose a fix before you have read the failing output."
	row := violationRow("systematic-debugging", oldRuleText, "audit-thread-3", time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC))
	catalog := skillCatalog(t)
	catalog[0].Base = strings.Replace(catalog[0].Base, "- "+oldRuleText, "- Quote the failing output before proposing a fix.", 1)

	stage2Called := false
	runner := &Runner{
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			stage2Called = true
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  violationOptions([]audit.ViolationRow{row}),
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), nil, catalog, "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stage2Called {
		t.Fatal("dead violation evidence must not reach stage 2")
	}
	if len(report.Clusters) != 0 || len(report.Accepted) != 0 {
		t.Fatalf("rewritten rules must produce no feedback cluster or proposal: %+v", report)
	}
	joinedWarnings := strings.Join(report.Warnings, "\n")
	if !strings.Contains(joinedWarnings, "audit violation feedback skipped 1 row") {
		t.Fatalf("skip was not disclosed: %v", report.Warnings)
	}
}

// Audit quotes are verified when the audit runs. Requiring collision to re-read
// the same thread would make the rewrite depend on watermark luck, so the only
// provenance exemption is a citation that actually matches the synthesized
// audit cluster; a thread with no local messages must not reject it.
func TestAuditVerifiedCitationDoesNotRequireOriginalThread(t *testing.T) {
	root := t.TempDir()
	oldRuleText := "修改代码前必须先读取失败输出并定位唯一锚点。"
	oldBullet := "- " + oldRuleText
	rules := RulesSectionStart + "\n" + oldBullet + "\n" + RulesSectionEnd + "\n"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	cluster := Cluster{
		ClusterID:        "audit_violation_001",
		LocalProjectHint: root,
		FrictionCategory: "rule_violated",
		Evidences:        []Evidence{{SourceAdapter: "audit", ThreadID: "gone-thread", VerbatimQuote: violationQuote}},
	}
	gate := Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		Clusters:       []Cluster{cluster},
		ThreadIDs:      map[string]bool{"gone-thread": true},
		ThreadMessages: map[string][]string{},
	}
	candidate := Candidate{
		SkillName:     ProjectRulesSkillName,
		CollisionType: "new_rule",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{{ClusterID: "audit_violation_001", ThreadID: "gone-thread", VerbatimQuote: violationQuote}},
		NewRule:       &RuleProposal{Rule: "- 修改代码前必须先读取失败输出并在修改后验证。", Supersedes: oldBullet},
	}
	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("audit-verified citation must not require the consumed thread: accepted=%+v rejected=%+v", accepted, rejected)
	}
}
