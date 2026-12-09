package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// briefMCP fakes the read tools of the five-step pipeline. Each tool answers with the
// body registered for it, inside the MCP text envelope the real server sends.
func briefMCP(t *testing.T, bodies map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-brief")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-06-18\"}}\n"))
			return
		}
		text, known := bodies[body.Params.Name]
		if !known {
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"isError\":true,\"content\":[{\"type\":\"text\",\"text\":\"unknown tool\"}]}}\n"))
			return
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

func briefConfig(url string) *config.Config {
	cfg := config.Default("/tmp/brief-home")
	cfg.LocalSources.NowledgeMem.MCPURL = url
	cfg.LocalSources.NowledgeMem.Enabled = true
	cfg.LocalSources.NowledgeMem.Spaces = []string{"work"}
	return cfg
}

func TestLoadBriefingReadsEveryStepAndKeepsTheirShape(t *testing.T) {
	server := briefMCP(t, map[string]string{
		mem.ToolGetSpaceProfile: `{"status":"success","space":{"id":"work","key":"work","name":"Work",
			"instructions":"Always answer in Chinese.","defaultRetrievalMode":"strict",
			"usage":{"memories":42,"threads":9,"hasWorkingMemory":true}}}`,
		mem.ToolReadWorkingMemory: `{"exists":true,"date":"2026-11-27","content":"# Focus\n- 暗网平台手册\n- T08 首验"}`,
		mem.ToolFindSkills:        `{"matches":[{"id":"skill_7","name":"debug-with-evidence","description":"read the log first"}]}`,
		mem.ToolListCrystals:      `{"total":2,"crystals":[{"id":"c1","title":"no guessing","content_preview":"read logs before patching","unit_type":"procedure","importance":0.85,"archived":false,"sources":[{"id":"src-1","title":"incident log"}]},{"id":"c2","title":"old","archived":true}]}`,
		mem.ToolListCommunities:   `{"total":1,"communities":[{"id":"comm-1","name":"alpha-router","summary":"file-layer rollback loop","member_count":18}]}`,
	})
	home := t.TempDir()
	t.Setenv("MEMORY_COLLIDER_HOME", home)
	cmd, out, errOut := newTestCmd(t)

	briefing := loadBriefing(cmd, briefConfig(server.URL), "work", "修一个 CI 失败", 7)
	if len(out.String()) != 0 {
		t.Fatalf("a briefing is stderr chatter, not stdout data: %q", out.String())
	}
	if briefing.SpaceID != "work" || briefing.Instructions != "Always answer in Chinese." {
		t.Fatalf("step 1 lost: %+v\nstderr=%s", briefing, errOut.String())
	}
	if briefing.Memories != 42 {
		t.Fatalf("the memory count tells empty from unreachable: %+v", briefing)
	}
	if !strings.Contains(briefing.WorkingMemory, "暗网平台手册") {
		t.Fatalf("step 2 lost: %q", briefing.WorkingMemory)
	}
	if len(briefing.Skills) != 1 || briefing.Skills[0].ID != "skill_7" || briefing.Skills[0].Name != "debug-with-evidence" {
		t.Fatalf("step 3 lost: %+v", briefing.Skills)
	}
	// An archived crystal is retained history, not a live constraint.
	if len(briefing.Crystals) != 1 || briefing.Crystals[0] != "no guessing" {
		t.Fatalf("archived crystals must not be advertised: %+v", briefing.Crystals)
	}
	if len(briefing.CrystalDetails) != 1 || !strings.Contains(briefing.CrystalDetails[0].Body, "read logs before patching") || len(briefing.CrystalDetails[0].SourceIDs) != 1 {
		t.Fatalf("crystal body or provenance lost in briefing: %+v", briefing.CrystalDetails)
	}
	if len(briefing.Communities) != 1 || briefing.Communities[0].ID != "comm-1" || briefing.Communities[0].MemberCount != 18 {
		t.Fatalf("communities lost in briefing: %+v", briefing.Communities)
	}
	if !strings.Contains(errOut.String(), "mem: 42 memory(ies), 1 compiled skill(s), 1 crystal(s)") {
		t.Fatalf("the read must be visible on stderr: %q", errOut.String())
	}
}

func TestLoadBriefingStopsWhenTheSpaceIsGone(t *testing.T) {
	server := briefMCP(t, map[string]string{
		mem.ToolGetSpaceProfile: `{"status":"error"}`,
	})
	home := t.TempDir()
	t.Setenv("MEMORY_COLLIDER_HOME", home)
	cmd, _, errOut := newTestCmd(t)

	briefing := loadBriefing(cmd, briefConfig(server.URL), "renamed", "debug", 7)
	if !briefing.Empty() {
		t.Fatalf("a missing space must leave the run briefless, got %+v", briefing)
	}
	if !strings.Contains(errOut.String(), "space renamed") {
		t.Fatalf("the failure must be named: %q", errOut.String())
	}
	// One failed profile read must not become four failed calls.
	if strings.Count(errOut.String(), "warn:") != 1 {
		t.Fatalf("the loader must stop at the first failure: %q", errOut.String())
	}
}

func TestLoadBriefingIsSilentWhenTheSourceIsOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MEMORY_COLLIDER_HOME", home)
	cmd, _, errOut := newTestCmd(t)

	cfg := briefConfig("http://127.0.0.1:1/mcp")
	cfg.LocalSources.NowledgeMem.Enabled = false
	if briefing := loadBriefing(cmd, cfg, "work", "debug", 7); !briefing.Empty() {
		t.Fatalf("a disabled source must not read: %+v", briefing)
	}
	if errOut.String() != "" {
		t.Fatalf("a disabled source must not warn: %q", errOut.String())
	}
}

func TestBriefingQueryNamesTheWorkBeingAudited(t *testing.T) {
	threads := []trace.Thread{
		{ID: "short", Messages: []trace.Message{{Role: trace.RoleUser, Content: "你好"}}},
		{ID: "long", Messages: []trace.Message{
			{Role: trace.RoleUser, Content: "修一下 CI"},
			{Role: trace.RoleAssistant, Content: "看日志"},
			{Role: trace.RoleUser, Content: "别猜了，先跑 go test ./... 再看失败"},
		}},
	}
	// The longest thread's most recent user message is what the session was about.
	if got := briefingQuery(threads); got != "别猜了，先跑 go test ./... 再看失败" {
		t.Fatalf("query = %q", got)
	}
	if got := briefingQuery(nil); got != briefingFallbackQuery {
		t.Fatalf("a run with no message must still ask something: %q", got)
	}
	featured := strings.Repeat("很长的一段问题", 200)
	if got := briefingQuery([]trace.Thread{{Messages: []trace.Message{{Role: trace.RoleUser, Content: featured}}}}); len([]rune(got)) > briefingQueryChars+1 {
		t.Fatalf("the query must be bounded, got %d runes", len([]rune(got)))
	}
}

func TestTrimBriefingCutsAtALineBoundary(t *testing.T) {
	text := "# Focus\n- 第一件事\n- 第二件事\n- 第三件非常非常长的事情"
	trimmed := trimBriefing(text, 30)
	if strings.HasSuffix(trimmed, "非常非") || strings.Contains(trimmed, "……") {
		t.Fatalf("the cut must land on a line: %q", trimmed)
	}
	if !strings.HasPrefix(trimmed, "# Focus") {
		t.Fatalf("the head must survive: %q", trimmed)
	}
	if got := trimBriefing("short", 100); got != "short" {
		t.Fatalf("a short briefing must pass through: %q", got)
	}
}

// newTestCmd builds a command whose output the test can read. The briefing loader
// writes warnings and the summary to errOut, so both streams have to be capturable.
func newTestCmd(t *testing.T) (*cobra.Command, *strings.Builder, *strings.Builder) {
	t.Helper()
	root := NewRootCmd()
	out := &strings.Builder{}
	errOut := &strings.Builder{}
	root.SetOut(out)
	root.SetErr(errOut)
	cmd, _, err := root.Find([]string{"collide"})
	if err != nil {
		t.Fatalf("find collide: %v", err)
	}
	// cobra's execute() installs a context before a RunE runs; Find() does not, and
	// the Mem client refuses a nil one rather than issuing an uncancellable request.
	cmd.SetContext(context.Background())
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	return cmd, out, errOut
}

// fallbackConfig names a stand-in file and leaves the MCP url empty: the machine
// this feature exists for keeps its working memory on disk and has no server.
func fallbackConfig(path string) *config.Config {
	cfg := config.Default("/tmp/brief-home")
	cfg.LocalSources.NowledgeMem.Enabled = true
	cfg.LocalSources.NowledgeMem.MCPURL = ""
	cfg.LocalSources.NowledgeMem.FallbackWorkingMemoryPath = path
	return cfg
}

// A declared fallback the code never reads is a promise the user can only find
// out about by reading their own config and noticing nothing happened.
func TestFallbackWorkingMemoryIsReadWhenMemIsNotConfigured(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.md")
	if err := os.WriteFile(path, []byte("# Today\n\n- finish the transaction layer\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cmd, _, errOut := newTestCmd(t)
	briefing, rulings := readMemPipeline(cmd, fallbackConfig(path), "default", "query", 7)
	if !strings.Contains(briefing.WorkingMemory, "finish the transaction layer") {
		t.Fatalf("the fallback file was not read: %q (stderr %s)", briefing.WorkingMemory, errOut.String())
	}
	if len(rulings) != 0 {
		t.Fatalf("a file cannot carry rulings, got %v", rulings)
	}
	if briefing.SpaceID != "" {
		t.Fatalf("no Space was read, so none may be claimed: %q", briefing.SpaceID)
	}
}

// The shipped default points at ~/ai-now/memory.md, which most machines do not
// have. Warning about it on every run would make the warning meaningless.
func TestAnAbsentFallbackPathIsSilent(t *testing.T) {
	cmd, _, errOut := newTestCmd(t)
	briefing, _ := readMemPipeline(cmd, fallbackConfig(filepath.Join(t.TempDir(), "nope.md")), "default", "query", 7)
	if briefing.WorkingMemory != "" {
		t.Fatalf("nothing was there: %q", briefing.WorkingMemory)
	}
	if strings.Contains(errOut.String(), "fallback working memory") {
		t.Fatalf("an absent default must not warn: %s", errOut.String())
	}
}

// The briefing is context, not evidence: a 6 KB file would buy tokens no cluster
// is allowed to cite.
func TestTheFallbackBriefingIsTrimmed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.md")
	if err := os.WriteFile(path, []byte(strings.Repeat("- a long line\n", 400)), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cmd, _, _ := newTestCmd(t)
	briefing, _ := readMemPipeline(cmd, fallbackConfig(path), "default", "query", 7)
	if got := len([]rune(briefing.WorkingMemory)); got > briefingMemoryChars+2 {
		t.Fatalf("the briefing was not trimmed: %d runes", got)
	}
	if briefing.WorkingMemory == "" {
		t.Fatal("trimming must not empty the briefing")
	}
}
