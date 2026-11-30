package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// replyGateway serves one canned OpenAI-shaped completion, including the
// finish_reason the real gateways send and the old stub ignored.
func replyGateway(t *testing.T, content, finishReason string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"content": content},
				"finish_reason": finishReason,
			}},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("encode: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// TestBudgetTrackerIsSharedAcrossClients is the run-ledger regression. Each client
// used to own a Budget, so Stage 1 and Stage 2 each got the full allowance: a run
// capped at N tokens could spend 2N. One tracker shared by both stages must refuse
// the second client once the first has spent near the cap.
func TestBudgetTrackerIsSharedAcrossClients(t *testing.T) {
	server := replyGateway(t, `{"ok":true}`, "stop")
	stage1 := New("stage1", gatewayFor(server, true), nil)
	stage2 := New("stage2", gatewayFor(server, true), nil)

	tracker := NewBudgetTracker(Budget{MaxTokensPerRun: 2000})
	stage1.SetBudgetTracker(tracker)
	stage2.SetBudgetTracker(tracker)

	payload := strings.Repeat("x", 4000) // ~2000 prompt tokens with the 1000 floor
	if _, err := stage1.CompleteJSON(context.Background(), "system", payload, "default"); err != nil {
		t.Fatalf("the first client should fit the budget: %v", err)
	}
	tokens, _ := tracker.Spent()
	if tokens != 15 {
		t.Fatalf("tracker spent %d tokens, want the first call's 15", tokens)
	}

	_, err := stage2.CompleteJSON(context.Background(), "system", payload, "default")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("the shared budget must refuse the second client, got %v", err)
	}
}

// TestTruncatedReplyIsCountedAndNamed is the truncation regression: finish_reason
// was decoded away, so a reply cut off at max_tokens looked like "the model wrote
// prose" and was retried three times without anyone seeing Truncated or the word.
func TestTruncatedReplyIsCountedAndNamed(t *testing.T) {
	server := replyGateway(t, `{"clusters": [`, "length")
	client := New("stub", gatewayFor(server, true), nil)

	_, err := client.CompleteJSON(context.Background(), "system", `{"x":1}`, "default")
	if err == nil {
		t.Fatal("a truncated reply must not be treated as usable")
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("error does not say truncated: %v", err)
	}
	if !errors.Is(err, errTruncated) {
		t.Fatalf("error is not the truncation sentinel: %v", err)
	}
	if client.Usage.Truncated == 0 {
		t.Fatalf("Usage.Truncated was never incremented: %+v", client.Usage)
	}
	if client.Usage.LastError == "" {
		t.Fatalf("the run cannot diagnose what it never recorded: %+v", client.Usage)
	}
}

// TestIncompleteJSONCountsTruncatedEvenWithoutFinishReason covers the gateways that
// answer with a cut-off object and no stop reason at all: the shape is the signal.
func TestIncompleteJSONCountsTruncatedEvenWithoutFinishReason(t *testing.T) {
	server := replyGateway(t, `{"clusters": [`, "")
	client := New("stub", gatewayFor(server, true), nil)

	_, err := client.CompleteJSON(context.Background(), "system", `{"x":1}`, "default")
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("an unbalanced object must be named truncated: %v", err)
	}
	if client.Usage.Truncated == 0 {
		t.Fatalf("Usage.Truncated = 0: %+v", client.Usage)
	}
}

// TestThinkingPreambleIsStripped covers the reasoning prefixes: phase0 already
// unwrapped them, the shared client did not, so a model that thinks before it
// answers burned both retries on a JSON object it had actually produced.
func TestThinkingPreambleIsStripped(t *testing.T) {
	replies := map[string]string{
		"tag block":       "<thinking>\nweigh the {options}\n</thinking>\n{\"ok\":true}",
		"tag and fence":   "<think>\nplan</think>\n```json\n{\"ok\":true}\n```",
		"marker line":     "[thinking]\nweigh the {options}\n```json\n{\"ok\":true}\n```",
		"thinking prefix": "Thinking: let me check\n{\"ok\":true}",
	}
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			server := replyGateway(t, reply, "stop")
			client := New("stub", gatewayFor(server, true), nil)
			obj, err := client.CompleteJSON(context.Background(), "system", `{"x":1}`, "default")
			if err != nil {
				t.Fatalf("thinking preamble rejected: %v", err)
			}
			if string(obj) != `{"ok":true}` {
				t.Fatalf("object = %s", obj)
			}
			if client.Usage.Truncated != 0 || client.Usage.Retries != 0 {
				t.Fatalf("a recovered reply must not look like a failure: %+v", client.Usage)
			}
		})
	}
}

// TestClientAppliesTheDefaultTimeout: TimeoutSec=0 reached http.Client as "no
// timeout", so a black-holed gateway hung the run instead of failing it.
func TestClientAppliesTheDefaultTimeout(t *testing.T) {
	server := replyGateway(t, `{"ok":true}`, "stop")
	gateway := gatewayFor(server, true)
	gateway.TimeoutSec = 0

	client := New("stub", gateway, nil)
	if want := time.Duration(config.DefaultTimeoutSec) * time.Second; client.http.Timeout != want {
		t.Fatalf("timeout = %v, want the %v default", client.http.Timeout, want)
	}
}
