package collide

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// constraintFixture is the ruling a user already settled: it lives in the skill body
// verbatim, because the veto's question is "would this patch erase that sentence",
// not "is this patch about the same topic".
func constraintFixture() Constraint {
	return Constraint{
		SpaceID:  "default",
		MemoryID: "mem_ruling_1",
		Title:    "Never deploy on Friday",
		Content:  "- Never deploy to production on a Friday.",
	}
}

// ruledSkill is baseSkill plus the ruling, so the base body carries the text the
// proposal would delete.
func ruledSkill(t *testing.T) skill.Skill {
	t.Helper()
	markdown := strings.Replace(baseSkill, "## Local Constraints", "## Standing Policy\n\n- Never deploy to production on a Friday.\n\n## Local Constraints", 1)
	_, body, err := skill.Parse(markdown)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return skill.Skill{Name: "systematic-debugging", Base: body, BasePath: "fixtures/systematic-debugging/SKILL.md"}
}

func TestGatekeeperRefusesAPatchThatErasesAHumanRuling(t *testing.T) {
	gate := &Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		Catalog:        map[string]skill.Skill{"systematic-debugging": ruledSkill(t)},
		Clusters:       []Cluster{goodCluster()},
		Constraints:    []Constraint{constraintFixture()},
	}
	candidate := acceptableCandidate(t)
	candidate.PatchOps = []patch.Op{{Op: "delete_block", Search: "- Never deploy to production on a Friday."}}

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(accepted) != 0 {
		t.Fatalf("a patch that erases a settled ruling must not be accepted: %+v", accepted)
	}
	if len(rejected) != 1 {
		t.Fatalf("expected one rejection: %+v", rejected)
	}
	joined := strings.Join(rejected[0].Reasons, ",")
	if !strings.Contains(joined, "human_ruling_conflict:Never deploy on Friday") {
		t.Fatalf("the veto must name the ruling, got %q", joined)
	}
}

func TestGatekeeperAllowsAPatchThatKeepsTheRuling(t *testing.T) {
	gate := &Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		Catalog:        map[string]skill.Skill{"systematic-debugging": ruledSkill(t)},
		Clusters:       []Cluster{goodCluster()},
		Constraints:    []Constraint{constraintFixture()},
	}
	candidate := acceptableCandidate(t)
	candidate.PatchOps = []patch.Op{{
		Op:      "replace_block",
		Search:  "- Never deploy to production on a Friday.",
		Replace: "- Never deploy to production on a Friday, and never past 16:00.",
	}}

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("a rewording that keeps the ruling is allowed: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestGatekeeperIgnoresARulingTheFileDoesNotCarry(t *testing.T) {
	gate := &Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		Catalog:        map[string]skill.Skill{"systematic-debugging": catalogSkill(t)},
		Clusters:       []Cluster{goodCluster()},
		Constraints:    []Constraint{constraintFixture()},
	}
	candidate := acceptableCandidate(t)
	candidate.PatchOps = []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Wipe the deploy key before retrying."}}

	accepted, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("a ruling this file never carried cannot be erased by it: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func TestStage2ToldAboutTheRulingsOfItsOwnSpaceOnly(t *testing.T) {
	rulings := []Constraint{
		constraintFixture(),
		{SpaceID: "customer-b", MemoryID: "mem_ruling_2", Title: "Other customer", Content: "- Customer B forbids Friday deploys too."},
		{SpaceID: "", MemoryID: "mem_ruling_3", Title: "Unattributed", Content: "- An unattributed note long enough to count."},
		{SpaceID: "default", MemoryID: "mem_short", Content: "ok"},
	}
	var sent string
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2: StageFunc(func(ctx context.Context, system, user, space string) (json.RawMessage, error) {
			sent = user
			return json.RawMessage(`{"collisions": []}`), nil
		}),
		Options: Options{
			MinConfidence: 0.75, MaxSuggestions: 8, MaxSkillTokens: 2500, TopK: 3,
			ReplayMessages: 80, MinScore: 1.0, MaxTraces: 5,
			Constraints: rulings,
		},
		Redactor: testEngine(t),
	}
	if _, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(sent, "Never deploy on Friday") {
		t.Fatalf("the ruling of this space must travel with the clusters: %s", sent)
	}
	for _, leaked := range []string{"Customer B forbids", "unattributed note", "mem_short"} {
		if strings.Contains(sent, leaked) {
			t.Fatalf("another space's ruling or a too-short fragment leaked into the payload: %q", leaked)
		}
	}
}

// acceptableCandidate is a patch that is valid on baseSkill: the preserve block is
// untouched and the citation is verbatim from goodCluster.
func acceptableCandidate(t *testing.T) Candidate {
	t.Helper()
	return Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "missing_guardrail",
		Confidence:    0.86,
		EvidenceRefs:  []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
		PatchOps:      []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the failing output verbatim."}},
	}
}

func catalogSkill(t *testing.T) skill.Skill {
	t.Helper()
	_, body, err := skill.Parse(baseSkill)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return skill.Skill{Name: "systematic-debugging", Base: body, BasePath: "fixtures/systematic-debugging/SKILL.md"}
}
