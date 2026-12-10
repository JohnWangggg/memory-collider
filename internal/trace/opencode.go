package trace

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// OpenCodeOptions configures the SQLite session-store adapter.
type OpenCodeOptions struct {
	// DBPath is the opencode database (local_sources.opencode.db_path).
	DBPath string
	// Days limits sessions by their last update; 0 means no window.
	Days int
	// Limit caps how many sessions are returned, newest first.
	Limit int
	// MinMessages drops sessions too short to carry workflow friction.
	MinMessages int
	// MaxMessages keeps only the tail of a long session; 0 keeps all of it.
	MaxMessages int
	// ThreadID narrows the read to one session, so a named-thread run does not
	// walk every session in the store first.
	ThreadID string
	// ProjectDir, when non-empty, restricts reads to sessions whose canonical
	// directory matches canonical(ProjectDir) exactly (never subdirectories,
	// sibling prefixes like /repo2, relative paths, or unresolvable paths).
	// Filtering runs on session metadata BEFORE applying Limit.
	ProjectDir string
	// NoSidecar guarantees SQLite read-only access never creates -wal/-shm
	// sidecar files next to DBPath (uses immutable=1 when no -wal exists, and
	// fails closed if a -wal exists without an accompanying -shm).
	NoSidecar bool
}

// LoadOpenCode reads sessions straight from opencode's SQLite store.
//
// This is the only adapter whose tool results are structured rather than
// flattened into prose: each `part` row carries `state.status`, so a failed tool
// call is a fact (`"error"`) instead of something to infer from output text.
// Sessions opencode cannot parse are reported by name and skipped — a database
// written by a newer schema must not abort a patrol.
func LoadOpenCode(opts OpenCodeOptions) ([]Thread, []string, error) {
	path := opts.DBPath
	if path == "" {
		return nil, nil, nil
	}
	if strings.HasPrefix(path, "~") {
		expanded, err := expandHome(path)
		if err != nil {
			return nil, nil, err
		}
		path = expanded
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			// A machine without opencode is not an error: the adapter is idle.
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("opencode db %s: %w", path, err)
	}
	// Read-only twice over: mode=ro for the connection, query_only for any statement
	// that reached the connection by another path. This file is opencode's live
	// store, and a patrol has no business writing to it.
	fileURI := sqliteFileURI(path)
	dsn := fileURI + "?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)"
	if opts.NoSidecar {
		walExists, walErr := fileExists(path + "-wal")
		if walErr != nil {
			return nil, nil, fmt.Errorf("opencode db %s: inspect wal: %w", path, walErr)
		}
		if walExists {
			// Refuse read-only open when an active -wal file exists: ordinary
			// mode=ro has a TOCTOU race where SQLite may create/recreate -shm,
			// while immutable=1 would skip WAL locking and uncheckpointed writes.
			return nil, nil, fmt.Errorf("opencode db %s has an active -wal file; refusing read-only open to guarantee zero sidecar creation", path)
		}
		// No active WAL file: immutable=1 guarantees SQLite will never create
		// -wal or -shm sidecar files next to the source database.
		dsn = fileURI + "?mode=ro&immutable=1&_pragma=query_only(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("opencode db %s: %w", path, err)
	}
	defer db.Close()

	sessions, err := openCodeSessions(db, opts)
	if err != nil {
		return nil, nil, err
	}
	var (
		threads []Thread
		skipped []string
	)
	for _, session := range sessions {
		thread, err := openCodeThread(db, session, opts.MaxMessages)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", session.id, err))
			continue
		}
		if len(thread.Messages) < opts.MinMessages {
			continue
		}
		threads = append(threads, thread)
	}
	sort.SliceStable(threads, func(i, j int) bool {
		return len(threads[i].Messages) > len(threads[j].Messages)
	})
	return threads, skipped, nil
}

type openCodeSession struct {
	id       string
	title    string
	cwd      string
	updated  time.Time
	messages int
}

func openCodeSessions(db *sql.DB, opts OpenCodeOptions) ([]openCodeSession, error) {
	query := `select id, title, coalesce(directory, ''), time_updated,
	                 (select count(*) from message m where m.session_id = session.id)
	          from session`
	args := []any{}
	// A named session is fetched by key; otherwise the window applies. Both must
	// survive as AND clauses, so the WHERE is built from a list rather than from
	// two independent branches that would each want to own the keyword.
	var conditions []string
	if wanted := strings.TrimPrefix(opts.ThreadID, "opencode-"); wanted != "" {
		conditions = append(conditions, "id = ?")
		args = append(args, wanted)
	}
	if opts.Days > 0 {
		conditions = append(conditions, "time_updated >= ?")
		args = append(args, time.Now().AddDate(0, 0, -opts.Days).UnixMilli())
	}
	var targetDir string
	if opts.ProjectDir != "" {
		resolved, err := canonicalExistingDir(opts.ProjectDir)
		if err != nil {
			return nil, fmt.Errorf("opencode project dir %q: %w", opts.ProjectDir, err)
		}
		targetDir = resolved
	}
	if len(conditions) > 0 {
		query += " where " + strings.Join(conditions, " and ")
	}
	query += ` order by time_updated desc`
	// When filtering by ProjectDir, filter session metadata BEFORE applying
	// Limit so newer sessions from other projects cannot crowd out matches.
	if opts.Limit > 0 && targetDir == "" {
		query += fmt.Sprintf(` limit %d`, opts.Limit)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("opencode sessions: %w", err)
	}
	defer rows.Close()
	var out []openCodeSession
	for rows.Next() {
		var (
			session openCodeSession
			updated int64
		)
		if err := rows.Scan(&session.id, &session.title, &session.cwd, &updated, &session.messages); err != nil {
			return nil, fmt.Errorf("opencode sessions: %w", err)
		}
		if targetDir != "" {
			sessionDir, ok := canonicalSessionDir(session.cwd)
			if !ok || sessionDir != targetDir {
				continue
			}
		}
		session.updated = time.UnixMilli(updated)
		out = append(out, session)
		if targetDir != "" && opts.Limit > 0 && len(out) >= opts.Limit {
			break
		}
	}
	return out, rows.Err()
}

func sqliteFileURI(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		// Windows drive paths like C:/... become file:///C:/...
		slashed = "/" + slashed
	}
	u := &url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// canonicalExistingDir resolves an absolute directory path as-is (preserving
// trailing spaces if any) through symlinks, verifies it is a directory, and cleans it.
func canonicalExistingDir(raw string) (string, error) {
	if raw == "" || !filepath.IsAbs(raw) {
		return "", fmt.Errorf("must be an absolute path")
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory")
	}
	return filepath.Clean(resolved), nil
}

// canonicalSessionDir resolves a session's stored directory metadata verbatim
// (no whitespace trimming). Empty, relative, missing, non-directory, or
// unresolvable paths return ok=false and are skipped.
func canonicalSessionDir(raw string) (string, bool) {
	if raw == "" || !filepath.IsAbs(raw) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Clean(resolved), true
}

func openCodeThread(db *sql.DB, session openCodeSession, maxMessages int) (Thread, error) {
	rows, err := db.Query(`select id, data from message where session_id = ? order by time_created, id`, session.id)
	if err != nil {
		return Thread{}, err
	}
	type row struct{ id, data string }
	var messages []row
	for rows.Next() {
		var message row
		if err := rows.Scan(&message.id, &message.data); err != nil {
			rows.Close()
			return Thread{}, err
		}
		messages = append(messages, message)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Thread{}, err
	}

	thread := Thread{
		ID:      "opencode-" + session.id,
		Source:  "opencode",
		SpaceID: "default",
		// title is human prose ("fix the flaky test"), cwd is the project. Filing
		// the title as a project hint made every session look like an unconfirmed
		// directory the moment a remote gateway was configured.
		Title:       session.title,
		ProjectHint: pathHint(session.cwd),
		Timestamp:   session.updated.UTC().Format(time.RFC3339),
	}
	// One query for the whole session's parts, not one per message. A 597-message
	// session used to cost 597 round trips through a read-only handle on a live
	// 227 MB database, which is most of a patrol's wall clock.
	parts, err := openCodePartsByMessage(db, session.id)
	if err != nil {
		return Thread{}, err
	}
	for _, message := range messages {
		var envelope struct {
			Role string `json:"role"`
		}
		if err := json.Unmarshal([]byte(message.data), &envelope); err != nil {
			continue
		}
		thread.Messages = append(thread.Messages, openCodeMessages(envelope.Role, parts[message.id])...)
	}
	for index := range thread.Messages {
		thread.Messages[index].Index = index
	}
	if maxMessages > 0 && len(thread.Messages) > maxMessages {
		kept := thread.Messages[len(thread.Messages)-maxMessages:]
		for index := range kept {
			kept[index].Index = index
		}
		thread.Messages = kept
	}
	return thread, nil
}

// openCodePartsByMessage reads every part of one session in a single query,
// keyed by message id. The rows keep their per-message order because the outer
// sort is (time_created, id) within the session.
func openCodePartsByMessage(db *sql.DB, sessionID string) (map[string][]map[string]any, error) {
	rows, err := db.Query(`select message_id, data from part
	                       where message_id in (select id from message where session_id = ?)
	                       order by time_created, id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byMessage := map[string][]map[string]any{}
	for rows.Next() {
		var (
			messageID string
			raw       string
		)
		if err := rows.Scan(&messageID, &raw); err != nil {
			return nil, err
		}
		var part map[string]any
		if err := json.Unmarshal([]byte(raw), &part); err != nil {
			continue
		}
		byMessage[messageID] = append(byMessage[messageID], part)
	}
	return byMessage, rows.Err()
}

// harnessFailure matches tool results where the failure is opencode's own plumbing
// (a permission daemon that is down, a hook proxy answering 503), not the agent's
// work. Stage 1's prompt already excludes external outages from friction, so
// counting them as tool failures only buys a paid Stage 1 call that can never
// return a cluster.
var harnessFailure = regexp.MustCompile(`(?i)\[Permission\] Unable to verify permission|\[HookProxy\]|permission service is unreachable|hook API rejected`)

// openCodeMessages turns one message's parts into the adapter's shape: prose
// stays prose, and every tool part becomes its own message carrying the tool
// name and — the reason this adapter exists — the real error status.
func openCodeMessages(role string, parts []map[string]any) []Message {
	var (
		prose []string
		out   []Message
	)
	for _, part := range parts {
		kind, _ := part["type"].(string)
		switch kind {
		case "text":
			if text, ok := part["text"].(string); ok && strings.TrimSpace(text) != "" {
				prose = append(prose, text)
			}
		case "tool":
			name, _ := part["tool"].(string)
			state, _ := part["state"].(map[string]any)
			status, _ := state["status"].(string)
			text := truncateContent(openCodeToolText(state))
			out = append(out, Message{
				Role:     RoleTool,
				ToolName: name,
				Content:  text,
				IsError:  status == "error" && !harnessFailure.MatchString(text),
			})
		}
	}
	if len(prose) > 0 {
		text := strings.Join(prose, "\n")
		if role == RoleUser {
			out = append([]Message{{Role: RoleUser, Content: truncateContent(text)}}, out...)
		} else {
			out = append([]Message{{Role: RoleAssistant, Content: truncateContent(text)}}, out...)
		}
	}
	return out
}

// openCodeToolText prefers whatever the tool actually produced: output on
// success, the error text on failure, and the invocation as a last resort.
func openCodeToolText(state map[string]any) string {
	for _, key := range []string{"output", "error", "title"} {
		if value, ok := state[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	if input, ok := state["input"]; ok {
		if encoded, err := json.Marshal(input); err == nil {
			return string(encoded)
		}
	}
	return ""
}

func truncateContent(text string) string {
	const limit = 4000
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return home + strings.TrimPrefix(path, "~"), nil
	}
	return path, nil
}
