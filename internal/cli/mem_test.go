package cli

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/binding"
	"github.com/johnwangggg/memory-collider/internal/collide"
)

func collisionWith(actions collide.MemActions) collide.Accepted {
	return collide.Accepted{
		Candidate: collide.Candidate{
			SkillName: "my-debug", CollisionType: "missing_guardrail", Confidence: 0.9,
			MemActions: actions,
		},
		Path: "/tmp/canonical/my-debug/SKILL.md",
	}
}

func TestPlanMemActionsUsesTheBindingNotTheModel(t *testing.T) {
	table := &binding.Table{Version: "1", Bindings: []binding.Binding{
		{Skill: "my-debug", Scope: "global", MemID: "skill_bound01"},
	}}
	items := []collide.Accepted{collisionWith(collide.MemActions{
		SkillID:            "skill_someoneelse",
		ProposeImprovement: "Add a rollback step.",
		SuggestCheck:       &collide.SuggestCheck{Task: "delete a column", MustInclude: "backfill"},
	})}

	plans, warnings := planMemActions(table, items, "")
	if len(warnings) != 0 {
		t.Fatalf("a bound skill must not warn: %v", warnings)
	}
	if len(plans) != 2 {
		t.Fatalf("expected improve + suggest, got %d", len(plans))
	}
	for _, plan := range plans {
		if plan.SkillID != "skill_bound01" {
			t.Fatalf("the model's skill id must never be used: %+v", plan.Payload)
		}
	}
	if plans[0].Action != "propose_skill_improvement" || plans[1].Action != "suggest_skill_check" {
		t.Fatalf("wrong actions: %+v", plans)
	}
}

func TestPlanMemActionsSkipsUnboundSkillEvenWhenTheReportInsists(t *testing.T) {
	table := &binding.Table{Version: "1"}
	items := []collide.Accepted{collisionWith(collide.MemActions{
		SkillID:            "skill_unbound",
		ProposeImprovement: "Add a rollback step.",
	})}
	plans, warnings := planMemActions(table, items, "")
	if len(plans) != 0 {
		t.Fatalf("an unbound skill must not be pushed: %+v", plans)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "not bound") {
		t.Fatalf("the skip must be explained: %v", warnings)
	}
}

func TestPlanMemActionsIgnoresCollisionsWithoutMemText(t *testing.T) {
	table := &binding.Table{Version: "1", Bindings: []binding.Binding{
		{Skill: "my-debug", Scope: "global", MemID: "skill_bound01"},
	}}
	plans, warnings := planMemActions(table, []collide.Accepted{collisionWith(collide.MemActions{})}, "")
	if len(plans) != 0 || len(warnings) != 0 {
		t.Fatalf("nothing to say means nothing to push: %+v %v", plans, warnings)
	}
}

func TestPlanMemActionsCreatesAnUnboundSkillInsteadOfImprovingIt(t *testing.T) {
	// Mem cannot improve a skill it does not know, and a check needs an id only Mem
	// can assign. The design's contract for a new skill is create_skill, so that is
	// what an unbound adopt_upstream collision must become (设计规格 D5).
	table := &binding.Table{Version: "1"}
	item := collisionWith(collide.MemActions{
		ProposeImprovement: "Adopt the read-before-edit protocol.",
		SuggestCheck:       &collide.SuggestCheck{Task: "fix a build error", MustInclude: "go build"},
	})
	item.CollisionType = "adopt_upstream"
	item.EvidenceRefs = []collide.EvidenceRef{
		{ThreadID: "opencode-ses_1", VerbatimQuote: "undefined: t"},
		{ThreadID: "opencode-ses_1", VerbatimQuote: "任务完成"},
		{ThreadID: "omp-2", VerbatimQuote: "别再猜"},
	}

	plans, warnings := planMemActions(table, []collide.Accepted{item}, "")
	if len(plans) != 1 {
		t.Fatalf("expected exactly one create, got %d: %+v", len(plans), plans)
	}
	plan := plans[0]
	if plan.Action != "create_skill" || plan.SkillID != "" {
		t.Fatalf("a new skill must be created, not improved: %+v", plan.Payload)
	}
	if plan.Purpose != "Adopt the read-before-edit protocol." {
		t.Fatalf("purpose = %q", plan.Purpose)
	}
	if len(plan.ThreadIDs) != 2 || plan.ThreadIDs[0] != "opencode-ses_1" || plan.ThreadIDs[1] != "omp-2" {
		t.Fatalf("provenance must be carried once per thread: %v", plan.ThreadIDs)
	}
	if err := plan.Payload.Validate(); err != nil {
		t.Fatalf("the planned payload must satisfy the server contract: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "create_skill runs first") {
		t.Fatalf("the deferred check must be explained: %v", warnings)
	}
}

func TestPlanMemActionsFallsBackToTheRationaleAsPurpose(t *testing.T) {
	table := &binding.Table{Version: "1"}
	item := collisionWith(collide.MemActions{})
	item.CollisionType = "adopt_upstream"
	item.Rationale = "本地缺该技能，而这次返工正是它防住的失效模式。"
	plans, _ := planMemActions(table, []collide.Accepted{item}, "")
	if len(plans) != 1 || plans[0].Purpose != item.Rationale {
		t.Fatalf("rationale must be able to open the skill: %+v", plans)
	}
}

func TestPlanMemActionsIsSilentWhenTheModelProposedNothing(t *testing.T) {
	// No mem text and no rationale means there is nothing to open a skill with, and
	// saying so on every such collision would bury the real warnings.
	table := &binding.Table{Version: "1"}
	item := collisionWith(collide.MemActions{})
	item.CollisionType = "adopt_upstream"
	plans, warnings := planMemActions(table, []collide.Accepted{item}, "")
	if len(plans) != 0 || len(warnings) != 0 {
		t.Fatalf("nothing to say means nothing to push: %+v %v", plans, warnings)
	}
}

func TestMemProbeNamesTheMissingTarget(t *testing.T) {
	// compiledHome already takes the shipped Mem target and source out of the test
	// config (see disableMemTargets): a test home must never dial the real endpoint.
	compiledHome(t)

	_, _, err := runCLI(t, "mem", "probe")
	if err == nil {
		t.Fatal("probe must fail without a mem target")
	}
	if !strings.Contains(err.Error(), "nowledge_mem_mcp") {
		t.Fatalf("the error must name the missing target: %v", err)
	}
}

// `propose_only` is the reviewer saying "propose, do not also open a check". A
// regression check is a different object in Mem with its own review, so sending it
// past that setting is doing something the config forbade.
func TestProposeOnlyDoesNotSendACheck(t *testing.T) {
	table := &binding.Table{Version: "1", Bindings: []binding.Binding{
		{Skill: "my-debug", Scope: "global", MemID: "skill_bound01"},
	}}
	items := []collide.Accepted{collisionWith(collide.MemActions{
		ProposeImprovement: "Add a rollback step.",
		SuggestCheck:       &collide.SuggestCheck{Task: "delete a column", MustInclude: "backfill"},
	})}

	plans, warnings := planMemActions(table, items, "propose_only")
	if len(plans) != 1 || plans[0].Action != "propose_skill_improvement" {
		t.Fatalf("only the proposal may survive propose_only: %+v", plans)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "propose_only") {
		t.Fatalf("dropping the check silently is the failure this test exists for: %v", warnings)
	}

	andCheck := func(mode string) int {
		got, _ := planMemActions(table, items, mode)
		return len(got)
	}
	if andCheck("") != 2 || andCheck("propose_and_check") != 2 {
		t.Fatal("every other mode keeps the check")
	}
}

// The binding table is keyed by scope. A project-scoped skill looked up as
// "global" reads as unbound, and the unbound path opens a create_skill for a skill
// Mem already has an id for.
func TestProjectScopedSkillFindsItsOwnBinding(t *testing.T) {
	table := &binding.Table{Version: "1", Bindings: []binding.Binding{
		{Skill: "my-debug", Scope: "project:/work/alpha", MemID: "skill_proj01"},
	}}
	item := collisionWith(collide.MemActions{ProposeImprovement: "Add a rollback step."})
	item.TargetScope = "project:/work/alpha"

	plans, warnings := planMemActions(table, []collide.Accepted{item}, "")
	if len(warnings) != 0 {
		t.Fatalf("a bound project skill must not warn: %v", warnings)
	}
	if len(plans) != 1 || plans[0].SkillID != "skill_proj01" {
		t.Fatalf("plans = %+v, want the project binding used", plans)
	}
}
