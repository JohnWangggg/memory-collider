package trace

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// OmpOptions configures the omp session-log adapter.
type OmpOptions struct {
	// Dir is the omp sessions root (local_sources.omp.dir), holding one
	// directory per project and one JSONL file per session inside it.
	Dir string
	// Days limits sessions by last write; 0 means no window.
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

// ompHarnessFailure matches tool results where the failure is omp's own plumbing:
// the provider stream died before the call ran, or an MCP server never answered.
// The call is invoiced to the agent either way, but a call that never executed is
// not evidence of how the agent works — the same reasoning that keeps opencode's
// permission-daemon outages out of the failure count.
var ompHarnessFailure = regexp.MustCompile(`(?i)Tool call was not executed because the provider stream ended|couldn't run \w+: it didn't answer`)

// LoadOmp reads sessions from omp's JSONL session logs.
//
// omp appends one event per line and links every event to its parent by
// parentId, so the file is a tree written in time order: rewinding and editing
// an earlier turn forks the chain, and the abandoned branch stays in the file.
// There is no stored main-chain pointer like devin's, but none is needed — the
// log is append-only, so the last id in the file is the tip of the branch the
// user is actually on, and walking parentId leaf-to-root reproduces the
// conversation as it stands. Reading the file top to bottom instead would mix
// superseded branches into evidence the friction screen then scores; 11 of the
// 189 files in a real store carry messages that only live on abandoned branches.
//
// Like opencode and devin, tool failure here is a fact rather than an
// inference: every toolResult row carries a structured `isError` boolean, so a
// failed call never has to be guessed from its output text.
func LoadOmp(opts OmpOptions) ([]Thread, []string, error) {
	dir := opts.Dir
	if dir == "" {
		return nil, nil, nil
	}
	expanded, err := expandHome(dir)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(expanded)
	if err != nil {
		if os.IsNotExist(err) {
			// A machine without omp is not an error: the adapter is idle.
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("omp sessions %s: %w", expanded, err)
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("omp sessions %s is not a directory", expanded)
	}

	files, err := ompSessionFiles(expanded, opts)
	if err != nil {
		return nil, nil, err
	}
	var (
		threads []Thread
		skipped []string
	)
	for _, file := range files {
		thread, err := ompThread(file.path, file.modified, opts.MaxMessages)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", file.path, err))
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

type ompSessionFile struct {
	path     string
	modified time.Time
}

// ompSessionFiles lists the session logs newest-first. A session sits at
// <project>/<timestamp>_<uuid>.jsonl; the same-named directory next to it holds
// subagent transcripts, which are a separate agent loop rather than the
// user-facing conversation, so the listing does not recurse. Dotfiles are
// skipped at both levels: omp keeps a live-session lock at
// `.<session>.jsonl.lock.os`, and a lock is not a conversation.
func ompSessionFiles(root string, opts OmpOptions) ([]ompSessionFile, error) {
	projects, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("omp sessions %s: %w", root, err)
	}
	wanted := strings.TrimPrefix(opts.ThreadID, "omp-")
	cutoff := time.Time{}
	if opts.Days > 0 {
		cutoff = time.Now().AddDate(0, 0, -opts.Days)
	}
	var found []ompSessionFile
	for _, project := range projects {
		if !project.IsDir() || strings.HasPrefix(project.Name(), ".") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, project.Name()))
		if err != nil {
			// One unreadable project must not hide the sessions next to it.
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			if wanted != "" && !strings.Contains(name, wanted) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if !cutoff.IsZero() && info.ModTime().Before(cutoff) {
				continue
			}
			found = append(found, ompSessionFile{path: filepath.Join(root, project.Name(), name), modified: info.ModTime()})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if !found[i].modified.Equal(found[j].modified) {
			return found[i].modified.After(found[j].modified)
		}
		return found[i].path < found[j].path
	})
	if opts.Limit > 0 && len(found) > opts.Limit {
		found = found[:opts.Limit]
	}
	return found, nil
}

// ompEvent is the subset of one JSONL row worth keeping. The rows carry runtime
// metadata, padding and digests that only exist for the harness itself.
type ompEvent struct {
	typ       string
	id        string
	parent    string
	timestamp string
	title     string
	cwd       string
	role      string
	toolName  string
	isError   bool
	content   []ompContent
}

type ompContent struct {
	typ       string
	text      string
	toolName  string
	arguments map[string]any
}

func ompThread(path string, modified time.Time, maxMessages int) (Thread, error) {
	file, err := os.Open(path)
	if err != nil {
		return Thread{}, err
	}
	defer file.Close()

	var events []ompEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		event := parseOmpEvent(line)
		if event.typ == "" {
			continue
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return Thread{}, err
	}

	thread := Thread{
		Source:  "omp",
		SpaceID: "default",
	}
	for _, event := range events {
		switch event.typ {
		case "session":
			thread.ProjectHint = pathHint(event.cwd)
			if event.id != "" {
				thread.ID = "omp-" + event.id
			}
		case "title", "title_change":
			if strings.TrimSpace(event.title) != "" {
				thread.Title = strings.TrimSpace(event.title)
			}
		}
		if event.timestamp != "" {
			// The log is append-only, so the last timestamped row is the session's
			// last activity — the same fact devin reads from last_activity_at.
			thread.Timestamp = event.timestamp
		}
	}
	if thread.Timestamp == "" {
		thread.Timestamp = modified.UTC().Format(time.RFC3339)
	}
	if thread.ID == "" {
		// A file without its session line is still a conversation; the uuid is in
		// the name, which is also what Nowledge Mem mirrors the session under.
		thread.ID = "omp-" + ompFileUUID(path)
	}

	byID := map[string]int{}
	lastWithID := -1
	for index, event := range events {
		if event.id == "" {
			continue
		}
		byID[event.id] = index
		lastWithID = index
	}

	// Walk the active branch tip-to-root, then reverse. Events off it — turns the
	// user rewound away from — never enter the thread: they are not what happened.
	var order []int
	if lastWithID >= 0 {
		seen := map[string]bool{}
		for cursor := events[lastWithID].id; cursor != ""; {
			if seen[cursor] {
				break
			}
			seen[cursor] = true
			index, ok := byID[cursor]
			if !ok {
				break
			}
			order = append(order, index)
			cursor = events[index].parent
		}
		for left, right := 0, len(order)-1; left < right; left, right = left+1, right-1 {
			order[left], order[right] = order[right], order[left]
		}
	}
	if len(order) == 0 {
		// A file whose rows carry no ids cannot be walked; file order is the only
		// order it has, and a degraded read beats none.
		for index := range events {
			order = append(order, index)
		}
	}

	for _, index := range order {
		event := events[index]
		if event.typ != "message" {
			continue
		}
		thread.Messages = append(thread.Messages, ompMessages(event)...)
	}
	for index := range thread.Messages {
		thread.Messages[index].Index = index
	}
	if len(thread.Messages) == 0 {
		return Thread{}, fmt.Errorf("no messages parsed")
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

// ompMessages turns one message row into the adapter's shape. thinking blocks
// are dropped: they are the model's scratchpad, not the conversation the user
// saw, and keeping them would double the tokens the screen pays for. developer
// and custom roles are harness injections (todo nags, runtime reminders), not
// dialogue. The invocation keeps its tool name for the same reason devin's
// does: a revert command is evidence only when the command itself is visible.
func ompMessages(event ompEvent) []Message {
	var out []Message
	switch event.role {
	case RoleUser:
		if text := joinOmpText(event.content); strings.TrimSpace(text) != "" {
			out = append(out, Message{Role: RoleUser, Content: truncateContent(text)})
		}
	case RoleAssistant:
		for _, part := range event.content {
			switch part.typ {
			case "text":
				if strings.TrimSpace(part.text) != "" {
					out = append(out, Message{Role: RoleAssistant, Content: truncateContent(part.text)})
				}
			case "toolCall":
				text := devinCallText(part.arguments)
				if text == "" {
					continue
				}
				out = append(out, Message{Role: RoleAssistant, ToolName: part.toolName, Content: truncateContent(text)})
			}
		}
	case "toolResult":
		text := truncateContent(joinOmpText(event.content))
		if strings.TrimSpace(text) == "" {
			return nil
		}
		name := event.toolName
		if name == "" {
			name = "tool"
		}
		out = append(out, Message{
			Role:     RoleTool,
			ToolName: name,
			Content:  text,
			IsError:  event.isError && !harnessFailure.MatchString(text) && !ompHarnessFailure.MatchString(text),
		})
	}
	return out
}

// joinOmpText flattens the text parts of one content list; images carry no text
// the screen can read, so they contribute nothing.
func joinOmpText(content []ompContent) string {
	var parts []string
	for _, part := range content {
		if part.typ == "text" && part.text != "" {
			parts = append(parts, part.text)
		}
	}
	return strings.Join(parts, "\n")
}

func parseOmpEvent(line string) ompEvent {
	var raw struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		ParentID  string `json:"parentId"`
		Timestamp string `json:"timestamp"`
		Title     string `json:"title"`
		Cwd       string `json:"cwd"`
		Message   struct {
			Role     string `json:"role"`
			ToolName string `json:"toolName"`
			IsError  bool   `json:"isError"`
			// Content is polymorphic: an array of blocks on the dialogue roles, a
			// plain string on harness-injected custom rows. Strictly typing it
			// drops the whole row, and a dropped row is a missing link — the
			// chain walk stops there and the rest of the session never happened.
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return ompEvent{}
	}
	var blocks []struct {
		Type      string         `json:"type"`
		Text      string         `json:"text"`
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	_ = json.Unmarshal(raw.Message.Content, &blocks)
	event := ompEvent{
		typ:       raw.Type,
		id:        raw.ID,
		parent:    raw.ParentID,
		timestamp: raw.Timestamp,
		title:     raw.Title,
		cwd:       raw.Cwd,
		role:      raw.Message.Role,
		toolName:  raw.Message.ToolName,
		isError:   raw.Message.IsError,
	}
	for _, part := range blocks {
		event.content = append(event.content, ompContent{
			typ:       part.Type,
			text:      part.Text,
			toolName:  part.Name,
			arguments: part.Arguments,
		})
	}
	return event
}

// ompFileUUID extracts the uuid a session file is named after
// (`<timestamp>_<uuid>.jsonl`); without one the stem is the best key left.
func ompFileUUID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(filepath.Base(path)))
	if index := strings.LastIndex(stem, "_"); index >= 0 && index+1 < len(stem) {
		return stem[index+1:]
	}
	return stem
}
