package compile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func skillFixture(body string) skill.Skill {
	return skill.Skill{
		Name:        "systematic-debugging",
		Scope:       "global",
		Description: "Debug by evidence, not by guessing",
		Tags:        []string{"debugging"},
		Body:        body,
		HasLocal:    true,
	}
}

func TestSkillDirPlanValidatesFrontmatter(t *testing.T) {
	root := t.TempDir()
	target := config.ResolvedTarget{Target: config.Target{Type: "claude_code", Path: root}}
	plans, err := Plan(skillFixture("## Core Rules\n\n- Read the failing output.\n"), target)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionCreate {
		t.Fatalf("unexpected plans: %+v", plans)
	}
	if plans[0].Path != filepath.Join(root, "systematic-debugging", "SKILL.md") {
		t.Fatalf("wrong path: %s", plans[0].Path)
	}
	if err := ValidateFrontmatter(skillFixture("x")); err != nil {
		t.Fatalf("valid skill rejected: %v", err)
	}
	bad := skillFixture("x")
	bad.Name = "Not_Kebab"
	if err := ValidateFrontmatter(bad); err == nil {
		t.Fatal("a non-kebab name must be refused: harnesses will not load it")
	}
	noDesc := skillFixture("x")
	noDesc.Description = ""
	if err := ValidateFrontmatter(noDesc); err == nil {
		t.Fatal("a skill without description must be refused")
	}
}

func TestSymlinkedTargetIsSkippedNotOverwritten(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	target := config.ResolvedTarget{Target: config.Target{Type: "agents_standard", Path: root}}
	if err := os.WriteFile(filepath.Join(external, "SKILL.md"), []byte("cache copy\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.Symlink(external, filepath.Join(root, "systematic-debugging")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	plans, err := Plan(skillFixture("## Core Rules\n"), target)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip || !strings.Contains(plans[0].Detail, "external symlink") {
		t.Fatalf("an external symlink must be skipped: %+v", plans)
	}
	if plans[0].Content != nil {
		t.Fatal("a skip must carry no content")
	}
}

func TestFencedBlockOnlyRewritesItsOwnFence(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "AGENTS.md")
	handwritten := "# Project rules\n\n- Never force-push main.\n\n<!-- memory-collider:begin id=\"systematic-debugging\" hash=\"deadbeef\" -->\n### old\n<!-- memory-collider:end -->\n\n- Keep the changelog.\n"
	if err := os.WriteFile(path, []byte(handwritten), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	plans, err := Plan(skillFixture("## Core Rules\n\n- Read the failing output verbatim.\n"), config.ResolvedTarget{Target: config.Target{Type: "agents_md", Path: path, MaxTokens: 300}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	next := string(plans[0].Content)
	if plans[0].Action != ActionUpdate {
		t.Fatalf("expected update, got %s", plans[0].Action)
	}
	if !strings.HasPrefix(next, "# Project rules\n\n- Never force-push main.\n") || !strings.HasSuffix(next, "- Keep the changelog.\n") {
		t.Fatalf("text outside the fence was disturbed:\n%s", next)
	}
	if !strings.Contains(next, "Read the failing output verbatim") || strings.Contains(next, "### old") {
		t.Fatalf("fence body not replaced:\n%s", next)
	}
	if strings.Count(next, "memory-collider:begin") != 1 {
		t.Fatalf("block duplicated:\n%s", next)
	}
}

func TestFencedBlockAppendsAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "AGENTS.md")
	if err := os.WriteFile(path, []byte("# Rules\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	target := config.ResolvedTarget{Target: config.Target{Type: "agents_md", Path: path, MaxTokens: 300}}
	first, err := Plan(skillFixture("## Core Rules\n\n- Read the failing output.\n"), target)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if err := os.WriteFile(path, first[0].Content, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	second, err := Plan(skillFixture("## Core Rules\n\n- Read the failing output.\n"), target)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if second[0].Action != ActionSkip {
		t.Fatalf("recompiling identical content must be a skip, got %s", second[0].Action)
	}
}

func TestCursorRuleKeepsForeignFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "systematic-debugging.mdc")
	if err := os.WriteFile(path, []byte("---\ndescription: mine\n---\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	plans, err := Plan(skillFixture("## Core Rules\n"), config.ResolvedTarget{Target: config.Target{Type: "cursor", Path: root}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plans[0].Action != ActionSkip || !strings.Contains(plans[0].Detail, "managed_by") {
		t.Fatalf("an unmanaged .mdc must be left alone: %+v", plans)
	}

	owned := "---\ndescription: mine\nmanaged_by: memory-collider\n---\n"
	if err := os.WriteFile(path, []byte(owned), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	plans, err = Plan(skillFixture("## Core Rules\n\n- Read first.\n"), config.ResolvedTarget{Target: config.Target{Type: "cursor", Path: root}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	content := string(plans[0].Content)
	for _, want := range []string{"description:", "globs:", "alwaysApply: false", "managed_by: memory-collider", "Read first."} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q in:\n%s", want, content)
		}
	}
}

func TestBudgetTruncatesOnALineBoundary(t *testing.T) {
	long := skillFixture(strings.Repeat("- keep this rule short.\n", 200))
	plans, err := Plan(long, config.ResolvedTarget{Target: config.Target{Type: "agents_md", Path: filepath.Join(t.TempDir(), "AGENTS.md"), MaxTokens: 60}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	body := string(plans[0].Content)
	if strings.Count(body, "\n") > 40 {
		t.Fatalf("budget ignored:\n%s", body)
	}
	if !strings.Contains(body, "超出常驻上下文预算") {
		t.Fatalf("truncation must say where the rest lives:\n%s", body)
	}
	if strings.HasSuffix(body, "- ") || strings.Contains(body, "\n- \n") {
		t.Fatal("truncation cut mid-rule")
	}
}

// A SKILL.md that cites references/checklist.md is broken at the target if only
// the body lands there, so companion files must travel with it.
func TestCompanionFilesTravelWithTheSkill(t *testing.T) {
	root := t.TempDir()
	canonical := filepath.Join(root, "canonical", "global", "asset-skill")
	if err := os.MkdirAll(filepath.Join(canonical, "references"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: asset-skill\ndescription: Ships with files\n---\n\n# Asset Skill\n\nSee references/checklist.md.\n"
	if err := os.WriteFile(filepath.Join(canonical, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonical, "references", "checklist.md"), []byte("- tick\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, parsedBody, err := skill.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := skill.AttachLocal(filepath.Join(root), []skill.Skill{{
		Name: "asset-skill", Scope: "global", Base: body, Body: parsedBody,
		Description: meta.Description, Tags: meta.Tags,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 {
		t.Fatalf("skills = %d", len(loaded))
	}
	if loaded[0].Assets["references/checklist.md"].Body != "- tick\n" {
		t.Fatalf("assets = %v", loaded[0].Assets)
	}
	target := config.ResolvedTarget{Target: config.Target{Type: "claude_code", Path: filepath.Join(root, "out", "skills")}}
	plans, err := Plan(loaded[0], target)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, plan := range plans {
		paths = append(paths, filepath.ToSlash(plan.Path))
	}
	want := filepath.ToSlash(filepath.Join(root, "out", "skills", "asset-skill"))
	if !strings.Contains(strings.Join(paths, "\n"), want+"/SKILL.md") ||
		!strings.Contains(strings.Join(paths, "\n"), want+"/references/checklist.md") {
		t.Fatalf("plans = %v", paths)
	}
}

// The Agent Skills specification says: "Max 64 characters. Lowercase letters,
// numbers, and hyphens only. Must not start or end with a hyphen." The pattern
// used to forbid consecutive hyphens as well, so `my--skill` — a name the
// standard publishes and conforming clients load — was refused at compile time
// after being snapshotted happily.
func TestNameRuleMatchesTheSpecificationExactly(t *testing.T) {
	accepted := []string{
		"systematic-debugging",
		"my--skill",
		"a",
		"a--b--c",
		"a1-2b",
		strings.Repeat("a", 64),
	}
	for _, name := range accepted {
		candidate := skillFixture("x")
		candidate.Name = name
		if err := ValidateFrontmatter(candidate); err != nil {
			t.Fatalf("the specification allows %q, this refused it: %v", name, err)
		}
	}
	refused := map[string]string{
		"-foo":                  "starts with a hyphen",
		"foo-":                  "ends with a hyphen",
		"Foo":                   "uppercase",
		"foo_bar":               "underscore",
		"foo bar":               "space",
		"foo/bar":               "path separator",
		strings.Repeat("a", 65): "over 64 characters",
		"":                      "empty",
	}
	for name, why := range refused {
		candidate := skillFixture("x")
		candidate.Name = name
		if err := ValidateFrontmatter(candidate); err == nil {
			t.Fatalf("%q must be refused (%s)", name, why)
		}
	}
}

// The specification caps compatibility at 500 characters. A skill that exceeds it
// is dropped by conforming clients, so compiling one would move a broken file into
// someone else's tree and tell nobody why it stopped loading.
func TestCompatibilityBoundIsEnforced(t *testing.T) {
	fits := skillFixture("x")
	fits.Compatibility = strings.Repeat("a", 500)
	if err := ValidateFrontmatter(fits); err != nil {
		t.Fatalf("500 characters is the limit, not over it: %v", err)
	}
	over := skillFixture("x")
	over.Compatibility = strings.Repeat("a", 501)
	err := ValidateFrontmatter(over)
	if err == nil {
		t.Fatal("501 characters must be refused")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "agentskills.io/specification") {
		t.Fatalf("the refusal must name the bound and its source: %v", err)
	}
	// Optional means optional: an absent note compiles.
	if err := ValidateFrontmatter(skillFixture("x")); err != nil {
		t.Fatalf("a skill without compatibility must compile: %v", err)
	}
}

// PendingDrift is the number `collider status` prints and `collider apply` acts on,
// so its rule has to be pinned rather than inferred from two call sites agreeing: a
// refusal is not pending work (apply names it when it tries), and a skip is not
// either (the file is already right or the link is not ours to follow).
func TestPendingDriftCountsOnlyWhatACompileWouldWrite(t *testing.T) {
	root := t.TempDir()
	target := config.ResolvedTarget{Target: config.Target{Type: "claude_code", Path: root}}
	entry := skillFixture("## Core Rules\n\n- Read the failing output.\n")

	drift, err := PendingDrift(entry, []config.ResolvedTarget{target})
	if err != nil {
		t.Fatalf("pending drift: %v", err)
	}
	if drift != 1 {
		t.Fatalf("a missing target is one file to write, got %d", drift)
	}

	// An unsafe companion comes from a fetched upstream and cannot be written; it is
	// a refusal, not pending work — counting it would print a number no run can fix.
	unsafe := skillFixture("## Core Rules\n\n- Read the failing output.\n")
	unsafe.Assets = skill.AssetSet{"../escape.md": {Body: "x", Mode: 0o644}}
	drift, err = PendingDrift(unsafe, []config.ResolvedTarget{target})
	if err != nil {
		t.Fatalf("pending drift: %v", err)
	}
	if drift != 0 {
		t.Fatalf("a refusal is not pending work, counted %d", drift)
	}
}
