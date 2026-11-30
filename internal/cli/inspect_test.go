package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// L4 exists so a human can read the outbound text. If the preview shows the raw body
// while the real payload is masked (or the reverse), the audit is theatre.
func TestInspectRedactionPrintsTheMaskedBody(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "src2"), "systematic-debugging")
	pointGateways(t, home, "http://127.0.0.1:9/v1")

	session := filepath.Join(home, "secret-session.jsonl")
	body := strings.Join([]string{
		`{"cwd":"/tmp/work","message":{"role":"user","content":"deploy with Bearer ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"bash","input":{"cmd":"go build"}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"dial tcp 10.4.5.6:5432: connection refused"}]}}`,
		`{"message":{"role":"user","content":"别猜了，先看日志"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(session, []byte(body), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}

	out, errOut, err := runCLI(t, "--home", home, "collide", "--session", session, "--inspect-redaction")
	if err != nil {
		t.Fatalf("collide --inspect-redaction: %v\n%s", err, errOut)
	}
	if strings.Contains(out, "ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("raw github token reached the audit preview:\n%s", out)
	}
	if !strings.Contains(out, "REDACTED") {
		t.Fatalf("masked placeholder missing from the preview:\n%s", out)
	}
	if !strings.Contains(out, "would leave this machine after masking") {
		t.Fatalf("preview must state what it is showing:\n%s", out)
	}
	if strings.Contains(out, "nothing was sent") {
		t.Fatalf("the inspect path and the dry-run path must stay distinct:\n%s", out)
	}
}

func TestInspectRedactionSaysWhenNothingQualifies(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "src3"), "systematic-debugging")
	pointGateways(t, home, "http://127.0.0.1:9/v1")

	clean := filepath.Join(home, "clean.jsonl")
	if err := os.WriteFile(clean, []byte(`{"cwd":"/tmp/work","message":{"role":"user","content":"list the files please"}}`+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	out, errOut, err := runCLI(t, "--home", home, "collide", "--session", clean, "--inspect-redaction")
	if err != nil {
		t.Fatalf("collide --inspect-redaction: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "no thread passed the friction screen") {
		t.Fatalf("a clean session must say so plainly:\n%s", out)
	}
}
