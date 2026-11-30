package mem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// constraintMCP answers initialize and tools/call with a per-space memory_search
// body, using the same Streamable HTTP shape as fakeMCP in client_test.go. The
// reply body is returned verbatim inside the result's text content, which is how
// Nowledge Mem nests its JSON.
func constraintMCP(t *testing.T, bodies map[string]string, calls *[]map[string]any) *httptest.Server {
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
			w.Header().Set("mcp-session-id", "sess-c")
			_, _ = w.Write([]byte("data: \nid: 0\n\ns: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\"}}\n"))
			return
		}
		if r.Header.Get("mcp-session-id") != "sess-c" {
			t.Errorf("tools/call must reuse the session, got %q", r.Header.Get("mcp-session-id"))
		}
		*calls = append(*calls, body.Params)
		args, _ := body.Params["arguments"].(map[string]any)
		space, _ := args["space_id"].(string)
		replyBody, known := bodies[space]
		if !known {
			replyBody = `{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"Unknown space: ` + space + `"}}`
			_, _ = w.Write([]byte("data: " + replyBody + "\n"))
			return
		}
		encoded, err := json.Marshal(replyBody)
		if err != nil {
			t.Errorf("encode: %v", err)
			return
		}
		envelope := `{"jsonrpc":"2.0","id":2,"result":{"isError":false,"content":[{"type":"text","text":` + string(encoded) + `}]}}`
		_, _ = w.Write([]byte("data: " + envelope + "\n"))
	}))
	t.Cleanup(server.Close)
	return server
}

// realSearchBody mirrors a live memory_search reply from Nowledge Mem 0.10.123,
// trimmed to the fields the pipeline reads.
const realSearchBody = `{
  "results": [
    {
      "id": "m-2",
      "memory_id": "m-2",
      "reference_uri": "nowledgemem://memory/m-2",
      "title": "用户要求先讲对象与动机",
      "content": "工作汇报必须先讲对象、动机与反面，再讲结论。",
      "content_preview": "工作汇报必须先讲对象…",
      "claim_status": "asserted",
      "ruling_provenance": {"status": "persisted", "classification": "supported_human_ruling", "standing_policy": false, "historical": true},
      "source_pointer": {"thread_id": "omp-9", "first_message_index": 4, "last_message_index": 9, "message_count": 6}
    },
    {
      "id": "m-1",
      "memory_id": "m-1",
      "reference_uri": "nowledgemem://memory/m-1",
      "title": "不要自动提交",
      "content": "任何提交前都要等人确认。",
      "claim_status": "asserted",
      "ruling_provenance": {"status": "persisted", "classification": "source_supported_observation", "standing_policy": true},
      "source_pointer": {"thread_id": "omp-8", "first_message_index": 1, "last_message_index": 2}
    },
    {
      "id": "m-3",
      "memory_id": "m-3",
      "title": "建议增加重试",
      "content": "模型建议为同步增加重试。",
      "claim_status": "proposed",
      "ruling_provenance": {"classification": "source_supported_observation", "standing_policy": false}
    },
    {
      "id": "m-4",
      "memory_id": "m-4",
      "reference_uri": "nowledgemem://memory/m-4",
      "title": "只有一个 ID 的观察",
      "content": "没有 ruling_provenance 字段的记忆。",
      "claim_status": "asserted"
    }
  ],
  "total": 4,
  "query": "用户偏好",
  "retrieval_mode": "strict",
  "retrieval_space_ids": ["work"]
}`

func TestLoadConstraintsParsesRealSearchShape(t *testing.T) {
	calls := &[]map[string]any{}
	server := constraintMCP(t, map[string]string{"work": realSearchBody}, calls)
	client := New(server.URL, "Memory Collider", "work", 5)

	got, warnings, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"work"}, Days: 30})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("no warnings expected: %v", warnings)
	}
	if len(got) != 3 {
		t.Fatalf("proposed memory must be dropped: got %d rows %+v", len(got), got)
	}
	byID := map[string]Constraint{}
	for _, c := range got {
		byID[c.MemoryID] = c
	}
	ruling, ok := byID["m-2"]
	if !ok {
		t.Fatalf("human ruling missing: %+v", got)
	}
	if !ruling.Hard() {
		t.Fatalf("a supported human ruling must be hard: %+v", ruling)
	}
	if ruling.SpaceID != "work" || ruling.Classification != ClassificationSupportedHumanRuling {
		t.Fatalf("classification/space wrong: %+v", ruling)
	}
	if ruling.SourcePointer != "nowledgemem://thread/omp-9#4-9" {
		t.Fatalf("source pointer must cite the message range: %q", ruling.SourcePointer)
	}
	standing, ok := byID["m-1"]
	if !ok || !standing.Hard() || !standing.StandingPolicy {
		t.Fatalf("standing policy must be hard: %+v", standing)
	}
	plain, ok := byID["m-4"]
	if !ok {
		t.Fatalf("a row without ruling_provenance must still load: %+v", got)
	}
	if plain.StandingPolicy || plain.Hard() {
		t.Fatalf("a missing standing_policy is false, not unknown: %+v", plain)
	}
	if plain.SourcePointer != "nowledgemem://memory/m-4" {
		t.Fatalf("no thread means the memory reference is the citation: %q", plain.SourcePointer)
	}

	if len(*calls) != 1 {
		t.Fatalf("expected one memory_search, got %d", len(*calls))
	}
	args, _ := (*calls)[0]["arguments"].(map[string]any)
	if (*calls)[0]["name"] != ToolMemorySearch {
		t.Fatalf("wrong tool: %+v", (*calls)[0])
	}
	if args["unit_type"] != "procedure,decision,learning" || args["limit"] != float64(constraintLimit) || args["space_id"] != "work" {
		t.Fatalf("search args wrong: %+v", args)
	}
	if query, _ := args["query"].(string); strings.TrimSpace(query) == "" {
		t.Fatal("the server returns nothing without a query, so one must be sent")
	}
	if _, ok := args["recorded_date_from"].(string); !ok {
		t.Fatalf("Days must become recorded_date_from: %+v", args)
	}
}

func TestLoadConstraintsKeepsProposedOnlyOnRequest(t *testing.T) {
	calls := &[]map[string]any{}
	server := constraintMCP(t, map[string]string{"work": realSearchBody}, calls)
	client := New(server.URL, "Memory Collider", "work", 5)

	got, _, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"work"}, IncludeProposed: true})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("IncludeProposed must keep the draft: got %d %+v", len(got), got)
	}
	for _, c := range got {
		if c.MemoryID == "m-3" && c.Hard() {
			t.Fatalf("an unadopted proposal is never hard: %+v", c)
		}
	}
	if _, ok := (*calls)[0]["arguments"].(map[string]any)["recorded_date_from"]; ok {
		t.Fatal("Days unset must not send a recorded_date_from bound")
	}
}

func TestConstraintHardTruthTable(t *testing.T) {
	cases := []struct {
		name string
		in   Constraint
		want bool
	}{
		{"standing policy", Constraint{StandingPolicy: true}, true},
		{"supported human ruling", Constraint{Classification: ClassificationSupportedHumanRuling}, true},
		{"standing policy without classification", Constraint{StandingPolicy: true, Classification: "one_off_instruction"}, true},
		{"model observation", Constraint{Classification: "source_supported_observation"}, false},
		{"neither", Constraint{}, false},
	}
	for _, tc := range cases {
		if got := tc.in.Hard(); got != tc.want {
			t.Fatalf("%s: Hard() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestLoadConstraintsSurvivesOneFailingSpace(t *testing.T) {
	calls := &[]map[string]any{}
	body := `{"results":[{"id":"ok-1","memory_id":"ok-1","title":"t","claim_status":"asserted","ruling_provenance":{"standing_policy":true}}]}`
	server := constraintMCP(t, map[string]string{"good": body}, calls)
	client := New(server.URL, "Memory Collider", "good", 5)

	got, warnings, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"gone", "good"}})
	if err != nil {
		t.Fatalf("a dead space must not fail the load: %v", err)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "space gone: ") || !strings.Contains(warnings[0], "Unknown space") {
		t.Fatalf("the failing space must be named: %v", warnings)
	}
	if len(got) != 1 || got[0].MemoryID != "ok-1" || got[0].SpaceID != "good" {
		t.Fatalf("the healthy space must survive: %+v", got)
	}
}

func TestLoadConstraintsOrdersDeterministically(t *testing.T) {
	calls := &[]map[string]any{}
	bodies := map[string]string{
		"a": `{"results":[{"id":"z","memory_id":"z","claim_status":"asserted"},{"id":"b","memory_id":"b","claim_status":"asserted"}]}`,
		"b": `{"results":[{"id":"a","memory_id":"a","claim_status":"asserted"}]}`,
	}
	server := constraintMCP(t, bodies, calls)
	client := New(server.URL, "Memory Collider", "a", 5)

	first, _, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"b", "a"}})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	second, _, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"a", "b"}})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"a\x00b", "a\x00z", "b\x00a"}
	if len(first) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(first), len(want), first)
	}
	for i, c := range first {
		if c.SpaceID+"\x00"+c.MemoryID != want[i] {
			t.Fatalf("row %d out of order: %+v (want %s)", i, c, want[i])
		}
		if second[i].MemoryID != c.MemoryID || second[i].SpaceID != c.SpaceID {
			t.Fatalf("result order must not depend on request order: %+v vs %+v", first, second)
		}
	}
}

func TestLoadConstraintsMissingMemoriesKeyIsAnError(t *testing.T) {
	calls := &[]map[string]any{}
	server := constraintMCP(t, map[string]string{"work": `{"total":0}`}, calls)
	client := New(server.URL, "Memory Collider", "work", 5)

	got, warnings, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"work"}})
	if err != nil {
		t.Fatalf("the per-space failure must be reported, not fatal: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a schema change must not yield rows: %+v", got)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "space work:") {
		t.Fatalf("the warning must name the space: %v", warnings)
	}
	if !strings.Contains(warnings[0], "neither memories nor results") {
		t.Fatalf("the warning must say what was missing: %v", warnings)
	}
}

func TestLoadConstraintsAcceptsNullResultList(t *testing.T) {
	calls := &[]map[string]any{}
	server := constraintMCP(t, map[string]string{"work": `{"results":null,"total":0}`}, calls)
	client := New(server.URL, "Memory Collider", "work", 5)

	got, warnings, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"work"}})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("an empty space is not a failure: %v %v", err, warnings)
	}
	if len(got) != 0 {
		t.Fatalf("null results must yield no constraints: %+v", got)
	}
}

func TestLoadConstraintsAcceptsCLIMemoriesEnvelope(t *testing.T) {
	calls := &[]map[string]any{}
	body := `{"memories":[{"id":"c-1","title":"CLI 形状","content":"内容","unit_type":"preference","claim_status":"asserted","ruling_provenance":{"classification":"supported_human_ruling"}}],"total":1,"query":"q","search_mode":"fast_bm25_vector"}`
	server := constraintMCP(t, map[string]string{"work": body}, calls)
	client := New(server.URL, "Memory Collider", "work", 5)

	got, warnings, err := LoadConstraints(context.Background(), client, ConstraintOptions{Spaces: []string{"work"}})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("load: %v %v", err, warnings)
	}
	if len(got) != 1 || got[0].MemoryID != "c-1" || got[0].UnitType != "preference" || !got[0].Hard() {
		t.Fatalf("the nmem envelope must parse too: %+v", got)
	}
}

func TestLoadConstraintsRejectsMissingSetup(t *testing.T) {
	dead, warnings, err := LoadConstraints(context.Background(), New("http://127.0.0.1:1/mcp", "Memory Collider", "", 1), ConstraintOptions{Spaces: []string{"x"}})
	if err != nil {
		t.Fatalf("an unreachable client is a per-space warning: %v", err)
	}
	if len(dead) != 0 || len(warnings) != 1 || !strings.HasPrefix(warnings[0], "space x: ") {
		t.Fatalf("the dead space must be reported: %+v %v", dead, warnings)
	}
	if _, _, err := LoadConstraints(context.Background(), nil, ConstraintOptions{Spaces: []string{"x"}}); err == nil {
		t.Fatal("a nil client is a caller bug")
	}
	if _, _, err := LoadConstraints(context.Background(), New("http://127.0.0.1:1/mcp", "Memory Collider", "", 1), ConstraintOptions{}); err == nil {
		t.Fatal("no spaces is a caller bug")
	}
}
