package cli

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/outcome"
)

// The note is what turns a second patch into a deeper diagnosis, so it must name
// the days, the newer threads and the friction category, and it must not appear
// for a skill whose guardrail held.
func TestRecurrenceNotesNameTheDaysThreadsAndCategory(t *testing.T) {
	home := t.TempDir()
	if err := outcome.AppendRecurrences(home, []outcome.Recurrence{
		{
			Record:     outcome.Record{Skill: "Systematic-Debugging", CollisionType: "missing_guardrail", FrictionCategory: "blind_guessing"},
			Threads:    []string{"omp-1", "omp-2"},
			Days:       6,
			ObservedAt: "2026-11-20T00:00:00Z",
		},
	}); err != nil {
		t.Fatalf("AppendRecurrences: %v", err)
	}
	notes := recurrenceNotes(home)
	note := notes["systematic-debugging"]
	if note == "" {
		t.Fatalf("no note for the recurring skill: %+v", notes)
	}
	for _, want := range []string{"6 day(s)", "2 newer thread(s)", "blind_guessing"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note %q is missing %q", note, want)
		}
	}
	if _, ok := notes["untouched"]; ok {
		t.Fatalf("a skill with no recurrence must not get a note")
	}
}
