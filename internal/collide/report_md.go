package collide

import (
	"fmt"
	"strings"
)

// Markdown renders the report for a human reader. 设计规格:239 and
// 需求规格:320 both promise `reports/<run>.{json,md}`: the JSON is what
// `collider apply`/`collider patrol` load, and the markdown exists so a reviewer can read a run
// in a terminal or a git diff without a JSON viewer.
//
// It renders only what the report already holds — no lookups, no clock, no config —
// so the same report always produces the same bytes and a diff of two runs is a
// diff of what actually changed.
func (r Report) Markdown() string {
	var b strings.Builder
	b.WriteString("# Memory Collider collision report\n\n")
	if r.GeneratedAt != "" {
		fmt.Fprintf(&b, "- generated: %s\n", r.GeneratedAt)
	}
	if r.Model != "" {
		fmt.Fprintf(&b, "- model: %s\n", r.Model)
	}
	if r.Layout != "" {
		fmt.Fprintf(&b, "- layout: %s\n", r.Layout)
	}
	fmt.Fprintf(&b, "- threads: %d screened, %d selected\n", r.Screened, r.Selected)
	if r.TokensSent > 0 || r.TokensScanned > 0 {
		fmt.Fprintf(&b, "- tokens: %d scanned, %d sent\n", r.TokensScanned, r.TokensSent)
	}
	if r.Usage.Calls > 0 {
		cost := "cost unknown"
		if r.Usage.CostKnown {
			cost = fmt.Sprintf("$%.4f", r.Usage.CostUSD)
		}
		fmt.Fprintf(&b, "- calls: %d (%d in / %d out, %s)", r.Usage.Calls, r.Usage.InTokens, r.Usage.OutTokens, cost)
		if r.Usage.Repairs > 0 {
			fmt.Fprintf(&b, ", %d format repair(s)", r.Usage.Repairs)
		}
		b.WriteString("\n")
	}
	newRules := 0
	for _, item := range r.Accepted {
		if item.CollisionType == "new_rule" {
			newRules++
		}
	}
	fmt.Fprintf(&b, "- result: %d verified collision(s), %d rejected, %d over the cap\n",
		len(r.Accepted), len(r.Rejected), r.SuppressedByCap)
	if newRules > 0 {
		fmt.Fprintf(&b, "- new-rule proposals: %d\n", newRules)
	}

	if s := r.Redactions; s.Secrets+s.Network+s.Entropy+s.CustomTerm > 0 {
		fmt.Fprintf(&b, "\nMasked before egress: %d secret(s), %d address(es), %d high-entropy token(s), %d custom term(s).\n",
			s.Secrets, s.Network, s.Entropy, s.CustomTerm)
	}

	b.WriteString("\n## Verified collisions\n\n")
	if len(r.Accepted) == 0 {
		b.WriteString("None. Nothing in this window cleared the gatekeeper.\n")
	}
	for _, item := range r.Accepted {
		b.WriteString(renderAccepted(item))
	}

	if len(r.Recurrences) > 0 {
		b.WriteString("\n## Recurrences\n\n")
		b.WriteString("A guardrail applied earlier was violated again, which means the patch did not hold.\n\n")
		for _, rec := range r.Recurrences {
			fmt.Fprintf(&b, "- **%s / %s** — applied %s (%d day(s) ago)", rec.Skill, rec.CollisionType, rec.AppliedAt, rec.Days)
			if len(rec.Threads) > 0 {
				fmt.Fprintf(&b, ", seen again in %s", strings.Join(rec.Threads, ", "))
			}
			b.WriteString("\n")
		}
	}

	if len(r.SuppressedByReview) > 0 {
		b.WriteString("\n## Suppressed by an earlier review decision\n\n")
		for _, sup := range r.SuppressedByReview {
			fmt.Fprintf(&b, "- %s / %s (%.2f) — %s\n", sup.Skill, sup.CollisionType, sup.Confidence, sup.Reason)
		}
	}

	if len(r.Rejected) > 0 {
		b.WriteString("\n## Rejected\n\n")
		for _, item := range r.Rejected {
			fmt.Fprintf(&b, "- %s / %s (%.2f) — %s\n", item.SkillName, item.CollisionType, item.Confidence, strings.Join(item.Reasons, "; "))
			if item.Rule != "" {
				fmt.Fprintf(&b, "  rule that was refused: `%s`\n", item.Rule)
			}
			if item.Rationale != "" {
				fmt.Fprintf(&b, "  rationale: %s\n", item.Rationale)
			}
		}
	}

	if len(r.Warnings) > 0 {
		b.WriteString("\n## Warnings\n\n")
		for _, warning := range r.Warnings {
			fmt.Fprintf(&b, "- %s\n", warning)
		}
	}

	b.WriteString("\n---\n\nApply with `collider apply <this report's .json>`. Nothing in this file has been written to any target yet.\n")
	return b.String()
}

func renderAccepted(item Accepted) string {
	var b strings.Builder
	if item.CollisionType == "new_rule" {
		return renderNewRule(item)
	}
	fmt.Fprintf(&b, "### %s — %s\n\n", item.SkillName, item.CollisionType)
	if item.ID != "" {
		fmt.Fprintf(&b, "- id: `%s`\n", item.ID)
	}
	fmt.Fprintf(&b, "- confidence: %.2f\n", item.Confidence)
	if item.Severity != "" {
		fmt.Fprintf(&b, "- severity: %s\n", item.Severity)
	}
	if scope := item.TargetScope; scope != "" {
		fmt.Fprintf(&b, "- scope: %s\n", scope)
	}
	if item.Project != "" {
		fmt.Fprintf(&b, "- project: %s\n", item.Project)
	}
	if item.Upstream != "" {
		fmt.Fprintf(&b, "- upstream: %s\n", item.Upstream)
	}
	if item.TokensAfter > 0 {
		fmt.Fprintf(&b, "- tokens after the patch: %d\n", item.TokensAfter)
	}
	if item.Rationale != "" {
		fmt.Fprintf(&b, "\n%s\n", item.Rationale)
	}
	if len(item.EvidenceRefs) > 0 {
		b.WriteString("\nEvidence (already redacted):\n\n")
		for _, ref := range item.EvidenceRefs {
			fmt.Fprintf(&b, "> %s\n>\n> — %s", indentQuote(ref.VerbatimQuote), evidenceOrigin(ref))
			b.WriteString("\n\n")
		}
	}
	if len(item.Warnings) > 0 {
		b.WriteString("Warnings:\n\n")
		for _, warning := range item.Warnings {
			fmt.Fprintf(&b, "- %s\n", warning)
		}
		b.WriteString("\n")
	}
	if item.Diff != "" {
		b.WriteString("```diff\n")
		b.WriteString(strings.TrimRight(item.Diff, "\n"))
		b.WriteString("\n```\n\n")
	}
	return b.String()
}

// renderNewRule keeps a rules-file proposal visually distinct from a skill
// patch: the reviewer is approving an append to AGENTS.md/CLAUDE.md, not a
// change to an upstream-owned skill, and the heading must not blur that line.
func renderNewRule(item Accepted) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### NEW RULE — %s\n\n", item.SkillName)
	if item.ID != "" {
		fmt.Fprintf(&b, "- id: `%s`\n", item.ID)
	}
	fmt.Fprintf(&b, "- confidence: %.2f\n", item.Confidence)
	if item.Severity != "" {
		fmt.Fprintf(&b, "- severity: %s\n", item.Severity)
	}
	if item.Project != "" {
		fmt.Fprintf(&b, "- project: %s\n", item.Project)
	}
	if item.RuleTarget != "" {
		fmt.Fprintf(&b, "- rule target: %s\n", item.RuleTarget)
	}
	if item.NewRule != nil && strings.TrimSpace(item.NewRule.Scope) == RuleScopeGlobal {
		// 设计规格 §11 反滥用: a promotion must be unmissable in the markdown a
		// reviewer diffs, not only in the warnings list further down.
		b.WriteString("- **⚠ 此规则将影响所有项目 (scope=global)**\n")
	}
	if item.Path != "" {
		fmt.Fprintf(&b, "- target file: `%s`\n", item.Path)
	} else {
		b.WriteString("- target file: unresolved — choose it at apply time\n")
	}
	if item.NewRule != nil {
		if oldRule, newRule, upgrading := item.RuleUpgrade(); upgrading {
			fmt.Fprintf(&b, "\nRule upgrade (old → new; replaces the old rule, it is not an addition):\n\n- old: %s\n- new: %s\n", oldRule, newRule)
		} else {
			fmt.Fprintf(&b, "\nProposed rule:\n\n%s\n", item.NewRule.Rule)
		}
	}
	if item.Rationale != "" {
		fmt.Fprintf(&b, "\n%s\n", item.Rationale)
	}
	if len(item.EvidenceRefs) > 0 {
		b.WriteString("\nEvidence (already redacted):\n\n")
		for _, ref := range item.EvidenceRefs {
			fmt.Fprintf(&b, "> %s\n>\n> — %s", indentQuote(ref.VerbatimQuote), evidenceOrigin(ref))
			b.WriteString("\n\n")
		}
	}
	if len(item.Warnings) > 0 {
		b.WriteString("Warnings:\n\n")
		for _, warning := range item.Warnings {
			fmt.Fprintf(&b, "- %s\n", warning)
		}
		b.WriteString("\n")
	}
	if item.Diff != "" {
		b.WriteString("```diff\n")
		b.WriteString(strings.TrimRight(item.Diff, "\n"))
		b.WriteString("\n```\n\n")
	}
	return b.String()
}

// indentQuote keeps a multi-line quote readable inside a blockquote. Without it the
// second line of a stack trace ends the quote and the citation looks truncated.
func indentQuote(text string) string {
	return strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n> ")
}

func evidenceOrigin(ref EvidenceRef) string {
	parts := []string{ref.ThreadID}
	if len(ref.MessageRange) == 2 {
		parts = append(parts, fmt.Sprintf("messages %d-%d", ref.MessageRange[0], ref.MessageRange[1]))
	}
	if ref.Timestamp != "" {
		parts = append(parts, ref.Timestamp)
	}
	return strings.Join(parts, ", ")
}
