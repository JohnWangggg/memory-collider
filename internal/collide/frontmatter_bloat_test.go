package collide

import (
	"strconv"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// plainGate is a Gatekeeper built from the pre-existing API only: no thread text is
// wired, so these tests isolate the two merge checks and would still compile against
// the old gatekeeper.
func plainGate(t *testing.T, entry skill.Skill) Gatekeeper {
	t.Helper()
	return Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{entry.Name: entry},
		Clusters: []Cluster{{
			ClusterID:        "fc_001",
			FrictionCategory: "blind_guessing",
			Summary:          "Agent guessed a fix before reading the build error",
			// The second thread is what a destructive patch needs: single-thread
			// evidence is an anecdote the corroboration floor refuses.
			Evidences: []Evidence{
				{ThreadID: "omp-1", VerbatimQuote: "Never deploy on Friday"},
				{ThreadID: "omp-2", VerbatimQuote: "Never deploy on Friday"},
			},
		}},
		ThreadIDs: map[string]bool{"omp-1": true, "omp-2": true},
	}
}

// frontmatterSkill is the fixture skill kept as a real SKILL.md: its Base starts
// with a YAML frontmatter block, which is what a merge can break.
func frontmatterSkill(t *testing.T) skill.Skill {
	t.Helper()
	if _, _, err := skill.Parse(baseSkill); err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	return skill.Skill{Name: "systematic-debugging", Base: baseSkill, BasePath: "fixtures/systematic-debugging/SKILL.md"}
}

func refCandidate(quote string, ops []patch.Op) Candidate {
	return Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "missing_guardrail",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: quote}},
		PatchOps:      ops,
	}
}

func hasPrefixReason(reasons []string, prefix string) bool {
	for _, reason := range reasons {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
}

// TestMergedPatchMustKeepTheFrontmatterValid is the frontmatter regression: a patch
// op could rewrite `name` or blank `description` and the gate still accepted it,
// producing a skill file the loader cannot attribute to any skill.
func TestMergedPatchMustKeepTheFrontmatterValid(t *testing.T) {
	entry := frontmatterSkill(t)
	appendRule := []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."}}
	cited := "Never deploy on Friday"

	cases := []struct {
		name   string
		ops    []patch.Op
		want   string
		accept bool
	}{
		{
			name: "renames the skill",
			ops:  []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"name": "other-skill"}}},
			want: `frontmatter_invalid:name "other-skill" is not the candidate "systematic-debugging"`,
		},
		{
			name: "blanks the name",
			ops:  []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"name": ""}}},
			want: "frontmatter_invalid:name is empty",
		},
		{
			name: "blanks the description",
			ops:  []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"description": ""}}},
			want: "frontmatter_invalid:description is empty",
		},
		{
			name:   "rewrites the description",
			ops:    []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"description": "Debug by evidence, then by hypothesis"}}},
			accept: true,
		},
		{
			name:   "leaves the frontmatter alone",
			ops:    appendRule,
			accept: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := plainGate(t, entry)
			accepted, rejected, _ := gate.Verify([]Candidate{refCandidate(cited, tc.ops)})
			if tc.accept {
				if len(accepted) != 1 || len(rejected) != 0 {
					t.Fatalf("accepted=%+v rejected=%+v", accepted, rejected)
				}
				if accepted[0].Candidate.SkillName != "systematic-debugging" {
					t.Fatalf("accepted the wrong skill: %+v", accepted[0])
				}
				return
			}
			if len(rejected) != 1 {
				t.Fatalf("accepted=%+v rejected=%+v", accepted, rejected)
			}
			if !hasPrefixReason(rejected[0].Reasons, tc.want) {
				t.Fatalf("reasons = %v, want %q", rejected[0].Reasons, tc.want)
			}
		})
	}
}

// TestMergedPatchWithoutFrontmatterIsNotJudged keeps a base that carries no
// frontmatter acceptable: the gate can only validate metadata that exists, and the
// catalog loader hands it bodies for skills whose metadata lives upstream.
func TestMergedPatchWithoutFrontmatterIsNotJudged(t *testing.T) {
	gate := plainGate(t, catalogSkill(t))
	accepted, rejected, _ := gate.Verify([]Candidate{refCandidate("Never deploy on Friday", []patch.Op{
		{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."},
	})})
	if len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// TestBloatPruneMustNetShrink is the net-reduction regression: pruneMissing only
// asked for one shrinking op, so a candidate could pair it with an append and hand
// back a longer body while calling itself a prune.
func TestBloatPruneMustNetShrink(t *testing.T) {
	entry := catalogSkill(t)
	gate := plainGate(t, entry)
	clusterRef := EvidenceRef{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: "Never deploy on Friday"}
	shrink := patch.Op{Op: "replace_block", Search: "- Never propose a fix before you have read the failing output.", Replace: "- Read the log."}

	prune := Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{clusterRef},
		PatchOps: []patch.Op{
			shrink,
			{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- " + strings.Repeat("新增规则。", 20)},
		},
	}

	before := len([]rune(entry.Base))
	if _, rejected, _ := gate.Verify([]Candidate{prune}); len(rejected) != 1 {
		t.Fatalf("a prune that grows the body must be rejected: %+v", rejected)
	} else if !hasPrefixReason(rejected[0].Reasons, "bloat_without_net_reduction:") {
		t.Fatalf("reasons = %v, want bloat_without_net_reduction", rejected[0].Reasons)
	} else if want := "bloat_without_net_reduction:" + strconv.Itoa(before) + "->"; !strings.Contains(rejected[0].Reasons[0], want) {
		t.Fatalf("reason %q does not carry the before count %d", rejected[0].Reasons[0], before)
	}

	// Same length is not "reduced": the requirement is strictly smaller.
	equal := Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{clusterRef},
		PatchOps: []patch.Op{
			shrink,
			{Op: "append_to_section", SectionHeading: "## Core Rules", Content: strings.Repeat("x", runeLen("- Never propose a fix before you have read the failing output.")-len("- Read the log."))},
		},
	}
	if _, rejected, _ := gate.Verify([]Candidate{equal}); len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "bloat_without_net_reduction:") {
		t.Fatalf("an equal-size body is not a reduction: %+v", rejected)
	}

	// The pruning half alone is still accepted.
	if accepted, rejected, _ := gate.Verify([]Candidate{{
		SkillName:     "systematic-debugging",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{clusterRef},
		PatchOps:      []patch.Op{shrink},
	}}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("a real prune must survive: accepted=%+v rejected=%+v", accepted, rejected)
	}
}
