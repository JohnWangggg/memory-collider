package retro

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/redact"
)

// ModeSingleStep runs the v0.7 narrow single-step workflow upgrade mode on the
// same converged retro.Run core.
const ModeSingleStep = "single_step"

// DefaultReworkRubricVersion pins the built-in short rubric used by the
// Zero-Mem single-step entry so blind trials are traceable and reproducible.
const DefaultReworkRubricVersion = "rework-v1"

// Explicit provenance categories for single-step evidence.
const (
	SourceCategoryPlaintext      = "plaintext"
	SourceCategoryExportedChat   = "exported_chat"
	SourceCategoryReviewFeedback = "review_feedback"
	SourceCategoryRevisionPair   = "revision_pair"
	SourceCategoryUnknown        = "unknown"
)

// Single-step lifecycle states.
const (
	SingleStepStatusPreview = "preview"
	SingleStepStatusCard    = "card"
	SingleStepStatusSilent  = "silent"
)

// Explicit silence reasons for single-step mode.
const (
	SilenceInsufficientEvidence = "insufficient_evidence"
	SilenceBlockedByPrivacy     = "blocked_by_privacy"
	SilenceNoWorthwhileChange   = "no_worthwhile_change"
)

// SingleStepCard is the v0.7 narrow output: at most ONE concrete, verifiable
// step to try once on the next recurring task.
type SingleStepCard struct {
	RubricVersion string            `json:"rubric_version"`
	StepToChange  string            `json:"step_to_change"`
	Why           string            `json:"why"`
	HowToVerify   string            `json:"how_to_verify"`
	RubricAnchor  string            `json:"rubric_anchor"`
	Evidence      []EvidencePointer `json:"evidence"`
	SingleSource  bool              `json:"single_source,omitempty"`
}

// SingleStepPreview describes the exact input scope without sending data to
// any model or echoing raw sensitive text.
type SingleStepPreview struct {
	SourceCategory   string       `json:"source_category"`
	InputKind        string       `json:"input_kind"`
	RubricVersion    string       `json:"rubric_version"`
	EvidenceSources  int          `json:"evidence_sources"`
	SelectedSessions int          `json:"selected_sessions"`
	OmittedItems     int          `json:"omitted_items,omitempty"`
	OmitReasons      []string     `json:"omit_reasons,omitempty"`
	WillSend         bool         `json:"will_send"`
	TargetGateway    string       `json:"target_gateway,omitempty"`
	Redaction        redact.Stats `json:"redaction"`
	SilenceReason    string       `json:"silence_reason,omitempty"`
}

// DefaultReworkRubric returns the version-pinned short rubric used when no
// external benchmark is supplied to single-step mode.
func DefaultReworkRubric() Benchmark {
	return Benchmark{
		Upstream: "builtin",
		Name:     DefaultReworkRubricVersion,
		Body: "# Rework Reduction Rubric (rework-v1)\n\n" +
			"- Confirm scope, acceptance criteria, and key fields before drafting or coding.\n" +
			"- Verify assumptions against actual files, logs, or APIs before proposing or applying changes.\n" +
			"- Add or run a reproducible check before declaring a recurring task complete.\n" +
			"- Review final output against the original checklist to catch omissions before handoff.\n",
	}
}

// SingleStepSystemPrompt instructs the model to emit at most ONE verifiable
// next-step card grounded in verbatim quotes from the supplied materials.
const SingleStepSystemPrompt = `You are Memory Collider's Single-Step Rework Analyst (v0.7).

Your job is to inspect user-authorized real work materials and compare them against the supplied rubric to find AT MOST ONE concrete step worth trying once on the next similar task to reduce rework.

Hard rules:
1. Emit AT MOST ONE card. Never emit a checklist of multiple tips.
2. Every evidence pointer MUST copy an exact "id" from the input sessions AND a VERBATIM substring (>= 6 chars) in "quote" copied directly from that session's summary, excerpt, or rework_spans.
3. "rubric_anchor" MUST be a VERBATIM substring (>= 6 chars) copied directly from the supplied rubric/benchmark body.
4. If the evidence is too thin, ambiguous, or shows no concrete rework cause worth changing, return "card": null and set "silence_reason" to either "insufficient_evidence" or "no_worthwhile_change".
5. Never invent facts or extrapolate beyond the provided text.

Return ONLY a single JSON object (no prose outside JSON):
{
  "card": {
    "step_to_change": "One concrete action to try once next time",
    "why": "Brief explanation linking the observed rework to the rubric",
    "how_to_verify": "Observable signal showing whether trying this step reduced rework",
    "rubric_anchor": "verbatim clause copied from the rubric body",
    "evidence": [
      {"kind": "thread", "id": "exact-session-id", "quote": "verbatim quote from the session"}
    ]
  },
  "silence_reason": ""
}`

type llmSingleStepResponse struct {
	Card          *SingleStepCard `json:"card"`
	SilenceReason string          `json:"silence_reason"`
}

func parseLLMSingleStepResponse(raw json.RawMessage) (llmSingleStepResponse, error) {
	cleaned := strings.TrimSpace(string(raw))
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var resp llmSingleStepResponse
	if err := json.Unmarshal([]byte(cleaned), &resp); err != nil {
		return llmSingleStepResponse{}, err
	}
	return resp, nil
}

// ApplySingleStepGate deterministically verifies the single-step candidate
// against verbatim source quotes and the pinned rubric anchor.
func ApplySingleStepGate(raw llmSingleStepResponse, rubricVersion string, snap mem.GraphSnapshot, sessions []SessionSummary, benchmarks []Benchmark) (*SingleStepCard, string, []DroppedFinding) {
	var dropped []DroppedFinding
	if raw.Card == nil {
		return nil, normalizeSilenceReason(raw.SilenceReason, SilenceNoWorthwhileChange), nil
	}

	card := *raw.Card
	card.RubricVersion = rubricVersion
	card.StepToChange = strings.TrimSpace(card.StepToChange)
	card.Why = strings.TrimSpace(card.Why)
	card.HowToVerify = strings.TrimSpace(card.HowToVerify)
	card.RubricAnchor = strings.TrimSpace(card.RubricAnchor)

	if card.StepToChange == "" || card.Why == "" || card.HowToVerify == "" {
		dropped = append(dropped, DroppedFinding{
			Section: "single_step_card",
			Title:   card.StepToChange,
			Reason:  "incomplete_single_step_card",
			Detail:  "single-step card must specify step_to_change, why, and how_to_verify",
		})
		return nil, SilenceInsufficientEvidence, dropped
	}

	idx := newGroundIndex(snap, sessions, benchmarks, nil)
	if !anchorMatchesBenchmark(rubricVersion, card.RubricAnchor, idx.benchmarks) {
		dropped = append(dropped, DroppedFinding{
			Section: "single_step_card",
			Title:   card.StepToChange,
			Reason:  "ungrounded_rubric_anchor",
			Detail:  fmt.Sprintf("rubric anchor %q was not found in rubric %q", card.RubricAnchor, rubricVersion),
		})
		return nil, SilenceInsufficientEvidence, dropped
	}

	validEvidence, distinctKeys := filterGroundedCitationsStrict(card.Evidence, idx, true)
	if len(distinctKeys) < 1 {
		dropped = append(dropped, DroppedFinding{
			Section: "single_step_card",
			Title:   card.StepToChange,
			Reason:  "ungrounded_verbatim_evidence",
			Detail:  "single-step card requires at least 1 verbatim quote verified against the supplied input",
		})
		return nil, SilenceInsufficientEvidence, dropped
	}

	card.Evidence = validEvidence
	card.SingleSource = len(distinctKeys) == 1
	return &card, "", nil
}

func singleStepStatus(mode, status string) string {
	if mode == ModeSingleStep {
		return status
	}
	return ""
}

func normalizeSilenceReason(raw, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SilenceInsufficientEvidence:
		return SilenceInsufficientEvidence
	case SilenceBlockedByPrivacy:
		return SilenceBlockedByPrivacy
	case SilenceNoWorthwhileChange:
		return SilenceNoWorthwhileChange
	default:
		return fallback
	}
}

func formatSingleStepMarkdown(r Report) string {
	var b strings.Builder
	b.WriteString("# Single-Step Retro\n\n")
	if r.RubricVersion != "" {
		fmt.Fprintf(&b, "- Rubric: `%s`\n", r.RubricVersion)
	}
	if r.Preview != nil {
		p := r.Preview
		fmt.Fprintf(&b, "- Preview only (no model called, 0 persistent writes)\n")
		fmt.Fprintf(&b, "- Input kind: `%s`\n", p.InputKind)
		fmt.Fprintf(&b, "- Evidence sources: %d (selected sessions: %d)\n", p.EvidenceSources, p.SelectedSessions)
		if p.OmittedItems > 0 {
			fmt.Fprintf(&b, "- Omitted: %d (%s)\n", p.OmittedItems, strings.Join(p.OmitReasons, "; "))
		}
		fmt.Fprintf(&b, "- Will send to model: `%v`\n", p.WillSend)
		if p.Redaction.Total() > 0 {
			fmt.Fprintf(&b, "- Redaction: %d sensitive span(s) masked\n", p.Redaction.Total())
		}
		if p.SilenceReason != "" {
			fmt.Fprintf(&b, "- Status: quiet (`%s`)\n", p.SilenceReason)
		}
		b.WriteString("\nPass `--gateway <local-gateway>` to generate a verifiable single-step card without persistent writes.\n")
		return b.String()
	}

	if r.SingleStepCard == nil {
		reason := r.SilenceReason
		if reason == "" {
			reason = SilenceNoWorthwhileChange
		}
		fmt.Fprintf(&b, "- Status: quiet (`%s`)\n", reason)
		if r.Redaction.Total() > 0 {
			fmt.Fprintf(&b, "- Redaction: %d sensitive span(s) masked\n", r.Redaction.Total())
		}
		b.WriteString("\n_No single-step card emitted._\n")
		return b.String()
	}

	c := r.SingleStepCard
	fmt.Fprintf(&b, "## Step To Try Once\n\n%s\n\n", c.StepToChange)
	fmt.Fprintf(&b, "- **Why:** %s\n", c.Why)
	fmt.Fprintf(&b, "- **How to verify:** %s\n", c.HowToVerify)
	fmt.Fprintf(&b, "- **Rubric anchor (`%s`):** \"%s\"\n", c.RubricVersion, c.RubricAnchor)
	if c.SingleSource {
		b.WriteString("- **Scope note:** backed by a single evidence source — suitable for a one-time trial, not a cross-session habit.\n")
	}
	b.WriteString("- **Verbatim evidence:**\n")
	for _, ev := range c.Evidence {
		fmt.Fprintf(&b, "  - `%s:%s` — \"%s\"\n", ev.Kind, ev.ID, ev.Quote)
	}
	return b.String()
}
