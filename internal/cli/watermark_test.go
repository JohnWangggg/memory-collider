package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubClusters answers Stage 1 with one cluster and Stage 2 with no collision, so a
// test can drive the funnel without a model.
func stubClusters(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply := `{"collisions":[]}`
		if strings.Contains(string(body), `"threads"`) {
			cluster := map[string]any{
				"cluster_id":        "fc_001",
				"friction_category": "tool_error_loop",
				"summary":           "debugging loop",
				"skill_hint":        "systematic-debugging",
				"evidences": []any{map[string]any{
					"thread_id": "claude-code-session", "verbatim_quote": "别猜了，先看日志", "message_range": []int{5, 5},
				}},
			}
			reply = string(mustJSON(t, map[string]any{"clusters": []any{cluster}}))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
		})))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

// A weekly slide over --days re-reads the same conversations; the watermark is what
// makes it cheap (需求 §4.4). It must never silently swallow the thread, though: a
// second run says so and `--all` overrides.
func TestCollideRecordsWatermarksAndSkipsConsumedThreads(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubClusters(t))
	session := writeFrictionSession(t, home)

	if _, errOut, err := runCLI(t, "--home", home, "collide", "--session", session); err != nil {
		t.Fatalf("first collide: %v\n%s", err, errOut)
	}
	watermarks := filepath.Join(home, "state", "watermarks.json")
	info, err := os.Stat(watermarks)
	if err != nil {
		t.Fatalf("watermark file missing after a completed run: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("watermark perm = %o, want 600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(watermarks)
	if !strings.Contains(string(data), "claude-code-session") {
		t.Fatalf("watermark does not name the consumed thread:\n%s", data)
	}

	out, errOut, err := runCLI(t, "--home", home, "collide", "--session", session)
	if err == nil {
		t.Fatalf("a consumed session must stop with a reason, not report again:\n%s", out)
	}
	if !strings.Contains(err.Error(), "nothing new") {
		t.Fatalf("error should say the thread is already consumed, got %v\n%s", err, errOut)
	}

	if _, errOut, err := runCLI(t, "--home", home, "collide", "--session", session, "--all"); err != nil {
		t.Fatalf("--all must re-read the thread: %v\n%s", err, errOut)
	}
}

// A run that died before the report existed must not advance the watermark, or the
// thread it never finished reading is skipped forever.
func TestFailedCollideLeavesTheWatermarkAlone(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	session := writeFrictionSession(t, home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"model overloaded"}}`)
	}))
	defer server.Close()
	pointGateways(t, home, server.URL+"/v1")

	if _, _, err := runCLI(t, "--home", home, "collide", "--session", session); err == nil {
		t.Fatal("collide must fail when the gateway fails")
	}
	if _, err := os.Stat(filepath.Join(home, "state", "watermarks.json")); !os.IsNotExist(err) {
		t.Fatalf("a failed run must not write watermarks (err %v)", err)
	}
}

// 设计规格:498 — normal logs must not carry conversation text or request bodies; the
// only way to see them is --debug-unsafe. This pins both halves of that rule.
func TestDebugUnsafeIsTheOnlyWayRequestBodyReachesALog(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubClusters(t))
	session := writeFrictionSession(t, home)

	_, errOut, err := runCLI(t, "--home", home, "collide", "--session", session)
	if err != nil {
		t.Fatalf("plain collide: %v\n%s", err, errOut)
	}
	if strings.Contains(errOut, "request (") || strings.Contains(errOut, "别猜了") {
		t.Fatalf("a normal run must not dump payload text:\n%s", errOut)
	}

	_, errOut, err = runCLI(t, "--home", home, "collide", "--session", session, "--all", "--debug-unsafe")
	if err != nil {
		t.Fatalf("collide --debug-unsafe: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "--debug-unsafe prints request bodies") {
		t.Fatalf("the flag must warn before dumping:\n%s", errOut)
	}
	if !strings.Contains(errOut, "request (") || !strings.Contains(errOut, "threads") {
		t.Fatalf("--debug-unsafe must show the stage 1 body:\n%s", errOut)
	}
}

// A test home must never reach a service it did not start. The shipped config
// enables Nowledge Mem and ships an MCP target, so a suite that forgot to strip them
// pushed create_skill into the developer's real Mem (38 draft skills were found and
// archived). This pins the strip on both helpers the tests use.
func TestTestHomesCannotReachTheRealMem(t *testing.T) {
	for name, home := range map[string]string{"setupHome": setupHome(t), "compiledHome": compiledHome(t)} {
		raw, err := os.ReadFile(filepath.Join(home, "config.yaml"))
		if err != nil {
			t.Fatalf("%s: read config: %v", name, err)
		}
		if strings.Contains(string(raw), "http://127.0.0.1:14242/mcp") {
			t.Fatalf("%s: the test config still points at the real Mem endpoint:\n%s", name, raw)
		}
		if strings.Contains(string(raw), "type: nowledge_mem_mcp") {
			t.Fatalf("%s: the test config still ships a Mem target:\n%s", name, raw)
		}
	}
}
