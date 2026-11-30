package friction

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/trace"
)

func msg(index int, role, content string) trace.Message {
	return trace.Message{Index: index, Role: role, Content: content}
}

func toolMsg(index int, name, content string, isError bool) trace.Message {
	return trace.Message{Index: index, Role: "tool", Content: content, ToolName: name, IsError: isError}
}

func thread(messages ...trace.Message) trace.Thread {
	return trace.Thread{ID: "t1", Source: "omp", Messages: messages}
}

func TestToolErrorsPassAndCleanChatDoesNot(t *testing.T) {
	failing := thread(
		msg(0, "user", "fix the build"),
		msg(1, "assistant", "[tool_call:bash] go build ./..."),
		toolMsg(2, "bash", "undefined: Memory Collider", true),
		msg(3, "assistant", "[tool_call:bash] go build ./..."),
		toolMsg(4, "bash", "undefined: Memory Collider", true),
	)
	if decision := Screen(failing, Options{}); !decision.Passed {
		t.Fatalf("two consecutive errors must pass: %+v", decision)
	}

	clean := thread(
		msg(0, "user", "add a flag"),
		msg(1, "assistant", "Done, added --json."),
	)
	if decision := Screen(clean, Options{}); decision.Passed {
		t.Fatalf("clean chat must not pass: %+v", decision)
	}
}

func TestRevertSignalIgnoresProseAndGrepPatterns(t *testing.T) {
	prose := thread(
		msg(0, "user", "让证书和 IP 对不对得上"),
		msg(1, "assistant", "git 提示 (use \"git restore <file>...\" to discard changes in working directory) 只是帮助文本"),
		msg(2, "assistant", "ai-rulec 的 rollback 子命令语义还没定"),
	)
	decision := Screen(prose, Options{})
	for _, signal := range decision.Signals {
		if signal == "revert_signals:1" || signal == "revert_signals:2" || signal == "revert_signals:3" {
			t.Fatalf("prose must not count as a revert: %+v", decision)
		}
	}
	if decision.Passed {
		t.Fatalf("nothing actionable here: %+v", decision)
	}

	typed := thread(
		msg(0, "user", "grep -rn \"reboot\\|revert\" --include=*.md ."),
	)
	if decision := Screen(typed, Options{}); decision.Passed {
		t.Fatalf("a grep pattern is not a correction: %+v", decision)
	}
}

func TestUserCorrectionAndRealRevertStillCount(t *testing.T) {
	corrected := thread(
		msg(0, "user", "加了 useCallback 之后还是报错"),
		msg(1, "user", "别猜了，先看日志"),
	)
	decision := Screen(corrected, Options{})
	if !decision.Passed {
		t.Fatalf("explicit correction must pass: %+v", decision)
	}

	reverted := thread(
		msg(0, "user", "git reset --hard HEAD~1"),
	)
	if decision := Screen(reverted, Options{}); !decision.Passed {
		t.Fatalf("a user-typed revert command must pass: %+v", decision)
	}
}

func TestReplayWindowGivesEachFailureItsOwnLineBeforeItsContext(t *testing.T) {
	var messages []trace.Message
	for i := range 300 {
		messages = append(messages, msg(i, "assistant", "filler"))
	}
	messages[50] = toolMsg(50, "bash", "old failure", true)
	messages[280] = toolMsg(280, "bash", "recent failure", true)
	trimmed := ReplayWindow(thread(messages...), 6, 2, 2)

	if len(trimmed.Messages) != 6 {
		t.Fatalf("expected 6 messages, got %d", len(trimmed.Messages))
	}
	kept := map[int]bool{}
	previous := -1
	for _, m := range trimmed.Messages {
		kept[m.Index] = true
		if m.Index <= previous {
			t.Fatalf("indices must stay ordered and unique: %v", trimmed.Messages)
		}
		previous = m.Index
	}
	// Every failure keeps its own line, the recent one keeps both neighbours, and
	// the newest message stays because the watermark reads it.
	for _, want := range []int{50, 279, 280, 281, 299} {
		if !kept[want] {
			t.Fatalf("index %d missing from window: %v", want, trimmed.Messages)
		}
	}
	if kept[0] || kept[1] {
		t.Fatalf("the opening must lose the budget to the failures: %v", trimmed.Messages)
	}
}

func TestReplayWindowKeepsContextOnBothSidesOfAFailure(t *testing.T) {
	// Original indices start high so any renumbering is immediately visible.
	var messages []trace.Message
	for i := range 200 {
		index := 500 + i
		messages = append(messages, msg(index, "assistant", fmt.Sprintf("turn %d", index)))
	}
	messages[100] = toolMsg(600, "bash", "boom", true)

	trimmed := ReplayWindow(thread(messages...), 12, 1, 2)
	if len(trimmed.Messages) > 12 {
		t.Fatalf("window grew past its budget: %d", len(trimmed.Messages))
	}
	kept := map[int]bool{}
	for _, m := range trimmed.Messages {
		kept[m.Index] = true
		if m.Index < 500 {
			t.Fatalf("index %d was renumbered", m.Index)
		}
		if want := messages[m.Index-500].Content; m.Content != want {
			t.Fatalf("index %d points at %q, want %q", m.Index, m.Content, want)
		}
	}
	for _, want := range []int{599, 600, 601} {
		if !kept[want] {
			t.Fatalf("context around the failure lost index %d: %v", want, trimmed.Messages)
		}
	}
}

func TestReplayWindowMergesOverlappingFailureWindows(t *testing.T) {
	var messages []trace.Message
	for i := range 100 {
		messages = append(messages, msg(i, "assistant", "filler"))
	}
	messages[40] = toolMsg(40, "bash", "boom", true)
	messages[42] = toolMsg(42, "edit", "boom", true)

	trimmed := ReplayWindow(thread(messages...), 30, 2, 2)
	seen := map[int]int{}
	for _, m := range trimmed.Messages {
		seen[m.Index]++
	}
	for i := 38; i <= 44; i++ {
		if seen[i] != 1 {
			t.Fatalf("index %d kept %d times, want once: %v", i, seen[i], trimmed.Messages)
		}
	}
}

func TestReplayWindowWithoutErrorsKeepsHeadThenTail(t *testing.T) {
	var messages []trace.Message
	for i := range 300 {
		messages = append(messages, msg(i, "assistant", "filler"))
	}
	trimmed := ReplayWindow(thread(messages...), 10, 2, 2)
	if len(trimmed.Messages) != 10 {
		t.Fatalf("expected 10, got %d", len(trimmed.Messages))
	}
	if trimmed.Messages[0].Index != 0 || trimmed.Messages[1].Index != 1 {
		t.Fatalf("head not preserved: %v", trimmed.Messages[:2])
	}
	if trimmed.Messages[9].Index != 299 {
		t.Fatalf("tail not preserved: %d", trimmed.Messages[9].Index)
	}
}

func TestReplayWindowIsANoopWhenSmall(t *testing.T) {
	small := thread(msg(0, "user", "hi"))
	if trimmed := ReplayWindow(small, 50, 3, 2); trimmed.Messages[0].Content != "hi" {
		t.Fatal("small thread must pass through")
	}
	if trimmed := ReplayWindow(small, 0, 3, 2); len(trimmed.Messages) != 1 {
		t.Fatal("non-positive budget must mean no budget")
	}
}

func TestSameToolFailureLoopIsOneCappedSignal(t *testing.T) {
	var messages []trace.Message
	for i := range 40 {
		messages = append(messages, toolMsg(i, "bash", "make: *** [all] Error 2", true))
	}
	decision := Screen(thread(messages...), Options{})

	if decision.ToolErrors != 40 {
		t.Fatalf("every failure must still be counted: %+v", decision)
	}
	// One dead loop is one finding; the retries past the cap only live in
	// repeat_count, and the loop is not reported a second time as a repeated
	// failure.
	if len(decision.Signals) != 2 {
		t.Fatalf("a single loop must stay one signal plus the turn count: %v", decision.Signals)
	}
	if decision.Signals[0] != "consecutive_tool_errors:bash:3 repeat_count:40" {
		t.Fatalf("loop signal = %q", decision.Signals[0])
	}
	if !strings.HasPrefix(decision.Signals[1], "extended_turns:") {
		t.Fatalf("unexpected second signal: %q", decision.Signals[1])
	}
	if decision.Score != 2.0 {
		t.Fatalf("40 identical retries must not inflate the score: %v", decision.Score)
	}
}

func TestScatteredFailuresStillReportRepeatedToolFailures(t *testing.T) {
	messages := []trace.Message{
		toolMsg(0, "bash", "boom", true),
		toolMsg(1, "bash", "ok", false),
		toolMsg(2, "bash", "boom", true),
		toolMsg(3, "bash", "ok", false),
		toolMsg(4, "bash", "boom", true),
	}
	decision := Screen(thread(messages...), Options{})
	var repeated string
	for _, signal := range decision.Signals {
		if strings.HasPrefix(signal, "repeated_tool_failures") {
			repeated = signal
		}
	}
	if !strings.Contains(repeated, "bash:3") {
		t.Fatalf("failures that are not one run must still be reported: %v", decision.Signals)
	}
}

func TestGenuineQuestionIsNotACorrection(t *testing.T) {
	for _, text := range []string{"让证书和 IP 对不对得上", "这样写对不对", "你看好不好", "是不是这样"} {
		if isCorrectionZH(text) {
			t.Fatalf("%q is a question, not a correction", text)
		}
	}
	question := thread(msg(0, "user", "让证书和 IP 对不对得上"))
	decision := Screen(question, Options{})
	if decision.Passed {
		t.Fatalf("a question must not look like friction: %+v", decision)
	}
	for _, signal := range decision.Signals {
		if strings.HasPrefix(signal, "user_corrections") {
			t.Fatalf("a question must not count as a correction: %v", decision.Signals)
		}
	}
}

func TestRealComplaintStillCounts(t *testing.T) {
	if !isCorrectionZH("又不对了") {
		t.Fatal("又不对了 is a complaint")
	}
	complaint := thread(msg(0, "user", "又不对了"))
	decision := Screen(complaint, Options{})
	if !decision.Passed {
		t.Fatalf("a complaint must still pass: %+v", decision)
	}
	found := false
	for _, signal := range decision.Signals {
		found = found || signal == "user_corrections:1"
	}
	if !found {
		t.Fatalf("complaint signal missing: %v", decision.Signals)
	}
}

// writeClaudeLoop writes a Claude Code session in which the same tool fails
// `failures` times in a row.
func writeClaudeLoop(t *testing.T, failures int) string {
	t.Helper()
	lines := []string{`{"type":"user","message":{"role":"user","content":"fix the build"}}`}
	for i := range failures {
		id := fmt.Sprintf("tu_%d", i)
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"bash","input":{"command":"make"}}]}}`, id),
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"is_error":true,"content":"make: *** [all] Error 2"}]}}`, id),
		)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestClaudeCodeBashLoopFoldsIntoOneSignal(t *testing.T) {
	loaded, err := trace.LoadClaudeCodeJSONL(writeClaudeLoop(t, 4))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, m := range loaded.Messages {
		if m.Role == trace.RoleTool && m.ToolName != "Bash" {
			t.Fatalf("a tool result must carry its tool's name, got %q", m.ToolName)
		}
	}

	decision := Screen(loaded, Options{})
	if decision.ToolErrors != 4 {
		t.Fatalf("want 4 errors, got %+v", decision)
	}
	if len(decision.Signals) != 1 || decision.Signals[0] != "consecutive_tool_errors:Bash:3 repeat_count:4" {
		t.Fatalf("one stuck Bash loop must be one finding: %v", decision.Signals)
	}
}
