package collide

import (
	"fmt"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Constraint is a preference a human already settled: a standing policy or a
// supported human ruling read out of Nowledge Mem (设计规格 FR-2, step 4).
//
// The stage 2 prompt is told about them so the model does not propose a rule that
// reopens a decided question, and the gatekeeper refuses mechanically when a patch
// would delete the settled text. Neither half is sufficient on its own: a prompt is
// advice, and a lexical check cannot read intent.
type Constraint struct {
	SpaceID       string `json:"space_id,omitempty"`
	MemoryID      string `json:"memory_id,omitempty"`
	Title         string `json:"title,omitempty"`
	Content       string `json:"content"`
	SourcePointer string `json:"source_pointer,omitempty"`
}

// minConstraintWeight keeps the veto honest: a two-rune fragment appears in any
// body, and protecting it would reject every patch. Mirrors minCitationRunes.
const minConstraintWeight = 12

// stage2Constraints selects the constraints a Stage 2 call about this space must
// respect. A constraint recorded in one space is not a ruling over another
// customer's project, so an unattributed constraint is dropped rather than
// applied globally.
func stage2Constraints(spaceID string, constraints []Constraint) []map[string]any {
	out := make([]map[string]any, 0, len(constraints))
	for _, constraint := range constraints {
		// A ruling recorded in one space is not a ruling over another customer's
		// project: only the exact space it was written in receives it. An
		// unattributed ruling therefore reaches only a run with no space at all,
		// never every space by default.
		if constraint.SpaceID != spaceID {
			continue
		}
		body := constrainText(constraint.Content)
		if citationWeight(body) < minConstraintWeight {
			continue
		}
		out = append(out, map[string]any{
			"title":          constraint.Title,
			"ruling":         truncateRunes(body, 600),
			"source_pointer": constraint.SourcePointer,
		})
	}
	return out
}

// touchedConstraint returns the first human ruling a patch would delete or rewrite.
//
// It answers one narrow question on purpose: does this op remove text that restates
// a settled decision? A ruling the patch merely fails to mention is the reviewer's
// judgement, not the gatekeeper's; a ruling the patch erases is mechanical, and that
// is the one case a machine can refuse without reading intent.
func touchedConstraint(entry skill.Skill, ops []patch.Op, constraints []Constraint) (Constraint, bool) {
	body := constrainText(entry.Target())
	for _, constraint := range constraints {
		ruling := constrainText(constraint.Content)
		if citationWeight(ruling) < minConstraintWeight {
			continue
		}
		// The closing punctuation is not part of the ruling: a rewording that extends
		// the sentence ("…on a Friday, and never past 16:00") keeps the decision while
		// no longer containing the original period-terminated string.
		core := strings.TrimRight(ruling, ".。．!！?？;；,，")
		if core == "" {
			continue
		}
		if !strings.Contains(body, ruling) && !strings.Contains(body, core) {
			// The ruling is not in this file, so this patch cannot erase it.
			continue
		}
		for _, op := range ops {
			switch op.Op {
			case "delete_block":
				if strings.Contains(constrainText(op.Search), core) {
					return constraint, true
				}
			case "replace_block":
				// A rewording that keeps the ruling is allowed; a rewrite that drops
				// it is the veto.
				search, replace := constrainText(op.Search), constrainText(op.Replace)
				if strings.Contains(search, core) && !strings.Contains(replace, core) {
					return constraint, true
				}
			}
		}
	}
	return Constraint{}, false
}

// newRuleRulingConflict is the additive-proposal form of the ruling veto. A
// new rule cannot erase a settled decision, so touchedConstraint has nothing to
// inspect; what it can do is order the agent to perform exactly the action a
// ruling prohibits. The check is deliberately narrow and lexical: it extracts
// the action after an explicit prohibition marker ("never", "do not", 禁止, …)
// and fires only when the proposed bullet contains that action phrase without
// carrying a prohibition marker of its own. Broader semantic disagreement is
// the reviewer's judgement, not a string comparison's.
func newRuleRulingConflict(rule string, constraints []Constraint) (Constraint, bool) {
	proposal := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(rule))), " ")
	proposal = strings.TrimRight(proposal, " .。．;；")
	for _, constraint := range constraints {
		action, prohibited := prohibitedAction(constraint.Content)
		if !prohibited || citationWeight(action) < minConstraintWeight {
			continue
		}
		if strings.Contains(proposal, action) && !hasProhibitionMarker(proposal) {
			return constraint, true
		}
	}
	return Constraint{}, false
}

// prohibitedAction extracts the action phrase following an explicit prohibition.
// It returns ok=false for positive rulings ("use pnpm") because a positive
// ruling has no lexical opposite this gate can recognise without guessing.
func prohibitedAction(text string) (action string, ok bool) {
	body := strings.TrimSpace(text)
	body = strings.TrimSpace(strings.TrimPrefix(body, "-"))
	body = strings.TrimRight(strings.Join(strings.Fields(strings.ToLower(body)), " "), " .。．;；")
	for _, marker := range []string{"never ", "do not ", "don't ", "cannot ", "must not ", "严禁", "禁止", "不得", "不要"} {
		if index := strings.Index(body, marker); index >= 0 {
			action = strings.TrimSpace(body[index+len(marker):])
			return action, action != ""
		}
	}
	return "", false
}

func hasProhibitionMarker(text string) bool {
	for _, marker := range []string{"never", "do not", "don't", "cannot", "must not", "严禁", "禁止", "不得", "不要"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// constraintLabel names the ruling in a rejection reason. The title is what the
// reviewer reads in Mem, so it comes first; the id is what makes it traceable.
func constraintLabel(constraint Constraint) string {
	if title := strings.TrimSpace(constraint.Title); title != "" {
		return title
	}
	if constraint.MemoryID != "" {
		return constraint.MemoryID
	}
	return fmt.Sprintf("in space %s", constraint.SpaceID)
}

func constrainText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
