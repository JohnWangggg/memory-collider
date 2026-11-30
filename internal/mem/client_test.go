package mem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeMCP answers initialize and tools/call over the Streamable HTTP transport and
// records what it was asked, so the test can assert on the actual payload.
func fakeMCP(t *testing.T, toolError string) (*httptest.Server, *[]map[string]any) {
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
		if r.Header.Get("X-Space-Id") != "default" {
			t.Errorf("space header missing: %q", r.Header.Get("X-Space-Id"))
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-1")
			reply := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`
			_, _ = w.Write([]byte("data: \nid: 0\n\ns: " + reply + "\n"))
			return
		}
		if r.Header.Get("mcp-session-id") != "sess-1" {
			t.Errorf("tools/call must reuse the session, got %q", r.Header.Get("mcp-session-id"))
		}
		*calls = append(*calls, body.Params)
		if toolError != "" {
			reply := `{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"` + toolError + `"}]}}`
			_, _ = w.Write([]byte("data: " + reply + "\n"))
			return
		}
		reply := `{"jsonrpc":"2.0","id":2,"result":{"isError":false,"content":[{"type":"text","text":"{\"ok\":true}"}]}}`
		_, _ = w.Write([]byte("data: " + reply + "\n"))
	}))
	t.Cleanup(server.Close)
	return server, calls
}

func TestPushMapsPayloadOntoMCPTools(t *testing.T) {
	server, calls := fakeMCP(t, "")
	client := New(server.URL, "Memory Collider", "default", 5)
	ctx := context.Background()

	results := []Result{
		client.Push(ctx, Payload{Action: ActionImprove, SkillName: "x", SkillID: "skill_1", What: "add a rollback step"}),
		client.Push(ctx, Payload{Action: ActionSuggest, SkillName: "x", SkillID: "skill_1", Task: "delete a column", MustInclude: "backfill"}),
		client.Push(ctx, Payload{Action: ActionCreate, SkillName: "y", Purpose: "when seeding a DB"}),
	}
	for _, result := range results {
		if !result.OK {
			t.Fatalf("push failed: %+v", result)
		}
	}
	if len(*calls) != 3 {
		t.Fatalf("expected three tool calls, got %d", len(*calls))
	}
	first := (*calls)[0]
	args, _ := first["arguments"].(map[string]any)
	if first["name"] != ToolImprove || args["skill_id"] != "skill_1" || args["what"] != "add a rollback step" {
		t.Fatalf("improve payload wrong: %+v", first)
	}
	second := (*calls)[1]
	args, _ = second["arguments"].(map[string]any)
	if second["name"] != ToolSuggest || args["must_include"] != "backfill" {
		t.Fatalf("suggest payload wrong: %+v", second)
	}
	third := (*calls)[2]
	args, _ = third["arguments"].(map[string]any)
	if third["name"] != ToolCreateSkill || args["name"] != "y" || args["purpose"] == "" {
		t.Fatalf("create payload wrong: %+v", third)
	}
	if _, present := args["memory_ids"]; present {
		t.Fatal("empty evidence lists must be omitted, not sent as null")
	}
}

func TestPushRejectsIncompletePayloadBeforeNetwork(t *testing.T) {
	server, calls := fakeMCP(t, "")
	client := New(server.URL, "Memory Collider", "default", 5)
	cases := []Payload{
		{Action: ActionImprove, SkillID: "", What: "x"},
		{Action: ActionImprove, SkillID: "skill_1"},
		{Action: ActionSuggest, SkillID: "skill_1", Task: "t"},
		{Action: ActionCreate, SkillName: "n"},
		{Action: "nonsense"},
	}
	for _, payload := range cases {
		result := client.Push(context.Background(), payload)
		if result.OK {
			t.Fatalf("incomplete payload accepted: %+v", payload)
		}
		if result.Detail == "" {
			t.Fatalf("a rejection must say why: %+v", payload)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("nothing may reach the server: %+v", *calls)
	}
}

func TestPushReportsToolErrorInsteadOfPanicking(t *testing.T) {
	server, _ := fakeMCP(t, "skill not found")
	client := New(server.URL, "Memory Collider", "default", 5)
	result := client.Push(context.Background(), Payload{Action: ActionImprove, SkillID: "skill_missing", What: "x"})
	if result.OK || !strings.Contains(result.Detail, "skill not found") {
		t.Fatalf("tool error must surface: %+v", result)
	}
}

func TestProbeFailsWhenTheEndpointIsDown(t *testing.T) {
	client := New("http://127.0.0.1:1/mcp", "Memory Collider", "default", 1)
	if err := client.Probe(context.Background()); err == nil {
		t.Fatal("a dead endpoint must be an error")
	}
}
