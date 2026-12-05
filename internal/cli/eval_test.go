package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/golden"
)

// `collider eval` is the regression gate for the shipping pipeline: it must pass on a
// clean tree and fail loudly when the pipeline stops reproducing phase0.
func TestEvalMockPassesAllFiveRedlines(t *testing.T) {
	out, errOut, err := runCLI(t, "eval")
	if err != nil {
		t.Fatalf("eval: %v\n%s%s", err, out, errOut)
	}
	for _, needle := range []string{
		"positive_recall_rate      : 100.00%",
		"local_preservation_rate   : 100.00%",
		"Phase 0 Exit Gate: PASSED",
	} {
		if !strings.Contains(out, needle) {
			t.Fatalf("missing %q in:\n%s", needle, out)
		}
	}
}

func TestEvalJSONCarriesTheGateAndCounts(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--json")
	if err != nil {
		t.Fatalf("eval --json: %v\n%s", err, out)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if !report.GatePassed {
		t.Fatalf("gate = false: %v", report.Metrics)
	}
	if report.Counts["total"] != "50" || report.Counts["preservation"] != "10/10" {
		t.Fatalf("counts = %v", report.Counts)
	}
	if len(report.Results) != 50 {
		t.Fatalf("results = %d", len(report.Results))
	}
	// A failing positive case looks identical to a passing one in the counts; the
	// emitted label is the only thing that tells a type flip apart from a miss.
	labelled := 0
	for _, result := range report.Results {
		if result.Bucket == "positive" && result.Accepted > 0 && len(result.AcceptedDetails) == 0 {
			t.Fatalf("%s accepted %d collision(s) but reported no label", result.CaseID, result.Accepted)
		}
		if len(result.RunResults) != 1 || result.RunResults[0].Run != 1 {
			t.Fatalf("%s run_results = %+v, want the single sample preserved", result.CaseID, result.RunResults)
		}
		if len(result.AcceptedDetails) > 0 {
			labelled++
		}
	}
	if labelled == 0 {
		t.Fatal("no case reported an accepted label")
	}
}

// A gate that exits 0 on a broken pipeline is worse than no gate: this asserts
// the exit status, not just the printed word.
func TestEvalExitsNonZeroWhenTheGateFails(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty_catalog.json")
	if err := os.WriteFile(empty, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runCLI(t, "eval", "--catalog", empty, "--limit", "3")
	if err == nil {
		t.Fatalf("eval must fail with an empty catalog:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "golden gate failed") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, "Phase 0 Exit Gate: FAILED") {
		t.Fatalf("missing failure line:\n%s", out)
	}
}

func TestEvalBucketFilterNarrowsTheSet(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--bucket", "preservation", "--json")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if report.Counts["total"] != "10" {
		t.Fatalf("counts = %v", report.Counts)
	}
	if _, ok := report.Metrics["anti_fluff_silence_rate"]; !ok {
		t.Fatalf("metrics missing: %v", report.Metrics)
	}
	// An empty bucket scores 1.0 by phase0's convention, which must not read as
	// evidence that silence was proven.
	if report.Metrics["anti_fluff_silence_rate"] != 1 {
		t.Fatalf("silence rate = %v", report.Metrics["anti_fluff_silence_rate"])
	}
}

func TestEvalPromptOverridesRequireLive(t *testing.T) {
	prompt := filepath.Join(t.TempDir(), "stage2.md")
	if err := os.WriteFile(prompt, []byte("ablated"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := runCLI(t, "eval", "--stage2-prompt", prompt)
	if err == nil || !strings.Contains(err.Error(), "pass --live") {
		t.Fatalf("mock mode accepted a prompt override: %v", err)
	}
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestEvalPromptOverrideMissingFileExitsTwo(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.md")
	_, _, err := runCLI(t, "eval", "--live", "--stage2-prompt", missing)
	if err == nil || !strings.Contains(err.Error(), "read stage2 prompt override") {
		t.Fatalf("missing override was not rejected before the run: %v", err)
	}
	if code := exitCode(err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

// The live eval is the only place a prompt ablation can mean anything. This test
// uses a local OpenAI-compatible stub, so it proves the exact bytes reaching the
// gateway without spending money or depending on a model's cooperation.
func TestEvalLiveSendsPromptOverridesAndRecordsTheirHashes(t *testing.T) {
	casesRaw, _, err := golden.EmbeddedSet()
	if err != nil {
		t.Fatalf("EmbeddedSet: %v", err)
	}
	cases, err := golden.ParseCases(casesRaw)
	if err != nil {
		t.Fatalf("ParseCases: %v", err)
	}
	var positive golden.Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			positive = c
			break
		}
	}
	if positive.CaseID == "" {
		t.Fatal("pos_01 missing from embedded golden set")
	}

	var mu sync.Mutex
	var systems []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &request); err != nil || len(request.Messages) == 0 {
			t.Errorf("bad completion request: %v\n%s", err, body)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		systems = append(systems, request.Messages[0].Content)
		call := len(systems)
		mu.Unlock()

		content := positive.MockStage1
		if call == 2 {
			content = positive.MockStage2
		}
		if call > 2 {
			t.Errorf("unexpected extra completion call %d", call)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		reply := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": string(content)}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	defer server.Close()

	home := setupHome(t)
	pointGateways(t, home, server.URL+"/v1")
	dir := t.TempDir()
	emptyStage1 := filepath.Join(dir, "empty-stage1.md")
	if err := os.WriteFile(emptyStage1, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stage2Text := "custom collision ablation arm"
	stage2Path := filepath.Join(dir, "stage2.md")
	if err := os.WriteFile(stage2Path, []byte(stage2Text), 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := runCLI(t, "eval", "--live", "--case", "pos_01", "--stage1-prompt", emptyStage1, "--stage2-prompt", stage2Path, "--json")
	if err != nil {
		t.Fatalf("live eval with overrides: %v\n%s%s", err, out, errOut)
	}
	mu.Lock()
	gotSystems := append([]string(nil), systems...)
	mu.Unlock()
	if len(gotSystems) != 2 {
		t.Fatalf("completion calls = %d, want 2", len(gotSystems))
	}
	if gotSystems[0] != "" {
		t.Fatalf("empty stage 1 prompt was replaced or padded (%d bytes)", len(gotSystems[0]))
	}
	if gotSystems[1] != stage2Text {
		t.Fatalf("stage 2 prompt = %q, want override", gotSystems[1])
	}

	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out)
	}
	if report.PromptOverrides["stage1"].Bytes != 0 || report.PromptOverrides["stage1"].SHA256 != fmt.Sprintf("%x", sha256.Sum256(nil)) {
		t.Fatalf("stage 1 provenance = %+v", report.PromptOverrides["stage1"])
	}
	wantStage2SHA := fmt.Sprintf("%x", sha256.Sum256([]byte(stage2Text)))
	if report.PromptOverrides["stage2"].Bytes != len(stage2Text) || report.PromptOverrides["stage2"].SHA256 != wantStage2SHA {
		t.Fatalf("stage 2 provenance = %+v", report.PromptOverrides["stage2"])
	}

	if report.Usage.Calls != 2 || report.Usage.InTokens != 20 || report.Usage.OutTokens != 10 || !report.Usage.CostKnown {
		t.Fatalf("report usage = %+v", report.Usage)
	}
	if len(report.Results) != 1 || report.Results[0].Usage.Calls != 2 || report.Results[0].Usage.InTokens != 20 {
		t.Fatalf("case usage missing or wrong: %+v", report.Results)
	}
}

func TestEvalFixedStage1KeepsExtractionOffTheGateway(t *testing.T) {
	casesRaw, _, err := golden.EmbeddedSet()
	if err != nil {
		t.Fatalf("EmbeddedSet: %v", err)
	}
	cases, err := golden.ParseCases(casesRaw)
	if err != nil {
		t.Fatalf("ParseCases: %v", err)
	}
	var positive golden.Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			positive = c
			break
		}
	}
	if positive.CaseID == "" {
		t.Fatal("pos_01 missing from embedded golden set")
	}

	var mu sync.Mutex
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reply := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": string(positive.MockStage2)}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	defer server.Close()

	home := setupHome(t)
	pointGateways(t, home, server.URL+"/v1")
	out, errOut, err := runCLI(t, "eval", "--live", "--fixed-stage1", "--case", "pos_01", "--json")
	if err != nil {
		t.Fatalf("fixed-stage1 live eval: %v\n%s%s", err, out, errOut)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("completion calls = %d, want only the live stage 2 call", gotCalls)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out)
	}
	if report.Usage.Calls != 1 || len(report.Results) != 1 || !report.Results[0].Passed {
		t.Fatalf("fixed-stage1 report = usage %+v results %+v", report.Usage, report.Results)
	}

	_, _, err = runCLI(t, "eval", "--fixed-stage1", "--case", "pos_01")
	if err == nil || !strings.Contains(err.Error(), "--fixed-stage1") {
		t.Fatalf("fixed-stage1 without --live was not rejected: %v", err)
	}
}

func TestEvalMaxSkillTokensReachesLiveStage2Payload(t *testing.T) {
	casesRaw, _, err := golden.EmbeddedSet()
	if err != nil {
		t.Fatalf("EmbeddedSet: %v", err)
	}
	cases, err := golden.ParseCases(casesRaw)
	if err != nil {
		t.Fatalf("ParseCases: %v", err)
	}
	var positive golden.Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			positive = c
			break
		}
	}
	if positive.CaseID == "" {
		t.Fatal("pos_01 missing from embedded golden set")
	}

	var mu sync.Mutex
	budgets := []float64{}
	localTokensSeen := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &request); err != nil || len(request.Messages) < 2 {
			t.Errorf("bad completion request: %v\n%s", err, body)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &payload); err != nil {
			t.Errorf("stage 2 payload is not JSON: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		budget, _ := payload["skill_token_budget"].(float64)
		sawLocalTokens := false
		if skills, ok := payload["skills"].([]any); ok {
			for _, raw := range skills {
				if skillView, ok := raw.(map[string]any); ok {
					if tokens, ok := skillView["local_tokens"].(float64); ok && tokens > 0 {
						sawLocalTokens = true
					}
				}
			}
		}
		mu.Lock()
		budgets = append(budgets, budget)
		localTokensSeen = localTokensSeen || sawLocalTokens
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		reply := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": string(positive.MockStage2)}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	defer server.Close()

	home := setupHome(t)
	pointGateways(t, home, server.URL+"/v1")
	out, errOut, err := runCLI(t, "eval", "--live", "--fixed-stage1", "--case", "pos_01", "--max-skill-tokens", "123", "--json")
	if err == nil || !strings.Contains(err.Error(), "golden gate failed") {
		t.Fatalf("the tightened skill budget should reject the growing patch: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, "over_budget_growth") {
		t.Fatalf("report does not show the tightened budget rejection:\n%s", out)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out)
	}
	if report.MaxSkillTokens != 123 {
		t.Fatalf("report max_skill_tokens = %d, want 123", report.MaxSkillTokens)
	}
	mu.Lock()
	gotBudgets := append([]float64(nil), budgets...)
	sawLocalTokens := localTokensSeen
	mu.Unlock()
	if len(gotBudgets) != 1 || gotBudgets[0] != 123 {
		t.Fatalf("stage 2 skill_token_budget values = %v, want [123]", gotBudgets)
	}
	if !sawLocalTokens {
		t.Fatal("stage 2 payload did not expose per-skill local_tokens")
	}

	_, _, err = runCLI(t, "eval", "--max-skill-tokens", "-1")
	if err == nil || !strings.Contains(err.Error(), "--max-skill-tokens") {
		t.Fatalf("negative max-skill-tokens was not rejected: %v", err)
	}
}

func TestEvalLiveObeysTheConfiguredTokenBudget(t *testing.T) {
	home := setupHome(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a call reached the gateway after the token budget should have refused it")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	pointGateways(t, home, server.URL+"/v1")

	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	tightened := strings.Replace(string(raw), "max_tokens_per_run: 150000", "max_tokens_per_run: 1", 1)
	if tightened == string(raw) {
		t.Fatal("fixture did not find the default token budget")
	}
	if err := os.WriteFile(path, []byte(tightened), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, errOut, err := runCLI(t, "eval", "--live", "--case", "pos_01", "--json")
	if err == nil || !strings.Contains(err.Error(), "max_tokens_per_run=1") {
		t.Fatalf("live eval did not enforce the configured token budget: %v\n%s%s", err, out, errOut)
	}
}

func TestEvalRejectsAnUnknownBucket(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--bucket", "nope")
	if err == nil || !strings.Contains(err.Error(), `no case in bucket "nope"`) {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

func TestEvalCaseSelectorNarrowsAndRejectsUnknownIDs(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--case", "pos_01,pos_03")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	if !strings.Contains(out, "positive:2/2") || !strings.Contains(out, "total:2") {
		t.Fatalf("selector did not narrow the set:\n%s", out)
	}
	_, _, err = runCLI(t, "eval", "--case", "pos_01,nope")
	if err == nil || !strings.Contains(err.Error(), "unknown case id") {
		t.Fatalf("unknown id accepted: %v", err)
	}
}
