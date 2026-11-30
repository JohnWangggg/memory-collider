package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/config"
)

// stubJudge is one httptest server standing in for both gateway tiers. It
// branches on the request: the prescreen gate (whose system prompt names it a
// relevance gate) gets a relevance verdict, everything else gets one compliant
// audit verdict. The gate's answer is content-driven so tests stay
// deterministic: a thread mentioning nginx is ruled irrelevant, anything else
// passes. Both counters are the point of these tests — which threads reach
// the judge, and whether the gate was even asked.
func stubJudge(t *testing.T, quote string) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	judgeCalls := &atomic.Int32{}
	gateCalls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var reply string
		if strings.Contains(string(body), "relevance gate") {
			gateCalls.Add(1)
			relevant := !strings.Contains(string(body), "nginx")
			reply = string(mustJSON(t, map[string]any{
				"relevant": relevant, "reason": "stub ruling",
			}))
		} else {
			judgeCalls.Add(1)
			reply = string(mustJSON(t, map[string]any{
				"verdicts": []any{map[string]any{
					"rule_index": 0, "verdict": "compliant", "verbatim_quote": quote,
				}},
			}))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
		})))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1", judgeCalls, gateCalls
}

// writeAuditSession replaces the fixture session pointClaudeLogs seeds with one
// whose content the test controls, because the relevance filter's verdicts are
// entirely a function of what the session says.
func writeAuditSession(t *testing.T, home, name string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "logs", "-tmp-project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir session dir: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
}

// seedAuditHome is the shared fixture: one skill about debugging, one hermetic
// claude logs dir, and the stock session removed so only the test's own
// sessions exist.
func seedAuditHome(t *testing.T) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	gateway, judge, gate := stubJudge(t, "the build output is confusing")
	pointGateways(t, home, gateway)
	stock := pointClaudeLogs(t, home)
	if err := os.Remove(stock); err != nil {
		t.Fatalf("remove stock session: %v", err)
	}
	return home, judge, gate
}

func ledgerVerdicts(t *testing.T, home string) map[string]int {
	t.Helper()
	rows, err := audit.LoadLedger(home)
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Verdict]++
	}
	return counts
}

// TestAuditSkipsThreadsTheGateRulesOut is the budget contract: a session the
// cheap gate rules irrelevant never reaches the expensive judge — yet the
// ledger still records the run's rules as unobserved, because skipped is not
// invisible.
func TestAuditSkipsThreadsTheGateRulesOut(t *testing.T) {
	home, judge, gate := seedAuditHome(t)
	writeAuditSession(t, home, "nginx.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"nginx 反向代理配置一直报错"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"proxy_pass 末尾斜杠决定拼接行为"}}`,
	)

	if _, _, err := runCLI(t, "audit", "--days", "7"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if got := judge.Load(); got != 0 {
		t.Fatalf("a prescreened-irrelevant thread must never reach the judge, got %d call(s)", got)
	}
	if got := gate.Load(); got != 1 {
		t.Fatalf("the gate must have been asked exactly once, got %d", got)
	}
	counts := ledgerVerdicts(t, home)
	if counts[audit.Unobserved] == 0 {
		t.Fatalf("the skipped thread must still record unobserved verdicts: %v", counts)
	}
	if counts[audit.Compliant] != 0 {
		t.Fatalf("nothing was judged, so nothing can be compliant: %v", counts)
	}
}

// TestAuditJudgesThreadsTheGatePasses pins the cascade order: the gate passes
// judgment-shaped work through, and the judge's verdicts land in the ledger.
func TestAuditJudgesThreadsTheGatePasses(t *testing.T) {
	home, judge, _ := seedAuditHome(t)
	writeAuditSession(t, home, "debugging.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"the build output is confusing"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"let me read it"}}`,
	)

	if _, _, err := runCLI(t, "audit", "--days", "7"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if got := judge.Load(); got != 1 {
		t.Fatalf("a gate-passing thread must reach the judge, got %d call(s)", got)
	}
	if counts := ledgerVerdicts(t, home); counts[audit.Compliant] == 0 {
		t.Fatalf("the judged thread's compliant verdict must land in the ledger: %v", counts)
	}
}

// TestNoRelevanceFilterBypassesTheSkip is the escape hatch's contract: with the
// flag, even a thread that shares nothing with any skill is sent to the judge.
func TestNoRelevanceFilterBypassesTheSkip(t *testing.T) {
	home, judge, gate := seedAuditHome(t)
	writeAuditSession(t, home, "nginx.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"nginx 反向代理配置一直报错"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"proxy_pass 末尾斜杠决定拼接行为"}}`,
	)

	if _, _, err := runCLI(t, "audit", "--days", "7", "--no-relevance-filter"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if got := judge.Load(); got != 1 {
		t.Fatalf("--no-relevance-filter must judge every thread, got %d call(s)", got)
	}
	if got := gate.Load(); got != 0 {
		t.Fatalf("--no-relevance-filter must not even ask the gate, got %d", got)
	}
}

// TestAuditGateAppliesRegardlessOfSkillSelection pins the gate's position in
// the pipeline: it runs before the judge whether the audit covers one skill or
// all of them, because the cost it saves is the judge call either way.
func TestAuditGateAppliesRegardlessOfSkillSelection(t *testing.T) {
	home, judge, _ := seedAuditHome(t)
	brand := `---
name: brand-guidelines
description: Keep the brand voice consistent
---
## Voice

- Always use the brandmark typeface in headings.
`
	dir := filepath.Join(home, "cache", "bases", "fixture", "brand-guidelines")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir brand skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(brand), 0o600); err != nil {
		t.Fatalf("write brand skill: %v", err)
	}
	writeAuditSession(t, home, "brand.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"redo the headings with the brandmark typeface"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"heading font swapped"}}`,
	)

	// Auditing the debugging skill alone: the brand session shares nothing with
	// it, so the thread is skipped.
	if _, _, err := runCLI(t, "audit", "--days", "7", "--skill", "systematic-debugging"); err != nil {
		t.Fatalf("audit --skill: %v", err)
	}
	if got := judge.Load(); got != 1 {
		t.Fatalf("the gate passed this thread, so the judge must run even for a single-skill audit, got %d call(s)", got)
	}
	before := judge.Load()

	// Auditing everything: relevance to any one skill is enough.
	if _, _, err := runCLI(t, "audit", "--days", "7"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if got := judge.Load() - before; got != 1 {
		t.Fatalf("the second audit must judge the thread once more, got %d call(s)", got)
	}
}

// TestAuditBudgetExhaustionKeepsPartialCoverage is the operational failure this
// regression pins: the budget gate firing mid-run must not throw away the
// verdicts already paid for. The stub reports a large usage on the first judge
// call, so the run's token allowance is spent exactly when the second thread
// comes up: thread one is judged and recorded, thread two is never observed,
// the run still exits 0 — a scheduler must not retry what succeeded — and the
// output says loud that coverage is partial.
func TestAuditBudgetExhaustionKeepsPartialCoverage(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")

	// The judge answer is honest work; the usage block is what spends the run's
	// allowance, because the budget tracker believes the gateway's accounting.
	judgeCalls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		judgeCalls.Add(1)
		reply := string(mustJSON(t, map[string]any{
			"verdicts": []any{map[string]any{
				"rule_index": 0, "verdict": "compliant", "verbatim_quote": "the build output is confusing",
			}},
		}))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
			"usage":   map[string]any{"prompt_tokens": 5000, "completion_tokens": 100},
		})))
	}))
	t.Cleanup(server.Close)
	pointGateways(t, home, server.URL+"/v1")

	// An allowance of 3000 admits the first call (costing ~1000 plus a small
	// payload up front) and then, 5100 tokens spent, refuses the second.
	setAuditTokenBudget(t, home, 3000)

	stock := pointClaudeLogs(t, home)
	if err := os.Remove(stock); err != nil {
		t.Fatalf("remove stock session: %v", err)
	}
	writeAuditSession(t, home, "first.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"the build output is confusing"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"let me read it"}}`,
	)
	writeAuditSession(t, home, "second.jsonl",
		`{"cwd":"/tmp/project","message":{"role":"user","content":"the test suite fails in a different way"}}`,
		`{"cwd":"/tmp/project","message":{"role":"assistant","content":"the build output is confusing, reading it again"}}`,
	)

	stdout, stderr, err := runCLI(t, "audit", "--days", "7", "--no-relevance-filter")
	if err != nil {
		t.Fatalf("a budget-truncated run is a partial success, not a failure: %v\nstderr: %s", err, stderr)
	}
	if got := judgeCalls.Load(); got != 1 {
		t.Fatalf("exactly one thread may be judged before the budget gate fires, got %d call(s)", got)
	}
	rows, err := audit.LoadLedger(home)
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("the judged thread's verdicts must be recorded even though the run was truncated")
	}
	for _, row := range rows {
		if row.Threads != 1 {
			t.Fatalf("the ledger must record the honest coverage of 1 thread, got %d", row.Threads)
		}
	}
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Verdict]++
	}
	if counts[audit.Compliant] == 0 {
		t.Fatalf("the first thread's compliant verdict must land in the ledger: %v", counts)
	}
	for _, out := range []string{stdout, stderr} {
		if !strings.Contains(out, "PARTIAL COVERAGE") {
			t.Fatalf("the partial coverage must be loud; missing in:\n%s", out)
		}
	}
	if !strings.Contains(stdout, "1 of 2") {
		t.Fatalf("the shortfall must name the judged/total counts:\n%s", stdout)
	}
}

// setAuditTokenBudget rewrites the run allowance in the seeded config, the one
// knob pointGateways does not already control.
func setAuditTokenBudget(t *testing.T, home string, maxTokens int) {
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
	cfg.Routing.Budgets.MaxTokensPerRun = maxTokens
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
