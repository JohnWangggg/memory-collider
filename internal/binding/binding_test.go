package binding

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

// The absence of bindings.yaml is the normal state of a fresh home, and every
// caller treats the empty table as usable. Returning an error here would make
// `collider adopt` fail on the first run of a new machine.
func TestLoadOfAMissingFileIsAnEmptyTable(t *testing.T) {
	table, err := Load(filepath.Join(t.TempDir(), "bindings.yaml"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if table.Version != Version || len(table.Bindings) != 0 {
		t.Fatalf("table = %+v", table)
	}
}

// A truncated or hand-mangled table must not be read as "no bindings": that would
// silently drop the Mem ids and re-create every skill in Nowledge Mem.
func TestLoadRefusesACorruptTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.yaml")
	if err := os.WriteFile(path, []byte("version: \"1\"\nbindings: [oops\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("a corrupt table must be an error")
	} else if !strings.Contains(err.Error(), path) {
		t.Fatalf("the error must name the file: %v", err)
	}
}

func TestSaveRoundTripsWithTheHeaderAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "bindings.yaml")
	table := &Table{Bindings: []Binding{
		{Skill: "b-skill", Scope: "global", Upstream: "superpowers", MemID: "skill_b"},
		{Skill: "a-skill", Scope: "global", Sources: []string{"/tmp/a"}},
	}}
	if err := table.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), "Nowledge Mem skill binding table") {
		t.Fatalf("the header explains the file to a human reader: %q", raw)
	}
	// Sorted on disk, so a regenerated table does not show a spurious diff.
	if strings.Index(string(raw), "a-skill") > strings.Index(string(raw), "b-skill") {
		t.Fatalf("rows are not sorted by scope then skill: %q", raw)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.Bindings) != 2 || reloaded.Bindings[0].Skill != "a-skill" {
		t.Fatalf("round trip lost a row: %+v", reloaded.Bindings)
	}
}

// Adoption is additive: adopting the same skill from a second target must add the
// source to the existing row, not create a second row that then disagrees about the
// Mem id.
func TestUpsertMergesSourcesInsteadOfDuplicating(t *testing.T) {
	table := &Table{Version: Version}
	table.Upsert(Binding{Skill: "my-debug", Sources: []string{"/a"}, MemID: "skill_1"})
	row := table.Upsert(Binding{Skill: "my-debug", Sources: []string{"/b", "/a"}, Adopted: "2026-11-27"})

	if len(table.Bindings) != 1 {
		t.Fatalf("rows = %d, want one", len(table.Bindings))
	}
	if row.Scope != "global" {
		t.Fatalf("an unset scope must default to global, got %q", row.Scope)
	}
	if strings.Join(row.Sources, ",") != "/a,/b" {
		t.Fatalf("sources = %v, want /a then /b with no duplicate", row.Sources)
	}
	if row.MemID != "skill_1" {
		t.Fatalf("an empty mem id must not erase the bound one: %q", row.MemID)
	}
	if row.Adopted == "" {
		t.Fatal("the adoption stamp must be recorded")
	}
}

// Two scopes are two rows. Collapsing them would point a project skill at a global
// Mem id and report the project's adoption under the wrong name.
func TestTheSameSkillInTwoScopesIsTwoRows(t *testing.T) {
	table := &Table{Version: Version}
	table.Upsert(Binding{Skill: "my-debug", Scope: "global", MemID: "skill_g"})
	table.Upsert(Binding{Skill: "my-debug", Scope: "project:/work/alpha", MemID: "skill_p"})

	if len(table.Bindings) != 2 {
		t.Fatalf("rows = %d, want two", len(table.Bindings))
	}
	if got := table.Find("my-debug", "project:/work/alpha"); got == nil || got.MemID != "skill_p" {
		t.Fatalf("find by scope returned %+v", got)
	}
	if got := table.Find("my-debug", "global"); got == nil || got.MemID != "skill_g" {
		t.Fatalf("find by scope returned %+v", got)
	}
	// A scope that was never bound is not "close enough".
	if got := table.Find("my-debug", "project:/work/beta"); got != nil {
		t.Fatalf("an unbound scope must not borrow a row: %+v", got)
	}
}

func TestRemoveReportsWhetherTheRowExisted(t *testing.T) {
	table := &Table{Version: Version, Bindings: []Binding{
		{Skill: "one", Scope: "global"}, {Skill: "two", Scope: "global"},
	}}
	if !table.Remove("one", "global") {
		t.Fatal("removing a present row must report true")
	}
	if table.Remove("one", "global") {
		t.Fatal("removing an absent row must report false")
	}
	if len(table.Bindings) != 1 || table.Bindings[0].Skill != "two" {
		t.Fatalf("the wrong row survived: %+v", table.Bindings)
	}
}
