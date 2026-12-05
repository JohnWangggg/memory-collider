package collide

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/friction"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// assumedOutputRatio is how much output text a call is budgeted to return per input
// token. It exists because the answer is only known after the money is spent; the
// estimate is a preflight guard, not an invoice. Observed on real runs: clusters run
// 600–2500 output tokens against 8k–40k input, i.e. under a third.
const assumedOutputRatio = 1.0 / 3.0

// estimateOutputFloor keeps a tiny prompt from estimating a zero-token reply.
const estimateOutputFloor = 400

// Estimate is the preflight cost of a run: what `--dry-run` prints before any token
// is spent (需求 §6.3 预算硬门禁). Stage 1 is exact — the payload is built here — while
// Stage 2 is an upper bound because the cluster count only exists after Stage 1.
type Estimate struct {
	Screened      int           `json:"threads_screened"`
	Selected      int           `json:"threads_selected"`
	TokensScanned int           `json:"tokens_scanned"`
	Stage1        StageEstimate `json:"stage1"`
	Stage2        StageEstimate `json:"stage2"`
	Total         StageEstimate `json:"total"`
	Local         bool          `json:"local_gateways"`
	Notes         []string      `json:"notes,omitempty"`
}

// StageEstimate is one side of the bill.
type StageEstimate struct {
	Gateway   string  `json:"gateway"`
	Model     string  `json:"model"`
	InTokens  int     `json:"input_tokens"`
	OutTokens int     `json:"output_tokens"`
	InputUSD  float64 `json:"input_usd"`
	OutputUSD float64 `json:"output_usd"`
	TotalUSD  float64 `json:"total_usd"`
	// CostKnown says whether the dollar fields are a real estimate rather than
	// the accidental zero produced by a remote gateway without pricing_per_1m.
	CostKnown  bool `json:"cost_known"`
	Local      bool `json:"local"`
	UpperBound bool `json:"upper_bound,omitempty"`
}

// Preflight screens the threads and prices the two prompts without calling anything.
// It is the only honest way to answer "what will this cost": after Stage 1 starts,
// the answer is already being paid for.
func Preflight(threads []trace.Thread, catalog []skill.Skill, opts Options, redactor *redact.Engine, stage1GW, stage2GW config.Gateway, known []Cluster) (Estimate, error) {
	opts = opts.withDefaults()
	// A stage that is never invoked costs nothing in this run. priceStage replaces
	// these zero-cost placeholders as soon as a payload exists.
	estimate := Estimate{
		Stage1: StageEstimate{CostKnown: true},
		Stage2: StageEstimate{CostKnown: true},
		Total:  StageEstimate{CostKnown: true},
	}
	if stage1GW.IsLocal && stage2GW.IsLocal {
		estimate.Local = true
	}

	var selected []trace.Thread
	for _, thread := range threads {
		estimate.Screened++
		estimate.TokensScanned += thread.Tokens()
		if friction.Screen(thread, friction.Options{MinScore: opts.MinScore}).Passed {
			selected = append(selected, thread)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return len(selected[i].Messages) > len(selected[j].Messages)
	})
	if opts.MaxTraces > 0 && len(selected) > opts.MaxTraces {
		selected = selected[:opts.MaxTraces]
	}
	estimate.Selected = len(selected)
	if known != nil {
		// A reviewed checkpoint already names the clusters and the threads they quote;
		// the trace source does not have to be reachable to price the resume. The
		// lock is applied here for the same reason the run applies it before Stage 2:
		// a confirmed-local project's clusters are not part of any bill, and pricing
		// them would quote a transmission that will never happen.
		// Assignment, not :=, which would shadow the parameter inside this block and
		// leave the bill priced from the unfiltered checkpoint.
		var withheld map[string]int
		known, withheld = SendableClusters(known, opts.WithheldProjects)
		if len(withheld) > 0 {
			total := 0
			for _, count := range withheld {
				total += count
			}
			estimate.Notes = append(estimate.Notes, fmt.Sprintf(
				"privacy: %d cluster(s) of confirmed-local projects are not part of this estimate and never reach Stage 2", total))
		}
		clusterBudget := encodedTokens(known)
		estimate.Stage1 = StageEstimate{Gateway: stage1GW.Model, Model: stage1GW.Model, CostKnown: true, Local: stage1GW.IsLocal}
		estimate.Stage2 = priceStage(stage2GW, largestTargets(catalog, opts.TopK, opts.MaxSkillTokens)+clusterBudget, true)
		estimate.Total = sumStages(estimate.Stage1, estimate.Stage2)
		estimate.Total.Gateway = "both"
		estimate.Total.Model = stage1GW.Model
		if stage1GW.Model != stage2GW.Model {
			estimate.Total.Model = stage1GW.Model + " + " + stage2GW.Model
		}
		estimate.Notes = append(estimate.Notes,
			"stage 1 is already paid for by the reviewed checkpoint; only stage 2 is priced")
		addMissingPricingNote(&estimate)
		return estimate, nil
	}
	if len(selected) == 0 {
		estimate.Notes = append(estimate.Notes, "no thread passed the friction screen; nothing would be sent")
		addMissingPricingNote(&estimate)
		return estimate, nil
	}

	payloadThreads := make([]trace.Thread, 0, len(selected))
	for _, thread := range selected {
		window := friction.ReplayWindow(thread, opts.ReplayMessages, 3, 2)
		if redactor != nil {
			// The estimate has to mask exactly what the real payload masks, or it
			// prices a payload nobody will send: same fields, same helper.
			window, _ = maskThreadFields(redactor, window)
		}
		payloadThreads = append(payloadThreads, window)
	}
	stage1Payload, err := json.Marshal(map[string]any{"threads": stage1View(payloadThreads)})
	if err != nil {
		return estimate, err
	}
	estimate.Stage1 = priceStage(stage1GW, trace.EstimateTokens(string(stage1Payload)), false)

	// Stage 2 sees every cluster plus the recalled skills. The skills are the part
	// that can be bounded up front: the widest the prompt can get is the top-K
	// largest targets, one per candidate, plus a cluster block that has to fit in the
	// same conversation.
	skillTokens := largestTargets(catalog, opts.TopK, opts.MaxSkillTokens)
	// A cluster's evidence quotes are verbatim spans of the thread it came from; 400
	// tokens per selected thread is the observed ceiling in the golden set.
	clusterBudget := 400 * len(selected)
	tokens := skillTokens + clusterBudget
	estimate.Stage2 = priceStage(stage2GW, tokens, true)

	estimate.Total = sumStages(estimate.Stage1, estimate.Stage2)
	estimate.Total.Gateway = "both"
	estimate.Total.Model = stage1GW.Model
	if stage1GW.Model != stage2GW.Model {
		estimate.Total.Model = stage1GW.Model + " + " + stage2GW.Model
	}
	if !estimate.Stage2.Local {
		perThread := clusterBudget / len(selected)
		estimate.Notes = append(estimate.Notes,
			fmt.Sprintf("stage 2 is an upper bound: %d token(s) of skill targets for top_k=%d plus %d token(s) of cluster block per selected thread",
				skillTokens, opts.TopK, perThread))
	}
	if estimate.Local {
		estimate.Notes = append(estimate.Notes, "both gateways are local: no per-token bill")
	}
	addMissingPricingNote(&estimate)
	return estimate, nil
}

func priceStage(gw config.Gateway, inTokens int, upperBound bool) StageEstimate {
	outTokens := roundUpTokens(inTokens)
	if gw.IsLocal {
		// The budget gate ignores cost for local gateways; the estimate must agree, or
		// a user reads a dollar figure for a machine they own.
		return StageEstimate{Gateway: gw.Model, Model: gw.Model, InTokens: inTokens, OutTokens: outTokens, CostKnown: true, Local: true, UpperBound: upperBound}
	}
	return StageEstimate{
		Gateway:    gw.Model,
		Model:      gw.Model,
		InTokens:   inTokens,
		OutTokens:  outTokens,
		InputUSD:   float64(inTokens) / 1e6 * gw.PricingPer1M.Input,
		OutputUSD:  float64(outTokens) / 1e6 * gw.PricingPer1M.Output,
		TotalUSD:   float64(inTokens)/1e6*gw.PricingPer1M.Input + float64(outTokens)/1e6*gw.PricingPer1M.Output,
		CostKnown:  gw.PricingPer1M.Input != 0 || gw.PricingPer1M.Output != 0,
		UpperBound: upperBound,
	}
}

func roundUpTokens(inTokens int) int {
	out := int(float64(inTokens) * assumedOutputRatio)
	if out < estimateOutputFloor {
		return estimateOutputFloor
	}
	return out
}

func sumStages(left, right StageEstimate) StageEstimate {
	return StageEstimate{
		InTokens:  left.InTokens + right.InTokens,
		OutTokens: left.OutTokens + right.OutTokens,
		InputUSD:  left.InputUSD + right.InputUSD,
		OutputUSD: left.OutputUSD + right.OutputUSD,
		TotalUSD:  left.TotalUSD + right.TotalUSD,
		CostKnown: costPartKnown(left) && costPartKnown(right),
		Local:     left.Local && right.Local,
	}
}

func costPartKnown(stage StageEstimate) bool {
	return (stage.InTokens == 0 && stage.OutTokens == 0) || stage.CostKnown
}

// addMissingPricingNote names the stage whose dollar figure is unavailable. The
// token estimate is still useful, and hiding the gap behind $0.0000 is exactly how
// a token-only deployment starts looking free.
func addMissingPricingNote(estimate *Estimate) {
	var stages []string
	if estimate.Stage1.InTokens > 0 && !estimate.Stage1.CostKnown {
		stages = append(stages, "stage 1")
	}
	if estimate.Stage2.InTokens > 0 && !estimate.Stage2.CostKnown {
		stages = append(stages, "stage 2")
	}
	if len(stages) > 0 {
		estimate.Notes = append(estimate.Notes,
			"dollar cost is unknown for "+strings.Join(stages, " and ")+": remote gateway has no pricing_per_1m; token counts are still estimated")
	}
}

// stage2SkillView caps one skill's contribution to the Stage 2 payload: the prompt
// carries base, upstream_body and local, each cut at stage2BodyLimit runes. Pricing
// only the target would bill a single body for a request that sends up to three.
func stage2SkillViewTokens(candidate skill.Skill) int {
	total := 0
	for _, body := range []string{candidate.Base, candidate.UpstreamBody, candidate.Local} {
		if body == "" {
			continue
		}
		if runes := []rune(body); len(runes) > stage2BodyLimit {
			body = string(runes[:stage2BodyLimit])
		}
		total += trace.EstimateTokens(body)
	}
	// The two sentinel strings the view substitutes for "nothing here" are not free.
	if total == 0 {
		total = trace.EstimateTokens("(none: this skill has no local canonical copy yet)")
	}
	return total
}

// largestTargets bounds Stage 2's skill block: the K widest skills a recall could
// return, each priced at what stage2View actually sends.
func largestTargets(catalog []skill.Skill, topK, _ int) int {
	sizes := make([]int, 0, len(catalog))
	for _, candidate := range catalog {
		sizes = append(sizes, stage2SkillViewTokens(candidate))
	}
	sort.Sort(sort.Reverse(sort.IntSlice(sizes)))
	if topK <= 0 || topK > len(sizes) {
		topK = len(sizes)
	}
	total := 0
	for _, size := range sizes[:topK] {
		total += size
	}
	return total
}

// encodedTokens sizes a checkpoint's cluster block exactly as it will be sent.
func encodedTokens(clusters []Cluster) int {
	encoded, err := json.Marshal(map[string]any{"clusters": clusters})
	if err != nil {
		return 0
	}
	return trace.EstimateTokens(string(encoded))
}

// RedactedMessage is one replay-window message with the masking the gateway would
// receive. L4 requires a human to look at this before anything leaves the machine.
type RedactedMessage struct {
	Index    int    `json:"index"`
	Role     string `json:"role"`
	ToolName string `json:"tool_name,omitempty"`
	IsError  bool   `json:"is_error,omitempty"`
	Content  string `json:"content"`
}

// RedactedThread is one thread's outbound view plus what masking did to it.
type RedactedThread struct {
	ThreadID string `json:"thread_id"`
	Source   string `json:"source"`
	SpaceID  string `json:"space_id"`
	// ProjectHint is masked like every other outbound field: it is an absolute
	// path, so the audit has to show the copy the gateway would see, not the
	// local one.
	ProjectHint string            `json:"project_hint,omitempty"`
	Messages    []RedactedMessage `json:"messages"`
	Stats       redact.Stats      `json:"redactions"`
}

// PreviewRedaction renders exactly what Stage 1 would send, after L1/L2 masking, with
// no gateway call and no file write. It is the audit half of --inspect-redaction.
func PreviewRedaction(threads []trace.Thread, opts Options, redactor *redact.Engine) []RedactedThread {
	opts = opts.withDefaults()
	selected := make([]trace.Thread, 0, len(threads))
	for _, thread := range threads {
		if friction.Screen(thread, friction.Options{MinScore: opts.MinScore}).Passed {
			selected = append(selected, thread)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return len(selected[i].Messages) > len(selected[j].Messages)
	})
	if opts.MaxTraces > 0 && len(selected) > opts.MaxTraces {
		selected = selected[:opts.MaxTraces]
	}
	out := make([]RedactedThread, 0, len(selected))
	for _, thread := range selected {
		window := friction.ReplayWindow(thread, opts.ReplayMessages, 3, 2)
		preview := RedactedThread{ThreadID: thread.ID, Source: thread.Source, SpaceID: thread.SpaceID}
		if redactor != nil {
			// The preview is the human's audit of exactly what Runner.redactThread
			// produces; one helper for both keeps them from drifting apart.
			var stats redact.Stats
			window, stats = maskThreadFields(redactor, window)
			preview.Stats = stats
		}
		preview.ProjectHint = window.ProjectHint
		for _, msg := range window.Messages {
			preview.Messages = append(preview.Messages, RedactedMessage{
				Index: msg.Index, Role: msg.Role, ToolName: msg.ToolName, IsError: msg.IsError, Content: msg.Content,
			})
		}
		out = append(out, preview)
	}
	return out
}
