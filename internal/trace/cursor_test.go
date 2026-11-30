package trace

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const cursorSchema = `
create table composerHeaders (
	composerId text primary key, workspaceId text, createdAt integer, lastUpdatedAt integer,
	isArchived integer, isSubagent integer, recency integer, checkpointAt integer, value text, subagentTypeName text
);
create table cursorDiskKV (key text primary key, value text);
`

type cursorFixture struct {
	db   *sql.DB
	path string
	seq  int
}

func newCursorFixture(t *testing.T) *cursorFixture {
	t.Helper()
	path := t.TempDir() + "/state.vscdb"
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(cursorSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return &cursorFixture{db: db, path: path}
}

func (f *cursorFixture) composer(t *testing.T, id string, updated time.Time, archived bool) {
	t.Helper()
	flag := 0
	if archived {
		flag = 1
	}
	if _, err := f.db.Exec(`insert into composerHeaders (composerId, createdAt, lastUpdatedAt, isArchived) values (?, ?, ?, ?)`,
		id, updated.UnixMilli(), updated.UnixMilli(), flag); err != nil {
		t.Fatalf("composer: %v", err)
	}
}

func (f *cursorFixture) bubble(t *testing.T, composerID string, payload map[string]any) {
	t.Helper()
	f.seq++
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	key := "bubbleId:" + composerID + ":00000000-0000-0000-0000-00000000000" + string(rune('0'+f.seq%10))
	if _, err := f.db.Exec(`insert or replace into cursorDiskKV (key, value) values (?, ?)`, key, string(raw)); err != nil {
		t.Fatalf("bubble: %v", err)
	}
}

func (f *cursorFixture) frictionComposer(t *testing.T, id string, at time.Time) {
	t.Helper()
	f.bubble(t, id, map[string]any{"type": 1, "text": "重构热度接口", "createdAt": at.Format(time.RFC3339)})
	f.bubble(t, id, map[string]any{"type": 2, "text": "先跑一下测试", "createdAt": at.Add(time.Second).Format(time.RFC3339)})
	f.bubble(t, id, map[string]any{
		"type": 2, "createdAt": at.Add(2 * time.Second).Format(time.RFC3339),
		"toolFormerData": map[string]any{"name": "run_terminal_command_v2", "status": "error", "result": "go: build failed"},
	})
	f.bubble(t, id, map[string]any{
		"type": 2, "createdAt": at.Add(3 * time.Second).Format(time.RFC3339),
		"toolFormerData": map[string]any{"name": "read_file_v2", "status": "completed", "result": "package main"},
	})
}

func TestLoadCursorKeepsStructuredToolStatus(t *testing.T) {
	fixture := newCursorFixture(t)
	now := time.Now()
	fixture.composer(t, "cmp_1", now, false)
	fixture.frictionComposer(t, "cmp_1", now.Add(-time.Minute))

	threads, _, err := LoadCursor(CursorOptions{DBPath: fixture.path, Days: 7})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d", len(threads))
	}
	thread := threads[0]
	if thread.Source != "cursor" || thread.ID != "cursor-cmp_1" {
		t.Fatalf("identity = %q / %q", thread.Source, thread.ID)
	}
	var failed, ok Message
	for _, message := range thread.Messages {
		if message.Role == RoleTool && message.IsError {
			failed = message
		}
		if message.Role == RoleTool && message.ToolName == "read_file_v2" {
			ok = message
		}
	}
	if !failed.IsError || !strings.Contains(failed.Content, "build failed") {
		t.Fatalf("failed tool not marked: %+v", failed)
	}
	if ok.IsError || ok.Content != "package main" {
		t.Fatalf("completed tool flagged: %+v", ok)
	}
	// Order follows createdAt, not the random bubble key.
	if thread.Messages[0].Role != RoleUser || thread.Messages[0].Content != "重构热度接口" {
		t.Fatalf("first message = %+v", thread.Messages[0])
	}
}

func TestLoadCursorSkipsArchivedAndIsIdleWithoutTheStore(t *testing.T) {
	fixture := newCursorFixture(t)
	now := time.Now()
	fixture.composer(t, "cmp_live", now, false)
	fixture.frictionComposer(t, "cmp_live", now.Add(-time.Minute))
	fixture.composer(t, "cmp_old", now, true)
	fixture.frictionComposer(t, "cmp_old", now.Add(-2*time.Minute))

	threads, _, err := LoadCursor(CursorOptions{DBPath: fixture.path})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || !strings.Contains(threads[0].ID, "cmp_live") {
		t.Fatalf("archived composer survived: %+v", threads)
	}
	if threads, skipped, err := LoadCursor(CursorOptions{DBPath: t.TempDir() + "/absent.vscdb"}); err != nil || threads != nil || skipped != nil {
		t.Fatalf("missing store must be idle: %v %v %v", threads, skipped, err)
	}
}

func TestLoadCursorRejectsAnUnrelatedDatabase(t *testing.T) {
	fixture := newCursorFixture(t)
	if _, err := fixture.db.Exec(`drop table cursorDiskKV`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if _, _, err := LoadCursor(CursorOptions{DBPath: fixture.path}); err == nil {
		t.Fatal("a store without cursorDiskKV must be refused")
	}
}

func TestLoadCursorKeepsTheTailAndAppliesTheWindow(t *testing.T) {
	fixture := newCursorFixture(t)
	now := time.Now()
	fixture.composer(t, "cmp_fresh", now, false)
	fixture.frictionComposer(t, "cmp_fresh", now.Add(-time.Minute))
	fixture.composer(t, "cmp_stale", now.AddDate(0, 0, -40), false)
	fixture.frictionComposer(t, "cmp_stale", now.AddDate(0, 0, -40))

	threads, _, err := LoadCursor(CursorOptions{DBPath: fixture.path, Days: 7, MaxMessages: 2})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || len(threads[0].Messages) != 2 {
		t.Fatalf("window/tail not applied: %+v", threads)
	}
	if threads[0].Messages[1].Index != 1 {
		t.Fatalf("tail not renumbered: %+v", threads[0].Messages)
	}
}

// Same reason as the opencode adapter: Cursor's store is multi-gigabyte, so a
// named composer must be fetched by key rather than by paging every header and
// every bubble.
func TestLoadCursorReadsOnlyTheNamedComposer(t *testing.T) {
	fixture := newCursorFixture(t)
	now := time.Now()
	fixture.composer(t, "cmp_wanted", now.Add(-time.Hour), false)
	fixture.frictionComposer(t, "cmp_wanted", now.Add(-time.Hour))
	fixture.composer(t, "cmp_newer", now, false)
	fixture.frictionComposer(t, "cmp_newer", now)

	threads, _, err := LoadCursor(CursorOptions{
		DBPath: fixture.path, Limit: 10, MinMessages: 1, ThreadID: "cmp_wanted",
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || threads[0].ID != "cursor-cmp_wanted" {
		t.Fatalf("threads = %+v, want only cmp_wanted", threads)
	}
}
