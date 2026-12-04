// Package trace loads real conversation traces from Nowledge Mem and Claude Code.
package trace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Message roles after flattening: a tool call becomes its own assistant message
// so Stage 0 can attribute a failure to the command that caused it.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message is one normalised turn.
type Message struct {
	Index     int    `json:"index"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
	ToolName  string `json:"tool_name,omitempty"`
	IsError   bool   `json:"is_error"`
}

// Thread is one conversation.
type Thread struct {
	ID      string `json:"thread_id"`
	Source  string `json:"source"`
	SpaceID string `json:"space_id"`
	// Title is what the source calls this conversation ("Fix flaky CI on main").
	// It is not a project: Nowledge Mem and opencode fill it with human prose, so
	// putting it in ProjectHint made every session title look like an unconfirmed
	// project directory once a remote gateway was configured.
	Title string `json:"title,omitempty"`
	// ProjectHint is a project directory when one is known, empty otherwise. Only
	// an absolute path qualifies: a prose title cannot be attributed to a project,
	// and guessing would silently widen a privacy decision.
	ProjectHint string    `json:"project_hint,omitempty"`
	Timestamp   string    `json:"timestamp,omitempty"`
	Outcome     string    `json:"skill_outcome,omitempty"`
	Messages    []Message `json:"messages"`
}

// pathHint returns raw when it names an absolute directory, empty otherwise.
func pathHint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !paths.IsAbs(trimmed) {
		return ""
	}
	return trimmed
}

// Tokens estimates the thread's size the way the design budgets it.
func (t Thread) Tokens() int {
	total := 0
	for _, m := range t.Messages {
		total += EstimateTokens(m.Content)
	}
	return total
}

// EstimateTokens treats CJK as ~1.5 tokens per rune and latin as ~0.25.
func EstimateTokens(text string) int {
	cjk, other := 0, 0
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
			continue
		}
		other++
	}
	est := int(float64(cjk)*1.5 + float64(other)/4.0)
	if est < 1 {
		return 1
	}
	return est
}

// NmemOptions select which threads to load.
type NmemOptions struct {
	Limit      int
	Source     string
	Space      string
	ThreadID   string
	Days       int
	MCPURL     string // Nowledge Mem Streamable HTTP endpoint; empty = CLI only
	APIURL     string
	MinMsgs    int
	MaxMsgs    int // per-thread page cap, 0 = all
	PageSize   int
	TimeoutSec int
}

// LoadNmem reads threads through the `nmem` CLI. The MCP endpoint is the primary
// path in the design; the CLI is the sanctioned degradation (设计规格 FR-2).
func LoadNmem(ctx context.Context, opts NmemOptions) ([]Thread, error) {
	if opts.PageSize <= 0 {
		opts.PageSize = 200
	}
	if opts.TimeoutSec <= 0 {
		opts.TimeoutSec = 60
	}
	if _, err := exec.LookPath("nmem"); err != nil {
		return nil, fmt.Errorf("`nmem` not on PATH: %w", err)
	}

	if opts.ThreadID != "" {
		thread, err := loadNmemThread(ctx, opts, opts.ThreadID)
		if err != nil {
			return nil, err
		}
		return []Thread{thread}, nil
	}

	args := []string{"threads", "list", "-n", fmt.Sprint(opts.Limit), "--json"}
	if opts.Source != "" {
		args = append(args, "--source", opts.Source)
	}
	if opts.Space != "" {
		args = append(args, "--space", opts.Space)
	}
	raw, err := runNmem(ctx, opts, args...)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Threads []struct {
			ID        string `json:"id"`
			ThreadID  string `json:"thread_id"`
			Title     string `json:"title"`
			Source    string `json:"source"`
			SpaceID   string `json:"space_id"`
			CreatedAt string `json:"created_at"`
			Messages  int    `json:"messages"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, fmt.Errorf("parse thread list: %w", err)
	}

	type candidate struct {
		id        string
		createdAt string
		messages  int
	}
	var picked []candidate
	cutoff := time.Time{}
	if opts.Days > 0 {
		cutoff = time.Now().Add(-time.Duration(opts.Days) * 24 * time.Hour)
	}
	for _, row := range listed.Threads {
		id := row.ID
		if id == "" {
			id = row.ThreadID
		}
		if opts.MinMsgs > 0 && row.Messages < opts.MinMsgs {
			continue
		}
		if !cutoff.IsZero() {
			created, err := parseTime(row.CreatedAt)
			if err == nil && created.Before(cutoff) {
				continue
			}
		}
		picked = append(picked, candidate{id, row.CreatedAt, row.Messages})
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].messages > picked[j].messages })

	var threads []Thread
	for _, cand := range picked {
		thread, err := loadNmemThread(ctx, opts, cand.id)
		if err != nil {
			return threads, err
		}
		threads = append(threads, thread)
	}
	return threads, nil
}

func loadNmemThread(ctx context.Context, opts NmemOptions, id string) (Thread, error) {
	offset := 0
	var payload struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Source    string `json:"source"`
		SpaceID   string `json:"space_id"`
		CreatedAt string `json:"created_at"`
		Messages  []struct {
			Index     int    `json:"index"`
			Role      string `json:"role"`
			Content   string `json:"content"`
			Timestamp string `json:"timestamp"`
		} `json:"messages"`
	}
	collected := make([]json.RawMessage, 0, 128)
	for {
		want := opts.PageSize
		if opts.MaxMsgs > 0 && opts.MaxMsgs-offset < want {
			want = opts.MaxMsgs - offset
		}
		if want <= 0 {
			break
		}
		raw, err := runNmem(ctx, opts, "threads", "show", id, "--json", "-n", fmt.Sprint(want), "--offset", fmt.Sprint(offset))
		if err != nil {
			return Thread{}, err
		}
		var page struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Source    string `json:"source"`
			SpaceID   string `json:"space_id"`
			CreatedAt string `json:"created_at"`
			Messages  []struct {
				Index     int    `json:"index"`
				Role      string `json:"role"`
				Content   string `json:"content"`
				Timestamp string `json:"timestamp"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return Thread{}, fmt.Errorf("parse thread %s: %w", id, err)
		}
		if payload.ID == "" {
			payload.ID, payload.Title, payload.Source = page.ID, page.Title, page.Source
			payload.SpaceID, payload.CreatedAt = page.SpaceID, page.CreatedAt
		}
		if len(page.Messages) == 0 {
			break
		}
		collected = append(collected, raw)
		offset += len(page.Messages)
		payload.Messages = append(payload.Messages, page.Messages...)
		if len(page.Messages) < want {
			break
		}
	}
	_ = collected

	thread := Thread{
		ID:          payload.ID,
		Source:      payload.Source,
		SpaceID:     payload.SpaceID,
		Title:       strings.TrimSpace(payload.Title),
		ProjectHint: pathHint(payload.Title),
		Timestamp:   payload.CreatedAt,
	}
	for _, m := range payload.Messages {
		thread.Messages = append(thread.Messages, Message{
			Index:     m.Index,
			Role:      m.Role,
			Content:   m.Content,
			Timestamp: m.Timestamp,
		})
	}
	if thread.ID == "" {
		thread.ID = id
	}
	return Normalize(thread), nil
}

// apiBase turns the MCP endpoint from config into the REST base the CLI expects.
// `local_sources.nowledge_mem.mcp_url` names the MCP endpoint (`…:14242/mcp`) because
// that is what the push path needs, but `nmem --api-url` wants the host root; passing
// `/mcp` gets `406 Not Acceptable: Client must accept text/event-stream`.
func apiBase(raw string) string {
	trimmed := strings.TrimRight(raw, "/")
	trimmed = strings.TrimSuffix(trimmed, "/mcp")
	trimmed = strings.TrimSuffix(trimmed, "/v1")
	return trimmed
}

func runNmem(ctx context.Context, opts NmemOptions, args ...string) ([]byte, error) {
	if base := apiBase(opts.APIURL); base != "" {
		args = append(args, "--api-url", base)
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(opts.TimeoutSec)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "nmem", args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("nmem %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func parseTime(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsable time %q", raw)
}

// droppedSources record tool call lines but not their output, so a call can never
// be matched with a failure. Binding them anyway fabricates verdicts.
var droppedSources = map[string]bool{"cursor": true, "ai now": true, "alma": true}

var (
	toolCallRe   = regexp.MustCompile(`^\s*\[(?:Tool use|Tool|tool_use):\s*([^\]\n:]+)(?::\s*([^\]\n]*))?\]\s*$`)
	thinkingRe   = regexp.MustCompile(`^\s*(?:\[thinking\]|Thinking:)\s*$`)
	thinkingPre  = regexp.MustCompile(`^\s*(?:\[thinking\]|Thinking:)`)
	dumpHeaderRe = regexp.MustCompile(`^\s*\[([^\]#\n]+)#([0-9A-Fa-f]{4})\]\s*$`)
	numberedRe   = regexp.MustCompile(`^\s*[*+-]?\d+[:+-]`)
	priorMark    = "=== Previous Conversation Context ==="
)

// Normalize flattens tool markers into typed messages and drops prefixes that
// would fabricate tool calls (a compacted earlier transcript replayed as context).
func Normalize(thread Thread) Thread {
	binds := !droppedSources[strings.ToLower(thread.Source)]
	var out []Message
	pending := []string{}

	for _, msg := range thread.Messages {
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		if msg.Role == RoleUser {
			if strings.HasPrefix(content, priorMark) {
				continue
			}
			out = append(out, Message{Index: len(out), Role: RoleUser, Content: truncate(content, 4000), Timestamp: msg.Timestamp})
			continue
		}
		if msg.Role != RoleAssistant && msg.Role != RoleTool {
			continue
		}
		if binds && len(pending) > 0 && !thinkingPre.MatchString(content) {
			out = append(out, Message{
				Index:     len(out),
				Role:      RoleTool,
				Content:   truncate(content, 4000),
				ToolName:  pending[0],
				IsError:   DetectError(content),
				Timestamp: msg.Timestamp,
			})
			pending = pending[1:]
			continue
		}

		declared, parts := splitAssistant(content)
		if binds {
			pending = append(pending, declared...)
		}
		for _, part := range parts {
			if part.kind == "tool_call" {
				out = append(out, Message{Index: len(out), Role: RoleAssistant, Content: part.text, ToolName: part.name, Timestamp: msg.Timestamp})
				continue
			}
			out = append(out, Message{Index: len(out), Role: RoleAssistant, Content: truncate(part.text, 4000), Timestamp: msg.Timestamp})
		}
	}
	thread.Messages = out
	return thread
}

type part struct {
	kind string // prose | tool_call
	name string
	text string
}

func splitAssistant(content string) ([]string, []part) {
	var declared []string
	var parts []part
	var prose []string
	flush := func() {
		if len(prose) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(prose, "\n"))
		prose = nil
		if text != "" {
			parts = append(parts, part{kind: "prose", text: text})
		}
	}
	for _, line := range strings.Split(content, "\n") {
		if match := toolCallRe.FindStringSubmatch(line); match != nil {
			flush()
			name := strings.TrimSpace(match[1])
			arg := strings.TrimSpace(match[2])
			declared = append(declared, name)
			label := "[tool_call:" + name + "]"
			if arg != "" {
				label += " " + arg
			}
			parts = append(parts, part{kind: "tool_call", name: name, text: label})
			continue
		}
		prose = append(prose, line)
	}
	flush()
	return declared, parts
}

type errorRule struct {
	kind string
	re   *regexp.Regexp
}

var errorRules = []errorRule{
	{"traceback", regexp.MustCompile(`Traceback \(most recent call last\)`)},
	{"py_exception", regexp.MustCompile(`(?m)^\s*[A-Za-z_][\w.]*(?:Error|Exception)\s*:\s+\S`)},
	{"cmd_not_found", regexp.MustCompile(`(?i)\bcommand not found\b`)},
	{"no_such_file", regexp.MustCompile(`(?i)\bno such file or directory\b`)},
	{"permission_denied", regexp.MustCompile(`(?i)\bpermission denied\b`)},
	{"nonzero_exit", regexp.MustCompile(`(?i)\bexit(?:ed)? (?:code|status)\b[^\n]{0,6}?\b[1-9]\d*\b`)},
	{"compiler_error", regexp.MustCompile(`(?m)^\s*(?:error\[E\d{3}\]|error:|fatal error:)`)},
	{"test_failure", regexp.MustCompile(`(?m)^(?:=+\s*FAILURES\s*=+|\d+ failed\b|\w+(?:\.\w+)*:\s*FAIL)`)},
	{"panic", regexp.MustCompile(`^\s*panic:`)},
	{"signal_crash", regexp.MustCompile(`(?i)\bsegmentation fault\b|\bSIGSEGV\b|\bSIGABRT\b|\bSIGKILL\b`)},
	{"server_error", regexp.MustCompile(`\bHTTP[/ ]?\d?(?:50[0-4]|429)\b|\bError Domain=`)},
	{"build_failure", regexp.MustCompile(`(?m)^make(?:\[\d+\])?: \*\*\* .*(?:Error|错误) \d+|^npm ERR!`)},
}

// DetectError reports whether flattened tool output contains a failure.
// Numbered file dumps are skipped: they inline source code that mentions errors.
func DetectError(text string) bool {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if dumpHeaderRe.MatchString(line) || numberedRe.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	body := strings.Join(kept, "\n")
	for _, rule := range errorRules {
		if rule.re.MatchString(body) {
			return true
		}
	}
	return false
}

// LoadClaudeCodeJSONL reads one Claude Code session file.
func LoadClaudeCodeJSONL(path string) (Thread, error) {
	file, err := os.Open(path)
	if err != nil {
		return Thread{}, err
	}
	defer file.Close()

	thread := Thread{
		ID:      "claude-code-" + strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		Source:  "claude_code",
		SpaceID: "default",
	}
	// tool_use and tool_result live in different records, so the id → name map has
	// to span the whole file.
	toolNames := map[string]string{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for scanner.Scan() {
		line := bytesTrim(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			continue
		}
		if thread.ProjectHint == "" {
			if cwd, ok := record["cwd"].(string); ok {
				thread.ProjectHint = cwd
			}
		}
		if ts, ok := record["timestamp"].(string); ok && thread.Timestamp == "" {
			thread.Timestamp = ts
		}
		message, ok := record["message"].(map[string]any)
		if !ok {
			message = record
		}
		role, _ := message["role"].(string)
		switch content := message["content"].(type) {
		case string:
			thread.Messages = append(thread.Messages, Message{Index: len(thread.Messages), Role: role, Content: truncate(content, 4000)})
		case []any:
			for _, block := range content {
				entry, ok := block.(map[string]any)
				if !ok {
					continue
				}
				kind, _ := entry["type"].(string)
				switch kind {
				case "text":
					text, _ := entry["text"].(string)
					if text != "" {
						thread.Messages = append(thread.Messages, Message{Index: len(thread.Messages), Role: role, Content: truncate(text, 4000)})
					}
				case "tool_use":
					name, _ := entry["name"].(string)
					name = toolNameOf(name)
					if id, ok := entry["id"].(string); ok && id != "" {
						toolNames[id] = name
					}
					args, _ := json.Marshal(entry["input"])
					thread.Messages = append(thread.Messages, Message{
						Index:    len(thread.Messages),
						Role:     RoleAssistant,
						Content:  fmt.Sprintf("[tool_call:%s] %s", name, truncate(string(args), 1000)),
						ToolName: name,
					})
				case "tool_result":
					body := stringify(entry["content"])
					isError, _ := entry["is_error"].(bool)
					id, _ := entry["tool_use_id"].(string)
					// The result names the tool through the use it answers; the id itself
					// is unique per call, so using it as the tool name made every failure
					// its own tool and hid a stuck loop from the friction screen.
					thread.Messages = append(thread.Messages, Message{
						Index:    len(thread.Messages),
						Role:     RoleTool,
						Content:  truncate(body, 4000),
						ToolName: toolNames[id],
						IsError:  isError,
					})
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return thread, err
	}
	if len(thread.Messages) == 0 {
		return thread, fmt.Errorf("%s: no messages parsed", path)
	}
	return thread, nil
}

// claudeToolNames spells each Claude Code tool the way the rest of the pipeline
// names it, so `bash` in an older log and `Bash` in a current one land in the same
// bucket. Friction groups failures by ToolName; a name that flips case would split
// one stuck loop into two tools that each look innocent.
var claudeToolNames = map[string]string{
	"bash":         "Bash",
	"bashoutput":   "BashOutput",
	"edit":         "Edit",
	"exitplanmode": "ExitPlanMode",
	"glob":         "Glob",
	"grep":         "Grep",
	"killshell":    "KillShell",
	"ls":           "LS",
	"multiedit":    "MultiEdit",
	"notebookedit": "NotebookEdit",
	"notebookread": "NotebookRead",
	"read":         "Read",
	"task":         "Task",
	"todowrite":    "TodoWrite",
	"webfetch":     "WebFetch",
	"websearch":    "WebSearch",
	"write":        "Write",
}

// toolNameOf folds a source's tool name into the unified vocabulary: case is
// normalised, `TodoWrite` stays as written, and empty stays empty. A name the table
// does not know is kept as written rather than guessed at.
func toolNameOf(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		return ""
	}
	if canonical, ok := claudeToolNames[strings.ToLower(name)]; ok {
		return canonical
	}
	return name
}

func stringify(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		var parts []string
		for _, item := range typed {
			if entry, ok := item.(map[string]any); ok {
				if text, ok := entry["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		raw, _ := json.Marshal(value)
		return string(raw)
	}
}

func bytesTrim(in []byte) []byte {
	return []byte(strings.TrimSpace(string(in)))
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
