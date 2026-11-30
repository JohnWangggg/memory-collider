package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// repairGateway answers with replies[i] on call i, repeating the last reply once
// the script runs out, and records the user message of every request so a test can
// prove what the model was actually told on the retry.
func repairGateway(t *testing.T, replies []string, provider string) (*httptest.Server, *[]string) {
	t.Helper()
	var userMessages []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		for _, message := range request.Messages {
			if message.Role == "user" {
				userMessages = append(userMessages, message.Content)
			}
		}

		reply := replies[min(len(userMessages), len(replies))-1]
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
			"content": []map[string]string{{"type": "text", "text": reply}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "input_tokens": 10, "output_tokens": 5},
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("encode: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server, &userMessages
}

func repairGatewayFor(server *httptest.Server, provider string) config.Gateway {
	return config.Gateway{
		Provider:   provider,
		BaseURL:    server.URL,
		APIKey:     "local",
		Model:      "stub",
		IsLocal:    true,
		TimeoutSec: 5,
	}
}

func TestRepairSecondAttemptGetsTheCorrection(t *testing.T) {
	server, userMessages := repairGateway(t, []string{"Sure! Here is the analysis you asked for.", `{"verdict":"ok"}`}, "openai_compatible")
	client := New("local", repairGatewayFor(server, "openai_compatible"), nil)

	object, err := client.CompleteJSON(context.Background(), "prompt", `{"x":1}`, "default")
	if err != nil {
		t.Fatalf("a repaired call must succeed: %v", err)
	}
	if string(object) != `{"verdict":"ok"}` {
		t.Fatalf("object = %s, want the second reply", object)
	}
	if len(*userMessages) != 2 {
		t.Fatalf("calls = %d, want 2", len(*userMessages))
	}
	if (*userMessages)[1] == (*userMessages)[0] {
		t.Fatal("the retry resent the identical payload: the model was never told what failed")
	}
	if !strings.Contains((*userMessages)[1], "was not valid JSON") {
		t.Fatalf("the retry payload carries no repair instruction: %q", (*userMessages)[1])
	}
	if !strings.Contains((*userMessages)[1], "Sure! Here is the analysis") {
		t.Fatalf("the repair does not quote the failed reply: %q", (*userMessages)[1])
	}
	usage := client.UsageReport()
	if usage.Repairs != 1 {
		t.Fatalf("Repairs = %d, want 1", usage.Repairs)
	}
	if usage.Retries != 1 {
		t.Fatalf("Retries = %d, want 1", usage.Retries)
	}
}

func TestRepairStopsAtThreeAttempts(t *testing.T) {
	server, userMessages := repairGateway(t, []string{"prose only, no object here"}, "openai_compatible")
	client := New("local", repairGatewayFor(server, "openai_compatible"), nil)

	if _, err := client.CompleteJSON(context.Background(), "prompt", `{"x":1}`, "default"); err == nil {
		t.Fatal("a gateway that never complies must surface an error")
	}
	if len(*userMessages) != 3 {
		t.Fatalf("calls = %d, want 3 (one attempt plus two repairs)", len(*userMessages))
	}
	usage := client.UsageReport()
	if usage.Repairs != 2 {
		t.Fatalf("Repairs = %d, want 2", usage.Repairs)
	}
	if usage.Retries != 2 {
		t.Fatalf("Retries = %d, want 2", usage.Retries)
	}
	if usage.LastError == "" {
		t.Fatal("LastError must record why the call gave up")
	}
}

// The anthropic body nests the prompt under messages[].content rather than the
// OpenAI shape, so the repair has to reach that field too.
func TestRepairReachesTheAnthropicUserMessage(t *testing.T) {
	server, userMessages := repairGateway(t, []string{"I cannot answer that."}, "anthropic_compatible")
	client := New("local", repairGatewayFor(server, "anthropic_compatible"), nil)

	if _, err := client.CompleteJSON(context.Background(), "prompt", `{"x":1}`, "default"); err == nil {
		t.Fatal("expected the never-complying gateway to fail")
	}
	if len(*userMessages) != 3 {
		t.Fatalf("calls = %d, want 3", len(*userMessages))
	}
	for i, message := range *userMessages {
		if i == 0 {
			if strings.Contains(message, "was not valid JSON") {
				t.Fatalf("the first attempt already carried a repair: %q", message)
			}
			continue
		}
		if !strings.Contains(message, "was not valid JSON") {
			t.Fatalf("attempt %d carries no repair: %q", i+1, message)
		}
		if !strings.HasPrefix(message, `{"x":1}`) {
			t.Fatalf("attempt %d dropped the original payload: %q", i+1, message)
		}
	}
}

func TestRepairSuffixWording(t *testing.T) {
	suffix := repairSuffix("Here you go!", errNoObject{})
	for _, want := range []string{
		"Your previous reply was not valid JSON",
		`"Here you go!"`,
		"exactly one JSON object and nothing else",
		"no prose, no explanation, no markdown code fences",
		"no JSON object found",
	} {
		if !strings.Contains(suffix, want) {
			t.Fatalf("suffix misses %q:\n%s", want, suffix)
		}
	}
}

func TestRepairSuffixTruncatesAndCollapses(t *testing.T) {
	long := strings.Repeat("a", 500)
	suffix := repairSuffix(long, errNoObject{})
	if strings.Contains(suffix, long) {
		t.Fatal("the full reply was quoted instead of a bounded excerpt")
	}
	// The excerpt is capped at 200 runes plus the ellipsis, and quotes never inject
	// a line break that could read as a new instruction.
	quotedStart := strings.Index(suffix, `"`)
	quotedEnd := strings.Index(suffix[quotedStart+1:], `"`)
	if quotedStart < 0 || quotedEnd < 0 {
		t.Fatalf("suffix has no quoted excerpt: %s", suffix)
	}
	quoted := suffix[quotedStart+1 : quotedStart+1+quotedEnd]
	if utf8.RuneCountInString(quoted) != 201 {
		t.Fatalf("excerpt runes = %d, want 201 (200 plus the ellipsis): %q", utf8.RuneCountInString(quoted), quoted)
	}
	if strings.ContainsAny(quoted, "\n\r") {
		t.Fatalf("the excerpt kept a line break: %q", quoted)
	}

	multiline := repairSuffix("line one\nline two\r\nline three", errNoObject{})
	if strings.Contains(multiline, "line one\nline two") {
		t.Fatalf("newlines were not collapsed: %q", multiline)
	}
	if !strings.Contains(multiline, `"line one line two line three"`) {
		t.Fatalf("collapsed excerpt missing: %q", multiline)
	}

	// CJK is cut by rune, never mid-character.
	cjk := repairSuffix(strings.Repeat("汉", 250), errNoObject{})
	if !utf8.ValidString(cjk) {
		t.Fatal("truncation split a multi-byte character")
	}

	empty := repairSuffix("   \n\t", errNoObject{})
	if !strings.Contains(empty, "(empty reply)") {
		t.Fatalf("an empty reply needs a placeholder: %q", empty)
	}
}

// errNoObject mirrors the failure extractJSONObject reports, without depending on
// its exact message.
type errNoObject struct{}

func (errNoObject) Error() string { return "no JSON object found in 12 chars" }
