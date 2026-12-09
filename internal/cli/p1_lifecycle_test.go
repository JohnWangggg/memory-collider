package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func TestBenchmarkUpstreamNeverCompilesToTargets(t *testing.T) {
	home := t.TempDir()
	targetPath := filepath.Join(home, "AGENTS.md")
	if err := os.WriteFile(targetPath, []byte("# Baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Version: config.Version,
		Upstreams: []config.Upstream{
			{Name: "pstack", Type: "local_dir", Path: "/tmp/pstack", Role: config.UpstreamRoleBenchmark},
		},
		Scopes: config.Scopes{
			Global: config.Scope{
				Targets: []config.Target{{Type: "agents_md", Path: targetPath}},
			},
		},
	}

	benchSkill := skill.Skill{
		Name:        "benchmark-only-playbook",
		Scope:       "global",
		Upstream:    "pstack",
		Description: "External benchmark methodology.",
		Base:        "---\nname: benchmark-only-playbook\ndescription: External benchmark methodology.\n---\n# Playbook\n- Step 1\n",
		Body:        "# Playbook\n- Step 1\n",
		HasLocal:    false,
	}

	tx := newTransaction(home, false)
	rows, err := installSkills(cfg, []skill.Skill{benchSkill}, tx)
	if err != nil {
		t.Fatalf("installSkills: %v", err)
	}
	if err := tx.commit(); err != nil {
		t.Fatalf("tx.commit: %v", err)
	}
	if len(rows) != 1 || rows[0].Action != "skip" {
		t.Fatalf("expected benchmark upstream skill to be skipped, got %+v", rows)
	}
	got, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# Baseline\n" {
		t.Fatalf("benchmark upstream polluted target file %s:\n%s", targetPath, string(got))
	}
}

func TestConfigValidatesUpstreamRoles(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.Upstreams = []config.Upstream{
		{Name: "good-bench", Type: "local_dir", Path: "/tmp/a", Role: "benchmark"},
		{Name: "good-pilot", Type: "local_dir", Path: "/tmp/b", Role: "pilot"},
		{Name: "bad-role", Type: "local_dir", Path: "/tmp/c", Role: "bulk_dump"},
	}
	problems := cfg.Validate()
	foundRoleErr := false
	for _, p := range problems {
		if p.Severity == config.SeverityError && p.Field == "upstreams[2].role" {
			foundRoleErr = true
		}
	}
	if !foundRoleErr {
		t.Fatalf("expected SeverityError for unknown upstream role, got %+v", problems)
	}
}
