package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOfAMissingFileIsAnEmptyRegistry(t *testing.T) {
	home := t.TempDir()
	registry, err := Load(home)
	if err != nil {
		t.Fatalf("a new machine must start: %v", err)
	}
	if registry.Len() != 0 {
		t.Fatalf("nothing is confirmed yet: %+v", registry.Entries())
	}
}

func TestConfirmRoundTripsAt0600(t *testing.T) {
	home := t.TempDir()
	registry, err := Load(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := registry.Confirm("/Users/dev/secret-project", Local, "cli", "work for the client"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := registry.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("the registry names client projects, so it is private: %o", mode)
	}
	reloaded, err := Load(home)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	verdict := reloaded.Decide("/Users/dev/secret-project/")
	if !verdict.Known || verdict.Privacy != Local {
		t.Fatalf("a trailing separator is the same project: %+v", verdict)
	}
}

func TestCorruptRegistryIsAnErrorNotAnEmptySet(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(FilePath(home)), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(FilePath(home), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(home); err == nil {
		t.Fatal("forgetting every confirmation is the one failure this file prevents")
	}
}

func TestUnknownPrivacyLevelIsRejectedOnLoad(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(FilePath(home)), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := `{"version":"1","projects":[{"project":"/p","privacy":"maybe","confirmed_at":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(FilePath(home), []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "maybe") {
		t.Fatalf("an unreadable level must be named: %v", err)
	}
}

func TestSettleBlocksRemoteEgressForAnUnknownProject(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	_, err := Settle(registry, []string{"/Users/dev/new-thing"}, true)
	if err == nil {
		t.Fatal("an unconfirmed project must not reach a remote gateway")
	}
	if !strings.Contains(err.Error(), "has not been seen before") || !strings.Contains(err.Error(), "--privacy local") {
		t.Fatalf("the error must name the fix: %v", err)
	}
	if registry.Len() != 0 {
		t.Fatalf("a refused project must not be recorded as if confirmed: %+v", registry.Entries())
	}
}

func TestSettleRecordsUnknownProjectsOnALocalRun(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	verdicts, err := Settle(registry, []string{"/Users/dev/new-thing"}, false)
	if err != nil {
		t.Fatalf("a local-only run cannot leak, so it must not block: %v", err)
	}
	if len(verdicts) != 1 || !verdicts[0].Known || verdicts[0].Privacy != Local {
		t.Fatalf("the project must be settled as local: %+v", verdicts)
	}
	if registry.Len() != 1 {
		t.Fatalf("the settlement must be recorded: %+v", registry.Entries())
	}
	if err := registry.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	reloaded, err := Load(home)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if verdict := reloaded.Decide("/Users/dev/new-thing"); verdict.Privacy != Local {
		t.Fatalf("the settled level must survive a restart: %+v", verdict)
	}
}

func TestSettleWithholdsALocalProjectInARemoteRun(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/Users/dev/client-work", Local, "cli", ""); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	verdicts, err := Settle(registry, []string{"/Users/dev/client-work"}, true)
	if err != nil {
		t.Fatalf("a confirmed lock is settled already, so the run must not stop: %v", err)
	}
	if len(verdicts) != 1 || !verdicts[0].Withheld {
		t.Fatalf("a local-locked project in a remote run must be marked withheld: %+v", verdicts)
	}
}

func TestSettleDoesNotWithholdALocalProjectInALocalRun(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/Users/dev/client-work", Local, "cli", ""); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	verdicts, err := Settle(registry, []string{"/Users/dev/client-work"}, false)
	if err != nil {
		t.Fatalf("a local run cannot leak: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Withheld {
		t.Fatalf("nothing leaves on a local run, so nothing is withheld: %+v", verdicts)
	}
}

func TestSettleLetsAConfirmedRemoteProjectThrough(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/Users/dev/open-source", Remote, "cli", "public repo"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	verdicts, err := Settle(registry, []string{"/Users/dev/open-source"}, true)
	if err != nil {
		t.Fatalf("a confirmed remote project may be sent: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Privacy != Remote {
		t.Fatalf("the verdict must carry the confirmed level: %+v", verdicts)
	}
}

func TestSettleReportsEveryBlockedProjectAtOnce(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	blocked, err := Settle(registry, []string{"/a", "/b", "/a"}, true)
	if err == nil {
		t.Fatal("both projects are unknown")
	}
	if len(blocked) != 2 {
		t.Fatalf("one verdict per distinct project: %+v", blocked)
	}
	if !strings.Contains(err.Error(), "/a ") || !strings.Contains(err.Error(), "/b ") {
		t.Fatalf("one command should show every project that needs an answer: %v", err)
	}
}

func TestSaveIsSkippedWhenNothingChanged(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/p", Local, "cli", ""); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := registry.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	before, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	reloaded, _ := Load(home)
	if err := reloaded.Save(); err != nil {
		t.Fatalf("second save: %v", err)
	}
	after, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("a read-only patrol must not rewrite the registry")
	}
}

func TestForgetAsksTheQuestionAgain(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/p", Remote, "cli", ""); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !registry.Forget("/p") {
		t.Fatal("forget must report that it removed something")
	}
	if registry.Forget("/p") {
		t.Fatal("forgetting twice is a no-op")
	}
	if verdict := registry.Decide("/p"); verdict.Known {
		t.Fatalf("a forgotten project is unknown again: %+v", verdict)
	}
}

func TestKeyRejectsWhatIsNotAProject(t *testing.T) {
	for _, raw := range []string{"", "   ", ".", "/"} {
		if got := Key(raw); got != "" {
			t.Fatalf("Key(%q) = %q, want empty", raw, got)
		}
	}
	if got := Key("/a/b/../c/"); got != "/a/c" {
		t.Fatalf("Key must clean the path: %q", got)
	}
}

func TestEntriesAreSortedForStableDiffs(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	for _, name := range []string{"/z", "/a", "/m"} {
		if err := registry.Confirm(name, Local, "cli", ""); err != nil {
			t.Fatalf("confirm: %v", err)
		}
	}
	entries := registry.Entries()
	want := []string{"/a", "/m", "/z"}
	for index, entry := range entries {
		if entry.Project != want[index] {
			t.Fatalf("entry %d = %q, want %q", index, entry.Project, want[index])
		}
	}
}

func TestSavedFileIsReadableByTheNextVersion(t *testing.T) {
	home := t.TempDir()
	registry, _ := Load(home)
	if err := registry.Confirm("/p", Local, "cli", "note"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := registry.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(FilePath(home))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var file struct {
		Version  string  `json:"version"`
		Projects []Entry `json:"projects"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("the file must be valid JSON: %v", err)
	}
	if file.Version != "1" || len(file.Projects) != 1 || file.Projects[0].Privacy != Local {
		t.Fatalf("unexpected shape: %+v", file)
	}
}
