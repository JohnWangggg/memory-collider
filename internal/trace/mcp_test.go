package trace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeMemMCP serves the two read tools the adapter uses over the Streamable HTTP
// transport, and records the arguments so paging can be asserted.
func fakeMemMCP(t *testing.T) (*httptest.Server, *[]map[string]any) {
	return fakeMemMCPAt(t, "2026-11-26T06:04:21.001Z")
}

func fakeMemMCPAt(t *testing.T, lastActivity string) (*httptest.Server, *[]map[string]any) {
	calls := &[]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-1")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-06-18\"}}\n"))
			return
		}
		if body.Method != "tools/call" {
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n"))
			return
		}
		*calls = append(*calls, body.Params)
		name, _ := body.Params["name"].(string)
		args, _ := body.Params["arguments"].(map[string]any)
		var payload any
		switch name {
		case "thread_search":
			offset := numberArg(args, "offset")
			if offset > 0 {
				payload = map[string]any{"status": "success", "threads": []any{}, "total_found": 1}
				break
			}
			payload = map[string]any{"status": "success", "total_found": 1, "threads": []any{
				map[string]any{
					"thread_id": "omp-aaaa", "title": "fix the build", "source": "omp",
					"space_id": "default", "message_count": 3, "last_activity": lastActivity,
				},
			}}
		case "thread_fetch_messages":
			offset := numberArg(args, "offset")
			all := []map[string]any{
				{"order_index": 0, "role": "user", "content": "别猜了，先看日志", "timestamp": "2026-11-26T06:00:00Z"},
				{"order_index": 1, "role": "assistant", "content": "[Tool: bash]", "timestamp": "2026-11-26T06:00:01Z"},
				{"order_index": 2, "role": "assistant", "content": "make: *** [all] Error 2", "timestamp": "2026-11-26T06:00:02Z"},
			}
			// The real server returns min(limit, remaining), so the fake must too or a
			// short page would look like the end of the thread.
			want := numberArg(args, "limit")
			if want <= 0 || want > len(all) {
				want = len(all)
			}
			page := []any{}
			for index := offset; index < len(all) && len(page) < want; index++ {
				page = append(page, all[index])
			}
			payload = map[string]any{
				"status": "success", "thread_id": "omp-aaaa", "title": "fix the build",
				"source": "omp", "space_id": "default", "created_at": "2026-11-26T06:00:00Z",
				"messages": page, "total_messages": len(all),
			}
		default:
			payload = map[string]any{"status": "success"}
		}
		inner, _ := json.Marshal(payload)
		reply, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 2,
			"result": map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": string(inner)}}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n", reply)
	}))
	t.Cleanup(server.Close)
	return server, calls
}

func numberArg(args map[string]any, key string) int {
	if value, ok := args[key].(float64); ok {
		return int(value)
	}
	return 0
}

func TestLoadMCPReadsThreadsWithTheirToolFailures(t *testing.T) {
	server, calls := fakeMemMCP(t)
	threads, err := Load(context.Background(), NmemOptions{MCPURL: server.URL, MinMsgs: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads))
	}
	thread := threads[0]
	if thread.ID != "omp-aaaa" || thread.Source != "omp" || thread.SpaceID != "default" {
		t.Fatalf("metadata = %+v", thread)
	}
	if thread.Title != "fix the build" {
		t.Fatalf("title = %q", thread.Title)
	}
	// A prose title is not a project directory. Filing it as one made every Mem
	// thread look like an unconfirmed project the moment a remote gateway existed.
	if thread.ProjectHint != "" {
		t.Fatalf("project hint = %q, want empty: a title is not a directory", thread.ProjectHint)
	}
	var errorsFound int
	for _, message := range thread.Messages {
		if message.IsError {
			errorsFound++
		}
	}
	// The flattened `[Tool: bash]` line binds to the make output that follows it.
	if errorsFound != 1 {
		t.Fatalf("tool errors = %d, want 1: %+v", errorsFound, thread.Messages)
	}
	if !strings.Contains(thread.Messages[len(thread.Messages)-1].Content, "Error 2") {
		t.Fatalf("last message = %q", thread.Messages[len(thread.Messages)-1].Content)
	}
	// Paging must advance, or a long thread silently stops at the first page.
	fetches := 0
	for _, call := range *calls {
		if call["name"] == "thread_fetch_messages" {
			fetches++
		}
	}
	if fetches != 2 {
		t.Fatalf("thread_fetch_messages calls = %d, want 2 for 3 messages at 2 per page", fetches)
	}
}

func TestLoadMCPAppliesTheDayWindow(t *testing.T) {
	// thread_search ignores a `since` argument, so the adapter must filter on
	// last_activity itself or a --days run quietly returns the whole history.
	stale, _ := fakeMemMCPAt(t, "2020-01-01T00:00:00.000Z")
	threads, err := Load(context.Background(), NmemOptions{MCPURL: stale.URL, MinMsgs: 1, Days: 7})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("a 2020 thread must not survive a 7-day window: %+v", threads)
	}
	fresh, _ := fakeMemMCPAt(t, time.Now().UTC().Format(time.RFC3339Nano))
	threads, err = Load(context.Background(), NmemOptions{MCPURL: fresh.URL, MinMsgs: 1, Days: 7})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("a thread active today must survive a 7-day window: %+v", threads)
	}
}

func TestLoadMCPClampsPageSizesToTheServerCap(t *testing.T) {
	// The server silently truncates to 50 threads and 100 messages, so an unclamped
	// page size would advance the offset past records that were never read.
	server, calls := fakeMemMCP(t)
	if _, err := Load(context.Background(), NmemOptions{MCPURL: server.URL, MinMsgs: 1, PageSize: 500, Limit: 5}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, call := range *calls {
		args, _ := call["arguments"].(map[string]any)
		limit := numberArg(args, "limit")
		switch call["name"] {
		case "thread_search":
			if limit > 50 {
				t.Fatalf("thread_search limit = %d, want <= 50", limit)
			}
		case "thread_fetch_messages":
			if limit > 100 {
				t.Fatalf("thread_fetch_messages limit = %d, want <= 100", limit)
			}
		}
	}
}

func TestLoadMCPHonoursTheThreadLimit(t *testing.T) {
	server, calls := fakeMemMCP(t)
	// With Limit 0 every listed thread is fetched; the cap is applied after ranking.
	if _, err := Load(context.Background(), NmemOptions{MCPURL: server.URL, MinMsgs: 1, Limit: 1}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	fetches := 0
	for _, call := range *calls {
		if call["name"] == "thread_fetch_messages" {
			fetches++
		}
	}
	if fetches != 1 {
		t.Fatalf("fetched %d threads, want 1", fetches)
	}
}

func TestLoadFallsBackToTheCLIWhenMCPIsDown(t *testing.T) {
	// A closed port fails fast; the CLI is absent on this machine, so the error must
	// name both paths instead of pretending the run simply found no threads.
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)
	t.Setenv("PATH", "")
	_, err := Load(context.Background(), NmemOptions{MCPURL: failing.URL, TimeoutSec: 2})
	if err == nil {
		t.Fatal("Load must report both failures")
	}
	if !strings.Contains(err.Error(), "nowledge mem mcp") || !strings.Contains(err.Error(), "nmem cli") {
		t.Fatalf("error must name both paths: %v", err)
	}
}

// The newest messages are where the friction is, and paging a 2600-message thread from
// zero costs 26 round trips to find it. The window must start at the tail.
func TestLoadMCPReadsTheNewestWindowNotTheOldest(t *testing.T) {
	var offsets []int
	const total = 2600
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-1")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n"))
			return
		}
		if body.Method != "tools/call" {
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n"))
			return
		}
		name, _ := body.Params["name"].(string)
		args, _ := body.Params["arguments"].(map[string]any)
		var payload any
		switch name {
		case "thread_search":
			payload = map[string]any{"status": "success", "total_found": 1, "threads": []any{
				map[string]any{
					"thread_id": "long-1", "title": "long", "source": "omp", "space_id": "default",
					"message_count": total, "last_activity": time.Now().UTC().Format(time.RFC3339),
				},
			}}
		case "thread_fetch_messages":
			offset := numberArg(args, "offset")
			limit := numberArg(args, "limit")
			offsets = append(offsets, offset)
			page := []any{}
			for index := offset; index < offset+limit && index < total; index++ {
				page = append(page, map[string]any{
					"order_index": index, "role": "assistant", "content": fmt.Sprintf("line %d", index),
				})
			}
			payload = map[string]any{
				"status": "success", "thread_id": "long-1", "source": "omp", "space_id": "default",
				"messages": page, "total_messages": total,
			}
		default:
			payload = map[string]any{"status": "success"}
		}
		inner, _ := json.Marshal(payload)
		reply, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 2,
			"result": map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": string(inner)}}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n", reply)
	}))
	defer server.Close()

	threads, err := Load(t.Context(), NmemOptions{MCPURL: server.URL, MaxMsgs: 200, PageSize: 100})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads))
	}
	if len(offsets) == 0 || offsets[0] != total-200 {
		t.Fatalf("first fetch offset = %v, want %d (the newest 200 of %d)", offsets, total-200, total)
	}
	if len(offsets) != 2 {
		t.Fatalf("offsets = %v, want exactly 2 pages for a 200-message window", offsets)
	}
	// Normalize renumbers messages densely, so the window is identified by content.
	if len(threads[0].Messages) != 200 {
		t.Fatalf("messages = %d, want the 200-message window", len(threads[0].Messages))
	}
	if got := threads[0].Messages[0].Content; got != "line 2400" {
		t.Fatalf("first message = %q, want the tail of the thread", got)
	}
}

// The real server ignores `offset` on thread_search: offset 0 and offset 50 both
// return the identical first page. Load must terminate and must not duplicate rows.
func TestLoadMCPTerminatesWhenTheServerIgnoresOffset(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method != "tools/call" {
			w.Header().Set("mcp-session-id", "sess-1")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n"))
			return
		}
		name, _ := body.Params["name"].(string)
		payload := map[string]any{"status": "success"}
		if name == "thread_search" {
			// Every offset answers with the same full page, exactly like 0.10.123.
			rows := []any{}
			for i := 0; i < 50; i++ {
				rows = append(rows, map[string]any{
					"thread_id": fmt.Sprintf("t-%02d", i), "source": "omp", "space_id": "default",
					"message_count": 10, "last_activity": time.Now().UTC().Format(time.RFC3339),
				})
			}
			payload = map[string]any{"status": "success", "threads": rows, "total_found": 50}
		}
		inner, _ := json.Marshal(payload)
		reply, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 2,
			"result": map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": string(inner)}}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n", reply)
	}))
	defer server.Close()

	done := make(chan struct{})
	var threads []Thread
	var err error
	go func() {
		threads, err = Load(t.Context(), NmemOptions{MCPURL: server.URL, Limit: 3, PageSize: 50})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Load did not terminate when the server ignored offset")
	}
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(threads) != 3 {
		t.Fatalf("threads = %d, want the 3-thread limit with no duplicates", len(threads))
	}
}
