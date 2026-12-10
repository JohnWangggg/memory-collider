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
	"返工", "重做", "回滚", "撤销", "改一下", "改错", "错了", "漏了", "遗漏", "不对", "重新", "忘了",
}

// extractReworkSpans preserves middle-of-thread rework, error, or revision
// turns that head+tail summarization otherwise drops.
func extractReworkSpans(msgs []trace.Message) []string {
	if len(msgs) == 0 {
		return nil
	}
	const maxSpans = 6
	const maxSpanRunes = 280
	var spans []string
	seen := map[string]bool{}
	for i, m := range msgs {
		isMiddle := i > 0 && i < len(msgs)-1
		if !m.IsError && !isMiddle {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		if !m.IsError && !containsReworkSignal(text) {
			continue
		}
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "msg"
		}
		span := fmt.Sprintf("[%d:%s] %s", i, role, trimExcerpt(text, maxSpanRunes))
		if seen[span] {
			continue
		}
		seen[span] = true
		spans = append(spans, span)
		if len(spans) >= maxSpans {
			break
		}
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

func runNarrowRetro(cmd *cobra.Command, inputChanged bool, inputPath string, useStdin bool, gatewayName string) error {
	flags := cmd.Flags()
	if inputChanged && useStdin {
		return withCode(2, "--input and --stdin are mutually exclusive")
	}
	if inputChanged && inputPath == "" {
		return withCode(2, "--input path must not be empty")
	}
	for _, forbidden := range []string{"graph", "sessions", "upstream", "benchmark", "emit-report"} {
		val, _ := flags.GetString(forbidden)
		if strings.TrimSpace(val) != "" {
			return withCode(2, "--%s cannot be combined with --input/--stdin single-step mode", forbidden)
		}
	}
	asJSON, _ := flags.GetBool("json")
	outPath, _ := flags.GetString("out")

	cfg, home, cfgExists, err := loadConfigOptional(cmd)
	if err != nil {
		return err
	}

	// Read-only project registry check (0 persistent writes).
	if _, projErr := checkProjectsReadOnly(home, []string{projects.Unattributed}, false); projErr != nil {
		return projErr
	}

	redactEngine, err := loadNarrowRedactionEngine(cfg, home)
	if err != nil {
		return err
	}

	sessions, inputKind, sourceCategory, evidenceSources, omitted, omitReasons, err := loadNarrowRetroInput(cmd, inputPath, useStdin)
	if err != nil {
		return err
	}

	// Zero-network preview mode when no explicit --gateway is requested.
	if gatewayName == "" {
		var redactStats redact.Stats
		for _, s := range sessions {
			if redactEngine != nil {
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
		}
		silence := ""
		if len(sessions) == 0 {
			silence = retro.SilenceInsufficientEvidence
		}
		report := retro.Report{
			Mode:             retro.ModeSingleStep,
			Status:           retro.SingleStepStatusPreview,
			SourceCategory:   sourceCategory,
			RubricVersion:    retro.DefaultReworkRubricVersion,
			GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
			Quiet:            true,
			SilenceReason:    silence,
			SessionsAnalyzed: len(sessions),
			Redaction:        redactStats,
			Preview: &retro.SingleStepPreview{
				InputKind:        inputKind,
				SourceCategory:   sourceCategory,
				RubricVersion:    retro.DefaultReworkRubricVersion,
				EvidenceSources:  evidenceSources,
				SelectedSessions: len(sessions),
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
		return writeRetroOutput(cmd, report, outPath, asJSON)
	}

	// Explicit --gateway generation: requires a valid config and a verified
	// local loopback gateway (generic --input/--stdin imports carry no trusted
	// remote project authorization).
	if !cfgExists || cfg == nil {
		return withCode(2, "--gateway %q requires %s (omit --gateway for zero-config local preview)", gatewayName, paths.ConfigFile(home))
	}
	gw, ok := cfg.Gateways[gatewayName]
	if !ok {
		return withCode(2, "unknown gateway %q", gatewayName)
	}
	if remoteGateway(gw) || !isLoopbackBaseURL(gw.BaseURL) {
		return withCode(2, "%s: generic --input/--stdin imports have no verified remote project authorization; use a local loopback gateway or omit --gateway for preview", retro.SilenceBlockedByPrivacy)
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
	return writeRetroOutput(cmd, report, outPath, asJSON)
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
