package compile

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func TestManualInvocationSkillRefusedOnAlwaysOnTargets(t *testing.T) {
	dir := t.TempDir()
	raw := "---\nname: manual-release\ndescription: Run explicit release checklist on demand.\ndisable-model-invocation: true\n---\n\n# Manual Release\n\n- Verify changelog.\n"
	meta, body, err := skill.Parse(raw)
	if err != nil {
		t.Fatalf("skill.Parse: %v", err)
	}
	if !meta.DisableModelInvocation {
		t.Fatalf("expected DisableModelInvocation=true from frontmatter")
	}
	sk := skill.Skill{
		Name:        meta.Name,
		Scope:       "global",
		Description: meta.Description,
		Local:       raw,
		Body:        body,
		HasLocal:    true,
	}.WithFrontmatter(meta)

	// 1. Always-on agents_md target MUST refuse rather than silently inlining body.
	agentsTarget := config.ResolvedTarget{
		Target: config.Target{Type: "agents_md", Path: filepath.Join(dir, "AGENTS.md")},
		Scope:  "global",
	}
	plans, err := Plan(sk, agentsTarget)
	if err != nil {
		t.Fatalf("Plan(agents_md): %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionRefuse || !strings.Contains(plans[0].Detail, "disable-model-invocation") {
		t.Fatalf("agents_md must refuse manual-invocation skill with named reason, got %+v", plans)
	}

	// 2. Always-on cursor target MUST refuse rather than stripping the flag and setting globs: ["**/*"].
	cursorTarget := config.ResolvedTarget{
		Target: config.Target{Type: "cursor", Path: filepath.Join(dir, ".cursor", "rules")},
		Scope:  "global",
	}
	plans, err = Plan(sk, cursorTarget)
	if err != nil {
		t.Fatalf("Plan(cursor): %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionRefuse || !strings.Contains(plans[0].Detail, "disable-model-invocation") {
		t.Fatalf("cursor must refuse manual-invocation skill with named reason, got %+v", plans)
	}

	// 3. Skill-dir target (claude_code) preserves SKILL.md verbatim including disable-model-invocation: true.
	claudeTarget := config.ResolvedTarget{
		Target: config.Target{Type: "claude_code", Path: filepath.Join(dir, ".claude", "skills")},
		Scope:  "global",
	}
	plans, err = Plan(sk, claudeTarget)
	if err != nil {
		t.Fatalf("Plan(claude_code): %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionCreate || !strings.Contains(string(plans[0].Content), "disable-model-invocation: true") {
		t.Fatalf("claude_code skill-dir target should preserve manual-invocation skill, got %+v", plans)
	}
}
