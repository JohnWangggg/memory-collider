package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// stubGateway answers one OpenAI-compatible completion and records the bearer token
// it received, so a test can prove what actually left the process.
func stubGateway(t *testing.T, reply string, seen *[]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = append(*seen, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("encode: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func gatewayFor(server *httptest.Server, isLocal bool) config.Gateway {
	return config.Gateway{
		Provider:   "openai_compatible",
		BaseURL:    server.URL,
		APIKey:     "local",
		Model:      "stub",
		IsLocal:    isLocal,
		TimeoutSec: 5,
		PricingPer1M: config.Pricing{
			Input:  3.0,
			Output: 15.0,
		},
	}
}

func TestPrivacyGateBlocksRemoteCallForFailClosedSpace(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	client := New("remote", gatewayFor(server, false), []string{"secret-space"})

	_, err := client.CompleteJSON(context.Background(), "prompt", `{"x":1}`, "secret-space")
	if !errors.Is(err, ErrPrivacy) {
		t.Fatalf("err = %v, want ErrPrivacy", err)
	}
	if len(seen) != 0 {
		t.Fatalf("a fail-closed space reached the network: %v", seen)
	}

	// The same space on a local gateway is fine: fail-closed means no egress, not
	// no analysis.
	local := New("local", gatewayFor(server, true), []string{"secret-space"})
	if _, err := local.CompleteJSON(context.Background(), "prompt", `{"x":1}`, "secret-space"); err != nil {
		t.Fatalf("local gateway refused a fail-closed space: %v", err)
	}
}

func TestBudgetGateStopsBeforeTheOverspendingCall(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	client := New("local", gatewayFor(server, true), nil)
	// 1000 + 400/4 = 1100 estimated prompt tokens against a 2000 allowance.
	client.SetBudget(Budget{MaxTokensPerRun: 2000})

	payload := strings.Repeat("x", 400)
	if _, err := client.CompleteJSON(context.Background(), "prompt", payload, "default"); err != nil {
		t.Fatalf("first call should fit: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("calls = %d, want 1", len(seen))
	}
}

func TestBudgetGateRefusesUpFront(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	client := New("remote", gatewayFor(server, false), nil)
	client.SetBudget(Budget{MaxTokensPerRun: 10})

	_, err := client.CompleteJSON(context.Background(), "prompt", strings.Repeat("y", 4000), "default")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v, want ErrBudget", err)
	}
	if len(seen) != 0 {
		t.Fatalf("an over-budget call reached the network: %v", seen)
	}
}

func TestCostBudgetAppliesToRemoteOnly(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	payload := strings.Repeat("z", 3000)

	remote := New("remote", gatewayFor(server, false), nil)
	remote.SetBudget(Budget{MaxRemoteCostUSD: 0.0001})
	if _, err := remote.CompleteJSON(context.Background(), "prompt", payload, "default"); !errors.Is(err, ErrBudget) {
		t.Fatalf("remote err = %v, want ErrBudget", err)
	}

	// A local gateway costs nothing, so a dollar budget must not stop it.
	local := New("local", gatewayFor(server, true), nil)
	local.SetBudget(Budget{MaxRemoteCostUSD: 0.0001})
	if _, err := local.CompleteJSON(context.Background(), "prompt", payload, "default"); err != nil {
		t.Fatalf("local gateway hit a money budget: %v", err)
	}
}

func TestUnsetEnvKeyFailsBeforeTheNetwork(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	gw := gatewayFor(server, false)
	gw.APIKey = "${MEMORY_COLLIDER_TEST_UNSET_KEY}"
	client := New("remote", gw, nil)

	_, err := client.CompleteJSON(context.Background(), "prompt", `{}`, "default")
	if err == nil || !strings.Contains(err.Error(), "MEMORY_COLLIDER_TEST_UNSET_KEY is unset") {
		t.Fatalf("err = %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("a call with an unresolved key reached the network: %v", seen)
	}
}

func TestEnvKeyIsExpandedIntoTheHeaderNotTheConfig(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	t.Setenv("MEMORY_COLLIDER_TEST_KEY", "stub-secret")
	gw := gatewayFor(server, false)
	gw.APIKey = "${MEMORY_COLLIDER_TEST_KEY}"
	client := New("remote", gw, nil)

	if _, err := client.CompleteJSON(context.Background(), "prompt", `{}`, "default"); err != nil {
		t.Fatalf("call: %v", err)
	}
	if len(seen) != 1 || seen[0] != "Bearer stub-secret" {
		t.Fatalf("headers = %v", seen)
	}
	if strings.Contains(client.gateway.APIKey, "stub-secret") {
		t.Fatalf("the resolved key was written back onto the client config: %q", client.gateway.APIKey)
	}
}

func TestExtractJSONObjectAcceptsTheThreeRealShapes(t *testing.T) {
	cases := map[string]string{
		"bare":    `{"a":1}`,
		"fenced":  "```json\n{\"a\":1}\n```",
		"wrapped": "Sure, here you go:\n{\"a\":1}\nHope that helps!",
	}
	for name, reply := range cases {
		object, err := extractJSONObject(reply)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(object) != `{"a":1}` {
			t.Fatalf("%s: object = %s", name, object)
		}
	}
	if _, err := extractJSONObject("no json here"); err == nil {
		t.Fatal("prose without an object must be an error")
	}
}

func TestCostBudgetFailsClosedWhenRemotePricingIsMissing(t *testing.T) {
	var seen []string
	server := stubGateway(t, `{"ok":true}`, &seen)
	gw := gatewayFor(server, false)
	gw.PricingPer1M = config.Pricing{}

	remote := New("remote", gw, nil)
	remote.SetBudget(Budget{MaxRemoteCostUSD: 0.5})
	_, err := remote.CompleteJSON(context.Background(), "prompt", `{}`, "default")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v, want ErrBudget", err)
	}
	if !strings.Contains(err.Error(), "pricing_per_1m") {
		t.Fatalf("the refusal must name the missing pricing: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("an unpriced remote call reached the network: %v", seen)
	}

	tokenOnly := New("remote", gw, nil)
	tokenOnly.SetBudget(Budget{})
	if _, err := tokenOnly.CompleteJSON(context.Background(), "prompt", `{}`, "default"); err != nil {
		t.Fatalf("token-only mode must not demand dollar pricing: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("token-only calls = %d, want 1", len(seen))
	}
	if tokenOnly.UsageReport().CostKnown {
		t.Fatal("an unpriced remote gateway must not report its zero dollars as known cost")
	}
}

func TestUsageReportMarksPricedRemoteAndLocalCostAsKnown(t *testing.T) {
	server := stubGateway(t, `{"ok":true}`, nil)

	remote := New("remote", gatewayFor(server, false), nil)
	if _, err := remote.CompleteJSON(context.Background(), "prompt", `{}`, "default"); err != nil {
		t.Fatalf("remote call: %v", err)
	}
	if !remote.UsageReport().CostKnown || remote.UsageReport().CostUSD == 0 {
		t.Fatalf("priced remote usage = %+v", remote.UsageReport())
	}

	local := New("local", gatewayFor(server, true), nil)
	if _, err := local.CompleteJSON(context.Background(), "prompt", `{}`, "default"); err != nil {
		t.Fatalf("local call: %v", err)
	}
	usage := local.UsageReport()
	if !usage.CostKnown || usage.CostUSD != 0 {
		t.Fatalf("local zero cost is known cost, got %+v", usage)
	}
}

func TestUsageReportMarksCostUnknownWhenGatewayOmitsMeteredUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
	}))
	t.Cleanup(server.Close)

	remote := New("remote", gatewayFor(server, false), nil)
	if _, err := remote.CompleteJSON(context.Background(), "prompt", `{}`, "default"); err != nil {
		t.Fatalf("call: %v", err)
	}
	usage := remote.UsageReport()
	if usage.CostKnown {
		t.Fatalf("a reply without usage cannot produce a known dollar total: %+v", usage)
	}
}

func TestOpenAIRequestForwardsReasoningEffortWhenConfigured(t *testing.T) {
	var seen []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		seen = append(seen, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	withEffort := New("fast", config.Gateway{
		Provider:        "openai_compatible",
		BaseURL:         srv.URL,
		Model:           "group/deepseek",
		IsLocal:         true,
		ReasoningEffort: "LOW",
	}, nil)
	if _, err := withEffort.Call(context.Background(), "sys", "usr", ""); err != nil {
		t.Fatalf("Call with reasoning_effort: %v", err)
	}

	withoutEffort := New("plain", config.Gateway{
		Provider: "openai_compatible",
		BaseURL:  srv.URL,
		Model:    "group/deepseek",
		IsLocal:  true,
	}, nil)
	if _, err := withoutEffort.Call(context.Background(), "sys", "usr", ""); err != nil {
		t.Fatalf("Call without reasoning_effort: %v", err)
	}

	if len(seen) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(seen))
	}
	if got := seen[0]["reasoning_effort"]; got != "low" {
		t.Fatalf("expected reasoning_effort=low, got %#v", got)
	}
	if _, present := seen[1]["reasoning_effort"]; present {
		t.Fatalf("expected reasoning_effort omitted when unset, got %#v", seen[1]["reasoning_effort"])
	}
}
