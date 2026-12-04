package outcome

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func tempHome(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func at(raw string) time.Time {
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		panic(err)
	}
	return parsed
}

func appliedStore(t *testing.T) *Store {
	t.Helper()
	store, err := Load(tempHome(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := store.Append([]Record{{
		At:              "2026-11-01T00:00:00Z",
		Skill:           "systematic-debugging",
		CollisionType:   "missing_guardrail",
		Confidence:      0.91,
		Report:          "reports/a.json",
		EvidenceThreads: []string{"thread-old"},
	}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	return store
}

func TestRecurrenceNeedsFresherEvidenceThanThePatch(t *testing.T) {
	store := appliedStore(t)
	now := at("2026-11-10T00:00:00Z")

	// The same thread the guardrail was learned from is the original complaint.
	if found := store.Recurrences([]Observed{{
		Skill: "systematic-debugging", CollisionType: "missing_guardrail",
		Threads: map[string]time.Time{"thread-old": at("2026-11-05T00:00:00Z")},
	}}, now); len(found) != 0 {
		t.Fatalf("recurrences = %+v, want none for the original thread", found)
	}

	// A thread older than the patch cannot be the guardrail failing; it is a
	// backfilled import.
	if found := store.Recurrences([]Observed{{
		Skill: "systematic-debugging", CollisionType: "missing_guardrail",
		Threads: map[string]time.Time{"thread-ancient": at("2026-10-01T00:00:00Z")},
	}}, now); len(found) != 0 {
		t.Fatalf("recurrences = %+v, want none for older evidence", found)
	}

	found := store.Recurrences([]Observed{{
		Skill: "Systematic-Debugging", CollisionType: "MISSING_GUARDRAIL",
		Threads: map[string]time.Time{"thread-new": at("2026-11-07T00:00:00Z")},
	}}, now)
	if len(found) != 1 {
		t.Fatalf("recurrences = %+v, want 1 (identity is case-insensitive)", found)
	}
	if found[0].Days != 9 {
		t.Fatalf("days = %d, want 9", found[0].Days)
	}
	if found[0].ObservedAt != "2026-11-10T00:00:00Z" {
		t.Fatalf("observed_at = %q", found[0].ObservedAt)
	}
	if len(found[0].Threads) != 1 || found[0].Threads[0] != "thread-new" {
		t.Fatalf("threads = %v", found[0].Threads)
	}
}

func TestRecurrenceIgnoresAnotherCollisionTypeAndUnknownSkills(t *testing.T) {
	store := appliedStore(t)
	now := at("2026-11-10T00:00:00Z")
	found := store.Recurrences([]Observed{
		{Skill: "systematic-debugging", CollisionType: "trigger_mismatch", Threads: map[string]time.Time{"t": at("2026-11-08T00:00:00Z")}},
		{Skill: "never-applied", CollisionType: "missing_guardrail", Threads: map[string]time.Time{"t": at("2026-11-08T00:00:00Z")}},
	}, now)
	if len(found) != 0 {
		t.Fatalf("recurrences = %+v, want none", found)
	}
}

func TestReapplyingRestartsTheClock(t *testing.T) {
	store := appliedStore(t)
	if err := store.Append([]Record{{
		At:            "2026-11-06T00:00:00Z",
		Skill:         "systematic-debugging",
		CollisionType: "missing_guardrail",
	}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	// Evidence between the two applies is not a recurrence: the newest patch is
	// the one in force.
	found := store.Recurrences([]Observed{{
		Skill: "systematic-debugging", CollisionType: "missing_guardrail",
		Threads: map[string]time.Time{"thread-mid": at("2026-11-03T00:00:00Z")},
	}}, at("2026-11-10T00:00:00Z"))
	if len(found) != 0 {
		t.Fatalf("recurrences = %+v, want none before the newest apply", found)
	}
}

func TestLoadRejectsCorruptLine(t *testing.T) {
	home := tempHome(t)
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(FilePath(home), []byte("{\"skill\":\"a\",\"collision_type\":\"b\"}\n{oops\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(home); err == nil {
		t.Fatal("a corrupt outcomes file must be reported, not silently truncated")
	}
}

func TestAppendKeepsTheFilePrivateAndRejectsIncompleteRecords(t *testing.T) {
	home := tempHome(t)
	store, err := Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := store.Append([]Record{{Skill: "only-a-skill"}}); err == nil {
		t.Fatal("a record with no collision type must be rejected")
	}
	if err := store.Append([]Record{{Skill: "s", CollisionType: "missing_guardrail"}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	info, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
	if store.Len() != 1 {
		t.Fatalf("len = %d", store.Len())
	}
}

func TestSummariesRollUpAppliedAndRecurred(t *testing.T) {
	store := appliedStore(t)
	found := store.Recurrences([]Observed{{
		Skill: "systematic-debugging", CollisionType: "missing_guardrail",
		Threads: map[string]time.Time{"thread-new": at("2026-11-07T00:00:00Z")},
	}}, at("2026-11-10T00:00:00Z"))
	summaries := Summaries(store.Records(), found)
	if len(summaries) != 1 {
		t.Fatalf("summaries = %+v", summaries)
	}
	if summaries[0].Applied != 1 || summaries[0].Recurrences != 1 {
		t.Fatalf("summary = %+v", summaries[0])
	}
	if summaries[0].LastRecurrence != "2026-11-10T00:00:00Z" {
		t.Fatalf("last recurrence = %q, want the observation time", summaries[0].LastRecurrence)
	}
	if summaries[0].DaysSinceApply != 9 {
		t.Fatalf("days = %d", summaries[0].DaysSinceApply)
	}
}

func TestRecurrenceLogRoundTrips(t *testing.T) {
	home := tempHome(t)
	if list, err := LoadRecurrences(home); err != nil || len(list) != 0 {
		t.Fatalf("a missing log must be empty, got %v %v", list, err)
	}
	store := appliedStore(t)
	found := store.Recurrences([]Observed{{
		Skill: "systematic-debugging", CollisionType: "missing_guardrail",
		Threads: map[string]time.Time{"thread-new": at("2026-11-07T00:00:00Z")},
	}}, at("2026-11-10T00:00:00Z"))
	if len(found) != 1 {
		t.Fatalf("recurrences = %+v", found)
	}
	if err := AppendRecurrences(home, found); err != nil {
		t.Fatalf("AppendRecurrences: %v", err)
	}
	loaded, err := LoadRecurrences(home)
	if err != nil {
		t.Fatalf("LoadRecurrences: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded[0].ObservedAt != "2026-11-10T00:00:00Z" || loaded[0].Days != 9 {
		t.Fatalf("loaded = %+v", loaded[0])
	}
	// The roll-up must count the persisted recurrence, not just the record.
	summaries := Summaries(store.Records(), loaded)
	if summaries[0].Recurrences != 1 || summaries[0].LastRecurrence != "2026-11-10T00:00:00Z" {
		t.Fatalf("summary = %+v", summaries[0])
	}
}
