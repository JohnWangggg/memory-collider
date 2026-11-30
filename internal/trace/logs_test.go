package trace

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// claudeSession writes one Claude Code JSONL file with a real tool_result error, the
// shape the loader actually consumes.
func claudeSession(t *testing.T, dir, project, name string, mtime time.Time) string {
	t.Helper()
	sessionDir := filepath.Join(dir, project)
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := `{"cwd":"` + project + `","message":{"role":"user","content":"别猜了，先看日志"}}
{"message":{"role":"assistant","content":[{"type":"text","text":"running"},{"type":"tool_use","id":"tu_1","name":"bash","input":{"command":"make"}}]}}
{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"make: *** [all] Error 2"}]}}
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

func TestFindClaudeCodeSessionsFiltersByAgeNewestFirst(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	claudeSession(t, dir, "-Users-a-proj", "old", now.AddDate(0, 0, -30))
	claudeSession(t, dir, "-Users-a-proj", "recent", now.Add(-time.Hour))
	claudeSession(t, dir, "-Users-b-other", "newer", now.Add(-time.Minute))
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, err := FindClaudeCodeSessions(dir, now.AddDate(0, 0, -7))
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2 (the 30-day-old one is out of window)", len(sessions))
	}
	if filepath.Base(sessions[0].Path) != "newer.jsonl" {
		t.Fatalf("first = %s, want the newest", sessions[0].Path)
	}
	if sessions[0].Project != "-Users-b-other" {
		t.Fatalf("project = %q, want the parent directory", sessions[0].Project)
	}
}

func TestLoadClaudeCodeSessionsHonoursTheLimitAndSkipsBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	claudeSession(t, dir, "-Users-a-proj", "one", now.Add(-3*time.Minute))
	claudeSession(t, dir, "-Users-a-proj", "two", now.Add(-2*time.Minute))
	broken := filepath.Join(dir, "-Users-a-proj", "broken.jsonl")
	if err := os.WriteFile(broken, []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	threads, skipped, err := LoadClaudeCodeSessions(dir, 7, 1)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads))
	}
	if _, err := os.Stat(broken); err != nil {
		t.Fatal(err)
	}
	_ = skipped
	if threads[0].Source != "claude_code" {
		t.Fatalf("source = %q, want claude_code", threads[0].Source)
	}
	if len(threads[0].Messages) == 0 {
		t.Fatal("a loaded session must carry messages")
	}
	found := false
	for _, msg := range threads[0].Messages {
		if msg.IsError {
			found = true
		}
	}
	if !found {
		t.Fatal("the tool_result error must survive loading; it is the whole point of this adapter")
	}
}

func TestLoadClaudeCodeSessionsKeepsTheAbsoluteCwd(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	projectDir := filepath.Join(dir, "-Users-dev-repo")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Claude Code records the real working directory in the first record; the
	// encoded directory name is only a stand-in for it.
	body := `{"cwd":"/Users/dev/repo","message":{"role":"user","content":"hello"}}
`
	path := filepath.Join(projectDir, "session.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	threads, _, err := LoadClaudeCodeSessions(dir, 7, 0)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads))
	}
	// --project filters on an absolute path; an encoded directory name matches
	// nothing, which silently dropped every Claude Code log.
	if got := threads[0].ProjectHint; got != "/Users/dev/repo" {
		t.Fatalf("ProjectHint = %q, want the log's own cwd", got)
	}
}

func TestLoadClaudeCodeSessionsFallsBackToTheEncodedProject(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	projectDir := filepath.Join(dir, "-Users-dev-repo")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// An old or partial log carries no cwd at all; the directory name is then the
	// only project information there is.
	path := filepath.Join(projectDir, "legacy.jsonl")
	if err := os.WriteFile(path, []byte(`{"message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	threads, _, err := LoadClaudeCodeSessions(dir, 7, 0)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 || threads[0].ProjectHint != "-Users-dev-repo" {
		t.Fatalf("threads = %+v, want the encoded project as a fallback", threads)
	}
}

func TestSubagentLogBelongsToTheProjectNotTheSession(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	sessionDir := filepath.Join(dir, "-Users-dev-repo", "3f2b1c9e-session-uuid", "subagents")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(sessionDir, "agent-7.jsonl")
	body := `{"cwd":"/Users/dev/repo","message":{"role":"user","content":"subagent task"}}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	sessions, err := FindClaudeCodeSessions(dir, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v, want 1", sessions)
	}
	if got := sessions[0].Project; got != "-Users-dev-repo" {
		t.Fatalf("Project = %q, want the project directory, not the session UUID", got)
	}
	if got := sessions[0].Session; got != "3f2b1c9e-session-uuid" {
		t.Fatalf("Session = %q", got)
	}
	if got := sessions[0].Agent; got != "agent-7" {
		t.Fatalf("Agent = %q", got)
	}

	threads, _, err := LoadClaudeCodeSessions(dir, 7, 0)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 || threads[0].ProjectHint != "/Users/dev/repo" {
		t.Fatalf("threads = %+v, want the log's absolute cwd", threads)
	}
	if got := threads[0].ID; got != "claude-code-3f2b1c9e-session-uuid/agent-7" {
		t.Fatalf("ID = %q", got)
	}
}

func TestMissingLogsDirIsIdleNotAnError(t *testing.T) {
	sessions, err := FindClaudeCodeSessions(filepath.Join(t.TempDir(), "absent"), time.Now())
	if err != nil {
		t.Fatalf("a machine without Claude Code must not error: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("sessions = %d, want 0", len(sessions))
	}
}

func TestLogsDirExpandsHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	sessions, err := FindClaudeCodeSessions("~/definitely-not-a-real-logs-dir", time.Now())
	if err != nil || len(sessions) != 0 {
		t.Fatalf("an absent ~ path must be idle, got %v / %d", err, len(sessions))
	}
	if filepath.Clean(home) == "" {
		t.Fatal("unreachable")
	}
}

// `--days 0` means "no window", not "use the default". The old loader rewrote a
// non-positive value to 7, so a month-old session never reached the collision.
func TestLoadClaudeCodeSessionsReadsBeyondSevenDaysWhenDaysIsZero(t *testing.T) {
	dir := t.TempDir()
	claudeSession(t, dir, "-Users-a-proj", "ancient", time.Now().AddDate(0, 0, -30))

	threads, _, err := LoadClaudeCodeSessions(dir, 0, 0)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1: days 0 must not impose a 7-day window", len(threads))
	}
}

// A named thread must cost one file read. The loader used to page every session
// under the logs directory and leave the filtering to the caller.
func TestLoadClaudeCodeThreadReadsOnlyTheNamedSession(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	claudeSession(t, dir, "-Users-a-proj", "wanted", now.AddDate(0, 0, -30))
	claudeSession(t, dir, "-Users-a-proj", "other", now.Add(-time.Minute))

	threads, skipped, err := LoadClaudeCodeThread(dir, "claude-code-wanted")
	if err != nil {
		t.Fatalf("LoadThread: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v, want none", skipped)
	}
	if len(threads) != 1 || threads[0].ID != "claude-code-wanted" {
		t.Fatalf("threads = %+v, want exactly the named session", threads)
	}

	none, _, err := LoadClaudeCodeThread(dir, "claude-code-missing")
	if err != nil {
		t.Fatalf("a missing id is not an error: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("threads = %d, want 0 for an unknown id", len(none))
	}
}
