package trace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolNameOfNormalizesClaudeCodeNames(t *testing.T) {
	cases := map[string]string{
		"Bash":      "Bash",
		"bash":      "Bash",
		"BASH":      "Bash",
		"  Edit  ":  "Edit",
		"read":      "Read",
		"write":     "Write",
		"todowrite": "TodoWrite",
		"TodoWrite": "TodoWrite",
		"":          "",
		"   ":       "",
		// Unknown names stay as written rather than being guessed at.
		"my-custom-tool": "my-custom-tool",
	}
	for raw, want := range cases {
		if got := toolNameOf(raw); got != want {
			t.Fatalf("toolNameOf(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestClaudeCodeToolResultsCarryTheirToolName(t *testing.T) {
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"build it"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"bash","input":{"command":"make"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"make: *** [all] Error 2"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"Edit","input":{"file_path":"a.go"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_2","content":"ok"}]}}`,
		// A result whose use was truncated out of the log has no name to borrow.
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_missing","is_error":true,"content":"boom"}]}}`,
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	thread, err := LoadClaudeCodeJSONL(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var results []Message
	for _, message := range thread.Messages {
		if message.Role == RoleTool {
			results = append(results, message)
		}
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 tool results, got %d: %v", len(results), thread.Messages)
	}
	want := []struct {
		name  string
		isErr bool
	}{{"Bash", true}, {"Edit", false}, {"", true}}
	for i, expected := range want {
		got := results[i]
		if got.ToolName != expected.name || got.IsError != expected.isErr {
			t.Fatalf("result %d = %+v, want tool %q error %v", i, got, expected.name, expected.isErr)
		}
	}
	if results[0].ToolName == "tu_1" {
		t.Fatal("a tool result must not be named after its unique use id")
	}
	if thread.Messages[1].ToolName != "Bash" {
		t.Fatalf("tool_use must carry the normalized name, got %q", thread.Messages[1].ToolName)
	}
}
