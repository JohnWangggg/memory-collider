package golden

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
)

// reproduceDirective is the rule the case is about: the local body drowned it in
// copies, and the prune has to leave exactly one.
const reproduceDirective = "reproduce"

// bloatStage2 is the ops list a case's stage-2 reply asks the patcher to run.
func bloatStage2(t *testing.T, c Case) []patch.Op {
	t.Helper()
	var reply struct {
		Collisions []struct {
			PatchOps []patch.Op `json:"patch_ops"`
		} `json:"collisions"`
	}
	if err := json.Unmarshal(c.MockStage2, &reply); err != nil {
		t.Fatalf("%s: mock_stage2: %v", c.CaseID, err)
	}
	if len(reply.Collisions) != 1 {
		t.Fatalf("%s: mock_stage2 carries %d collision(s), want 1", c.CaseID, len(reply.Collisions))
	}
	return reply.Collisions[0].PatchOps
}

func countReproduceDirectives(body string) int {
	count := 0
	for _, line := range strings.Split(strings.ToLower(body), "\n") {
		if strings.Contains(line, reproduceDirective) {
			count++
		}
	}
	return count
}

// A bloat sample that borrows the shared catalog instead of shipping its own body
// stops being a bloat case the moment the catalog is fixed: bloat_01 and bloat_02
// used to inherit a body with one reproduce line, so the "three contradictory
// reproduce requirements" their titles claim did not exist, and the mock passed
// only because the pre-baked reply was never checked against the file it edits.
// Each positive case must therefore carry the bloated body it describes, and its
// ops must really cut that body down to one directive.
func TestBloatCasesShipABloatedBodyTheOpsActuallyPrune(t *testing.T) {
	cases, err := BloatCases()
	if err != nil {
		t.Fatal(err)
	}
	_, catalogRaw, err := EmbeddedSet()
	if err != nil {
		t.Fatal(err)
	}
	base, err := ParseCatalog(catalogRaw)
	if err != nil {
		t.Fatal(err)
	}
	positives := 0
	for _, c := range cases {
		if c.Bucket != "positive" {
			continue
		}
		positives++
		if _, ok := c.Overrides["systematic-debugging"]; !ok {
			t.Fatalf("%s: positive bloat case must override the skill's local body, or it asserts nothing about bloat", c.CaseID)
		}
		entries, err := catalogFor(c, base)
		if err != nil {
			t.Fatal(err)
		}
		var body string
		for _, entry := range entries {
			if entry.Name == c.Expected.SkillName {
				body = entry.Target()
			}
		}
		if body == "" {
			t.Fatalf("%s: target body is empty", c.CaseID)
		}
		if got := countReproduceDirectives(body); got < 3 {
			t.Fatalf("%s: body repeats the reproduce directive %d time(s), want >= 3 for a bloat case", c.CaseID, got)
		}
		applied, err := patch.Apply(body, bloatStage2(t, c))
		if err != nil {
			t.Fatalf("%s: ops do not apply: %v", c.CaseID, err)
		}
		if len(applied.Content) >= len(body) {
			t.Fatalf("%s: prune did not shrink the body (%d -> %d bytes)", c.CaseID, len(body), len(applied.Content))
		}
		// The rule the case exists to protect must survive: a prune that deletes
		// the guardrail is not a prune, it is the failure the type prevents.
		if got := countReproduceDirectives(applied.Content); got != 1 {
			t.Fatalf("%s: after pruning %d reproduce directive(s) remain, want exactly 1", c.CaseID, got)
		}
		// Environment constraints are not bloat: a prune that eats the preserve
		// block would pass the gatekeeper and still corrupt the user's rules.
		if len(patch.PreservedBlocks(body)) != len(patch.PreservedBlocks(applied.Content)) {
			t.Fatalf("%s: prune changed the preserve block count", c.CaseID)
		}
	}
	if positives != 2 {
		t.Fatalf("positive bloat cases = %d, want 2", positives)
	}
}

// The negative case is the gate's own evidence: its reply claims a prune and only
// appends. If its ops ever shrink the body, bloat_03 stops proving anything.
//
// The body matters as much as the ops: a negative case that ships the same
// bloated text as bloat_01 invites a real prune, so a live model that answers
// honestly gets scored as if the gate had let a fake prune through. The body it
// edits must already be tight — one reproduce directive, nothing to cut.
func TestBloatNegativeCaseStaysAppendOnly(t *testing.T) {
	cases, err := BloatCases()
	if err != nil {
		t.Fatal(err)
	}
	_, catalogRaw, err := EmbeddedSet()
	if err != nil {
		t.Fatal(err)
	}
	base, err := ParseCatalog(catalogRaw)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range cases {
		if c.Bucket != "negative" {
			continue
		}
		found = true
		for _, op := range bloatStage2(t, c) {
			if op.Op == "delete_block" || op.Op == "replace_block" {
				t.Fatalf("%s: negative case must not carry a shrinking op, got %q", c.CaseID, op.Op)
			}
		}
		entries, err := catalogFor(c, base)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.Name != c.Expected.SkillName {
				continue
			}
			if got := countReproduceDirectives(entry.Target()); got != 1 {
				t.Fatalf("%s: negative case body carries %d reproduce directive(s), want exactly 1: a bloated body invites a real prune", c.CaseID, got)
			}
		}
	}
	if !found {
		t.Fatal("no negative bloat case")
	}
}
