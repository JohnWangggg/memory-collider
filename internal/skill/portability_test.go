package skill

import (
	"strings"
	"testing"
)

func TestAnalyzePackMultiTierFixture(t *testing.T) {
	pack := []Skill{
		{
			Name: "orchestrator-hub",
			Base: `---
name: orchestrator-hub
description: Multi-tier engineering orchestrator.
---
# Orchestrator
First follow [verification](../leaf-verification/SKILL.md), then invoke ` + "`leaf-security`" + `.
Delegate reviews to ../agents/code-reviewer.md and check .cursor/skills/custom/SKILL.md or plugin:host-linter.
`,
		},
		{
			Name: "leaf-verification",
			Base: `---
name: leaf-verification
description: Standalone verification checklist.
---
# Verification
- Run automated tests before reporting done.
`,
		},
		{
			Name: "leaf-security",
			Base: `---
name: leaf-security
description: Standalone security checklist.
---
# Security
- Redact secrets before remote calls.
`,
		},
		{
			Name: "cursor-coupled-leaf",
			Base: `---
name: cursor-coupled-leaf
description: Rules coupled to Cursor paths.
---
# Cursor Notes
Edit .cursor/rules/style.mdc and CLAUDE.md directly.
`,
		},
	}

	graph := AnalyzePack(pack)

	// 1. Hub vs standalone leaf classification.
	if len(graph.Hubs) != 1 || graph.Hubs[0] != "orchestrator-hub" {
		t.Fatalf("expected Hubs=[orchestrator-hub], got %v", graph.Hubs)
	}
	if len(graph.Leaves) != 3 {
		t.Fatalf("expected 3 standalone leaves, got %v", graph.Leaves)
	}

	// 2. Dependency edges from hub to sibling leaf skills.
	edges := graph.Edges["orchestrator-hub"]
	if len(edges) != 2 || edges[0] != "leaf-security" || edges[1] != "leaf-verification" {
		t.Fatalf("expected edges [leaf-security leaf-verification], got %v", edges)
	}

	// 3. Companion directory dependency captured.
	hubRep := graph.Nodes["orchestrator-hub"]
	foundAgentDep := false
	for _, d := range hubRep.Dependencies {
		if d.Kind == "companion_dir" && d.Target == "agents/code-reviewer.md" {
			foundAgentDep = true
		}
	}
	if !foundAgentDep {
		t.Fatalf("expected companion_dir dependency agents/code-reviewer.md, got %+v", hubRep.Dependencies)
	}

	// 4. Harness & plugin coupling markers flagged on both coupled skills.
	if len(graph.CoupledSkills) != 2 || graph.CoupledSkills[0] != "cursor-coupled-leaf" || graph.CoupledSkills[1] != "orchestrator-hub" {
		t.Fatalf("expected CoupledSkills=[cursor-coupled-leaf orchestrator-hub], got %v", graph.CoupledSkills)
	}

	// 5. Adoption check warns when adopting hub without its sibling dependencies.
	checked := CheckAdoptionDependencies(hubRep, map[string]bool{"leaf-verification": true}, nil)
	if len(checked.MissingDependencies) != 2 {
		t.Fatalf("expected 2 missing deps (leaf-security + agents/code-reviewer.md), got %v", checked.MissingDependencies)
	}
	joinedWarn := strings.Join(checked.Warnings, "\n")
	if !strings.Contains(joinedWarn, "leaf-security") || !strings.Contains(joinedWarn, "preserve:begin") {
		t.Fatalf("expected actionable missing-dep and preserve-zone warnings, got:\n%s", joinedWarn)
	}
}
