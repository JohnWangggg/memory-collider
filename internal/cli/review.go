package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/appui"
	"github.com/johnwangggg/memory-collider/internal/binding"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/ledger"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/tui"
)

// review states, as they land in the ledger. They match tui.Decision so a review
// result can be recorded without reinterpretation.
const (
	reviewAcceptState = "accepted"
	reviewSkipState   = "skipped"
	reviewIgnoreState = "ignored"
	// reviewPendingState is an item the reviewer never reached. It is not a
	// decision: recording it as "skipped" would silently mute the collision for
	// the whole cooldown, on a run where nobody looked at it.
	reviewPendingState = "pending"
)

type reviewChoice struct {
	state      string
	patched    string
	memEnabled bool
	reason     string
	scope      string
	project    string
	until      string
}

type reviewOutcome struct {
	choices   map[string]reviewChoice
	discarded bool
}

// guiReviewer is the seam tests replace: production opens the native window,
// while integration tests script the same outcome contract without requiring a
// display server on every CI runner.
var guiReviewer = appui.Review

// choice returns the full decision the reviewer made, so the caller can record the
// ignore at the scope that was chosen rather than a scope it guessed.
func (r reviewOutcome) choice(item collide.Accepted) reviewChoice {
	if choice, ok := r.choices[collisionKey(item)]; ok {
		return choice
	}
	return reviewChoice{state: reviewAcceptState, patched: item.Patched, memEnabled: true}
}

// collisionKey prefers the report id and falls back to skill+type so a hand-written
// report without ids still maps one-to-one.
func collisionKey(item collide.Accepted) string {
	if item.ID != "" {
		return item.ID
	}
	return item.SkillName + ":" + item.CollisionType
}

func matchCollisionID(candidates []collide.Accepted, id string) []collide.Accepted {
	var matches []collide.Accepted
	for _, item := range candidates {
		if item.ID == id {
			matches = append(matches, item)
		}
	}
	return matches
}

// reviewCollisions shows the review screen when it can, and accepts everything when
// it cannot: a non-interactive shell must still be able to run `collider apply` in CI.
func reviewCollisions(cmd *cobra.Command, home string, cfg *config.Config, report collide.Report, candidates []collide.Accepted, interactive bool, useGUI bool) (reviewOutcome, error) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	for _, item := range candidates {
		outcome.choices[collisionKey(item)] = reviewChoice{state: reviewAcceptState, patched: item.Patched, memEnabled: true}
	}
	if !interactive || len(candidates) == 0 || (!useGUI && !isTerminal(cmd)) {
		return outcome, nil
	}

	items := make([]tui.Item, 0, len(candidates))
	table, err := bindingTable(home)
	if err != nil {
		return outcome, withCode(1, "%v", err)
	}
	for _, item := range candidates {
		ruleChange := ""
		if oldRule, newRule, upgrading := item.RuleUpgrade(); upgrading {
			ruleChange = oldRule + " → " + newRule
		}
		entry := tui.Item{
			ID:            collisionKey(item),
			Skill:         item.SkillName,
			Upstream:      item.Upstream,
			CollisionType: item.CollisionType,
			Confidence:    item.Confidence,
			Severity:      item.Severity,
			Project:       item.Project,
			Warnings:      item.Warnings,
			Rationale:     item.Rationale,
			Evidence:      evidenceQuotes(report, item),
			UpstreamRule:  addedRule(item.Diff),
			RuleChange:    ruleChange,
			Patched:       item.Patched,
			Diff:          item.Diff,
			TargetPreview: targetPreview(item, cfg),
			MemPreview:    memPreview(table, item, memMode(cfg)),
			TokensAfter:   item.TokensAfter,
			Decision:      tui.Pending,
			MemEnabled:    true,
			HasHash:       item.UpstreamHash != "",
		}
		items = append(items, *entry.WithBase(baseText(home, item)))
	}

	var reviewed tui.Outcome
	if useGUI {
		reviewed, err = guiReviewer(items, home)
	} else {
		reviewed, err = tui.Review(items)
	}
	if err != nil {
		return outcome, withCode(1, "review screen: %v", err)
	}
	if reviewed.Discarded {
		// "Discard" has to mean the files stay as they are: writing the decisions
		// staged before the reviewer changed their mind is the opposite answer.
		outcome.discarded = true
		return outcome, nil
	}
	recordResults(&outcome, reviewed.Results)
	return outcome, nil
}

// memEligible drops the items the reviewer switched to `mem: off`. The toggle is
// per item and it decides one thing only: whether a proposal reaches Nowledge Mem.
// Ignoring it made the key decorative while the write still happened.
func memEligible(applied []collide.Accepted, reviewed reviewOutcome) []collide.Accepted {
	kept := make([]collide.Accepted, 0, len(applied))
	for _, item := range applied {
		if reviewed.choice(item).memEnabled {
			kept = append(kept, item)
		}
	}
	return kept
}

// recordResults maps the screen's answers onto ledger states. It is separate from
// the screen so the mapping — especially "pending is not a skip" — can be tested
// without a terminal.
func recordResults(outcome *reviewOutcome, results []tui.Result) {
	if outcome.choices == nil {
		outcome.choices = map[string]reviewChoice{}
	}
	for _, result := range results {
		state := reviewAcceptState
		reason := ""
		switch result.Decision {
		case tui.Skip:
			state = reviewSkipState
			reason = "skipped in review; cooling down"
		case tui.Ignore:
			state = reviewIgnoreState
			reason = result.Reason
			if reason == "" {
				reason = "ignored in review"
			}
		case tui.Accept:
			state = reviewAcceptState
		default:
			// Pending on quit: nobody read it, so nothing is recorded and nothing
			// is written. It stays in the report for the next run.
			state = reviewPendingState
		}
		outcome.choices[result.ID] = reviewChoice{
			state: state, patched: result.Patched, memEnabled: result.MemEnabled, reason: reason,
			scope: result.Scope, project: result.Project, until: result.Until,
		}
	}
}

// isTerminal keeps the review screen out of pipes and test buffers. A character
// device is not enough: /dev/null and a pty-less CI runner both pass that test, so
// the file descriptor has to be a real terminal.
func isTerminal(cmd *cobra.Command) bool {
	file, ok := cmd.InOrStdin().(*os.File)
	if !ok {
		return false
	}
	return isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd())
}

// evidenceQuotes resolves the collision's evidence refs against the report's own
// clusters, so the reviewer reads exactly what the gatekeeper verified.
func evidenceQuotes(report collide.Report, item collide.Accepted) []string {
	var quotes []string
	seen := map[string]bool{}
	for _, cluster := range report.Clusters {
		for _, evidence := range cluster.Evidences {
			quote := evidence.VerbatimQuote
			if quote == "" || seen[quote] {
				continue
			}
			for _, ref := range item.EvidenceRefs {
				if strings.Contains(quote, ref.VerbatimQuote) || strings.Contains(ref.VerbatimQuote, quote) {
					seen[quote] = true
					quotes = append(quotes, quote)
					break
				}
			}
		}
	}
	return quotes
}

// addedRule is the rule text the patch installs: the added lines of the diff, which
// is what the reviewer needs to judge, not the whole file.
func addedRule(diff string) string {
	var lines []string
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+++") {
			continue
		}
		text := strings.TrimSpace(strings.TrimPrefix(line, "+"))
		if text == "" {
			continue
		}
		lines = append(lines, text)
	}
	return strings.Join(lines, " ")
}

// targetPreview shows where the patch will land without writing anything.
func targetPreview(item collide.Accepted, cfg *config.Config) []string {
	if item.CollisionType == "new_rule" {
		// A new rule is written directly to the project rules file. Running the
		// skill compiler preview here would invent skill targets that the apply
		// path deliberately never writes.
		action := "append to"
		if item.NewRule != nil && strings.TrimSpace(item.NewRule.Supersedes) != "" {
			action = "replace a rule in"
		}
		if item.RuleTarget == collide.RuleTargetCreateAgents {
			action = "create"
		}
		if item.Path == "" {
			return []string{"append to a rules file chosen with --rule-target"}
		}
		return []string{action + " " + item.Path}
	}
	meta, body, err := skill.Parse(item.Patched)
	if err != nil {
		return []string{"cannot preview: " + err.Error()}
	}
	if meta.Name == "" {
		meta.Name = item.SkillName
	}
	scope := config.NormalizeScope(item.TargetScope)
	entry := skill.Skill{
		Name:        meta.Name,
		Scope:       scope,
		Description: meta.Description,
		Tags:        meta.Tags,
		Local:       item.Patched,
		Body:        body,
		HasLocal:    true,
	}.WithFrontmatter(meta)
	var lines []string
	for _, target := range scopeTargets(cfg, scope) {
		plans, err := compile.Plan(entry, target)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%-9s %-16s %v", "refuse", target.Type, err))
			continue
		}
		for _, plan := range plans {
			if plan.Action == compile.ActionSkip {
				continue
			}
			label := target.Type
			if target.Scope != "global" {
				label = target.Type + " @" + target.Scope
			}
			lines = append(lines, fmt.Sprintf("%-9s %-16s %s", plan.Action, label, plan.Path))
			if plan.Detail != "" {
				lines = append(lines, fmt.Sprintf("%-9s %-16s %s", "", "", plan.Detail))
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "no configured target changes")
	}
	return lines
}

// memPreview shows the exact MCP payloads the push would send, so the reviewer can
// toggle them before anything leaves the machine.
func memPreview(table *binding.Table, item collide.Accepted, mode string) []string {
	if item.CollisionType == "new_rule" {
		return []string{"nothing to propose (new rules stay in the project rules file)"}
	}
	plans, _ := planMemActions(table, []collide.Accepted{item}, mode)
	var lines []string
	for _, plan := range plans {
		lines = append(lines, fmt.Sprintf("%-26s skill_id=%s", plan.Action, plan.SkillID))
	}
	if len(lines) == 0 {
		lines = append(lines, "nothing to propose (skill unbound or no Mem text)")
	}
	return lines
}

// baseText is what the patch is about to replace: the file as it is on disk now.
// The edit key needs it to re-render the diff after a hand edit.
func baseText(home string, item collide.Accepted) string {
	path, _, destErr := destination(home, item)
	if destErr != nil {
		// A report pointing outside canonical/ has no base to diff against; the review
		// screen shows it refused rather than pretending it read something.
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// declinedDecision translates the reviewer's answer into the ledger entry that
// `Suppressed` reads back on the next run. At is deliberately left empty: Store.Append
// stamps it, and a stamp written here is exactly how the cooldown used to break.
func declinedDecision(item collide.Accepted, choice reviewChoice) ledger.Entry {
	action := ledger.ActionIgnored
	if choice.state == reviewSkipState {
		action = ledger.ActionSkipped
	}
	entry := ledger.Entry{
		CollisionID:   item.ID,
		Skill:         item.SkillName,
		CollisionType: item.CollisionType,
		Action:        action,
		Reason:        choice.reason,
		Scope:         choice.scope,
		Project:       choice.project,
		Until:         choice.until,
	}
	// A reason that is exactly one of the closed categories doubles as the
	// category: the reviewer typed "too-narrow" and the ledger can aggregate it.
	// Free text around it stays free text.
	if category, err := ledger.NormalizeCategory(choice.reason); err == nil && category != "" {
		entry.Category = category
	}
	// The hash is only meaningful next to an until: it is what the expiry watches.
	if choice.until != "" {
		entry.UpstreamHash = item.UpstreamHash
	}
	return entry
}

// recordDecisions writes what the reviewer declined into state/review.jsonl, so a
// later run can explain why a rule is still missing and hold the proposal back.
//
// It goes through ledger.Store so the entry is validated and stamped the way the
// reader expects. `Suppressed` parses `at` with time.RFC3339; a hand-written line
// carrying a compact directory stamp could never be parsed, so every `[s]`
// cooldown silently expired on the next run.
func recordDecisions(home string, decisions []ledger.Entry) error {
	if len(decisions) == 0 {
		return nil
	}
	store, err := ledger.Load(home)
	if err != nil {
		return err
	}
	for _, decision := range decisions {
		if err := store.Append(decision); err != nil {
			return fmt.Errorf("record %s:%s: %w", decision.Skill, decision.CollisionType, err)
		}
	}
	return nil
}
