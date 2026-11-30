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

// taggedThread clones the shared fixture under a new id and space and appends one
// message whose vocabulary decides which skill the cluster can match.
func taggedThread(id, space, line string) trace.Thread {
	thread := spaceThread(id, space)
	thread.Messages = append(thread.Messages, trace.Message{Index: len(thread.Messages), Role: "user", Content: line})
	return thread
}

// TestRunRecallsCandidatesPerClusterNotPerRun is the end-to-end Stage 1.5 test:
// with two spaces about two different domains, each Stage 2 payload must carry only
// the skills that its own clusters selected. The old single recall put every
// cluster's skills into every space's payload.
func TestRunRecallsCandidatesPerClusterNotPerRun(t *testing.T) {
	catalog := []skill.Skill{
		{
			Name:        "database-migration-safety",
			Description: "Every schema migration ships with a reversible rollback",
			Tags:        []string{"migration"},
			Base:        "# Database Migration Safety\n\nA migration without a rollback is a one-way door.",
		},
		{
			Name:        "react-performance-audit",
			Description: "Profile react renders before memoising components",
			Tags:        []string{"react"},
			Base:        "# React Performance Audit\n\nMeasure renders first.",
		},
	}

	stage1 := StageFunc(func(_ context.Context, _, _, spaceID string) (json.RawMessage, error) {
		switch spaceID {
		case "work":
			return json.Marshal(map[string]any{"clusters": []Cluster{{
				ClusterID:        "fc_work",
				FrictionCategory: "verification_skipped",
				Summary:          "schema migration shipped without a rollback",
				Tags:             []string{"migration"},
				Evidences:        []Evidence{{ThreadID: "work-1", VerbatimQuote: "no rollback path"}},
			}}})
		default:
			return json.Marshal(map[string]any{"clusters": []Cluster{{
				ClusterID:        "fc_home",
				FrictionCategory: "verification_skipped",
				Summary:          "react render loop after every keystroke",
				Tags:             []string{"react"},
				Evidences:        []Evidence{{ThreadID: "home-1", VerbatimQuote: "keeps re-rendering"}},
			}}})
		}
	})

	payloads := map[string]string{}
	stage2 := StageFunc(func(_ context.Context, _, userPayload, spaceID string) (json.RawMessage, error) {
		payloads[spaceID] = userPayload
		return json.RawMessage(`{"collisions": []}`), nil
	})

	// top_k=1 makes the assertion exact: each space must receive its own best
	// candidate and nothing else. A shared word like "every" is what BM25 ranks
	// down, not what it forbids, so top-k is what keeps cross-domain noise out.
	options := Defaults()
	options.TopK = 1
	runner := &Runner{Stage1: stage1, Stage2: stage2, Options: options, Redactor: testEngine(t)}
	threads := []trace.Thread{
		taggedThread("work-1", "work", "the schema migration has no rollback and production is down"),
		taggedThread("home-1", "home", "the react render keeps re-rendering on every keystroke"),
	}

	report, err := runner.Run(context.Background(), threads, catalog, "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	work, ok := payloads["work"]
	if !ok {
		t.Fatalf("stage 2 never ran for the work space: %v", payloads)
	}
	home, ok := payloads["home"]
	if !ok {
		t.Fatalf("stage 2 never ran for the home space: %v", payloads)
	}
	if !strings.Contains(work, "database-migration-safety") || strings.Contains(work, "react-performance-audit") {
		t.Fatalf("work payload carries the wrong skills: %s", work)
	}
	if !strings.Contains(home, "react-performance-audit") || strings.Contains(home, "database-migration-safety") {
		t.Fatalf("home payload carries the wrong skills: %s", home)
	}
	if len(report.Recalled) != 2 {
		t.Fatalf("recalled = %v, want both per-cluster candidates", report.Recalled)
	}
}

// TestRunSpendsNoStage2CallWhenTheLedgerMutedEveryCandidate is the Stage 2.5
// regression: a skill the review ledger already rejected must cost nothing. The
// old pipeline paid for the collision and then had Verify throw it away.
func TestRunSpendsNoStage2CallWhenTheLedgerMutedEveryCandidate(t *testing.T) {
	stage2Calls := 0
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{goodCluster()}}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			stage2Calls++
			return json.RawMessage(`{"collisions": []}`), nil
		}),
		Options: func() Options {
			options := Defaults()
			options.Suppressed = func(_, _ string) (bool, string) {
				return true, "cooled down after the 2026-11-01 review"
			}
			return options
		}(),
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stage2Calls != 0 {
		t.Fatalf("stage 2 was paid for %d time(s) to propose a skill the ledger had already muted", stage2Calls)
	}
	if len(report.SuppressedByReview) != 1 || report.SuppressedByReview[0].Skill != "systematic-debugging" {
		t.Fatalf("muted candidate not reported as suppressed: %+v", report.SuppressedByReview)
	}
	if report.SuppressedByReview[0].Reason != "cooled down after the 2026-11-01 review" {
		t.Fatalf("suppression reason lost: %+v", report.SuppressedByReview[0])
	}
	var warned bool
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "review ledger muted every candidate") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("a skipped stage 2 must say why: %v", report.Warnings)
	}
}

// TestRunDropsOnlyTheMutedPairAndKeepsTheRest covers the narrower case: the ledger
// mutes one collision type, so the skill still travels to Stage 2 but that pair is
// reported as suppressed instead of arriving as a rejection.
func TestRunDropsOnlyTheMutedPairAndKeepsTheRest(t *testing.T) {
	twoThreadCluster := goodCluster()
	// The surviving candidate is destructive, and a removal needs two threads
	// behind it: the corroborated fixture is what an honest prune looks like.
	twoThreadCluster.Evidences = append(twoThreadCluster.Evidences, Evidence{ThreadID: "omp-2", VerbatimQuote: frictionQuote})
	runner := &Runner{
		Stage1: fakeStage(t, `"threads"`, map[string]any{"clusters": []Cluster{twoThreadCluster}}),
		Stage2: StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
			if !strings.Contains(userPayload, "systematic-debugging") {
				t.Fatalf("a partially muted skill must still reach stage 2: %s", userPayload)
			}
			return json.Marshal(map[string]any{"collisions": []Candidate{
				{
					SkillName:     "systematic-debugging",
					CollisionType: "missing_guardrail",
					Confidence:    0.9,
					EvidenceRefs:  []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
					PatchOps:      []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the log."}},
				},
				{
					SkillName:     "systematic-debugging",
					CollisionType: "rule_bloat_prune",
					Confidence:    0.88,
					EvidenceRefs:  []EvidenceRef{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
					PatchOps:      []patch.Op{{Op: "replace_block", Search: "- Never propose a fix before you have read the failing output.", Replace: "- Read the log."}},
				},
			}})
		}),
		Options: func() Options {
			options := Defaults()
			options.Suppressed = func(skillName, collisionType string) (bool, string) {
				if skillName == "systematic-debugging" && collisionType == "missing_guardrail" {
					return true, "missing_guardrail was rejected by review 2026-11-01"
				}
				return false, ""
			}
			return options
		}(),
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Rejected) != 0 {
		t.Fatalf("a muted pair is not a rejection: %+v", report.Rejected)
	}
	if len(report.Accepted) != 1 || report.Accepted[0].Candidate.CollisionType != "rule_bloat_prune" {
		t.Fatalf("the unmuted pair must survive: %+v", report.Accepted)
	}
	if len(report.SuppressedByReview) != 1 {
		t.Fatalf("suppressed = %+v, want the muted pair", report.SuppressedByReview)
	}
	muted := report.SuppressedByReview[0]
	if muted.Skill != "systematic-debugging" || muted.CollisionType != "missing_guardrail" || muted.Confidence != 0.9 {
		t.Fatalf("wrong pair reported as suppressed: %+v", muted)
	}
}

// TestStage2SkippedWhenNoClusterSelectsASkill keeps the "recall returned nothing"
// contract after the switch to per-cluster recall: paying for a collision with an
// empty skill list would only invite the model to invent skills.
func TestStage2SkippedWhenNoClusterSelectsASkill(t *testing.T) {
	stage2Calls := 0
	// A catalog that shares no term with the fixture thread: nothing to collide
	// against, so the stage must not be paid for.
	catalog := []skill.Skill{{
		Name:        "react-performance-audit",
		Description: "Profile react renders before memoising",
		Tags:        []string{"react"},
		Base:        "# React\n\nMeasure renders first.",
	}}
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"clusters": []Cluster{{
				ClusterID:        "fc_off_topic",
				FrictionCategory: "blind_guessing",
				Summary:          "今天天气不错",
				Evidences:        []Evidence{{ThreadID: "omp-1", VerbatimQuote: frictionQuote}},
			}}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			stage2Calls++
			return json.RawMessage(`{"collisions": []}`), nil
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}

	report, err := runner.Run(context.Background(), []trace.Thread{evidenceThread()}, catalog, "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stage2Calls != 0 {
		t.Fatalf("stage 2 ran without a single candidate skill")
	}
	if len(report.Recalled) != 0 {
		t.Fatalf("recalled = %v, want nothing", report.Recalled)
	}
}
