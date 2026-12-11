package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/retro"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

const (
	maxNarrowInputBytes = 512 * 1024
	retroInputV1Version = "retro-input/v1"
)

type retroInputV1 struct {
	Version        string                `json:"version"`
	SourceCategory string                `json:"source_category,omitempty"`
	Sessions       []retroInputV1Session `json:"sessions"`
}

type retroInputV1Session struct {
	ThreadID       string          `json:"thread_id"`
	SourceCategory string          `json:"source_category,omitempty"`
	Outcome        string          `json:"outcome,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	Excerpt        string          `json:"excerpt,omitempty"`
	Messages       []trace.Message `json:"messages,omitempty"`
}

var reworkSignals = []string{
	"rework", "redo", "revert", "rollback", "retry", "instead", "actually",
	"wrong", "missed", "missing", "forgot", "oops", "fix ", "fixed ", "failed", "error",
	"bug", "defect", "issue", "panic", "invariant", "unreachable", "redundant", "duplicate",
	"regression", "untested", "requirement", "changes recommended", "changes requested",
	"should ", "avoid ", "breaks", "addressed", "suggestion", "nit", "unused", "stale",
	"返工", "重做", "回滚", "撤销", "改一下", "改错", "错了", "漏了", "遗漏", "不对", "重新", "忘了",
	"缺陷", "冗余", "重复", "未测试", "不变量", "建议修改", "边界",
}

// extractReworkSpans preserves middle-of-thread rework, error, or revision
// turns that head+tail summarization otherwise drops. When at least one error
// or rework signal is present, remaining substantive middle turns are backfilled
// chronologically up to maxSpans so multi-comment review pushback is not truncated.
func extractReworkSpans(msgs []trace.Message) []string {
	if len(msgs) == 0 {
		return nil
	}
	const maxSpans = 10
	const maxSpanRunes = 420
	const minBackfillRunes = 40

	type indexedSpan struct {
		idx  int
		text string
	}
	var primary []indexedSpan
	var backfill []indexedSpan
	seen := map[string]bool{}

	formatSpan := func(i int, m trace.Message) (string, bool) {
		text := strings.TrimSpace(m.Content)
		if text == "" {
			return "", false
		}
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "msg"
		}
		span := fmt.Sprintf("[%d:%s] %s", i, role, trimExcerpt(text, maxSpanRunes))
		if seen[span] {
			return "", false
		}
		seen[span] = true
		return span, true
	}

	for i, m := range msgs {
		isMiddle := i > 0 && i < len(msgs)-1
		if !m.IsError && !isMiddle {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		if m.IsError || containsReworkSignal(text) {
			if span, ok := formatSpan(i, m); ok {
				primary = append(primary, indexedSpan{idx: i, text: span})
			}
		} else if len([]rune(text)) >= minBackfillRunes {
			if span, ok := formatSpan(i, m); ok {
				backfill = append(backfill, indexedSpan{idx: i, text: span})
			}
		}
	}
	if len(primary) == 0 {
		return nil
	}

	chosen := primary
	if len(chosen) > maxSpans {
		chosen = chosen[:maxSpans]
	} else if len(chosen) < maxSpans && len(backfill) > 0 {
		need := maxSpans - len(chosen)
		if need > len(backfill) {
			need = len(backfill)
		}
		chosen = append(chosen, backfill[:need]...)
		sort.Slice(chosen, func(i, j int) bool { return chosen[i].idx < chosen[j].idx })
	}

	spans := make([]string, 0, len(chosen))
	for _, c := range chosen {
		spans = append(spans, c.text)
	}
	return spans
}

func containsReworkSignal(s string) bool {
	lower := strings.ToLower(s)
	for _, sig := range reworkSignals {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

func runNarrowRetro(cmd *cobra.Command) error {
	flags := cmd.Flags()

	// 1. Validate ALL flag combinations BEFORE any config, disk, or network I/O.
	for _, fullOnly := range []string{"graph", "sessions", "emit-report", "space"} {
		if flags.Changed(fullOnly) {
			return withCode(2, "--%s requires --full, --upstream, or --benchmark (single-step mode is the default without them)", fullOnly)
		}
	}
	if flags.Changed("out") {
		return withCode(2, "--out is not allowed in single-step mode (0 persistent writes, stdout only; redirect stdout or pass --full)")
	}

	inputChanged := flags.Changed("input")
	inputPath, _ := flags.GetString("input")
	inputPath = strings.TrimSpace(inputPath)
	useStdin, _ := flags.GetBool("stdin")
	currentProject, _ := flags.GetBool("current-project")
	sourceChanged := flags.Changed("source")
	sourceFlag, _ := flags.GetString("source")
	sourceNorm := strings.ToLower(strings.TrimSpace(sourceFlag))
	gatewayChanged := flags.Changed("gateway")
	gatewayName, _ := flags.GetString("gateway")
	gatewayName = strings.TrimSpace(gatewayName)
	days, _ := flags.GetInt("days")
	asJSON, _ := flags.GetBool("json")

	sourceCount := 0
	if inputChanged {
		sourceCount++
	}
	if useStdin {
		sourceCount++
	}
	if currentProject {
		sourceCount++
	}
	if sourceCount > 1 {
		return withCode(2, "--input, --stdin, and --current-project are mutually exclusive")
	}
	if inputChanged && inputPath == "" {
		return withCode(2, "--input path must not be empty")
	}
	if gatewayChanged && gatewayName == "" {
		return withCode(2, "--gateway must not be empty")
	}
	if currentProject {
		if !sourceChanged || sourceNorm != "opencode" {
			return withCode(2, "--current-project requires --source opencode")
		}
	} else if sourceChanged {
		return withCode(2, "--source in single-step mode requires --current-project --source opencode (or pass --full)")
	}

	// 2. Truly bare `collider retro` (no input source AND no --gateway):
	// never reads config, stdin, local stores, or network; 0 persistent writes.
	if sourceCount == 0 && gatewayName == "" {
		report := buildSingleStepPreviewReport(
			"none",
			retro.SourceCategoryUnknown,
			0, 0, 0,
			[]string{"no input source specified; pass --input <file>, --stdin, or --current-project --source opencode"},
			redact.Stats{},
			retro.SilenceInsufficientEvidence,
		)
		return writeRetroOutput(cmd, report, "", asJSON)
	}

	// 3. Load optional config (fail-closed on broken YAML or enforced team state).
	cfg, home, cfgExists, err := loadConfigOptional(cmd)
	if err != nil {
		return err
	}

	// 4. Validate explicit --gateway privacy BEFORE any input I/O (including stdin)
	// or empty-source short-circuiting so remote/non-loopback gateways always fail
	// closed immediately with blocked_by_privacy (exit 2).
	var gw config.Gateway
	if gatewayName != "" {
		if !cfgExists || cfg == nil {
			return withCode(2, "--gateway %q requires %s (omit --gateway for zero-config local preview)", gatewayName, paths.ConfigFile(home))
		}
		var ok bool
		gw, ok = cfg.Gateways[gatewayName]
		if !ok {
			return withCode(2, "unknown gateway %q", gatewayName)
		}
		if remoteGateway(gw) {
			if isLoopbackBaseURL(gw.BaseURL) {
				return withCode(2, "%s: gateway %q points to loopback but is not marked is_local: true in config.yaml (set is_local: true for a local runner, or omit --gateway for preview)", retro.SilenceBlockedByPrivacy, gatewayName)
			}
			return withCode(2, "%s: single-step mode refuses remote/non-loopback gateways; use a local loopback gateway or omit --gateway for preview", retro.SilenceBlockedByPrivacy)
		}
		if !isLoopbackBaseURL(gw.BaseURL) {
			return withCode(2, "%s: single-step mode refuses remote/non-loopback gateways; use a local loopback gateway or omit --gateway for preview", retro.SilenceBlockedByPrivacy)
		}
	}

	// 5. No input source with a verified local gateway: 0 model calls, honest insufficient_evidence.
	if sourceCount == 0 {
		report := buildSingleStepPreviewReport(
			"none",
			retro.SourceCategoryUnknown,
			0, 0, 0,
			[]string{"no input source specified; pass --input <file>, --stdin, or --current-project --source opencode"},
			redact.Stats{},
			retro.SilenceInsufficientEvidence,
		)
		return writeRetroOutput(cmd, report, "", asJSON)
	}

	// 6. Load redaction engine (never writes anything to disk).
	redactEngine, err := loadNarrowRedactionEngine(cfg, home)
	if err != nil {
		return err
	}

	// 7. Load authorized single-source input.
	var (
		sessions        []retro.SessionSummary
		inputKind       string
		sourceCategory  string
		evidenceSources int
		omitted         int
		omitReasons     []string
	)
	if currentProject {
		sessions, inputKind, sourceCategory, evidenceSources, omitted, omitReasons, err = loadNarrowCurrentProjectOpenCode(cfg, home, days)
	} else {
		// Read-only project registry check (0 persistent writes).
		if _, projErr := checkProjectsReadOnly(home, []string{projects.Unattributed}, false); projErr != nil {
			return projErr
		}
		sessions, inputKind, sourceCategory, evidenceSources, omitted, omitReasons, err = loadNarrowRetroInput(cmd, inputPath, useStdin)
	}
	if err != nil {
		return err
	}

	// 8. Zero-network preview mode when no explicit --gateway is requested.
	if gatewayName == "" {
		redactStats := countPreviewRedaction(redactEngine, sessions)
		silence := ""
		if len(sessions) == 0 {
			silence = retro.SilenceInsufficientEvidence
		}
		report := buildSingleStepPreviewReport(inputKind, sourceCategory, evidenceSources, len(sessions), omitted, omitReasons, redactStats, silence)
		return writeRetroOutput(cmd, report, "", asJSON)
	}

	// 9. No evidence with a verified local gateway => 0 model calls, honest insufficient_evidence.
	if len(sessions) == 0 {
		report := retro.Report{
			Mode:                  retro.ModeSingleStep,
			Status:                retro.SingleStepStatusSilent,
			SourceCategory:        sourceCategory,
			RubricVersion:         retro.DefaultReworkRubricVersion,
			GeneratedAt:           time.Now().UTC().Format(time.RFC3339),
			Quiet:                 true,
			SilenceReason:         retro.SilenceInsufficientEvidence,
			SessionsAnalyzed:      0,
			StructuralGaps:        []retro.StructuralGap{},
			MaturePrinciples:      []retro.MaturePrinciple{},
			StructuralEscalations: []retro.StructuralEscalation{},
			StaleRules:            []retro.StaleRule{},
			FollowUpActions:       []retro.FollowUpAction{},
			Triage:                []retro.TriageEntry{},
			DroppedFindings:       []retro.DroppedFinding{},
		}
		return writeRetroOutput(cmd, report, "", asJSON)
	}

	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})
	llmClient := llm.New(gatewayName, gw, cfg.Routing.PrivacySpaces)
	llmClient.SetBudgetTracker(tracker)
	llmClient.SetLoopbackOnly()

	report, err := retro.Run(cmd.Context(), llmClient, retro.Input{
		Mode:           retro.ModeSingleStep,
		SourceCategory: sourceCategory,
		Sessions:       sessions,
	}, retro.Options{
		PrivacySpaces:   cfg.Routing.PrivacySpaces,
		Remote:          false,
		RedactionEngine: redactEngine,
	})
	if err != nil {
		if errors.Is(err, llm.ErrPrivacy) || errors.Is(err, llm.ErrBudget) || errors.Is(err, retro.ErrAllBenchmarksQuarantined) {
			return withCode(2, "%v", err)
		}
		return withCode(1, "retro: %v", err)
	}
	return writeRetroOutput(cmd, report, "", asJSON)
}

func buildSingleStepPreviewReport(inputKind, sourceCategory string, evidenceSources, selectedSessions, omitted int, omitReasons []string, redactStats redact.Stats, silence string) retro.Report {
	return retro.Report{
		Mode:             retro.ModeSingleStep,
		Status:           retro.SingleStepStatusPreview,
		SourceCategory:   sourceCategory,
		RubricVersion:    retro.DefaultReworkRubricVersion,
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		Quiet:            true,
		SilenceReason:    silence,
		SessionsAnalyzed: selectedSessions,
		Redaction:        redactStats,
		Preview: &retro.SingleStepPreview{
			InputKind:        inputKind,
			SourceCategory:   sourceCategory,
			RubricVersion:    retro.DefaultReworkRubricVersion,
			EvidenceSources:  evidenceSources,
			SelectedSessions: selectedSessions,
			OmittedItems:     omitted,
			OmitReasons:      omitReasons,
			WillSend:         false,
			Redaction:        redactStats,
			SilenceReason:    silence,
		},
		StructuralGaps:        []retro.StructuralGap{},
		MaturePrinciples:      []retro.MaturePrinciple{},
		StructuralEscalations: []retro.StructuralEscalation{},
		StaleRules:            []retro.StaleRule{},
		FollowUpActions:       []retro.FollowUpAction{},
		Triage:                []retro.TriageEntry{},
		DroppedFindings:       []retro.DroppedFinding{},
	}
}

func countPreviewRedaction(redactEngine *redact.Engine, sessions []retro.SessionSummary) redact.Stats {
	var redactStats redact.Stats
	if redactEngine == nil {
		return redactStats
	}
	for _, s := range sessions {
		_, st1 := redactEngine.Redact(s.Summary)
		redactStats.Add(st1)
		if s.Excerpt != "" {
			_, st2 := redactEngine.Redact(s.Excerpt)
			redactStats.Add(st2)
		}
		for _, sp := range s.ReworkSpans {
			_, st3 := redactEngine.Redact(sp)
			redactStats.Add(st3)
		}
	}
	return redactStats
}

func loadNarrowCurrentProjectOpenCode(cfg *config.Config, home string, days int) (sessions []retro.SessionSummary, inputKind string, sourceCategory string, evidenceSources int, omitted int, omitReasons []string, err error) {
	inputKind = "opencode:current-project"
	sourceCategory = retro.SourceCategoryExportedChat

	cwd, err := os.Getwd()
	if err != nil {
		return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "resolve current working directory: %v", err)
	}
	if _, projErr := checkProjectsReadOnly(home, []string{cwd}, false); projErr != nil {
		return nil, inputKind, sourceCategory, 0, 0, nil, projErr
	}

	dbPath := config.Default(home).LocalSources.OpenCode.DBPath
	if cfg != nil && strings.TrimSpace(cfg.LocalSources.OpenCode.DBPath) != "" {
		dbPath = strings.TrimSpace(cfg.LocalSources.OpenCode.DBPath)
	}
	if days <= 0 {
		days = 7
	}
	const maxSessions = 20
	threads, skipped, loadErr := trace.LoadOpenCode(trace.OpenCodeOptions{
		DBPath:      dbPath,
		Days:        days,
		Limit:       maxSessions,
		MinMessages: 1,
		MaxMessages: 40,
		ProjectDir:  cwd,
		NoSidecar:   true,
	})
	if loadErr != nil {
		return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "read opencode current-project sessions: %v", loadErr)
	}
	if len(skipped) > 0 {
		omitted += len(skipped)
		omitReasons = append(omitReasons, "skipped_unparseable_opencode_session")
	}
	if len(threads) == 0 {
		return nil, inputKind, sourceCategory, 0, omitted, omitReasons, nil
	}
	threads, _ = trace.Dedupe(threads)
	sessions = make([]retro.SessionSummary, 0, len(threads))
	for i, th := range threads {
		sum := summarizeThreadForRetro(th)
		// Assign opaque internal IDs and drop raw filesystem paths so untrusted
		// metadata never bypasses redaction or leaks in preview/output.
		sum.ThreadID = fmt.Sprintf("opencode-session-%d", i+1)
		sum.Project = ""
		sum.SpaceID = ""
		sum.Outcome = normalizeNarrowOutcome(sum.Outcome)
		sessions = append(sessions, sum)
	}
	return sessions, inputKind, sourceCategory, len(sessions), omitted, omitReasons, nil
}

func writeRetroOutput(cmd *cobra.Command, report retro.Report, outPath string, asJSON bool) error {
	mdReport := retro.FormatMarkdown(report)
	if strings.TrimSpace(outPath) != "" {
		if err := paths.WriteFile(outPath, []byte(mdReport), 0o600); err != nil {
			return withCode(1, "write --out %s: %v", outPath, err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "  report written to %s\n", outPath)
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), report)
	}
	fmt.Fprint(cmd.OutOrStdout(), mdReport)
	return nil
}

func loadNarrowRedactionEngine(cfg *config.Config, home string) (*redact.Engine, error) {
	if cfg != nil && strings.TrimSpace(cfg.Redaction.CustomRulesFile) != "" {
		spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
		if err != nil {
			return nil, withCode(2, "redaction dictionary: %v", err)
		}
		return spaces.Global(), nil
	}
	defaultDict := filepath.Join(home, "redaction.yaml")
	if _, err := os.Stat(defaultDict); err == nil {
		spaces, loadErr := redact.LoadSpaces(defaultDict)
		if loadErr != nil {
			return nil, withCode(2, "redaction dictionary: %v", loadErr)
		}
		return spaces.Global(), nil
	} else if !os.IsNotExist(err) {
		return nil, withCode(2, "inspect %s: %v", defaultDict, err)
	}
	engine, err := redact.New(redact.Options{})
	if err != nil {
		return nil, withCode(2, "init redaction: %v", err)
	}
	return engine, nil
}

func loadNarrowRetroInput(cmd *cobra.Command, inputPath string, useStdin bool) (sessions []retro.SessionSummary, inputKind string, sourceCategory string, evidenceSources int, omitted int, omitReasons []string, err error) {
	sourceCategory = retro.SourceCategoryUnknown
	var raw []byte
	if useStdin {
		inputKind = "stdin"
		limited := io.LimitReader(cmd.InOrStdin(), maxNarrowInputBytes+1)
		raw, err = io.ReadAll(limited)
		if err != nil {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "read --stdin: %v", err)
		}
		if len(raw) > maxNarrowInputBytes {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "--stdin exceeds max size of %d bytes", maxNarrowInputBytes)
		}
	} else {
		inputKind = "file"
		info, statErr := os.Stat(inputPath)
		if statErr != nil {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "stat --input %s: %v", inputPath, statErr)
		}
		if info.IsDir() {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "--input %s is a directory; pass a single file", inputPath)
		}
		if info.Size() > maxNarrowInputBytes {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "--input %s exceeds max size of %d bytes", inputPath, maxNarrowInputBytes)
		}
		raw, err = os.ReadFile(inputPath)
		if err != nil {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "read --input %s: %v", inputPath, err)
		}
	}

	if !utf8.Valid(raw) {
		return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "%s input must be valid UTF-8", inputKind)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, inputKind, retro.SourceCategoryPlaintext, 0, 1, []string{"empty input"}, nil
	}

	if strings.HasPrefix(trimmed, "{") {
		var parsed retroInputV1
		if jerr := json.Unmarshal([]byte(trimmed), &parsed); jerr != nil {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "invalid JSON in %s input: %v", inputKind, jerr)
		}
		if parsed.Version != retroInputV1Version {
			return nil, inputKind, sourceCategory, 0, 0, nil, withCode(2, "unsupported structured input version %q (expected %q)", parsed.Version, retroInputV1Version)
		}
		if len(parsed.Sessions) == 0 {
			return nil, inputKind, normalizeNarrowSourceCategory(parsed.SourceCategory), 0, 1, []string{"no sessions in structured input"}, nil
		}
		sourceCategory = normalizeNarrowSourceCategory(parsed.SourceCategory)
		for i, s := range parsed.Sessions {
			// Always assign opaque internal IDs so untrusted/sensitive raw
			// thread_id strings never bypass redaction or leak in preview/output.
			id := fmt.Sprintf("input-session-%d", i+1)
			if len(s.Messages) > 0 {
				th := trace.Thread{ID: id, Messages: s.Messages}
				sum := summarizeThreadForRetro(th)
				if strings.TrimSpace(s.Outcome) != "" {
					sum.Outcome = normalizeNarrowOutcome(s.Outcome)
				} else if len(sum.ReworkSpans) > 0 && sum.Outcome == "smooth" {
					sum.Outcome = "mixed"
				}
				if strings.TrimSpace(s.Summary) != "" {
					sum.Summary = trimExcerpt(s.Summary, 420)
				}
				if strings.TrimSpace(s.Excerpt) != "" {
					sum.Excerpt = trimExcerpt(s.Excerpt, 420)
				}
				sessions = append(sessions, sum)
				continue
			}
			body := strings.TrimSpace(s.Summary)
			if body == "" {
				body = strings.TrimSpace(s.Excerpt)
			}
			if body == "" {
				omitted++
				omitReasons = append(omitReasons, "empty_session_content")
				continue
			}
			outcome := normalizeNarrowOutcome(s.Outcome)
			sessions = append(sessions, retro.SessionSummary{
				ThreadID: id,
				Outcome:  outcome,
				Summary:  trimExcerpt(body, 600),
				Excerpt:  trimExcerpt(s.Excerpt, 600),
			})
		}
		return sessions, inputKind + ":retro-input/v1", sourceCategory, len(sessions), omitted, omitReasons, nil
	}

	// Unstructured plain text: always counts as ONE single evidence source.
	lines := strings.Split(trimmed, "\n")
	var spans []string
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if containsReworkSignal(t) && len(spans) < 6 {
			spans = append(spans, fmt.Sprintf("[line:%d] %s", i+1, trimExcerpt(t, 280)))
		}
	}
	sessions = []retro.SessionSummary{
		{
			ThreadID:    inputKind + "-1",
			Outcome:     "mixed",
			Summary:     trimExcerpt(trimmed, 800),
			Excerpt:     trimExcerpt(trimmed, 1600),
			ReworkSpans: spans,
		},
	}
	return sessions, inputKind + ":text", retro.SourceCategoryPlaintext, 1, 0, nil, nil
}

func normalizeNarrowSourceCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case retro.SourceCategoryExportedChat, retro.SourceCategoryReviewFeedback, retro.SourceCategoryRevisionPair:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return retro.SourceCategoryUnknown
	}
}

func normalizeNarrowOutcome(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "smooth":
		return "smooth"
	case "friction":
		return "friction"
	default:
		return "mixed"
	}
}

func isLoopbackBaseURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
