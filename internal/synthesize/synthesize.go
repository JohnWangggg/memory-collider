// Package synthesize distills cross-project engineering methodologies from a
// Nowledge Mem GraphSnapshot (communities, crystals, and bridge nodes) and
// enforces the Portability & Scope Separation Gate before any candidate can
// reach global canonical skills.
package synthesize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/redact"
)

// Provenance links a synthesized principle back to a specific project/community
// and graph node in the source GraphSnapshot.
type Provenance struct {
	Project     string `json:"project"`
	CommunityID string `json:"community_id,omitempty"`
	CrystalID   string `json:"crystal_id,omitempty"`
	MemoryID    string `json:"memory_id,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
}

// Candidate is one distilled methodology skill proposed by synthesis.
type Candidate struct {
	Slug                   string       `json:"slug"`
	Title                  string       `json:"title"`
	Description            string       `json:"description"`
	Scope                  string       `json:"scope"` // "global" or "project:<id>"
	Tags                   []string     `json:"tags,omitempty"`
	Triggers               []string     `json:"triggers,omitempty"`
	HardChecks             []string     `json:"hard_checks,omitempty"`
	FailureModes           []string     `json:"failure_modes,omitempty"`
	Body                   string       `json:"body,omitempty"`
	Provenance             []Provenance `json:"provenance"`
	Confidence             float64      `json:"confidence,omitempty"`
	DisableModelInvocation bool         `json:"disable_model_invocation,omitempty"`
}

// Rejection records why a raw candidate was excluded from global canonical skills.
type Rejection struct {
	Slug         string       `json:"slug,omitempty"`
	Title        string       `json:"title,omitempty"`
	Reason       string       `json:"reason"`
	Detail       string       `json:"detail"`
	RoutedScope  string       `json:"routed_scope,omitempty"`
	LeakedTokens []string     `json:"leaked_tokens,omitempty"`
	Provenance   []Provenance `json:"provenance,omitempty"`
}

// SnapshotSummary captures high-level counts and degradation status of the
// graph snapshot consumed by synthesis.
type SnapshotSummary struct {
	Communities      int      `json:"communities"`
	Crystals         int      `json:"crystals"`
	Bridges          int      `json:"bridges"`
	Degraded         bool     `json:"degraded"`
	UnsupportedTools []string `json:"unsupported_tools,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

// Report is the structured output of a `collider synthesize` run.
type Report struct {
	SpaceID           string          `json:"space_id"`
	GeneratedAt       string          `json:"generated_at"`
	MinProjects       int             `json:"min_projects"`
	Snapshot          SnapshotSummary `json:"snapshot"`
	Redaction         redact.Stats    `json:"redaction"`
	GlobalCandidates  []Candidate     `json:"global_candidates"`
	ProjectCandidates []Candidate     `json:"project_candidates"`
	Rejected          []Rejection     `json:"rejected"`
	Usage             llm.Usage       `json:"usage,omitempty"`
}

// Options configures a single Run call.
type Options struct {
	MinProjects     int
	KnownProjects   []string
	PrivacySpaces   []string
	Remote          bool
	RedactionEngine *redact.Engine
	ExistingSkills  []string
}

// SystemPrompt instructs the synthesis model to extract only cross-project
// isomorphic engineering methodologies with grounded graph provenance.
const SystemPrompt = `You are Memory Collider's Cross-Project Methodology Synthesizer.

Your job is to inspect a user's Nowledge Mem GraphSnapshot (communities, crystals, and cross-community bridge nodes) and extract ONLY isomorphic engineering principles that genuinely repeat across at least min_projects independent projects or communities.

Hard rules:
1. Global cross-project skills MUST be supported by >= min_projects distinct projects/communities with exact provenance IDs (community_id, crystal_id, or memory_id) copied verbatim from the input snapshot. NEVER invent IDs.
2. Strip ALL project-private nouns from global candidates: no project names, no repo-local or user file paths (/Users/..., src/.../..., internal/.../...), no app/bundle IDs (com.foo.bar), no color hex codes (#RRGGBB), and no product-specific API endpoints or URLs.
3. Preserve concrete, verifiable methodology structure: clear trigger conditions, hard verification checks, and concrete failure modes.
4. If a useful rule only appears in 1 project/community or depends on project-specific paths/APIs/colors/IDs, set its scope to "project:<project-slug>" instead of "global" (or omit it).
5. Avoid duplicating skills already listed in existing_skills unless you are distilling a genuinely distinct cross-project methodology.

Return ONLY a single JSON object matching this schema (no prose outside JSON):
{
  "candidates": [
    {
      "slug": "kebab-case-skill-name",
      "title": "Short human title",
      "description": "Concise trigger-ready description (1-2 sentences, no project names)",
      "scope": "global",
      "tags": ["methodology", "engineering"],
      "triggers": ["When ..."],
      "hard_checks": ["Verify ..."],
      "failure_modes": ["Without this, ..."],
      "confidence": 0.88,
      "disable_model_invocation": false,
      "provenance": [
        {
          "project": "project-or-community-name",
          "community_id": "id-from-snapshot",
          "crystal_id": "id-from-snapshot",
          "evidence": "Brief grounded summary from the crystal/community"
        }
      ]
    }
  ]
}`

type llmPayload struct {
	SpaceID        string            `json:"space_id"`
	MinProjects    int               `json:"min_projects"`
	ExistingSkills []string          `json:"existing_skills,omitempty"`
	Communities    []mem.Community   `json:"communities"`
	Crystals       []mem.Crystal     `json:"crystals"`
	Bridges        []mem.BridgeNode  `json:"bridges"`
	LabeledNodes   []mem.LabeledNode `json:"labeled_nodes,omitempty"`
}

type llmResponse struct {
	Candidates []Candidate `json:"candidates"`
}

// Run executes graph-first cross-project methodology synthesis:
//  1. Enforces fail-closed privacy gate via mem.SendableGraphSnapshot.
//  2. Runs L1/L2 redaction via mem.RedactGraphSnapshot before any LLM call.
//  3. Calls the configured LLM stage to extract candidate principles.
//  4. Enforces the deterministic Portability & Scope Separation Gate.
func Run(ctx context.Context, stage llm.Stage, snap mem.GraphSnapshot, opts Options) (Report, error) {
	if stage == nil {
		return Report{}, errors.New("synthesize: LLM stage is nil")
	}
	minProjects := opts.MinProjects
	if minProjects < 2 {
		minProjects = 2
	}

	// Step 1: Fail-closed privacy gate (never discard the decision).
	safeSnap, allowed := mem.SendableGraphSnapshot(snap, opts.PrivacySpaces, opts.Remote)
	if !allowed {
		return Report{}, fmt.Errorf("%w: space %q is configured as a privacy space and cannot be sent to a remote gateway", llm.ErrPrivacy, snap.SpaceID)
	}

	// Step 2: L1/L2 redaction before any prompt serialization.
	var redactStats redact.Stats
	if opts.RedactionEngine != nil {
		safeSnap = mem.RedactGraphSnapshot(opts.RedactionEngine, safeSnap, &redactStats)
	}

	report := Report{
		SpaceID:     safeSnap.SpaceID,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		MinProjects: minProjects,
		Snapshot: SnapshotSummary{
			Communities:      len(safeSnap.Communities),
			Crystals:         len(safeSnap.Crystals),
			Bridges:          len(safeSnap.Bridges),
			Degraded:         safeSnap.Degraded,
			UnsupportedTools: safeSnap.UnsupportedTools,
			Warnings:         safeSnap.Warnings,
		},
		Redaction:         redactStats,
		GlobalCandidates:  []Candidate{},
		ProjectCandidates: []Candidate{},
		Rejected:          []Rejection{},
	}

	if len(safeSnap.Communities) == 0 && len(safeSnap.Crystals) == 0 && len(safeSnap.Bridges) == 0 {
		return report, nil
	}

	// Step 3: Serialize redacted graph snapshot and call LLM stage.
	payloadBytes, err := json.Marshal(llmPayload{
		SpaceID:        safeSnap.SpaceID,
		MinProjects:    minProjects,
		ExistingSkills: opts.ExistingSkills,
		Communities:    safeSnap.Communities,
		Crystals:       safeSnap.Crystals,
		Bridges:        safeSnap.Bridges,
		LabeledNodes:   safeSnap.LabeledNodes,
	})
	if err != nil {
		return Report{}, fmt.Errorf("marshal synthesis payload: %w", err)
	}

	raw, err := stage.Call(ctx, SystemPrompt, string(payloadBytes), safeSnap.SpaceID)
	if err != nil {
		return Report{}, err
	}
	if reporter, ok := stage.(llm.UsageReporter); ok {
		report.Usage = reporter.UsageReport()
	}

	parsed, err := parseLLMResponse(raw)
	if err != nil {
		return Report{}, fmt.Errorf("parse synthesis response: %w", err)
	}

	// Step 4: Deterministic Portability & Scope Separation Gate.
	global, project, rejected := ApplyGate(parsed.Candidates, safeSnap, GateOptions{
		MinProjects:   minProjects,
		KnownProjects: opts.KnownProjects,
	})
	if global != nil {
		report.GlobalCandidates = global
	}
	if project != nil {
		report.ProjectCandidates = project
	}
	if rejected != nil {
		report.Rejected = rejected
	}
	return report, nil
}

func parseLLMResponse(raw json.RawMessage) (llmResponse, error) {
	cleaned := strings.TrimSpace(string(raw))
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var resp llmResponse
	if err := json.Unmarshal([]byte(cleaned), &resp); err != nil {
		return llmResponse{}, err
	}
	return resp, nil
}

// RenderSkillMarkdown renders a Candidate as a clean canonical SKILL.md with
// valid Agent Skills YAML frontmatter and structured methodology sections.
func RenderSkillMarkdown(c Candidate) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", yamlQuote(c.Slug))
	fmt.Fprintf(&b, "description: %s\n", yamlQuote(c.Description))
	if len(c.Tags) > 0 {
		b.WriteString("tags:\n")
		for _, tag := range c.Tags {
			fmt.Fprintf(&b, "  - %s\n", yamlQuote(tag))
		}
	}
	if c.DisableModelInvocation {
		b.WriteString("disable-model-invocation: true\n")
	}
	b.WriteString("---\n\n")

	fmt.Fprintf(&b, "# %s\n\n", c.Title)
	if c.Body != "" {
		b.WriteString(c.Body)
		b.WriteString("\n\n")
	}
	if len(c.Triggers) > 0 {
		b.WriteString("## When to Apply\n\n")
		for _, item := range c.Triggers {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}
	if len(c.HardChecks) > 0 {
		b.WriteString("## Hard Checks\n\n")
		for _, item := range c.HardChecks {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}
	if len(c.FailureModes) > 0 {
		b.WriteString("## Failure Modes\n\n")
		for _, item := range c.FailureModes {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}
	if len(c.Provenance) > 0 {
		b.WriteString("## Provenance\n\n")
		for _, p := range c.Provenance {
			var refs []string
			if p.CommunityID != "" {
				refs = append(refs, "community:"+p.CommunityID)
			}
			if p.CrystalID != "" {
				refs = append(refs, "crystal:"+p.CrystalID)
			}
			if p.MemoryID != "" {
				refs = append(refs, "memory:"+p.MemoryID)
			}
			label := p.Project
			if label == "" {
				label = "graph-source"
			}
			if len(refs) > 0 {
				fmt.Fprintf(&b, "- **%s** (%s)", label, strings.Join(refs, ", "))
			} else {
				fmt.Fprintf(&b, "- **%s**", label)
			}
			if p.Evidence != "" {
				fmt.Fprintf(&b, ": %s", p.Evidence)
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// FormatMarkdown renders a human-readable Markdown report of a synthesis run.
func FormatMarkdown(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Cross-Project Methodology Synthesis (`%s`)\n\n", r.SpaceID)
	fmt.Fprintf(&b, "- Generated: %s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- Graph snapshot: %d communities, %d crystals, %d bridges",
		r.Snapshot.Communities, r.Snapshot.Crystals, r.Snapshot.Bridges)
	if r.Snapshot.Degraded {
		b.WriteString(" (degraded)")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- Gate: min %d distinct projects/communities; %d global candidate(s), %d project-scoped, %d rejected\n",
		r.MinProjects, len(r.GlobalCandidates), len(r.ProjectCandidates), len(r.Rejected))
	if r.Redaction.Total() > 0 {
		fmt.Fprintf(&b, "- Redaction: %d sensitive span(s) masked before LLM call\n", r.Redaction.Total())
	}
	b.WriteString("\n")

	if len(r.GlobalCandidates) == 0 {
		b.WriteString("## Global Candidates\n\n_None passed the Portability & Scope Separation Gate._\n\n")
	} else {
		b.WriteString("## Global Candidates\n\n")
		for i, c := range r.GlobalCandidates {
			fmt.Fprintf(&b, "### %d. %s (`%s`)\n\n", i+1, c.Title, c.Slug)
			fmt.Fprintf(&b, "%s\n\n", c.Description)
			if len(c.Triggers) > 0 {
				b.WriteString("**Triggers:**\n")
				for _, t := range c.Triggers {
					fmt.Fprintf(&b, "- %s\n", t)
				}
				b.WriteString("\n")
			}
			if len(c.HardChecks) > 0 {
				b.WriteString("**Hard Checks:**\n")
				for _, h := range c.HardChecks {
					fmt.Fprintf(&b, "- %s\n", h)
				}
				b.WriteString("\n")
			}
			if len(c.FailureModes) > 0 {
				b.WriteString("**Failure Modes:**\n")
				for _, f := range c.FailureModes {
					fmt.Fprintf(&b, "- %s\n", f)
				}
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "**Provenance (%d):**\n", len(c.Provenance))
			for _, p := range c.Provenance {
				fmt.Fprintf(&b, "- `%s` (community=%s crystal=%s): %s\n", p.Project, p.CommunityID, p.CrystalID, p.Evidence)
			}
			b.WriteString("\n")
		}
	}

	if len(r.ProjectCandidates) > 0 {
		b.WriteString("## Project-Scoped Candidates (Excluded from Global)\n\n")
		for _, c := range r.ProjectCandidates {
			fmt.Fprintf(&b, "- **%s** (`%s` -> `%s`): %s\n", c.Title, c.Slug, c.Scope, c.Description)
		}
		b.WriteString("\n")
	}

	if len(r.Rejected) > 0 {
		b.WriteString("## Gate Rejections\n\n")
		for _, rej := range r.Rejected {
			fmt.Fprintf(&b, "- `%s` [%s]: %s\n", rej.Slug, rej.Reason, rej.Detail)
		}
		b.WriteString("\n")
	}

	return b.String()
}

func yamlQuote(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", " ")
	return `"` + escaped + `"`
}
