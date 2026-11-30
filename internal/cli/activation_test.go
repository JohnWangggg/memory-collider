package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeHarnessSkill plants one SKILL.md in a skills directory the way any tool
// (not only Memory Collider) would: the activation layer does not care who wrote it.
func writeHarnessSkill(t *testing.T, skillsDir, name, description, whenToUse string) {
	t.Helper()
	dir := filepath.Join(skillsDir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n"
	if whenToUse != "" {
		content += "when_to_use: " + whenToUse + "\n"
	}
	content += "---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestActivationBudgetMeasuresEverySurfacedSkill(t *testing.T) {
	home := setupHome(t)
	claudeDir := filepath.Join(home, "out", "claude", "skills")
	writeHarnessSkill(t, claudeDir, "alpha", strings.Repeat("a", 100), "")
	writeHarnessSkill(t, claudeDir, "beta", strings.Repeat("b", 200), strings.Repeat("c", 50))

	out, _, err := runCLI(t, "status", "--activation-budget")
	if err != nil {
		t.Fatalf("status --activation-budget: %v\n%s", err, out)
	}
	// beta is 100+150=250 chars... no: 200+50. alpha is 100. Largest first.
	if !strings.Contains(out, ": 350 / 15000 chars") {
		t.Fatalf("total must count description+when_to_use:\n%s", out)
	}
	beta := strings.Index(out, "beta")
	alpha := strings.Index(out, "alpha")
	if beta < 0 || alpha < 0 || beta > alpha {
		t.Fatalf("table must sort largest first:\n%s", out)
	}
	if !strings.Contains(out, "within budget") {
		t.Fatalf("a small install must be within budget:\n%s", out)
	}
	if strings.Contains(out, "beyond budget") {
		t.Fatalf("nothing may be marked beyond budget here:\n%s", out)
	}
}

func TestActivationBudgetWarnsWhatWouldNeverActivate(t *testing.T) {
	home := setupHome(t)
	claudeDir := filepath.Join(home, "out", "claude", "skills")
	// Directory order is alphabetical: the early skill eats the budget, the late
	// one is the casualty. That inversion is the point of the measurement.
	writeHarnessSkill(t, claudeDir, "aaa-big", strings.Repeat("x", 14000), "")
	writeHarnessSkill(t, claudeDir, "zzz-small", strings.Repeat("y", 2000), "")

	out, _, err := runCLI(t, "status", "--activation-budget")
	if err != nil {
		t.Fatalf("over budget must warn in output, not fail the command: %v\n%s", err, out)
	}
	if !strings.Contains(out, "OVER BUDGET by 1000 chars") {
		t.Fatalf("missing overage line:\n%s", out)
	}
	if !strings.Contains(out, "never activate: zzz-small") {
		t.Fatalf("the skill past the cutoff must be named:\n%s", out)
	}
	if !strings.Contains(out, "platform-internal") {
		t.Fatalf("the ordering assumption must be stated:\n%s", out)
	}
}

func TestActivationBudgetFlagsWastefulDescriptions(t *testing.T) {
	home := setupHome(t)
	claudeDir := filepath.Join(home, "out", "claude", "skills")
	writeHarnessSkill(t, claudeDir, "verbose", strings.Repeat("v", 1100), "")

	out, _, err := runCLI(t, "status", "--activation-budget")
	if err != nil {
		t.Fatalf("status --activation-budget: %v\n%s", err, out)
	}
	if !strings.Contains(out, "verbose (1100 chars)") {
		t.Fatalf("the wasteful description must be named with its size:\n%s", out)
	}
	if !strings.Contains(out, "1536") {
		t.Fatalf("the truncation ceiling must be mentioned:\n%s", out)
	}
}

func TestActivationBudgetMeasuresExternalSymlinksWithWarning(t *testing.T) {
	home := setupHome(t)
	claudeDir := filepath.Join(home, "out", "claude", "skills")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeHarnessSkill(t, claudeDir, "real-skill", "short", "")
	// Another tool's checkout, linked in: the WRITE policy says it is not ours,
	// but the harness surfaces it all the same — measurement follows reality.
	external := filepath.Join(t.TempDir(), "elsewhere")
	writeHarnessSkill(t, filepath.Dir(external), filepath.Base(external), strings.Repeat("e", 500), "")
	if err := os.Symlink(external, filepath.Join(claudeDir, "linked-skill")); err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, "status", "--activation-budget")
	if err != nil {
		t.Fatalf("status --activation-budget: %v\n%s", err, out)
	}
	if !strings.Contains(out, "measured (the harness surfaces it) but not writable") {
		t.Fatalf("the measured symlink must produce a warning:\n%s", out)
	}
	// 500 chars of symlinked description plus 5 of the real skill: both count.
	if !strings.Contains(out, ": 505 / 15000") {
		t.Fatalf("the symlinked skill must be measured too:\n%s", out)
	}
}

func TestActivationBudgetScansProjectSkillsOnRequest(t *testing.T) {
	setupHome(t)
	project := t.TempDir()
	writeHarnessSkill(t, filepath.Join(project, ".claude", "skills"), "proj-skill", strings.Repeat("p", 300), "")

	out, _, err := runCLI(t, "status", "--activation-budget", "--project", project)
	if err != nil {
		t.Fatalf("status --activation-budget --project: %v\n%s", err, out)
	}
	if !strings.Contains(out, "proj-skill") {
		t.Fatalf("project-level skills must be scanned with --project:\n%s", out)
	}

	out, _, err = runCLI(t, "status", "--activation-budget")
	if err != nil {
		t.Fatalf("status --activation-budget: %v\n%s", err, out)
	}
	if strings.Contains(out, "proj-skill") {
		t.Fatalf("without --project a repository skill must stay out of the user-level budget:\n%s", out)
	}
}
