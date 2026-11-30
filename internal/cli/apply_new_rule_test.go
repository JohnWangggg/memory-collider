package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

const newRuleText = "- 修改 Swift 字符串前必须先读取文件上下文并运行一次构建验证。"

func newRuleReportItem(path, state string, exists bool, base string) collide.Accepted {
	return collide.Accepted{
		Candidate: collide.Candidate{
			SkillName:     "project-rules",
			CollisionType: "new_rule",
			Confidence:    0.92,
			NewRule:       &collide.RuleProposal{Rule: newRuleText},
			EvidenceRefs:  []collide.EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: "先看日志再动手"}},
		},
		Path:             path,
		RuleTarget:       state,
		RuleTargetExists: exists,
		BaseHash:         hashText(base),
		Patched:          collide.AppendRule(base, newRuleText),
	}
}

// A new_rule uses the same transaction as a skill patch: the previous rules
// file is backed up before the atomic write, and rollback restores those bytes
// rather than trying to delete one line out of a file a human may have edited.
func TestApplyNewRuleAppendsDelimitedBlockAndRollbackRestoresFile(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	before := "# Project rules\n\n- 先查证再动手。\n"
	if err := os.WriteFile(agents, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	report := writeReport(t, home, newRuleReportItem(agents, collide.RuleTargetAgents, true, before))

	out, errOut, err := runCLI(t, "apply", "--report", report, "--yes")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), collide.RulesSectionStart) || !strings.Contains(string(written), newRuleText) {
		t.Fatalf("rule block missing:\n%s", written)
	}
	if !strings.Contains(string(written), "先查证再动手") {
		t.Fatalf("existing rules lost:\n%s", written)
	}
	info, err := os.Stat(agents)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("rules file mode changed to %o", info.Mode().Perm())
	}

	stamps := listBackupStamps(home)
	if len(stamps) == 0 {
		t.Fatal("apply produced no rollback stamp")
	}
	stamp := stamps[len(stamps)-1]
	out, errOut, err = runCLI(t, "rollback", stamp)
	if err != nil {
		t.Fatalf("rollback: %v\n%s%s", err, out, errOut)
	}
	after, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Fatalf("rollback did not restore exact bytes:\n%s", after)
	}
}

// When neither AGENTS.md nor CLAUDE.md exists, the verified target is a new
// AGENTS.md. Rolling back a create removes the file rather than leaving an
// empty rules document behind.
func TestApplyNewRuleCreatesAgentsAndRollbackRemovesIt(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	item := newRuleReportItem(agents, collide.RuleTargetCreateAgents, false, "")
	item.BaseHash = ""
	report := writeReport(t, home, item)

	if _, _, err := runCLI(t, "apply", "--report", report, "--yes"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	written, err := os.ReadFile(agents)
	if err != nil {
		t.Fatalf("AGENTS.md not created: %v", err)
	}
	if !strings.Contains(string(written), newRuleText) {
		t.Fatalf("created file missing rule:\n%s", written)
	}

	stamps := listBackupStamps(home)
	stamp := stamps[len(stamps)-1]
	if _, _, err := runCLI(t, "rollback", stamp); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(agents); !os.IsNotExist(err) {
		t.Fatalf("created rules file should be removed, stat err=%v", err)
	}
}

// An unresolved proposal is deliberately not guessed into ~/.claude/CLAUDE.md:
// the reviewer names the file with --rule-target, and only then does apply
// compute the append against that file's current bytes.
func TestApplyUnresolvedNewRuleRequiresReviewerTarget(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	claude := filepath.Join(project, "CLAUDE.md")
	before := "# Claude rules\n\n- 先查证再动手。\n"
	if err := os.WriteFile(claude, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	item := newRuleReportItem("", collide.RuleTargetUnresolved, false, "")
	item.BaseHash = ""
	item.Patched = newRuleText + "\n"
	report := writeReport(t, home, item)

	out, _, err := runCLI(t, "apply", "--report", report, "--yes")
	if err == nil || !strings.Contains(out, "--rule-target") {
		t.Fatalf("unresolved target must refuse with instructions: err=%v out=%s", err, out)
	}
	out, errOut, err := runCLI(t, "apply", "--report", report, "--yes", "--rule-target", claude)
	if err != nil {
		t.Fatalf("apply with reviewer target: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(claude)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), before) || !strings.Contains(string(written), newRuleText) {
		t.Fatalf("reviewer-selected file not appended correctly:\n%s", written)
	}
}

// The gatekeeper is the first duplicate check; apply repeats it because a
// hand-written or stale report must not be able to append the same rule twice.
// With E1/E2 the refusal is deliberately a pure-repeat verdict: an upgrade must
// declare supersedes rather than smuggling a second copy into the file.
func TestApplyNewRuleRefusesDuplicateInTarget(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	before := "# Project rules\n\n" + newRuleText + "\n"
	if err := os.WriteFile(agents, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	report := writeReport(t, home, newRuleReportItem(agents, collide.RuleTargetAgents, true, before))

	out, _, err := runCLI(t, "apply", "--report", report, "--yes")
	if err == nil || !strings.Contains(out, "already carries this rule") || !strings.Contains(out, "pure repeats are refused") {
		t.Fatalf("duplicate must refuse as a pure repeat: err=%v out=%s", err, out)
	}
	after, _ := os.ReadFile(agents)
	if string(after) != before {
		t.Fatal("duplicate refusal modified the file")
	}
}

func TestApplyTwoNewRulesShareOneTargetWithoutLosingEither(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	before := "# Project rules\n"
	if err := os.WriteFile(agents, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	first := newRuleReportItem(agents, collide.RuleTargetAgents, true, before)
	secondRule := "- 运行构建前先确认当前目录是项目根目录。"
	second := newRuleReportItem(agents, collide.RuleTargetAgents, true, before)
	second.NewRule = &collide.RuleProposal{Rule: secondRule}
	second.Patched = collide.AppendRule(before, secondRule)
	report := writeReport(t, home, first, second)

	out, errOut, err := runCLI(t, "apply", "--report", report, "--yes")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{newRuleText, secondRule} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("shared target lost %q:\n%s", want, written)
		}
	}
}

func rulesFileForSupersede(lines ...string) string {
	return "# Project rules\n\nHuman prose stays outside the owned block.\n\n" + collide.RulesSectionStart + "\n" + strings.Join(lines, "\n") + "\n" + collide.RulesSectionEnd + "\n\nTrailing notes.\n"
}

func supersedeReportItem(path string, base, oldPrefix, newRule string) collide.Accepted {
	item := newRuleReportItem(path, collide.RuleTargetAgents, true, base)
	item.NewRule = &collide.RuleProposal{Rule: newRule, Supersedes: oldPrefix}
	patched, ok := collide.ReplaceRule(base, oldPrefix, newRule)
	if !ok {
		panic("test fixture must build a valid replacement")
	}
	item.Patched = patched
	item.Diff = "--- a/rules:AGENTS.md\n+++ b/rules:AGENTS.md\n@@ -1,1 +1,1 @@\n-" + oldPrefix + "\n+" + newRule + "\n"
	return item
}

// A supersede apply is a one-line replacement inside the owned block. The
// transaction still backs up the whole file, so rollback restores v1 exactly
// rather than trying to inverse-edit a file a human may have touched later.
func TestApplyNewRuleSupersedesReplacesOldRuleAndRollbackRestoresIt(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	oldRule := "- 注意验证。"
	keepRule := "- 修改前先读取文件上下文。"
	upgrade := "- 用 ps aux 确认进程退出后再收工。"
	before := rulesFileForSupersede(oldRule, keepRule)
	if err := os.WriteFile(agents, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	report := writeReport(t, home, supersedeReportItem(agents, before, "- 注意验证", upgrade))

	out, errOut, err := runCLI(t, "apply", "--report", report, "--yes")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	want := rulesFileForSupersede(upgrade, keepRule)
	if string(written) != want {
		t.Fatalf("supersede wrote wrong bytes:\n--- got ---\n%s\n--- want ---\n%s", written, want)
	}
	if strings.Contains(string(written), oldRule) {
		t.Fatalf("old rule survived:\n%s", written)
	}
	if !strings.Contains(out, "supersedes:") || !strings.Contains(out, "→") {
		t.Fatalf("apply summary does not show the old → new upgrade:\n%s", out)
	}

	stamps := listBackupStamps(home)
	if len(stamps) == 0 {
		t.Fatal("supersede apply produced no rollback stamp")
	}
	out, errOut, err = runCLI(t, "rollback", stamps[len(stamps)-1])
	if err != nil {
		t.Fatalf("rollback: %v\n%s%s", err, out, errOut)
	}
	after, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Fatalf("rollback did not restore v1 exactly:\n%s", after)
	}
}

// A report whose lineage no longer locates must not write at all. This is the
// hand-edited-file failure mode beneath the hash check: even when a hand-written
// or stale report carries a matching base hash, replacement still re-verifies the
// exact rule line in the bytes it is about to change.
func TestApplyNewRuleSupersedesRefusesWhenOldRuleCannotBeLocated(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	before := rulesFileForSupersede("- 其他规则。")
	if err := os.WriteFile(agents, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	item := newRuleReportItem(agents, collide.RuleTargetAgents, true, before)
	item.NewRule = &collide.RuleProposal{Rule: "- 用 ps aux 确认进程退出后再收工。", Supersedes: "- 注意验证"}
	item.Patched = before
	report := writeReport(t, home, item)

	out, _, err := runCLI(t, "apply", "--report", report, "--yes")
	if err == nil || !strings.Contains(out, "no longer matches") {
		t.Fatalf("missing superseded rule must refuse safely: err=%v out=%s", err, out)
	}
	after, _ := os.ReadFile(agents)
	if string(after) != before {
		t.Fatalf("failed locate modified the file:\n%s", after)
	}
}

// The ordinary drift hash is still the first line of defence for a human edit:
// the apply run refuses rather than replacing a rule in bytes the reviewer did
// not read.
func TestApplyNewRuleSupersedesRefusesWhenFileDrifted(t *testing.T) {
	home := setupHome(t)
	project := t.TempDir()
	agents := filepath.Join(project, "AGENTS.md")
	oldRule := "- 注意验证。"
	before := rulesFileForSupersede(oldRule)
	report := writeReport(t, home, supersedeReportItem(agents, before, "- 注意验证", "- 用 ps aux 确认进程退出后再收工。"))
	drifted := before + "\nhuman edit after the report\n"
	if err := os.WriteFile(agents, []byte(drifted), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, "apply", "--report", report, "--yes")
	if err == nil || !strings.Contains(out, "target changed since the report") {
		t.Fatalf("drifted target must refuse: err=%v out=%s", err, out)
	}
	after, _ := os.ReadFile(agents)
	if string(after) != drifted {
		t.Fatal("drift refusal modified the human-edited file")
	}
}
