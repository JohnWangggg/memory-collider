package trace

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/mem"
)

// Server caps, measured against Nowledge Mem 0.10.123: thread_fetch_messages returns
// at most 100 messages per call and thread_search at most 50 threads. Asking for more
// is silently truncated, so every page size must be clamped or paging skips records.
const (
	mcpMessagePage = 100
	mcpSearchPage  = 50
	// mcpSearchPageLimit bounds the search walk. A patrol must not be able to loop
	// forever because a server answers every offset with the same page.
	mcpSearchPageLimit = 10
)

// Load reads trajectories through the Nowledge Mem MCP endpoint, falling back to the
// `nmem` CLI. MCP is the primary path in the design (设计规格 FR-2); the CLI is the
// sanctioned degradation, and a machine running the Mem app always has the endpoint.
func Load(ctx context.Context, opts NmemOptions) ([]Thread, error) {
	if opts.MCPURL == "" {
		return LoadNmem(ctx, opts)
	}
	threads, err := loadMCP(ctx, opts)
	if err == nil {
		return threads, nil
	}
	fallback, cliErr := LoadNmem(ctx, opts)
	if cliErr != nil {
		return nil, fmt.Errorf("nowledge mem mcp: %w; nmem cli: %w", err, cliErr)
	}
	return fallback, nil
}

func loadMCP(ctx context.Context, opts NmemOptions) ([]Thread, error) {
	if opts.PageSize <= 0 {
		opts.PageSize = mcpMessagePage
	}
	if opts.TimeoutSec <= 0 {
		opts.TimeoutSec = 60
	}
	client := mem.New(opts.MCPURL, "Memory Collider", opts.Space, opts.TimeoutSec)

	if opts.ThreadID != "" {
		// A single named thread is being reviewed on its own; nothing is costed by
		// reading all of it, so the window flag does not apply here.
		single := opts
		single.MaxMsgs = 0
		thread, err := fetchMCPThread(ctx, client, single, opts.ThreadID, 0)
		if err != nil {
			return nil, err
		}
		return []Thread{thread}, nil
	}

	type listing struct {
		ThreadID     string `json:"thread_id"`
		Title        string `json:"title"`
		Source       string `json:"source"`
		SpaceID      string `json:"space_id"`
		LastActivity string `json:"last_activity"`
		MessageCount int    `json:"message_count"`
	}
	var picked []listing
	cutoff := time.Time{}
	if opts.Days > 0 {
		cutoff = time.Now().Add(-time.Duration(opts.Days) * 24 * time.Hour)
	}
	searchPage := opts.PageSize
	if searchPage > mcpSearchPage {
		searchPage = mcpSearchPage
	}
	// The server ignores `offset` on thread_search and answers with the same first
	// page every time (verified: offset 0 and 50 both return the identical 50 rows).
	// Without the seen-set this loop never ends and the funnel grows without bound.
	seen := map[string]bool{}
	pages := 0
	for offset := 0; ; {
		args := map[string]any{"limit": searchPage, "offset": offset}
		if opts.Source != "" {
			args["source"] = opts.Source
		}
		if opts.Space != "" {
			args["space_id"] = opts.Space
		}
		var page struct {
			Threads []listing `json:"threads"`
		}
		if err := callMCP(ctx, client, "thread_search", args, &page); err != nil {
			return nil, err
		}
		if len(page.Threads) == 0 {
			break
		}
		offset += len(page.Threads)
		pages++
		added := 0
		for _, row := range page.Threads {
			if row.ThreadID == "" || seen[row.ThreadID] {
				continue
			}
			seen[row.ThreadID] = true
			added++
			if opts.MinMsgs > 0 && row.MessageCount < opts.MinMsgs {
				continue
			}
			if !cutoff.IsZero() {
				// thread_search ignores a `since` argument, so the window is applied here
				// against last_activity rather than silently returning everything.
				activity, err := parseTime(row.LastActivity)
				if err == nil && activity.Before(cutoff) {
					continue
				}
			}
			picked = append(picked, row)
		}
		if added == 0 || len(page.Threads) < searchPage || pages >= mcpSearchPageLimit {
			break
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].MessageCount > picked[j].MessageCount })
	if opts.Limit > 0 && len(picked) > opts.Limit {
		// The CLI path caps with `-n`; capping here keeps `--limit` meaning the same thing
		// whichever transport answered.
		picked = picked[:opts.Limit]
	}

	threads := make([]Thread, 0, len(picked))
	for _, row := range picked {
		thread, err := fetchMCPThread(ctx, client, opts, row.ThreadID, row.MessageCount)
		if err != nil {
			return threads, err
		}
		threads = append(threads, thread)
	}
	return threads, nil
}

func fetchMCPThread(ctx context.Context, client *mem.Client, opts NmemOptions, id string, total int) (Thread, error) {
	var header struct {
		ThreadID  string `json:"thread_id"`
		Title     string `json:"title"`
		Source    string `json:"source"`
		SpaceID   string `json:"space_id"`
		CreatedAt string `json:"created_at"`
	}
	type mcpMessage struct {
		OrderIndex int    `json:"order_index"`
		Role       string `json:"role"`
		Content    string `json:"content"`
		Timestamp  string `json:"timestamp"`
	}
	pageSize := opts.PageSize
	if pageSize <= 0 || pageSize > mcpMessagePage {
		pageSize = mcpMessagePage
	}
	thread := Thread{ID: id, SpaceID: opts.Space}
	// Friction lives at the end of a long session, not in its opening greeting, and a
	// 2600-message thread costs 26 HTTP calls to page from zero. Reading the newest
	// MaxMsgs backwards keeps the evidence and drops the paging.
	offset := 0
	remaining := opts.MaxMsgs
	if opts.MaxMsgs > 0 && total > opts.MaxMsgs {
		offset = total - opts.MaxMsgs
	}
	for {
		want := pageSize
		if opts.MaxMsgs > 0 && remaining < want {
			want = remaining
		}
		if want <= 0 {
			break
		}
		var page struct {
			ThreadID  string       `json:"thread_id"`
			Title     string       `json:"title"`
			Source    string       `json:"source"`
			SpaceID   string       `json:"space_id"`
			CreatedAt string       `json:"created_at"`
			Messages  []mcpMessage `json:"messages"`
		}
		args := map[string]any{"thread_id": id, "limit": want, "offset": offset}
		if err := callMCP(ctx, client, "thread_fetch_messages", args, &page); err != nil {
			return Thread{}, err
		}
		if header.ThreadID == "" {
			header = struct {
				ThreadID  string `json:"thread_id"`
				Title     string `json:"title"`
				Source    string `json:"source"`
				SpaceID   string `json:"space_id"`
				CreatedAt string `json:"created_at"`
			}{page.ThreadID, page.Title, page.Source, page.SpaceID, page.CreatedAt}
		}
		if len(page.Messages) == 0 {
			break
		}
		for _, msg := range page.Messages {
			thread.Messages = append(thread.Messages, Message{
				Index:     msg.OrderIndex,
				Role:      msg.Role,
				Content:   msg.Content,
				Timestamp: msg.Timestamp,
			})
		}
		offset += len(page.Messages)
		remaining -= len(page.Messages)
		if len(page.Messages) < want {
			break
		}
	}
	if header.ThreadID != "" {
		thread.ID = header.ThreadID
	}
	thread.Source = header.Source
	thread.SpaceID = firstNonEmpty(header.SpaceID, opts.Space)
	thread.Title = strings.TrimSpace(header.Title)
	thread.ProjectHint = pathHint(header.Title)
	thread.Timestamp = header.CreatedAt
	if thread.Source == "" {
		thread.Source = "nowledge_mem"
	}
	return Normalize(thread), nil
}

// callMCP unwraps the text envelope MCP tools return and decodes the JSON inside it.
func callMCP(ctx context.Context, client *mem.Client, tool string, args map[string]any, out any) error {
	raw, err := client.CallTool(ctx, tool, args)
	if err != nil {
		return err
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if len(envelope.Result.Content) == 0 {
		return fmt.Errorf("%s returned no content", tool)
	}
	body := envelope.Result.Content[0].Text
	if err := json.Unmarshal([]byte(body), out); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
