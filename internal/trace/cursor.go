package trace

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// CursorOptions configures the Cursor composer-store adapter.
type CursorOptions struct {
	// DBPath is Cursor's global `state.vscdb` (local_sources.cursor.db_path).
	DBPath string
	// Days limits composers by their last update; 0 means no window.
	Days int
	// Limit caps how many composers are returned, newest first.
	Limit int
	// MinMessages drops composers too short to carry workflow friction.
	MinMessages int
	// MaxMessages keeps only the tail of a long composer; 0 keeps all of it.
	MaxMessages int
	// ThreadID narrows the read to one composer. Without it a `--thread` run
	// pages every composer header and every bubble just to throw all but one
	// away, which is a multi-second read of a multi-gigabyte store.
	ThreadID string
}

// cursorComposerID strips the adapter prefix the thread id carries on the way out,
// so `--thread cursor-<composer>` matches the store's own key.
func cursorComposerID(threadID string) string {
	return strings.TrimPrefix(threadID, "cursor-")
}

// cursorBubble is the subset of a composer bubble worth keeping. The rows are
// megabytes each because Cursor stores every attached code chunk with them, so
// the struct is deliberately narrow: everything else is parsed and dropped.
type cursorBubble struct {
	Type      int             `json:"type"`
	Text      string          `json:"text"`
	CreatedAt string          `json:"createdAt"`
	Tool      *cursorToolData `json:"toolFormerData"`
}

type cursorToolData struct {
	Name   string          `json:"name"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result"`
	Params json.RawMessage `json:"params"`
}

// LoadCursor reads Cursor composer sessions from its SQLite store.
//
// Cursor is the P2 adapter: its store is an internal format, so this reader is
// deliberately conservative — it takes only `type`, `text`, `createdAt` and the
// tool status, and it treats an unknown bubble type as prose rather than
// failing. The value is the tool status: like opencode, Cursor records whether
// a tool call failed, so a failure is a fact instead of an inference.
func LoadCursor(opts CursorOptions) ([]Thread, []string, error) {
	path := opts.DBPath
	if path == "" {
		return nil, nil, nil
	}
	expanded, err := expandHome(path)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(expanded); err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("cursor db %s: %w", expanded, err)
	}
	// query_only is the second lock on the door: mode=ro covers the connection, this
	// covers a statement that somehow is not a read. The store belongs to another
	// application and the user's whole composer history is in it.
	db, err := sql.Open("sqlite", "file:"+expanded+"?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)")
	if err != nil {
		return nil, nil, fmt.Errorf("cursor db %s: %w", expanded, err)
	}
	defer db.Close()
	if !hasTable(db, "composerHeaders") || !hasTable(db, "cursorDiskKV") {
		return nil, nil, fmt.Errorf("%s has no composerHeaders/cursorDiskKV: not a Cursor state store", expanded)
	}

	query := `select composerId, coalesce(lastUpdatedAt, createdAt) from composerHeaders
	          where coalesce(isArchived, 0) = 0`
	args := []any{}
	if wanted := cursorComposerID(opts.ThreadID); wanted != "" {
		query += ` and composerId = ?`
		args = append(args, wanted)
	}
	if opts.Days > 0 {
		query += ` and coalesce(lastUpdatedAt, createdAt) >= ?`
		args = append(args, time.Now().AddDate(0, 0, -opts.Days).UnixMilli())
	}
	query += ` order by coalesce(lastUpdatedAt, createdAt) desc`
	if opts.Limit > 0 {
		query += fmt.Sprintf(` limit %d`, opts.Limit)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("cursor composers: %w", err)
	}
	type composer struct {
		id      string
		updated time.Time
	}
	var composers []composer
	for rows.Next() {
		var (
			id      string
			updated int64
		)
		if err := rows.Scan(&id, &updated); err != nil {
			rows.Close()
			return nil, nil, err
		}
		composers = append(composers, composer{id: id, updated: time.UnixMilli(updated)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var (
		threads []Thread
		skipped []string
	)
	for _, entry := range composers {
		thread, err := cursorThread(db, entry.id, entry.updated, opts.MaxMessages)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", entry.id, err))
			continue
		}
		if len(thread.Messages) < opts.MinMessages {
			continue
		}
		threads = append(threads, thread)
	}
	return threads, skipped, nil
}

func cursorThread(db *sql.DB, composerID string, updated time.Time, maxMessages int) (Thread, error) {
	rows, err := db.Query(`select value from cursorDiskKV where key like ?`, "bubbleId:"+composerID+":%")
	if err != nil {
		return Thread{}, err
	}
	defer rows.Close()
	type bubble struct {
		created time.Time
		order   int
		message Message
	}
	var bubbles []bubble
	index := 0
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return Thread{}, err
		}
		var parsed cursorBubble
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			// A bubble this reader cannot parse is skipped, not fatal: the store
			// version moves with Cursor, not with this tool.
			continue
		}
		created, _ := time.Parse(time.RFC3339, parsed.CreatedAt)
		for _, message := range cursorMessages(parsed) {
			index++
			bubbles = append(bubbles, bubble{created: created, order: index, message: message})
		}
	}
	if err := rows.Err(); err != nil {
		return Thread{}, err
	}
	sort.SliceStable(bubbles, func(i, j int) bool {
		if bubbles[i].created.Equal(bubbles[j].created) {
			return bubbles[i].order < bubbles[j].order
		}
		return bubbles[i].created.Before(bubbles[j].created)
	})
	thread := Thread{
		ID:        "cursor-" + composerID,
		Source:    "cursor",
		SpaceID:   "default",
		Timestamp: updated.UTC().Format(time.RFC3339),
	}
	for _, entry := range bubbles {
		thread.Messages = append(thread.Messages, entry.message)
	}
	if maxMessages > 0 && len(thread.Messages) > maxMessages {
		thread.Messages = thread.Messages[len(thread.Messages)-maxMessages:]
	}
	for index := range thread.Messages {
		thread.Messages[index].Index = index
	}
	return thread, nil
}

// cursorMessages maps one bubble onto the adapter shape. `type` 1 is the human
// turn and 2 the assistant's; any other value is treated as assistant prose so
// a future bubble kind still contributes its text instead of vanishing.
func cursorMessages(bubble cursorBubble) []Message {
	role := RoleAssistant
	if bubble.Type == 1 {
		role = RoleUser
	}
	var out []Message
	if strings.TrimSpace(bubble.Text) != "" {
		out = append(out, Message{Role: role, Content: truncateContent(bubble.Text)})
	}
	if bubble.Tool != nil && bubble.Tool.Name != "" {
		out = append(out, Message{
			Role:     RoleTool,
			ToolName: bubble.Tool.Name,
			Content:  truncateContent(cursorToolText(bubble.Tool)),
			IsError:  strings.EqualFold(bubble.Tool.Status, "error"),
		})
	}
	return out
}

func cursorToolText(tool *cursorToolData) string {
	for _, raw := range []json.RawMessage{tool.Result, tool.Params} {
		text := strings.TrimSpace(string(raw))
		if text == "" || text == "null" || text == "{}" || text == `""` {
			continue
		}
		var unquoted string
		if err := json.Unmarshal(raw, &unquoted); err == nil {
			return unquoted
		}
		return text
	}
	return tool.Status
}

func hasTable(db *sql.DB, name string) bool {
	var found string
	if err := db.QueryRow(`select name from sqlite_master where type='table' and name = ?`, name).Scan(&found); err != nil {
		return false
	}
	return found == name
}
