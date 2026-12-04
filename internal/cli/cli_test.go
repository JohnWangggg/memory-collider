package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/trace"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := NewRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestInitWritesLayoutWithTightPermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	if _, _, err := run(t, "--home", home, "init"); err != nil {
		t.Fatalf("init: %v", err)
	}

	perm, err := permOf(home)
	if err != nil {
		t.Fatalf("stat home: %v", err)
	}
	testutil.ExpectPermValue(t, perm, 0o700)
	for _, name := range []string{"config.yaml", "redaction.yaml", "bindings.yaml"} {
		path := filepath.Join(home, name)
		perm, err := permOf(path)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		testutil.ExpectPermValue(t, perm, 0o600)
	}
	for _, dir := range []string{"state", "canonical/global", "canonical/projects", "reports", "history", "cache/stage1"} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(dir))); err != nil {
			t.Errorf("missing directory %s: %v", dir, err)
		}
	}
}

func TestInitRefusesToClobberConfig(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	if _, _, err := run(t, "--home", home, "init"); err != nil {
		t.Fatalf("first init: %v", err)
	}
	_, _, err := run(t, "--home", home, "init")
	if err == nil {
		t.Fatal("second init must refuse without --force")
	}
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if _, _, err := run(t, "--home", home, "init", "--force"); err != nil {
		t.Fatalf("init --force: %v", err)
	}
}

func TestDoctorFailsOnLiteralRemoteKey(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	if _, _, err := run(t, "--home", home, "init"); err != nil {
		t.Fatalf("init: %v", err)
	}
	cfgPath := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	tampered := strings.Replace(string(raw), "api_key: ${MEMORY_COLLIDER_REMOTE_KEY}", "api_key: sk-literal", 1)
	if tampered == string(raw) {
		t.Fatal("fixture did not match; config layout changed")
	}
	if err := os.WriteFile(cfgPath, []byte(tampered), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	stdout, _, err := run(t, "--home", home, "doctor")
	if err == nil {
		t.Fatalf("doctor must fail on a literal remote key; output:\n%s", stdout)
	}
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stdout, "literal key in config") {
		t.Fatalf("doctor output must name the problem:\n%s", stdout)
	}
}

func TestStatusReportsConfiguredGateways(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	if _, _, err := run(t, "--home", home, "init"); err != nil {
		t.Fatalf("init: %v", err)
	}
	stdout, _, err := run(t, "--home", home, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"local_mlx", "remote_smart", "Last collision run: never"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status output missing %q:\n%s", want, stdout)
		}
	}
}

func permOf(path string) (os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Mode().Perm(), nil
}

func exitCode(err error) int {
	if e, ok := err.(*exitError); ok {
		return e.code
	}
	return 1
}

func TestInitDoesNotWriteIntoHarnessDirs(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	stdout, _, err := run(t, "--home", home, "init")
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	// The shipped defaults point at $HOME. Seeding a skill there from `init` is a
	// side effect the user never asked for, so init only reports where it would go.
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".claude", "skills", "memory-collider")); err == nil {
		t.Fatal("init wrote the trigger skill into the real ~/.claude/skills")
	}
	if !strings.Contains(stdout, "collider trigger install") {
		t.Fatalf("init must say how to install the trigger:\n%s", stdout)
	}
}

func TestTriggerInstallIsExplicitAndIdempotent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sfhome")
	if _, _, err := run(t, "--home", home, "init"); err != nil {
		t.Fatalf("init: %v", err)
	}
	dir := filepath.Join(home, "out", "claude", "skills")
	if _, _, err := run(t, "--home", home, "trigger", "install", "--dir", dir); err != nil {
		t.Fatalf("trigger install: %v", err)
	}
	path := filepath.Join(dir, "memory-collider", "SKILL.md")
	perm, err := permOf(path)
	if err != nil {
		t.Fatalf("stat trigger: %v", err)
	}
	testutil.ExpectPermValue(t, perm, 0o600)
	stdout, _, err := run(t, "--home", home, "trigger", "install", "--dir", dir)
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if !strings.Contains(stdout, "already current") {
		t.Fatalf("second install must be a no-op:\n%s", stdout)
	}
	stdout, _, err = run(t, "--home", home, "trigger", "status", "--dir", dir)
	if err != nil {
		t.Fatalf("trigger status: %v", err)
	}
	if !strings.Contains(stdout, "current: ") {
		t.Fatalf("status must report the installed copy:\n%s", stdout)
	}
	if err := os.WriteFile(path, []byte("---\nname: memory-collider\n---\nhand edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = run(t, "--home", home, "trigger", "status", "--dir", dir)
	if err != nil {
		t.Fatalf("trigger status: %v", err)
	}
	if !strings.Contains(stdout, "stale: ") {
		t.Fatalf("a hand-edited trigger must read as stale:\n%s", stdout)
	}
}

// writeSkill puts one canonical-shaped skill into an upstream base directory.
func writeSkill(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "---\nname: " + name + "\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output first.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatalf("write skill: %v", err)
	}
}

// writeFrictionSession writes a Claude Code JSONL with two failed tool results and a
// user correction: the smallest session that clears the friction screen.
func writeFrictionSession(t *testing.T, home string) string {
	t.Helper()
	lines := []string{
		`{"cwd":"/tmp/project","message":{"role":"user","content":"build 一直失败"}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"bash","input":{"command":"go build ./..."}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"undefined: Memory Collider"}]}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"bash","input":{"command":"go test ./..."}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_2","is_error":true,"content":"FAIL memory-collider/internal/cli"}]}}`,
		`{"message":{"role":"user","content":"别猜了，先看日志"}}`,
	}
	path := filepath.Join(home, "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	return path
}

// pointGateways sends both routing roles at an OpenAI-compatible stub on 127.0.0.1.
// A test that reached a real gateway would cost money and depend on the network.
// sessionThreadID is the id trace.LoadClaudeCodeJSONL derives from a file, which
// is the name a verdict has to cite for thread binding to accept its quote.
func sessionThreadID(t *testing.T, path string) string {
	t.Helper()
	thread, err := trace.LoadClaudeCodeJSONL(path)
	if err != nil {
		t.Fatalf("load session %s: %v", path, err)
	}
	return thread.ID
}

func pointGateways(t *testing.T, home, baseURL string) {
	t.Helper()
	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg config.Config
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	for name, gw := range cfg.Gateways {
		gw.Provider = "openai_compatible"
		gw.BaseURL = baseURL
		gw.APIKey = "local"
		gw.IsLocal = true
		cfg.Gateways[name] = gw
	}
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func TestCollideKeepsTheStage1CheckpointWhenStage2Fails(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	session := writeFrictionSession(t, home)

	// Stage 1 answers with a cluster, Stage 2 fails. The clusters were already paid
	// for, so they have to survive the failure on disk.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "threads") {
			clusters := map[string]any{"clusters": []any{map[string]any{
				"cluster_id":        "fc_001",
				"friction_category": "tool_error_loop",
				"summary":           "debugging loop",
				"skill_hint":        "systematic-debugging",
				"evidences": []any{map[string]any{
					"thread_id": "cc-1", "verbatim_quote": "别猜了，先看日志", "message_range": []int{3, 3},
				}},
			}}}
			reply, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(mustJSON(t, clusters))}}}})
			if err != nil {
				t.Fatalf("marshal reply: %v", err)
			}
			w.Write(reply)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"model overloaded"}}`)
	}))
	defer server.Close()
	pointGateways(t, home, server.URL+"/v1")

	stdout, errOut, err := runCLI(t, "--home", home, "collide", "--session", session)
	if err == nil {
		t.Fatalf("collide must fail when stage 2 fails; stdout=\n%s\nstderr=\n%s", stdout, errOut)
	}
	if !strings.Contains(errOut, "stage 1 checkpoint kept") {
		t.Fatalf("stderr = %q, want a checkpoint notice", errOut)
	}
	checkpoints, globErr := filepath.Glob(filepath.Join(home, "cache", "stage1", "stage1-*.json"))
	if globErr != nil || len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %v (err %v)", checkpoints, globErr)
	}
}
