// Package friction screens raw traces for real friction (设计规格 FR-3, Stage 0).
package friction

import (
	"fmt"
	"regexp"
	"sort"

	"github.com/johnwangggg/memory-collider/internal/trace"
)

// Decision is Stage 0's verdict on one thread.
type Decision struct {
	ThreadID       string   `json:"thread_id"`
	Passed         bool     `json:"passed"`
	Score          float64  `json:"friction_score"`
	Signals        []string `json:"signals"`
	ToolErrors     int      `json:"tool_errors"`
	Messages       int      `json:"messages"`
	EstimatedToken int      `json:"estimated_tokens"`
}

// Options tune the screen.
type Options struct {
	MinScore      float64
	MinMessages   int
	MaxCandidates int
}

// maxConsecutiveFailures bounds how much evidence one dead loop may produce. The
// same command failing forty times is one finding with a repeat count, not forty
// separate ones: past the cap the run is only tallied, so a runaway retry loop
// cannot inflate the signal list or the score it is worth.
const maxConsecutiveFailures = 3

var (
	correctionEN = regexp.MustCompile(`(?i)\b(stop guessing|wrong approach|don'?t guess|still failing|same error|that broke|not what i asked|didn'?t work|try again)\b`)
	correctionZH = regexp.MustCompile(`不对|别猜|别再猜|不是这个意思|又错了|还是报错|回滚|撤销|先看日志|先跑测试|没生效|越改越乱|引入了新\s*bug|死循环|怎么又`)
	revertCmd    = regexp.MustCompile(`(?i)\b(git\s+(?:checkout|reset|revert|restore)|rollback)\b`)
)

// Screen scores one thread. The revert signal is restricted to user turns and to
// tool calls: on real data, prose about a `rollback` subcommand and a user's own
// grep pattern both look like reverts and are not.
func Screen(thread trace.Thread, opts Options) Decision {
	if opts.MinScore <= 0 {
		opts.MinScore = 1.0
	}
	decision := Decision{ThreadID: thread.ID, Messages: len(thread.Messages)}

	consecutive := 0     // the current unbroken run of tool failures, any tool
	peakConsecutive := 0 // the longest such run in the thread
	runTool := ""        // tool of the current same-tool run
	runLen := 0          // length of that run
	longestRun := 0      // the longest same-tool run, the one dead loop worth reporting
	longestTool := ""
	corrections := 0
	reverts := 0
	failuresByTool := map[string]int{}
	longestRunByTool := map[string]int{}

	for _, msg := range thread.Messages {
		decision.EstimatedToken += trace.EstimateTokens(msg.Content)
		if msg.IsError {
			decision.ToolErrors++
			consecutive++
			if consecutive > peakConsecutive {
				peakConsecutive = consecutive
			}
			name := msg.ToolName
			if name == "" {
				name = "tool"
			}
			if name == runTool {
				runLen++
			} else {
				runTool, runLen = name, 1
			}
			if runLen > longestRunByTool[name] {
				longestRunByTool[name] = runLen
			}
			if runLen > longestRun {
				longestRun, longestTool = runLen, name
			}
			failuresByTool[name]++
			continue
		}
		if msg.Role == trace.RoleTool {
			consecutive = 0
			runTool, runLen = "", 0
		}
		if msg.Role == trace.RoleUser && (correctionEN.MatchString(msg.Content) || isCorrectionZH(msg.Content)) {
			corrections++
		}
		if msg.Role == trace.RoleUser || (msg.Role == trace.RoleAssistant && msg.ToolName != "") {
			if revertCmd.MatchString(msg.Content) {
				reverts++
			}
		}
	}

	score := 0.0
	switch {
	case longestRun >= 2:
		score += 1.5
		decision.Signals = append(decision.Signals, consecutiveSignal(longestTool, longestRun))
	case peakConsecutive >= 2:
		score += 1.5
		decision.Signals = append(decision.Signals, consecutiveSignal("", peakConsecutive))
	case decision.ToolErrors >= 2:
		score += 1.0
		decision.Signals = append(decision.Signals, fmt.Sprintf("multiple_tool_errors:%d", decision.ToolErrors))
	}
	// A loop is already reported once by consecutive_tool_errors; counting its
	// failures again here would make one dead loop look like two findings. Only a
	// run long enough to be reported as a loop is discounted.
	var repeated []string
	for tool, count := range failuresByTool {
		covered := 0
		if longestRunByTool[tool] >= 2 {
			covered = longestRunByTool[tool]
		}
		if scattered := count - covered; scattered >= 3 {
			repeated = append(repeated, fmt.Sprintf("%s:%d", tool, scattered))
		}
	}
	if len(repeated) > 0 {
		sort.Strings(repeated)
		score += 1.0
		decision.Signals = append(decision.Signals, "repeated_tool_failures:"+joinList(repeated))
	}
	if corrections > 0 {
		score += 1.2 * float64(min(corrections, 3))
		decision.Signals = append(decision.Signals, fmt.Sprintf("user_corrections:%d", corrections))
	}
	if reverts > 0 {
		score += 1.0
		decision.Signals = append(decision.Signals, fmt.Sprintf("revert_signals:%d", reverts))
	}
	if offset := len(thread.Messages); offset >= 16 && (decision.ToolErrors >= 1 || corrections >= 1) {
		score += 0.5
		decision.Signals = append(decision.Signals, fmt.Sprintf("extended_turns:%d", offset))
	}
	switch thread.Outcome {
	case "failed", "completed_with_deviation", "abandoned":
		score += 2.0
		decision.Signals = append(decision.Signals, "skill_outcome:"+thread.Outcome)
	}

	decision.Score = round2(score)
	decision.Passed = decision.Score >= opts.MinScore
	return decision
}

// isCorrectionZH reports a Chinese correction. `不对` is ambiguous on its own —
// 对不对得上 is a genuine question, not a complaint — so the rune after it decides.
// RE2 has no lookahead, so the check happens here instead of in the pattern.
func isCorrectionZH(text string) bool {
	blocking := map[rune]bool{'对': true, '得': true, '齐': true, '称': true, '上': true}
	for _, match := range correctionZH.FindAllStringIndex(text, -1) {
		if text[match[0]:match[1]] != "不对" {
			return true
		}
		before := []rune(text[:match[0]])
		after := []rune(text[match[1]:])
		// 对不对 / 对不对得上: the A-not-A reduplication asks a question, and the
		// match is its second half, so what follows no longer decides.
		if len(before) > 0 && before[len(before)-1] == '对' {
			continue
		}
		if len(after) == 0 || !blocking[after[0]] {
			return true
		}
	}
	return false
}

// consecutiveSignal folds a run of failures into one finding. Past
// maxConsecutiveFailures the retries of a dead loop are still tallied in
// repeat_count, but they no longer add evidence: a single stuck loop must not
// turn a thread into hundreds of findings.
func consecutiveSignal(tool string, run int) string {
	value := fmt.Sprintf("%d", min(run, maxConsecutiveFailures))
	if tool != "" {
		value = tool + ":" + value
	}
	signal := "consecutive_tool_errors:" + value
	if run > maxConsecutiveFailures {
		signal += fmt.Sprintf(" repeat_count:%d", run)
	}
	return signal
}

// ReplayWindow returns the messages worth sending to Stage 1: the thread's last
// message, context around every failure, and the opening (intent). Indices stay
// original so evidence refs remain verifiable and a watermark can still tell where
// the thread ended.
//
// Context grows out from each failure one ring at a time: the failure line itself
// first, then its two neighbours, then the next ring, and windows that overlap are
// merged because every added index is recorded once. The old code filled each
// failure's block linearly and from the outside in, so a tight budget could spend
// itself on the left of a window and drop the failure line itself.
func ReplayWindow(thread trace.Thread, maxMessages, errorWindow, headKeep int) trace.Thread {
	if maxMessages <= 0 || len(thread.Messages) <= maxMessages {
		return thread
	}
	if errorWindow <= 0 {
		errorWindow = 3
	}
	if headKeep <= 0 {
		headKeep = 2
	}
	last := len(thread.Messages) - 1
	keep := make(map[int]bool, maxMessages)
	var indices []int
	add := func(i int) {
		if i < 0 || i > last || keep[i] || len(keep) >= maxMessages {
			return
		}
		keep[i] = true
		indices = append(indices, i)
	}

	// The newest message anchors the watermark: the next run must not re-send what
	// this one already read, so it is kept before any context is spent.
	add(last)
	var failures []int
	for pos := last; pos >= 0; pos-- {
		if thread.Messages[pos].IsError {
			failures = append(failures, pos)
		}
	}
	for ring := 0; ring <= errorWindow && len(keep) < maxMessages; ring++ {
		for _, pos := range failures {
			add(pos - ring)
			add(pos + ring)
		}
	}
	// The opening carries the intent; it is filled once the failures have their
	// nearest context.
	for i := range headKeep {
		add(i)
	}
	// A short tail still frames where the thread landed.
	for pos := last - 1; pos >= 0 && len(keep) < maxMessages; pos-- {
		add(pos)
	}
	sort.Ints(indices)

	window := thread
	window.Messages = make([]trace.Message, 0, len(indices))
	for _, i := range indices {
		window.Messages = append(window.Messages, thread.Messages[i])
	}
	return window
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

func joinList(items []string) string {
	out := "{"
	for i, item := range items {
		if i > 0 {
			out += ", "
		}
		out += "'" + item + "'"
	}
	return out + "}"
}
