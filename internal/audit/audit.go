// Package audit answers the question collision reports cannot: not "what went
// wrong" but "of the rules I already have, which ones are actually working".
// Every rule in every local skill is classified against real sessions as
// compliant, violated, or unobserved — the trace2rules insight that a rule
// nobody ever triggers is dead weight, and a rule everybody violates is a
// trigger problem, not a missing rule.
//
// The audit changes no skill and consumes no watermark: its output is a report
// for a human, because a verdict about a rule is only as good as the evidence a
// reviewer can follow back to the thread. Its one write is the append-only
// verdict ledger, the memory that lets several independent audits corroborate a
// later prune.
package audit

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

//go:embed prompts/audit_judge.md
var judgePrompt string

// JudgePrompt is exported for the tests that pin the prompt's contract.
func JudgePrompt() string { return judgePrompt }

// Verdicts as the model may emit them. unobserved never travels: it is the
// default the absence of a verdict means, and making the model say it would
// only invite it to claim attention it never paid.
const (
	Compliant = "compliant"
	Violated  = "violated"

	// Unobserved and Unverified are derived, never model output. Unverified is
	// what a verdict becomes when its quote cannot be found in the thread it
	// cites: the model said something, but nobody can follow it back.
	Unobserved = "unobserved"
	Unverified = "unverified"
)

// Rule is one auditable line of a skill body: a bullet with the section it
// lives under, because "use uv, never pip" means nothing without knowing it
// was written under Local Constraints.
type Rule struct {
	Index   int    `json:"index"`
	Skill   string `json:"skill"`
	Section string `json:"section,omitempty"`
	Text    string `json:"text"`
	// Source is the file the rule was extracted from. The verdict ledger
	// carries it so consumers can join evidence back to the file that held
	// the rule — and to the shadow version history of that file — instead of
	// knowing only the rule text.
	Source string `json:"source,omitempty"`
}

// Verdict is one judgement about one rule in one thread.
type Verdict struct {
	RuleIndex int    `json:"rule_index"`
	Verdict   string `json:"verdict"`
	ThreadID  string `json:"thread_id"`
	// ThreadTS is the audited thread's own timestamp, copied from the trace at
	// judgement time. It is what lets later consumers tell behavior that
	// happened before a rule existed apart from behavior the rule governed.
	ThreadTS string `json:"thread_ts,omitempty"`
	// SpaceID is local provenance, not model output: the violation detail log
	// inherits it so collision feedback can keep one space's evidence inside
	// that space's Stage 2 request.
	SpaceID string `json:"space_id,omitempty"`
	Quote   string `json:"verbatim_quote,omitempty"`
	Note    string `json:"note,omitempty"`
}

// RuleVerdict is the aggregate for one rule across every audited thread.
type RuleVerdict struct {
	Rule
	// ThreadEnd is the latest thread timestamp among the threads behind the
	// verdict, so the ledger can tell pre-adoption baseline behavior apart
	// from post-adoption treatment.
	ThreadEnd string `json:"thread_end,omitempty"`
	// ViolatedEnd is the latest timestamp among the threads the violation was
	// actually seen in. Aggregating across every verdicted thread leaks: a
	// violation witnessed before adoption would otherwise hide behind a newer
	// compliant thread's timestamp and count as post-adoption evidence.
	ViolatedEnd  string   `json:"violated_end,omitempty"`
	Verdict      string   `json:"verdict"`
	CompliantIn  []string `json:"compliant_in,omitempty"`
	ViolatedIn   []string `json:"violated_in,omitempty"`
	UnverifiedIn []string `json:"unverified_in,omitempty"`
	Evidence     []string `json:"evidence,omitempty"`
	Note         string   `json:"note,omitempty"`
}

// Report is one audit run.
type Report struct {
	// Judge is the gateway that produced the verdicts. Fast-gateway sweeps are
	// affordable enough to scan months of history, but their verdicts are
	// noisier — recording provenance lets high-stakes consumers weigh them
	// accordingly instead of treating every row as equal evidence.
	Judge     string        `json:"judge,omitempty"`
	Rules     []RuleVerdict `json:"rules"`
	Threads   int           `json:"threads"`
	Verdicts  int           `json:"verdicts"`
	Discarded int           `json:"discarded"`
}

// Directive-signal matching, applied to a copy of the bullet with markdown
// emphasis stripped. A bullet earns measurement budget only when it tells the
// agent to do something; reference data (palettes, glossaries, schema notes)
// and third-person system documentation cannot be violated, and auditing them
// — "the thread never used brand color #d97757" — produced 90% noise rows in
// the first production ledger. The filter never rewrites the text: identity
// hashes stay stable whether or not a bullet is measured.
var (
	directiveCN  = regexp.MustCompile(`必须|须|禁止|严禁|不得|不要|先|再|应当|应该|需要|按|优先|仅|只|统一|强制|确保|保证|避免|拒绝|遵循|遵守|执行|使用|采用|运行|检查|验证|确认|记录|写入|保留|删除|命名|复制|不许|勿|切记|务必|一律|用|报|取|建|置空|写成|配置|记|回写|复用|核对|补`)
	directiveEN  = regexp.MustCompile(`(?i)\b(use|never|always|must|don't|do not|avoid|prefer|keep|run|check|write|read|create|add|test|verify|follow|place|put|store|copy|ensure|make|set|ask|confirm|require|reject|strip|open|scan|grep|navigate|take|identify|execute|inspect|apply|provide|include|decide|help|draft|rewrite|repeat|wait|answer|share|summarize|reproduce|fix|build|install|commit|push|edit|remove|delete|save|start|stop)\b`)
	referenceSig = regexp.MustCompile(`(?i)#[0-9a-f]{6}|#[0-9a-f]{3}\b|\d+pt\b|\d+px\b|font fallback`)
)

// auditable reports whether a bullet is a behavioral directive rather than
// reference data. Reference markers (hex colors, point sizes) without any
// directive word are noise; the same markers under a directive ("must use
// #FF6B6B") stay measurable.
func auditable(text string) bool {
	probe := strings.TrimLeft(strings.ReplaceAll(text, "*", ""), " \t_`>")
	directive := directiveCN.MatchString(probe) || directiveEN.MatchString(probe)
	if !directive {
		// Context-prefixed rules — "Python: use uv, never pip." — carry their
		// scope before a colon and the directive after it.
		if colon := strings.IndexAny(probe, ":："); colon > 0 && colon < 40 {
			rest := strings.TrimSpace(probe[colon+1:])
			directive = directiveCN.MatchString(rest) || directiveEN.MatchString(rest)
		}
	}
	if referenceSig.MatchString(probe) && !directive {
		return false
	}
	return directive
}

// ExtractRules pulls the auditable bullets out of one skill body. Bullets are
// the unit because that is how rules are written in every catalog fixture and
// every real SKILL.md the project ships; a paragraph of prose is guidance, not
// a checkable rule. Frontmatter is metadata and never a rule.
func ExtractRules(skillName, body string) []Rule {
	_, text, err := skill.Parse(body)
	if err == nil {
		body = text
	}
	var rules []Rule
	section := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			section = trimmed
			continue
		}
		if !isBullet(trimmed) {
			continue
		}
		text := strings.TrimSpace(trimmed[strings.Index(trimmed, " ")+1:])
		if len([]rune(text)) < 8 {
			// "- yes" is not a rule anyone can violate; demanding a minimum length
			// keeps the judge from auditing filler.
			continue
		}
		if !auditable(text) {
			continue
		}
		rules = append(rules, Rule{Index: len(rules), Skill: skillName, Section: section, Text: text})
	}
	return rules
}

func isBullet(trimmed string) bool {
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
		return true
	}
	// Numbered rules ("1. do this") are bullets with extra steps.
	if len(trimmed) > 3 && trimmed[0] >= '1' && trimmed[0] <= '9' {
		dot := strings.Index(trimmed, ". ")
		if dot > 0 && dot <= 2 {
			return true
		}
	}
	return false
}

// threadView renders one thread for the judge: user and assistant turns only,
// newest-heavy, because the verdict needs what the agent did and what the user
// said back, not the tool output it happened through.
func threadView(thread trace.Thread, maxMessages, maxRunes int) string {
	var lines []string
	for _, message := range thread.Messages {
		if message.Role != trace.RoleUser && message.Role != trace.RoleAssistant {
			continue
		}
		text := strings.TrimSpace(message.Content)
		if text == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%d %s] %s", message.Index, message.Role, truncateRunes(text, maxRunes)))
	}
	if len(lines) > maxMessages {
		lines = lines[len(lines)-maxMessages:]
	}
	return strings.Join(lines, "\n")
}

func truncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// ReindexRules returns a copy of rules with unique 0-based indices matching
// slice positions. Callers that concatenate ExtractRules outputs from multiple
// skills must reindex before judging or aggregating; Payload, JudgeThreads, and
// Aggregate also enforce this invariant defensively so verdicts can never bleed
// across skills that share a local rule index.
func ReindexRules(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	for i, rule := range rules {
		rule.Index = i
		out[i] = rule
	}
	return out
}

// Payload builds the user payload for one thread: every rule once, the thread
// after. One call per thread keeps the cost proportional to what was read
// rather than to the square of rules times threads.
func Payload(rules []Rule, thread trace.Thread, maxMessages, maxRunes int) (string, error) {
	rules = ReindexRules(rules)
	type ruleView struct {
		Index   int    `json:"rule_index"`
		Skill   string `json:"skill"`
		Section string `json:"section,omitempty"`
		Rule    string `json:"rule"`
	}
	views := make([]ruleView, 0, len(rules))
	for _, rule := range rules {
		views = append(views, ruleView{Index: rule.Index, Skill: rule.Skill, Section: rule.Section, Rule: rule.Text})
	}
	payload := map[string]any{
		"rules":     views,
		"thread_id": thread.ID,
		"thread":    threadView(thread, maxMessages, maxRunes),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// StageFunc is the subset of llm.Stage the judge needs, redeclared so audit
// does not import the collide pipeline it is not part of.
type StageFunc func(ctx context.Context, systemPrompt, userPayload, spaceID string) (json.RawMessage, error)

// judgeResponse is the model's answer shape.
type judgeResponse struct {
	Verdicts []Verdict `json:"verdicts"`
}

// fold collapses whitespace and full-width forms the way quoteInThread does in
// the collide gatekeeper: a citation that differs only in a full-width comma is
// still the honest citation.
func fold(text string) string {
	return strings.Join(strings.Fields(norm.NFKC.String(text)), " ")
}

func quoteInMessages(messages []string, quote string) bool {
	needle := fold(quote)
	if needle == "" {
		return false
	}
	for _, message := range messages {
		if strings.Contains(fold(message), needle) {
			return true
		}
	}
	return false
}

// threadText flattens a thread's user and assistant messages for verification.
func threadText(thread trace.Thread) []string {
	var messages []string
	for _, message := range thread.Messages {
		if text := strings.TrimSpace(message.Content); text != "" {
			messages = append(messages, text)
		}
	}
	return messages
}

// JudgeThreads runs one call per thread and returns every verdict, verified
// against the thread it claims to cite. A verdict whose quote does not appear
// in its thread is not dropped but downgraded: the reviewer deserves to see
// that the model tried to say something it cannot prove, because that is
// exactly the behaviour the rest of the pipeline exists to catch.
func JudgeThreads(ctx context.Context, stage StageFunc, rules []Rule, threads []trace.Thread, spaceID string, maxMessages, maxRunes int) ([]Verdict, error) {
	rules = ReindexRules(rules)
	var out []Verdict
	for _, thread := range threads {
		payload, err := Payload(rules, thread, maxMessages, maxRunes)
		if err != nil {
			return out, err
		}
		raw, err := stage(ctx, judgePrompt, payload, spaceID)
		if err != nil {
			return out, fmt.Errorf("audit %s: %w", thread.ID, err)
		}
		var response judgeResponse
		if err := json.Unmarshal(raw, &response); err != nil {
			return out, fmt.Errorf("audit %s: unparseable verdicts: %w", thread.ID, err)
		}
		text := threadText(thread)
		for _, verdict := range response.Verdicts {
			if verdict.RuleIndex < 0 || verdict.RuleIndex >= len(rules) {
				// An index outside the rule list is a confabulated rule; there is
				// nothing to attach the verdict to.
				continue
			}
			if verdict.Verdict != Compliant && verdict.Verdict != Violated {
				continue
			}
			if verdict.ThreadID == "" {
				verdict.ThreadID = thread.ID
			}
			verdict.SpaceID = thread.SpaceID
			verdict.ThreadTS = thread.Timestamp
			if verdict.ThreadID != thread.ID || !quoteInMessages(text, verdict.Quote) {
				verdict.Verdict = Unverified
			}
			out = append(out, verdict)
		}
	}
	return out, nil
}

// Aggregate folds per-thread verdicts into one answer per rule. Any violation
// outranks any compliance: a rule that is sometimes followed and sometimes
// broken is a broken rule, because the sessions that followed it may simply
// never have stressed it.
func Aggregate(rules []Rule, verdicts []Verdict) Report {
	rules = ReindexRules(rules)
	byRule := map[int][]Verdict{}
	discarded := 0
	for _, verdict := range verdicts {
		byRule[verdict.RuleIndex] = append(byRule[verdict.RuleIndex], verdict)
	}
	report := Report{Threads: 0, Verdicts: len(verdicts), Discarded: discarded}
	for _, rule := range rules {
		agg := RuleVerdict{Rule: rule, Verdict: Unobserved}
		seenEvidence := map[string]bool{}
		for _, verdict := range byRule[rule.Index] {
			switch verdict.Verdict {
			case Violated:
				agg.ViolatedIn = append(agg.ViolatedIn, verdict.ThreadID)
				if verdict.ThreadTS > agg.ViolatedEnd {
					agg.ViolatedEnd = verdict.ThreadTS
				}
			case Compliant:
				agg.CompliantIn = append(agg.CompliantIn, verdict.ThreadID)
			case Unverified:
				agg.UnverifiedIn = append(agg.UnverifiedIn, verdict.ThreadID)
			}
			if verdict.Verdict != Unverified && verdict.ThreadTS > agg.ThreadEnd {
				// RFC3339-ish timestamps compare lexicographically; the trace
				// loaders all write one of those layouts.
				agg.ThreadEnd = verdict.ThreadTS
			}
			if verdict.Quote != "" && verdict.Verdict != Unverified && !seenEvidence[verdict.Quote] {
				seenEvidence[verdict.Quote] = true
				agg.Evidence = append(agg.Evidence, verdict.Quote)
			}
			if verdict.Note != "" && agg.Note == "" {
				agg.Note = verdict.Note
			}
		}
		switch {
		case len(agg.ViolatedIn) > 0:
			agg.Verdict = Violated
		case len(agg.CompliantIn) > 0:
			agg.Verdict = Compliant
		case len(agg.UnverifiedIn) > 0:
			agg.Verdict = Unverified
		}
		report.Rules = append(report.Rules, agg)
	}
	return report
}

// SortForReading orders the report the way a reviewer reads it: violations
// first (something is broken), then unverified (the model tried to cheat),
// then compliant, then the long tail of unobserved rules that may be dead
// weight. Within a band, more threads first.
func SortForReading(report *Report) {
	rank := map[string]int{Violated: 0, Unverified: 1, Compliant: 2, Unobserved: 3}
	sort.SliceStable(report.Rules, func(i, j int) bool {
		if rank[report.Rules[i].Verdict] != rank[report.Rules[j].Verdict] {
			return rank[report.Rules[i].Verdict] < rank[report.Rules[j].Verdict]
		}
		return len(report.Rules[i].ViolatedIn)+len(report.Rules[i].CompliantIn) > len(report.Rules[j].ViolatedIn)+len(report.Rules[j].CompliantIn)
	})
}
