package trace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ompFixture writes session logs in the store's shape: one project directory,
// one `<timestamp>_<uuid>.jsonl` per session, locks as dotfiles beside them.
type ompFixture struct {
	root string
	seq  int
}

func newOmpFixture(t *testing.T) *ompFixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(filepath.Join(root, "-Users-a-proj"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return &ompFixture{root: root}
}

// ompEvent is one JSONL row. parentId links the row into the tree; rows without
// it (session, title) sit outside the chain.
func ompEventRow(typ, id, parent, extra string) string {
	line := `{"type":"` + typ + `"`
	if id != "" {
		line += `,"id":"` + id + `"`
	}
	if parent != "" {
		line += `,"parentId":"` + parent + `"`
	}
	line += `,"timestamp":"` + time.Now().UTC().Format(time.RFC3339) + `"`
	if extra != "" {
		line += "," + extra
	}
	return line + "}"
}

func ompUser(text string) string {
	return `"message":{"role":"user","content":[{"type":"text","text":` + ompQuote(text) + `}]}`
}

func ompAssistantText(text string) string {
	return `"message":{"role":"assistant","content":[{"type":"thinking","thinking":"scratch"},{"type":"text","text":` + ompQuote(text) + `}]}`
}

func ompAssistantCall(name, command string) string {
	return `"message":{"role":"assistant","content":[{"type":"toolCall","id":"call_x","name":"` + name + `","arguments":{"command":` + ompQuote(command) + `}}]}`
}

func ompToolResult(name, text string, isError bool) string {
	return fmt.Sprintf(`"message":{"role":"toolResult","toolCallId":"call_x","toolName":%q,"content":[{"type":"text","text":%s}],"isError":%v}`, name, ompQuote(text), isError)
}

func ompQuote(text string) string {
	out := `"`
	for _, r := range text {
		if r == '"' {
			out += `\"`
			continue
		}
		out += string(r)
	}
	return out + `"`
}

// writeSession appends rows to one session file and stamps its mtime, because
// the Days window reads the mtime, not the rows.
func (f *ompFixture) writeSession(t *testing.T, uuid string, modified time.Time, rows ...string) string {
	t.Helper()
	f.seq++
	name := fmt.Sprintf("2026-11-2%dT01-00-00-000Z_%s.jsonl", f.seq, uuid)
	path := filepath.Join(f.root, "-Users-a-proj", name)
	body := ""
	for _, row := range rows {
		body += row + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	return path
}

func TestOmpLinearSessionFlattensRolesAndCountsErrors(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	f.writeSession(t, "11111111-2222-3333-4444-555555555555", now,
		ompEventRow("session", "11111111-2222-3333-4444-555555555555", "", `"cwd":"/Users/a/proj"`),
		ompEventRow("title", "", "", `"title":"fix the build"`),
		ompEventRow("message", "a1", "", ompUser("修复构建")),
		ompEventRow("message", "a2", "a1", ompAssistantText("看一下")),
		ompEventRow("message", "a3", "a2", ompAssistantCall("bash", "go build ./...")),
		ompEventRow("message", "a4", "a3", ompToolResult("bash", "build failed: exit 1", true)),
	)

	threads, skipped, err := LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(skipped) != 0 || len(threads) != 1 {
		t.Fatalf("threads=%d skipped=%v", len(threads), skipped)
	}
	thread := threads[0]
	if thread.ID != "omp-11111111-2222-3333-4444-555555555555" || thread.ProjectHint != "/Users/a/proj" {
		t.Fatalf("identity: %+v", thread)
	}
	if thread.Title != "fix the build" {
		t.Fatalf("title lost: %+v", thread)
	}
	var roles []string
	for _, message := range thread.Messages {
		roles = append(roles, message.Role)
	}
	want := []string{RoleUser, RoleAssistant, RoleAssistant, RoleTool}
	if len(roles) != len(want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	for index := range want {
		if roles[index] != want[index] {
			t.Fatalf("roles = %v, want %v", roles, want)
		}
	}
	for _, message := range thread.Messages {
		if message.Content == "scratch" {
			t.Fatal("thinking leaked into the thread")
		}
	}
	var sawError, sawInvocation bool
	for _, message := range thread.Messages {
		if message.Role == RoleTool && message.IsError && message.ToolName == "bash" {
			sawError = true
		}
		if message.Role == RoleAssistant && message.ToolName == "bash" && message.Content == "go build ./..." {
			sawInvocation = true
		}
	}
	if !sawError {
		t.Fatalf("structured isError did not reach the tool message: %+v", thread.Messages)
	}
	if !sawInvocation {
		t.Fatal("tool invocation missing or lost its name")
	}
}

// The store is a tree written in time order: rewinding forks the chain, and the
// abandoned rows stay in the file. Only the branch ending at the last row is the
// conversation as it stands.
func TestOmpAbandonedBranchNeverEntersTheThread(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	f.writeSession(t, "aaaaaaaa-0000-0000-0000-000000000000", now,
		ompEventRow("session", "aaaaaaaa-0000-0000-0000-000000000000", "", `"cwd":"/Users/a/proj"`),
		ompEventRow("message", "a1", "", ompUser("first")),
		ompEventRow("message", "a2", "a1", ompAssistantText("answer on the live branch")),
		// A rewind forked the tree at a1; this reply came first in time but the
		// user backed away from it, so file order alone would invent a turn.
		ompEventRow("message", "b1", "a1", ompAssistantText("abandoned branch answer")),
		ompEventRow("message", "a3", "a2", ompUser("follow-up on the live branch")),
	)

	threads, _, err := LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads=%d", len(threads))
	}
	for _, message := range threads[0].Messages {
		if message.Content == "abandoned branch answer" {
			t.Fatal("abandoned branch leaked into the thread")
		}
	}
	if len(threads[0].Messages) != 3 {
		t.Fatalf("expected the 3 live-branch messages, got %+v", threads[0].Messages)
	}
}

func TestOmpHarnessPlumbingIsNotAToolFailure(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	f.writeSession(t, "bbbbbbbb-0000-0000-0000-000000000000", now,
		ompEventRow("session", "bbbbbbbb-0000-0000-0000-000000000000", "", `"cwd":"/Users/a/proj"`),
		ompEventRow("message", "a1", "", ompUser("run it")),
		ompEventRow("message", "a2", "a1", ompAssistantCall("bash", "make test")),
		// isError is set, but the call never executed: the provider stream died.
		ompEventRow("message", "a3", "a2", ompToolResult("bash", "Tool call was not executed because the provider stream ended with an error before completion", true)),
		ompEventRow("message", "a4", "a3", ompToolResult("bash", "exit code 1", true)),
	)

	threads, _, err := LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	errors := 0
	for _, message := range threads[0].Messages {
		if message.Role == RoleTool && message.IsError {
			errors++
		}
	}
	if errors != 1 {
		t.Fatalf("provider plumbing counted as agent friction: %+v", threads[0].Messages)
	}
}

func TestOmpWindowLimitAndMaxMessages(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	old := now.AddDate(0, 0, -30)
	var recentRows []string
	recentRows = append(recentRows,
		ompEventRow("session", "cccccccc-0000-0000-0000-000000000000", "", `"cwd":"/Users/a/proj"`))
	parent := ""
	for index := 0; index < 6; index++ {
		id := fmt.Sprintf("m%d", index)
		recentRows = append(recentRows, ompEventRow("message", id, parent, ompUser(fmt.Sprintf("turn %d", index))))
		parent = id
	}
	f.writeSession(t, "cccccccc-0000-0000-0000-000000000000", now, recentRows...)
	f.writeSession(t, "dddddddd-0000-0000-0000-000000000000", old,
		ompEventRow("session", "dddddddd-0000-0000-0000-000000000000", "", `"cwd":"/Users/a/proj"`),
		ompEventRow("message", "z1", "", ompUser("ancient")),
	)

	threads, _, err := LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("a session older than the window must not load: %d", len(threads))
	}

	threads, _, err = LoadOmp(OmpOptions{Dir: f.root, Limit: 1, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || !strings.Contains(threads[0].ID, "cccccccc") {
		t.Fatalf("limit must keep the newest session: %+v", threads)
	}

	threads, _, err = LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1, MaxMessages: 2})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	msgs := threads[0].Messages
	if len(msgs) != 2 || msgs[0].Content != "turn 4" || msgs[1].Content != "turn 5" {
		t.Fatalf("max window must keep the tail: %+v", msgs)
	}
	if msgs[0].Index != 0 || msgs[1].Index != 1 {
		t.Fatalf("indices must restart inside the window: %+v", msgs)
	}
}

func TestOmpSkipsLocksHiddenFilesAndSubagentDirs(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	path := f.writeSession(t, "eeeeeeee-0000-0000-0000-000000000000", now,
		ompEventRow("session", "eeeeeeee-0000-0000-0000-000000000000", "", `"cwd":"/Users/a/proj"`),
		ompEventRow("message", "a1", "", ompUser("real session")),
	)
	projectDir := filepath.Dir(path)
	// The live-session lock is a dotfile beside the log; the same-named directory
	// holds subagent transcripts, a separate loop rather than this conversation.
	if err := os.WriteFile(filepath.Join(projectDir, ".2026-x_ffffffff-0000-0000-0000-000000000000.jsonl.lock.os"), []byte("lock"), 0o600); err != nil {
		t.Fatalf("lock: %v", err)
	}
	subDir := filepath.Join(projectDir, "2026-11-29T01-00-00-000Z_eeeeeeee-0000-0000-0000-000000000000")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	sub := ompEventRow("message", "s1", "", ompUser("subagent loop")) + "\n"
	if err := os.WriteFile(filepath.Join(subDir, "SubWorker.jsonl"), []byte(sub), 0o600); err != nil {
		t.Fatalf("subagent: %v", err)
	}

	threads, _, err := LoadOmp(OmpOptions{Dir: f.root, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("locks and subagent loops are not sessions: %d threads", len(threads))
	}
	for _, message := range threads[0].Messages {
		if message.Content == "subagent loop" {
			t.Fatal("a subagent transcript leaked into the session")
		}
	}
}

func TestOmpMissingSessionLineStillReads(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	// A truncated write can lose the header rows; the conversation itself is
	// still evidence, and the uuid is recoverable from the file name.
	f.writeSession(t, "99999999-0000-0000-0000-000000000000", now,
		ompEventRow("message", "a1", "", ompUser("no header here")),
	)

	threads, skipped, err := LoadOmp(OmpOptions{Dir: f.root, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(skipped) != 0 || len(threads) != 1 {
		t.Fatalf("threads=%d skipped=%v", len(threads), skipped)
	}
	thread := threads[0]
	if thread.ID != "omp-99999999-0000-0000-0000-000000000000" {
		t.Fatalf("uuid must come from the file name: %+v", thread)
	}
	if thread.ProjectHint != "" {
		t.Fatalf("no session line means no hint; guessing would widen a privacy decision: %q", thread.ProjectHint)
	}
}

func TestOmpMissingStoreIsIdleNotAnError(t *testing.T) {
	threads, skipped, err := LoadOmp(OmpOptions{Dir: "/nonexistent/omp/sessions", Days: 7})
	if err != nil || len(threads) != 0 || len(skipped) != 0 {
		t.Fatalf("a missing store must be idle, not an error: %v %v", threads, err)
	}
}

func TestOmpThreadIDNarrows(t *testing.T) {
	f := newOmpFixture(t)
	now := time.Now()
	for _, uuid := range []string{"11111111-aaaa-0000-0000-000000000000", "22222222-bbbb-0000-0000-000000000000"} {
		f.writeSession(t, uuid, now,
			ompEventRow("session", uuid, "", `"cwd":"/Users/a/proj"`),
			ompEventRow("message", "a1", "", ompUser("turn")),
		)
	}
	threads, _, err := LoadOmp(OmpOptions{Dir: f.root, ThreadID: "omp-11111111-aaaa-0000-0000-000000000000", MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != "omp-11111111-aaaa-0000-0000-000000000000" {
		t.Fatalf("thread id did not narrow: %+v", threads)
	}
}
