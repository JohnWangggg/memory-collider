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
