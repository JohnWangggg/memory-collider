package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

func serveMCPTestRequests(t *testing.T, home string, lines ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	server := &mcpServer{home: home, in: strings.NewReader(strings.Join(lines, "\n") + "\n"), out: &out}
	if err := server.serve(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var responses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var response map[string]any
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("response is not JSON: %v\n%s", err, line)
		}
		responses = append(responses, response)
	}
	return responses
}

func mcpTextPayload(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result: %#v", response)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("missing tool content: %#v", result)
	}
	text, ok := content[0].(map[string]any)["text"].(string)
	if !ok {
		t.Fatalf("missing text content: %#v", content[0])
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("tool payload is not JSON: %v\n%s", err, text)
	}
	return payload
}

func TestMCPServerListsToolsAndReadsTrialRules(t *testing.T) {
	home := t.TempDir()
	if err := trial.Append(home, trial.Row{Action: trial.Added, RuleText: "verify before writing", Skill: "demo"}); err != nil {
		t.Fatalf("seed trial: %v", err)
	}
	responses := serveMCPTestRequests(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"trial_rules","arguments":{"status":"active"}}}`,
	)
	if len(responses) != 3 {
		t.Fatalf("want initialize, tools/list and tools/call responses, got %d: %#v", len(responses), responses)
	}
	init := responses[0]["result"].(map[string]any)
	if init["protocolVersion"] == "" || init["serverInfo"].(map[string]any)["name"] != "memory-collider" {
		t.Fatalf("bad initialize result: %#v", init)
	}
	tools := responses[1]["result"].(map[string]any)["tools"].([]any)
	// Counted, not just "non-empty": the surface is a promise about what an agent may
	// call, and a tool that arrives without anyone deciding it should is the failure
	// this count catches. Five read tools (install_health, patrol_status, trial_rules,
	// signal_summary, verdicts_query) and two guarded write tools.
	if len(tools) != 7 {
		t.Fatalf("want five read tools and two guarded write tools, got %d", len(tools))
	}
	payload := mcpTextPayload(t, responses[2])
	if payload["count"].(float64) != 1 {
		t.Fatalf("active trial count: %#v", payload)
	}
	rule := payload["rules"].([]any)[0].(map[string]any)
	if rule["rule_text"] != "verify before writing" || rule["hash"] == "" {
		t.Fatalf("trial row missing text or hash: %#v", rule)
	}
}

func TestMCPSignalSummaryReadsAggregates(t *testing.T) {
	home := t.TempDir()
	if err := trial.Append(home, trial.Row{Action: trial.Added, RuleText: "verify before writing", Skill: "demo"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(audit.LedgerPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	row := audit.LedgerRow{TS: "2026-01-02T00:00:00Z", Skill: "demo", RuleHash: trial.Hash("verify before writing"), RuleText: "verify before writing", Verdict: "violated"}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audit.LedgerPath(home), append(raw, byte('\n')), 0o600); err != nil {
		t.Fatal(err)
	}
	reports := filepath.Join(home, "reports")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	report := `{"generated_at":"2026-01-02T01:00:00Z","collisions":[{}],"recurrences":[{"skill":"demo"}],"usage":{"calls":1,"in_tokens":100,"out_tokens":20,"cost_usd":0.01,"cost_known":true}}`
	if err := os.WriteFile(filepath.Join(reports, "collide-20260102T010000Z.json"), []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}
	responses := serveMCPTestRequests(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"signal_summary","arguments":{}}}`,
	)
	payload := mcpTextPayload(t, responses[0])
	funnel := payload["trial_funnel"].(map[string]any)
	patrol := payload["patrol"].(map[string]any)
	hotspots := payload["skill_hotspots"].([]any)
	if funnel["active"].(float64) != 1 || patrol["high_value_runs"].(float64) != 1 || patrol["in_tokens"].(float64) != 100 || len(hotspots) != 1 {
		t.Fatalf("bad signal summary: %#v", payload)
	}
	if patrol["cost_known_runs"].(float64) != 1 || patrol["cost_unknown_runs"].(float64) != 0 {
		t.Fatalf("cost disclosure missing from signal summary: %#v", patrol)
	}
}

func TestMCPVerdictsQueryFiltersNewestFirst(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(audit.LedgerPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	rows := []audit.LedgerRow{
		{TS: "2026-01-01T00:00:00Z", Skill: "project:/tmp/alpha", RuleHash: "h1", RuleText: "old", Verdict: "compliant"},
		{TS: "2026-01-02T00:00:00Z", Skill: "project:/tmp/alpha", RuleHash: "h2", RuleText: "new", Verdict: "violated"},
	}
	var lines []string
	for _, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(raw))
	}
	if err := os.WriteFile(audit.LedgerPath(home), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	responses := serveMCPTestRequests(t, home,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"verdicts_query","arguments":{"project":"alpha","verdict":"violated"}}}`,
	)
	payload := mcpTextPayload(t, responses[0])
	if payload["count"].(float64) != 1 {
		t.Fatalf("filtered count: %#v", payload)
	}
	row := payload["verdicts"].([]any)[0].(map[string]any)
	if row["rule_hash"] != "h2" || row["verdict"] != "violated" {
		t.Fatalf("wrong verdict row: %#v", row)
	}
}

func TestMCPWriteToolRefusesWithoutTerminalConfirmation(t *testing.T) {
	previousTerminal := controllingTerminal
	controllingTerminal = func() (*os.File, *os.File, bool) { return nil, nil, false }
	t.Cleanup(func() { controllingTerminal = previousTerminal })
	home := t.TempDir()
	if err := trial.Append(home, trial.Row{Action: trial.Added, RuleText: "verify before writing", Skill: "demo"}); err != nil {
		t.Fatalf("seed trial: %v", err)
	}
	hash := trial.Hash("verify before writing")
	server := &mcpServer{home: home}
	if _, err := server.resolveRule(hash, trial.Promoted); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("write without a controlling terminal must refuse, got %v", err)
	}
	state := trial.State(mustTrialRows(t, home))
	if state[hash].Action != trial.Added {
		t.Fatalf("refused write changed lifecycle state: %+v", state[hash])
	}
}

func mustTrialRows(t *testing.T, home string) []trial.Row {
	t.Helper()
	rows, err := trial.ReadLedger(home)
	if err != nil {
		t.Fatalf("read trial ledger: %v", err)
	}
	return rows
}
