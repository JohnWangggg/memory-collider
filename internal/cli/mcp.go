package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/appui"
	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

type mcpServer struct {
	home string
	in   io.Reader
	out  io.Writer
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	// Data carries the structured payload a specific error code defines; the
	// protocol-version rejection needs it (supported + requested), and a client
	// retries on that list rather than on the message text.
	Data any `json:"data,omitempty"`
}

func newMcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve a stdio MCP endpoint over the evidence ledgers (read-only by default)",
		Long: "Serve newline-delimited JSON-RPC on stdio. The default tools only read patrol,\n" +
			"trial and audit state. promote_rule and rollback_rule can write, but every call asks\n" +
			"a human on the controlling terminal before touching a rule file.",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			server := &mcpServer{home: home, in: cmd.InOrStdin(), out: cmd.OutOrStdout()}
			return server.serve()
		},
	}
}

func (s *mcpServer) serve() error {
	dec := json.NewDecoder(s.in)
	enc := json.NewEncoder(s.out)
	for {
		var req rpcRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("mcp input: %w", err)
		}
		if req.Method == "" {
			continue
		}
		result, rpcErr := s.handle(req.Method, req.Params)
		if len(req.ID) == 0 {
			continue
		}
		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
		if rpcErr != nil {
			resp.Result = nil
			resp.Error = rpcErr
		}
		if err := enc.Encode(resp); err != nil {
			return fmt.Errorf("mcp output: %w", err)
		}
	}
}

// mcpProtocolVersions are the revisions this server speaks, newest first. The tool
// surface is the same in all three: tools/list, tools/call and the readOnly /
// destructive annotations exist since 2024-11-05, so echoing a client's request is
// honest — nothing that client may rely on is missing here.
//
// The server used to answer one fixed string. The lifecycle says the server
// responds with a version it supports and the client decides whether to continue,
// so a fixed answer makes a newer client read "unsupported" and hang up before the
// first tool call that would have worked.
var mcpProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpModernVersions are the revisions that carry version, identity and capabilities as
// per-request metadata instead of an `initialize` handshake. 2026-07-28 is the current
// one; it is where the specification stopped describing a negotiation and started
// describing a per-request declaration.
var mcpModernVersions = []string{"2026-07-28"}

// mcpRequestProtocolVersion reads the per-request declaration. A modern client puts it
// in params._meta under the specification's reserved key; a legacy client has no such
// field and gets the handshake path.
func mcpRequestProtocolVersion(params json.RawMessage) string {
	if len(params) == 0 {
		return ""
	}
	var envelope struct {
		Meta struct {
			Version string `json:"io.modelcontextprotocol/protocolVersion"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(params, &envelope); err != nil {
		return ""
	}
	return envelope.Meta.Version
}

// mcpSupportsVersion reports whether this server implements a revision, modern or
// legacy. The two lists are separate because they are spoken differently.
func mcpSupportsVersion(version string) bool {
	for _, supported := range mcpModernVersions {
		if version == supported {
			return true
		}
	}
	for _, supported := range mcpProtocolVersions {
		if version == supported {
			return true
		}
	}
	return false
}

// mcpSupportedVersions is the list an error hands back, newest first.
func mcpSupportedVersions() []string {
	out := append([]string{}, mcpModernVersions...)
	return append(out, mcpProtocolVersions...)
}

// negotiateProtocolVersion echoes the client's revision when this server
// implements it, and otherwise answers the newest one it does. An absent or
// unknown request never fails the handshake: the client still decides, and a
// failed initialize leaves it with nothing to decide about.
func negotiateProtocolVersion(requested string) string {
	for _, supported := range mcpProtocolVersions {
		if requested == supported {
			return requested
		}
	}
	return mcpProtocolVersions[0]
}

func (s *mcpServer) handle(method string, params json.RawMessage) (any, *rpcError) {
	// A modern client declares its revision on every request. Answering anyway, in an
	// older revision, is the silent downgrade the specification forbids: the client
	// believes it is speaking 2026-07-28 while the server behaves as 2025-06-18. Say
	// no instead, with the list it can retry on.
	if requested := mcpRequestProtocolVersion(params); requested != "" && !mcpSupportsVersion(requested) {
		return nil, &rpcError{
			Code:    -32022,
			Message: "Unsupported protocol version",
			Data: map[string]any{
				"supported": mcpSupportedVersions(),
				"requested": requested,
			},
		}
	}
	switch method {
	case "initialize":
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &init)
		}
		return map[string]any{
			"protocolVersion": negotiateProtocolVersion(init.ProtocolVersion),
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{"name": "memory-collider", "version": Version},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools()}, nil
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments,omitempty"`
		}
		if len(params) == 0 || json.Unmarshal(params, &call) != nil {
			return nil, &rpcError{Code: -32602, Message: "tools/call params must name a tool"}
		}
		result, err := s.callTool(call.Name, call.Arguments)
		if err != nil {
			return mcpToolError(err), nil
		}
		return result, nil
	case "notifications/initialized", "notifications/cancelled":
		return nil, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + method}
	}
}

func mcpTools() []map[string]any {
	object := func(required []string, props map[string]any) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	}
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return []map[string]any{
		{
			"name":        "install_health",
			"description": "Read the same diagnosis `collider doctor` prints: permissions, config validity, gateways, trace sources, unparseable skills and target paths, with a summary.",
			"inputSchema": object(nil, map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "patrol_status",
			"description": "Read patrol bookkeeping, report inventory and the newest collision report summary.",
			"inputSchema": object(nil, map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "trial_rules",
			"description": "Read trial lifecycle state joined with audit evidence counts.",
			"inputSchema": object(nil, map[string]any{
				"status": map[string]any{"type": "string", "enum": []string{"active", "proposed", "terminal", "all"}, "description": "lifecycle subset; default active"},
			}),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "signal_summary",
			"description": "Read the same aggregate operating picture as the native signal panel: patrol cost/value, trial funnel, verdict trend and skill hotspots.",
			"inputSchema": object(nil, map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "verdicts_query",
			"description": "Query audit verdict rows, newest first.",
			"inputSchema": object(nil, map[string]any{
				"verdict":   map[string]any{"type": "string", "enum": []string{"compliant", "violated", "unobserved"}},
				"skill":     str("case-insensitive substring of the skill or project key"),
				"project":   str("case-insensitive substring of the project path or basename"),
				"rule_hash": str("exact rule hash"),
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "default": 100},
			}),
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "promote_rule",
			"description": "Promote an active trial rule after a human types yes on the controlling terminal.",
			"inputSchema": object([]string{"hash"}, map[string]any{"hash": str("active trial rule hash")}),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false},
		},
		{
			"name":        "rollback_rule",
			"description": "Roll back an active trial rule after a human types yes on the controlling terminal.",
			"inputSchema": object([]string{"hash"}, map[string]any{"hash": str("active trial rule hash")}),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true},
		},
	}
}

func (s *mcpServer) callTool(name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "install_health":
		return s.installHealth()
	case "patrol_status":
		return s.patrolStatus()
	case "trial_rules":
		return s.trialRules(stringArg(args, "status"))
	case "signal_summary":
		return s.signalSummary()
	case "verdicts_query":
		limit := intArg(args, "limit", 100)
		return s.verdictsQuery(stringArg(args, "verdict"), stringArg(args, "skill"), stringArg(args, "project"), stringArg(args, "rule_hash"), limit)
	case "promote_rule":
		return s.resolveRule(stringArg(args, "hash"), trial.Promoted)
	case "rollback_rule":
		return s.resolveRule(stringArg(args, "hash"), trial.RolledBack)
	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func mcpToolResult(v any) (any, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": []map[string]string{{"type": "text", "text": string(data)}},
	}, nil
}

func mcpToolError(err error) any {
	return map[string]any{
		"content": []map[string]string{{"type": "text", "text": err.Error()}},
		"isError": true,
	}
}

func stringArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func intArg(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return fallback
	}
}

// installHealth answers the question an agent would otherwise shell out for. It
// runs the same collection `collider doctor` prints — one implementation, so the
// diagnosis an agent reads is the diagnosis a human reads.
func (s *mcpServer) installHealth() (any, error) {
	checks, _ := collectChecks(s.home)
	document := struct {
		Home    string        `json:"home"`
		Checks  []doctorCheck `json:"checks"`
		Summary doctorSummary `json:"summary"`
	}{Home: s.home}
	for _, c := range checks {
		document.Checks = append(document.Checks, doctorCheck{Name: c.name, Status: c.status, Detail: c.detail})
		switch c.status {
		case "ok":
			document.Summary.OK++
		case "warn":
			document.Summary.Warn++
		case "fail":
			document.Summary.Fail++
		}
	}
	return mcpToolResult(document)
}

func (s *mcpServer) patrolStatus() (any, error) {
	reports, last := lastReport(s.home)
	doc := map[string]any{
		"home":           s.home,
		"reports":        reports,
		"report_dir":     filepath.Join(s.home, "reports"),
		"audit_verdicts": audit.LedgerPath(s.home),
		"trial_ledger":   trial.LedgerPath(s.home),
	}
	if !last.IsZero() {
		doc["last_collision_run"] = last.UTC().Format(time.RFC3339)
	}
	if ts, ok := lastPatrolSuccess(s.home); ok {
		doc["last_patrol_success"] = ts.UTC().Format(time.RFC3339)
		doc["last_patrol_age_hours"] = int(time.Since(ts).Hours())
	}
	if visits := loadRotationVisits(s.home); len(visits) > 0 {
		keys := make([]string, 0, len(visits))
		for key := range visits {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		rows := make([]map[string]string, 0, len(keys))
		for _, key := range keys {
			rows = append(rows, map[string]string{"target": key, "visited_at": visits[key].UTC().Format(time.RFC3339)})
		}
		doc["rotation_visits"] = rows
	}
	if path, err := newestReport(s.home); err == nil {
		doc["newest_report"] = path
		if report, err := collide.LoadReport(path); err == nil {
			doc["newest_report_summary"] = map[string]any{
				"generated_at":     report.GeneratedAt,
				"accepted":         len(report.Accepted),
				"rejected":         len(report.Rejected),
				"recurrences":      len(report.Recurrences),
				"threads_screened": report.Screened,
				"threads_selected": report.Selected,
				"warnings":         report.Warnings,
			}
		}
	} else {
		doc["newest_report_error"] = err.Error()
	}
	return mcpToolResult(doc)
}

func (s *mcpServer) trialRules(status string) (any, error) {
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "proposed" && status != "terminal" && status != "all" {
		return nil, fmt.Errorf("status must be active, proposed, terminal or all")
	}
	rows, err := trial.ReadLedger(s.home)
	if err != nil {
		return nil, err
	}
	state := trial.State(rows)
	verdicts, err := readAuditVerdicts(s.home)
	if err != nil {
		return nil, err
	}
	hashes := make([]string, 0, len(state))
	for hash, row := range state {
		include := status == "all" ||
			(status == "active" && row.Action == trial.Added) ||
			(status == "proposed" && row.Action == trial.Proposed) ||
			(status == "terminal" && row.Action != trial.Added && row.Action != trial.Proposed)
		if include {
			hashes = append(hashes, hash)
		}
	}
	sort.Strings(hashes)
	rules := make([]map[string]any, 0, len(hashes))
	for _, hash := range hashes {
		row := state[hash]
		v := verdicts[hash]
		rules = append(rules, map[string]any{
			"hash": hash, "action": row.Action, "rule_text": row.RuleText,
			"skill": row.Skill, "risk": row.Risk, "source": row.Source, "ts": row.TS, "note": row.Note,
			"evidence": map[string]int{
				"compliant": v[audit.Compliant], "violated": v[audit.Violated], "unobserved": v[audit.Unobserved],
			},
		})
	}
	return mcpToolResult(map[string]any{"status": status, "count": len(rules), "rules": rules})
}

func (s *mcpServer) signalSummary() (any, error) {
	snap := appui.LoadSnapshot(s.home)
	trend := make([]map[string]any, 0, len(snap.Trend))
	for _, point := range snap.Trend {
		trend = append(trend, map[string]any{
			"day": point.Day, "compliant": point.Compliant, "violated": point.Violated, "unobserved": point.Unobserved,
		})
	}
	skills := make([]map[string]any, 0, len(snap.Skills))
	for _, sig := range snap.Skills {
		skills = append(skills, map[string]any{
			"skill": sig.Skill, "label": sig.Label,
			"compliant": sig.Compliant, "violated": sig.Violated, "unobserved": sig.Unobserved,
			"recurrences": sig.Recurrences,
		})
	}
	patrol := map[string]any{
		"runs": snap.Patrol.Runs, "high_value_runs": snap.Patrol.HighValueRuns,
		"collisions": snap.Patrol.Collisions, "recurrences": snap.Patrol.Recurrences,
		"in_tokens": snap.Patrol.InTokens, "out_tokens": snap.Patrol.OutTokens,
		"cost_usd":          snap.Patrol.CostUSD,
		"cost_known_runs":   snap.Patrol.CostKnownRuns,
		"cost_unknown_runs": snap.Patrol.CostUnknownRuns,
		"latest_at":         snap.Patrol.LatestAt,
		"report_window":     30,
	}
	return mcpToolResult(map[string]any{
		"patrol": patrol,
		"trial_funnel": map[string]int{
			"proposed": snap.Funnel.Proposed, "active": snap.Funnel.Active,
			"promoted": snap.Funnel.Promoted, "rolled_back": snap.Funnel.RolledBack,
			"rejected": snap.Funnel.Rejected, "distilled": snap.Funnel.Distilled,
		},
		"verdict_trend":  trend,
		"skill_hotspots": skills,
		"cost_note":      "cost_usd sums only priced usage; cost_unknown_runs counts reports whose dollar cost must not be treated as zero",
	})
}

func (s *mcpServer) verdictsQuery(verdict, skillFilter, projectFilter, hash string, limit int) (any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := audit.LoadLedger(s.home)
	if err != nil {
		return nil, err
	}
	out := make([]audit.LedgerRow, 0, limit)
	skillNeedle := strings.ToLower(skillFilter)
	projectNeedle := strings.ToLower(projectFilter)
	for i := len(rows) - 1; i >= 0 && len(out) < limit; i-- {
		row := rows[i]
		if verdict != "" && row.Verdict != verdict {
			continue
		}
		if hash != "" && row.RuleHash != hash {
			continue
		}
		if skillNeedle != "" && !strings.Contains(strings.ToLower(row.Skill), skillNeedle) {
			continue
		}
		if projectNeedle != "" {
			project := ""
			if strings.HasPrefix(row.Skill, "project:") {
				project = strings.TrimPrefix(row.Skill, "project:")
			}
			if !strings.Contains(strings.ToLower(project), projectNeedle) && !strings.Contains(strings.ToLower(filepath.Base(project)), projectNeedle) {
				continue
			}
		}
		out = append(out, row)
	}
	return mcpToolResult(map[string]any{"count": len(out), "verdicts": out})
}

func (s *mcpServer) resolveRule(hash, action string) (any, error) {
	if hash == "" {
		return nil, fmt.Errorf("hash is required")
	}
	rows, err := trial.ReadLedger(s.home)
	if err != nil {
		return nil, err
	}
	row, ok := trial.State(rows)[hash]
	if !ok || row.Action != trial.Added {
		return nil, fmt.Errorf("no active trial rule with hash %s", hash)
	}
	verb := "promote"
	if action == trial.RolledBack {
		verb = "roll back"
	}
	if !confirmOnTerminal(verb, hash, row.RuleText, row.Skill) {
		return nil, fmt.Errorf("%s refused: no human confirmation on the controlling terminal", action)
	}
	if err := resolveTrialRule(s.home, row, action); err != nil {
		return nil, err
	}
	if err := trial.Append(s.home, trial.Row{Action: action, RuleText: row.RuleText, Skill: row.Skill}); err != nil {
		return nil, err
	}
	return mcpToolResult(map[string]any{"action": action, "hash": hash, "skill": row.Skill, "confirmed": true})
}

func confirmOnTerminal(verb, hash, ruleText, skillFile string) bool {
	input, output, ok := controllingTerminal()
	if !ok {
		return false
	}
	if input == output {
		defer input.Close()
	} else {
		defer input.Close()
		defer output.Close()
	}
	preview := strings.Join(strings.Fields(ruleText), " ")
	if len([]rune(preview)) > 180 {
		preview = string([]rune(preview)[:180]) + "…"
	}
	fmt.Fprintf(output, "\nMemory Collider MCP write request\n")
	fmt.Fprintf(output, "  action: %s\n  hash:   %s\n  skill:  %s\n  rule:   %s\n", verb, hash, skillFile, preview)
	fmt.Fprintf(output, "Type yes to allow this write: ")
	type result struct {
		text string
		err  error
	}
	results := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(input).ReadString('\n')
		results <- result{line, err}
	}()
	select {
	case got := <-results:
		return got.err == nil && strings.EqualFold(strings.TrimSpace(got.text), "yes")
	case <-time.After(terminalConfirmationTimeout):
		// A Windows process without a real console can still open CONIN$ on some
		// runners; waiting forever would turn the safe refusal into a hang. Refuse
		// instead, which is the correct default when no human can answer.
		return false
	}
}

const terminalConfirmationTimeout = 30 * time.Second

// controllingTerminal is replaceable in tests: CI can expose a console input
// handle even when no human terminal exists, and opening it must not hang the
// write-refusal test.
var controllingTerminal = openControllingTerminal

// openControllingTerminal bypasses stdin/stdout because those are the MCP transport.
// On POSIX one file serves both directions; Windows splits console input and output.
func openControllingTerminal() (*os.File, *os.File, bool) {
	if runtime.GOOS == "windows" {
		input, err := os.OpenFile("CONIN$", os.O_RDONLY, 0)
		if err != nil {
			return nil, nil, false
		}
		output, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
		if err != nil {
			input.Close()
			return nil, nil, false
		}
		return input, output, true
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, false
	}
	return tty, tty, true
}
