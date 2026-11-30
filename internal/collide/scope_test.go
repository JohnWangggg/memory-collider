package collide

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/skill"
)

// gateForScope builds a gate whose catalog entry carries the given scope, so the
// only thing under test is whether the target_scope claim is believed.
func gateForScope(t *testing.T, skillScope string) *Gatekeeper {
	t.Helper()
	entry := catalogSkill(t)
	entry.Scope = skillScope
	return &Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{"systematic-debugging": entry},
		Clusters:       []Cluster{factCluster("fc_001", "high", "work", "omp-1")},
		ThreadIDs:      map[string]bool{"omp-1": true},
		Projects:       map[string]bool{"project:crawler": true},
	}
}

// A model may name the scope it believes the lesson belongs to, but it may not
// move a lesson between layers: promoting project-only friction into global is the
// one promotion 设计规格 forbids without a human decision.
func TestTargetScopeCannotPromoteAProjectSkill(t *testing.T) {
	gate := gateForScope(t, "project:crawler")
	candidate := acceptableCandidate(t)
	candidate.TargetScope = "global"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(accepted) != 0 {
		t.Fatalf("promotion must be refused: %+v", accepted)
	}
	if len(rejected) != 1 || !hasReason(rejected[0].Reasons, "target_scope_not_covered:global") {
		t.Fatalf("rejection must name the scope: %+v", rejected)
	}
}

func TestTargetScopeAcceptsTheSkillsOwnScope(t *testing.T) {
	gate := gateForScope(t, "project:crawler")
	candidate := acceptableCandidate(t)
	candidate.TargetScope = "project:crawler"

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("the skill's own scope must pass: accepted=%+v rejected=%+v", accepted, rejected)
	}
	if accepted[0].TargetScope != "project:crawler" {
		t.Fatalf("target scope = %q", accepted[0].TargetScope)
	}
}

// An invented project has no compile destination. Falling back to the skill's own
// scope would apply the patch somewhere the model never named.
func TestTargetScopeRejectsAnUnconfiguredProject(t *testing.T) {
	gate := gateForScope(t, "project:crawler")
	candidate := acceptableCandidate(t)
	candidate.TargetScope = "project:invented"

	_, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(rejected) != 1 || !hasReason(rejected[0].Reasons, "unknown_target_scope:project:invented") {
		t.Fatalf("an unconfigured project must be refused by name: %+v", rejected)
	}
}

// Without a target_scope the patch lands in the skill's own scope, so an old
// report decoded after this change behaves exactly as before.
func TestMissingTargetScopeDefaultsToTheSkillsScope(t *testing.T) {
	gate := gateForScope(t, "project:crawler")
	accepted, rejected, _ := gate.Verify([]Candidate{acceptableCandidate(t)})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("no scope claim must not be a rejection: %+v %+v", accepted, rejected)
	}
	if accepted[0].TargetScope != "project:crawler" {
		t.Fatalf("target scope = %q, want the skill's own", accepted[0].TargetScope)
	}
}

func hasReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if strings.HasPrefix(reason, want) {
			return true
		}
	}
	return false
}
