// Package llm talks to the configured gateways and keeps every call inside the
// run's token and money budget (设计规格 FR-6).
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// ErrPrivacy blocks a remote call for a fail-closed space.
var ErrPrivacy = errors.New("privacy gate: remote gateway unavailable for a fail-closed space")

// ErrBudget stops a run that has spent its allowance. It is a hard gate, not a
// warning: an unbounded run on a metered gateway is a bill the user did not agree
// to, and a truncated run is cheaper than a surprise.
var ErrBudget = errors.New("budget gate")

// errTruncated marks a reply the gateway cut off at the output cap. It is wrapped
// into the returned error so the run can say "truncated" in a message a reviewer
// can act on, while errors.Is still distinguishes it from a malformed answer.
var errTruncated = errors.New("reply truncated")

// Client is one gateway.
type Client struct {
	Name    string
	gateway config.Gateway
	http    *http.Client
	// Spaces are the space ids that must never leave the machine.
	Spaces map[string]bool
	// key is the resolved credential. The config only ever holds ${ENV_VAR}, so the
	// secret lives here and never on c.gateway, which may be re-marshalled.
	key string
	// keyErr is set when the configured ${ENV_VAR} reference does not resolve.
	keyErr error
	// Usage accumulates across calls so budgets are enforced.
	Usage Usage
	// usageMissing records a successful reply that omitted metered usage. Without
	// those token counts a priced gateway still cannot produce an honest dollar total.
	usageMissing bool
	// tracker is the run's allowance ledger. Nil means "no budget configured", which
	// is unlimited; a nil tracker is also nil-safe on every method, so checkBudget
	// does not branch on it.
	tracker *BudgetTracker
	// debug receives the exact request body when --debug-unsafe is set. Nil keeps
	// normal logs free of conversation text and payloads (设计规格:498).
	debug io.Writer
}

// Budget is a run's allowance. Both limits are checked before the call that would
// exceed them, so the run stops on the last affordable request.
type Budget struct {
	MaxTokensPerRun  int     `json:"max_tokens_per_run"`
	MaxRemoteCostUSD float64 `json:"max_remote_cost_usd"`
}

// BudgetTracker is one run's allowance, shared by every client that spends it.
//
// A Budget per Client counted Stage 1 and Stage 2 separately, so a run configured
// for max_tokens_per_run=200k could spend 400k — once per stage — while both gates
// reported themselves satisfied. The tracker is the run's single ledger; a client
// that is given one records into it and is refused against it.
type BudgetTracker struct {
	mu     sync.Mutex
	budget Budget
	in     int
	out    int
	cost   float64
}

// NewBudgetTracker starts an empty ledger for one run.
func NewBudgetTracker(budget Budget) *BudgetTracker {
	return &BudgetTracker{budget: budget}
}

// SetBudget replaces the allowance. Nil-safe so a runner can call it unguarded.
func (t *BudgetTracker) SetBudget(budget Budget) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.budget = budget
	t.mu.Unlock()
}

// Spend records what a completed call actually cost.
func (t *BudgetTracker) Spend(in, out int, costUSD float64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.in += in
	t.out += out
	t.cost += costUSD
	t.mu.Unlock()
}

// Spent reports the run-wide totals so far: tokens (in plus out) and money.
func (t *BudgetTracker) Spent() (tokens int, costUSD float64) {
	if t == nil {
		return 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.in + t.out, t.cost
}

// check refuses a call whose prompt alone would cross the allowance.
func (t *BudgetTracker) check(promptTokens int, remote bool, pricing config.Pricing) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.budget.MaxTokensPerRun > 0 {
		spent := t.in + t.out
		if spent+promptTokens > t.budget.MaxTokensPerRun {
			return fmt.Errorf("%w: max_tokens_per_run=%d, spent %d, this call needs ~%d",
				ErrBudget, t.budget.MaxTokensPerRun, spent, promptTokens)
		}
	}
	if t.budget.MaxRemoteCostUSD > 0 && remote {
		if pricing.Input == 0 && pricing.Output == 0 {
			return fmt.Errorf("%w: remote gateway has no pricing_per_1m, so max_remote_cost_usd=%.2f cannot be enforced; add pricing or set the cost budget to 0",
				ErrBudget, t.budget.MaxRemoteCostUSD)
		}
		projected := t.cost + float64(promptTokens)/1e6*pricing.Input
		if projected > t.budget.MaxRemoteCostUSD {
			return fmt.Errorf("%w: max_remote_cost_usd=%.2f, spent $%.4f, this call needs ~$%.4f",
				ErrBudget, t.budget.MaxRemoteCostUSD, t.cost, projected)
		}
	}
	return nil
}

// SetBudget applies a run allowance. Called once per run before the first call.
// SetDebugWriter turns on request-body dumping. The caller is responsible for having
// told the user, and for knowing that masking is law-of-the-land, not a guarantee:
// the body printed is the body sent, which the redactor has already handled.
func (c *Client) SetDebugWriter(w io.Writer) { c.debug = w }

func (c *Client) SetBudget(budget Budget) {
	// A client asked for a budget always gets a ledger of its own unless the runner
	// already handed it the run's shared one. Routing every call through a tracker
	// keeps the two paths below from disagreeing about what "spent" means.
	if c.tracker == nil {
		c.tracker = NewBudgetTracker(budget)
	} else {
		c.tracker.SetBudget(budget)
	}
}

// SetBudgetTracker makes this client spend from a run-wide ledger. Stage 1 and
// Stage 2 are separate clients, and only a shared tracker can see their total.
func (c *Client) SetBudgetTracker(tracker *BudgetTracker) { c.tracker = tracker }

// Tracker exposes the ledger this client spends from, for callers that report what
// a run has left. Nil means no budget was configured.
func (c *Client) Tracker() *BudgetTracker { return c.tracker }

// checkBudget refuses a call that would blow the allowance. The reply size is
// unknown up front, so the estimate is the prompt cost alone: the gate fires one
// call late at worst, which is the affordable side of the error.
func (c *Client) checkBudget(userPayload string) error {
	// The system prompt is fixed and every call carries it, so the budget counts it
	// at a constant 1000 tokens rather than re-measuring it per call.
	promptTokens := 1000 + estimateTokens(userPayload)
	return c.tracker.check(promptTokens, !c.gateway.IsLocal, c.gateway.PricingPer1M)
}

// estimateTokens is a cheap CJK-aware approximation: exact tokenisers differ per
// gateway, and a budget only needs to be right in magnitude.
func estimateTokens(text string) int {
	if text == "" {
		return 0
	}
	cjk, other := 0, 0
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
			continue
		}
		other++
	}
	return cjk + other/4
}

// Usage is what one run cost. Retries counts every repeat attempt; Repairs counts
// only the repeats that carried a correction back to the model, so a user can tell
// "the gateway was flaky" from "the model had to be told twice what JSON means".
type Usage struct {
	Calls     int     `json:"calls"`
	InTokens  int     `json:"in_tokens"`
	OutTokens int     `json:"out_tokens"`
	CostUSD   float64 `json:"cost_usd"`
	// CostKnown says whether CostUSD is a meaningful total rather than the
	// accidental zero produced by an unpriced remote gateway. Reports written
	// before this field existed decode it as false, which is the safe reading.
	CostKnown bool   `json:"cost_known"`
	Retries   int    `json:"retries"`
	Repairs   int    `json:"repairs"`
	Truncated int    `json:"truncated"`
	LastError string `json:"last_error,omitempty"`
}

// New builds a client for a named gateway.
func New(name string, gw config.Gateway, privacySpaces []string) *Client {
	spaces := make(map[string]bool, len(privacySpaces))
	for _, space := range privacySpaces {
		spaces[space] = true
	}
	// Secrets stay in the environment: the config only ever holds ${ENV_VAR}, so
	// expansion happens here and never gets written back to disk.
	key, err := resolveSecret(gw.APIKey)
	// An omitted timeout_sec reaches here as 0, and http.Client's zero timeout means
	// "wait forever": a wedged gateway would hold the run open indefinitely. The
	// configured value still wins; 120s is only the floor when none was written.
	timeout := gw.TimeoutSec
	if timeout <= 0 {
		timeout = config.DefaultTimeoutSec
	}
	return &Client{
		Name:    name,
		gateway: gw,
		http:    &http.Client{Timeout: time.Duration(timeout) * time.Second},
		Spaces:  spaces,
		key:     key,
		keyErr:  err,
	}
}

// SetLoopbackOnly hardens the HTTP client so requests can never leave the
// loopback interface via HTTP proxies, redirects, or DNS rebinding.
func (c *Client) SetLoopbackOnly() {
	if c == nil || c.http == nil {
		return
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid loopback address %q", ErrPrivacy, addr)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("%w: resolve loopback host %q: %v", ErrPrivacy, host, err)
			}
			for _, ip := range ips {
				if !ip.IP.IsLoopback() {
					return nil, fmt.Errorf("%w: host %q resolved to non-loopback IP %s", ErrPrivacy, host, ip.IP.String())
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	c.http.Transport = tr
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error {
		return fmt.Errorf("%w: redirects are disabled for loopback-only gateway", ErrPrivacy)
	}
}

var envRef = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// resolveSecret expands a single ${VAR} reference; any other form is returned as is.
func resolveSecret(raw string) (string, error) {
	match := envRef.FindStringSubmatch(raw)
	if match == nil {
		return raw, nil
	}
	value := os.Getenv(match[1])
	if value == "" {
		return "", fmt.Errorf("gateway key %s is unset", match[1])
	}
	return value, nil
}

// UsageReporter exposes what a stage spent. Not every Stage can account for
// tokens (a test fake cannot), so cost reporting is opt-in.
type UsageReporter interface {
	UsageReport() Usage
}

// UsageReport returns the accumulated spend of this client.
func (c *Client) UsageReport() Usage {
	usage := c.Usage
	// A local gateway honestly costs zero. A remote gateway is honest only when
	// it carries a price; without one its zero dollar total is missing data, not
	// evidence of a free call.
	if c.gateway.IsLocal {
		usage.CostKnown = usage.Calls > 0
	} else {
		usage.CostKnown = usage.Calls > 0 && !c.usageMissing && (c.gateway.PricingPer1M.Input != 0 || c.gateway.PricingPer1M.Output != 0)
	}
	return usage
}

// Stage is one model step. Tests substitute a fake so the pipeline runs offline.
type Stage interface {
	Call(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error)
}

// Call lets *Client satisfy Stage directly.
func (c *Client) Call(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error) {
	return c.CompleteJSON(ctx, systemPrompt, userPayload, spaceID)
}

// IsLocal reports whether this gateway runs on the machine.
// Check reports a configuration problem that would make every call fail.
func (c *Client) Check() error {
	if c.keyErr != nil {
		return fmt.Errorf("gateway %q: %w", c.Name, c.keyErr)
	}
	return nil
}

func (c *Client) IsLocal() bool { return c.gateway.IsLocal }

// Model is the configured model id.
func (c *Client) Model() string { return c.gateway.Model }

// repairSuffix turns a decode failure into an instruction the next attempt can
// act on. A plain resend gives the model no signal, so a model that answered
// prose once answers prose again until the retry ceiling. Quoting back what it
// actually returned is the cheapest correction: it shows the model the exact
// text that failed, without asking it to remember a previous turn it cannot see.
func repairSuffix(previous string, err error) string {
	// Collapse newlines so a quoted reply cannot pose as instructions of its own,
	// and cut on runes so a CJK reply is not left with half a character.
	quoted := strings.Join(strings.Fields(previous), " ")
	if runes := []rune(quoted); len(runes) > 200 {
		quoted = string(runes[:200]) + "…"
	}
	if quoted == "" {
		quoted = "(empty reply)"
	}
	return fmt.Sprintf("\n\nYour previous reply was not valid JSON (%v). "+
		"It began: %q. Reply again with exactly one JSON object and nothing else: "+
		"no prose, no explanation, no markdown code fences.", err, quoted)
}

// CompleteJSON sends one prompt pair and returns the JSON object in the reply.
// Retries cover 429/5xx and malformed JSON, never a privacy violation.
func (c *Client) CompleteJSON(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	if !c.gateway.IsLocal && c.Spaces[spaceID] {
		return nil, fmt.Errorf("%w (space %q, gateway %q)", ErrPrivacy, spaceID, c.Name)
	}
	if err := c.checkBudget(userPayload); err != nil {
		return nil, err
	}

	var lastErr error
	// payload is the base prompt plus, after a decode failure, the correction for
	// the reply that failed. Each repair replaces the previous one rather than
	// stacking, so the prompt stays about the last mistake only.
	payload := userPayload
	for attempt := 0; attempt <= 2; attempt++ {
		if attempt > 0 {
			c.Usage.Retries++
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 800 * time.Millisecond):
			}
		}
		reply, err := c.do(ctx, systemPrompt, payload)
		if err != nil {
			lastErr = err
			var status *statusError
			if errors.As(err, &status) && status.code >= 400 && status.code < 500 && status.code != 429 {
				return nil, err
			}
			continue
		}
		// The cap is the likeliest cause of a broken reply on a long payload, and
		// the one cause a retry cannot fix: say so, and say it with the stop reason
		// the gateway gave rather than a generic parse failure.
		if isTruncated(reply.finishReason) {
			c.Usage.Truncated++
			lastErr = fmt.Errorf("gateway %s returned a %w (finish_reason=%q, %d chars); raise max_output_tokens on the gateway or send a smaller payload",
				c.Name, errTruncated, reply.finishReason, len(reply.text))
			if attempt < 2 {
				payload = userPayload + repairSuffix(reply.text, errTruncated)
				c.Usage.Repairs++
			}
			continue
		}
		obj, err := extractJSONObject(reply.text)
		if err != nil {
			// A gateway that omits finish_reason still cuts mid-object; both signals
			// mean the same thing to the person holding the bill.
			if looksTruncated(reply.text) {
				c.Usage.Truncated++
				lastErr = fmt.Errorf("gateway %s returned an incomplete JSON object: %w (%w)", c.Name, err, errTruncated)
			} else {
				lastErr = fmt.Errorf("gateway %s returned non-JSON: %w", c.Name, err)
			}
			// Only a reply that a further attempt could act on is worth repairing;
			// on the last attempt the correction would never be sent.
			if attempt < 2 {
				payload = userPayload + repairSuffix(reply.text, err)
				c.Usage.Repairs++
			}
			continue
		}
		return obj, nil
	}
	c.Usage.LastError = lastErr.Error()
	return nil, lastErr
}

type statusError struct {
	code int
	body string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("gateway returned HTTP %d: %s", e.code, truncate(e.body, 300))
}

// defaultMaxOutputTokens bounds one completion when the gateway config does
// not. The phase0-era 4096 truncates real stage-1 extractions — and on a
// reasoning model the thinking bills against the same cap before the first
// content token, so the practical ceiling was lower still. The cap exists so a
// runaway generation cannot become an unbounded wait or an unbounded bill.
const defaultMaxOutputTokens = 16384

// outputCap resolves the per-gateway completion cap.
func (c *Client) outputCap() int {
	if c.gateway.MaxOutputTokens > 0 {
		return c.gateway.MaxOutputTokens
	}
	return defaultMaxOutputTokens
}

func (c *Client) do(ctx context.Context, systemPrompt, userPayload string) (replyPayload, error) {
	var (
		url     string
		body    any
		headers = map[string]string{"Content-Type": "application/json"}
	)
	switch c.gateway.Provider {
	case "openai_compatible":
		url = strings.TrimSuffix(c.gateway.BaseURL, "/") + "/chat/completions"
		headers["Authorization"] = "Bearer " + c.key
		reqBody := map[string]any{
			"model":       c.gateway.Model,
			"temperature": 0,
			// A cap, like phase0's 4096: without one a gateway may generate for
			// minutes on a single call, which reads as a hang and bills for it.
			"max_tokens": c.outputCap(),
			"messages": []map[string]string{
				{"role": "system", "content": systemPrompt},
				{"role": "user", "content": userPayload},
			},
			"response_format": map[string]string{"type": "json_object"},
		}
		if effort := strings.ToLower(strings.TrimSpace(c.gateway.ReasoningEffort)); effort != "" {
			reqBody["reasoning_effort"] = effort
		}
		body = reqBody
	case "anthropic_compatible":
		url = strings.TrimSuffix(c.gateway.BaseURL, "/") + "/messages"
		headers["x-api-key"] = c.key
		headers["anthropic-version"] = "2023-06-01"
		body = map[string]any{
			"model":       c.gateway.Model,
			"max_tokens":  c.outputCap(),
			"temperature": 0,
			"system":      systemPrompt,
			"messages":    []map[string]string{{"role": "user", "content": userPayload}},
		}
	default:
		return replyPayload{}, fmt.Errorf("gateway %s: unsupported provider %q", c.Name, c.gateway.Provider)
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return replyPayload{}, err
	}
	if c.debug != nil {
		fmt.Fprintf(c.debug, "--- %s request (%d bytes) ---\n%s\n--- end %s ---\n", c.Name, len(encoded), encoded, c.Name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return replyPayload{}, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	// Gateways that meter per caller (magpie's usage.jsonl keys off the client
	// name) can only attribute cost honestly if we say who we are; the default
	// Go-http-client makes Memory Collider indistinguishable from any other tool.
	req.Header.Set("User-Agent", "memory-collider")

	c.Usage.Calls++
	// A reasoning model over a large extraction can take minutes; silence for
	// that long reads as a hang. The heartbeat writes elapsed time to the debug
	// writer when one is attached — never to stdout, where it would corrupt
	// piped output — and stops with the response.
	done := make(chan struct{})
	go func() {
		started := time.Now()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				// stderr, never stdout: progress belongs to the operator, and a
				// piped report must stay parseable.
				fmt.Fprintf(os.Stderr, "  ... %s still waiting for %s (%ds elapsed)\n",
					c.gateway.Model, c.Name, int(time.Since(started).Seconds()))
			}
		}
	}()
	resp, err := c.http.Do(req)
	close(done)
	if err != nil {
		return replyPayload{}, fmt.Errorf("gateway %s: %w", c.Name, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return replyPayload{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return replyPayload{}, &statusError{code: resp.StatusCode, body: string(raw)}
	}

	reply, err := parseReply(c.gateway.Provider, raw)
	if err != nil {
		return replyPayload{}, err
	}
	if !reply.usageReported {
		c.usageMissing = true
	}
	c.Usage.InTokens += reply.usage.in
	c.Usage.OutTokens += reply.usage.out
	cost := 0.0
	if !c.gateway.IsLocal {
		// A local gateway has no per-token bill; charging one would contradict the
		// budget gate, which ignores cost for local gateways on purpose.
		cost = float64(reply.usage.in)/1e6*c.gateway.PricingPer1M.Input + float64(reply.usage.out)/1e6*c.gateway.PricingPer1M.Output
		c.Usage.CostUSD += cost
	}
	// The per-client Usage answers "what did this stage cost"; the tracker answers
	// "what has this run cost". Both are recorded, once, here.
	c.tracker.Spend(reply.usage.in, reply.usage.out, cost)
	return reply, nil
}

type usageCount struct{ in, out int }

// replyPayload is one decoded completion: the text to parse, what it cost, and why
// the gateway stopped. The stop reason is the difference between "the model wrote
// prose" and "the model was cut off at max_tokens", and only the gateway knows.
type replyPayload struct {
	text          string
	usage         usageCount
	usageReported bool
	finishReason  string
}

// isTruncated reads the stop reason both providers use for the output cap.
func isTruncated(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens":
		return true
	}
	return false
}

// looksTruncated reports a reply that stopped mid-object. More opening than closing
// braces is the signature of a generation the cap interrupted; a gateway that omits
// finish_reason still shows it.
func looksTruncated(text string) bool {
	return strings.Count(text, "{") > strings.Count(text, "}")
}

func parseReply(provider string, raw []byte) (replyPayload, error) {
	switch provider {
	case "openai_compatible":
		var payload struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return replyPayload{}, err
		}
		if len(payload.Choices) == 0 {
			return replyPayload{}, fmt.Errorf("no choices in reply")
		}
		usage := usageCount{}
		if payload.Usage != nil {
			usage = usageCount{payload.Usage.PromptTokens, payload.Usage.CompletionTokens}
		}
		return replyPayload{
			text:          payload.Choices[0].Message.Content,
			usage:         usage,
			usageReported: payload.Usage != nil,
			finishReason:  payload.Choices[0].FinishReason,
		}, nil
	case "anthropic_compatible":
		var payload struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			StopReason string `json:"stop_reason"`
			Usage      *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return replyPayload{}, err
		}
		var sb strings.Builder
		for _, block := range payload.Content {
			if block.Type == "text" {
				sb.WriteString(block.Text)
			}
		}
		if sb.Len() == 0 {
			return replyPayload{}, fmt.Errorf("no text block in reply")
		}
		usage := usageCount{}
		if payload.Usage != nil {
			usage = usageCount{payload.Usage.InputTokens, payload.Usage.OutputTokens}
		}
		return replyPayload{
			text:          sb.String(),
			usage:         usage,
			usageReported: payload.Usage != nil,
			finishReason:  payload.StopReason,
		}, nil
	default:
		return replyPayload{}, fmt.Errorf("unsupported provider %q", provider)
	}
}

var fencedJSON = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*\\})\\s*```")

// Reasoning models put their scratchpad in front of the answer. Two forms are worth
// handling because both were seen in phase0: a <thinking>…</thinking> block, and
// phase0's `[thinking]` / `Thinking:` marker line (phase0/collider_proto/nmem_adapter.py).
var (
	thinkTagBlock = regexp.MustCompile(`(?is)^\s*<think\w*>.*?</think\w*>\s*`)
	thinkMarker   = regexp.MustCompile(`(?i)^\s*(?:\[thinking\]|thinking:)\s*`)
)

// stripThinking removes the reasoning preamble. The tag form has a closing tag, so
// it is cut exactly; the marker form does not, so everything before the first fence
// (or the first brace when there is no fence) is the scratchpad.
func stripThinking(text string) string {
	out := strings.TrimSpace(text)
	for range 4 {
		stripped := strings.TrimSpace(thinkTagBlock.ReplaceAllString(out, ""))
		if stripped == out {
			break
		}
		out = stripped
	}
	if thinkMarker.MatchString(out) {
		rest := out
		switch {
		case strings.Contains(rest, "```"):
			rest = rest[strings.Index(rest, "```"):]
		case strings.Contains(rest, "{"):
			rest = rest[strings.Index(rest, "{"):]
		}
		out = strings.TrimSpace(rest)
	}
	return out
}

// extractJSONObject accepts a bare object, a fenced block, an object wrapped in
// prose, or either shape behind a thinking block: models do all four, and rejecting
// the last three wastes retries.
func extractJSONObject(text string) (json.RawMessage, error) {
	trimmed := stripThinking(text)
	if json.Valid([]byte(trimmed)) && strings.HasPrefix(trimmed, "{") {
		return json.RawMessage(trimmed), nil
	}
	if match := fencedJSON.FindStringSubmatch(trimmed); match != nil {
		if json.Valid([]byte(match[1])) {
			return json.RawMessage(match[1]), nil
		}
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		candidate := trimmed[start : end+1]
		if json.Valid([]byte(candidate)) {
			return json.RawMessage(candidate), nil
		}
	}
	return nil, fmt.Errorf("no JSON object found in %d chars", len(text))
}

func truncate(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
