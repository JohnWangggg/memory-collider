package appui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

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

func TestReviewNativeControlsDriveDecisions(t *testing.T) {
	first := reviewTestItem()
	second := reviewTestItem()
	second.ID = "col_2"
	second.Skill = "demo"
	second.CollisionType = "missing_guardrail"
	r := &reviewUI{items: []tui.Item{first, second}, skinIndex: 0, editIndex: -1, ignoreIndex: -1}
	tester := ui.NewTester(func(c *ui.Context) { r.view(c) }, 1180, 780)
	if err := tester.Click("接受"); err != nil {
		t.Fatalf("accept button not clickable: %v", err)
	}
	if r.items[0].Decision != tui.Accept || r.cursor != 1 {
		t.Fatalf("accept did not record and advance: cursor=%d items=%+v", r.cursor, r.items)
	}
	if err := tester.Click("跳过"); err != nil {
		t.Fatalf("skip button not clickable: %v", err)
	}
	if r.items[1].Decision != tui.Skip {
		t.Fatalf("skip did not record: %+v", r.items[1])
	}
	if err := tester.Click("撤销"); err != nil {
		t.Fatalf("undo button not clickable: %v", err)
	}
	if r.items[1].Decision != tui.Pending || r.cursor != 1 {
		t.Fatalf("undo did not restore the last row to pending: cursor=%d items=%+v", r.cursor, r.items)
	}
	if err := tester.Click("Mem: 提议"); err != nil {
		t.Fatalf("mem toggle not clickable: %v", err)
	}
	if r.items[1].MemEnabled {
		t.Fatalf("mem toggle did not reach the decision payload: %+v", r.items[1])
	}
}
