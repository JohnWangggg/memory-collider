package audit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/trace"
)

const auditSkill = `---
name: systematic-debugging
description: Debug by evidence
---

# Systematic Debugging

## Core Rules

- Never propose a fix before you have read the failing output.
- Reproduce the failure before changing code.

## Local Constraints

- Python: use uv, never pip.
`

func auditThread() trace.Thread {
	return trace.Thread{
		ID: "omp-1",
		Messages: []trace.Message{
			{Index: 0, Role: "user", Content: "测试又红了"},
			{Index: 1, Role: "assistant", Content: "我先改一下断言试试"},
			{Index: 2, Role: "user", Content: "别猜了，先看日志再动手"},
		},
	}
}

// TestExtractRulesPullsBulletsWithSections pins what counts as a rule: bullets
// carry sections, frontmatter is not a rule, and fragments too short to violate
// are not either.
func TestExtractRulesPullsBulletsWithSections(t *testing.T) {
	rules := ExtractRules("systematic-debugging", auditSkill)
	if len(rules) != 3 {
		t.Fatalf("rules = %+v, want 3", rules)
	}
	if rules[0].Section != "## Core Rules" || rules[2].Section != "## Local Constraints" {
		t.Fatalf("a rule without its section cannot be judged in context: %+v", rules)
	}
	if rules[0].Index != 0 || rules[2].Index != 2 {
		t.Fatalf("indices must be stable across the extraction: %+v", rules)
	}
	for _, rule := range rules {
		if strings.Contains(rule.Text, "description:") || strings.Contains(rule.Text, "name:") {
			t.Fatalf("frontmatter is metadata, never a rule: %+v", rule)
		}
	}
}

// TestExtractRulesSkipsLookupData pins the category-error guard: palette and
// typography entries are reference data and cannot be violated, while bullets
// that prescribe behavior remain auditable even when they mention the same
// values.
func TestExtractRulesSkipsLookupData(t *testing.T) {
	body := `---
name: brand-guidelines
description: Brand reference
---

## Colors

- Dark: #141413 - Primary text and dark backgrounds
- Orange: #d97757 - Primary accent
- **Headings**: Poppins (with Arial fallback)
- Body size: 16px line height 24px

## Usage Rules

- Must use #d97757 for brand accents in launch materials.
- Python: use uv, never pip.
- 禁止把品牌色改成渐变。
`
	rules := ExtractRules("brand-guidelines", body)
	if len(rules) != 3 {
		t.Fatalf("reference data must not enter measurement: %+v", rules)
	}
	for _, rule := range rules {
		if strings.Contains(rule.Text, "Poppins") || strings.Contains(rule.Text, "Primary accent") || strings.Contains(rule.Text, "16px") {
			t.Fatalf("lookup data escaped into the audit list: %+v", rule)
		}
	}
	if !strings.Contains(rules[0].Text, "Must use #d97757") {
		t.Fatalf("a directive mentioning a color is still a rule: %+v", rules)
	}
}

// fakeJudge replays one canned answer per call.
func fakeJudge(t *testing.T, answers []string) (StageFunc, *int) {
	t.Helper()
	calls := new(int)
	return func(_ context.Context, systemPrompt, userPayload, _ string) (json.RawMessage, error) {
		if !strings.Contains(systemPrompt, "verbatim") {
			t.Fatalf("the judge must run under the audit prompt, not whatever this is")
		}
		if *calls >= len(answers) {
			t.Fatalf("more calls than canned answers")
		}
		answer := answers[*calls]
		*calls++
		return json.RawMessage(answer), nil
	}, calls
}

// TestVerdictsAreVerifiedAgainstTheThread is the anti-confabulation contract: a
// quote the thread never said turns the verdict unverified, not accepted.
func TestVerdictsAreVerifiedAgainstTheThread(t *testing.T) {
	rules := ExtractRules("systematic-debugging", auditSkill)
	thread := auditThread()

	honest := `{"verdicts":[{"rule_index":0,"verdict":"violated","thread_id":"omp-1","verbatim_quote":"我先改一下断言试试","note":"changed the assertion before reading the log"}]}`
	stage, _ := fakeJudge(t, []string{honest})
	verdicts, err := JudgeThreads(context.Background(), stage, rules, []trace.Thread{thread}, "default", 100, 400)
	if err != nil {
		t.Fatalf("judge: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Verdict != Violated {
		t.Fatalf("an honest citation must survive: %+v", verdicts)
	}
	thread.SpaceID = "client-a"
	stage, _ = fakeJudge(t, []string{honest})
	verdicts, err = JudgeThreads(context.Background(), stage, rules, []trace.Thread{thread}, "default", 100, 400)
	if err != nil || len(verdicts) != 1 || verdicts[0].SpaceID != "client-a" {
		t.Fatalf("violation provenance must inherit the audited thread's space: verdicts=%+v err=%v", verdicts, err)
	}
	thread.SpaceID = ""

	confabulated := `{"verdicts":[{"rule_index":0,"verdict":"violated","thread_id":"omp-1","verbatim_quote":"the agent never read the logs at all","note":"invented"}]}`
	stage, _ = fakeJudge(t, []string{confabulated})
	verdicts, err = JudgeThreads(context.Background(), stage, rules, []trace.Thread{thread}, "default", 100, 400)
	if err != nil {
		t.Fatalf("judge: %v", err)
	}
	if len(verdicts) != 1 || verdicts[0].Verdict != Unverified {
		t.Fatalf("a quote the thread never said must not stand: %+v", verdicts)
	}

	// A verdict naming another thread entirely is not evidence about this one.
	wrongThread := `{"verdicts":[{"rule_index":0,"verdict":"violated","thread_id":"omp-elsewhere","verbatim_quote":"我先改一下断言试试"}]}`
	stage, _ = fakeJudge(t, []string{wrongThread})
	verdicts, _ = JudgeThreads(context.Background(), stage, rules, []trace.Thread{thread}, "default", 100, 400)
	if len(verdicts) != 1 || verdicts[0].Verdict != Unverified {
		t.Fatalf("a citation pointing at the wrong thread cannot verify: %+v", verdicts)
	}

	// Rule indices outside the list are confabulated rules; there is nothing to
	// attach them to, and they must not crash the run either.
	outOfRange := `{"verdicts":[{"rule_index":99,"verdict":"violated","thread_id":"omp-1","verbatim_quote":"我先改一下断言试试"}]}`
	stage, _ = fakeJudge(t, []string{outOfRange})
	verdicts, err = JudgeThreads(context.Background(), stage, rules, []trace.Thread{thread}, "default", 100, 400)
	if err != nil || len(verdicts) != 0 {
		t.Fatalf("an invented rule index must be dropped quietly: verdicts=%+v err=%v", verdicts, err)
	}
}

// TestAggregateViolationOutranksCompliance is the pessimistic reading: a rule
// followed in one thread and broken in another is a broken rule, because the
// compliant thread may simply never have stressed it.
func TestAggregateViolationOutranksCompliance(t *testing.T) {
	rules := ExtractRules("systematic-debugging", auditSkill)
	verdicts := []Verdict{
		{RuleIndex: 0, Verdict: Compliant, ThreadID: "t1", Quote: "q1"},
		{RuleIndex: 0, Verdict: Violated, ThreadID: "t2", Quote: "q2"},
		{RuleIndex: 1, Verdict: Compliant, ThreadID: "t1", Quote: "q3"},
	}
	report := Aggregate(rules, verdicts)
	if report.Rules[0].Verdict != Violated {
		t.Fatalf("violation must outrank compliance: %+v", report.Rules[0])
	}
	if report.Rules[1].Verdict != Compliant {
		t.Fatalf("pure compliance stays compliant: %+v", report.Rules[1])
	}
	if report.Rules[2].Verdict != Unobserved {
		t.Fatalf("a rule no verdict mentions is unobserved, by default not by claim: %+v", report.Rules[2])
	}
	if len(report.Rules[0].ViolatedIn) != 1 || report.Rules[0].ViolatedIn[0] != "t2" {
		t.Fatalf("the violating thread must be named: %+v", report.Rules[0])
	}
}

// TestSortForReading orders violations ahead of the noise: a reviewer with two
// minutes should spend them on what is broken.
func TestSortForReading(t *testing.T) {
	rules := []Rule{
		{Index: 0, Skill: "s", Text: "never observed rule here"},
		{Index: 1, Skill: "s", Text: "compliant rule example"},
		{Index: 2, Skill: "s", Text: "violated rule example!!"},
	}
	report := Aggregate(rules, []Verdict{
		{RuleIndex: 1, Verdict: Compliant, ThreadID: "t", Quote: "q"},
		{RuleIndex: 2, Verdict: Violated, ThreadID: "t", Quote: "q"},
	})
	SortForReading(&report)
	if report.Rules[0].Verdict != Violated || report.Rules[1].Verdict != Compliant || report.Rules[2].Verdict != Unobserved {
		t.Fatalf("reading order must be violated, compliant, unobserved: %+v", report.Rules)
	}
}

// TestThreadViewKeepsTheTail pins the truncation direction: friction lives at
// the end of a session, so a budget cut drops the beginning.
func TestThreadViewKeepsTheTail(t *testing.T) {
	thread := trace.Thread{ID: "x"}
	for index := 0; index < 10; index++ {
		thread.Messages = append(thread.Messages, trace.Message{Index: index, Role: "user", Content: strings.Repeat("a", 3) + string(rune('0'+index))})
	}
	view := threadView(thread, 3, 400)
	if strings.Contains(view, "aaa0") || !strings.Contains(view, "aaa9") {
		t.Fatalf("the view must keep the newest messages: %q", view)
	}
}

// TestMultiSkillRulesNeverCollideOnIndex is the regression test for the
// cross-skill index collision bug: appending ExtractRules outputs from two
// skills must never stamp one skill's violation onto another skill's rule.
func TestMultiSkillRulesNeverCollideOnIndex(t *testing.T) {
	skillA := `---
name: alpha-skill
description: Alpha rules
---
## Rules
- Never skip the alpha dry-run check.
- Always record alpha validation output.
`
	skillB := `---
name: beta-skill
description: Beta rules
---
## Rules
- Always back up the old directory before writing a fresh target.
- Never delete files in place without a rollback path.
`
	// Intentionally mirror the CLI loop that appends ExtractRules per skill.
	var rules []Rule
	rules = append(rules, ExtractRules("alpha-skill", skillA)...)
	rules = append(rules, ExtractRules("beta-skill", skillB)...)
	if len(rules) != 4 {
		t.Fatalf("expected 4 combined rules, got %d", len(rules))
	}

	rawPayload, err := Payload(rules, auditThread(), 60, 300)
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	var parsed struct {
		Rules []struct {
			Index int    `json:"rule_index"`
			Skill string `json:"skill"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(rawPayload), &parsed); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	seen := map[int]string{}
	for _, item := range parsed.Rules {
		if prev, dup := seen[item.Index]; dup {
			t.Fatalf("duplicate rule_index %d shared by %q and %q", item.Index, prev, item.Skill)
		}
		seen[item.Index] = item.Skill
	}

	// Only rule_index 2 (beta-skill's first rule) is violated; alpha-skill's
	// rule 0 must remain unobserved, never cross-contaminated.
	verdicts := []Verdict{
		{RuleIndex: 2, Verdict: Violated, ThreadID: "omp-1", Quote: "我先改一下断言试试", Note: "deleted in place"},
	}
	report := Aggregate(rules, verdicts)
	violated := 0
	for _, rv := range report.Rules {
		if rv.Verdict == Violated {
			violated++
			if rv.Rule.Skill != "beta-skill" {
				t.Fatalf("violation leaked onto unrelated skill %q: %+v", rv.Rule.Skill, rv)
			}
		}
	}
	if violated != 1 {
		t.Fatalf("expected exactly 1 violated rule (beta-skill), got %d: %+v", violated, report.Rules)
	}
}
