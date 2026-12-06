package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/ledger"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func newApplyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apply [report]",
		Short: "Write verified collision patches into canonical/ after re-checking the target",
		Long: "Apply the collisions from a report. Each target is re-read and hashed: if it\n" +
			"changed since the report was generated the item is refused instead of\n" +
			"overwritten. Every earlier version is copied to history/ before the write.",
		RunE: runApply,
	}
	cmd.Flags().String("report", "", "report JSON path (default: newest in reports/)")
	cmd.Flags().String("only", "", "apply just one skill")
	cmd.Flags().String("id", "", "apply just one collision id (e.g. col_001)")
	cmd.Flags().StringSlice("filter", nil, "only accept collisions matching key=value (repeatable; keys: severity, type, skill, project)")
	cmd.Flags().String("min-severity", "", "only accept collisions at or above this Stage 1 severity (low|medium|high)")
	cmd.Flags().String("rule-target", "", "rules file for a new_rule proposal whose target is unresolved")
	cmd.Flags().Bool("yes", false, "accept every collision without the review screen")
	cmd.Flags().Bool("gui", false, "review collisions in the native desktop window instead of the terminal UI")
	cmd.Flags().Bool("dry-run", false, "print what would change without writing")
	cmd.Flags().Bool("json", false, "emit a JSON summary")
	cmd.Flags().String("format", "", "output format: text (default) or json")
	return cmd
}

type applyOutcome struct {
	Skill  string `json:"skill"`
	Path   string `json:"path"`
	Action string `json:"action"` // written | would create|update (dry run) | skipped | refused
	Detail string `json:"detail,omitempty"`
	Backup string `json:"backup,omitempty"`
	Tokens int    `json:"tokens_after,omitempty"`
}

func runApply(cmd *cobra.Command, args []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	// One run at a time: two applies that share an AGENTS.md would each back up
	// the other's half-written file and then roll back to a state that never
	// existed. A dry run writes nothing, so it does not need the lock.
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	release, err := lockRun(home, dryRun)
	if err != nil {
		return withCode(1, "%v", err)
	}
	defer release()
	flags := cmd.Flags()
	reportPath, _ := flags.GetString("report")
	only, _ := flags.GetString("only")
	onlyID, _ := flags.GetString("id")
	assumeYes, _ := flags.GetBool("yes")
	guiReview, _ := flags.GetBool("gui")
	ruleTargetFlag, _ := flags.GetString("rule-target")
	asJSON, _ := flags.GetBool("json")
	if format, _ := flags.GetString("format"); format == "json" {
		asJSON = true
	} else if format != "" && format != "text" {
		return withCode(2, "unknown --format %q (want text or json)", format)
	}

	// Parsed before any report IO: `--filter severity=huge` on a home with no
	// reports yet must say the flag is wrong, not "no reports yet".
	filters, err := parseApplyFilters(flags)
	if err != nil {
		return withCode(2, "%v", err)
	}

	if reportPath == "" && len(args) > 0 {
		reportPath = args[0]
	}
	// A filter is an explicit request for specific collisions: finishing an
	// unrelated compile under it would be exactly the silent widening the filter
	// semantics exist to prevent.
	selective := filters.active() || only != "" || onlyID != ""

	// `collider apply latest` is the documented shorthand (设计规格:448) for the newest run.
	if reportPath == "" || reportPath == "latest" {
		reportPath, err = newestReport(home)
		if err != nil {
			// No report is not a dead end when canonical/ is simply ahead of its
			// targets — the drift `collider status` prints and blames on this very
			// command. Finishing it is what the advice promised.
			if !selective {
				done, compileErr := compilePending(cmd, cfg, home, dryRun, asJSON)
				if compileErr != nil {
					return compileErr
				}
				if done {
					return nil
				}
			}
			return withCode(2, "%v", err)
		}
	} else if reportPath, err = resolveReport(home, reportPath); err != nil {
		return withCode(2, "%v", err)
	}
	report, err := readReport(reportPath)
	if err != nil {
		return withCode(2, "%v", err)
	}
	// Both early exits carry the same envelope the successful run emits: a script
	// that pipes `collider apply --json` into a parser must not get prose on the day the
	// report happens to be empty.
	if len(report.Accepted) == 0 {
		// The report is empty, but the same drift may still be waiting: status
		// points here for it, and answering "nothing to apply" would leave the
		// targets permanently behind canonical/.
		if !selective {
			done, compileErr := compilePending(cmd, cfg, home, dryRun, asJSON)
			if compileErr != nil {
				return compileErr
			}
			if done {
				return nil
			}
		}
		if asJSON {
			if err := writeJSON(cmd.OutOrStdout(), map[string]any{
				"report": reportPath, "dry_run": dryRun, "outcomes": []applyOutcome{},
			}); err != nil {
				return err
			}
			return nil
		}
		fmt.Fprintln(cmd.OutOrStdout(), "nothing to apply: the report has no accepted collisions")
		return nil
	}

	// One transaction for the whole run: the canonical files and the compiled
	// targets land under a single history stamp, so rolling it back restores both
	// halves instead of leaving the patched canonical file behind.
	tx := newTransaction(home, dryRun)
	var applied []collide.Accepted
	var appliedSkills []collide.Accepted
	var outcomes []applyOutcome
	var declined []ledger.Entry
	refused := 0
	candidates := make([]collide.Accepted, 0, len(report.Accepted))
	for _, item := range report.Accepted {
		if only != "" && item.SkillName != only {
			continue
		}
		if !filters.matches(item) {
			continue
		}
		candidates = append(candidates, item)
	}
	if onlyID != "" {
		matches := matchCollisionID(candidates, onlyID)
		if len(matches) == 0 {
			return withCode(2, "no collision %q in %s", onlyID, reportPath)
		}
		candidates = matches
	}
	// A filter that selects nothing is an error, not a quiet success: a scripted
	// `apply --filter severity=high` that silently wrote nothing looks identical to
	// one that had nothing to do.
	if len(candidates) == 0 && (filters.active() || only != "") {
		if asJSON {
			if err := writeJSON(cmd.OutOrStdout(), map[string]any{
				"report": reportPath, "dry_run": dryRun, "outcomes": []applyOutcome{},
				"error": fmt.Sprintf("no collision matches %s", filters.describe()),
			}); err != nil {
				return err
			}
		}
		return withCode(2, "no collision in %s matches %s", reportPath, filters.describe())
	}

	reviewed, editErr := reviewCollisions(cmd, home, cfg, report, candidates, !assumeYes && !asJSON && !dryRun, guiReview)
	if editErr != nil {
		return editErr
	}
	if reviewed.discarded {
		fmt.Fprintln(cmd.OutOrStdout(), "review discarded: nothing was written and no decision was recorded")
		return nil
	}
	for _, item := range candidates {
		choice := reviewed.choice(item)
		switch choice.state {
		case reviewPendingState:
			// Nobody decided this one. Leaving the file alone is the only answer
			// that keeps the collision reviewable instead of muting it.
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: item.Path, Action: "left pending",
				Detail: "not reviewed; still in the report for the next run",
			})
			continue
		case reviewSkipState, reviewIgnoreState:
			declined = append(declined, declinedDecision(item, choice))
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: item.Path, Action: string(choice.state), Detail: choice.reason,
			})
			continue
		}
		patched := choice.patched
		if patched != "" && patched != item.Patched {
			item.Patched = patched
		}
		isNewRule := item.CollisionType == "new_rule"
		unresolvedRuleTarget := isNewRule && item.RuleTarget == collide.RuleTargetUnresolved
		if unresolvedRuleTarget && strings.TrimSpace(ruleTargetFlag) != "" {
			// The report intentionally did not choose a file. --rule-target is the
			// reviewer's decision, so it is resolved here rather than in Stage 2 and
			// is never read from model output.
			resolved, resolveErr := filepath.Abs(config.ExpandPath(ruleTargetFlag))
			if resolveErr != nil {
				return withCode(2, "rule target: %v", resolveErr)
			}
			item.Path = resolved
			item.RuleTarget = "reviewer_selected"
		}
		dest, inPlace, destErr := destination(home, item)
		if destErr != nil {
			refused++
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Action: "refused", Detail: destErr.Error(),
			})
			continue
		}
		if isNewRule && dest == "" {
			refused++
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Action: "refused",
				Detail: "new_rule target is unresolved; re-run with --rule-target <AGENTS.md or CLAUDE.md>",
			})
			continue
		}
		current, readErr := os.ReadFile(dest)
		exists := readErr == nil
		if isNewRule && readErr != nil && !os.IsNotExist(readErr) {
			refused++
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: dest, Action: "refused",
				Detail: "rules target is not readable: " + readErr.Error(),
			})
			continue
		}
		if unresolvedRuleTarget {
			// A reviewer-selected target has no report-time hash: the file was not
			// known when the report was written, so existence itself decides whether
			// this is an update or a create.
			inPlace = exists
		}
		if isNewRule && item.RuleTargetExists {
			inPlace = true
		}

		switch {
		case inPlace && !exists:
			refused++
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: dest, Action: "refused",
				Detail: "target disappeared since the report was generated",
			})
			continue
		case inPlace && item.BaseHash != "" && !tx.hasPending(dest) && hashText(string(current)) != item.BaseHash:
			refused++
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: dest, Action: "refused",
				Detail: "target changed since the report was generated; re-run `collider collide`",
			})
			continue
		case !inPlace && exists:
			refused++
			detail := "a canonical copy exists now; re-run `collider collide` so the patch targets it"
			if isNewRule {
				detail = "the rules file appeared since the report was generated; re-run `collider collide` so the proposal sees its current rules"
			}
			outcomes = append(outcomes, applyOutcome{
				Skill: item.SkillName, Path: dest, Action: "refused",
				Detail: detail,
			})
			continue
		}

		if isNewRule {
			if unresolvedRuleTarget && exists && item.BaseHash == "" {
				// The reviewer-selected file was unknown at report time, so there is
				// no drift baseline to enforce; recording the hash here is for the
				// history ledger, not for verification.
				item.BaseHash = hashText(string(current))
			}
			if item.NewRule == nil || collide.ValidateRuleText(item.NewRule.Rule) != "" {
				refused++
				outcomes = append(outcomes, applyOutcome{Skill: item.SkillName, Path: dest, Action: "refused", Detail: "report carries no valid single-bullet new_rule"})
				continue
			}
			if unresolvedRuleTarget && strings.TrimSpace(item.NewRule.Supersedes) != "" {
				refused++
				outcomes = append(outcomes, applyOutcome{Skill: item.SkillName, Path: dest, Action: "refused", Detail: "a supersede lineage must be verified against the report-time rules excerpt; unresolved targets cannot replace rules"})
				continue
			}
			appendBase := current
			if planned, err := tx.read(dest); err == nil {
				// Two new_rule proposals may share one AGENTS.md. The second must
				// append beside the first pending write, not overwrite it with a
				// body computed only from the disk bytes.
				appendBase = planned
			}
			if exists && collide.DuplicateRule(string(appendBase), item.NewRule.Rule) {
				refused++
				outcomes = append(outcomes, applyOutcome{Skill: item.SkillName, Path: dest, Action: "refused", Detail: "the target rules file already carries this rule; pure repeats are refused, supersedes is only for an upgrade"})
				continue
			}
			// The write is recomputed from the bytes that just passed the drift
			// check (plus this transaction's own pending writes). For a
			// reviewer-selected unresolved target there was no report base at all,
			// so the stored Patched bullet alone is not a file body.
			if supersedes := strings.TrimSpace(item.NewRule.Supersedes); supersedes != "" {
				replaced, ok := collide.ReplaceRule(string(appendBase), supersedes, item.NewRule.Rule)
				if !ok {
					refused++
					outcomes = append(outcomes, applyOutcome{Skill: item.SkillName, Path: dest, Action: "refused", Detail: "the superseded rule no longer matches the report; refusing to write over a human-edited rules file"})
					continue
				}
				item.Patched = replaced
			} else {
				item.Patched = collide.AppendRule(string(appendBase), item.NewRule.Rule)
			}
		}

		// The report carries the patch as a diff of ops, and `patched` may be
		// absent (an older or hand-written report). Applying the ops to the bytes
		// on disk is the authoritative transformation; writing an empty body from
		// a missing field would destroy the skill.
		if !isNewRule && strings.TrimSpace(item.Patched) == "" {
			derived, err := patch.Apply(string(current), item.PatchOps)
			if err != nil || strings.TrimSpace(derived.Content) == "" {
				refused++
				detail := "report carries no patched body and the patch ops do not apply"
				if err != nil {
					detail = "report carries no patched body: " + err.Error()
				}
				outcomes = append(outcomes, applyOutcome{Skill: item.SkillName, Path: dest, Action: "refused", Detail: detail})
				continue
			}
			item.Patched = derived.Content
			item.Files = derived.Files
		}

		targetKind := "canonical"
		mode := uint32(0o600)
		if isNewRule {
			targetKind = "rules_file"
			if info, err := os.Stat(dest); err == nil {
				mode = uint32(info.Mode().Perm())
			}
		}
		scope := config.NormalizeScope(item.TargetScope)
		if isNewRule {
			// An unconfigured project hint has no scope id; writing "global" into
			// the manifest would claim the opposite of where the file landed.
			scope = item.TargetScope
		}
		// A supersede replacement is covered by the same file-level backup as an
		// append: rollback restores the whole pre-apply rules file, so it does not
		// need a separate inverse edit and cannot be confused by later human edits.
		staged, stageErr := tx.stage(txnFile{
			Skill:  item.SkillName,
			Target: targetKind,
			Scope:  scope,
			Path:   dest,
			Mode:   mode,
		}, []byte(item.Patched))
		if stageErr != nil {
			return withCode(1, "%v", stageErr)
		}
		// A reference document the patch creates is part of the same change and
		// lands in the same transaction. `create_file` means create, so an
		// existing file is refused here too, not only in the gatekeeper: the
		// report may be older than the directory it is applied to.
		refusedFile := ""
		for _, rel := range sortedCompanionPaths(item.Files) {
			path := filepath.Join(filepath.Dir(dest), filepath.FromSlash(rel))
			if existing, err := tx.read(path); err == nil && len(existing) > 0 {
				refusedFile = rel
				break
			}
			if _, err := tx.stage(txnFile{Skill: item.SkillName, Target: "canonical", Scope: config.NormalizeScope(item.TargetScope), Path: path, Mode: 0o600}, []byte(item.Files[rel])); err != nil {
				return withCode(1, "%v", err)
			}
		}
		if refusedFile != "" {
			return withCode(2, "%s already exists; the patch creates reference documents, it does not replace them", refusedFile)
		}
		outcome := applyOutcome{Skill: item.SkillName, Path: dest, Tokens: item.TokensAfter, Action: "written"}
		if oldRule, newRule, upgrading := item.RuleUpgrade(); upgrading {
			outcome.Detail = "supersedes: " + oldRule + " → " + newRule
		}
		if isNewRule && item.NewRule != nil && strings.TrimSpace(item.NewRule.Scope) == collide.RuleScopeGlobal {
			// 设计规格 §11 反滥用: the non-interactive output must carry the same
			// prominence the review screen gets from the item warnings, because a
			// `--yes` run is precisely the one where nobody else will say it.
			note := "⚠ 此规则将影响所有项目"
			if outcome.Detail != "" {
				note += "; " + outcome.Detail
			}
			outcome.Detail = note
		}
		if dryRun {
			// "written" on a run that wrote nothing is the kind of line someone
			// pastes into a ticket as proof the change landed.
			outcome.Action = "would " + staged.Action
		}
		outcome.Backup = staged.Backup
		if !dryRun {
			if err := appendApplied(home, tx.stamp, item, dest); err != nil {
				return withCode(1, "record: %v", err)
			}
		}
		outcomes = append(outcomes, outcome)
		applied = append(applied, item)
		if !isNewRule {
			appliedSkills = append(appliedSkills, item)
		}
	}
	if len(declined) > 0 && !dryRun {
		if err := recordDecisions(home, declined); err != nil {
			return withCode(1, "record decisions: %v", err)
		}
	}
	var installed []installedFile
	var memResults []mem.Result
	if len(appliedSkills) > 0 {
		installed, err = installApplied(home, cfg, appliedSkills, tx)
		if err != nil {
			return withCode(1, "%v", err)
		}
		table, err := bindingTable(home)
		if err != nil {
			return withCode(1, "%v", err)
		}
		plans, warnings := planMemActions(table, memEligible(appliedSkills, reviewed), memMode(cfg))
		for _, warning := range warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "warn: %s\n", warning)
		}
		if len(plans) > 0 {
			memResults = pushMemActions(cfg, plans, dryRun)
		}
	}

	if len(applied) > 0 && !dryRun {
		if err := tx.commit(); err != nil {
			return withCode(1, "record the run: %v", err)
		}
		recordOutcomes(cmd, home, outcomeRecords(applied, reportPath, tx.stamp, installedTargets(installed), time.Now()))
	}

	sort.SliceStable(outcomes, func(i, j int) bool { return outcomes[i].Skill < outcomes[j].Skill })
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), map[string]any{
			"report": reportPath, "dry_run": dryRun, "outcomes": jsonRows(outcomes),
		}); err != nil {
			return err
		}
	} else {
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "report: %s\n", reportPath)
		for _, outcome := range outcomes {
			fmt.Fprintf(out, "  %-7s %-28s %s\n", outcome.Action, outcome.Skill, outcome.Path)
			if outcome.Backup != "" {
				fmt.Fprintf(out, "          backup: %s\n", outcome.Backup)
			}
			if outcome.Detail != "" {
				fmt.Fprintf(out, "          %s\n", outcome.Detail)
			}
		}
		printInstalled(out, installed)
		printMemResults(out, memResults)
		if failed := countMemFailures(memResults); failed > 0 {
			fmt.Fprintf(out, "warn: %d Mem proposal(s) failed; the local writes above stand\n", failed)
		}
		if dryRun {
			fmt.Fprintln(out, "\ndry run: nothing written")
		}
	}
	if refused > 0 {
		// Each refusal already printed its own reason above; this line only has to
		// say the run was not a no-op success.
		return withCode(2, "%d item(s) refused; see the reason on each line above", refused)
	}
	if blocked := countRefusedTargets(installed); blocked > 0 {
		// A refused target is a partial run: the canonical file has the patch and
		// one destination does not. Saying "ok" would hide that from a script.
		return withCode(2, "%d target(s) refused; the canonical copy was written and those targets were left as they were", blocked)
	}
	return nil
}

// countRefusedTargets is how many compiled writes the transaction declined.
func countRefusedTargets(rows []installedFile) int {
	count := 0
	for _, row := range rows {
		if row.Action == "refuse" {
			count++
		}
	}
	return count
}

// installApplied compiles the patched canonical files out to every configured
// target end. It re-reads each canonical file so it compiles what is on disk, not
// what the report claimed.
func installApplied(home string, cfg *config.Config, applied []collide.Accepted, tx *transaction) ([]installedFile, error) {
	var skills []skill.Skill
	for _, item := range applied {
		path := filepath.Join(skill.CanonicalDir(home, item.TargetScope), slug(item.SkillName), "SKILL.md")
		if item.Path != "" && !strings.Contains(filepath.ToSlash(item.Path), "/cache/") {
			path = item.Path
		}
		// Through the transaction: a dry run never wrote the patched bytes to
		// disk, and a real run wants the bytes it just staged, not whatever a
		// concurrent writer left behind.
		raw, err := tx.read(path)
		if err != nil {
			return nil, fmt.Errorf("compile %s: %w", item.SkillName, err)
		}
		meta, body, err := skill.Parse(string(raw))
		if err != nil {
			return nil, fmt.Errorf("compile %s: %w", item.SkillName, err)
		}
		if meta.Name == "" {
			meta.Name = item.SkillName
		}
		skills = append(skills, skill.Skill{
			Name:        meta.Name,
			Scope:       config.NormalizeScope(item.TargetScope),
			Description: meta.Description,
			Tags:        meta.Tags,
			LocalPath:   path,
			Local:       string(raw),
			Body:        body,
			Assets:      skillsAssets(filepath.Dir(path), tx),
			HasLocal:    true,
		}.WithFrontmatter(meta))
	}
	return installSkills(cfg, skills, tx)
}

// skillsAssets is the skill's companion set as the transaction sees it: files a
// patch staged in this run exist only in the pending view during a dry run, and
// compiling from disk would preview a skill that is missing its new reference
// document.
func skillsAssets(dir string, tx *transaction) skill.AssetSet {
	assets := skill.LoadAssetSet(dir)
	pending := tx.pendingUnder(dir)
	if len(pending) > 0 && assets == nil {
		assets = skill.AssetSet{}
	}
	for path, raw := range pending {
		assets[path] = skill.Asset{Body: string(raw), Mode: skill.DefaultAssetMode(path)}
	}
	return assets
}

// sortedCompanionPaths lists the patch's reference documents in a stable order,
// so a run that refuses one of them names the same file every time.
func sortedCompanionPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	return paths
}

// destination is the canonical skill file. inPlace is true when the report was
// generated against a local canonical file (so drift must be re-checked); false
// means the skill had no local copy and one is created — the adopt_upstream case.
func destination(home string, item collide.Accepted) (path string, inPlace bool, err error) {
	if item.CollisionType == "new_rule" {
		// A resolved rules-file target is not a skill path and must never fall
		// through to canonical/<scope>/project-rules/SKILL.md. RuleTargetExists
		// records whether the report verified existing bytes (drift-checkable) or
		// chose to create AGENTS.md.
		return item.Path, item.RuleTargetExists, nil
	}
	if item.Path != "" && !strings.Contains(filepath.ToSlash(item.Path), "/cache/") {
		// Every non-rule patch lands on a skill file, and every skill file lives under
		// canonical/. The path comes out of the report, which is a file: it can be
		// edited or handed around. Without this check a crafted report overwrites any
		// file this user can write, through the one code path whose whole promise is
		// "a verified patch you can trust".
		if !insideCanonical(home, item.Path) {
			return "", false, fmt.Errorf("%s: the report targets %s, outside canonical/", item.SkillName, item.Path)
		}
		return item.Path, true, nil
	}
	return filepath.Join(skill.CanonicalDir(home, item.TargetScope), slug(item.SkillName), "SKILL.md"), false, nil
}

// insideCanonical reports whether path is a file under <home>/canonical. Symlinks are
// not resolved: the check is about where the report points, and a link that later
// moves is the writer's business, not this guard's.
func insideCanonical(home, path string) bool {
	// Both sides go through Abs: on Windows a root built by Join carries no volume
	// while Abs(path) does, and Rel then fails with "can't make … relative to …", so
	// the check answered false for every path on that platform.
	root, err := filepath.Abs(filepath.Join(home, "canonical"))
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func slug(name string) string {
	replacer := strings.NewReplacer(" ", "-", "/", "-", "\\", "-", "..", ".")
	clean := strings.Trim(replacer.Replace(name), ".-")
	if clean == "" {
		return "skill"
	}
	return clean
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// writePrivateFile writes 0600 bytes through the atomic writer.
func writePrivateFile(path string, data []byte) error {
	return paths.WriteFile(path, data, 0o600)
}

// resolveReport lets a run be named instead of pathed: `collider apply collide-20261126`
// and `collider apply collide-20261126.json` both read the file in reports/, because the
// reports directory is the only place these names ever live.
//
// The `.` in the name is not a path separator: a notification that says
// `collider apply collide-<ts>.json` has to work from any working directory, and the
// old "skip names that contain a dot" rule made exactly the printed command fail.
func resolveReport(home, name string) (string, error) {
	if filepath.IsAbs(name) || strings.ContainsRune(name, filepath.Separator) {
		return name, nil
	}
	base := filepath.Base(name)
	for _, candidate := range []string{
		filepath.Join(home, "reports", base),
		filepath.Join(home, "reports", base+".json"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	// A bare name that matches nothing in reports/ is still a usable relative path
	// for a caller who knows where it is.
	if _, err := os.Stat(name); err == nil {
		return name, nil
	}
	return name, nil
}

func newestReport(home string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(home, "reports"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("no reports yet: run `collider collide` first")
		}
		return "", err
	}
	var newest string
	var newestTime time.Time
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(newestTime) {
			newestTime = info.ModTime()
			newest = filepath.Join(home, "reports", entry.Name())
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no reports yet: run `collider collide` first")
	}
	return newest, nil
}

func readReport(path string) (collide.Report, error) {
	var report collide.Report
	raw, err := os.ReadFile(path)
	if err != nil {
		return report, err
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return report, fmt.Errorf("%s: %w", path, err)
	}
	return report, nil
}

// appendApplied keeps an append-only trail so `collider history` can explain every
// change to a skill without consulting a model.
func appendApplied(home, stamp string, item collide.Accepted, dest string) error {
	dir := filepath.Join(home, "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "applied.jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	entry := map[string]any{
		"at":             stamp,
		"skill":          item.SkillName,
		"collision_type": item.CollisionType,
		"confidence":     item.Confidence,
		"path":           dest,
		"previous_hash":  item.BaseHash,
		"new_hash":       hashText(item.Patched),
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// pendingCompile plans every canonical skill against its targets and reports the
// files that are out of date, which is the drift `collider status` prints as
// "N file(s) to compile; run `collider apply`".
func pendingCompile(cfg *config.Config, home string) ([]skill.Skill, int, error) {
	skills, err := managedSkills(home)
	if err != nil {
		return nil, 0, err
	}
	drift := 0
	for _, entry := range skills {
		count, planErr := compile.PendingDrift(entry, scopeTargets(cfg, entry.Scope))
		if planErr != nil {
			// An invalid skill is a refusal `apply` will name when it compiles;
			// counting it as drift here would also make this a silent failure.
			return skills, 0, planErr
		}
		drift += count
	}
	return skills, drift, nil
}

// compilePending finishes a compile that never happened: `collider status` tells
// the user to run `apply` for exactly this drift, and apply used to answer "no
// reports yet", a dead end whose only exit was re-adopting the skill — which
// throws away the canonical edit the compile was supposed to publish.
//
// It reports whether it did anything, so the caller can keep its own answer when
// there was no drift to finish.
func compilePending(cmd *cobra.Command, cfg *config.Config, home string, dryRun, asJSON bool) (bool, error) {
	skills, drift, err := pendingCompile(cfg, home)
	if err != nil {
		return false, withCode(2, "%v", err)
	}
	if drift == 0 {
		return false, nil
	}
	tx := newTransaction(home, dryRun)
	installed, err := installSkills(cfg, skills, tx)
	if err != nil {
		return false, withCode(1, "%v", err)
	}
	if err := tx.commit(); err != nil {
		return false, withCode(1, "record the compile: %v", err)
	}
	blocked := countRefusedTargets(installed)
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), map[string]any{
			"compiled": installed, "dry_run": dryRun,
		}); err != nil {
			return true, err
		}
	} else {
		if dryRun {
			// Nothing was written, so the sentence must not claim it was: a dry run
			// that reports completed work is how a preview gets mistaken for a fix.
			fmt.Fprintln(cmd.OutOrStdout(), "nothing to apply: canonical/ is ahead of its targets; this run would finish the pending compile")
			fmt.Fprintln(cmd.OutOrStdout(), "  dry run: nothing written")
		} else {
			fmt.Fprintln(cmd.OutOrStdout(), "nothing to apply: canonical/ was ahead of its targets, so the pending compile was finished")
		}
		printInstalled(cmd.OutOrStdout(), installed)
	}
	if blocked > 0 {
		return true, withCode(2, "%d target(s) refused; those targets were left exactly as they were", blocked)
	}
	return true, nil
}
