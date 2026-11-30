package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

const globalRuleText = "- 收工前必须用可观测证据验证结果，禁止仅凭推测宣布完成。"

func globalRuleReportItem(path, base string, exists bool) collide.Accepted {
	item := collide.Accepted{
		Candidate: collide.Candidate{
			SkillName:     "project-rules",
			CollisionType: "new_rule",
			Confidence:    0.92,
			NewRule:       &collide.RuleProposal{Rule: globalRuleText, Scope: collide.RuleScopeGlobal},
			EvidenceRefs:  []collide.EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: "先看日志再动手"}},
		},
		Path:             path,
		RuleTarget:       collide.RuleTargetGlobal,
		RuleTargetExists: exists,
		Patched:          collide.AppendRule(base, globalRuleText),
	}
	if exists {
		item.BaseHash = hashText(base)
	}
	return item
}

// 设计规格 §11 落点勘察: the user-level CLAUDE.md carries a magpie-managed
// section, and the Memory Collider block must land outside it. The correctness
// argument is the append-at-end placement — the block has to sit after every
// existing byte, and the magpie span has to keep exactly its own bytes.
func TestApplyGlobalRuleLandsOutsideMagpieSection(t *testing.T) {
	home := setupHome(t)
	global := filepath.Join(t.TempDir(), "CLAUDE.md")
	before := "@RTK.md\n\n<!-- magpie:begin · written by magpie from its Library -->\n# magpie managed prose\n<!-- magpie:end -->\n"
	if err := os.WriteFile(global, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	report := writeReport(t, home, globalRuleReportItem(global, before, true))

	out, errOut, err := runCLI(t, "apply", "--report", report, "--yes")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	text := string(written)
	if !strings.Contains(text, collide.RulesSectionStart) || !strings.Contains(text, globalRuleText) {
		t.Fatalf("rule block missing:\n%s", text)
	}
	magpieBegin := strings.Index(text, "<!-- magpie:begin")
	magpieEnd := strings.Index(text, "<!-- magpie:end -->")
	blockStart := strings.Index(text, collide.RulesSectionStart)
	if magpieBegin < 0 || magpieEnd < 0 {
		t.Fatalf("magpie section damaged:\n%s", text)
	}
	if blockStart < magpieEnd {
		t.Fatalf("memory-collider block landed inside or before the magpie section:\n%s", text)
	}
	// The magpie span itself must be byte-identical: the whole point of the
	// placement rule is that collider never edits what magpie owns.
	spanBefore := before[magpieBeginIndex(before) : strings.Index(before, "<!-- magpie:end -->")+len("<!-- magpie:end -->")]
	spanAfter := text[magpieBegin : magpieEnd+len("<!-- magpie:end -->")]
	if spanBefore != spanAfter {
		t.Fatalf("magpie span changed:\nbefore: %q\nafter:  %q", spanBefore, spanAfter)
	}
	// 设计规格 §11 反滥用: the non-interactive output must carry the warning,
	// because a --yes run is the one nobody reviews on screen.
	if !strings.Contains(out, "所有项目") {
		t.Fatalf("apply output missing the global warning:\n%s", out)
	}
	if !strings.Contains(out, "⚠") {
		t.Fatalf("apply output missing the prominence marker:\n%s", out)
	}

	// Rollback is the same file-level mechanism as project rules: exact bytes
	// back, magpie section and all.
	stamps := listBackupStamps(home)
	if len(stamps) == 0 {
		t.Fatal("apply produced no rollback stamp")
	}
	if _, _, err := runCLI(t, "rollback", stamps[len(stamps)-1]); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	after, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Fatalf("rollback did not restore exact bytes:\n%s", after)
	}
}

func magpieBeginIndex(text string) int {
	return strings.Index(text, "<!-- magpie:begin")
}

// A missing global file is a create, same as a missing project AGENTS.md —
// rollback then removes the file rather than leaving an empty one behind.
func TestApplyGlobalRuleCreatesFileAndRollbackRemovesIt(t *testing.T) {
	home := setupHome(t)
	global := filepath.Join(t.TempDir(), "CLAUDE.md")
	item := globalRuleReportItem(global, "", false)
	report := writeReport(t, home, item)

	if _, _, err := runCLI(t, "apply", "--report", report, "--yes"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	written, err := os.ReadFile(global)
	if err != nil {
		t.Fatalf("global file not created: %v", err)
	}
	if !strings.Contains(string(written), globalRuleText) {
		t.Fatalf("created file missing the rule:\n%s", written)
	}
	stamps := listBackupStamps(home)
	if _, _, err := runCLI(t, "rollback", stamps[len(stamps)-1]); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(global); !os.IsNotExist(err) {
		t.Fatalf("created global file should be removed, stat err=%v", err)
	}
}

// The markdown report is the surface a reviewer diffs in a terminal: the global
// warning must be in it, not only in the JSON.
func TestGlobalRuleMarkdownCarriesWarning(t *testing.T) {
	report := collide.Report{
		Version: "1",
		Accepted: []collide.Accepted{
			globalRuleReportItem("/x/CLAUDE.md", "", false),
		},
	}
	markdown := report.Markdown()
	if !strings.Contains(markdown, "⚠ 此规则将影响所有项目") {
		t.Fatalf("markdown missing the global warning:\n%s", markdown)
	}
}
