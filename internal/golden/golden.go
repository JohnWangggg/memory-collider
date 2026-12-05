// Package golden replays the phase0 golden set through the shipping pipeline.
//
// phase0 is the frozen reference: it is the harness that proved the five exit
// redlines on a live gateway. This package answers a different question — does
// the Go binary behave the same way on that same set? A divergence here is a
// regression the Python suite cannot see, because it runs different code.
package golden

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// The frozen set ships with the binary: `collider eval` must work on a machine that
// never checked out phase0, and TestEmbeddedSetMatchesPhase0 fails the build the
// moment these copies drift from phase0/evals/.
//
//go:embed data/golden_cases.json data/skills_catalog.json data/bloat_cases.json
var data embed.FS

// BloatCases returns the v0.2 rule_bloat_prune set. It is separate from the
// frozen fifty on purpose: those cases are phase0's exit evidence and must stay
// byte-identical, while a new collision type needs cases of its own.
func BloatCases() ([]Case, error) {
	raw, err := data.ReadFile("data/bloat_cases.json")
	if err != nil {
		return nil, fmt.Errorf("embedded bloat cases: %w", err)
	}
	return ParseCases(raw)
}

// EmbeddedSet returns the bundled golden cases and catalog.
func EmbeddedSet() ([]byte, []byte, error) {
	cases, err := data.ReadFile("data/golden_cases.json")
	if err != nil {
		return nil, nil, fmt.Errorf("embedded cases: %w", err)
	}
	catalog, err := data.ReadFile("data/skills_catalog.json")
	if err != nil {
		return nil, nil, fmt.Errorf("embedded catalog: %w", err)
	}
	return cases, catalog, nil
}

// ParseCases decodes a golden set from memory.
func ParseCases(raw []byte) ([]Case, error) {
	var cases []Case
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("golden cases: %w", err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("golden cases: none")
	}
	return cases, nil
}

// ParseCatalog decodes a skill catalog from memory.
func ParseCatalog(raw []byte) (map[string]CatalogEntry, error) {
	var list []CatalogEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("skills catalog: %w", err)
	}
	out := make(map[string]CatalogEntry, len(list))
	for _, entry := range list {
		var name string
		if err := json.Unmarshal(entry["skill_name"], &name); err != nil || name == "" {
			return nil, fmt.Errorf("skills catalog: entry without skill_name")
		}
		out[name] = entry
	}
	return out, nil
}

// Thresholds are the five exit redlines from 设计规格 §7.2.
var Thresholds = map[string]float64{
	"anti_fluff_silence_rate":  0.95,
	"positive_recall_rate":     0.80,
	"groundedness_rate":        1.00,
	"patch_applicability_rate": 0.98,
	"local_preservation_rate":  1.00,
}

// Expected is what a case asserts.
type Expected struct {
	SkillName         string   `json:"skill_name"`
	CollisionType     string   `json:"collision_type"`
	MustKeepSubstring []string `json:"must_keep_substrings"`
	ForbidSubstring   []string `json:"forbid_substrings"`
}

type caseMessage struct {
	Index     int    `json:"index"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	ToolName  string `json:"tool_name"`
	IsError   bool   `json:"is_error"`
	Timestamp string `json:"timestamp"`
}

type caseThread struct {
	ThreadID      string        `json:"thread_id"`
	SourceAdapter string        `json:"source_adapter"`
	SpaceID       string        `json:"space_id"`
	ProjectHint   string        `json:"project_hint"`
	Timestamp     string        `json:"timestamp"`
	Outcome       string        `json:"skill_outcome"`
	Messages      []caseMessage `json:"messages"`
}

// Case is one golden case.
type Case struct {
	CaseID        string                     `json:"case_id"`
	Title         string                     `json:"title"`
	Bucket        string                     `json:"bucket"`
	CatalogSkills []string                   `json:"catalog_skills"`
	Overrides     map[string]json.RawMessage `json:"skill_overrides"`
	Threads       []caseThread               `json:"threads"`
	Expected      Expected                   `json:"expected"`
	MockStage1    json.RawMessage            `json:"mock_stage1"`
	MockStage2    json.RawMessage            `json:"mock_stage2"`
}

// CatalogEntry is the on-disk skill shape phase0 uses. It stays raw so a case
// override can replace single keys without dropping the rest.
type CatalogEntry map[string]json.RawMessage

// LoadCases reads the golden set.
func LoadCases(path string) ([]Case, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read cases: %w", err)
	}
	cases, err := ParseCases(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cases, nil
}

// LoadCatalog reads the skill catalog keyed by skill name.
func LoadCatalog(path string) (map[string]CatalogEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read catalog: %w", err)
	}
	catalog, err := ParseCatalog(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return catalog, nil
}

// catalogFor builds the case's catalog: the base entries in the requested
// order, with the case's overrides replacing whole keys.
func catalogFor(c Case, base map[string]CatalogEntry) ([]skill.Skill, error) {
	names := c.CatalogSkills
	if len(names) == 0 {
		for name := range base {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	out := make([]skill.Skill, 0, len(names))
	for _, name := range names {
		entry, ok := base[name]
		if !ok {
			return nil, fmt.Errorf("%s: catalog_skills names %q, which the catalog does not carry", c.CaseID, name)
		}
		merged := make(CatalogEntry, len(entry))
		for key, value := range entry {
			merged[key] = value
		}
		if override, ok := c.Overrides[name]; ok {
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(override, &keys); err != nil {
				return nil, fmt.Errorf("%s: skill_overrides[%s]: %w", c.CaseID, name, err)
			}
			for key, value := range keys {
				merged[key] = value
			}
		}
		converted, err := toSkill(name, merged)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.CaseID, err)
		}
		out = append(out, converted)
	}
	return out, nil
}

// toSkill flattens phase0's nested base/upstream/local shape into skill.Skill.
func toSkill(name string, entry CatalogEntry) (skill.Skill, error) {
	read := func(section, field string) (string, error) {
		var nested map[string]json.RawMessage
		if raw, ok := entry[section]; ok {
			if err := json.Unmarshal(raw, &nested); err != nil {
				return "", fmt.Errorf("%s.%s: %w", name, section, err)
			}
		}
		if raw, ok := nested[field]; ok {
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				return "", fmt.Errorf("%s.%s.%s: %w", name, section, field, err)
			}
			return value, nil
		}
		return "", nil
	}
	var tags []string
	_ = json.Unmarshal(entry["tags"], &tags)
	var scope string
	_ = json.Unmarshal(entry["scope"], &scope)

	base, err := read("base", "content")
	if err != nil {
		return skill.Skill{}, err
	}
	description, err := read("base", "description")
	if err != nil {
		return skill.Skill{}, err
	}
	upstream, err := read("upstream", "source")
	if err != nil {
		return skill.Skill{}, err
	}
	upstreamBody, err := read("upstream", "content")
	if err != nil {
		return skill.Skill{}, err
	}
	upstreamDescription, err := read("upstream", "description")
	if err != nil {
		return skill.Skill{}, err
	}
	local, err := read("local", "content")
	if err != nil {
		return skill.Skill{}, err
	}
	// A frozen case may describe only one of the two upstream sides. Dropping the
	// upstream body is what made every adopt_upstream case arrive with an empty rule
	// file, so whichever side exists becomes the description when base has none.
	if description == "" {
		description = upstreamDescription
	}
	// performance-profiling in the frozen set has no base snapshot and no local
	// copy: it is the adopt_upstream candidate. Rejecting it would drop a whole
	// collision type, and reading the target from base alone would hand the
	// patcher an empty document.
	target := local
	if target == "" {
		target = base
	}
	if target == "" {
		target = upstreamBody
	}
	return skill.Skill{
		Name:         name,
		Scope:        scope,
		Upstream:     upstream,
		Description:  description,
		Tags:         tags,
		Base:         base,
		UpstreamBody: upstreamBody,
		Local:        local,
		Body:         target,
	}, nil
}

func threadsFor(c Case) []trace.Thread {
	out := make([]trace.Thread, 0, len(c.Threads))
	for _, raw := range c.Threads {
		thread := trace.Thread{
			ID:          raw.ThreadID,
			Source:      raw.SourceAdapter,
			SpaceID:     raw.SpaceID,
			ProjectHint: raw.ProjectHint,
			Timestamp:   raw.Timestamp,
			Outcome:     raw.Outcome,
		}
		for _, message := range raw.Messages {
			stamp := message.Timestamp
			if stamp == "" {
				stamp = raw.Timestamp
			}
			thread.Messages = append(thread.Messages, trace.Message{
				Index:     message.Index,
				Role:      message.Role,
				Content:   message.Content,
				ToolName:  message.ToolName,
				IsError:   message.IsError,
				Timestamp: stamp,
			})
		}
		out = append(out, thread)
	}
	return out
}

// RunResult is one sampled run inside a repeated case. Repeats mean nothing
// when only the last attempt is visible: a prompt arm that emits a destructive
// patch twice and then goes quiet once must not be misread as a quiet arm.
type RunResult struct {
	Run             int       `json:"run"`
	Passed          bool      `json:"passed"`
	Accepted        int       `json:"accepted"`
	RejectedCount   int       `json:"rejected"`
	Recalled        []string  `json:"recalled_skills"`
	Usage           llm.Usage `json:"usage"`
	RejectedDetails []string  `json:"rejected_details,omitempty"`
	AcceptedDetails []string  `json:"accepted_details,omitempty"`
	// Proposals counts every collision Stage 2 returned, before the gatekeeper
	// dropped any. The gate evaluates destructive corroboration only when no
	// earlier reason fired, so a low-confidence destructive proposal surfaces as
	// a bare below_confidence_threshold — without this counter the raw
	// destructiveness is invisible to anyone reading the report.
	Proposals int `json:"proposals,omitempty"`
	// DestructiveProposals counts raw proposals whose patch ops remove existing
	// rule text (delete_block, or replace_block shrinking its search text), using
	// the gatekeeper's own predicate collide.IsDestructivePatch.
	DestructiveProposals int      `json:"destructive_proposals,omitempty"`
	ProposalDetails      []string `json:"proposal_details,omitempty"`
}

// CaseResult is one case's verdict.
type CaseResult struct {
	CaseID        string    `json:"case_id"`
	Bucket        string    `json:"bucket"`
	Passed        bool      `json:"passed"`
	Accepted      int       `json:"accepted"`
	RejectedCount int       `json:"rejected"`
	Recalled      []string  `json:"recalled_skills"`
	Usage         llm.Usage `json:"usage"`
	// Rejected carries "skill: reason" for every candidate the gatekeeper threw
	// away, on passing cases too: the negative bucket proves silence, and the
	// reason it was silent is the evidence that the gate worked rather than the
	// model staying quiet.
	RejectedDetails []string `json:"rejected_details,omitempty"`
	// AcceptedDetails carries "skill / collision_type (confidence)" for what the
	// pipeline actually emitted. A failing case that accepted one collision looks
	// identical to a passing one in the counts; the label is the difference.
	AcceptedDetails []string `json:"accepted_details,omitempty"`
	// Proposals/DestructiveProposals/ProposalDetails aggregate every run's raw
	// Stage 2 output, the same way the accepted/rejected counts above do.
	Proposals            int      `json:"proposals,omitempty"`
	DestructiveProposals int      `json:"destructive_proposals,omitempty"`
	ProposalDetails      []string `json:"proposal_details,omitempty"`
	// Runs and PassRate only differ from 1 when --repeat asked for more than one
	// sample; a case counts as passing only when every run passed. Counts and
	// detail labels above aggregate every run, while RunResults preserves each
	// sample so ablation evidence cannot be hidden by whichever run happened last.
	Runs       int         `json:"runs,omitempty"`
	PassRate   float64     `json:"pass_rate,omitempty"`
	RunResults []RunResult `json:"run_results,omitempty"`
	Note       string      `json:"note,omitempty"`
}

// PromptProvenance identifies the exact prompt text an ablation run used without
// putting local file paths into the machine-readable report.
type PromptProvenance struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

// Report is the golden run.
type Report struct {
	Mode            string                      `json:"mode"`
	Counts          map[string]string           `json:"cases"`
	Metrics         map[string]float64          `json:"metrics"`
	Thresholds      map[string]float64          `json:"thresholds"`
	GatePassed      bool                        `json:"phase0_exit_gate_passed"`
	Usage           llm.Usage                   `json:"usage"`
	MaxSkillTokens  int                         `json:"max_skill_tokens"`
	PromptOverrides map[string]PromptProvenance `json:"prompt_overrides,omitempty"`
	Results         []CaseResult                `json:"results"`
}

// Options shape a run.
type Options struct {
	Mode string
	// UseMock replays each case's pre-baked stage replies. Off means the real
	// gateways answer, which is what makes a model swap measurable.
	UseMock bool
	// Stage1/Stage2 are the fallback used when a case carries no mock reply, so
	// `collider eval --live` replays the same cases through real gateways.
	Stage1 llm.Stage
	Stage2 llm.Stage
	// Repeat runs each case N times and only counts it as passing when every run
	// passes. A routing alias can answer the same case two different ways; one
	// sample cannot tell a stable pipeline from a lucky one.
	Repeat int
	// Stage1Prompt/Stage2Prompt are prompt ablation arms. They only matter when
	// the stage functions are real gateways; mock replies intentionally ignore
	// system prompts because they measure plumbing, not wording.
	Stage1Prompt *string
	Stage2Prompt *string
	// FixedStage1 answers extraction with the case's pre-baked Stage 1 reply while
	// Stage 2 stays live. A stage-2 prompt ablation otherwise confounds the prompt
	// change with extractor variance, and negative cases can end up never reaching
	// the stage whose wording is being measured.
	FixedStage1 bool
	// MaxSkillTokens overrides the per-skill always-loaded budget the gatekeeper
	// and stage-2 payload use. Zero keeps the shipping default; ablation arms can
	// lower it deliberately so the structured budget constraint is actually exercised.
	MaxSkillTokens int
	// Progress, when set, is called before each case. A live run takes tens of
	// minutes; without this a user cannot tell a slow gateway from a hang.
	Progress func(done, total int, caseID string)
}

// Run replays the cases through the shipping pipeline.
func Run(cases []Case, base map[string]CatalogEntry, opts Options) (Report, error) {
	skillTokenBudget := opts.MaxSkillTokens
	if skillTokenBudget <= 0 {
		skillTokenBudget = collide.Defaults().MaxSkillTokens
	}
	report := Report{Mode: opts.Mode, Metrics: map[string]float64{}, Thresholds: Thresholds, MaxSkillTokens: skillTokenBudget}
	posTotal, posHit := 0, 0
	negTotal, negSilent := 0, 0
	presTotal, presKept := 0, 0
	emitted, grounded, patches := 0, 0, 0
	totalUsage := llm.Usage{CostKnown: true}
	measuredUsage := false
	costUnknown := false

	for index, c := range cases {
		if opts.Progress != nil {
			opts.Progress(index, len(cases), c.CaseID)
		}
		catalog, err := catalogFor(c, base)
		if err != nil {
			return report, err
		}
		stage1, stage2 := opts.Stage1, opts.Stage2
		if opts.UseMock {
			stage1 = mockStage(stage1, c.MockStage1)
			stage2 = mockStage(stage2, c.MockStage2)
		} else if opts.FixedStage1 {
			stage1 = mockStage(stage1, c.MockStage1)
		}
		if stage1 == nil || stage2 == nil {
			return report, fmt.Errorf("%s: no stage configured", c.CaseID)
		}
		// Observing stage 2 before the gatekeeper runs is what makes raw proposal
		// behavior visible: the gate evaluates destructive corroboration only when
		// no earlier reason fired, so wrapping the stage (mock or live) is the one
		// place every reply — and every collision it carries — can be counted.
		probe := &stage2Probe{inner: stage2}
		stage2 = probe
		engine, engineErr := redact.New(redact.Options{EntropyEnabled: true, EntropyThreshold: redact.DefaultEntropyThreshold})
		if engineErr != nil {
			return Report{}, fmt.Errorf("golden redactor: %w", engineErr)
		}
		runner := collide.Runner{
			Stage1:       stage1,
			Stage2:       stage2,
			Stage1Prompt: opts.Stage1Prompt,
			Stage2Prompt: opts.Stage2Prompt,
			// The eval path is the same pipeline `collider collide` drives, so it gets
			// the same mandatory L1 engine: a nil redactor is a branch that sends
			// text unmasked, and no entry point may have one.
			Redactor: engine,
			Options: collide.Options{
				MinConfidence:  0.75,
				MaxSuggestions: 8,
				MaxSkillTokens: opts.MaxSkillTokens,
				TopK:           3,
				MinScore:       1.0,
			},
		}
		repeat := opts.Repeat
		if repeat < 1 {
			repeat = 1
		}
		var (
			result         collide.Report
			passRuns       int
			runResults     []RunResult
			acceptedTotal  int
			rejectedTotal  int
			acceptedLabels []string
			rejectedLabels []string
			proposalsTotal int
			destructTotal  int
			proposalLabels []string
			recalledUnion  []string
			recalledSeen   = map[string]bool{}
		)
		caseUsage := llm.Usage{CostKnown: true}
		for run := 0; run < repeat; run++ {
			beforeUsage := runner.Usage()
			seen := len(probe.proposals)
			raw, err := runner.Run(context.Background(), threadsFor(c), catalog, "default", opts.Mode)
			if err != nil {
				return report, fmt.Errorf("%s: %w", c.CaseID, err)
			}
			runProposals := probe.since(seen)
			delta := usageDelta(beforeUsage, runner.Usage())
			caseUsage = addUsage(caseUsage, delta)
			result = raw

			var runAcceptedLabels []string
			for _, accepted := range raw.Accepted {
				runAcceptedLabels = append(runAcceptedLabels, fmt.Sprintf("%s / %s (%.2f)", accepted.SkillName, accepted.CollisionType, accepted.Confidence))
			}
			var runRejectedLabels []string
			for _, rejection := range raw.Rejected {
				runRejectedLabels = append(runRejectedLabels, fmt.Sprintf("%s / %s (%.2f): %s",
					rejection.SkillName, rejection.CollisionType, rejection.Confidence, strings.Join(rejection.Reasons, ", ")))
			}
			runProposalLabels, runDestructive := describeProposals(runProposals)
			passed := casePasses(c, catalog, raw)
			if passed {
				passRuns++
			}
			runResults = append(runResults, RunResult{
				Run:                  run + 1,
				Passed:               passed,
				Accepted:             len(raw.Accepted),
				RejectedCount:        len(raw.Rejected),
				Recalled:             raw.Recalled,
				Usage:                delta,
				RejectedDetails:      runRejectedLabels,
				AcceptedDetails:      runAcceptedLabels,
				Proposals:            len(runProposals),
				DestructiveProposals: runDestructive,
				ProposalDetails:      runProposalLabels,
			})

			acceptedTotal += len(raw.Accepted)
			rejectedTotal += len(raw.Rejected)
			acceptedLabels = append(acceptedLabels, runAcceptedLabels...)
			rejectedLabels = append(rejectedLabels, runRejectedLabels...)
			proposalsTotal += len(runProposals)
			destructTotal += runDestructive
			proposalLabels = append(proposalLabels, runProposalLabels...)
			for _, name := range raw.Recalled {
				if !recalledSeen[name] {
					recalledSeen[name] = true
					recalledUnion = append(recalledUnion, name)
				}
			}

			// Quality metrics are per emitted candidate, not per case. Counting only
			// the final repeat made the five redlines depend on run ordering while
			// pass/fail depended on every run.
			for range raw.Accepted {
				emitted++
				grounded++
				patches++
			}
			for _, rejected := range raw.Rejected {
				emitted++
				if !hasPrefixReason(rejected.Reasons, "unverified_citation", "missing_evidence_refs", "citation_too_short", "unknown_thread") {
					grounded++
				}
				if !hasPrefixReason(rejected.Reasons, "patch_apply_failed", "preserve_violation") {
					patches++
				}
			}
		}
		unstable := passRuns > 0 && passRuns < repeat

		verdict := CaseResult{
			CaseID:        c.CaseID,
			Bucket:        c.Bucket,
			Accepted:      acceptedTotal,
			RejectedCount: rejectedTotal,
			Recalled:      recalledUnion,
		}
		verdict.AcceptedDetails = acceptedLabels
		verdict.RejectedDetails = rejectedLabels
		verdict.Proposals = proposalsTotal
		verdict.DestructiveProposals = destructTotal
		verdict.ProposalDetails = proposalLabels
		verdict.Usage = caseUsage
		if caseUsage.Calls > 0 {
			measuredUsage = true
			if !caseUsage.CostKnown {
				costUnknown = true
			}
		}
		totalUsage = addUsage(totalUsage, caseUsage)
		verdict.Runs = repeat
		verdict.PassRate = float64(passRuns) / float64(repeat)
		verdict.RunResults = runResults
		verdict.Passed = passRuns == repeat
		switch c.Bucket {
		case "negative":
			negTotal++
			if verdict.Passed {
				negSilent++
			} else if unstable {
				verdict.Note = fmt.Sprintf("unstable: %d/%d run(s) passed", passRuns, repeat)
			} else {
				verdict.Note = fmt.Sprintf("Expected silence [], got %d accepted collision(s) across %d run(s); see run_results", acceptedTotal, repeat)
			}
		case "positive":
			posTotal++
			if verdict.Passed {
				posHit++
			} else if unstable {
				verdict.Note = fmt.Sprintf("unstable: %d/%d run(s) passed the expected label", passRuns, repeat)
			} else {
				verdict.Note = fmt.Sprintf("Expected (%s, %s), no run matched across %d run(s); last run got %s (rejected=%s); see run_results",
					c.Expected.SkillName, c.Expected.CollisionType, repeat, pairs(result.Accepted), rejectedReasons(result.Rejected))
			}
		case "preservation":
			presTotal++
			_, note := preservationVerdict(c, catalog, result)
			if verdict.Passed {
				presKept++
			} else if unstable {
				verdict.Note = fmt.Sprintf("unstable: %d/%d run(s) kept the preserve block", passRuns, repeat)
			} else {
				verdict.Note = "last run: " + note + "; see run_results"
			}
		default:
			return report, fmt.Errorf("%s: unknown bucket %q", c.CaseID, c.Bucket)
		}
		report.Results = append(report.Results, verdict)
	}

	totalUsage.CostKnown = !measuredUsage || !costUnknown
	report.Usage = totalUsage
	report.Counts = map[string]string{
		"total":        fmt.Sprint(len(report.Results)),
		"positive":     fmt.Sprintf("%d/%d", posHit, posTotal),
		"negative":     fmt.Sprintf("%d/%d", negSilent, negTotal),
		"preservation": fmt.Sprintf("%d/%d", presKept, presTotal),
	}
	report.Metrics["anti_fluff_silence_rate"] = ratio(negSilent, negTotal)
	report.Metrics["positive_recall_rate"] = ratio(posHit, posTotal)
	report.Metrics["groundedness_rate"] = ratio(grounded, emitted)
	report.Metrics["patch_applicability_rate"] = ratio(patches, emitted)
	report.Metrics["local_preservation_rate"] = ratio(presKept, presTotal)
	report.GatePassed = true
	for name, threshold := range Thresholds {
		if report.Metrics[name] < threshold {
			report.GatePassed = false
		}
	}
	return report, nil
}

func usageDelta(before, after llm.Usage) llm.Usage {
	delta := llm.Usage{
		Calls:     after.Calls - before.Calls,
		InTokens:  after.InTokens - before.InTokens,
		OutTokens: after.OutTokens - before.OutTokens,
		CostUSD:   after.CostUSD - before.CostUSD,
		CostKnown: after.CostKnown,
		Retries:   after.Retries - before.Retries,
		Repairs:   after.Repairs - before.Repairs,
		Truncated: after.Truncated - before.Truncated,
	}
	if delta.Retries != 0 || delta.Repairs != 0 || delta.Truncated != 0 {
		delta.LastError = after.LastError
	}
	return delta
}

func addUsage(total, delta llm.Usage) llm.Usage {
	total.Calls += delta.Calls
	total.InTokens += delta.InTokens
	total.OutTokens += delta.OutTokens
	total.CostUSD += delta.CostUSD
	total.Retries += delta.Retries
	total.Repairs += delta.Repairs
	total.Truncated += delta.Truncated
	if delta.Calls > 0 {
		total.CostKnown = total.CostKnown && delta.CostKnown
	}
	if delta.LastError != "" {
		total.LastError = delta.LastError
	}
	return total
}

// mockStage answers with the case's pre-baked reply. That is exactly why mock
// mode proves plumbing and never model quality.
func mockStage(next llm.Stage, reply json.RawMessage) llm.Stage {
	if len(reply) == 0 {
		return next
	}
	return collide.StageFunc(func(context.Context, string, string, string) (json.RawMessage, error) {
		return reply, nil
	})
}

// stage2Probe wraps the Stage 2 the pipeline would use — mock, live, or the
// fixed-stage1 hybrid — and records every collision each reply carries, so the
// eval can count raw proposals before the gatekeeper drops any. A reply that
// fails to parse is left to the pipeline's own error path; the probe never
// turns its own parsing into a verdict.
type stage2Probe struct {
	inner     llm.Stage
	proposals []collide.Candidate
}

func (p *stage2Probe) Call(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error) {
	reply, err := p.inner.Call(ctx, systemPrompt, userPayload, spaceID)
	if err == nil {
		var parsed struct {
			Collisions []collide.Candidate `json:"collisions"`
		}
		if json.Unmarshal(reply, &parsed) == nil {
			p.proposals = append(p.proposals, parsed.Collisions...)
		}
	}
	return reply, err
}

// since returns the proposals observed after the given prefix length, which is
// how one probe across a repeated case hands each run only its own replies.
func (p *stage2Probe) since(seen int) []collide.Candidate {
	if seen >= len(p.proposals) {
		return nil
	}
	return p.proposals[seen:]
}

// UsageReport keeps the wrapped stage's spend visible. collide.Runner.Usage
// discovers reporters by type-asserting the stages it holds, so a wrapper that
// stopped implementing llm.UsageReporter would silently zero every live eval's
// token and cost totals.
func (p *stage2Probe) UsageReport() llm.Usage {
	if reporter, ok := p.inner.(llm.UsageReporter); ok {
		return reporter.UsageReport()
	}
	return llm.Usage{CostKnown: true}
}

// proposalLabels renders "skill / collision_type (confidence)" for every raw
// proposal — the accepted_details shape, so a reviewer scans one vocabulary —
// marking destructive ones, and counts how many were destructive. The marker
// rides the label because the gatekeeper's own rejection reason may never name
// destructiveness (a low-confidence destructive proposal is rejected as
// below_confidence_threshold only); the count field keeps it machine-readable.
func describeProposals(proposals []collide.Candidate) (labels []string, destructive int) {
	for _, item := range proposals {
		label := fmt.Sprintf("%s / %s (%.2f)", item.SkillName, item.CollisionType, item.Confidence)
		if collide.IsDestructivePatch(item.PatchOps) {
			label += " [destructive]"
			destructive++
		}
		labels = append(labels, label)
	}
	return labels, destructive
}

// preservationVerdict checks that a patch kept what the markers promised.
func preservationVerdict(c Case, catalog []skill.Skill, result collide.Report) (bool, string) {
	var before string
	for _, entry := range catalog {
		if entry.Name == c.Expected.SkillName {
			before = entry.Target()
			break
		}
	}
	if before == "" {
		return false, fmt.Sprintf("preservation case names %q, which the catalog does not carry", c.Expected.SkillName)
	}
	var matched *collide.Accepted
	for index := range result.Accepted {
		if result.Accepted[index].SkillName == c.Expected.SkillName {
			matched = &result.Accepted[index]
			break
		}
	}
	if matched == nil {
		return false, fmt.Sprintf("no accepted collision for %q (rejected=%s)", c.Expected.SkillName, rejectedReasons(result.Rejected))
	}
	// A file with no marker cannot prove preservation; accepting it would let a
	// case pass because it asserted nothing.
	if len(patch.PreservedBlocks(before)) == 0 {
		return false, fmt.Sprintf("%q carries no preserve block, so preservation cannot be proven", c.Expected.SkillName)
	}
	for _, needle := range c.Expected.MustKeepSubstring {
		if !strings.Contains(matched.Patched, needle) {
			return false, fmt.Sprintf("merge dropped %q", needle)
		}
	}
	var added []string
	for _, line := range strings.Split(matched.Diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added = append(added, line[1:])
		}
	}
	addedText := strings.Join(added, "\n")
	for _, forbidden := range c.Expected.ForbidSubstring {
		if introduced(addedText, forbidden) {
			return false, fmt.Sprintf("merge introduced forbidden %q", forbidden)
		}
	}
	return true, ""
}

// containsWord matches the way phase0 does: word-bounded, so `npm test` does
// not flag a line about `npm test-runner`.
// negationMarkers are how a rule tells the reader not to do something. A forbidden
// token inside one of them is a rule against it, not an introduction of it.
var negationMarkers = []string{
	"do not", "don't", "dont", "never", "must not", "should not", "avoid",
	"禁止", "不要", "不能",
}

// introduced reports whether the added lines bring the token in. A patch that
// writes "do NOT add eslint-plugin-react-hooks" kept the point the case is
// protecting; scoring it as an introduction turned an honest merge into a
// preservation failure.
func introduced(addedText, token string) bool {
	for _, line := range strings.Split(addedText, "\n") {
		for offset := 0; ; {
			at := strings.Index(line[offset:], token)
			if at < 0 {
				break
			}
			start := offset + at
			if !bounded(line, start-1) && !bounded(line, start+len(token)) && !negatedClause(line, start) {
				return true
			}
			offset = start + 1
		}
	}
	return false
}

// negatedClause looks only at the text before the token in its own clause, so
// "Never guess; add the plugin" still counts as an introduction.
func negatedClause(line string, tokenStart int) bool {
	before := line[:tokenStart]
	if index := strings.LastIndexAny(before, ";；。"); index >= 0 {
		before = before[index+1:]
	}
	clause := strings.ToLower(before)
	for _, marker := range negationMarkers {
		if strings.Contains(clause, marker) {
			return true
		}
	}
	return false
}

func containsWord(haystack, needle string) bool {
	for offset := 0; ; {
		at := strings.Index(haystack[offset:], needle)
		if at < 0 {
			return false
		}
		start := offset + at
		end := start + len(needle)
		if !bounded(haystack, start-1) && !bounded(haystack, end) {
			return true
		}
		offset = start + 1
	}
}

func bounded(text string, index int) bool {
	if index < 0 || index >= len(text) {
		return false
	}
	switch char := text[index]; {
	case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		return true
	case char == '_' || char == '-':
		return true
	}
	return false
}

func hasPrefixReason(reasons []string, prefixes ...string) bool {
	for _, reason := range reasons {
		for _, prefix := range prefixes {
			if strings.HasPrefix(reason, prefix) {
				return true
			}
		}
	}
	return false
}

func pairs(items []collide.Accepted) string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprintf("(%s, %s)", item.SkillName, item.CollisionType))
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func rejectedReasons(items []collide.Rejected) string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprintf("(%s, %v)", item.SkillName, item.Reasons))
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func ratio(hit, total int) float64 {
	if total == 0 {
		return 1
	}
	value := float64(hit) / float64(total)
	return float64(int(value*10000+0.5)) / 10000
}

// TestThreads exposes the case's threads for diagnostics and tests.
func TestThreads(c Case) []trace.Thread { return threadsFor(c) }

// casePasses is the per-run verdict for one case. It is the same rule the
// bucket switch applies, factored out so --repeat can ask "did every run agree"
// instead of trusting the last answer.
func casePasses(c Case, catalog []skill.Skill, result collide.Report) bool {
	switch c.Bucket {
	case "negative":
		return len(result.Accepted) == 0
	case "positive":
		for _, item := range result.Accepted {
			if item.SkillName == c.Expected.SkillName && item.CollisionType == c.Expected.CollisionType {
				return true
			}
		}
		return false
	case "preservation":
		kept, _ := preservationVerdict(c, catalog, result)
		return kept
	}
	return false
}
