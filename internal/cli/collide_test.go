package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

func TestParseSourcesSelectsFamiliesAndKeepsOldTags(t *testing.T) {
	all := parseSources("")
	if !all.nowledgeMem || !all.claudeCode || !all.openCode || !all.cursorStore {
		t.Fatalf("empty selection must read every family: %+v", all)
	}
	if all.memSource != "" {
		t.Fatalf("empty selection must not pin a Mem source: %q", all.memSource)
	}

	stores := parseSources("opencode,cursor")
	if stores.nowledgeMem && stores.memSource == "" {
		t.Fatalf("cursor must imply the Mem tag as well: %+v", stores)
	}
	if !stores.openCode || !stores.cursorStore || stores.claudeCode {
		t.Fatalf("family filter wrong: %+v", stores)
	}

	legacy := parseSources("omp")
	if !legacy.nowledgeMem || legacy.memSource != "omp" {
		t.Fatalf("a Mem source tag must still work: %+v", legacy)
	}
	// omp is both a Mem source tag and a local store, like cursor: the tag keeps
	// meaning the Mem mirror, and the store comes along because the mirror is a
	// flattened copy of what the store holds.
	if !legacy.ompStore {
		t.Fatalf("omp must also read its local store, like cursor: %+v", legacy)
	}
	if legacy.claudeCode || legacy.openCode || legacy.cursorStore {
		t.Fatalf("an omp selection must not read unrelated stores: %+v", legacy)
	}

	claude := parseSources("claude_code")
	if !claude.claudeCode || claude.openCode || claude.cursorStore || claude.nowledgeMem {
		t.Fatalf("claude_code alone: %+v", claude)
	}
}

func TestPrintEstimateDoesNotRenderUnknownRemoteCostAsZero(t *testing.T) {
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	printEstimate(cmd, collide.Estimate{
		Screened: 1,
		Selected: 1,
		Stage1:   collide.StageEstimate{Model: "remote", InTokens: 1000, OutTokens: 400},
		Stage2:   collide.StageEstimate{Model: "remote", InTokens: 2000, OutTokens: 700, UpperBound: true},
		Total:    collide.StageEstimate{Model: "remote", InTokens: 3000, OutTokens: 1100},
		Notes:    []string{"stage 1 and stage 2 use a remote gateway without pricing_per_1m"},
	})
	text := out.String()
	if !strings.Contains(text, "unknown") {
		t.Fatalf("unpriced dry-run cost must print as unknown:\n%s", text)
	}
	if strings.Contains(text, "0.0000") {
		t.Fatalf("unpriced dry-run cost must not look free:\n%s", text)
	}
}

// A thread id names the one adapter that can hold it. Reading every family and
// filtering afterwards is what made `--thread` page a 3 GB store for one thread.
func TestThreadAdapterNarrowsToTheFamilyThatCanHoldTheID(t *testing.T) {
	cases := []struct {
		id   string
		want sourceSelection
	}{
		{"claude-code-abc", sourceSelection{claudeCode: true}},
		{"opencode-abc", sourceSelection{openCode: true}},
		{"cursor-abc", sourceSelection{nowledgeMem: true, cursorStore: true}},
		{"omp-abc", sourceSelection{nowledgeMem: true, ompStore: true}},
		{"3f2b1c9e-uuid", sourceSelection{nowledgeMem: true}},
	}
	for _, tc := range cases {
		if got := threadAdapter(tc.id); got != tc.want {
			t.Errorf("threadAdapter(%q) = %+v, want %+v", tc.id, got, tc.want)
		}
	}
}

func TestIntersectKeepsOnlyTheFamiliesBothAllow(t *testing.T) {
	both := parseSources("").intersect(threadAdapter("claude-code-abc"))
	if !both.claudeCode || both.nowledgeMem || both.openCode || both.cursorStore {
		t.Fatalf("claude-code id must leave only the Claude Code adapter: %+v", both)
	}
	none := parseSources("omp").intersect(threadAdapter("claude-code-abc"))
	if none.claudeCode || none.nowledgeMem || none.openCode || none.cursorStore {
		t.Fatalf("contradictory flags must read nothing: %+v", none)
	}
}

// The configured space list is the whole list. Reading only element 0 left every
// space after the first as dead config.
func TestMemSpacesReadsEveryConfiguredSpace(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.LocalSources.NowledgeMem.Spaces = []string{"alpha", "beta"}
	got := memSpaces(cfg, "", nil)
	if len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("memSpaces = %v, want both configured spaces", got)
	}
	if one := memSpaces(cfg, "work", nil); len(one) != 1 || one[0] != "work" {
		t.Fatalf("--space must name exactly one space, got %v", one)
	}
	cfg.LocalSources.NowledgeMem.Spaces = nil
	if def := memSpaces(cfg, "", nil); len(def) != 1 || def[0] != "" {
		t.Fatalf("an unconfigured space list keeps the server default, got %v", def)
	}
}

// A project that declares its Mem spaces must not read the others: the
// declaration is a privacy promise, and narrowing after the read keeps the
// promise only on paper.
func TestProjectScopeNarrowsTheMemSpacesItDeclares(t *testing.T) {
	cfg := config.Default(t.TempDir())
	cfg.LocalSources.NowledgeMem.Spaces = []string{"alpha", "beta", "gamma"}
	if got := memSpaces(cfg, "", []string{"beta"}); len(got) != 1 || got[0] != "beta" {
		t.Fatalf("memSpaces = %v, want only the declared space", got)
	}
	if got := memSpaces(cfg, "gamma", []string{"beta"}); len(got) != 1 || got[0] != "gamma" {
		t.Fatalf("the flag must win over the declaration, got %v", got)
	}
	if problem := projectSpaceProblem(cfg, []string{"beta", "delta"}); !strings.Contains(problem, "delta") {
		t.Fatalf("a space the Mem config does not list must be named, got %q", problem)
	}
	if problem := projectSpaceProblem(cfg, []string{"beta"}); problem != "" {
		t.Fatalf("a declared space that is configured is fine, got %q", problem)
	}
}

// writeClaudeSession puts one minimal session under the logs directory. The loader
// only needs a user message and a file name; the name is the thread id.
func writeClaudeSession(t *testing.T, dir, name string, mtime time.Time) string {
	t.Helper()
	sessionDir := filepath.Join(dir, "-Users-a-proj")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := `{"cwd":"/Users/a/proj","message":{"role":"user","content":"read the log"}}
`
	path := filepath.Join(sessionDir, name+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	return path
}

// traceOnlyConfig enables Claude Code on a temp logs dir and switches off every
// other adapter, so a test can tell which one answered.
func traceOnlyConfig(t *testing.T, logsDir string) *config.Config {
	t.Helper()
	cfg := config.Default(t.TempDir())
	cfg.LocalSources.ClaudeCode.Enabled = true
	cfg.LocalSources.ClaudeCode.LogsDir = logsDir
	cfg.LocalSources.NowledgeMem.Enabled = false
	cfg.LocalSources.OpenCode.Enabled = false
	cfg.LocalSources.Cursor.Enabled = false
	return cfg
}

// `collider collide --thread claude-code-X` used to load every session in the logs
// directory and leave the id unapplied, so the wrong conversation could be
// collided under the named id.
func TestReadTracesNamedClaudeThreadReadsOnlyThatSession(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeClaudeSession(t, dir, "wanted", now.AddDate(0, 0, -30))
	writeClaudeSession(t, dir, "other", now.Add(-time.Minute))
	cfg := traceOnlyConfig(t, dir)

	cmd, _, _ := newTestCmd(t)
	threads, err := readTraces(context.Background(), cmd, cfg, traceRead{
		ThreadID: "claude-code-wanted",
		Days:     7,
		Limit:    20,
		Window:   20,
	})
	if err != nil {
		t.Fatalf("readTraces: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != "claude-code-wanted" {
		t.Fatalf("threads = %+v, want exactly the named session (and not the newer one)", threads)
	}
}

// A Space exists only in Nowledge Mem. Reading the local adapters for `--space`
// returned threads that were never in that space, so the flag did not narrow.
func TestReadTracesSpaceSkipsLocalAdapters(t *testing.T) {
	dir := t.TempDir()
	writeClaudeSession(t, dir, "local", time.Now().Add(-time.Minute))
	cfg := traceOnlyConfig(t, dir)

	cmd, _, _ := newTestCmd(t)
	threads, err := readTraces(context.Background(), cmd, cfg, traceRead{
		Space:  "work",
		Days:   7,
		Limit:  20,
		Window: 20,
	})
	if err != nil {
		t.Fatalf("readTraces: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("a space names Mem only, got %d thread(s) from the local adapters", len(threads))
	}
}

// recordingMCP answers every tool call with an empty thread listing and records
// the space_id each thread_search was scoped to.
func recordingMCP(t *testing.T, spaces *[]string, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-space")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-06-18\"}}\n"))
			return
		}
		text := `{}`
		if body.Params.Name == "thread_search" {
			if space, ok := body.Params.Arguments["space_id"].(string); ok {
				mu.Lock()
				*spaces = append(*spaces, space)
				mu.Unlock()
			}
			text = `{"threads":[]}`
		}
		payload, err := json.Marshal(text)
		if err != nil {
			t.Errorf("marshal: %v", err)
			return
		}
		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"isError\":false,\"content\":[{\"type\":\"text\",\"text\":" + string(payload) + "}]}}\n"))
	}))
	t.Cleanup(server.Close)
	return server
}

// Every configured space is forwarded, in order. The old loader read element 0
// and left the rest of the list unused.
func TestLoadMemThreadsReadsEveryConfiguredSpace(t *testing.T) {
	var (
		mu      sync.Mutex
		queried []string
	)
	server := recordingMCP(t, &queried, &mu)

	cmd, _, _ := newTestCmd(t)
	threads, err := loadMemThreads(context.Background(), cmd, trace.NmemOptions{
		MCPURL:   server.URL,
		APIURL:   server.URL,
		Limit:    5,
		MinMsgs:  8,
		MaxMsgs:  20,
		PageSize: 200,
	}, []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("loadMemThreads: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("threads = %d, want none", len(threads))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queried) != 2 || queried[0] != "alpha" || queried[1] != "beta" {
		t.Fatalf("thread_search spaces = %v, want [alpha beta]", queried)
	}
}

// historicalRuleRoots is how projects that never made it into the config still
// contribute cross-project evidence (设计规格 §11): the apply ledger remembers
// every rules file collider wrote, and forgetting them would make recurrence
// detection depend on whether the user bothered to register the project.
func TestHistoricalRuleRootsExcludesGlobalFileAndNonRulesPaths(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(t.TempDir(), ".claude", "CLAUDE.md")
	rows := []appliedEntry{
		{CollisionType: "new_rule", Path: "/repo-a/AGENTS.md"},
		{CollisionType: "new_rule", Path: "/repo-b/CLAUDE.md"},
		{CollisionType: "new_rule", Path: global},
		{CollisionType: "new_rule", Path: "/repo-c/notes.md"},
		{CollisionType: "missing_guardrail", Path: "/repo-d/AGENTS.md"},
	}
	var lines []string
	for _, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(raw))
	}
	if err := os.WriteFile(filepath.Join(state, "applied.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	roots := historicalRuleRoots(home, global)

	if len(roots) != 2 {
		t.Fatalf("roots = %v", roots)
	}
	for _, root := range roots {
		if root == filepath.Dir(global) {
			t.Fatalf("the global file's directory is not a project: %v", roots)
		}
	}
}
