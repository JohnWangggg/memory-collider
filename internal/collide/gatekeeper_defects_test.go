package collide

import (
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// bindingGate wires the thread text the citation check needs. The cluster carries
// two verbatim quotes so a candidate can cite one that exists in the cluster but
// not in the thread that is supposed to contain it.
func bindingGate(entry skill.Skill, messages map[string][]string) Gatekeeper {
	return Gatekeeper{
		MinConfidence:  0.5,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		Catalog:        map[string]skill.Skill{entry.Name: entry},
		Clusters: []Cluster{{
			ClusterID:        "fc_001",
			FrictionCategory: "blind_guessing",
			Summary:          "Agent guessed a fix before reading the build error",
			Evidences: []Evidence{
				{ThreadID: "omp-1", VerbatimQuote: "Read the failing build output before guessing a fix"},
				{ThreadID: "omp-1", VerbatimQuote: "Never deploy on Friday"},
			},
		}},
		ThreadIDs:      map[string]bool{"omp-1": true},
		ThreadMessages: messages,
	}
}

// TestCitationQuoteMustAppearInTheCitedThread is the thread-binding regression:
// the gate checked that the cited thread id existed and that the quote existed
// somewhere in the cluster, never that the two belonged together. A quote lifted
// from one thread could therefore justify a claim about another.
func TestCitationQuoteMustAppearInTheCitedThread(t *testing.T) {
	gate := bindingGate(catalogSkill(t), map[string][]string{
		"omp-1": {"build 一直失败", frictionQuote},
	})

	_, rejected, _ := gate.Verify([]Candidate{refCandidate("Never deploy on Friday", []patch.Op{
		{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."},
	})})

	if len(rejected) != 1 {
		t.Fatalf("a quote absent from the cited thread must be rejected: %+v", rejected)
	}
	if !hasPrefixReason(rejected[0].Reasons, "citation_not_in_thread:omp-1") {
		t.Fatalf("reasons = %v, want citation_not_in_thread:omp-1", rejected[0].Reasons)
	}
}

// TestThreadBindingFoldsWidthAndWhitespace keeps the binding from rejecting honest
// citations: a gateway that re-wraps a quote (newline instead of space) or renders
// full-width Latin must still match the thread it came from.
func TestThreadBindingFoldsWidthAndWhitespace(t *testing.T) {
	gate := bindingGate(catalogSkill(t), map[string][]string{
		"omp-1": {"Ｒｅａｄ the\nfailing build output before guessing a fix, then act"},
	})

	accepted, rejected, _ := gate.Verify([]Candidate{refCandidate("Read the failing build output before guessing a fix", []patch.Op{
		{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."},
	})})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("a re-wrapped but identical quote must bind: accepted=%+v rejected=%+v", accepted, rejected)
	}
}

// TestThreadBindingIsOptionalUntilWired guards the compatibility contract: a
// Gatekeeper built without thread text (checkpoint replay, direct use) keeps the
// old behaviour instead of rejecting everything.
func TestThreadBindingIsOptionalUntilWired(t *testing.T) {
	gate := bindingGate(catalogSkill(t), nil)

	accepted, rejected, _ := gate.Verify([]Candidate{refCandidate("Never deploy on Friday", []patch.Op{
		{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."},
	})})

	if len(rejected) != 0 || len(accepted) != 1 {
		t.Fatalf("an unwired gate must not apply the thread check: accepted=%+v rejected=%+v", accepted, rejected)
	}
}
