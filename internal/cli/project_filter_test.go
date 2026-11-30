package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

func testFilterConfig(t *testing.T, root string) *config.Config {
	t.Helper()
	cfg := config.Default(t.TempDir())
	cfg.Scopes.Projects = []config.ProjectScope{{
		ID:      "crawler",
		Root:    root,
		Targets: []config.Target{{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300}},
	}}
	return cfg
}

// ProjectHint is the session's working directory for claude_code and a
// human-written title for Nowledge Mem, so the filter must match paths only. A
// title match would quietly pull unrelated conversations into a project run.
func TestProjectFilterKeepsOnlyPathsInsideTheProject(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "crawler")
	cfg := testFilterConfig(t, repo)
	filter, err := newProjectFilter(cfg, repo)
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if filter.scope != "project:crawler" {
		t.Fatalf("configured project must map to its scope, got %q", filter.scope)
	}

	kept, err := applyProjectFilter([]trace.Thread{
		{ID: "inside", ProjectHint: filepath.Join(repo, "internal", "crawl")},
		{ID: "nested-twin", ProjectHint: repo + "-old"},
		{ID: "sibling", ProjectHint: filepath.Join(filepath.Dir(repo), "crawler-other")},
		{ID: "title", ProjectHint: "长任务：修 curl 超时"},
		{ID: "empty"},
	}, filter)
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if len(kept) != 1 || kept[0].ID != "inside" {
		t.Fatalf("only the thread inside the repo may survive, got %+v", kept)
	}
}

func TestProjectFilterExplainsAnEmptyResult(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "crawler")
	cfg := testFilterConfig(t, repo)
	filter, _ := newProjectFilter(cfg, repo)
	_, err := applyProjectFilter([]trace.Thread{
		{ID: "title", ProjectHint: "修 curl 超时"},
		{ID: "elsewhere", ProjectHint: filepath.Join(t.TempDir(), "other")},
	}, filter)
	if err == nil {
		t.Fatal("an empty result must be an error, not a silent zero-report run")
	}
	if !strings.Contains(err.Error(), "1 outside it") || !strings.Contains(err.Error(), "1 with no project path") {
		t.Fatalf("the message must separate the two reasons: %v", err)
	}
}

func TestProjectFilterDoesNotTreatATitleAsADirectory(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "crawler")
	cfg := testFilterConfig(t, repo)
	filter, _ := newProjectFilter(cfg, repo)
	// A Mem thread's Title is prose and its ProjectHint is empty unless the source
	// recorded a working directory. Reading the title as a path is what made every
	// Mem thread look like an unconfirmed project the moment a remote gateway existed.
	_, err := applyProjectFilter([]trace.Thread{{ID: "mem", Title: "修 curl 超时"}}, filter)
	if err == nil {
		t.Fatal("a title is not a project path; the thread must not be silently kept")
	}
	if strings.Contains(err.Error(), "/Users") {
		t.Fatalf("the title leaked into the message as a path: %v", err)
	}
}

func TestProjectFilterIsInactiveWithoutTheFlag(t *testing.T) {
	filter, err := newProjectFilter(config.Default(t.TempDir()), "")
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if filter.active() {
		t.Fatal("no --project means no filtering")
	}
	threads := []trace.Thread{{ID: "a"}, {ID: "b"}}
	kept, err := applyProjectFilter(threads, filter)
	if err != nil || len(kept) != 2 {
		t.Fatalf("inactive filter dropped threads: %v %+v", err, kept)
	}
}

func TestProjectFilterAcceptsAPathThatIsNotConfigured(t *testing.T) {
	cfg := config.Default(t.TempDir())
	repo := filepath.Join(t.TempDir(), "unregistered")
	filter, err := newProjectFilter(cfg, repo)
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if filter.scope != "" {
		t.Fatalf("an unconfigured path must not invent a scope, got %q", filter.scope)
	}
	if !strings.Contains(filter.describe(), "not a configured project") {
		t.Fatalf("describe must say the path is unregistered: %s", filter.describe())
	}
	kept, err := applyProjectFilter([]trace.Thread{{ID: "in", ProjectHint: repo}}, filter)
	if err != nil || len(kept) != 1 {
		t.Fatalf("filtering a bare path must work: %v %+v", err, kept)
	}
}
