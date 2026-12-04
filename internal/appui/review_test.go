package appui

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/tui"
)

func reviewTestItem() tui.Item {
	base := "---\nname: demo\ndescription: Demo\n---\n\nold\n"
	item := tui.Item{ID: "col_1", Skill: "demo", Decision: tui.Pending, MemEnabled: true, Patched: base, HasHash: true}
	return *item.WithBase(base)
}

func TestReviewCommitIgnoreCarriesScopeAndReason(t *testing.T) {
	item := reviewTestItem()
	r := &reviewUI{items: []tui.Item{item}, ignoreScope: 2, ignoreNote: "wait for upstream"}
	r.commitIgnore(&r.items[0])
	got := r.items[0]
	if got.Decision != tui.Ignore || got.Scope != "global" || got.Until != "upstream_change" || got.Reason != "wait for upstream" {
		t.Fatalf("ignore decision not carried back: %+v", got)
	}
}

func TestReviewSaveEditValidatesAndRerendersDiff(t *testing.T) {
	item := reviewTestItem()
	r := &reviewUI{items: []tui.Item{item}, editing: true, editIndex: 0}
	r.editDraft = strings.Replace(item.Patched, "old", "old\nnew guardrail", 1)
	r.saveEdit(&r.items[0])
	if r.editError != "" {
		t.Fatalf("valid edit rejected: %s", r.editError)
	}
	if !r.items[0].Edited || !strings.Contains(r.items[0].Diff, "+new guardrail") {
		t.Fatalf("edit did not update patched text and diff: %+v", r.items[0])
	}
}

func TestReviewSaveEditRejectsWrongSkillName(t *testing.T) {
	item := reviewTestItem()
	r := &reviewUI{items: []tui.Item{item}, editing: true, editIndex: 0}
	r.editDraft = strings.Replace(item.Patched, "name: demo", "name: other", 1)
	r.saveEdit(&r.items[0])
	if r.editError == "" || r.items[0].Edited {
		t.Fatalf("wrong skill name must stay unapplied: err=%q item=%+v", r.editError, r.items[0])
	}
}
