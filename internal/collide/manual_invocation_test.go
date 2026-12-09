package collide

import (
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func TestGatekeeperProtectsManualInvocationSkills(t *testing.T) {
	raw := "---\nname: manual-deploy\ndescription: Explicit deploy checklist.\ndisable-model-invocation: true\n---\n\n# Deploy\n\n- Tag release before deploying.\n- Verify checksums.\n"
	meta, body, err := skill.Parse(raw)
	if err != nil {
		t.Fatalf("skill.Parse: %v", err)
	}
	sk := skill.Skill{
		Name:        meta.Name,
		Scope:       "global",
		Description: meta.Description,
		Local:       raw,
		Body:        body,
		HasLocal:    true,
	}.WithFrontmatter(meta)

	now := time.Now().UTC()
	gate := Gatekeeper{
		MinConfidence:  0.7,
		MaxSuggestions: 5,
		Catalog:        map[string]skill.Skill{sk.Name: sk},
		Clusters: []Cluster{
			{
				ClusterID: "fc_1",
				Summary:   "manual deploy skipped",
				Evidences: []Evidence{{ThreadID: "t1", VerbatimQuote: "forgot to run deploy checklist earlier"}},
			},
		},
		ThreadIDs: map[string]bool{"t1": true},
		ThreadMessages: map[string][]string{
			"t1": {"forgot to run deploy checklist earlier"},
		},
		Unobserved: map[string][]audit.NoiseRule{
			"manual-deploy": {{RuleText: "Tag release before deploying.", Runs: 5, First: now.AddDate(0, 0, -10), Last: now}},
		},
	}

	// 1. trigger_mismatch on a disable-model-invocation skill MUST be rejected.
	triggerCand := Candidate{
		SkillName:     "manual-deploy",
		CollisionType: "trigger_mismatch",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{{ClusterID: "fc_1", ThreadID: "t1", VerbatimQuote: "forgot to run deploy checklist earlier"}},
		PatchOps:      []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"description": "Auto-trigger on every deploy."}}},
	}
	// 2. Passive unobserved rule_bloat_prune on a disable-model-invocation skill MUST be rejected.
	pruneCand := Candidate{
		SkillName:     "manual-deploy",
		CollisionType: "rule_bloat_prune",
		Confidence:    0.9,
		PatchOps:      []patch.Op{{Op: "delete_block", Search: "- Tag release before deploying."}},
	}

	accepted, rejected, _ := gate.Verify([]Candidate{triggerCand, pruneCand})
	if len(accepted) != 0 {
		t.Fatalf("expected 0 accepted candidates for manual-invocation skill, got %+v", accepted)
	}
	if len(rejected) != 2 {
		t.Fatalf("expected 2 rejections, got %d: %+v", len(rejected), rejected)
	}
	hasReason := func(reasons []string, want string) bool {
		for _, r := range reasons {
			if r == want {
				return true
			}
		}
		return false
	}
	if !hasReason(rejected[0].Reasons, "manual_invocation_skill:trigger_mismatch") {
		t.Errorf("expected manual_invocation_skill:trigger_mismatch, got %v", rejected[0].Reasons)
	}
	if !hasReason(rejected[1].Reasons, "manual_invocation_skill:passive_unobserved_prune") {
		t.Errorf("expected manual_invocation_skill:passive_unobserved_prune, got %v", rejected[1].Reasons)
	}
}
