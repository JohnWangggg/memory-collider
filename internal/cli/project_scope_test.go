package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// addProjectTarget appends a project scope to the test config. It rewrites the file
// through config.Marshal for the same reason remoteConfig does: a textual edit can
// leave a literal api_key behind, which the remote validator rejects.
func addProjectTarget(t *testing.T, home, id, root string, targets ...config.Target) {
	t.Helper()
	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg config.Config
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	cfg.Scopes.Projects = append(cfg.Scopes.Projects, config.ProjectScope{ID: id, Root: root, Targets: targets})
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func loadTestConfig(t *testing.T, home string) *config.Config {
	t.Helper()
	cfg, err := config.Load(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// The bug this covers: a project target written as "./AGENTS.md" resolved against
// the directory `collider` was started in, so a project rule could land in the wrong
// repository — or in none.
func TestProjectTargetResolvesInsideItsRepositoryNotTheCwd(t *testing.T) {
	home := setupHome(t)
	repo := filepath.Join(t.TempDir(), "crawler")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	addProjectTarget(t, home, "crawler", repo,
		config.Target{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300})

	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source, "--scope", "project:crawler"); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatalf("the project target must be written inside %s: %v", repo, err)
	}
	// The global ends are untouched: project-only skills must not leak upward.
	for _, path := range []string{
		filepath.Join(home, "out", "agents", "skills", "my-debug", "SKILL.md"),
		filepath.Join(home, "out", "AGENTS.md"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("a project skill leaked to the global end %s", path)
		}
	}
}

func TestGlobalSkillReachesEveryProjectButProjectSkillStaysHome(t *testing.T) {
	home := setupHome(t)
	repoA := filepath.Join(t.TempDir(), "alpha")
	repoB := filepath.Join(t.TempDir(), "beta")
	for _, repo := range []string{repoA, repoB} {
		if err := os.MkdirAll(repo, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", repo, err)
		}
	}
	addProjectTarget(t, home, "alpha", repoA, config.Target{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300})
	addProjectTarget(t, home, "beta", repoB, config.Target{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300})

	cfg := loadTestConfig(t, home)
	globalTargets := scopeTargets(cfg, "global")
	projectTargets := scopeTargets(cfg, "project:alpha")
	if len(globalTargets) == 0 {
		t.Fatal("a global skill must have at least one destination")
	}
	for _, target := range globalTargets {
		if target.Scope != "global" {
			t.Fatalf("a global skill was offered a %s destination", target.Scope)
		}
	}
	scopes := map[string]bool{}
	for _, target := range projectTargets {
		scopes[target.Scope] = true
	}
	if len(scopes) != 1 || !scopes["project:alpha"] {
		t.Fatalf("a project skill may only reach its own project, got %+v", scopes)
	}
	if scopes["project:beta"] {
		t.Fatal("alpha's skills must not be compiled into beta")
	}
}

func TestStatusShowsScopesAndReviewLedger(t *testing.T) {
	home := setupHome(t)
	repo := filepath.Join(t.TempDir(), "crawler")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	addProjectTarget(t, home, "crawler", repo, config.Target{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300})
	if err := os.MkdirAll(filepath.Join(home, "canonical", "projects", "crawler", "crawler-debug"), 0o700); err != nil {
		t.Fatalf("mkdir canonical: %v", err)
	}

	if _, _, err := runCLI(t, "ignore", "crawler-debug:missing_guardrail", "--reason", "handled", "--project", repo); err != nil {
		t.Fatalf("ignore: %v", err)
	}

	out, _, err := runCLI(t, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{
		"Canonical global skills",
		"Canonical project:crawler skills (1)",
		"project:crawler",
		"Review ignores: 1 in force",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status must report %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Targets (2 global)") {
		t.Fatalf("a project target must not be counted as global:\n%s", out)
	}
}
