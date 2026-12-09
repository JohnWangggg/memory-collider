package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/skill"
)

func TestAdoptCompositeHubWarnsOnMissingDependenciesAndCoupling(t *testing.T) {
	home := setupHome(t)
	hubDir := filepath.Join(home, "staging", "release-hub")
	if err := os.MkdirAll(hubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hubMD := `---
name: release-hub
description: Composite release orchestrator referencing sibling skills.
---
# Release Hub
- Follow [security-check](../leaf-security/SKILL.md) before tagging.
- Verify .cursor/skills/release-helper/SKILL.md is installed.
`
	hubPath := filepath.Join(hubDir, "SKILL.md")
	if err := os.WriteFile(hubPath, []byte(hubMD), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. JSON mode returns structured portability findings.
	stdout, _, err := runCLIForTest("--home", home, "adopt", hubPath, "--dry-run", "--json")
	if err != nil {
		t.Fatalf("adopt --dry-run --json failed: %v", err)
	}
	var payload struct {
		Skill       string                  `json:"skill"`
		Portability skill.PortabilityReport `json:"portability"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid adopt JSON: %v\n%s", err, stdout)
	}
	if payload.Portability.Classification != skill.KindCompositeHub {
		t.Fatalf("classification = %q, want %q", payload.Portability.Classification, skill.KindCompositeHub)
	}
	if len(payload.Portability.MissingDependencies) != 1 || payload.Portability.MissingDependencies[0] != "leaf-security" {
		t.Fatalf("missing_dependencies = %v, want [leaf-security]", payload.Portability.MissingDependencies)
	}
	if len(payload.Portability.CouplingMarkers) != 1 || payload.Portability.CouplingMarkers[0].Harness != "cursor" {
		t.Fatalf("coupling_markers = %+v, want cursor marker", payload.Portability.CouplingMarkers)
	}
	if len(payload.Portability.Warnings) < 2 {
		t.Fatalf("expected >= 2 actionable warnings, got %v", payload.Portability.Warnings)
	}

	// 2. Human mode prints actionable warnings on stderr.
	_, stderr, err := runCLIForTest("--home", home, "adopt", hubPath, "--dry-run")
	if err != nil {
		t.Fatalf("adopt --dry-run failed: %v", err)
	}
	if !strings.Contains(stderr, "leaf-security") || !strings.Contains(stderr, "cursor") {
		t.Fatalf("expected missing sibling and cursor coupling warnings on stderr, got:\n%s", stderr)
	}
}
