package collide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// spaceThread clones the shared fixture under a chosen id and space so a bucket
// is identifiable both in the payload and in the report.
func spaceThread(id, space string) trace.Thread {
	thread := evidenceThread()
	thread.ID = id
	thread.SpaceID = space
	return thread
}

// stage1PayloadThreads decodes just enough of a Stage 1 payload to say which
// threads travelled together, and fails if the payload mixed spaces.
func stage1PayloadThreads(t *testing.T, payload string) []string {
	t.Helper()
	var envelope struct {
		Threads []struct {
			ThreadID string `json:"thread_id"`
			SpaceID  string `json:"space_id"`
		} `json:"threads"`
	}
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
		t.Fatalf("stage 1 payload is not the expected envelope: %v", err)
	}
	ids := make([]string, 0, len(envelope.Threads))
	space := ""
	for index, thread := range envelope.Threads {
		if index == 0 {
			space = thread.SpaceID
		} else if thread.SpaceID != space {
			t.Fatalf("payload mixed spaces %q and %q: 设计规格 FR-3 L3 forbids it", space, thread.SpaceID)
		}
		ids = append(ids, thread.ThreadID)
	}
	return ids
}

func TestStage1RunsOncePerSpaceAndKeepsClustersBucketed(t *testing.T) {
	var payloads []string
	var spaces []string
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, userPayload, spaceID string) (json.RawMessage, error) {
			payloads = append(payloads, userPayload)
			spaces = append(spaces, spaceID)
			return json.Marshal(map[string]any{"clusters": []Cluster{{
				ClusterID:        "fc_" + spaceID,
				FrictionCategory: "blind_guessing",
				SkillHint:        "systematic-debugging",
				Tags:             []string{"debugging"},
				Summary:          "guessed a fix for space " + spaceID,
				// SpaceID deliberately left out: the runner must fill it from the bucket.
			}}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, userPayload, _ string) (json.RawMessage, error) {
			if !strings.Contains(userPayload, `"skills"`) {
				t.Fatalf("stage 2 payload missing skills: %s", userPayload)
			}
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}

	threads := []trace.Thread{
		spaceThread("default-1", "default"),
		spaceThread("default-2", "default"),
		spaceThread("personal-1", "personal"),
	}
	report, err := runner.Run(context.Background(), threads, skillCatalog(t), "default", "fake-model")
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(payloads) != 2 {
		t.Fatalf("stage 1 calls = %d, want 2 (one per space)", len(payloads))
	}
	if spaces[0] != "default" || spaces[1] != "personal" {
		t.Fatalf("stage 1 spaces = %v, want [default personal]", spaces)
	}
	first := stage1PayloadThreads(t, payloads[0])
	if len(first) != 2 || first[0] != "default-1" || first[1] != "default-2" {
		t.Fatalf("default bucket payload = %v, want only default threads", first)
	}
	second := stage1PayloadThreads(t, payloads[1])
	if len(second) != 1 || second[0] != "personal-1" {
		t.Fatalf("personal bucket payload = %v, want only the personal thread", second)
	}

	if len(report.Clusters) != 2 {
		t.Fatalf("clusters = %+v, want both buckets' clusters", report.Clusters)
	}
	bySpace := map[string]string{}
	for _, cluster := range report.Clusters {
		bySpace[cluster.ClusterID] = cluster.SpaceID
	}
	if bySpace["fc_default"] != "default" || bySpace["fc_personal"] != "personal" {
		t.Fatalf("cluster spaces = %+v, want the bucket space echoed into each cluster", bySpace)
	}
}

func TestStage1PrivacyFailureAbortsBeforeStage2(t *testing.T) {
	stage2Calls := 0
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, spaceID string) (json.RawMessage, error) {
			if spaceID == "locked" {
				return nil, fmt.Errorf("%w (space %q)", llm.ErrPrivacy, spaceID)
			}
			return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			stage2Calls++
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}

	threads := []trace.Thread{
		spaceThread("default-1", "default"),
		spaceThread("locked-1", "locked"),
	}
	_, err := runner.Run(context.Background(), threads, skillCatalog(t), "default", "fake-model")
	if err == nil {
		t.Fatal("a fail-closed space must abort the run")
	}
	if !errors.Is(err, llm.ErrPrivacy) {
		t.Fatalf("err = %v, want it to wrap llm.ErrPrivacy", err)
	}
	if !strings.Contains(err.Error(), "locked") {
		t.Fatalf("err = %v, want it to name the offending space", err)
	}
	if stage2Calls != 0 {
		t.Fatalf("stage 2 calls = %d after a privacy abort, want 0", stage2Calls)
	}
}

func TestSingleSpaceStillMakesOneStage1Call(t *testing.T) {
	calls := 0
	runner := &Runner{
		Stage1: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			calls++
			return json.Marshal(map[string]any{"clusters": []Cluster{goodCluster()}})
		}),
		Stage2: StageFunc(func(_ context.Context, _, _, _ string) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"collisions": []Candidate{}})
		}),
		Options:  Defaults(),
		Redactor: testEngine(t),
	}
	threads := []trace.Thread{
		spaceThread("default-1", "default"),
		spaceThread("default-2", "default"),
	}
	if _, err := runner.Run(context.Background(), threads, skillCatalog(t), "default", "fake-model"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if calls != 1 {
		t.Fatalf("stage 1 calls = %d for a single-space run, want 1", calls)
	}
}

func TestUnsetSpaceIsItsOwnBucket(t *testing.T) {
	buckets := partitionBySpace([]trace.Thread{
		spaceThread("default-1", "default"),
		spaceThread("unset-1", ""),
		spaceThread("default-2", "default"),
		spaceThread("unset-2", ""),
	})
	if len(buckets) != 2 {
		t.Fatalf("buckets = %+v, want the unset space kept apart", buckets)
	}
	// Sorted by space id, so "" (unset) comes first and the order is stable.
	if buckets[0].space != "" || len(buckets[0].threads) != 2 {
		t.Fatalf("first bucket = %+v, want the two unset threads", buckets[0])
	}
	if buckets[1].space != "default" || len(buckets[1].threads) != 2 {
		t.Fatalf("second bucket = %+v, want the two default threads", buckets[1])
	}
	if spaceLabel("") != "(unset)" || spaceLabel("default") != "default" {
		t.Fatalf("spaceLabel is not naming spaces plainly")
	}
}
