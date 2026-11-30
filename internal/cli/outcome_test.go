package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/outcome"
)

func TestObservedFromNeedsATimestampAndAnAcceptedCollision(t *testing.T) {
	clusters := []collide.Cluster{{
		ClusterID: "fc_001",
		Evidences: []collide.Evidence{
			{ThreadID: "th-1", Timestamp: "2026-11-05T10:00:00Z"},
			{ThreadID: "th-untimed", Timestamp: ""},
		},
	}}
	accepted := []collide.Accepted{{Candidate: collide.Candidate{
		SkillName: "systematic-debugging", CollisionType: "missing_guardrail",
		EvidenceRefs: []collide.EvidenceRef{
			{ClusterID: "fc_001", ThreadID: "th-1"},
			{ClusterID: "fc_001", ThreadID: "th-untimed"},
		},
	}}}
	observed := observedFrom(accepted, clusters)
	if len(observed) != 1 {
		t.Fatalf("observed = %+v", observed)
	}
	if _, ok := observed[0].Threads["th-untimed"]; ok {
		t.Fatal("a thread with no timestamp cannot be dated and must be dropped")
	}
	if _, ok := observed[0].Threads["th-1"]; !ok {
		t.Fatal("the timestamped thread must survive")
	}
	if len(observedFrom(nil, clusters)) != 0 {
		t.Fatal("nothing accepted means nothing observed")
	}
}

// The whole point of the tracker: a guardrail applied in run 1 must be named as
// a recurrence when the same friction is verified again from a newer thread.
func TestCollideReportsARecurrenceForAnEarlierGuardrail(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")

	// Run 1 applied the guardrail on 2026-11-01 and learned from th-old.
	store, err := outcome.Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := store.Append([]outcome.Record{{
		At: "2026-11-01T00:00:00Z", Skill: "systematic-debugging",
		CollisionType: "missing_guardrail", EvidenceThreads: []string{"th-old"},
	}}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Run 2 sees the same friction, this time in a thread from 2026-11-05.
	session := writeFrictionSession(t, home)
	quoted := sessionThreadID(t, session)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent := ""
		for _, message := range body.Messages {
			sent += message.Content
		}
		reply := `{"clusters":[{"cluster_id":"fc_001","friction_category":"tool_error_loop","skill_hint":"systematic-debugging","summary":"debugging loop","evidences":[{"thread_id":"%THREAD%","timestamp":"2026-11-05T09:00:00Z","verbatim_quote":"别猜了，先看日志"}]}]}`
		if strings.Contains(sent, `"skills"`) {
			reply = `{"collisions":[{"skill_name":"systematic-debugging","collision_type":"missing_guardrail","confidence":0.9,"evidence_refs":[{"cluster_id":"fc_001","thread_id":"%THREAD%","verbatim_quote":"别猜了，先看日志"}],"patch_ops":[{"op":"append_to_section","file":"SKILL.md","section_heading":"## Core Rules","content":"Read the log first."}]}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": strings.ReplaceAll(reply, "%THREAD%", quoted)}}},
		})))
	}))
	defer gateway.Close()
	pointGateways(t, home, gateway.URL)

	stdout, stderr, err := runCLI(t, "--home", home, "collide", "--session", session, "--json")
	if err != nil {
		t.Fatalf("collide: %v (stderr %s)", err, stderr)
	}
	var report collide.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(report.Recurrences) != 1 {
		t.Fatalf("recurrences = %+v, want 1", report.Recurrences)
	}
	if report.Recurrences[0].Skill != "systematic-debugging" || report.Recurrences[0].CollisionType != "missing_guardrail" {
		t.Fatalf("recurrence = %+v", report.Recurrences[0])
	}
	if len(report.Recurrences[0].Threads) != 1 || report.Recurrences[0].Threads[0] != quoted {
		t.Fatalf("threads = %v, want the fresh one", report.Recurrences[0].Threads)
	}
}

func TestOutcomeCommandReportsNothingWhenNothingWasApplied(t *testing.T) {
	home := setupHome(t)
	stdout, _, err := runCLI(t, "--home", home, "outcome")
	if err != nil {
		t.Fatalf("outcome: %v", err)
	}
	if !strings.Contains(stdout, "nothing to track") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestOutcomeCommandListsAppliedGuardrails(t *testing.T) {
	home := setupHome(t)
	store, err := outcome.Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := store.Append([]outcome.Record{{
		At: "2026-11-01T00:00:00Z", Skill: "systematic-debugging",
		CollisionType: "missing_guardrail", EvidenceThreads: []string{"th-old"},
	}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	stdout, _, err := runCLI(t, "--home", home, "outcome")
	if err != nil {
		t.Fatalf("outcome: %v", err)
	}
	if !strings.Contains(stdout, "systematic-debugging/missing_guardrail") || !strings.Contains(stdout, "2026-11-01") {
		t.Fatalf("stdout = %q", stdout)
	}
	if !strings.Contains(stdout, "learned from th-old") {
		t.Fatalf("stdout = %q, want the provenance line", stdout)
	}
}

// The apply stamp is a directory name (`20261126T071454Z`), which no transcript
// timestamp can be compared with. The record must carry RFC3339 instead, or a
// recurrence can never be dated.
func TestOutcomeRecordsCarryAComparableTimestamp(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 30, 0, 0, time.UTC)
	records := outcomeRecords([]collide.Accepted{{Candidate: collide.Candidate{
		SkillName: "s", CollisionType: "missing_guardrail", Confidence: 0.8,
		EvidenceRefs: []collide.EvidenceRef{{ThreadID: "th-1"}, {ThreadID: "th-1"}, {ThreadID: "th-2"}},
	}}}, "reports/r.json", "20261126T071454Z", []string{"claude_code"}, now)
	if len(records) != 1 {
		t.Fatalf("records = %+v", records)
	}
	record := records[0]
	if record.At != "2026-11-20T10:30:00Z" {
		t.Fatalf("at = %q, want RFC3339", record.At)
	}
	if record.Apply != "20261126T071454Z" {
		t.Fatalf("apply = %q, want the history stamp", record.Apply)
	}
	if _, err := time.Parse(time.RFC3339, record.At); err != nil {
		t.Fatalf("at is not comparable: %v", err)
	}
	if len(record.EvidenceThreads) != 2 || record.EvidenceThreads[1] != "th-2" {
		t.Fatalf("evidence threads = %v, want unique", record.EvidenceThreads)
	}
}
