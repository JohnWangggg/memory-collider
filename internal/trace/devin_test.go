package trace

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const devinSchema = `
create table sessions (
	id text primary key,
	working_directory text,
	backend_type text,
	model text,
	agent_mode text,
	created_at integer,
	last_activity_at integer,
	title text,
	main_chain_id integer,
	shell_last_seen_index integer
);
create table message_nodes (
	row_id integer primary key,
	session_id text,
	node_id integer,
	parent_node_id integer,
	chat_message text,
	created_at integer,
	metadata text
);
create table tool_call_state (
	session_id text,
	tool_call_id text,
	tool_call_json text,
	tool_call_update_json text,
	source_node_ids text
);
`

type devinFixture struct {
	db   *sql.DB
	path string
	seq  int
}

func newDevinFixture(t *testing.T) *devinFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(devinSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return &devinFixture{db: db, path: path}
}

func (f *devinFixture) session(t *testing.T, id, cwd string, leaf int64, updated time.Time) {
	t.Helper()
	_, err := f.db.Exec(`insert into sessions (id, working_directory, created_at, last_activity_at, title, main_chain_id)
		values (?, ?, ?, ?, ?, ?)`, id, cwd, updated.Unix(), updated.Unix(), "test session", leaf)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
}

// node appends one chain node version. row_id autoincrements through the
// fixture's own sequence so later writes can supersede earlier ones.
func (f *devinFixture) node(t *testing.T, sessionID string, nodeID, parent int64, message map[string]any) {
	t.Helper()
	f.seq++
	raw, _ := json.Marshal(message)
	var parentValue any
	if parent != 0 {
		parentValue = parent
	}
	_, err := f.db.Exec(`insert into message_nodes (row_id, session_id, node_id, parent_node_id, chat_message, created_at)
		values (?, ?, ?, ?, ?, ?)`, 1000+f.seq, sessionID, nodeID, parentValue, string(raw), time.Now().Unix())
	if err != nil {
		t.Fatalf("node: %v", err)
	}
}

func (f *devinFixture) toolState(t *testing.T, sessionID, callID, kind, status string) {
	t.Helper()
	call, _ := json.Marshal(map[string]any{"toolCallId": callID, "kind": kind})
	update, _ := json.Marshal(map[string]any{"toolCallId": callID, "status": status})
	_, err := f.db.Exec(`insert into tool_call_state (session_id, tool_call_id, tool_call_json, tool_call_update_json) values (?, ?, ?, ?)`,
		sessionID, callID, string(call), string(update))
	if err != nil {
		t.Fatalf("tool state: %v", err)
	}
}

func TestDevinThreadWalksMainChainWithStructuredErrors(t *testing.T) {
	f := newDevinFixture(t)
	now := time.Now()
	f.session(t, "handy-test", "/tmp/project", 3, now)
	f.node(t, "handy-test", 1, 0, map[string]any{"message_id": "m1", "role": "user", "content": "修复构建"})
	f.node(t, "handy-test", 2, 1, map[string]any{"message_id": "m2", "role": "assistant", "content": "看一下",
		"tool_calls": []map[string]any{{"name": "exec", "arguments": map[string]any{"command": "go build ./..."}}}})
	f.node(t, "handy-test", 3, 2, map[string]any{"message_id": "m3", "role": "tool", "tool_call_id": "call_1", "content": "build failed"})
	f.toolState(t, "handy-test", "call_1", "execute", "failed")
	// A branch off node 2 that is not on the main chain must not appear.
	f.node(t, "handy-test", 9, 2, map[string]any{"message_id": "m9", "role": "user", "content": "branch must not appear"})

	threads, skipped, err := LoadDevin(DevinOptions{DBPath: f.path, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(skipped) != 0 || len(threads) != 1 {
		t.Fatalf("threads=%d skipped=%v", len(threads), skipped)
	}
	thread := threads[0]
	if thread.ID != "devin-handy-test" || thread.ProjectHint != "/tmp/project" {
		t.Fatalf("identity: %+v", thread)
	}
	for _, message := range thread.Messages {
		if message.Content == "branch must not appear" {
			t.Fatal("branch node leaked into the main chain")
		}
	}
	var sawError bool
	for _, message := range thread.Messages {
		if message.Role == RoleTool && message.IsError && message.ToolName == "execute" {
			sawError = true
		}
	}
	if !sawError {
		t.Fatalf("structured failed status did not reach the tool message: %+v", thread.Messages)
	}
	// The invocation must be visible with its tool name: a revert command is
	// evidence only when the command itself is readable.
	var sawInvocation bool
	for _, message := range thread.Messages {
		if message.Role == RoleAssistant && message.ToolName == "exec" && message.Content == "go build ./..." {
			sawInvocation = true
		}
	}
	if !sawInvocation {
		t.Fatal("tool invocation missing or lost its name")
	}
}

func TestDevinNewestRowWinsAndDuplicateMessagesCollapse(t *testing.T) {
	f := newDevinFixture(t)
	now := time.Now()
	f.session(t, "stream-test", "/tmp/project", 2, now)
	f.node(t, "stream-test", 1, 0, map[string]any{"message_id": "m1", "role": "user", "content": "修复构建"})
	// Streaming wrote node 2 twice; the later row_id is the final content.
	f.node(t, "stream-test", 2, 1, map[string]any{"message_id": "m2", "role": "assistant", "content": "draft"})
	f.node(t, "stream-test", 2, 1, map[string]any{"message_id": "m2", "role": "assistant", "content": "final answer"})

	threads, _, err := LoadDevin(DevinOptions{DBPath: f.path, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads=%d", len(threads))
	}
	msgs := threads[0].Messages
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages after dedupe, got %d: %+v", len(msgs), msgs)
	}
	if msgs[1].Content != "final answer" {
		t.Fatalf("stale streaming draft won: %+v", msgs[1])
	}
}

func TestDevinWindowFilterAndMissingStore(t *testing.T) {
	threads, skipped, err := LoadDevin(DevinOptions{DBPath: "/nonexistent/sessions.db", Days: 7})
	if err != nil || len(threads) != 0 || len(skipped) != 0 {
		t.Fatalf("a missing store must be idle, not an error: %v %v", threads, err)
	}

	f := newDevinFixture(t)
	old := time.Now().AddDate(0, 0, -30)
	f.session(t, "old-session", "/tmp/project", 1, old)
	f.node(t, "old-session", 1, 0, map[string]any{"message_id": "m1", "role": "user", "content": "old"})
	threads, _, err = LoadDevin(DevinOptions{DBPath: f.path, Days: 7, MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("a session older than the window must not load: %d", len(threads))
	}
}

func TestDevinThreadIDNarrows(t *testing.T) {
	f := newDevinFixture(t)
	now := time.Now()
	f.session(t, "wanted", "/tmp/project", 1, now)
	f.node(t, "wanted", 1, 0, map[string]any{"message_id": "m1", "role": "user", "content": "one"})
	f.session(t, "unwanted", "/tmp/project", 1, now)
	f.node(t, "unwanted", 1, 0, map[string]any{"message_id": "m2", "role": "user", "content": "two"})
	threads, _, err := LoadDevin(DevinOptions{DBPath: f.path, ThreadID: "devin-wanted", MinMessages: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != "devin-wanted" {
		t.Fatalf("thread id did not narrow: %+v", threads)
	}
	fmt.Fprintln(os.Stdout, "")
}
