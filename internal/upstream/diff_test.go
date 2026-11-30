package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lockWith(name string, skills map[string]map[string]string) *Lockfile {
	entry := LockEntry{Type: "git", Skills: map[string]LockSkill{}}
	for skill, files := range skills {
		entry.Skills[skill] = LockSkill{Path: skill, Hash: files}
	}
	return &Lockfile{Version: "1", Upstreams: map[string]LockEntry{name: entry}}
}

func TestDiffReportsAddedChangedAndRemovedSkills(t *testing.T) {
	lock := lockWith("up", map[string]map[string]string{
		"changed": {"SKILL.md": "aaa", "notes.md": "bbb"},
		"removed": {"SKILL.md": "ccc"},
		"stable":  {"SKILL.md": "ddd"},
	})
	fetched := Fetched{
		Name:   "up",
		Commit: "0123456789abcdef",
		Skills: []Skill{
			{Name: "added", Path: "added", Files: map[string]string{"SKILL.md": "111"}},
			{Name: "changed", Path: "changed", Files: map[string]string{"SKILL.md": "aaa", "notes.md": "999"}},
			{Name: "stable", Path: "stable", Files: map[string]string{"SKILL.md": "ddd"}},
		},
	}

	diff := Diff(lock, fetched)
	if diff.Empty() {
		t.Fatal("a lockfile that disagrees with the fetch must not read as empty")
	}
	if len(diff.Skills) != 3 {
		t.Fatalf("skills = %+v; a stable skill must not be reported", diff.Skills)
	}
	status := map[string]string{}
	for _, sk := range diff.Skills {
		status[sk.Skill] = sk.Status
	}
	want := map[string]string{"added": "added", "changed": "changed", "removed": "removed"}
	for skill, wantStatus := range want {
		if status[skill] != wantStatus {
			t.Fatalf("%s status = %q, want %q", skill, status[skill], wantStatus)
		}
	}
	for _, sk := range diff.Skills {
		if sk.Skill != "changed" {
			continue
		}
		// Only the file whose hash moved: SKILL.md is identical on both sides.
		if len(sk.Changed) != 1 || sk.Changed[0].Path != "notes.md" {
			t.Fatalf("changed files = %+v", sk.Changed)
		}
		if sk.Changed[0].Before != "bbb" || sk.Changed[0].After != "999" {
			t.Fatalf("hashes = %+v", sk.Changed[0])
		}
	}
}

func TestDiffOfAnUnchangedUpstreamIsEmpty(t *testing.T) {
	lock := lockWith("up", map[string]map[string]string{"alpha": {"SKILL.md": "aaa"}})
	fetched := Fetched{Name: "up", Commit: "deadbeef", Skills: []Skill{{Name: "alpha", Path: "alpha", Files: map[string]string{"SKILL.md": "aaa"}}}}
	if diff := Diff(lock, fetched); !diff.Empty() {
		t.Fatalf("diff = %+v, want empty", diff)
	}
	if got := Summarize(Diff(lock, fetched)); got != "" {
		t.Fatalf("Summarize = %q, want empty", got)
	}
}

func TestDiffAgainstAnAbsentUpstreamFindsEverySkill(t *testing.T) {
	fetched := Fetched{Name: "fresh", Skills: []Skill{{Name: "alpha", Path: "alpha", Files: map[string]string{"SKILL.md": "aaa"}}}}
	diff := Diff(&Lockfile{Version: "1", Upstreams: map[string]LockEntry{}}, fetched)
	if len(diff.Skills) != 1 || diff.Skills[0].Status != "added" {
		t.Fatalf("diff = %+v", diff)
	}
}

func TestSummarizeNamesEachFileThatMoved(t *testing.T) {
	diff := UpstreamDiff{
		Name:   "up",
		Commit: "0123456789abcdef",
		Skills: []SkillDiff{
			{Skill: "added", Status: "added", Changed: []FileChange{{Path: "SKILL.md", After: "111"}}},
			{Skill: "changed", Status: "changed", Changed: []FileChange{{Path: "notes.md", Before: "bbb", After: "999"}}},
			{Skill: "removed", Status: "removed", Changed: []FileChange{{Path: "SKILL.md", Before: "ccc"}}},
		},
	}
	got := Summarize(diff)
	for _, want := range []string{"up @ 01234567", "added", "+ SKILL.md", "changed", "~ notes.md", "removed", "- SKILL.md"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Summarize missing %q:\n%s", want, got)
		}
	}
}

func TestPruneBasesDropsSnapshotsOfRemovedSkills(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"alpha", "removed"} {
		dir := BaseDir(home, "up", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte("# "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	removed, err := PruneBases(home, Fetched{Name: "up", Skills: []Skill{{Name: "alpha"}}})
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if len(removed) != 1 || removed[0] != "removed" {
		t.Fatalf("removed = %v", removed)
	}
	if _, err := os.Stat(BaseDir(home, "up", "alpha")); err != nil {
		t.Fatalf("a live skill's base must survive: %v", err)
	}
	if _, err := os.Stat(BaseDir(home, "up", "removed")); !os.IsNotExist(err) {
		t.Fatalf("a deleted skill's base must be pruned (err %v)", err)
	}
}

func TestDiffOfOKFContentSkillUsesItsBytes(t *testing.T) {
	// An OKF note has no Files map at all; comparing Files reported every file
	// of every note as deleted on every sync, so the diff never settled.
	same := Skill{Name: "note", Path: "note", Content: map[string]string{SkillFileName: "---\nname: note\n---\n# note\n"}}
	lock := &Lockfile{Version: "1", Upstreams: map[string]LockEntry{"pack": {
		Type: "okf",
		Skills: map[string]LockSkill{
			"note": {Path: "note", Hash: same.Hashes()},
		},
	}}}
	if diff := Diff(lock, Fetched{Name: "pack", Type: "okf", Skills: []Skill{same}}); !diff.Empty() {
		t.Fatalf("unchanged OKF note diffed as %+v, want empty", diff.Skills)
	}

	moved := Skill{Name: "note", Path: "note", Content: map[string]string{SkillFileName: "---\nname: note\n---\n# note, revised\n"}}
	diff := Diff(lock, Fetched{Name: "pack", Type: "okf", Skills: []Skill{moved}})
	if len(diff.Skills) != 1 || diff.Skills[0].Status != "changed" {
		t.Fatalf("diff = %+v, want one changed note", diff.Skills)
	}
	changed := diff.Skills[0].Changed
	if len(changed) != 1 || changed[0].Path != SkillFileName || changed[0].Before == changed[0].After {
		t.Fatalf("changed = %+v, want %s to move", changed, SkillFileName)
	}
}
