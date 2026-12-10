package trace

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const openCodeSchema = `
create table session (
	id text primary key,
	title text not null,
	directory text,
	time_created integer not null,
	time_updated integer not null
);
create table message (
	id text primary key,
	session_id text not null,
	time_created integer not null,
	time_updated integer not null,
	data text not null
);
create table part (
	id text primary key,
	message_id text not null,
	session_id text not null,
	time_created integer not null,
	time_updated integer not null,
	data text not null
);
`

type openCodeFixture struct {
	db         *sql.DB
	path       string
	sessionID  string
	sequence   int
	messageIDs []string
}

func newOpenCodeFixture(t *testing.T) *openCodeFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(openCodeSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return &openCodeFixture{db: db, path: path, sessionID: "ses_abc"}
}

func (f *openCodeFixture) session(t *testing.T, id, title string, updated time.Time) {
	t.Helper()
	_, err := f.db.Exec(`insert into session (id, title, directory, time_created, time_updated)
		values (?, ?, '/tmp/project', ?, ?)`, id, title, updated.UnixMilli(), updated.UnixMilli())
	if err != nil {
		t.Fatalf("session: %v", err)
	}
}

func (f *openCodeFixture) message(t *testing.T, sessionID, role string, at time.Time) string {
	t.Helper()
	f.sequence++
	id := "msg_" + role + string(rune('a'+f.sequence))
	data, _ := json.Marshal(map[string]any{"role": role})
	if _, err := f.db.Exec(`insert into message (id, session_id, time_created, time_updated, data) values (?, ?, ?, ?, ?)`,
		id, sessionID, at.UnixMilli(), at.UnixMilli(), string(data)); err != nil {
		t.Fatalf("message: %v", err)
	}
	return id
}

func (f *openCodeFixture) part(t *testing.T, sessionID, messageID string, payload map[string]any, at time.Time) {
	t.Helper()
	f.sequence++
	data, _ := json.Marshal(payload)
	if _, err := f.db.Exec(`insert into part (id, message_id, session_id, time_created, time_updated, data) values (?, ?, ?, ?, ?, ?)`,
		"prt_"+string(rune('a'+f.sequence)), messageID, sessionID, at.UnixMilli(), at.UnixMilli(), string(data)); err != nil {
		t.Fatalf("part: %v", err)
	}
}

// frictionSession writes a session shaped like a real one: a reasoning-free
// user turn, then an assistant turn whose tool part failed and whose next tool
// call succeeded.
func (f *openCodeFixture) frictionSession(t *testing.T, sessionID string, at time.Time) {
	t.Helper()
	user := f.message(t, sessionID, "user", at)
	f.part(t, sessionID, user, map[string]any{"type": "text", "text": "build the widget"}, at)
	assistant := f.message(t, sessionID, "assistant", at.Add(time.Second))
	f.part(t, sessionID, assistant, map[string]any{"type": "reasoning", "text": "let me guess"}, at.Add(time.Second))
	f.part(t, sessionID, assistant, map[string]any{
		"type": "tool", "tool": "bash",
		"state": map[string]any{"status": "error", "input": map[string]any{"command": "make"},
			"error": "make: *** [all] Error 2"},
	}, at.Add(2*time.Second))
	f.part(t, sessionID, assistant, map[string]any{
		"type": "tool", "tool": "read",
		"state": map[string]any{"status": "completed", "input": map[string]any{"filePath": "a.go"},
			"output": "package a"},
	}, at.Add(3*time.Second))
}

func TestLoadOpenCodeKeepsRealToolErrors(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, fixture.sessionID, "widget work", now)
	fixture.frictionSession(t, fixture.sessionID, now.Add(-time.Minute))

	threads, skipped, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, Days: 7})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped: %v", skipped)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads))
	}
	thread := threads[0]
	if thread.Source != "opencode" || !strings.HasPrefix(thread.ID, "opencode-ses_abc") {
		t.Fatalf("identity = %q / %q", thread.Source, thread.ID)
	}
	if thread.Title != "widget work" {
		t.Fatalf("title = %q", thread.Title)
	}
	// The project comes from session.directory, not from the human-written title:
	// the title named the work, the directory names where it happened.
	if thread.ProjectHint != "/tmp/project" {
		t.Fatalf("project hint = %q", thread.ProjectHint)
	}
	var failed, ok Message
	for _, message := range thread.Messages {
		if message.Role == RoleTool && message.IsError {
			failed = message
		}
		if message.Role == RoleTool && message.ToolName == "read" {
			ok = message
		}
	}
	if !failed.IsError || !strings.Contains(failed.Content, "Error 2") {
		t.Fatalf("the failed tool call is not marked: %+v", failed)
	}
	if ok.IsError || ok.Content != "package a" {
		t.Fatalf("the successful call was flagged: %+v", ok)
	}
	for index, message := range thread.Messages {
		if message.Index != index {
			t.Fatalf("message %d carries index %d", index, message.Index)
		}
	}
	// The reasoning part is not user-facing text and must not become a message.
	for _, message := range thread.Messages {
		if strings.Contains(message.Content, "let me guess") {
			t.Fatalf("reasoning leaked into the transcript: %+v", message)
		}
	}
}

func TestLoadOpenCodeDoesNotCountHarnessOutagesAsFriction(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, fixture.sessionID, "permission daemon down", now)
	user := fixture.message(t, fixture.sessionID, "user", now.Add(-time.Minute))
	fixture.part(t, fixture.sessionID, user, map[string]any{"type": "text", "text": "ship it"}, now.Add(-time.Minute))
	assistant := fixture.message(t, fixture.sessionID, "assistant", now.Add(-30*time.Second))
	fixture.part(t, fixture.sessionID, assistant, map[string]any{
		"type": "tool", "tool": "bash",
		"state": map[string]any{"status": "error",
			"error": `[Permission] Unable to verify permission for tool "bash". The permission service is unreachable. Please try again later.`},
	}, now.Add(-30*time.Second))
	fixture.part(t, fixture.sessionID, assistant, map[string]any{
		"type": "tool", "tool": "read",
		"state": map[string]any{"status": "error",
			"error": "[HookProxy] Daemon hook API rejected PostToolUse: HTTP 503"},
	}, now.Add(-29*time.Second))
	fixture.part(t, fixture.sessionID, assistant, map[string]any{
		"type": "tool", "tool": "edit",
		"state": map[string]any{"status": "error",
			"error": "Found multiple matches for oldString. Provide more surrounding context."},
	}, now.Add(-28*time.Second))

	threads, _, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, Days: 7})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d", len(threads))
	}
	errs := 0
	for _, message := range threads[0].Messages {
		if message.Role == RoleTool && message.IsError {
			errs++
			if !strings.Contains(message.Content, "multiple matches") {
				t.Fatalf("counted a harness outage as friction: %+v", message)
			}
		}
	}
	if errs != 1 {
		t.Fatalf("tool errors = %d, want only the agent's own miss", errs)
	}
}

func TestLoadOpenCodeIsIdleWithoutTheDatabase(t *testing.T) {
	threads, skipped, err := LoadOpenCode(OpenCodeOptions{DBPath: filepath.Join(t.TempDir(), "absent.db")})
	if err != nil || threads != nil || skipped != nil {
		t.Fatalf("missing db must be idle: %v %v %v", threads, skipped, err)
	}
	if threads, _, err := LoadOpenCode(OpenCodeOptions{}); err != nil || threads != nil {
		t.Fatalf("empty path must be idle: %v %v", threads, err)
	}
}

func TestLoadOpenCodeSkipsTooShortSessions(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, "ses_long", "long", now)
	fixture.frictionSession(t, "ses_long", now.Add(-time.Minute))
	fixture.session(t, "ses_short", "short", now)
	user := fixture.message(t, "ses_short", "user", now)
	fixture.part(t, "ses_short", user, map[string]any{"type": "text", "text": "hi"}, now)

	threads, _, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, MinMessages: 3})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || !strings.Contains(threads[0].ID, "ses_long") {
		t.Fatalf("short session survived: %+v", threads)
	}
}

func TestLoadOpenCodeKeepsTheTailAndRenumbers(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, fixture.sessionID, "widget work", now)
	fixture.frictionSession(t, fixture.sessionID, now.Add(-time.Minute))

	threads, _, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, MaxMessages: 2})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || len(threads[0].Messages) != 2 {
		t.Fatalf("tail not kept: %+v", threads)
	}
	last := threads[0].Messages[1]
	if last.ToolName != "read" || last.Index != 1 {
		t.Fatalf("tail = %+v", last)
	}
}

func TestLoadOpenCodeAppliesTheDayWindow(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, "ses_fresh", "fresh", now)
	fixture.frictionSession(t, "ses_fresh", now.Add(-time.Minute))
	fixture.session(t, "ses_stale", "stale", now.AddDate(0, 0, -40))
	fixture.frictionSession(t, "ses_stale", now.AddDate(0, 0, -40))

	threads, _, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, Days: 7})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 1 || !strings.Contains(threads[0].ID, "ses_fresh") {
		t.Fatalf("stale session survived: %+v", threads)
	}
}

func TestLoadOpenCodeReportsUnreadableSessionsInsteadOfAborting(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, "ses_broken", "broken", now)
	if _, err := fixture.db.Exec(`insert into message (id, session_id, time_created, time_updated, data)
		values ('msg_bad', 'ses_broken', ?, ?, 'not json')`, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := fixture.db.Exec(`insert into part (id, message_id, session_id, time_created, time_updated, data)
		values ('prt_bad', 'msg_bad', 'ses_broken', ?, ?, '{"type":"tool","tool":"bash","state":{"status":"error","error":"boom"}}')`,
		now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatalf("insert: %v", err)
	}

	threads, _, err := LoadOpenCode(OpenCodeOptions{DBPath: fixture.path, MinMessages: 1})
	if err != nil {
		t.Fatalf("a malformed row must not abort the load: %v", err)
	}
	// The unparsable envelope yields no messages, so the session is simply short.
	for _, thread := range threads {
		if strings.Contains(thread.ID, "ses_broken") && len(thread.Messages) > 0 {
			t.Fatalf("garbage produced messages: %+v", thread.Messages)
		}
	}
	if _, err := os.Stat(fixture.path); err != nil {
		t.Fatalf("db removed: %v", err)
	}
}

// A named thread must be read by key. Without the SQL filter the loader walks
// every session in the store — on a real 227 MB database that is the difference
// between a targeted read and a full scan for one conversation.
func TestLoadOpenCodeReadsOnlyTheNamedSession(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, "ses_wanted", "wanted", now.Add(-2*time.Hour))
	fixture.frictionSession(t, "ses_wanted", now.Add(-2*time.Hour))
	fixture.session(t, "ses_newer", "newer", now)
	fixture.frictionSession(t, "ses_newer", now)

	threads, _, err := LoadOpenCode(OpenCodeOptions{
		DBPath: fixture.path, Limit: 10, MinMessages: 1, ThreadID: "ses_wanted",
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// The thread id carries its adapter prefix on the way out; the store key does not.
	if len(threads) != 1 || threads[0].ID != "opencode-ses_wanted" {
		t.Fatalf("threads = %+v, want only ses_wanted", threads)
	}

	// The day window and the id are ANDed, not alternatives: a 40-day-old named
	// session must still be excluded by --days 7.
	fixture.session(t, "ses_old", "old", now.AddDate(0, 0, -40))
	fixture.frictionSession(t, "ses_old", now.AddDate(0, 0, -40))
	threads, _, err = LoadOpenCode(OpenCodeOptions{
		DBPath: fixture.path, Days: 7, Limit: 10, MinMessages: 1, ThreadID: "ses_old",
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("the window must still apply to a named thread: %+v", threads)
	}
}

// The parts of one session arrive in a single query now, so attribution is done
// by message id rather than by reading one message at a time. Writing them
// interleaved is the case that breaks a grouping bug: read in order and every
// part lands on whichever message the query happened to be about.
func TestOpenCodePartsStayWithTheirMessage(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	now := time.Now()
	fixture.session(t, "ses_abc", "widget work", now)

	first := fixture.message(t, "ses_abc", "assistant", now)
	second := fixture.message(t, "ses_abc", "assistant", now.Add(time.Second))
	// The fixture's own helper writes one part; write the interleaving by hand.
	for index, entry := range []struct{ message, text string }{
		{first, "first message part"},
		{second, "second message part"},
		{first, "first message part again"},
	} {
		payload, err := json.Marshal(map[string]any{"type": "text", "text": entry.text})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := fixture.db.Exec(`insert into part (id, message_id, session_id, time_created, time_updated, data)
			values (?, ?, 'ses_abc', ?, ?, ?)`,
			fmt.Sprintf("prt_%02d", index), entry.message, now.Add(time.Duration(index)*time.Millisecond).UnixMilli(),
			now.UnixMilli(), string(payload)); err != nil {
			t.Fatalf("part: %v", err)
		}
	}

	grouped, err := openCodePartsByMessage(fixture.db, "ses_abc")
	if err != nil {
		t.Fatalf("parts: %v", err)
	}
	if got := len(grouped[first]); got != 2 {
		t.Fatalf("first message has %d parts, want 2", got)
	}
	if got := len(grouped[second]); got != 1 {
		t.Fatalf("second message has %d parts, want 1", got)
	}
	if text, _ := grouped[first][1]["text"].(string); text != "first message part again" {
		t.Fatalf("the parts lost their order: %v", grouped[first])
	}
}

func TestLoadOpenCodeProjectDirExactMatchAndLimit(t *testing.T) {
	fixture := newOpenCodeFixture(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	repoSub := filepath.Join(repo, "sub")
	repoSibling := filepath.Join(root, "repo2")
	for _, dir := range []string{repo, repoSub, repoSibling} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	repoLink := filepath.Join(root, "repo-link")
	if err := os.Symlink(repo, repoLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	addSession := func(id, dir string, updated time.Time, text string) {
		t.Helper()
		if _, err := fixture.db.Exec(`insert into session (id, title, directory, time_created, time_updated)
			values (?, ?, ?, ?, ?)`, id, id, dir, updated.UnixMilli(), updated.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		m := fixture.message(t, id, "user", updated)
		fixture.part(t, id, m, map[string]any{"type": "text", "text": text}, updated)
	}

	now := time.Now()
	// Newer sessions in OTHER directories must not crowd out matches when Limit=2.
	addSession("ses_other_1", repoSibling, now, "sibling prefix repo2")
	addSession("ses_other_2", repoSub, now.Add(-1*time.Minute), "nested subdirectory")
	addSession("ses_other_3", "relative/path", now.Add(-2*time.Minute), "relative dir")
	addSession("ses_other_4", "", now.Add(-3*time.Minute), "empty dir")
	addSession("ses_other_5", filepath.Join(root, "does-not-exist"), now.Add(-4*time.Minute), "missing dir")
	// Matching sessions (older than the 5 non-matching rows above):
	addSession("ses_match_exact", repo, now.Add(-10*time.Minute), "exact repo match")
	addSession("ses_match_symlink", repoLink, now.Add(-11*time.Minute), "symlink repo match")
	addSession("ses_match_older", repo, now.Add(-20*time.Minute), "older repo match trimmed by Limit")

	threads, _, err := LoadOpenCode(OpenCodeOptions{
		DBPath:      fixture.path,
		Days:        7,
		Limit:       2,
		MinMessages: 1,
		ProjectDir:  repo,
		NoSidecar:   true,
	})
	if err != nil {
		t.Fatalf("LoadOpenCode: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("got %d threads, want 2 (filter before Limit): %+v", len(threads), threads)
	}
	gotIDs := map[string]bool{}
	for _, th := range threads {
		gotIDs[th.ID] = true
	}
	if !gotIDs["opencode-ses_match_exact"] || !gotIDs["opencode-ses_match_symlink"] {
		t.Fatalf("expected exact + symlink matches only, got %v", gotIDs)
	}

	// Unmatched directory returns 0 threads cleanly.
	other := filepath.Join(root, "empty-proj")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	none, _, err := LoadOpenCode(OpenCodeOptions{
		DBPath:      fixture.path,
		Days:        7,
		Limit:       5,
		MinMessages: 1,
		ProjectDir:  other,
		NoSidecar:   true,
	})
	if err != nil {
		t.Fatalf("LoadOpenCode unmatched: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("expected 0 threads for unmatched dir, got %d", len(none))
	}
}

func TestLoadOpenCodeNoSidecarWALSafety(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "opencode.db")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(openCodeSchema); err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	now := time.Now().UnixMilli()
	if _, err := db.Exec(`insert into session (id, title, directory, time_created, time_updated) values ('ses_wal', 't', ?, ?, ?)`, proj, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into message (id, session_id, time_created, time_updated, data) values ('m1', 'ses_wal', ?, ?, '{"role":"user"}')`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into part (id, message_id, session_id, time_created, time_updated, data) values ('p1', 'm1', 'ses_wal', ?, ?, '{"type":"text","text":"had to redo"}')`, now, now); err != nil {
		t.Fatal(err)
	}
	// Cleanly close so WAL is checkpointed and sidecar files are removed.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	// 1. No -wal present: NoSidecar=true opens with immutable=1 and creates zero sidecars.
	threads, _, err := LoadOpenCode(OpenCodeOptions{
		DBPath:      dbPath,
		Days:        7,
		Limit:       5,
		MinMessages: 1,
		ProjectDir:  proj,
		NoSidecar:   true,
	})
	if err != nil {
		t.Fatalf("LoadOpenCode WAL no-sidecar: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("got %d threads, want 1", len(threads))
	}
	if _, err := os.Stat(dbPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("NoSidecar created -wal sidecar")
	}
	if _, err := os.Stat(dbPath + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("NoSidecar created -shm sidecar")
	}

	// 2. Active -wal (even if -shm also exists): must refuse to guarantee zero sidecar creation.
	if err := os.WriteFile(dbPath+"-wal", []byte("stub-wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = LoadOpenCode(OpenCodeOptions{
		DBPath:      dbPath,
		Days:        7,
		Limit:       5,
		MinMessages: 1,
		ProjectDir:  proj,
		NoSidecar:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "active -wal") {
		t.Fatalf("expected error refusing active -wal db, got %v", err)
	}
	if _, err := os.Stat(dbPath + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("refused open still created -shm sidecar")
	}
	if err := os.WriteFile(dbPath+"-shm", []byte("stub-shm"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = LoadOpenCode(OpenCodeOptions{
		DBPath:      dbPath,
		Days:        7,
		Limit:       5,
		MinMessages: 1,
		ProjectDir:  proj,
		NoSidecar:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "active -wal") {
		t.Fatalf("expected error refusing active -wal even when -shm exists, got %v", err)
	}
}
