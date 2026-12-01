package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/trial"
)

// writeSurface writes one project AGENTS.md with the given bullets inside the
// rules block, mirroring what adoption produces.
func writeSurface(t *testing.T, root string, bullets []string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# Project\n\n<!-- memory-collider-rules:start -->\n"
	for _, b := range bullets {
		body += "- " + b + "\n"
	}
	body += "<!-- memory-collider-rules:end -->\n"
	path := filepath.Join(root, "AGENTS.md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBudgetWarningFires(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "proj")
	var bullets []string
	for i := 0; i < budgetWarnInstructions+5; i++ {
		// Directive-shaped filler: the extraction filter drops non-directive
		// bullets, and the budget counts instructions, not reference data.
		bullets = append(bullets, "always verify the workflow invariant number "+strings.Repeat("x", 10)+" before acting")
	}
	path := writeSurface(t, project, bullets)
	if err := trial.Append(home, trialRow("added", path)); err != nil {
		t.Fatal(err)
	}
	digest := ruleHealthPass(home, os.Stderr)
	found := false
	for _, line := range digest {
		if strings.HasPrefix(line, "budget:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a budget warning, got %v", digest)
	}
}

func TestBudgetQuietBelowThreshold(t *testing.T) {
	home := t.TempDir()
	path := writeSurface(t, filepath.Join(home, "proj"), []string{"verify before acting, always and in every project context"})
	if err := trial.Append(home, trialRow("added", path)); err != nil {
		t.Fatal(err)
	}
	for _, line := range ruleHealthPass(home, os.Stderr) {
		if strings.HasPrefix(line, "budget:") {
			t.Fatalf("unexpected budget warning: %s", line)
		}
	}
}

func TestConsolidationFindsNearDuplicate(t *testing.T) {
	home := t.TempDir()
	twin := []string{
		"质量门仅在正样本为 0 时硬停，样本偏少可软通过并用历史数据生成草稿。",
		"指纹质量门仅在正样本为 0 时硬停；样本偏少可软通过，并用历史数据生成草稿",
	}
	path := writeSurface(t, filepath.Join(home, "proj"), twin)
	if err := trial.Append(home, trialRow("added", path)); err != nil {
		t.Fatal(err)
	}
	digest := ruleHealthPass(home, os.Stderr)
	found := false
	for _, line := range digest {
		if strings.Contains(line, "merge candidate") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a merge candidate, got %v", digest)
	}
}

func TestConsolidationIgnoresDistinctRules(t *testing.T) {
	home := t.TempDir()
	path := writeSurface(t, filepath.Join(home, "proj"), []string{
		"提交前必须运行完整测试套件并确认全部通过方可继续。",
		"生图素材必须使用从网络上找到的图片而不要自行生成。",
	})
	if err := trial.Append(home, trialRow("added", path)); err != nil {
		t.Fatal(err)
	}
	for _, line := range ruleHealthPass(home, os.Stderr) {
		if strings.Contains(line, "merge candidate") {
			t.Fatalf("false positive merge candidate: %s", line)
		}
	}
}

func TestCrossProjectPairLabelledAsGlobalCandidate(t *testing.T) {
	home := t.TempDir()
	rule := "迁移任何数据库或分类目录前先全量备份原目录再动手操作。"
	pa := writeSurface(t, filepath.Join(home, "proj-a"), []string{rule})
	pb := writeSurface(t, filepath.Join(home, "proj-b"), []string{rule + "。"})
	for _, p := range []string{pa, pb} {
		if err := trial.Append(home, trialRow("added", p)); err != nil {
			t.Fatal(err)
		}
	}
	digest := ruleHealthPass(home, os.Stderr)
	found := false
	for _, line := range digest {
		if strings.Contains(line, "cross-project lesson") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a cross-project lesson recommendation, got %v", digest)
	}
}

// trialRow records the rule's file in the ledger so surface discovery finds it.
func trialRow(action, path string) trial.Row {
	return trial.Row{Action: action, RuleText: "placeholder rule text for discovery", Skill: path}
}
