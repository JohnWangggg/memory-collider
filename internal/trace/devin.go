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

// DevinOptions configures the Devin CLI session-store adapter.
type DevinOptions struct {
	// DBPath is the devin sessions database (local_sources.devin.db_path).
	DBPath string
	// Days limits sessions by last activity; 0 means no window.
	Days int
	// Limit caps how many sessions are returned, newest first.
	Limit int
	// MinMessages drops sessions too short to carry workflow friction.
	MinMessages int
	// MaxMessages keeps only the tail of a long session; 0 keeps all of it.
	MaxMessages int
	// ThreadID narrows the read to one session.
	ThreadID string
}

// LoadDevin reads sessions straight from the Devin CLI's SQLite store.
//
// The store is a tree, not a log: every row is one version of one node, nodes
// link parent-to-child by node_id, and sessions carry the leaf of the main
// chain. Streaming rewrites a node in place, so several rows share a node_id
// and the newest row_id is the final content. Linearizing means walking the
// main chain backwards from the leaf and taking each node's newest version —
// reading rows in row_id order instead would interleave branch nodes and
// out-of-date drafts into evidence the friction screen then scores.
//
// Like opencode, tool failure here is a fact rather than an inference:
// tool_call_state carries a structured status ("failed"/"completed") keyed by
// the tool_call_id the result message references.
func LoadDevin(opts DevinOptions) ([]Thread, []string, error) {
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
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("devin db %s: %w", path, err)
	}
	// Read-only twice over, same reasoning as the opencode adapter: this file is
	// the live store of a running CLI.
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)")
	if err != nil {
		return nil, nil, fmt.Errorf("devin db %s: %w", path, err)
	}
	defer db.Close()

	sessions, err := devinSessions(db, opts)
	if err != nil {
		return nil, nil, err
	}
	var (
		threads []Thread
		skipped []string
	)
	for _, session := range sessions {
		thread, err := devinThread(db, session, opts.MaxMessages)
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

type devinSession struct {
	id        string
	title     string
	cwd       string
	updated   time.Time
	mainChain int64
}

func devinSessions(db *sql.DB, opts DevinOptions) ([]devinSession, error) {
	query := `select id, coalesce(title, ''), coalesce(working_directory, ''), last_activity_at, main_chain_id from sessions`
	var args []any
	var conditions []string
	if wanted := strings.TrimPrefix(opts.ThreadID, "devin-"); wanted != "" {
		conditions = append(conditions, "id = ?")
		args = append(args, wanted)
	}
	if opts.Days > 0 {
		conditions = append(conditions, "last_activity_at >= ?")
		args = append(args, time.Now().AddDate(0, 0, -opts.Days).Unix())
	}
	if len(conditions) > 0 {
		query += " where " + strings.Join(conditions, " and ")
	}
	query += " order by last_activity_at desc"
	if opts.Limit > 0 {
		query += fmt.Sprintf(" limit %d", opts.Limit)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("devin sessions: %w", err)
	}
	defer rows.Close()
	var out []devinSession
	for rows.Next() {
		var (
			session devinSession
			updated int64
		)
		if err := rows.Scan(&session.id, &session.title, &session.cwd, &updated, &session.mainChain); err != nil {
			return nil, fmt.Errorf("devin sessions: %w", err)
		}
		session.updated = time.Unix(updated, 0)
		out = append(out, session)
	}
	return out, rows.Err()
}

// devinNode is one row of message_nodes: one version of one chain node.
type devinNode struct {
	rowID   int64
	nodeID  int64
	parent  int64
	message []byte
}

func devinThread(db *sql.DB, session devinSession, maxMessages int) (Thread, error) {
	rows, err := db.Query(`select row_id, node_id, parent_node_id, chat_message from message_nodes where session_id = ? order by row_id`, session.id)
	if err != nil {
		return Thread{}, err
	}
	// newest[nodeID] keeps the row with the highest row_id: streaming writes the
	// same node several times and only the final version is the message the user
	// actually saw.
	newest := map[int64]devinNode{}
	for rows.Next() {
		var (
			node   devinNode
			parent sql.NullInt64
		)
		if err := rows.Scan(&node.rowID, &node.nodeID, &parent, &node.message); err != nil {
			rows.Close()
			return Thread{}, err
		}
		if parent.Valid {
			node.parent = parent.Int64
		}
		if current, ok := newest[node.nodeID]; !ok || node.rowID > current.rowID {
			newest[node.nodeID] = node
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Thread{}, err
	}

	// Walk the main chain leaf-to-root, then reverse. Nodes off the main chain
	// (branches the user abandoned) never enter the thread: they are not what
	// happened.
	var chain []devinNode
	for cursor := session.mainChain; cursor != 0; {
		node, ok := newest[cursor]
		if !ok {
			break
		}
		chain = append(chain, node)
		cursor = node.parent
	}
	for left, right := 0, len(chain)-1; left < right; left, right = left+1, right-1 {
		chain[left], chain[right] = chain[right], chain[left]
	}

	// Tool facts in one query: kind and the structured end status per call id.
	type toolFact struct {
		kind   string
		failed bool
	}
	facts := map[string]toolFact{}
	factRows, err := db.Query(`select tool_call_id, tool_call_json, tool_call_update_json from tool_call_state where session_id = ?`, session.id)
	if err == nil {
		for factRows.Next() {
			var (
				id         string
				callJSON   sql.NullString
				updateJSON sql.NullString
			)
			if err := factRows.Scan(&id, &callJSON, &updateJSON); err != nil {
				break
			}
			fact := toolFact{}
			if callJSON.Valid {
				var call struct {
					Kind string `json:"kind"`
				}
				if json.Unmarshal([]byte(callJSON.String), &call) == nil {
					fact.kind = call.Kind
				}
			}
			if updateJSON.Valid {
				var update struct {
					Status string `json:"status"`
				}
				if json.Unmarshal([]byte(updateJSON.String), &update) == nil {
					fact.failed = update.Status == "failed"
				}
			}
			facts[id] = fact
		}
		factRows.Close()
	}

	thread := Thread{
		ID:          "devin-" + session.id,
		Source:      "devin",
		SpaceID:     "default",
		Title:       session.title,
		ProjectHint: pathHint(session.cwd),
		Timestamp:   session.updated.UTC().Format(time.RFC3339),
	}
	seenMessage := map[string]bool{}
	for _, node := range chain {
		var msg struct {
			MessageID  string `json:"message_id"`
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal(node.message, &msg); err != nil {
			continue
		}
		// A continued message can span several nodes; the chain position already
		// carries the newest version, so a repeated message_id is the same turn.
		if msg.MessageID != "" {
			if seenMessage[msg.MessageID] {
				continue
			}
			seenMessage[msg.MessageID] = true
		}
		switch msg.Role {
		case RoleUser:
			if strings.TrimSpace(msg.Content) != "" {
				thread.Messages = append(thread.Messages, Message{Role: RoleUser, Content: truncateContent(msg.Content)})
			}
		case RoleAssistant:
			if strings.TrimSpace(msg.Content) != "" {
				thread.Messages = append(thread.Messages, Message{Role: RoleAssistant, Content: truncateContent(msg.Content)})
			}
			// The invocation matters to the screen as much as the result: a revert
			// command is evidence only when the command itself is visible, which is
			// why the invocation keeps its tool name rather than folding into prose.
			for _, call := range msg.ToolCalls {
				text := devinCallText(call.Arguments)
				if text == "" {
					continue
				}
				thread.Messages = append(thread.Messages, Message{Role: RoleAssistant, ToolName: call.Name, Content: truncateContent(text)})
			}
		case RoleTool:
			fact := facts[msg.ToolCallID]
			name := fact.kind
			if name == "" {
				name = "tool"
			}
			text := truncateContent(msg.Content)
			thread.Messages = append(thread.Messages, Message{
				Role:     RoleTool,
				ToolName: name,
				Content:  text,
				IsError:  fact.failed && !harnessFailure.MatchString(text),
			})
		}
		// system rows are harness scaffolding, not conversation.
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

// devinCallText renders an invocation's arguments into one comparable line: the
// command for a shell call, the path for a file edit, the query for a search.
func devinCallText(arguments map[string]any) string {
	for _, key := range []string{"command", "file_path", "path", "query", "url", "text_input"} {
		if value, ok := arguments[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	if encoded, err := json.Marshal(arguments); err == nil && len(encoded) > 2 {
		return string(encoded)
	}
	return ""
}
