package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/trace"
)

// prescreenSystemPrompt is the cheap gate in front of the expensive judge. The
// audit pipeline is a cascade like the collision pipeline — a fast model decides
// whether a thread could plausibly concern the audited skills at all, and only
// then does the smart model spend twenty thousand tokens judging every rule
// against it. The prompt's one non-negotiable is the asymmetry: a false yes
// costs one judge call whose verdicts are still correct, a false no silently
// drops the evidence a violated rule would have left. When in doubt, the answer
// is yes.
const prescreenSystemPrompt = `You are a conservative relevance gate in front of an expensive audit.

You receive the names and descriptions of one or more agent skills, plus an excerpt of one agent-work thread. Your only question: could this thread plausibly involve the domain of ANY of these skills — the kind of work the skill exists for, whether or not the skill is named?

Rules:
- Answer yes whenever the thread's work touches the skill's domain, even indirectly.
- Answer yes when you are unsure. Uncertainty is a yes.
- Answer no only when the thread is clearly about something else entirely.
- The skill need not be mentioned by name; what matters is the kind of work.

Reply with JSON only: {"relevant": true|false, "reason": "one short clause"}`

// prescreenRunesBounds how much thread text the gate reads. Three thousand
// runes of user and assistant text is enough to know what a session is about;
// the gate reads the head because that is where the human states the task.
const prescreenRunes = 3000

// PrescreenVerdict is the gate's answer. Relevant is the only bit the caller
// acts on; Reason exists for the audit log, so a skipped thread can say why.
type PrescreenVerdict struct {
	Relevant bool   `json:"relevant"`
	Reason   string `json:"reason"`
}

// PrescreenThread asks the cheap model whether one thread could plausibly
// concern any of the audited skills. skillsText is the skills' own
// self-description (names plus descriptions), prepared by the caller who knows
// which skills are under audit.
//
// Every failure direction errs toward spending: a malformed reply, a missing
// field, an empty answer — all read as relevant, because the gate exists to
// save money, never to lose evidence. Only a confident, well-formed "no"
// skips the judge.
func PrescreenThread(ctx context.Context, stage StageFunc, skillsText string, thread trace.Thread, spaceID string) (bool, string, error) {
	var text strings.Builder
	for _, message := range thread.Messages {
		// Tool output is not what a session is about; the conversation around
		// it is — the same reasoning the collision pipeline uses.
		if message.Role != trace.RoleUser && message.Role != trace.RoleAssistant {
			continue
		}
		text.WriteString(message.Content)
		text.WriteByte('\n')
	}
	excerpt := text.String()
	if runes := []rune(excerpt); len(runes) > prescreenRunes {
		excerpt = string(runes[:prescreenRunes])
	}
	payload := fmt.Sprintf("SKILLS UNDER AUDIT:\n%s\n\nTHREAD EXCERPT:\n%s", skillsText, excerpt)
	raw, err := stage(ctx, prescreenSystemPrompt, payload, spaceID)
	if err != nil {
		return true, "", err
	}
	var verdict PrescreenVerdict
	if err := json.Unmarshal(raw, &verdict); err != nil {
		// A reply the gate cannot read is no reply at all: err toward spending.
		return true, "unparseable gate reply", nil
	}
	return verdict.Relevant, verdict.Reason, nil
}

// UnobservedVerdicts synthesizes the verdicts a skipped thread would have
// produced had the judge confirmed the obvious: every rule, unobserved, in this
// thread. The shape is deliberately boring — no quote, no note — because these
// verdicts are bookkeeping, not model output. Aggregation already reads the
// absence of verdicts as unobserved, so the synthesis changes no outcome; what
// it changes is the completeness of the record. Every audited thread contributes
// exactly one observation per rule, judged or not, so a reviewer counting
// verdicts never has to wonder whether a missing thread was skipped or lost.
func UnobservedVerdicts(rules []Rule, threadID string) []Verdict {
	verdicts := make([]Verdict, 0, len(rules))
	for _, rule := range rules {
		verdicts = append(verdicts, Verdict{
			RuleIndex: rule.Index,
			Verdict:   Unobserved,
			ThreadID:  threadID,
		})
	}
	return verdicts
}
