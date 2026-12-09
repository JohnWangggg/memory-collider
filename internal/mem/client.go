// Package mem is the Nowledge Mem MCP client: it pushes reviewed skill changes
// into Mem's A/B approval flow and never activates anything on its own.
package mem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Actions a push can carry, mirroring the four-end contract in 设计规格 FR-5.
const (
	ActionCreate    = "create_skill"
	ActionImprove   = "propose_skill_improvement"
	ActionSuggest   = "suggest_skill_check"
	ToolCreateSkill = "create_skill"
	ToolImprove     = "propose_skill_improvement"
	ToolSuggest     = "suggest_skill_check"
)

// Payload is one reviewed change to propose. SkillID is required for improve and
// suggest; Create carries the text of a skill Mem does not know yet.
type Payload struct {
	Action      string   `json:"action"`
	SkillName   string   `json:"skill_name"`
	SkillID     string   `json:"skill_id,omitempty"`
	Purpose     string   `json:"purpose,omitempty"`
	What        string   `json:"what,omitempty"`
	Task        string   `json:"task,omitempty"`
	MustInclude string   `json:"must_include,omitempty"`
	MemoryIDs   []string `json:"memory_ids,omitempty"`
	ThreadIDs   []string `json:"thread_ids,omitempty"`
}

// Validate refuses a payload the MCP server would reject, before any network call.
func (p Payload) Validate() error {
	switch p.Action {
	case ActionCreate:
		if strings.TrimSpace(p.SkillName) == "" {
			return errors.New("create_skill needs a name")
		}
		if strings.TrimSpace(p.Purpose) == "" {
			return errors.New("create_skill needs a purpose")
		}
	case ActionImprove:
		if strings.TrimSpace(p.SkillID) == "" {
			return errors.New("propose_skill_improvement needs a bound skill_id")
		}
		if strings.TrimSpace(p.What) == "" {
			return errors.New("propose_skill_improvement needs what to change")
		}
	case ActionSuggest:
		if strings.TrimSpace(p.SkillID) == "" {
			return errors.New("suggest_skill_check needs a bound skill_id")
		}
		if strings.TrimSpace(p.Task) == "" || strings.TrimSpace(p.MustInclude) == "" {
			return errors.New("suggest_skill_check needs task and must_include")
		}
	default:
		return fmt.Errorf("unknown action %q", p.Action)
	}
	return nil
}

// Result is what the server answered, or why it did not.
type Result struct {
	Action  string `json:"action"`
	SkillID string `json:"skill_id,omitempty"`
	OK      bool   `json:"ok"`
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Client is a minimal Streamable HTTP MCP client: one initialize, then tools/call.
type Client struct {
	URL     string
	AppName string
	SpaceID string
	Timeout time.Duration
	http    *http.Client
	session atomic.Value // string
}

// New builds a client with a bounded timeout so a wedged Mem cannot hang a run.
func New(url, appName, spaceID string, timeoutSec int) *Client {
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	return &Client{
		URL:     url,
		AppName: appName,
		SpaceID: spaceID,
		Timeout: time.Duration(timeoutSec) * time.Second,
		http:    &http.Client{Timeout: time.Duration(timeoutSec) * time.Second},
	}
}

// WithSpace returns a client scoped to spaceID while reusing the underlying HTTP
// transport. A distinct space gets its own MCP session so X-Space-Id headers never
// bleed across spaces.
func (c *Client) WithSpace(spaceID string) *Client {
	spaceID = strings.TrimSpace(spaceID)
	if c == nil || spaceID == "" || spaceID == c.SpaceID {
		return c
	}
	return &Client{
		URL:     c.URL,
		AppName: c.AppName,
		SpaceID: spaceID,
		Timeout: c.Timeout,
		http:    c.http,
	}
}

// Probe reports whether the endpoint answers an MCP initialize.
func (c *Client) Probe(ctx context.Context) error {
	_, err := c.initialize(ctx)
	return err
}

// Push sends one payload, converting a transport failure into a skipped result
// rather than an aborted run: Mem being down must not lose a reviewed apply.
func (c *Client) Push(ctx context.Context, payload Payload) Result {
	result := Result{Action: payload.Action, SkillID: payload.SkillID}
	if err := payload.Validate(); err != nil {
		result.Detail = err.Error()
		return result
	}
	tool, args, err := payload.call()
	if err != nil {
		result.Detail = err.Error()
		return result
	}
	raw, err := c.callTool(ctx, tool, args)
	if err != nil {
		result.Detail = err.Error()
		return result
	}
	result.OK = true
	result.Detail = summarize(raw)
	return result
}

// call maps one payload onto the tool name and arguments the server expects.
func (p Payload) call() (string, map[string]any, error) {
	switch p.Action {
	case ActionCreate:
		args := map[string]any{"name": p.SkillName, "purpose": p.Purpose}
		if len(p.MemoryIDs) > 0 {
			args["memory_ids"] = p.MemoryIDs
		}
		if len(p.ThreadIDs) > 0 {
			args["thread_ids"] = p.ThreadIDs
		}
		return ToolCreateSkill, args, nil
	case ActionImprove:
		return ToolImprove, map[string]any{"skill_id": p.SkillID, "what": p.What}, nil
	case ActionSuggest:
		return ToolSuggest, map[string]any{"skill_id": p.SkillID, "task": p.Task, "must_include": p.MustInclude}, nil
	default:
		return "", nil, fmt.Errorf("unknown action %q", p.Action)
	}
}

func (c *Client) initialize(ctx context.Context) (string, error) {
	body := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": c.AppName, "version": "0.1.0"},
		},
	}
	session, _, err := c.post(ctx, body, "")
	if err != nil {
		return "", err
	}
	if session == "" {
		return "", errors.New("nowledge mem did not return an mcp-session-id")
	}
	c.session.Store(session)
	return session, nil
}

// CallTool exposes the session-managed MCP call so other packages (the trace
// adapter) can read through the same transport the push path proved.
func (c *Client) CallTool(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
	return c.callTool(ctx, tool, args)
}

func (c *Client) callTool(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
	session, _ := c.session.Load().(string)
	if session == "" {
		var err error
		if session, err = c.initialize(ctx); err != nil {
			return nil, err
		}
	}
	body := map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	}
	_, reply, err := c.post(ctx, body, session)
	if err != nil {
		return nil, err
	}
	payload, err := decodeSSE(reply)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Error  *struct{ Message string } `json:"error"`
		Result *struct {
			IsError bool                    `json:"isError"`
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("mcp reply is not JSON-RPC: %s", truncate(string(payload), 200))
	}
	if envelope.Error != nil {
		return nil, fmt.Errorf("mcp error: %s", envelope.Error.Message)
	}
	if envelope.Result == nil {
		return nil, errors.New("mcp reply carried no result")
	}
	if envelope.Result.IsError {
		return nil, fmt.Errorf("tools/call %s failed: %s", tool, truncate(contentText(envelope.Result.Content), 300))
	}
	return json.RawMessage(payload), nil
}

// post performs one JSON-RPC round trip, returning the session id the server
// assigned (initialize only) and the raw body.
func (c *Client) post(ctx context.Context, body map[string]any, session string) (string, []byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(raw))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/event-stream")
	if c.AppName != "" {
		req.Header.Set("APP", c.AppName)
	}
	if c.SpaceID != "" {
		req.Header.Set("X-Space-Id", c.SpaceID)
	}
	if session != "" {
		req.Header.Set("mcp-session-id", session)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("nowledge mem unreachable at %s: %w", c.URL, err)
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("nowledge mem returned HTTP %d: %s", resp.StatusCode, truncate(string(reply), 300))
	}
	return resp.Header.Get("mcp-session-id"), reply, nil
}

// decodeSSE unwraps the Streamable HTTP transport: the JSON-RPC envelope rides a
// `data:` line, and a plain JSON body is accepted too.
func decodeSSE(reply []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(reply)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return trimmed, nil
	}
	for line := range strings.Lines(string(reply)) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload := strings.TrimSpace(rest)
		if payload == "" || payload[0] != '{' {
			continue
		}
		return []byte(payload), nil
	}
	return nil, fmt.Errorf("mcp reply carried no JSON payload: %s", truncate(string(reply), 200))
}

func contentText(content []struct{ Text string }) string {
	var texts []string
	for _, item := range content {
		if strings.TrimSpace(item.Text) != "" {
			texts = append(texts, item.Text)
		}
	}
	return strings.Join(texts, " ")
}

// summarize keeps the reply short enough to print on one line.
func summarize(raw json.RawMessage) string {
	text := string(raw)
	if len([]rune(text)) > 240 {
		return string([]rune(text)[:240]) + "…"
	}
	return text
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
