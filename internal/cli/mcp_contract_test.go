package cli

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// The tools a client sees and the tools the server can run are two separate
// lists: mcpTools() advertises the schema, callTool() dispatches. A name added to
// one and not the other ships a tool that answers "unknown tool" the first time
// an agent uses it, and nothing in the build complains.
func TestMCPAdvertisedToolsAreExactlyTheDispatchedOnes(t *testing.T) {
	advertised := map[string]bool{}
	for _, tool := range mcpTools() {
		name, _ := tool["name"].(string)
		if name == "" {
			t.Fatalf("a tool was advertised without a name: %+v", tool)
		}
		if advertised[name] {
			t.Fatalf("tool %q is advertised twice", name)
		}
		advertised[name] = true
	}
	dispatched := dispatchedToolNames(t)
	for name := range advertised {
		if !dispatched[name] {
			t.Errorf("tool %q is advertised but callTool does not dispatch it", name)
		}
	}
	for name := range dispatched {
		if !advertised[name] {
			t.Errorf("callTool dispatches %q but mcpTools never advertises it", name)
		}
	}
}

// dispatchedToolNames reads the case labels of callTool's switch. Reflection
// cannot see them, and a third hand-written list would be the same rot this test
// exists to prevent.
func dispatchedToolNames(t *testing.T) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "mcp.go", nil, 0)
	if err != nil {
		t.Fatalf("parse mcp.go: %v", err)
	}
	names := map[string]bool{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "callTool" || fn.Recv == nil {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			statement, ok := node.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			tag, ok := statement.Tag.(*ast.Ident)
			if !ok || tag.Name != "name" {
				return true
			}
			for _, clause := range statement.Body.List {
				labels, ok := clause.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, label := range labels.List {
					if literal, ok := label.(*ast.BasicLit); ok && literal.Kind == token.STRING {
						names[strings.Trim(literal.Value, `"`)] = true
					}
				}
			}
			return false
		})
	}
	if len(names) == 0 {
		t.Fatal("no dispatched tools found: the parser lost callTool's switch")
	}
	return names
}

// The stdio surface is what an agent sees before it trusts anything else: the
// handshake, the schemas, and the two protocol rules a client depends on — an
// unknown method is an error, and a notification gets no reply.
func TestMCPStdioSurfaceKeepsItsProtocolPromises(t *testing.T) {
	home := setupHome(t)
	responses, lines := mcpSession(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"unknown/method","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	)
	if lines != 4 {
		t.Fatalf("a notification must get no reply: got %d responses for 5 requests", lines)
	}

	init, ok := responses[1]["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize returned no result: %+v", responses[1])
	}
	if init["protocolVersion"] == "" {
		t.Fatalf("initialize must name a protocol version: %+v", init)
	}
	if caps, ok := init["capabilities"].(map[string]any); !ok || caps["tools"] == nil {
		t.Fatalf("initialize must advertise the tools capability: %+v", init)
	}

	list, ok := responses[2]["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list returned no result: %+v", responses[2])
	}
	tools, _ := list["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("tools/list returned no tools")
	}
	for _, entry := range tools {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		if description, _ := tool["description"].(string); strings.TrimSpace(description) == "" {
			t.Fatalf("tool %q has no description: an agent picks by it", name)
		}
		schema, ok := tool["inputSchema"].(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Fatalf("tool %q needs an object inputSchema: %+v", name, tool["inputSchema"])
		}
		if schema["additionalProperties"] != false {
			t.Fatalf("tool %q must reject unknown arguments: %+v", name, schema)
		}
	}

	if code, _ := responses[3]["error"].(map[string]any)["code"].(float64); code != -32601 {
		t.Fatalf("an unknown method must be -32601, got %+v", responses[3])
	}

	call, ok := responses[5]["result"].(map[string]any)
	if !ok || call["isError"] != true {
		t.Fatalf("an unknown tool must answer with an error result: %+v", responses[5])
	}
}

// mcpSession drives the server the way a client does: newline-delimited requests
// in, one response per request out.
func mcpSession(t *testing.T, home string, requests ...string) (map[float64]map[string]any, int) {
	t.Helper()
	var out bytes.Buffer
	server := &mcpServer{home: home, in: strings.NewReader(strings.Join(requests, "\n") + "\n"), out: &out}
	if err := server.serve(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	responses := map[float64]map[string]any{}
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines++
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("response is not JSON: %q", line)
		}
		id, _ := doc["id"].(float64)
		responses[id] = doc
	}
	return responses, lines
}

// The lifecycle says the server answers with a version it supports and the client
// decides whether to continue. A fixed answer (it used to be 2024-11-05) makes a
// client that requires a newer revision hang up before the first tool call, even
// though every tool it would use is implemented here.
func TestMCPNegotiatesTheProtocolVersion(t *testing.T) {
	home := setupHome(t)
	responses, _ := mcpSession(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize"}`,
	)
	version := func(id float64) string {
		result, _ := responses[id]["result"].(map[string]any)
		value, _ := result["protocolVersion"].(string)
		return value
	}
	if got := version(1); got != "2025-06-18" {
		t.Fatalf("a supported revision must be echoed, got %q", got)
	}
	if got := version(2); got != "2024-11-05" {
		t.Fatalf("the oldest supported revision must still be echoed, got %q", got)
	}
	if got := version(3); got != mcpProtocolVersions[0] {
		t.Fatalf("an unknown future revision must fall back to the newest supported (%s), got %q", mcpProtocolVersions[0], got)
	}
	if got := version(4); got != mcpProtocolVersions[0] {
		t.Fatalf("an initialize with no params must still answer (%s), got %q", mcpProtocolVersions[0], got)
	}
	// Every advertised revision must be one this server really answers with, or the
	// list becomes a second source of truth that drifts.
	for _, supported := range mcpProtocolVersions {
		if got := negotiateProtocolVersion(supported); got != supported {
			t.Fatalf("advertised %q but negotiation answered %q", supported, got)
		}
	}
}

// An agent that just wrote a rule cannot ask whether the install is healthy: it
// would have to shell out, which is the round trip the MCP endpoint exists to
// avoid. The tool returns the same collection `collider doctor` prints, so the
// diagnosis an agent reads is the one a human reads.
func TestMCPInstallHealthMatchesDoctor(t *testing.T) {
	home := setupHome(t)

	doctorOut, _, err := runCLI(t, "doctor", "--json")
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	var doctor struct {
		Checks  []doctorCheck `json:"checks"`
		Summary doctorSummary `json:"summary"`
	}
	if err := json.Unmarshal([]byte(doctorOut), &doctor); err != nil {
		t.Fatalf("doctor json: %v", err)
	}

	responses, _ := mcpSession(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"install_health","arguments":{}}}`,
	)
	result, ok := responses[1]["result"].(map[string]any)
	if !ok || result["isError"] == true {
		t.Fatalf("install_health failed: %+v", responses[1])
	}
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("install_health returned no content: %+v", result)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	var health struct {
		Home    string        `json:"home"`
		Checks  []doctorCheck `json:"checks"`
		Summary doctorSummary `json:"summary"`
	}
	if err := json.Unmarshal([]byte(text), &health); err != nil {
		t.Fatalf("install_health payload is not the doctor document: %v\n%s", err, text)
	}
	if health.Home != home {
		t.Fatalf("tool must report the home it checked: %q vs %q", health.Home, home)
	}
	if len(health.Checks) != len(doctor.Checks) {
		t.Fatalf("the tool and doctor disagree on the check count: %d vs %d", len(health.Checks), len(doctor.Checks))
	}
	if health.Summary != doctor.Summary {
		t.Fatalf("the tool and doctor disagree on the summary: %+v vs %+v", health.Summary, doctor.Summary)
	}
}

// install_health must be advertised as read-only: an agent deciding whether it may
// call something reads the annotation, and a diagnosis never writes.
func TestMCPInstallHealthIsAdvertisedReadOnly(t *testing.T) {
	for _, tool := range mcpTools() {
		if tool["name"] != "install_health" {
			continue
		}
		annotations, _ := tool["annotations"].(map[string]any)
		if annotations["readOnlyHint"] != true {
			t.Fatalf("install_health must be readOnlyHint: true, got %+v", annotations)
		}
		return
	}
	t.Fatal("install_health is not advertised")
}

// The specification's modern era has no handshake: every request declares its revision
// in _meta, and a server that cannot speak it MUST answer -32022 with the list it does
// support. Answering anyway — in an older revision — is the silent downgrade the spec
// forbids: the client believes it is talking 2026-07-28 while the server behaves as
// 2025-06-18.
func TestMCPModernRequestsDeclareTheirVersion(t *testing.T) {
	home := setupHome(t)

	// A modern client needs no initialize: tools/list carries its own version.
	responses, _ := mcpSession(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1999-01-01"}}}`,
	)
	if result, ok := responses[1]["result"].(map[string]any); !ok || result["tools"] == nil {
		t.Fatalf("a supported modern version must be served without a handshake: %+v", responses[1])
	}

	failure, ok := responses[2]["error"].(map[string]any)
	if !ok {
		t.Fatalf("an unsupported modern version must be refused: %+v", responses[2])
	}
	if code, _ := failure["code"].(float64); code != -32022 {
		t.Fatalf("code = %v, want -32022", failure["code"])
	}
	data, _ := failure["data"].(map[string]any)
	if data["requested"] != "1999-01-01" {
		t.Fatalf("the refusal must echo the requested version: %+v", data)
	}
	supported, _ := data["supported"].([]any)
	found := false
	for _, entry := range supported {
		if entry == "2026-07-28" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the refusal must list the modern revision it does speak: %+v", data)
	}
}

// A legacy client has no _meta and must keep working exactly as before: that is what
// "dual-era" means, and the older tests would catch a regression here.
func TestMCPLegacyClientsStillUseTheHandshake(t *testing.T) {
	home := setupHome(t)
	responses, _ := mcpSession(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	init, _ := responses[1]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" {
		t.Fatalf("a legacy initialize must still be echoed: %+v", init)
	}
	if result, ok := responses[2]["result"].(map[string]any); !ok || result["tools"] == nil {
		t.Fatalf("a legacy tools/list must still work: %+v", responses[2])
	}
}
