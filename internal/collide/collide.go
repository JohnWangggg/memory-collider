// Package collide runs Stage 1 (extract) → Stage 2 (collide) → Stage 2.5 (verify)
// and produces the reviewable report (设计规格 FR-4).
package collide

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/friction"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

//go:embed prompts/stage1_extractor.md
var stage1Prompt string

//go:embed prompts/stage2_collider.md
var stage2Prompt string

// ValidCollisionTypes is the closed set from 设计规格 FR-D2. rule_bloat_prune is
// the v0.2 sixth type (需求规格 §7): the local body already carries the
// rule, but redundancy or contradiction buried it.
var ValidCollisionTypes = map[string]bool{
	"missing_guardrail": true,
	"trigger_mismatch":  true,
	"local_conflict":    true,
	"upstream_upgrade":  true,
	"adopt_upstream":    true,
	"rule_bloat_prune":  true,
}

// ValidProposalTypes is the closed set the gatekeeper and review ledger accept.
// It is the six skill-collision diagnoses plus new_rule. Keeping the two sets
// separate matters: new_rule is not a seventh way to patch a skill, so it must
// not participate in the "every collision type for this skill is muted" test
// that decides whether a skill is worth sending to Stage 2.
// ProjectRulesSkillName is the fixed pseudo-skill name a new_rule proposal
// carries. It is not a real skill and must never resolve through the skill
// catalog; the name exists so ledger, review, filtering and recurrence can use
// the same collision-shaped pipeline as patches.
const ProjectRulesSkillName = "project-rules"

var ValidProposalTypes = map[string]bool{
	"missing_guardrail": true,
	"trigger_mismatch":  true,
	"local_conflict":    true,
	"upstream_upgrade":  true,
	"adopt_upstream":    true,
	"rule_bloat_prune":  true,
	"new_rule":          true,
}

// ValidFrictionCategories is the closed set from Stage 1 plus the audit-derived
// feedback category. rule_violated is never a Stage 1 extraction label: it is
// synthesized locally from verified audit evidence when a still-live rule was
// broken, and keeping it in the same vocabulary lets the rest of the pipeline
// carry it without a parallel schema.
var ValidFrictionCategories = map[string]bool{
	"blind_guessing":       true,
	"tool_error_loop":      true,
	"user_correction":      true,
	"verification_skipped": true,
	"skill_not_triggered":  true,
	"local_rule_conflict":  true,
	"rule_violated":        true,
}

// Evidence points back at the exact quoted friction. Field names follow the
// Stage 1 prompt verbatim (`evidences[].verbatim_quote` and friends): a struct that
// disagrees with the prompt decodes to zero values and silently drops the only
// grounding the gatekeeper can verify.
type Evidence struct {
	SourceAdapter  string `json:"source_adapter,omitempty"`
	ThreadID       string `json:"thread_id"`
	MessageRange   []int  `json:"message_range,omitempty"`
	Timestamp      string `json:"timestamp,omitempty"`
	ToolErrorCount int    `json:"tool_error_count,omitempty"`
	VerbatimQuote  string `json:"verbatim_quote"`
}

// Cluster is one friction cluster from Stage 1.
type Cluster struct {
	ClusterID   string `json:"cluster_id"`
	SpaceID     string `json:"space_id,omitempty"`
	ProjectHint string `json:"project_hint,omitempty"`
	// LocalProjectHint is the trusted working directory recovered from the local
	// thread behind the evidence. It never travels (`json:"-"`): ProjectHint is
	// model-echoed text suitable for the redacted payload, while this field exists
	// only for local routing decisions such as which rules file a new_rule may
	// target. A model must not be able to choose a filesystem destination.
	LocalProjectHint string `json:"-"`
	FrictionCategory string `json:"friction_category"`
	// SkillHint and Tags are not part of the prompt's schema. They stay because a
	// human-maintained fixture may name the skill, but no run depends on them.
	SkillHint   string   `json:"skill_hint,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TechStack   []string `json:"tech_stack,omitempty"`
	Occurrences int      `json:"occurrences,omitempty"`
	Severity    string   `json:"severity,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	// Messages is the conversation this cluster was cut from, attached by the
	// runner for Stage 1.5 recall. It never travels: `json:"-"` keeps the raw
	// transcript out of every payload, while selectCandidates still gets the
	// vocabulary Stage 1 was reading when it named the friction.
	Messages  []string   `json:"-"`
	Evidences []Evidence `json:"evidences"`
	// ViolatedRules is present only on locally synthesized audit-feedback
	// clusters. Stage 1 cannot emit it: it is the verified outcome ledger
	// re-entering the pipeline as evidence for a rewrite.
	ViolatedRules []ViolatedRule `json:"violated_rules,omitempty"`
}

// EvidenceRef is one citation Stage 2 makes back into the Stage 1 clusters. The
// prompt specifies an object here, not a bare string: a `[]string` field makes the
// decoder reject the whole reply (`cannot unmarshal object into Go struct field`).
type EvidenceRef struct {
	ClusterID     string `json:"cluster_id,omitempty"`
	ThreadID      string `json:"thread_id,omitempty"`
	MessageRange  []int  `json:"message_range,omitempty"`
	Timestamp     string `json:"timestamp,omitempty"`
	VerbatimQuote string `json:"verbatim_quote"`
}

// Candidate is one collision from Stage 2.
type Candidate struct {
	SkillName     string `json:"skill_name"`
	CollisionType string `json:"collision_type"`
	// TargetScope is where Stage 2 says the patch belongs ("global" or
	// "project:<id>"). It is a hint the gatekeeper must confirm: a patch may only
	// land in its own skill's scope, so a remote model cannot promote project-only
	// friction into the global layer by writing a scope name.
	TargetScope  string        `json:"target_scope,omitempty"`
	Confidence   float64       `json:"confidence"`
	EvidenceRefs []EvidenceRef `json:"evidence_refs"`
	Rationale    string        `json:"rationale,omitempty"`
	PatchOps     []patch.Op    `json:"patch_ops"`
	// NewRule is present only for collision_type "new_rule". The model writes the
	// rule text; the target path is resolved locally by the gatekeeper, because a
	// remote answer must never be what decides which file on disk collider appends to.
	NewRule *RuleProposal `json:"new_rule,omitempty"`
	// MemActions is what Stage 2 proposes to push into Nowledge Mem. Its SkillID
	// is only a hint: bindings.yaml decides whether the skill is bound, so a model
	// can never point a proposal at someone else's skill id.
	MemActions MemActions `json:"nowledge_mem_actions,omitempty"`
}

// RuleProposal is the behavioural rule Stage 2 asks to write into the project's
// own rules file. Target selection, duplicate/upgrade detection and the final
// file bytes are all derived locally in Stage 2.5; the model supplies text only.
type RuleProposal struct {
	Rule string `json:"rule"`
	// Supersedes is the verbatim textual prefix of the existing rule this
	// proposal replaces (the first 80 characters are more than enough to locate
	// a single-line bullet). The model must not cite a line number: line numbers
	// are meaningless once the rules file was truncated into a prompt excerpt,
	// while a text fragment is a locator the gatekeeper can verify. Empty means
	// the proposal is a fresh addition, not a replacement.
	Supersedes string `json:"supersedes,omitempty"`
	// Scope is "project" (or empty, the default) for a lesson that belongs to one
	// repository, or "global" when Stage 2 judges the lesson universal with
	// cross-project evidence (设计规格 §11). The gatekeeper — never the model —
	// decides what that means on disk: a global scope re-targets the proposal at
	// the user-level rules file and puts the rule text through the purity gate.
	Scope string `json:"scope,omitempty"`
}

// ProjectRoot is the part of scopes.projects Stage 2.5 needs: which configured
// scope owns which filesystem root. The id travels as a scope because every
// downstream consumer already speaks "project:<id>".
type ProjectRoot struct {
	Scope string `json:"scope"`
	Root  string `json:"root"`
}

// MemActions mirrors the prompt's nowledge_mem_actions block.
type MemActions struct {
	SkillID            string        `json:"skill_id,omitempty"`
	ProposeImprovement string        `json:"propose_improvement,omitempty"`
	SuggestCheck       *SuggestCheck `json:"suggest_check,omitempty"`
}

// SuggestCheck is one A/B check to attach to the proposal.
type SuggestCheck struct {
	Task        string `json:"task"`
	MustInclude string `json:"must_include"`
}

// Accepted is a candidate that survived verification.
type Accepted struct {
	// ID is the addressable handle the review screen and `collider apply --id` use.
	// It is derived from the report, not from the model, so a report is stable.
	ID string `json:"id,omitempty"`
	// Severity, Project and UpstreamHash are the Stage 1 facts the reviewer and the
	// ignore ledger need but Stage 2's schema does not carry: the candidate only
	// cites clusters, and these three are answered by the clusters it cites. They
	// are derived (never model-supplied) in (*Gatekeeper).facts, so a Stage 2 reply
	// cannot inflate its own severity or forge an upstream fingerprint.
	Severity     string `json:"severity,omitempty"`
	Project      string `json:"project,omitempty"`
	UpstreamHash string `json:"upstream_hash,omitempty"`
	// FrictionCategory is the Stage 1 label of the friction this patch answers
	// (repeated_tool_failures, self_correction, …). It is recorded with the
	// outcome so a guardrail that fails to hold can be described by the kind of
	// friction it missed, not only by the skill it was written into.
	FrictionCategory string `json:"friction_category,omitempty"`
	// TargetScope is the scope the patch lands in: "global" or "project:<id>".
	// Stage 2 names it (target_scope), but only a configured project may claim it;
	// an unconfigured name falls back to the skill's own scope, so a model cannot
	// invent a scope and have the compiler write into a repository that never
	// opted in.
	TargetScope string `json:"target_scope,omitempty"`
	Candidate
	Upstream string `json:"upstream,omitempty"`
	Path     string `json:"path"`
	BaseHash string `json:"base_hash"`
	// RuleTarget records how a new_rule target was resolved at verification time:
	// "agents_md", "claude_md", "create_agents_md" or "unresolved". A patch has
	// no use for it; a rules-file proposal does, because an empty Path is the
	// difference between "create AGENTS.md" and "a human must choose the file".
	RuleTarget       string `json:"rule_target,omitempty"`
	RuleTargetExists bool   `json:"rule_target_exists,omitempty"`
	// Patched is serialised: `collider apply` writes exactly what a reviewer read in the
	// report, so a model never runs again between review and write.
	Patched string `json:"patched"`
	// Files are reference documents the patch creates alongside the skill body.
	// They travel with the patch because `collider apply` writes them, and a reviewer
	// who only saw the body would approve half a change.
	Files       map[string]string `json:"files,omitempty"`
	Diff        string            `json:"diff"`
	TokensAfter int               `json:"tokens_after"`
	Warnings    []string          `json:"warnings,omitempty"`
}

// RuleUpgrade renders the lineage of a superseding new_rule as the full old
// bullet plus its replacement. The diff is the source of the old text because it
// was generated from the exact verified base; the quoted prefix is only the
// fallback for older or hand-written reports whose diff lacks the line.
func (item Accepted) RuleUpgrade() (oldRule, newRule string, ok bool) {
	if item.CollisionType != "new_rule" || item.NewRule == nil {
		return "", "", false
	}
	prefix := strings.TrimSpace(item.NewRule.Supersedes)
	if prefix == "" {
		return "", "", false
	}
	newRule = strings.TrimSpace(item.NewRule.Rule)
	for _, line := range strings.Split(item.Diff, "\n") {
		if strings.HasPrefix(line, "---") || !strings.HasPrefix(line, "--") {
			continue
		}
		candidate := strings.TrimPrefix(line, "-")
		if strings.HasPrefix(candidate, "- ") && strings.HasPrefix(candidate, prefix) {
			oldRule = candidate
			break
		}
	}
	if oldRule == "" {
		oldRule = prefix
	}
	return oldRule, newRule, true
}

// Rejected is a candidate the gatekeeper refused, with every reason it found.
// Rule and Rationale travel with it because "rejected but visible" is only a
// reviewable promise if the reviewer can see WHAT was rejected: a sparse name
// plus a reason code asks them to re-run the pipeline to answer a question the
// report already knew the answer to.
type Rejected struct {
	SkillName     string   `json:"skill_name"`
	CollisionType string   `json:"collision_type"`
	Confidence    float64  `json:"confidence"`
	Reasons       []string `json:"reasons"`
	Rule          string   `json:"rule,omitempty"`
	Rationale     string   `json:"rationale,omitempty"`
}

// Options shape one run.
type Options struct {
	MinConfidence  float64
	MaxSuggestions int
	MaxSkillTokens int
	TopK           int
	ReplayMessages int
	MinScore       float64
	MaxTraces      int
	Stage1Only     bool
	// FromStage1 reloads clusters from a checkpoint instead of running Stage 1.
	// That is the L4 manual audit path: a human reads the redacted clusters on disk
	// and only then does the remote Stage 2 call happen.
	FromStage1 string
	// WithheldProjects names the confirmed-local projects whose clusters may not
	// reach a remote Stage 2, keyed the way the registry keys them
	// (internal/projects.Key). A resume never reads the threads, and the threads'
	// hints are the only other place the privacy lock can see which project is
	// about to be sent — so on this path the caller has to hand the decision over
	// instead of filtering the clusters itself, which the reload would undo.
	WithheldProjects map[string]bool
	// Constraints are the rulings a human already settled in Nowledge Mem (设计规格
	// FR-2 step 4). Stage 2 is told about them so it does not reopen a decided
	// question, and the gatekeeper refuses a patch that erases one. Empty means the
	// run has no standing policy, not that the lookup should be skipped silently.
	Constraints []Constraint
	// Briefing is what steps 1–3 of the Mem pipeline learned about this space: its
	// instructions, the active Working Memory, the skills Mem already compiled, and
	// its retained crystals. It is context, not a veto: it tells Stage 1 what the
	// user is currently working on and tells Stage 2 which skills already exist, so
	// a proposal can neither ignore the current focus nor duplicate a skill Mem
	// already ships. Empty means the reads were skipped or Mem was unreachable.
	Briefing Briefing
	// Projects are the configured project scopes ("project:<id>"). Stage 2 may
	// only name one of these as a target_scope; anything else is refused, because
	// the compiler has no destination for an invented project.
	Projects []string
	// ProjectRoots carries the filesystem root behind each configured project
	// scope. It is what lets a cluster's project_hint resolve to the repository's
	// AGENTS.md/CLAUDE.md rather than to whatever subdirectory the session happened
	// to start in. Empty means only the hint itself can be used as the root.
	ProjectRoots []ProjectRoot
	// Suppressed answers "is this (skill, collision_type) pair muted by the review
	// ledger?", which is the one question the ledger can answer before Stage 2 runs.
	// The runner asks it twice: before the call, to drop a skill whose every type is
	// muted (so the money is not spent), and after the reply, to move a muted pair
	// into SuppressedByReview instead of Rejected. Nil means the caller wired no
	// ledger — a replay, a test, a `--no-ledger` run — and nothing is filtered here.
	Suppressed func(skill, collisionType string) (bool, string)
	// Recurred maps a lowercased skill name to a note about a guardrail that was
	// already applied for this skill and did not hold. Stage 2 sees it per skill so
	// a second patch on the same surface symptom is refused in favour of a deeper
	// one: the previous patch proved the symptom is not the cause.
	Recurred map[string]string
	// Unobserved maps a lowercased skill name to rules that repeated independent
	// audits never saw exercised. It is attention-cost evidence, not harm evidence:
	// Stage 2 may use it to examine dead weight, and the gatekeeper may treat the
	// audit ledger as the multi-sample corroboration a thread corpus cannot supply.
	Unobserved map[string][]audit.NoiseRule
	// Violations is the violated half of the same outcome lifecycle (E4b): rows
	// from audit_violations.jsonl whose rules still exist re-enter the pipeline as
	// verified evidence. Unlike friction threads they are already adjudicated
	// non-compliance, so they can trigger a run even when the watermark consumed
	// every thread.
	Violations []audit.ViolationRow
	// GlobalRulesPath is the user-level rules file scope=global proposals land in
	// (设计规格 §11). Empty means cross-project promotion is not wired — the payload
	// then carries no global excerpt and the gatekeeper refuses scope=global,
	// because a promotion without a known destination cannot be verified.
	GlobalRulesPath string
}

// projectSet turns the configured scope list into the gatekeeper's lookup.
func projectSet(scopes []string) map[string]bool {
	if len(scopes) == 0 {
		return nil
	}
	out := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		if normalized := config.NormalizeScope(scope); normalized != "global" {
			out[normalized] = true
		}
	}
	return out
}

// Briefing is the read-only half of the five-step pipeline (设计规格 FR-2 steps 1–3
// plus crystals and graph communities). It is deliberately a plain value, not a live
// client: the pipeline must stay a pure function of its inputs so a golden run can
// replay a fixed briefing.
type Briefing struct {
	SpaceID       string
	Instructions  string
	WorkingMemory string
	// Memories is how many memories the space holds, from list_spaces. It is the one
	// number that tells an empty space from an unreachable one.
	Memories       int
	Skills         []BriefingSkill
	Crystals       []string
	CrystalDetails []BriefingCrystal
	Communities    []BriefingCommunity
}

// BriefingSkill is one skill Nowledge Mem already compiled for this user (step 3).
type BriefingSkill struct {
	ID          string
	Name        string
	Description string
}

// BriefingCrystal is a retained knowledge crystal with its body and provenance IDs
// surfaced into Stage 2 collision context alongside mem_skills.
type BriefingCrystal struct {
	ID         string
	Title      string
	Body       string
	UnitType   string
	Importance float64
	SourceIDs  []string
}

// BriefingCommunity is a Louvain knowledge community summary surfaced into Stage 2
// collision context alongside mem_skills.
type BriefingCommunity struct {
	ID          string
	Name        string
	Summary     string
	MemberCount int
}

// Empty reports whether the briefing carries nothing worth sending.
func (b Briefing) Empty() bool {
	return strings.TrimSpace(b.Instructions) == "" && strings.TrimSpace(b.WorkingMemory) == "" &&
		len(b.Skills) == 0 && len(b.Crystals) == 0 &&
		len(b.CrystalDetails) == 0 && len(b.Communities) == 0
}

func (b Briefing) stage2Crystals() []map[string]any {
	if len(b.CrystalDetails) > 0 {
		out := make([]map[string]any, 0, len(b.CrystalDetails))
		for _, c := range b.CrystalDetails {
			row := map[string]any{
				"id":    c.ID,
				"title": c.Title,
				"body":  clipRunes(c.Body, 600),
			}
			if c.UnitType != "" {
				row["unit_type"] = c.UnitType
			}
			if c.Importance > 0 {
				row["importance"] = c.Importance
			}
			if len(c.SourceIDs) > 0 {
				row["source_ids"] = c.SourceIDs
			}
			out = append(out, row)
		}
		return out
	}
	if len(b.Crystals) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(b.Crystals))
	for _, title := range b.Crystals {
		if strings.TrimSpace(title) == "" {
			continue
		}
		out = append(out, map[string]any{"title": title})
	}
	return out
}

func (b Briefing) stage2Communities() []map[string]any {
	if len(b.Communities) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(b.Communities))
	for _, c := range b.Communities {
		out = append(out, map[string]any{
			"id":           c.ID,
			"name":         c.Name,
			"summary":      clipRunes(c.Summary, 400),
			"member_count": c.MemberCount,
		})
	}
	return out
}

func clipRunes(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

// view renders the briefing for a prompt. Every field is present so the model reads a
// stable shape; an empty string is information ("this space has no instructions").
func (b Briefing) view() map[string]any {
	skills := make([]map[string]any, 0, len(b.Skills))
	for _, entry := range b.Skills {
		skills = append(skills, map[string]any{
			"skill_id":    entry.ID,
			"name":        entry.Name,
			"description": entry.Description,
		})
	}
	return map[string]any{
		"space_id":       b.SpaceID,
		"instructions":   b.Instructions,
		"working_memory": b.WorkingMemory,
		"memory_count":   b.Memories,
		"mem_skills":     skills,
		"crystals":       b.Crystals,
	}
}

// Runner is the pipeline. Stage1/Stage2 are injectable so the whole path is
// testable without a gateway.
type Runner struct {
	Stage1  llm.Stage
	Stage2  llm.Stage
	Options Options
	// Stage1Prompt/Stage2Prompt override the embedded system prompts when non-nil.
	// A pointer matters here: the empty prompt is a legitimate ablation arm and
	// must not silently fall back to the shipping text.
	Stage1Prompt *string
	Stage2Prompt *string
	// Redactor masks every message before it can reach a gateway. A nil redactor
	// is an error at run time, never "send it unmasked".
	Redactor *redact.Engine
	// Redactors is the per-Space dictionary (设计规格 FR-3 L2). When set it wins over
	// Redactor for threads that carry a Space: one customer's codename must not be
	// masked (or counted) on another customer's transcript. Redactor stays the
	// fallback for text with no Space attribution.
	Redactors *redact.Spaces

	redactions redact.Stats
	// reporters is who actually spent the tokens. Stage1/Stage2 are the call
	// interface, which a bare StageFunc satisfies without being accountable; the
	// clients behind them are, and NewRunner wires them here so a report can show
	// the bill the user asked for.
	reporters []llm.UsageReporter

	progressHook Progress
	// clients are the gateways behind Stage1/Stage2, kept so a debug writer set after
	// construction still reaches them.
	clients []*llm.Client
}

func (r *Runner) stage1SystemPrompt() string {
	if r.Stage1Prompt != nil {
		return *r.Stage1Prompt
	}
	return stage1Prompt
}

func (r *Runner) stage2SystemPrompt() string {
	if r.Stage2Prompt != nil {
		return *r.Stage2Prompt
	}
	return stage2Prompt
}

// progress reports a phase boundary. It is a hook rather than a fmt.Print so the
// library stays silent when embedded: a run that takes minutes must say what it is
// waiting on, but only its caller knows whether there is a terminal to say it to.
type Progress func(stage string)

// SetProgress installs the phase reporter; a nil hook is silent.
func (r *Runner) SetProgress(hook Progress) { r.progressHook = hook }

// SetDebugWriter makes both clients dump their request bodies. It is the only way
// conversation text or a payload reaches a log, and it exists because the design
// sanctions exactly one escape hatch for debugging a redaction miss (设计规格:498).
func (r *Runner) SetDebugWriter(w io.Writer) {
	for _, client := range r.clients {
		client.SetDebugWriter(w)
	}
}

func (r *Runner) progress(stage string) {
	if r.progressHook != nil {
		r.progressHook(stage)
	}
}

// Report is the JSON document written to reports/.
type Report struct {
	Version            string             `json:"version"`
	GeneratedAt        string             `json:"generated_at"`
	Model              string             `json:"model"`
	Layout             string             `json:"layout"`
	Screened           int                `json:"threads_screened"`
	Selected           int                `json:"threads_selected"`
	TokensScanned      int                `json:"tokens_scanned"`
	TokensSent         int                `json:"tokens_sent"`
	Clusters           []Cluster          `json:"clusters"`
	Recalled           []string           `json:"recalled_skills,omitempty"`
	Redactions         redact.Stats       `json:"redactions"`
	Dedupe             []trace.DedupeNote `json:"dedupe,omitempty"`
	Accepted           []Accepted         `json:"collisions"`
	Rejected           []Rejected         `json:"rejected"`
	SuppressedByCap    int                `json:"suppressed_by_cap"`
	SuppressedByReview []Suppressed       `json:"suppressed_by_review,omitempty"`
	// WithheldLocalProjects names the confirmed-local projects whose threads a
	// remote run dropped before any egress. It is a disclosure, not a result:
	// without it a patrol blind to half the user's work reads as a quiet week.
	WithheldLocalProjects []WithheldProject `json:"withheld_local_projects,omitempty"`
	// Recurrences names earlier guardrails this run saw fail again. The caller
	// fills it: the tracker lives in state/outcomes.jsonl, which the pipeline
	// itself must not know about.
	Recurrences []Recurrence `json:"recurrences,omitempty"`
	Usage       llm.Usage    `json:"usage"`
	Warnings    []string     `json:"warnings,omitempty"`
}

// SendableClusters drops the clusters of confirmed-local projects, returning the
// survivors and how many stayed home per project. A resume asks it before Stage 2
// and the preflight asks it before pricing: a price quoted for a transmission the
// lock forbids is already a misleading answer, and two copies of the rule would
// drift apart on exactly the cluster a human cared enough to lock.
func SendableClusters(clusters []Cluster, withheld map[string]bool) ([]Cluster, map[string]int) {
	if len(withheld) == 0 {
		return clusters, nil
	}
	kept := make([]Cluster, 0, len(clusters))
	dropped := map[string]int{}
	for _, cluster := range clusters {
		key := cluster.ProjectHint
		if key == "" {
			// No hint is not an exemption: the sentinel is what a source that
			// records no working directory settles under.
			key = projects.Unattributed
		}
		key = projects.Key(key)
		if withheld[key] {
			dropped[key]++
			continue
		}
		kept = append(kept, cluster)
	}
	return kept, dropped
}

// WithheldProject counts what one confirmed-local project kept home in a remote
// run. The count is the disclosure: zero means the lock cost nothing, anything
// else is the size of the blind spot the user chose. Threads is filled when the
// run read the trace source; Clusters when a --from-stage1 resume never did.
type WithheldProject struct {
	Project  string `json:"project"`
	Threads  int    `json:"threads"`
	Clusters int    `json:"clusters,omitempty"`
}

// Recurrence is a previously applied guardrail whose friction came back.
type Recurrence struct {
	Skill         string   `json:"skill"`
	CollisionType string   `json:"collision_type"`
	AppliedAt     string   `json:"applied_at"`
	Days          int      `json:"days"`
	Threads       []string `json:"threads,omitempty"`
	Report        string   `json:"applied_in,omitempty"`
}

// Suppressed is a verified collision withheld because the reviewer already
// decided about it. It is kept in the report so `collider ignore list` and the next
// reviewer can see that the gatekeeper did produce something.
type Suppressed struct {
	Skill         string  `json:"skill_name"`
	CollisionType string  `json:"collision_type"`
	Confidence    float64 `json:"confidence"`
	Reason        string  `json:"reason"`
}

// Defaults mirror the documented config fallbacks.
func Defaults() Options {
	return Options{
		MinConfidence:  0.75,
		MaxSuggestions: 8,
		MaxSkillTokens: 2500,
		TopK:           3,
		ReplayMessages: 80,
		MinScore:       1.0,
	}
}

// withDefaults fills every unset threshold from Defaults(). Fields are filled
// individually, never by replacing the struct: `opts = Defaults()` threw away
// whatever else the caller had set, so a run with a briefing or a ruling but no
// explicit MinConfidence silently lost both.
func (o Options) withDefaults() Options {
	defaults := Defaults()
	if o.MinConfidence <= 0 {
		o.MinConfidence = defaults.MinConfidence
	}
	if o.MaxSuggestions <= 0 {
		o.MaxSuggestions = defaults.MaxSuggestions
	}
	if o.MaxSkillTokens <= 0 {
		o.MaxSkillTokens = defaults.MaxSkillTokens
	}
	if o.TopK <= 0 {
		o.TopK = defaults.TopK
	}
	if o.ReplayMessages <= 0 {
		o.ReplayMessages = defaults.ReplayMessages
	}
	if o.MinScore <= 0 {
		o.MinScore = defaults.MinScore
	}
	return o
}

// Run executes the pipeline over already-loaded threads.
func (r *Runner) Run(ctx context.Context, threads []trace.Thread, catalog []skill.Skill, spaceID, model string) (report Report, err error) {
	// Refuse to run unmasked. A nil redactor used to mean "carry on and send the
	// raw trace", which made a wiring mistake indistinguishable from a deliberate
	// decision to leak — and the mistake is the likelier of the two.
	if r.Redactor == nil && r.Redactors == nil {
		return Report{}, errors.New("collide: no redactor configured; refusing to send traces unmasked (set Runner.Redactor or Runner.Redactors)")
	}
	opts := r.Options.withDefaults()
	// Every return path must carry the spend: a report that says calls=0 after two
	// gateway round trips hides a bill the user asked to be told about.
	defer func() { report.Usage = r.Usage() }()
	report = Report{
		Version:     "1",
		GeneratedAt: nowRFC3339(),
		Model:       model,
		Layout:      "collide",
		Usage:       llm.Usage{},
	}

	var selected []trace.Thread
	if opts.FromStage1 == "" {
		screenScores := map[string]float64{}
		for _, thread := range threads {
			report.Screened++
			report.TokensScanned += thread.Tokens()
			decision := friction.Screen(thread, friction.Options{MinScore: opts.MinScore})
			if decision.Passed {
				selected = append(selected, thread)
				screenScores[thread.ID] = decision.Score
			}
		}
		r.progress(fmt.Sprintf("screened %d thread(s) -> %d with friction", report.Screened, len(selected)))
		// Rank by friction score, not raw length: a long quiet thread must not win
		// the replay budget over a short brutal one. Length only breaks ties, since
		// at equal score the longer thread carries more context for the extractor.
		sort.SliceStable(selected, func(i, j int) bool {
			si, sj := screenScores[selected[i].ID], screenScores[selected[j].ID]
			if si != sj {
				return si > sj
			}
			return len(selected[i].Messages) > len(selected[j].Messages)
		})
		if opts.MaxTraces > 0 && len(selected) > opts.MaxTraces {
			selected = selected[:opts.MaxTraces]
		}
		report.Selected = len(selected)
		if len(selected) == 0 {
			// This used to be the run's terminal quiet exit. E4b adds a second
			// legitimate input — verified violations of still-live rules — so the
			// screen's empty answer is recorded here and the violation feedback
			// below decides whether Stage 2 still has evidence to work on.
			report.Warnings = append(report.Warnings, "no thread passed the friction screen")
		}
	}

	payloadThreads := make([]trace.Thread, 0, len(selected))
	payloadSignals := make(map[string]friction.Decision, len(selected))
	for _, thread := range selected {
		window := friction.ReplayWindow(thread, opts.ReplayMessages, 3, 2)
		// A thread from an adapter that records no space belongs to the space this
		// run was asked about. Left empty it becomes its own bucket, and that bucket
		// then carries no rulings and no dictionary of its own — the same reason a
		// Stage 1 checkpoint stamps its clusters with the run's space below.
		if window.SpaceID == "" {
			window.SpaceID = spaceID
		}
		masked, err := r.redactThread(window)
		if err != nil {
			return report, err
		}
		payloadThreads = append(payloadThreads, masked)
		payloadSignals[thread.ID] = friction.Screen(thread, friction.Options{MinScore: opts.MinScore})
	}
	// Recorded here, not at the end: the early returns below (no clusters, no
	// recall) still produced a redacted payload, and a report that says "masked
	// nothing" after masking is worse than no report. The count is refreshed after
	// violation-feedback synthesis below, which may do masking of its own.
	report.Redactions = r.redactions
	if opts.FromStage1 != "" {
		clusters, err := loadStage1Checkpoint(opts.FromStage1)
		if err != nil {
			return report, err
		}
		// The checkpoint is the only record of which projects Stage 2 is about to
		// receive: a resume reads no threads, so without this filter a checkpoint
		// cut before a human locked the project down would carry that project's
		// clusters remote anyway. The counts are disclosed below, because a lock
		// that hides itself reads as a quiet run.
		sendable, withheldByProject := SendableClusters(clusters, opts.WithheldProjects)
		for _, cluster := range sendable {
			if !ValidFrictionCategories[cluster.FrictionCategory] {
				// The category is metadata, not a gate: dropping the cluster would
				// throw away its evidence and thread ids over a vocabulary slip.
				report.Warnings = append(report.Warnings, fmt.Sprintf("cluster %s: unknown friction_category %q kept", cluster.ClusterID, cluster.FrictionCategory))
			}
			// A checkpoint written before clusters carried their space, or one a
			// human edited, has no bucket of its own. Without a stamp it falls into
			// the unset-space bucket and loses the rulings recorded in the space the
			// checkpoint was produced for — the same space this run was asked about.
			if cluster.SpaceID == "" {
				cluster.SpaceID = spaceID
			}
			report.Clusters = append(report.Clusters, cluster)
		}
		if len(withheldByProject) > 0 {
			keys := make([]string, 0, len(withheldByProject))
			for key := range withheldByProject {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			total := 0
			for _, key := range keys {
				total += withheldByProject[key]
				report.WithheldLocalProjects = append(report.WithheldLocalProjects, WithheldProject{Project: key, Clusters: withheldByProject[key]})
			}
			report.Warnings = append(report.Warnings, fmt.Sprintf("privacy: withheld %d cluster(s) of confirmed-local projects — they never reached Stage 2", total))
		}
		report.Warnings = append(report.Warnings, fmt.Sprintf("stage 1 reloaded from %s; the gateway was not called", opts.FromStage1))
	} else {
		// 设计规格 FR-3 L3: separate spaces are physically bucketed and never share
		// one remote request. One Stage 1 call per space also means each call is
		// gated (privacy + budget) against its own space, so a fail-closed space
		// cannot ride along on a permitted neighbour's payload.
		for _, bucket := range partitionBySpace(payloadThreads) {
			// Steps 1–3 of the Mem pipeline travel with the threads they describe:
			// the space's instructions and the current focus tell the extractor
			// whether a detour was a deviation from what the user asked for, and a
			// bucket with no briefing of its own borrows nothing from a neighbour.
			briefing := opts.Briefing
			if bucket.space != "" && briefing.SpaceID != bucket.space {
				briefing = Briefing{SpaceID: bucket.space}
			}
			briefing = maskBriefing(r.engineFor(bucket.space), briefing, &r.redactions)
			payload := map[string]any{"threads": stage1View(bucket.threads)}
			if !briefing.Empty() {
				payload["context"] = briefing.view()
			}
			stage1User, err := json.Marshal(payload)
			if err != nil {
				return report, err
			}
			tokens := trace.EstimateTokens(string(stage1User))
			report.TokensSent += tokens

			r.progress(fmt.Sprintf("stage 1: space %s (%d thread(s), %d tokens)", spaceLabel(bucket.space), len(bucket.threads), tokens))
			rawClusters, err := r.Stage1.Call(ctx, r.stage1SystemPrompt(), string(stage1User), bucket.space)
			if err != nil {
				// %w keeps errors.Is(err, llm.ErrPrivacy) working: the caller must be
				// able to tell "this space is locked" from "the gateway broke".
				return report, fmt.Errorf("stage 1 (space %s): %w", spaceLabel(bucket.space), err)
			}
			var stage1Out struct {
				Clusters []Cluster `json:"clusters"`
			}
			if err := json.Unmarshal(rawClusters, &stage1Out); err != nil {
				return report, fmt.Errorf("stage 1 output (space %s): %w", spaceLabel(bucket.space), err)
			}
			for _, cluster := range stage1Out.Clusters {
				if !ValidFrictionCategories[cluster.FrictionCategory] {
					// Kept on purpose: the category is metadata, and dropping the cluster
					// would throw away its evidence over a vocabulary slip.
					report.Warnings = append(report.Warnings, fmt.Sprintf("cluster %s: unknown friction_category %q kept", cluster.ClusterID, cluster.FrictionCategory))
				}
				// The bucket knows which space it asked about; a reply that forgot
				// to echo it would otherwise lose the only per-cluster pointer back
				// to the space whose gate it passed.
				if cluster.SpaceID == "" {
					cluster.SpaceID = bucket.space
				}
				report.Clusters = append(report.Clusters, cluster)
			}
			// A Ctrl+C during Stage 1 must not buy another remote call now that the
			// first answer happens to have arrived.
			if err := ctx.Err(); err != nil {
				return report, err
			}
		}
	}
	// E4b: violated rules are the second input to the collision engine. They are
	// synthesized before the Stage1Only checkpoint boundary on purpose: an L4
	// reviewer must see every evidence cluster Stage 2 will receive, and a resumed
	// checkpoint must not acquire new evidence the human never reviewed. The rows
	// are already audit-verified citations, so a week whose threads were all
	// consumed can still produce exactly one kind of work — rewriting a rule that
	// demonstrably did not hold.
	if opts.FromStage1 == "" && len(opts.Violations) > 0 {
		feedback, skipped := r.violationFeedbackClusters(opts.Violations, catalog, opts.ProjectRoots, spaceID)
		report.Clusters = append(report.Clusters, feedback...)
		if len(feedback) > 0 {
			report.Warnings = append(report.Warnings, fmt.Sprintf("audit violation feedback: %d still-live violated rule(s) re-entered collision", len(feedback)))
		}
		if skipped > 0 {
			report.Warnings = append(report.Warnings, fmt.Sprintf("audit violation feedback skipped %d row(s): rule already rewritten, evidence malformed, or beyond this run's feedback cap", skipped))
		}
	}
	report.Redactions = r.redactions
	if report.Redactions.Total() == 0 {
		report.Warnings = append(report.Warnings, "redaction masked nothing; confirm the traces carry no secrets before trusting this run")
	}
	// Stage 0 is deterministic and Stage 1 is not: when every thread the screen
	// selected comes back uncited, the report has to say which filters disagreed
	// and on what signal. Otherwise "no collisions" and "the extractor ignored the
	// threads it was handed" look identical to the person holding the bill.
	if len(report.Clusters) == 0 && len(payloadThreads) > 0 {
		if warning := uncitedWarning(payloadThreads, payloadSignals); warning != "" {
			report.Warnings = append(report.Warnings, warning)
		}
	}
	if r.Options.Stage1Only {
		return report, nil
	}

	byName := map[string]skill.Skill{}
	for _, candidate := range catalog {
		if _, ok := byName[candidate.Name]; !ok {
			byName[candidate.Name] = candidate
		}
	}
	// Stage 1.5 (需求规格): recall is per cluster, not per run. One
	// run-wide list used to hand every space the union of every cluster's text, so a
	// loud cluster's skill travelled into a quiet space's payload and a quiet cluster
	// could not select anything of its own. Each cluster now ranks the catalog
	// against its own conversation and names its own top-k.
	attachClusterMessages(report.Clusters, selected)
	attachClusterProjectHints(report.Clusters, selected)
	selection := selectCandidates(report.Clusters, catalog, opts.TopK)
	forceViolationSkillSelection(selection, report.Clusters, catalog, opts.TopK)
	if len(selection) == 0 && !hasViolationFeedback(report.Clusters) {
		// Two different states reached this branch and only one was named. With no
		// clusters at all, recall never ran: telling the reader to check `collider
		// sync` sends them to the catalog over a run that simply found no friction —
		// and a resumed checkpoint that carried no clusters is the case that got here
		// most often. Name what actually happened.
		if len(report.Clusters) == 0 {
			if opts.FromStage1 != "" {
				report.Warnings = append(report.Warnings, "the checkpoint carried no clusters, so no skill was recalled and Stage 2 had nothing to collide")
			} else {
				report.Warnings = append(report.Warnings, "stage 1 returned no clusters, so no skill was recalled")
			}
		} else {
			report.Warnings = append(report.Warnings, "skill recall returned nothing; check that `collider sync` has snapshotted upstreams")
		}
		return report, nil
	}

	// The human rulings for this space travel with the clusters: a model that is not
	// told about a settled decision will happily propose undoing it (设计规格 FR-2
	// step 4). The key is present even when empty so the prompt's rule 5 has a
	// consistent shape to read.

	// What was collided against is part of the audit trail: a report that says
	// "0 collisions" without naming the skills it compared leaves the reviewer unable
	// to tell "the model found nothing" from "recall handed it the wrong skill".
	report.Recalled = recalledNames(selection)

	// 设计规格 FR-3 L3 is not a Stage 1 rule: a Cluster that passed a local
	// extractor carries the conversation it was cut from, so sending it to a remote
	// collision engine under another space's permission is the same leak one hop
	// later. Each space is therefore its own request, its own privacy gate and its
	// own set of rulings — exactly as Stage 1 already does.
	var accepted []Accepted
	var rejected []Rejected
	var mutedByReview []Suppressed
	perBucketCap := 0
	verdicts := make(map[string]string)
	// The gatekeeper verifies a citation against the thread it names. It gets the
	// original messages, not the redacted payload: masking is what leaves the
	// machine, and a quote masked on the way out is still a real citation at home.
	threadText := threadMessages(selected)
	for _, bucket := range bucketClusters(report.Clusters) {
		bucketSkills, muted := bucketCandidates(bucket, selection, byName, opts.Suppressed)
		mutedByReview = append(mutedByReview, muted...)
		if len(bucketSkills) == 0 {
			if hasViolationFeedback(bucket.clusters) {
				// Project-rule feedback needs no recalled catalog skill: its valid
				// output is a new_rule supersede against the project's own marker
				// block. Skill-rule feedback is force-selected above, so an empty
				// candidate list here really means the project-rule path.
				outcome := r.collideSpace(ctx, bucket, nil, byName, opts, verdicts, threadText)
				report.TokensSent += outcome.tokens
				if outcome.err != nil {
					return report, outcome.err
				}
				accepted = append(accepted, outcome.accepted...)
				rejected = append(rejected, outcome.rejected...)
				mutedByReview = append(mutedByReview, outcome.mutedByReview...)
				perBucketCap += outcome.suppressed
				continue
			}
			report.Warnings = append(report.Warnings, fmt.Sprintf("stage 2 skipped for space %s: the review ledger muted every candidate skill", spaceLabel(bucket.space)))
			continue
		}
		outcome := r.collideSpace(ctx, bucket, bucketSkills, byName, opts, verdicts, threadText)
		report.TokensSent += outcome.tokens
		if outcome.err != nil {
			// A blocked space aborts the run: continuing would produce a report whose
			// silence about that space reads as "nothing found there", which is the
			// one thing a privacy gate must never be mistaken for.
			return report, outcome.err
		}
		if err := ctx.Err(); err != nil {
			return report, err
		}
		accepted = append(accepted, outcome.accepted...)
		rejected = append(rejected, outcome.rejected...)
		mutedByReview = append(mutedByReview, outcome.mutedByReview...)
		perBucketCap += outcome.suppressed
	}

	// The cap is per run, not per space: a reviewer asked for N suggestions and
	// three spaces must not triple the pile. Sorting happens before truncation so
	// the strongest proposal survives, which is the opposite of the old "truncate in
	// arrival order, then sort" that let a low-confidence item crowd out a high one.
	sort.SliceStable(accepted, func(i, j int) bool { return accepted[i].Confidence > accepted[j].Confidence })
	suppressed := perBucketCap
	if opts.MaxSuggestions > 0 && len(accepted) > opts.MaxSuggestions {
		suppressed += len(accepted) - opts.MaxSuggestions
		accepted = accepted[:opts.MaxSuggestions]
	}
	for index := range accepted {
		accepted[index].ID = fmt.Sprintf("col_%03d", index+1)
	}
	report.Accepted = accepted
	report.Rejected = rejected
	report.SuppressedByReview = mutedByReview
	report.SuppressedByCap = suppressed
	return report, nil
}

// collideSpace runs Stage 2 for one space and verifies its reply against that
// space's clusters only. A candidate citing another space's cluster is caught by
// the gatekeeper, which is the second half of the isolation: keeping the payload
// separate is pointless if verification still had every cluster to check against.
func (r *Runner) collideSpace(ctx context.Context, bucket clusterBucket, candidates []skill.Skill, byName map[string]skill.Skill, opts Options, verdicts map[string]string, threadText map[string][]string) stage2Outcome {
	constraints := stage2Constraints(bucket.space, opts.Constraints)
	maskRulings(r.engineFor(bucket.space), constraints, &r.redactions)
	engine := r.engineFor(bucket.space)
	ruleContexts := rulesContextFor(bucket.clusters, opts.ProjectRoots, func(text string) string {
		return maskText(engine, text, &r.redactions)
	})
	mask := func(text string) string { return maskText(engine, text, &r.redactions) }
	stage2 := map[string]any{
		"clusters":    bucket.clusters,
		"skills":      stage2View(candidates, opts.Recurred, opts.Unobserved),
		"constraints": constraints,
		"top_k":       opts.TopK,
		"max_ops":     4,
		// rules_files gives the model the prose style of the destination rules
		// file without giving it control over the destination. The gatekeeper
		// resolves the absolute path locally after the answer returns.
		"rules_files": ruleContexts,
	}
	// 设计规格 §11: cross-project promotion needs the model to see what other
	// projects already carry. The summary is the owned marker blocks only —
	// hand-written prose in someone else's repository is not recurrence evidence
	// and has no justification for leaving the machine.
	if cross := crossProjectRules(opts.ProjectRoots, mask); len(cross) > 0 {
		stage2["other_project_rules"] = cross
	}
	// The global file's own owned rules travel too, or the model cannot tell a
	// fresh promotion from a lesson the global layer already covers (and cannot
	// quote a global rule it wants to supersede).
	globalExcerpt := ""
	if opts.GlobalRulesPath != "" {
		globalTarget := globalRuleTarget(opts.GlobalRulesPath)
		globalRow := map[string]any{"state": globalTarget.State, "exists": globalTarget.Exists}
		if globalTarget.Exists && globalTarget.Err == nil {
			excerpt := truncateRunes(MarkerBlockExcerpt(globalTarget.Content), rulesContextPromptRunes)
			if excerpt != "" {
				// The gatekeeper verifies a global supersede against exactly what the
				// model saw — the masked excerpt, same discipline as rules_files.
				globalExcerpt = mask(excerpt)
				globalRow["excerpt"] = globalExcerpt
			}
		}
		stage2["global_rules"] = globalRow
	}
	if opts.MaxSkillTokens > 0 {
		stage2["skill_token_budget"] = opts.MaxSkillTokens
	}
	// The skills Mem already compiled are context, not candidates: they are not in
	// the catalog, so the gatekeeper cannot accept a patch against them, but a model
	// that knows one exists can say "this is already covered" instead of proposing a
	// near duplicate under a new name. Only the same space's compiled skills travel:
	// another customer's skill names are themselves information.
	briefing := opts.Briefing
	if bucket.space != "" && briefing.SpaceID != bucket.space {
		briefing = Briefing{SpaceID: bucket.space}
	}
	briefing = maskBriefing(r.engineFor(bucket.space), briefing, &r.redactions)
	if len(briefing.Skills) > 0 {
		stage2["mem_skills"] = briefing.view()["mem_skills"]
	}
	if crystals := briefing.stage2Crystals(); len(crystals) > 0 {
		stage2["mem_crystals"] = crystals
	}
	if communities := briefing.stage2Communities(); len(communities) > 0 {
		stage2["mem_communities"] = communities
	}
	// The scopes that actually exist. Without this list the model invents a
	// project name it saw in a transcript and the gatekeeper rejects the patch
	// after paying for it.
	if len(opts.Projects) > 0 {
		stage2["scopes"] = opts.Projects
	}
	stage2User, err := json.Marshal(stage2)
	if err != nil {
		// A payload that cannot be encoded is a bug in this package, not a gateway
		// failure; surfacing it as a run error keeps it out of the "rejected" pile
		// where a reviewer would read it as a model problem.
		return stage2Outcome{err: fmt.Errorf("stage 2 payload (space %s): %w", spaceLabel(bucket.space), err)}
	}
	out := stage2Outcome{tokens: trace.EstimateTokens(string(stage2User))}

	r.progress(fmt.Sprintf("stage 2: space %s, colliding %d cluster(s) against %d recalled skill(s)",
		spaceLabel(bucket.space), len(bucket.clusters), len(candidates)))
	rawCollisions, err := r.Stage2.Call(ctx, r.stage2SystemPrompt(), string(stage2User), bucket.space)
	if err != nil {
		// %w keeps errors.Is(err, llm.ErrPrivacy) working: a locked space must be
		// distinguishable from a broken gateway so the caller can name it.
		out.err = fmt.Errorf("stage 2 (space %s): %w", spaceLabel(bucket.space), err)
		return out
	}
	var stage2Out struct {
		Collisions []Candidate `json:"collisions"`
	}
	if err := json.Unmarshal(rawCollisions, &stage2Out); err != nil {
		out.err = fmt.Errorf("stage 2 output (space %s): %w", spaceLabel(bucket.space), err)
		return out
	}

	// Stage 2.5: the ledger's answer arrives with the proposal, not before it. A
	// muted pair is moved out of the gate's way here, rather than being rejected
	// afterwards, because "a human already muted this" is not the same verdict as
	// "the model got it wrong" — the report has a separate pile for it.
	proposals := make([]Candidate, 0, len(stage2Out.Collisions))
	for _, item := range stage2Out.Collisions {
		if muted, reason := suppressedPair(item.SkillName, item.CollisionType, opts.Suppressed); muted {
			out.mutedByReview = append(out.mutedByReview, Suppressed{
				Skill:         item.SkillName,
				CollisionType: item.CollisionType,
				Confidence:    item.Confidence,
				Reason:        reason,
			})
			continue
		}
		proposals = append(proposals, item)
	}

	gate := Gatekeeper{
		MinConfidence:  opts.MinConfidence,
		MaxSuggestions: opts.MaxSuggestions,
		MaxSkillTokens: opts.MaxSkillTokens,
		Catalog:        byName,
		Clusters:       bucket.clusters,
		ThreadIDs:      threadIDSet(nil, bucket.clusters),
		ThreadMessages: threadText,
		Constraints:    opts.Constraints,
		Projects:       projectSet(opts.Projects),
		ProjectRoots:   opts.ProjectRoots,
		RulesExcerpts:  rulesExcerptMap(ruleContexts),
		Unobserved:     opts.Unobserved,
		// The global half of E3: where a scope=global proposal lands, and the
		// exact masked excerpt the model was shown of it. Both are local facts —
		// the model names a scope, never a path.
		GlobalRulesPath:    opts.GlobalRulesPath,
		GlobalRulesExcerpt: globalExcerpt,
	}
	accepted, rejected, suppressed := gate.Verify(proposals)
	// One patch per skill per run: two spaces may both find friction in the same
	// skill, but `collider apply` has one destination for it, so the weaker proposal is
	// reported rather than silently queued behind the stronger one.
	for _, item := range accepted {
		if item.CollisionType != "new_rule" {
			if _, ok := verdicts[item.SkillName]; ok {
				rejected = append(rejected, Rejected{
					SkillName:     item.SkillName,
					CollisionType: item.CollisionType,
					Confidence:    item.Confidence,
					Reasons:       []string{"duplicate_skill_across_spaces"},
				})
				suppressed++
				continue
			}
			verdicts[item.SkillName] = "duplicate_skill_across_spaces"
		}
		out.accepted = append(out.accepted, item)
	}
	out.rejected = rejected
	out.suppressed = suppressed
	return out
}

// stage2Outcome is what one space's Stage 2 call produced, including the tokens it
// cost. The caller adds them to the report: a failing space still spent them.
type stage2Outcome struct {
	accepted      []Accepted
	rejected      []Rejected
	mutedByReview []Suppressed
	suppressed    int
	tokens        int
	err           error
}

// clusterBucket is one physical Stage 2 unit: the clusters of a single space.
type clusterBucket struct {
	space    string
	clusters []Cluster
}

// bucketClusters is partitionBySpace for Stage 1 output: clusters are what Stage 2
// sees, and a cluster whose reply forgot its space belongs to the run's default.
func bucketClusters(clusters []Cluster) []clusterBucket {
	order := make([]string, 0, 2)
	bySpace := make(map[string][]Cluster, 2)
	for _, cluster := range clusters {
		if _, ok := bySpace[cluster.SpaceID]; !ok {
			order = append(order, cluster.SpaceID)
		}
		bySpace[cluster.SpaceID] = append(bySpace[cluster.SpaceID], cluster)
	}
	sort.Strings(order)
	buckets := make([]clusterBucket, 0, len(order))
	for _, space := range order {
		buckets = append(buckets, clusterBucket{space: space, clusters: bySpace[space]})
	}
	return buckets
}

// redactThread masks every field that reaches a gateway and returns a copy: the
// caller keeps the original for the ledger, the gateway only ever sees this one.
//
// The project hint and the tool name are masked with the message bodies, not only
// the bodies: a project hint is an absolute path and a tool name is whatever the
// harness calls its tools, so either can carry a customer name, a machine name or a
// host the dictionary already knows. A nil engine is an error, never a bare copy.
func (r *Runner) redactThread(thread trace.Thread) (trace.Thread, error) {
	engine := r.engineFor(thread.SpaceID)
	if engine == nil {
		return trace.Thread{}, fmt.Errorf("redaction is not configured for space %s: refusing to send its threads unmasked", spaceLabel(thread.SpaceID))
	}
	out, stats := maskThreadFields(engine, thread)
	r.redactions.Add(stats)
	return out, nil
}

// maskThreadFields masks every field of a thread that leaves the machine and
// returns the replacements it made. The estimate and the real run share it so a
// price is quoted for the payload that will actually be sent.
func maskThreadFields(engine *redact.Engine, thread trace.Thread) (trace.Thread, redact.Stats) {
	var stats redact.Stats
	out := thread
	out.ProjectHint = maskText(engine, thread.ProjectHint, &stats)
	out.Messages = make([]trace.Message, 0, len(thread.Messages))
	for _, msg := range thread.Messages {
		msg.Content = maskText(engine, msg.Content, &stats)
		msg.ToolName = maskText(engine, msg.ToolName, &stats)
		out.Messages = append(out.Messages, msg)
	}
	return out, stats
}

// maskText runs one outbound string through the space's engine and counts the
// replacements. Every field that leaves goes through here, so "what was masked" is
// one number the report can be held to.
func maskText(engine *redact.Engine, text string, stats *redact.Stats) string {
	clean, hit := engine.Redact(text)
	stats.Add(hit)
	return clean
}

// maskBriefing masks the space's own prose before it rides along with a payload:
// the instructions, the current focus, the compiled skill descriptions and the
// crystals are free text written by the user, and none of them were ever run
// through L1/L2 before.
func maskBriefing(engine *redact.Engine, briefing Briefing, stats *redact.Stats) Briefing {
	out := briefing
	out.Instructions = maskText(engine, briefing.Instructions, stats)
	out.WorkingMemory = maskText(engine, briefing.WorkingMemory, stats)
	if len(briefing.Skills) > 0 {
		out.Skills = make([]BriefingSkill, 0, len(briefing.Skills))
		for _, entry := range briefing.Skills {
			entry.Name = maskText(engine, entry.Name, stats)
			entry.Description = maskText(engine, entry.Description, stats)
			out.Skills = append(out.Skills, entry)
		}
	}
	if len(briefing.Crystals) > 0 {
		out.Crystals = make([]string, 0, len(briefing.Crystals))
		for _, crystal := range briefing.Crystals {
			out.Crystals = append(out.Crystals, maskText(engine, crystal, stats))
		}
	}
	if len(briefing.CrystalDetails) > 0 {
		out.CrystalDetails = make([]BriefingCrystal, 0, len(briefing.CrystalDetails))
		for _, crystal := range briefing.CrystalDetails {
			crystal.Title = maskText(engine, crystal.Title, stats)
			crystal.Body = maskText(engine, crystal.Body, stats)
			out.CrystalDetails = append(out.CrystalDetails, crystal)
		}
	}
	if len(briefing.Communities) > 0 {
		out.Communities = make([]BriefingCommunity, 0, len(briefing.Communities))
		for _, community := range briefing.Communities {
			community.Name = maskText(engine, community.Name, stats)
			community.Summary = maskText(engine, community.Summary, stats)
			out.Communities = append(out.Communities, community)
		}
	}
	return out
}

// maskRulings masks the human rulings in the Stage 2 payload. The gatekeeper keeps
// the unmasked originals: touchedConstraint compares a patch against the ruling the
// human actually wrote, and a masked copy would make every "did this patch erase
// the ruling?" check compare placeholders against prose.
func maskRulings(engine *redact.Engine, rulings []map[string]any, stats *redact.Stats) {
	for _, ruling := range rulings {
		for _, field := range []string{"title", "ruling"} {
			if text, ok := ruling[field].(string); ok {
				ruling[field] = maskText(engine, text, stats)
			}
		}
	}
}

// engineFor picks the dictionary for one Space. The per-Space engine is the whole
// reason the L2 dictionary is scoped: a term registered for `personal` must not
// be applied (and counted) on a `work` transcript.
func (r *Runner) engineFor(spaceID string) *redact.Engine {
	if r.Redactors != nil {
		if engine := r.Redactors.For(spaceID); engine != nil {
			return engine
		}
	}
	return r.Redactor
}

// Usage sums what both stages spent.
func (r *Runner) Usage() llm.Usage {
	var total llm.Usage
	sources := r.reporters
	if len(sources) == 0 {
		for _, stage := range []llm.Stage{r.Stage1, r.Stage2} {
			if reporter, ok := stage.(llm.UsageReporter); ok {
				sources = append(sources, reporter)
			}
		}
	}
	measured := false
	costKnown := true
	for _, reporter := range sources {
		usage := reporter.UsageReport()
		total.Calls += usage.Calls
		total.InTokens += usage.InTokens
		total.OutTokens += usage.OutTokens
		total.CostUSD += usage.CostUSD
		if usage.Calls > 0 {
			measured = true
			costKnown = costKnown && usage.CostKnown
		}
		total.Retries += usage.Retries
		// Repairs counts the calls that had to be told what was wrong. A user reads
		// it as "the gateway was slow" vs "the model needed teaching", which is why it
		// is separate from Retries.
		total.Repairs += usage.Repairs
		total.Truncated += usage.Truncated
		if usage.LastError != "" {
			total.LastError = usage.LastError
		}
	}
	// CostUSD is a total only if every metered stage can account for its price.
	// One unpriced remote stage makes the sum a lower bound at best, so the report
	// must not present it as the cost of the run. A run with no metered calls did
	// cost zero, so its empty total is known rather than missing.
	total.CostKnown = !measured || costKnown
	return total
}

// Redactions is the accumulated masking count for the last run.
func (r *Runner) Redactions() redact.Stats { return r.redactions }

// LoadStage1Checkpoint reads a --stage1-only checkpoint. Exported so `--dry-run
// --from-stage1` can price the remaining Stage 2 call without re-running Stage 1.
func LoadStage1Checkpoint(path string) ([]Cluster, error) { return loadStage1Checkpoint(path) }

func loadStage1Checkpoint(path string) ([]Cluster, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("from-stage1: %w", err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	encoded, ok := payload["clusters"]
	if !ok {
		return nil, fmt.Errorf("%s: no \"clusters\" array", path)
	}
	// `null` is a checkpoint from a run that found nothing, not a corrupt file: an
	// error here would make `--stage1-only` output un-resumable exactly when the
	// reviewer most needs to confirm that Stage 1 came back empty.
	if string(encoded) == "null" || len(encoded) == 0 {
		return []Cluster{}, nil
	}
	var clusters []Cluster
	if err := json.Unmarshal(encoded, &clusters); err != nil {
		return nil, fmt.Errorf("%s: clusters: %w", path, err)
	}
	return clusters, nil
}

// threadIDSet is what the gatekeeper checks citations against. A resumed run has no
// threads in hand (the trace source may even be down), so the checkpoint's own
// evidence names the threads it quotes from.
func threadIDSet(threads []trace.Thread, clusters []Cluster) map[string]bool {
	set := make(map[string]bool, len(threads))
	for _, thread := range threads {
		set[thread.ID] = true
	}
	for _, cluster := range clusters {
		for _, evidence := range cluster.Evidences {
			if evidence.ThreadID != "" {
				set[evidence.ThreadID] = true
			}
		}
	}
	return set
}

// attachClusterMessages gives every cluster the conversation it was cut from. Stage
// 1 sees the threads but its output schema is clusters, so the raw vocabulary the
// recall step needs would otherwise be gone by the time the clusters exist.
// attachClusterProjectHints recovers the local thread's working directory
// whenever the evidence lets us. It deliberately does not overwrite
// Cluster.ProjectHint: that field is model-echoed text in the redacted payload,
// while the trusted hint is about to decide which file on disk a new_rule may
// target. A checkpoint replay has no original threads and falls back to the
// checkpoint's hint — the best evidence an L4 resume has.
func attachClusterProjectHints(clusters []Cluster, threads []trace.Thread) {
	byThread := make(map[string]string, len(threads))
	for _, thread := range threads {
		if thread.ProjectHint != "" {
			byThread[thread.ID] = thread.ProjectHint
		}
	}
	for index := range clusters {
		if len(clusters[index].ViolatedRules) > 0 {
			// Audit feedback already carries the root implied by its ledger identity.
			// A coincidentally re-read thread must not replace it with whichever
			// subdirectory that thread happened to start in.
			continue
		}
		for _, evidence := range clusters[index].Evidences {
			if hint := byThread[evidence.ThreadID]; hint != "" {
				clusters[index].LocalProjectHint = hint
				break
			}
		}
	}
}

// trustedProjectHint is the hint local routing may use. The trusted per-thread
// value wins when present; the serialized cluster value is the fallback for
// checkpoints and unit fixtures that have no thread text behind them.
func trustedProjectHint(cluster Cluster) string {
	if strings.TrimSpace(cluster.LocalProjectHint) != "" {
		return strings.TrimSpace(cluster.LocalProjectHint)
	}
	return strings.TrimSpace(cluster.ProjectHint)
}

func attachClusterMessages(clusters []Cluster, threads []trace.Thread) {
	if len(clusters) == 0 || len(threads) == 0 {
		return
	}
	byID := make(map[string][]string, len(threads))
	for _, thread := range threads {
		messages := make([]string, 0, len(thread.Messages))
		for _, message := range thread.Messages {
			// Tool output is not what a skill is about; the conversation around it
			// is. Indexing the tool dump would let any skill whose body mentions
			// "error" match a transcript full of stack traces.
			if message.Role != trace.RoleUser && message.Role != trace.RoleAssistant {
				continue
			}
			if text := strings.TrimSpace(message.Content); text != "" {
				messages = append(messages, text)
			}
		}
		byID[thread.ID] = messages
	}
	for index := range clusters {
		seen := map[string]bool{}
		var messages []string
		for _, evidence := range clusters[index].Evidences {
			if evidence.ThreadID == "" || seen[evidence.ThreadID] {
				continue
			}
			seen[evidence.ThreadID] = true
			messages = append(messages, byID[evidence.ThreadID]...)
		}
		clusters[index].Messages = messages
	}
}

// threadMessages is what the gatekeeper checks citations against: every message of
// every thread the run read, keyed by thread id. Nil when the run has no threads
// (a Stage 1 checkpoint replay), which the gatekeeper reads as "nothing to check".
func threadMessages(threads []trace.Thread) map[string][]string {
	if len(threads) == 0 {
		return nil
	}
	byID := make(map[string][]string, len(threads))
	for _, thread := range threads {
		messages := make([]string, 0, len(thread.Messages))
		for _, message := range thread.Messages {
			if text := strings.TrimSpace(message.Content); text != "" {
				messages = append(messages, text)
			}
		}
		byID[thread.ID] = messages
	}
	return byID
}

// recalledNames is the sorted union of every cluster's selection: the audit trail
// must name the skills the run compared against, and a map's order would make two
// identical runs report different lists.
func recalledNames(selection map[string][]string) []string {
	seen := map[string]bool{}
	names := make([]string, 0, len(selection))
	for _, hits := range selection {
		for _, name := range hits {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// bucketCandidates maps this space's per-cluster selection onto catalog entries,
// in cluster order then rank order so the payload is stable between runs, and drops
// a skill the ledger muted under every collision type. Only the all-muted case is
// dropped here: muting one type must not hide the other five, and the pair-level
// answer is applied after Stage 2 anyway.
func bucketCandidates(bucket clusterBucket, selection map[string][]string, byName map[string]skill.Skill, suppressed func(string, string) (bool, string)) ([]skill.Skill, []Suppressed) {
	seen := map[string]bool{}
	var candidates []skill.Skill
	var muted []Suppressed
	for _, cluster := range bucket.clusters {
		for _, name := range selection[cluster.ClusterID] {
			if seen[name] {
				continue
			}
			seen[name] = true
			entry, ok := byName[name]
			if !ok {
				continue
			}
			if all, reason := fullySuppressed(name, suppressed); all {
				muted = append(muted, Suppressed{Skill: name, Reason: reason})
				continue
			}
			candidates = append(candidates, entry)
		}
	}
	return candidates, muted
}

// suppressedPair asks the ledger about one (skill, collision_type) pair. A nil
// function is "no ledger wired", never "mute everything".
func suppressedPair(name, collisionType string, suppressed func(string, string) (bool, string)) (bool, string) {
	if suppressed == nil || name == "" {
		return false, ""
	}
	return suppressed(name, collisionType)
}

// fullySuppressed asks the whole question before Stage 2: a skill is muted only
// when no collision type could still be proposed for it. An answer for the empty
// type is also accepted, so a ledger that ignores the type can mute a skill outright.
func fullySuppressed(name string, suppressed func(string, string) (bool, string)) (bool, string) {
	if suppressed == nil || name == "" {
		return false, ""
	}
	if muted, reason := suppressed(name, ""); muted {
		return true, reason
	}
	reason := ""
	for _, collisionType := range sortedCollisionTypes() {
		muted, why := suppressed(name, collisionType)
		if !muted {
			return false, ""
		}
		if reason == "" {
			reason = why
		}
	}
	return true, reason
}

// sortedCollisionTypes keeps the ledger questions in a fixed order, so a fake
// ledger in a test and a real one in the cli answer in the same sequence.
func sortedCollisionTypes() []string {
	kinds := make([]string, 0, len(ValidCollisionTypes))
	for kind := range ValidCollisionTypes {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// spaceBucket is one physical Stage 1 unit: the threads of a single space.
type spaceBucket struct {
	space   string
	threads []trace.Thread
}

// partitionBySpace splits threads by trace.Thread.SpaceID. 设计规格 FR-3 L3
// forbids mixing spaces in one remote request, so a mixed selection must become
// several calls rather than one prompt. An empty SpaceID is its own bucket (not a
// merge target): it means "the source did not say", and guessing a space for it
// would be the very mixing the rule forbids. Buckets are sorted by space so the
// call order, the progress lines and the report are stable across runs.
func partitionBySpace(threads []trace.Thread) []spaceBucket {
	order := make([]string, 0, 2)
	bySpace := make(map[string][]trace.Thread, 2)
	for _, thread := range threads {
		if _, ok := bySpace[thread.SpaceID]; !ok {
			order = append(order, thread.SpaceID)
		}
		bySpace[thread.SpaceID] = append(bySpace[thread.SpaceID], thread)
	}
	sort.Strings(order)
	buckets := make([]spaceBucket, 0, len(order))
	for _, space := range order {
		buckets = append(buckets, spaceBucket{space: space, threads: bySpace[space]})
	}
	return buckets
}

// spaceLabel renders a space id for progress lines and error text. An unset
// SpaceID would otherwise print as a blank gap in "space %s", which reads like a
// formatting bug instead of the honest "the source did not say".
func spaceLabel(space string) string {
	if space == "" {
		return "(unset)"
	}
	return space
}

func stage1View(threads []trace.Thread) []map[string]any {
	out := make([]map[string]any, 0, len(threads))
	for _, thread := range threads {
		messages := make([]map[string]any, 0, len(thread.Messages))
		for _, msg := range thread.Messages {
			entry := map[string]any{"index": msg.Index, "role": msg.Role, "content": msg.Content, "is_error": msg.IsError}
			if msg.ToolName != "" {
				entry["tool_name"] = msg.ToolName
			}
			messages = append(messages, entry)
		}
		out = append(out, map[string]any{
			"thread_id":      thread.ID,
			"source_adapter": thread.Source,
			"space_id":       thread.SpaceID,
			"project_hint":   thread.ProjectHint,
			"messages":       messages,
		})
	}
	return out
}

// stage2BodyLimit is how much of one body the Stage 2 payload carries. It applies
// per body, not per skill: a candidate can arrive with three of them.
const stage2BodyLimit = 6000

// stage2View renders one candidate for the prompt. The prompt's second law is
// written against four inputs (Base / Upstream / Local / friction), so the payload
// has to carry all three text sides: sending Base twice — which is what a single
// cache/bases directory forced — makes upstream_upgrade unprovable and quietly
// collapses the engine to three inputs.
func stage2View(candidates []skill.Skill, recurred map[string]string, unobserved map[string][]audit.NoiseRule) []map[string]any {
	out := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		local := candidate.Local
		if local == "" {
			local = "(none: this skill has no local canonical copy yet)"
		}
		upstream, source := candidate.UpstreamBody, "fetched"
		if strings.TrimSpace(upstream) == "" {
			// No fetched snapshot (a cache written before the split, or a hand-seeded
			// fixture): Base is all we know, and saying so keeps the model from
			// inventing movement it cannot see.
			upstream, source = candidate.Base, "base"
		}
		view := map[string]any{
			"skill_name":      candidate.Name,
			"scope":           candidate.Scope,
			"upstream":        candidate.Upstream,
			"description":     candidate.Description,
			"tags":            candidate.Tags,
			"base":            truncateRunes(candidate.Base, stage2BodyLimit),
			"upstream_body":   truncateRunes(upstream, stage2BodyLimit),
			"upstream_source": source,
			"local":           truncateRunes(local, stage2BodyLimit),
			// Same estimator the gatekeeper bills at (runes/3): the model cannot
			// do zero-sum arithmetic against a budget it cannot see, and a count
			// computed here cannot disagree with the count the gate enforces.
			"local_tokens": len([]rune(candidate.Target()))/3 + 1,
		}
		// Only present when a guardrail for this skill already failed to hold; an
		// absent key and a false one must not look the same to the model.
		if note := recurred[strings.ToLower(candidate.Name)]; note != "" {
			view["recurred_after_fix"] = note
		}
		// The audit ledger is cumulative, so it can remember a rule the skill no
		// longer carries. Injecting such a stale row would ask the model to prune a
		// ghost; only rules still present in the body are evidence about this body.
		if candidate.DisableModelInvocation {
			view["disable_model_invocation"] = true
		}
		if rows := unobserved[strings.ToLower(candidate.Name)]; len(rows) > 0 && !candidate.DisableModelInvocation {
			target := candidate.Target()
			if _, body, err := skill.Parse(target); err == nil {
				target = body
			}
			normalizedBody := audit.NormalizeRuleText(target)
			items := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				needle := audit.NormalizeRuleText(row.RuleText)
				if needle == "" || !strings.Contains(normalizedBody, needle) {
					continue
				}
				items = append(items, map[string]any{
					"rule":       row.RuleText,
					"audit_runs": row.Runs,
					"first":      row.First.UTC().Format("2006-01-02"),
					"last":       row.Last.UTC().Format("2006-01-02"),
				})
			}
			if len(items) > 0 {
				view["unobserved_rules"] = items
			}
		}
		out = append(out, view)
	}
	return out
}

func truncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "\n…"
}

// StageFunc adapts a plain function to llm.Stage.
type StageFunc func(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error)

// Call implements llm.Stage.
func (f StageFunc) Call(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error) {
	return f(ctx, systemPrompt, userPayload, spaceID)
}

// NewRunner builds a runner bound to two gateways.
func NewRunner(traceGateway, collideGateway config.Gateway, cfg *config.Config) *Runner {
	traceClient := llm.New(cfg.Routing.TraceExtractor, traceGateway, cfg.Routing.PrivacySpaces)
	collideClient := llm.New(cfg.Routing.CollisionEngine, collideGateway, cfg.Routing.PrivacySpaces)
	budget := llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	}
	// One ledger for both stages. A Budget per client counted Stage 1 and Stage 2
	// separately, so the configured allowance was really twice as large.
	tracker := llm.NewBudgetTracker(budget)
	traceClient.SetBudgetTracker(tracker)
	collideClient.SetBudgetTracker(tracker)
	maxSkillTokens := cfg.Routing.Budgets.MaxSkillTokens
	if maxSkillTokens <= 0 {
		// Configs written before the key existed decode to zero; the budget they
		// ran under is the fallback, not an unlimited one.
		maxSkillTokens = 2500
	}
	return &Runner{
		Stage1:    StageFunc(traceClient.CompleteJSON),
		Stage2:    StageFunc(collideClient.CompleteJSON),
		reporters: []llm.UsageReporter{traceClient, collideClient},
		clients:   []*llm.Client{traceClient, collideClient},
		Options: Options{
			MinConfidence:  cfg.Routing.Budgets.MinConfidence,
			MaxSuggestions: cfg.Routing.Budgets.MaxSuggestionsPerReport,
			MaxSkillTokens: maxSkillTokens,
			TopK:           3,
			ReplayMessages: 80,
			MinScore:       1.0,
		},
	}
}

// uncitedWarning names the threads Stage 1 was given and did not cite, with the
// signal Stage 0 used to select each one.
//
// It fires only when the run produced no clusters at all. A patrol that cites three
// of twenty threads is normal work; a run that cites none of them is a disagreement
// between two filters, and the operator needs the signal names to decide which one
// to trust.
func uncitedWarning(threads []trace.Thread, decisions map[string]friction.Decision) string {
	var parts []string
	for _, thread := range threads {
		decision := decisions[thread.ID]
		if !strongFriction(decision) {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s (%.1f: %s)", thread.ID, decision.Score, strings.Join(decision.Signals, ", ")))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("stage 1 cited none of the %d selected thread(s), including %s; the screen found friction the extractor did not name, so check the prompt against those signals before trusting the silence",
		len(threads), strings.Join(parts, "; "))
}

// strongFriction is the bar for calling an uncited thread a disagreement.
//
// A thread that scraped past the screen on one extended-turn bonus is ordinary work
// the extractor is free to dismiss; a thread carrying corrections, a revert, or
// repeated failures is not. Warning about every quiet patrol would train the operator
// to ignore the warning exactly when it matters.
func strongFriction(decision friction.Decision) bool {
	if decision.Score >= 2.0 {
		return true
	}
	for _, signal := range decision.Signals {
		if strings.HasPrefix(signal, "consecutive_tool_errors") || strings.HasPrefix(signal, "repeated_tool_failures") ||
			strings.HasPrefix(signal, "user_corrections") || strings.HasPrefix(signal, "revert_signals") {
			return true
		}
	}
	return false
}
