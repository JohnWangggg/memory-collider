package collide

import (
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// floorGate is a gatekeeper whose cluster evidence already spans two threads, so
// a test can subtract corroboration instead of adding it: the default is the
// honest case, and each test names the exact way evidence falls short.
func floorGate(t *testing.T, entry skill.Skill, category string) Gatekeeper {
	t.Helper()
	return Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{entry.Name: entry},
		Clusters: []Cluster{{
			ClusterID:        "fc_001",
			FrictionCategory: category,
			Summary:          "the same friction in two sessions",
			Evidences: []Evidence{
				{ThreadID: "omp-1", VerbatimQuote: "Never deploy on Friday"},
				{ThreadID: "omp-2", VerbatimQuote: "Never deploy on Friday"},
			},
		}},
		ThreadIDs: map[string]bool{"omp-1": true, "omp-2": true},
	}
}

func deleteCandidate() Candidate {
	return Candidate{
		SkillName:     "systematic-debugging",
		CollisionType: "local_conflict",
		Confidence:    0.9,
		EvidenceRefs:  []EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: "Never deploy on Friday"}},
		PatchOps:      []patch.Op{{Op: "delete_block", Search: "- Reproduce the failure before changing code."}},
	}
}

func floorEntry(t *testing.T) skill.Skill {
	t.Helper()
	if _, _, err := skill.Parse(baseSkill); err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	return skill.Skill{Name: "systematic-debugging", Base: baseSkill, BasePath: "fixtures/systematic-debugging/SKILL.md"}
}

// TestDestructivePatchNeedsTwoThreads is the corroboration floor: causal
// attribution is where a model confabulates worst, and deletion is the one
// operation evidence cannot take back, so a single session is never enough.
func TestDestructivePatchNeedsTwoThreads(t *testing.T) {
	entry := floorEntry(t)

	// The cluster's own evidence spans two threads: the candidate cites one of
	// them, but the corroboration the cluster aggregates still counts.
	gate := floorGate(t, entry, "local_rule_conflict")
	if accepted, rejected, _ := gate.Verify([]Candidate{deleteCandidate()}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("a corroborated deletion must survive: accepted=%+v rejected=%+v", accepted, rejected)
	}

	// Same patch, one thread nowhere else: an anecdote, not evidence.
	single := floorGate(t, entry, "local_rule_conflict")
	single.Clusters[0].Evidences = single.Clusters[0].Evidences[:1]
	_, rejected, _ := single.Verify([]Candidate{deleteCandidate()})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "destructive_without_corroboration:") {
		t.Fatalf("a single-thread deletion must be refused: %+v", rejected)
	}

	// A second ref naming a second thread corroborates even when the cluster
	// itself only carries one.
	twoRefs := deleteCandidate()
	twoRefs.EvidenceRefs = append(twoRefs.EvidenceRefs, EvidenceRef{ClusterID: "fc_001", ThreadID: "omp-2", VerbatimQuote: "Never deploy on Friday"})
	if accepted, rejected, _ := single.Verify([]Candidate{twoRefs}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("two cited threads must corroborate: accepted=%+v rejected=%+v", accepted, rejected)
	}

	// An append is not destructive: single-thread evidence stays enough for the
	// operations a wrong answer cannot make irreversible.
	appending := deleteCandidate()
	appending.CollisionType = "missing_guardrail"
	appending.PatchOps = []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."}}
	if accepted, rejected, _ := single.Verify([]Candidate{appending}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("an append never needed corroboration: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// TestRemovalNeedsHarmEvidence is the airtight half of the harm/non-compliance
// split: a skill that never loaded cannot have caused friction with its body
// text, because the agent never read the text.
func TestRemovalNeedsHarmEvidence(t *testing.T) {
	entry := floorEntry(t)

	gate := floorGate(t, entry, "skill_not_triggered")
	_, rejected, _ := gate.Verify([]Candidate{deleteCandidate()})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "removal_needs_harm_evidence:skill_not_triggered") {
		t.Fatalf("never-loaded evidence cannot justify removal: %+v", rejected)
	}

	// A second, non-trigger category in the mix is a judgment call for the
	// reviewer, not a string comparison: the gate stays out of it.
	mixed := floorGate(t, entry, "skill_not_triggered")
	mixed.Clusters = append(mixed.Clusters, Cluster{
		ClusterID:        "fc_002",
		FrictionCategory: "local_rule_conflict",
		Evidences:        []Evidence{{ThreadID: "omp-2", VerbatimQuote: "Never deploy on Friday"}},
	})
	mixedCandidate := deleteCandidate()
	mixedCandidate.EvidenceRefs = append(mixedCandidate.EvidenceRefs, EvidenceRef{ClusterID: "fc_002", ThreadID: "omp-2", VerbatimQuote: "Never deploy on Friday"})
	if accepted, rejected, _ := mixed.Verify([]Candidate{mixedCandidate}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("mixed evidence is the reviewer's call: accepted=%+v rejected=%+v", accepted, rejected)
	}

	// And the correct answer to skill_not_triggered — a frontmatter fix — was
	// never destructive in the first place.
	triggerFix := deleteCandidate()
	triggerFix.CollisionType = "trigger_mismatch"
	triggerFix.PatchOps = []patch.Op{{Op: "update_frontmatter", Updates: map[string]any{"description": "Use before proposing any fix to a failing build or test."}}}
	if accepted, rejected, _ := gate.Verify([]Candidate{triggerFix}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("the trigger fix is what never-loaded evidence supports: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// TestRuleViolationIsNotRemovalEvidence closes the non-compliance half of the
// harm split that is mechanically decidable: an audit may prove that a still-present
// rule was violated, but non-compliance argues for strengthening the rule, never
// for deleting it. Mixed evidence stays a human judgment call, as with
// skill_not_triggered.
func TestRuleViolationIsNotRemovalEvidence(t *testing.T) {
	entry := floorEntry(t)
	gate := floorGate(t, entry, "rule_violated")
	_, rejected, _ := gate.Verify([]Candidate{deleteCandidate()})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "removal_needs_harm_evidence:rule_violated") {
		t.Fatalf("violation evidence alone must not justify removal: %+v", rejected)
	}

	strengthening := deleteCandidate()
	strengthening.PatchOps = []patch.Op{{Op: "replace_block", Search: "- Reproduce the failure before changing code.", Replace: "- Reproduce the failure before changing code; never skip this rule even when the fix looks obvious."}}
	if accepted, rejected, _ := gate.Verify([]Candidate{strengthening}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("violation evidence supports strengthening the rule: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// TestOverBudgetGrowthIsZeroSum is the budget half of the bloat problem: a budget
// that only ever gets more permissive is not a budget, so a skill already over it
// may shrink or stay but may not grow.
func TestOverBudgetGrowthIsZeroSum(t *testing.T) {
	// A base skill inflated past the 2500-token budget: the padding is one long
	// line inside Core Rules, so the shrinking patch has something to remove.
	padding := "- " + strings.Repeat("obsolete guidance. ", 500)
	bloated := strings.Replace(baseSkill, "- Reproduce the failure before changing code.", "- Reproduce the failure before changing code.\n"+padding, 1)
	entry := skill.Skill{Name: "systematic-debugging", Base: bloated, BasePath: "fixtures/systematic-debugging/SKILL.md"}
	gate := floorGate(t, entry, "local_rule_conflict")
	if before := len([]rune(bloated))/3 + 1; before <= gate.MaxSkillTokens {
		t.Fatalf("fixture must start over budget: %d tokens", before)
	}

	// Growing an over-budget skill is refused even with perfect evidence.
	growing := deleteCandidate()
	growing.CollisionType = "missing_guardrail"
	growing.PatchOps = []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log first."}}
	_, rejected, _ := gate.Verify([]Candidate{growing})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "over_budget_growth:") {
		t.Fatalf("growth over a spent budget must be refused: %+v", rejected)
	}

	// Shrinking it is exactly what the budget is for.
	shrinking := deleteCandidate()
	shrinking.CollisionType = "rule_bloat_prune"
	shrinking.PatchOps = []patch.Op{{Op: "delete_block", Search: padding}}
	if accepted, rejected, _ := gate.Verify([]Candidate{shrinking}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("a net reduction is what an over-budget skill needs: accepted=%+v rejected=%+v", accepted, rejected)
	}

	// Under budget the same growth crosses no line: the warning stays, and the
	// reviewer decides.
	small := floorGate(t, floorEntry(t), "local_rule_conflict")
	growingUnder := deleteCandidate()
	growingUnder.CollisionType = "missing_guardrail"
	growingUnder.PatchOps = []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log first."}}
	if accepted, rejected, _ := small.Verify([]Candidate{growingUnder}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("under-budget growth stays reviewable: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

func auditNoiseForPrune() map[string][]audit.NoiseRule {
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	last := first.Add(28 * 24 * time.Hour)
	return map[string][]audit.NoiseRule{
		"systematic-debugging": {{
			RuleText: "Reproduce the failure before changing code.",
			Runs:     3,
			First:    first,
			Last:     last,
		}},
	}
}

func pruneDeleteCandidate() Candidate {
	candidate := deleteCandidate()
	candidate.CollisionType = "rule_bloat_prune"
	return candidate
}

// Repeated absence is multi-sample evidence, but only when the deletion actually
// removes the rule that was absent. The exception must not become a generic
// licence for any single-thread prune.
func TestUnobservedRuleSatisfiesTheCorroborationFloor(t *testing.T) {
	entry := floorEntry(t)

	single := floorGate(t, entry, "local_rule_conflict")
	single.Clusters[0].Evidences = single.Clusters[0].Evidences[:1]
	single.Unobserved = auditNoiseForPrune()
	if accepted, rejected, _ := single.Verify([]Candidate{pruneDeleteCandidate()}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("a prune of the ledgered unobserved rule must satisfy the floor: accepted=%+v rejected=%+v", accepted, rejected)
	}

	withoutNoise := floorGate(t, entry, "local_rule_conflict")
	withoutNoise.Clusters[0].Evidences = withoutNoise.Clusters[0].Evidences[:1]
	_, rejected, _ := withoutNoise.Verify([]Candidate{pruneDeleteCandidate()})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "destructive_without_corroboration:") {
		t.Fatalf("the same prune without an unobserved hit must still fail the floor: %+v", rejected)
	}
}

// skill_not_triggered evidence cannot prove harm, and dead-weight pruning does
// not claim harm. The exemption applies only to the narrow case where the patch
// removes the exact rule repeated audits never exercised.
func TestUnobservedRuleExemptsTheHarmGate(t *testing.T) {
	entry := floorEntry(t)

	gate := floorGate(t, entry, "skill_not_triggered")
	gate.Unobserved = auditNoiseForPrune()
	if accepted, rejected, _ := gate.Verify([]Candidate{pruneDeleteCandidate()}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("dead-weight pruning does not need harm evidence: accepted=%+v rejected=%+v", accepted, rejected)
	}

	withoutNoise := floorGate(t, entry, "skill_not_triggered")
	_, rejected, _ := withoutNoise.Verify([]Candidate{pruneDeleteCandidate()})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "removal_needs_harm_evidence:skill_not_triggered") {
		t.Fatalf("without the unobserved hit the harm gate must still refuse removal: %+v", rejected)
	}
}

// Zero thread citations are legal only for the audit-backed exception: the
// ledger itself is the evidence. Anything else still has to cite the corpus.
func TestEmptyEvidenceRefsAreAllowedOnlyForAnUnobservedPrune(t *testing.T) {
	entry := floorEntry(t)
	candidate := pruneDeleteCandidate()
	candidate.EvidenceRefs = nil

	gate := floorGate(t, entry, "local_rule_conflict")
	gate.Unobserved = auditNoiseForPrune()
	if accepted, rejected, _ := gate.Verify([]Candidate{candidate}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("the audit ledger itself must be enough for the narrow prune exception: accepted=%+v rejected=%+v", accepted, rejected)
	}

	withoutNoise := floorGate(t, entry, "local_rule_conflict")
	_, rejected, _ := withoutNoise.Verify([]Candidate{candidate})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "missing_evidence_refs") {
		t.Fatalf("empty evidence without the audit exception must still be refused: %+v", rejected)
	}
}

// A replace_block counts only when the evidence-bearing original text is what
// disappears. If the replacement preserves the original rule verbatim, the patch
// may shrink surrounding prose but it has not removed the rule the audit measured.
func TestUnobservedReplaceExceptionRequiresTheRuleToDisappear(t *testing.T) {
	entry := floorEntry(t)
	search := "- Reproduce the failure before changing code.\n- Extra stale procedure text that makes this block longer."
	preserved := "- Reproduce the failure before changing code.\n- Shorter procedure."
	removed := "- Reproduce the failure after reading the evidence."

	base := strings.Replace(baseSkill, "- Reproduce the failure before changing code.", search, 1)
	entry.Base = base
	gate := floorGate(t, entry, "local_rule_conflict")
	gate.Clusters[0].Evidences = gate.Clusters[0].Evidences[:1]
	gate.Unobserved = auditNoiseForPrune()

	compressing := pruneDeleteCandidate()
	compressing.PatchOps = []patch.Op{{Op: "replace_block", Search: search, Replace: removed}}
	if accepted, rejected, _ := gate.Verify([]Candidate{compressing}); len(accepted) != 1 || len(rejected) != 0 {
		t.Fatalf("removing the original wording in a shorter replacement must hit the exception: accepted=%+v rejected=%+v", accepted, rejected)
	}

	keeping := pruneDeleteCandidate()
	keeping.PatchOps = []patch.Op{{Op: "replace_block", Search: search, Replace: preserved}}
	_, rejected, _ := gate.Verify([]Candidate{keeping})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "destructive_without_corroboration:") {
		t.Fatalf("preserving the original rule verbatim must not count as deleting it: %+v", rejected)
	}
}

// The audit exception relaxes only corroboration and harm. A fabricated thread
// citation is still fabricated, even when the prune genuinely removes dead weight.
func TestUnobservedExceptionDoesNotLaunderBadCitations(t *testing.T) {
	entry := floorEntry(t)
	candidate := pruneDeleteCandidate()
	candidate.EvidenceRefs = []EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: "evidence the model invented"}}

	gate := floorGate(t, entry, "local_rule_conflict")
	gate.Unobserved = auditNoiseForPrune()
	_, rejected, _ := gate.Verify([]Candidate{candidate})
	if len(rejected) != 1 || !hasPrefixReason(rejected[0].Reasons, "unverified_citation:") {
		t.Fatalf("the audit exception must not relax verbatim evidence verification: %+v", rejected)
	}
}
