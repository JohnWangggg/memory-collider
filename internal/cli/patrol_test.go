package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/notify"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// stubCollision answers Stage 1 with one cluster and Stage 2 with one verified
// collision, so a patrol has something worth a notification.
func stubCollision(t *testing.T, quote string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// The user payload is embedded as an escaped JSON string, so the request
		// body contains `\"threads\"`, never `"threads"`. Matching the unescaped
		// form is what makes this stub reach the right stage.
		reply := `{"collisions":[]}`
		if strings.Contains(string(body), "threads") {
			cluster := map[string]any{
				"cluster_id":        "fc_001",
				"friction_category": "tool_error_loop",
				"summary":           "debugging loop",
				"skill_hint":        "systematic-debugging",
				"evidences": []any{map[string]any{
					"thread_id": "claude-code-session", "verbatim_quote": quote, "message_range": []int{5, 5},
				}},
			}
			reply = string(mustJSON(t, map[string]any{"clusters": []any{cluster}}))
		} else {
			reply = string(mustJSON(t, map[string]any{
				"collisions": []any{map[string]any{
					"skill_name":           "systematic-debugging",
					"collision_type":       "missing_guardrail",
					"confidence":           0.9,
					"rationale":            "the local body lacks the evidence rule",
					"evidence_refs":        []any{map[string]any{"cluster_id": "fc_001", "thread_id": "claude-code-session", "verbatim_quote": quote, "message_range": []int{5, 5}}},
					"nowledge_mem_actions": map[string]any{"propose_improvement": "add the evidence rule"},
					"patch_ops": []any{map[string]any{
						"op": "append_to_section", "file": "SKILL.md",
						"section_heading": "## Core Rules", "content": "- Read the failing output verbatim.",
					}},
				}},
			}))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
		})))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

// pointClaudeLogs makes the patrol hermetic: the Claude Code adapter reads a temp
// logs directory laid out the way Claude Code writes it, and every other adapter
// is switched off so a test never touches the real Nowledge Mem or Cursor stores.
func pointClaudeLogs(t *testing.T, home string) string {
	t.Helper()
	logs := filepath.Join(home, "logs")
	project := filepath.Join(logs, "-tmp-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	session := filepath.Join(project, "session.jsonl")
	lines := []string{
		`{"cwd":"/tmp/project","message":{"role":"user","content":"build 一直失败"}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"bash","input":{"command":"go build ./..."}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"undefined: Memory Collider"}]}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"bash","input":{"command":"go test ./..."}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_2","is_error":true,"content":"FAIL memory-collider/internal/cli"}]}}`,
		`{"message":{"role":"user","content":"别猜了，先看日志"}}`,
	}
	if err := os.WriteFile(session, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}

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
	cfg.LocalSources.ClaudeCode.Enabled = true
	cfg.LocalSources.ClaudeCode.LogsDir = logs
	cfg.LocalSources.NowledgeMem.Enabled = false
	cfg.LocalSources.OpenCode.Enabled = false
	cfg.LocalSources.Cursor.Enabled = false
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return session
}

// fakeNotifier records what a patrol would have shown, and never opens a window.
func fakeNotifier(t *testing.T, fail error) *[]string {
	t.Helper()
	sent := &[]string{}
	previous := notifier
	notifier = func() *notify.Notifier {
		return notify.NewWith(func(c notify.Command) (string, error) {
			*sent = append(*sent, c.Name+" "+strings.Join(c.Args, " "))
			return "", fail
		}, "darwin")
	}
	t.Cleanup(func() { notifier = previous })
	return sent
}

func TestPatrolNotifiesOnlyForAVerifiedCollision(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	_, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30")
	if err != nil {
		t.Fatalf("patrol: %v\n%s", err, errOut)
	}
	if len(*sent) != 1 {
		t.Fatalf("a verified collision must notify once, got %v\n%s", *sent, errOut)
	}
	call := (*sent)[0]
	if !strings.Contains(call, "osascript") || !strings.Contains(call, "1 collision(s)") {
		t.Fatalf("notification = %q", call)
	}
	if !strings.Contains(call, "review: collider apply ") || !strings.Contains(call, "collide-") {
		t.Fatalf("the notification must tell the reviewer what to run: %q", call)
	}
}

func TestPatrolStaysSilentWhenNothingIsNew(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	if _, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30"); err != nil {
		t.Fatalf("first patrol: %v\n%s", err, errOut)
	}
	*sent = nil
	// The second patrol has nothing new: the watermark consumed the only session.
	// That is the ordinary hourly outcome, so it must neither page nor fail.
	out, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30")
	if err != nil {
		t.Fatalf("a consumed run is not a failure: %v\n%s", err, errOut)
	}
	if len(*sent) != 0 {
		t.Fatalf("nothing new must not notify: %v", *sent)
	}
	if !strings.Contains(out+errOut, "nothing new") {
		t.Fatalf("the silence must be explained: %q %q", out, errOut)
	}
}

// patrolUpstream adds one offline upstream holding a skill, so a patrol has
// something it would sync without needing a network or a git repository. The
// config is rewritten through the model: the generated file already has an
// `upstreams:` key, and appending a second one produces YAML that will not parse.
func patrolUpstream(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, "upstream-fixture")
	writeSkill(t, dir, "systematic-debugging")
	addUpstream(t, home, "local-one", dir)
}

// addUpstream appends one local_dir subscription to the config.
func addUpstream(t *testing.T, home, name, dir string) {
	t.Helper()
	path := paths.ConfigFile(home)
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
	cfg.Upstreams = append(cfg.Upstreams, config.Upstream{Name: name, Type: "local_dir", Path: dir})
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// snapshotFiles records every file under root, so a test can prove a command
// wrote nothing at all rather than only nothing it happened to name.
func snapshotFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

func TestPatrolDryRunPlansAndTouchesNothing(t *testing.T) {
	home := setupHome(t)
	patrolUpstream(t, home)
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)
	before := snapshotFiles(t, home)

	out, errOut, err := runCLI(t, "--home", home, "patrol", "--days", "30", "--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, errOut)
	}
	// The side effect first: a plan that printed the right words after rewriting
	// cache/bases and the lockfile would still be a dry run that touched the disk.
	if after := snapshotFiles(t, home); !maps.Equal(before, after) {
		t.Fatalf("a dry run must not write anything; before=%d after=%d files", len(before), len(after))
	}
	if !strings.Contains(out, "would sync 1 upstream(s): local-one") {
		t.Fatalf("the plan must name what it would sync: %q", out)
	}
	if !strings.Contains(out, "then write "+filepath.Join(home, "reports")+"/collide-<UTC stamp>.json") {
		t.Fatalf("the plan must name the report it would write: %q", out)
	}
	if !strings.Contains(out, "--no-notify") && !strings.Contains(out, "collider collide") {
		t.Fatalf("the plan must show the collide it would run: %q", out)
	}
	if len(*sent) != 0 {
		t.Fatalf("a dry run must not notify: %v", *sent)
	}
	if _, statErr := os.Stat(paths.RunLockFile(home)); !os.IsNotExist(statErr) {
		t.Fatalf("a dry run must not leave the run marker behind: %v", statErr)
	}
}

func TestPatrolDryRunJSONIsOnePlanDocument(t *testing.T) {
	home := setupHome(t)
	patrolUpstream(t, home)
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	fakeNotifier(t, nil)

	out, errOut, err := runCLI(t, "--home", home, "patrol", "--days", "30", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("dry-run --json: %v\n%s", err, errOut)
	}
	if t.Failed() {
		return
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("stdout must be exactly one JSON document: %v\n%s", err, out)
	}
	if plan["dry_run"] != true {
		t.Fatalf("dry_run = %v", plan["dry_run"])
	}
	if plan["would_sync"] != float64(1) {
		t.Fatalf("would_sync = %v", plan["would_sync"])
	}
	if plan["report"] != "" {
		t.Fatalf("a dry run names no report: %v", plan["report"])
	}
	if plan["collisions"] != float64(0) || plan["recurrences"] != float64(0) {
		t.Fatalf("a dry run finds nothing: %v", plan)
	}
}

func TestPatrolJSONKeepsStdoutToTheReport(t *testing.T) {
	home := setupHome(t)
	patrolUpstream(t, home)
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	fakeNotifier(t, nil)

	// No --no-sync: the sync step is exactly the part that used to print progress
	// on stdout and break every consumer of the document.
	out, errOut, err := runCLI(t, "--home", home, "patrol", "--days", "30", "--json")
	if err != nil {
		t.Fatalf("patrol --json: %v\n%s", err, errOut)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("stdout must be exactly the report document: %v\n%s", err, out)
	}
	if _, ok := report["collisions"]; !ok {
		t.Fatalf("the document must be the collision report: %v", report)
	}
}

func TestPatrolHoldsTheRunLockWhileItCollides(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")

	var heldWhileColliding atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(paths.RunLockFile(home)); err == nil {
			heldWhileColliding.Add(1)
		}
		body, _ := io.ReadAll(r.Body)
		reply := `{"clusters":[]}`
		if !strings.Contains(string(body), "threads") {
			reply = `{"collisions":[]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
		})))
	}))
	t.Cleanup(server.Close)
	pointGateways(t, home, server.URL+"/v1")
	pointClaudeLogs(t, home)
	fakeNotifier(t, nil)

	// The patrol's own outcome is not what is under test here; the marker is.
	_, errOut, _ := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30")
	if heldWhileColliding.Load() == 0 {
		t.Fatalf("a patrol must hold the run lock while it collides (%s)", errOut)
	}
	if _, err := os.Stat(paths.RunLockFile(home)); !os.IsNotExist(err) {
		t.Fatalf("the lock must be released when the run ends: %v", err)
	}
}

func TestPatrolNotificationNamesAReportApplyCanRead(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	if _, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30"); err != nil {
		t.Fatalf("patrol: %v\n%s", err, errOut)
	}
	call := (*sent)[0]
	const marker = "review: collider apply "
	index := strings.Index(call, marker)
	if index < 0 {
		t.Fatalf("the notification must tell the reviewer what to run: %q", call)
	}
	// The body sits inside the AppleScript string; the quote ends it.
	named := strings.TrimSpace(strings.SplitN(call[index+len(marker):], `"`, 2)[0])
	if !filepath.IsAbs(named) {
		t.Fatalf("a report name alone does not resolve outside reports/; the notification must print a path: %q", named)
	}
	resolved, err := resolveReport(home, named)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := os.Stat(resolved); err != nil {
		t.Fatalf("the printed command must name a file that exists: %v", err)
	}
}

func TestPatrolDegradesAFailedSyncInsteadOfSkippingTheWeek(t *testing.T) {
	home := setupHome(t)
	// The snapshot on disk is good; only the upstream fetch is broken (a proxy
	// that is down at 9am). The patrol must still collide — the watermark, not
	// the sync, is what prevents repeating last week's conclusions.
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	addUpstream(t, home, "missing", filepath.Join(home, "does-not-exist"))
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	if _, errOut, err := runCLI(t, "--home", home, "patrol", "--days", "30"); err != nil {
		t.Fatalf("a transient sync failure must not cost the week's collision: %v\n%s", err, errOut)
	}
	if len(*sent) == 0 {
		t.Fatalf("the collision must still notify")
	}
	if !strings.Contains((*sent)[0], "stale snapshots") {
		t.Fatalf("the notification must disclose that the sync was stale: %q", (*sent)[0])
	}
}

func TestPatrolNotifiesWhenSyncFailsOnAQuietWeek(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	addUpstream(t, home, "missing", filepath.Join(home, "does-not-exist"))
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	// No pointClaudeLogs: the window is empty, the week is quiet. The sync rot
	// must still surface — silence here is how a patrol dies unnoticed for weeks.
	sent := fakeNotifier(t, nil)

	runCLI(t, "--home", home, "patrol", "--days", "30")
	if len(*sent) == 0 {
		t.Fatalf("a sync that fails every week is infrastructure rot; the patrol must not stay silent")
	}
	if !strings.Contains((*sent)[0], "sync failed") {
		t.Fatalf("the notification must name the failing step: %q", (*sent)[0])
	}
}

func TestPatrolCollideFailureNotifiesBeforeDying(t *testing.T) {
	home := setupHome(t)
	addUpstream(t, home, "missing", filepath.Join(home, "does-not-exist"))
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	// No snapshot on disk at all: after the degraded sync the collide itself
	// hard-fails on the empty catalog. That failure must notify, not just exit 1.
	_, _, err := runCLI(t, "--home", home, "patrol", "--days", "30")
	if err == nil {
		t.Fatalf("colliding against an empty catalog must fail")
	}
	if len(*sent) == 0 {
		t.Fatalf("a patrol that dies must say so: silence is how unattended systems rot")
	}
}

func TestPatrolNoNotifyStillSucceeds(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	sent := fakeNotifier(t, nil)

	_, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30", "--no-notify")
	if err != nil {
		t.Fatalf("patrol: %v\n%s", err, errOut)
	}
	if len(*sent) != 0 {
		t.Fatalf("--no-notify must suppress the window: %v", *sent)
	}
	if !strings.Contains(errOut, "notification suppressed") {
		t.Fatalf("the suppression must be visible in the log: %q", errOut)
	}
}

func TestPatrolSurvivesANotifierThatFails(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	pointGateways(t, home, stubCollision(t, "别猜了，先看日志"))
	pointClaudeLogs(t, home)
	fakeNotifier(t, fmt.Errorf("no notification daemon"))

	_, errOut, err := runCLI(t, "--home", home, "patrol", "--no-sync", "--days", "30")
	if err != nil {
		t.Fatalf("a failed notification must not fail the patrol: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "desktop notification failed") {
		t.Fatalf("the failure must be logged: %q", errOut)
	}
	if !strings.Contains(errOut, "waiting in ") {
		t.Fatalf("the finding must still be located: %q", errOut)
	}
}

func TestPatrolTreatsAnEmptyCorpusAsAQuietWeek(t *testing.T) {
	// A week with no agent sessions at all is the ordinary outcome of a holiday,
	// not a patrol failure: the scheduler must exit zero and stay silent.
	if got := isNothingNew(withCode(2, "no traces matched the filters")); !got {
		t.Fatalf("empty corpus must read as a quiet outcome")
	}
	if got := isNothingNew(withCode(2, "gateway unreachable")); got {
		t.Fatalf("a real failure must not read as quiet")
	}
	if got := isNothingNew(nil); got {
		t.Fatalf("nil error is not a quiet outcome")
	}
}

// TestPatrolSuccessRoundTrip pins the throttle bookkeeping: a recorded success
// reads back, a missing file is simply "no success yet".
func TestPatrolSuccessRoundTrip(t *testing.T) {
	home := t.TempDir()
	if _, ok := lastPatrolSuccess(home); ok {
		t.Fatal("no success may exist before the first patrol")
	}
	now := time.Now().UTC().Truncate(time.Second)
	recordPatrolSuccess(home, now)
	got, ok := lastPatrolSuccess(home)
	if !ok || !got.Equal(now) {
		t.Fatalf("recorded success must read back, got %v %v", got, ok)
	}
}

// patrol never wrote its own log: it printed to stderr and relied on the caller's
// redirect, which only exists when a scheduler started it. A manual run left no trace,
// and the failure notification said "see reports/patrol.log" for a line never written.
func TestPatrolRecordsAFailureInTheLog(t *testing.T) {
	home := setupHome(t)
	logPath := filepath.Join(home, "reports", "patrol.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A marker that must survive: the failure is appended, never truncating.
	if err := os.WriteFile(logPath, []byte("earlier successful run\n"), 0o644); err != nil {
		t.Fatalf("seed log: %v", err)
	}

	recordPatrolFailure(home, fmt.Errorf("collide failed: privacy: /tmp/x has not been seen before"))

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	body := string(raw)
	if !strings.Contains(body, "earlier successful run") {
		t.Fatalf("the log must be appended to, not replaced:\n%s", body)
	}
	if !strings.Contains(body, "patrol failed:") {
		t.Fatalf("the failure must be recorded:\n%s", body)
	}
	if !strings.Contains(body, "privacy") {
		t.Fatalf("the record must carry the cause:\n%s", body)
	}
	// One line: the log is read by a human scanning for failures, and a stack-shaped
	// blob defeats that.
	if lines := strings.Count(strings.TrimSpace(body), "\n"); lines != 1 {
		t.Fatalf("the record must be one appended line, got %d extra line(s):\n%s", lines, body)
	}
}

// A log that cannot be written must not turn one failure into another.
func TestRecordPatrolFailureToleratesAnUnwritableLog(t *testing.T) {
	home := t.TempDir()
	// reports exists as a FILE, so OpenFile on reports/patrol.log must fail.
	if err := os.WriteFile(filepath.Join(home, "reports"), []byte("not a dir"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	recordPatrolFailure(home, fmt.Errorf("boom")) // must not panic
}
