package mem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/redact"
)

type recordedToolCall struct {
	Tool    string
	SpaceID string
	Args    map[string]any
}

// graphTestServer mocks an MCP server that records X-Space-Id headers and tool arguments,
// and lets a test return either JSON payloads or MCP isError replies per tool.
func graphTestServer(t *testing.T, responses map[string]string, toolErrors map[string]string) (*httptest.Server, *[]recordedToolCall, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var calls []recordedToolCall
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "initialize" {
			w.Header().Set("mcp-session-id", "graph-sess-"+r.Header.Get("X-Space-Id"))
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
			return
		}
		mu.Lock()
		calls = append(calls, recordedToolCall{
			Tool:    req.Params.Name,
			SpaceID: r.Header.Get("X-Space-Id"),
			Args:    req.Params.Arguments,
		})
		mu.Unlock()

		if errMsg, bad := toolErrors[req.Params.Name]; bad {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"result": map[string]any{
					"isError": true,
					"content": []map[string]string{{"text": errMsg}},
				},
			})
			return
		}
		body, ok := responses[req.Params.Name]
		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"result": map[string]any{
					"isError": true,
					"content": []map[string]string{{"text": "unknown tool: " + req.Params.Name}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"result":  map[string]any{"content": []map[string]string{{"text": body}}},
		})
	}))
	t.Cleanup(server.Close)
	return server, &calls, &mu
}

func TestGraphCallsParseRealWireShapesAndClampBounds(t *testing.T) {
	server, calls, mu := graphTestServer(t, map[string]string{
		ToolListCommunities: `{"total":2,"communities":[
			{"id":"comm-1","name":"alpha-router","summary":"File-layer reconciliation with rollback.","member_count":42,"key_members":["reconcile","rollback"]},
			{"id":2,"name":"beta-validator","summary":"Deterministic structural checks.","member_count":19}
		]}`,
		ToolListCrystals: `{"total":1,"crystals":[{
			"id":"crystal_01",
			"title":"Idempotent file-layer boundaries",
			"content_preview":"Modify owned files only and keep every write reversible.",
			"unit_type":"procedure",
			"importance":0.85,
			"source_count":2,
			"created_at":"2026-12-04T01:15:12Z",
			"space_id":"work",
			"archived":false,
			"sources":[
				{"id":"mem-src-1","title":"alpha rollback invariant","weight":0.5,"ruling_provenance":{"classification":"supported_human_ruling","standing_policy":true}},
				{"id":"mem-src-2","title":"beta atomic write test","weight":0.5,"ruling_provenance":{"classification":"source_supported_observation","standing_policy":false}}
			]
		}]}`,
		ToolFindBridgeNodes: `{"count":1,"bridges":[
			{"id":"ent-1","name":"atomic-rollback","community_id":11,"communities_bridged":3,"bridge_strength":0.9}
		]}`,
		ToolQueryByLabels: `{"count":1,"nodes":[
			{"id":"mem-dec-1","label":"Always verify live replay","type":"memory","importance":0.8,"matched_label":"decision"}
		]}`,
		ToolExploreGraph: `{"nodes":[
			{"id":"mem-src-1","label":"alpha rollback invariant","type":"memory","importance":0.8,"community_id":null,"content":"Rollback every partial write."},
			{"id":"ent-1","label":"atomic-rollback","type":"entity","community":"11","community_id":11}
		],"edges":[
			{"id":"e1","source":"mem-src-1","target":"ent-1","type":"MENTIONS","edge_type":"MENTIONS","label":null,"metadata":{"content_relation":"enriches","confidence":0.92}}
		]}`,
		ToolMemoryEvolvesChain: `{"memory_id":"mem-src-1","chain_length":2,"position":1,"chain":[
			{"id":"mem-src-0","title":"initial rollback sketch","content_preview":"Draft rollback plan","relation_to_next":"enriches","relation_from_prev":null,"confidence":0.7,"is_latest":false,"unit_type":"decision","claim_status":"asserted"},
			{"id":"mem-src-1","title":"alpha rollback invariant","content_preview":"Transactional rollback verified","relation_to_next":null,"relation_from_prev":"enriches","confidence":0.9,"is_latest":true,"unit_type":"procedure","claim_status":"asserted"}
		]}`,
	}, nil)

	client := New(server.URL, "Memory Collider", "default", 5)
	ctx := context.Background()

	communities, err := ListCommunities(ctx, client, "work", 999)
	if err != nil {
		t.Fatalf("ListCommunities: %v", err)
	}
	if len(communities) != 2 || communities[0].ID != "comm-1" || communities[1].ID != "2" || len(communities[0].KeyMembers) != 2 {
		t.Fatalf("unexpected communities: %+v", communities)
	}

	crystals, err := ListCrystals(ctx, client, "work", 10)
	if err != nil {
		t.Fatalf("ListCrystals: %v", err)
	}
	if len(crystals) != 1 || !strings.Contains(crystals[0].Body, "reversible") || len(crystals[0].Sources) != 2 {
		t.Fatalf("crystal body or provenance lost: %+v", crystals)
	}
	if crystals[0].Sources[0].ID != "mem-src-1" || !crystals[0].Sources[0].StandingPolicy {
		t.Fatalf("crystal provenance metadata lost: %+v", crystals[0].Sources[0])
	}

	bridges, err := FindBridgeNodes(ctx, client, "work", []int{1, 2}, 99)
	if err != nil {
		t.Fatalf("FindBridgeNodes: %v", err)
	}
	if len(bridges) != 1 || bridges[0].CommunityID != "11" || bridges[0].CommunitiesBridged != 3 {
		t.Fatalf("unexpected bridges: %+v", bridges)
	}

	labeled, err := QueryByLabels(ctx, client, "work", []string{"decision"}, "memory", 99)
	if err != nil {
		t.Fatalf("QueryByLabels: %v", err)
	}
	if len(labeled) != 1 || labeled[0].ID != "mem-dec-1" || labeled[0].MatchedLabel != "decision" {
		t.Fatalf("unexpected labeled nodes: %+v", labeled)
	}

	hood, err := ExploreGraph(ctx, client, "work", []string{"mem-src-1"}, 99, 99)
	if err != nil {
		t.Fatalf("ExploreGraph: %v", err)
	}
	if len(hood.Nodes) != 2 || len(hood.Edges) != 1 || hood.Edges[0].ContentRelation != "enriches" {
		t.Fatalf("unexpected neighborhood: %+v", hood)
	}

	chain, err := MemoryEvolvesChain(ctx, client, "work", "mem-src-1", 999)
	if err != nil {
		t.Fatalf("MemoryEvolvesChain: %v", err)
	}
	if chain.ChainLength != 2 || chain.Position != 1 || len(chain.Chain) != 2 || !chain.Chain[1].IsLatest {
		t.Fatalf("unexpected evolves chain: %+v", chain)
	}

	// Verify space isolation header and bounded parameter clamping on every call.
	mu.Lock()
	defer mu.Unlock()
	if len(*calls) != 6 {
		t.Fatalf("expected 6 calls, got %d", len(*calls))
	}
	for _, call := range *calls {
		if call.SpaceID != "work" {
			t.Fatalf("call %s leaked space header %q instead of work", call.Tool, call.SpaceID)
		}
		if call.Tool == ToolExploreGraph {
			if depth, _ := call.Args["depth"].(float64); depth != float64(maxExploreDepth) {
				t.Fatalf("explore_graph depth was not clamped: %v", call.Args["depth"])
			}
			if limit, _ := call.Args["limit"].(float64); limit != float64(maxExploreLimit) {
				t.Fatalf("explore_graph limit was not clamped: %v", call.Args["limit"])
			}
		}
		if call.Tool == ToolMemoryEvolvesChain {
			if maxDepth, _ := call.Args["max_depth"].(float64); maxDepth != float64(maxEvolvesDepth) {
				t.Fatalf("memory_evolves_chain max_depth was not clamped: %v", call.Args["max_depth"])
			}
		}
	}
}

func TestGraphCallsRejectMalformedPayloadsAndMissingRequiredArgs(t *testing.T) {
	server, _, _ := graphTestServer(t, map[string]string{
		ToolListCommunities:    `{not-json`,
		ToolFindBridgeNodes:    `{not-json`,
		ToolQueryByLabels:      `{not-json`,
		ToolExploreGraph:       `{not-json`,
		ToolMemoryEvolvesChain: `{not-json`,
	}, nil)
	client := New(server.URL, "Memory Collider", "work", 5)
	ctx := context.Background()

	if _, err := ListCommunities(ctx, client, "work", 5); err == nil {
		t.Fatal("expected error for malformed list_communities payload")
	}
	if _, err := FindBridgeNodes(ctx, client, "work", nil, 5); err == nil {
		t.Fatal("expected error for malformed find_bridge_nodes payload")
	}
	if _, err := QueryByLabels(ctx, client, "work", nil, "", 5); err == nil {
		t.Fatal("expected error when labels is empty")
	}
	if _, err := QueryByLabels(ctx, client, "work", []string{"decision"}, "", 5); err == nil {
		t.Fatal("expected error for malformed query_by_labels payload")
	}
	if _, err := ExploreGraph(ctx, client, "work", nil, 1, 5); err == nil {
		t.Fatal("expected error when memoryIDs is empty")
	}
	if _, err := ExploreGraph(ctx, client, "work", []string{"m1"}, 1, 5); err == nil {
		t.Fatal("expected error for malformed explore_graph payload")
	}
	if _, err := MemoryEvolvesChain(ctx, client, "work", "", 5); err == nil {
		t.Fatal("expected error when memoryID is empty")
	}
	if _, err := MemoryEvolvesChain(ctx, client, "work", "m1", 5); err == nil {
		t.Fatal("expected error for malformed memory_evolves_chain payload")
	}
}

func TestReadGraphSnapshotDegradesExplicitlyOnOlderServer(t *testing.T) {
	server, _, _ := graphTestServer(t, map[string]string{
		ToolListCrystals: `{"total":2,"crystals":[
			{"id":"c1","title":"Keep writes reversible","content_preview":"Always stage before swap.","archived":false},
			{"id":"c2","title":"Old rule","content_preview":"Retired","archived":true}
		]}`,
	}, map[string]string{
		ToolListCommunities: "unknown tool: list_communities",
		ToolFindBridgeNodes: "method not found: find_bridge_nodes",
	})

	snap := ReadGraphSnapshot(context.Background(), New(server.URL, "Memory Collider", "work", 5), GraphSnapshotOptions{
		SpaceID: "work",
	})
	if !snap.Degraded {
		t.Fatal("older server missing graph tools must mark snapshot as Degraded")
	}
	if len(snap.UnsupportedTools) != 2 || snap.UnsupportedTools[0] != ToolListCommunities || snap.UnsupportedTools[1] != ToolFindBridgeNodes {
		t.Fatalf("unexpected UnsupportedTools: %+v", snap.UnsupportedTools)
	}
	if len(snap.Warnings) != 2 {
		t.Fatalf("expected 2 explicit warnings, got %+v", snap.Warnings)
	}
	if len(snap.Crystals) != 1 || snap.Crystals[0].ID != "c1" || !strings.Contains(snap.Crystals[0].Body, "stage before swap") {
		t.Fatalf("working crystal call must survive sibling tool absence: %+v", snap.Crystals)
	}
}

func TestReadGraphSnapshotCapturesMultiCommunityFixtureWithProvenance(t *testing.T) {
	server, _, _ := graphTestServer(t, map[string]string{
		ToolListCommunities: `{"total":3,"communities":[
			{"id":"c-alpha","name":"alpha-router","summary":"File-layer reconciliation and atomic rollback.","member_count":64},
			{"id":"c-beta","name":"beta-validator","summary":"Deterministic rule-pack structural validation.","member_count":48},
			{"id":"c-gamma","name":"gamma-pipeline","summary":"Reproducible end-to-end replay benchmarks.","member_count":35}
		]}`,
		ToolListCrystals: `{"total":2,"crystals":[
			{"id":"cr-1","title":"Encode recurring lessons in structure","content_preview":"Promote repeated prose violations into numbered checks.","unit_type":"procedure","importance":0.9,"source_count":2,"space_id":"eng","sources":[
				{"id":"prov-a1","title":"alpha gate","weight":0.5},
				{"id":"prov-b1","title":"beta validator code","weight":0.5}
			]},
			{"id":"cr-2","title":"Require denominators on metrics","content_preview":"Never report a hit count without total denominator.","unit_type":"learning","importance":0.85,"source_count":2,"space_id":"eng","sources":[
				{"id":"prov-b2","title":"beta eval report","weight":0.5},
				{"id":"prov-g1","title":"gamma replay harness","weight":0.5}
			]}
		]}`,
		ToolFindBridgeNodes: `{"count":2,"bridges":[
			{"id":"br-1","name":"rollback-manifest","community_id":"c-alpha","communities_bridged":3,"bridge_strength":0.88},
			{"id":"br-2","name":"golden-fixture","community_id":"c-gamma","communities_bridged":2,"bridge_strength":0.74}
		]}`,
		ToolQueryByLabels: `{"count":1,"nodes":[
			{"id":"prov-a1","label":"alpha gate","type":"memory","importance":0.8,"matched_label":"invariant"}
		]}`,
	}, nil)

	snap := ReadGraphSnapshot(context.Background(), New(server.URL, "Memory Collider", "eng", 5), GraphSnapshotOptions{
		SpaceID: "eng",
		Labels:  []string{"invariant"},
	})
	if snap.Degraded || len(snap.Warnings) != 0 {
		t.Fatalf("healthy multi-community snapshot must not be degraded: warnings=%+v", snap.Warnings)
	}
	if len(snap.Communities) != 3 || len(snap.Crystals) != 2 || len(snap.Bridges) != 2 || len(snap.LabeledNodes) != 1 {
		t.Fatalf("multi-community counts mismatch: %+v", snap)
	}
	if snap.Crystals[0].Sources[0].ID != "prov-a1" || snap.Crystals[0].Sources[1].ID != "prov-b1" {
		t.Fatalf("exact provenance IDs lost: %+v", snap.Crystals[0].Sources)
	}
}

func TestSendableGraphSnapshotAndRedactGraphSnapshot(t *testing.T) {
	snap := GraphSnapshot{
		SpaceID: "private-vault",
		Communities: []Community{{
			ID:         "c1",
			Name:       "AcmeInternal core",
			Summary:    "Uses key sk-proj-1234567890abcdefghijklmnop for AcmeInternal sync.",
			KeyMembers: []string{"AcmeInternal"},
		}},
		Crystals: []Crystal{{
			ID:    "cr1",
			Title: "AcmeInternal boundary",
			Body:  "Never expose sk-proj-1234567890abcdefghijklmnop in logs.",
			Sources: []CrystalSource{{
				ID:    "s1",
				Title: "AcmeInternal audit",
			}},
		}},
		Bridges:      []BridgeNode{{ID: "b1", Name: "AcmeInternal-bridge", CommunitiesBridged: 2}},
		LabeledNodes: []LabeledNode{{ID: "l1", Label: "AcmeInternal decision", Type: "memory"}},
	}

	// Fail-closed for configured privacy space on remote calls.
	blocked, ok := SendableGraphSnapshot(snap, []string{"private-vault"}, true)
	if ok {
		t.Fatal("privacy space graph snapshot must be withheld from remote gateways")
	}
	if len(blocked.Communities) != 0 || len(blocked.Crystals) != 0 || len(blocked.Bridges) != 0 || len(blocked.LabeledNodes) != 0 {
		t.Fatalf("withheld snapshot leaked payload: %+v", blocked)
	}

	// Allowed for local gateways or non-privacy spaces.
	localAllowed, ok := SendableGraphSnapshot(snap, []string{"private-vault"}, false)
	if !ok || len(localAllowed.Communities) != 1 {
		t.Fatalf("local gateway should keep full snapshot: ok=%v snap=%+v", ok, localAllowed)
	}
	remoteAllowed, ok := SendableGraphSnapshot(snap, []string{"other-space"}, true)
	if !ok || len(remoteAllowed.Crystals) != 1 {
		t.Fatalf("non-privacy space should pass remote gate: ok=%v snap=%+v", ok, remoteAllowed)
	}

	// L1 + L2 redaction across every free-text field.
	engine, err := redact.New(redact.Options{
		CustomTerms: map[string]string{"AcmeInternal": "[PROJECT_A]"},
	})
	if err != nil {
		t.Fatalf("redact.New: %v", err)
	}
	var stats redact.Stats
	redacted := RedactGraphSnapshot(engine, snap, &stats)
	raw, err := json.Marshal(redacted)
	if err != nil {
		t.Fatalf("marshal redacted snapshot: %v", err)
	}
	encoded := string(raw)
	if strings.Contains(encoded, "sk-proj-1234567890abcdefghijklmnop") {
		t.Fatalf("L1 secret leaked after RedactGraphSnapshot: %s", encoded)
	}
	if strings.Contains(encoded, "AcmeInternal") {
		t.Fatalf("L2 custom term leaked after RedactGraphSnapshot: %s", encoded)
	}
	if stats.Total() == 0 {
		t.Fatal("redaction stats must record L1/L2 replacements")
	}
}
