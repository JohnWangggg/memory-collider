package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/ledger"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// reviewMute answers "is this (skill, collision_type) already decided" for the
// runner's pre-Stage-2 filter. It only ever speaks for the global scope: a
// project-scoped ignore is applied after verification, when the project is known.
func reviewMute(home string, catalog []skill.Skill) func(string, string) (bool, string) {
	store, err := ledger.Load(home)
	if err != nil || store.Len() == 0 {
		return nil
	}
	hashes := map[string]string{}
	for _, entry := range catalog {
		hashes[strings.ToLower(entry.Name)] = skill.Fingerprint(entry.Base)
	}
	now := time.Now().UTC()
	return func(name, collisionType string) (bool, string) {
		identity := ledger.For(name, collisionType, "")
		return store.Suppressed(identity, hashes[strings.ToLower(name)], now, ledger.DefaultCooldown)
	}
}

// suppressReviewed moves collisions the human already decided about out of the
// accepted list. There is deliberately no flag to bypass it: `--all` re-reads
// threads, it does not overturn a human decision. `collider ignore --remove` does.
func suppressReviewed(home string, report *collide.Report) (int, error) {
	store, err := ledger.Load(home)
	if err != nil {
		return 0, err
	}
	if store.Len() == 0 {
		return 0, nil
	}
	now := time.Now().UTC()
	kept := make([]collide.Accepted, 0, len(report.Accepted))
	for _, item := range report.Accepted {
		identity := ledger.For(item.SkillName, item.CollisionType, item.Project)
		suppressed, reason := store.Suppressed(identity, item.UpstreamHash, now, ledger.DefaultCooldown)
		if !suppressed {
			kept = append(kept, item)
			continue
		}
		report.SuppressedByReview = append(report.SuppressedByReview, collide.Suppressed{
			Skill:         item.SkillName,
			CollisionType: item.CollisionType,
			Confidence:    item.Confidence,
			Reason:        reason,
		})
	}
	withheld := len(report.Accepted) - len(kept)
	report.Accepted = kept
	return withheld, nil
}

// newIgnoreCmd records a standing decision about a collision identity so the
// next patrol does not propose it again.
func newIgnoreCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ignore [skill:collision_type]",
		Short: "Remember that a collision was rejected, so it is not proposed again",
		Long: "Records a decision in state/review.jsonl.\n\n" +
			"By default the decision is global: the collision is suppressed in every\n" +
			"project. `--project <path>` narrows it to one project, so muting a rule\n" +
			"here does not hide it elsewhere. `--until-upstream-change` re-opens the\n" +
			"decision the moment the upstream body the skill was derived from moves.\n\n" +
			"`collider ignore --list` shows the decision in force for every identity.\n" +
			"`collider ignore --remove` records an acceptance instead, which lifts it.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return withCode(2, "%v", err)
			}
			list, _ := cmd.Flags().GetBool("list")
			remove, _ := cmd.Flags().GetBool("remove")
			reason, _ := cmd.Flags().GetString("reason")
			categoryFlag, _ := cmd.Flags().GetString("category")
			project, _ := cmd.Flags().GetString("project")
			untilUpstream, _ := cmd.Flags().GetBool("until-upstream-change")
			out := cmd.OutOrStdout()

			store, err := ledger.Load(home)
			if err != nil {
				return withCode(2, "review ledger: %v", err)
			}
			if list {
				printStanding(out, store, home)
				return nil
			}
			if len(args) == 0 {
				return withCode(2, "needs an identity like `my-debug:missing_guardrail` (or --list)")
			}
			skillName, collisionType, err := splitIdentity(args[0])
			if err != nil {
				return withCode(2, "%v", err)
			}
			identity := ledger.For(skillName, collisionType, project)
			if remove {
				if err := store.Lift(identity); err != nil {
					return withCode(1, "%v", err)
				}
				fmt.Fprintf(out, "lifted %s:%s%s; it will be proposed again\n", skillName, collisionType, describeScope(identity))
				return nil
			}
			category, err := ledger.NormalizeCategory(categoryFlag)
			if err != nil {
				return withCode(2, "%v", err)
			}
			until := ""
			upstreamHash := ""
			if untilUpstream {
				until = ledger.UntilUpstreamChange
				upstreamHash, err = currentUpstreamHash(home, skillName)
				if err != nil {
					return withCode(1, "%v", err)
				}
			}
			if err := store.Ignore(identity, reason, category, until, upstreamHash); err != nil {
				return withCode(1, "%v", err)
			}
			// Two "in"s in one line ("in /work/alpha in <ledger>") read as one
			// clause; the parenthetical keeps the scope and the file apart.
			fmt.Fprintf(out, "ignored %s:%s%s (recorded in %s)\n", skillName, collisionType, describeScope(identity), ledger.FilePath(home))
			return nil
		},
	}
	cmd.Flags().Bool("list", false, "show the decision in force for every identity")
	cmd.Flags().Bool("remove", false, "lift an ignore or cooldown")
	cmd.Flags().String("reason", "", "why it was rejected (recorded in the ledger)")
	cmd.Flags().String("category", "", "closed rejection class: wrong-evidence, already-covered, too-narrow, too-broad, disagree")
	cmd.Flags().String("project", "", "narrow the decision to one project directory (default: global)")
	cmd.Flags().Bool("until-upstream-change", false, "re-open the decision when the upstream body of the skill changes")
	return cmd
}

// splitIdentity parses `skill:collision_type`. The skill name never contains a
// colon, so the last colon is the separator even if a type ever grows one.
func splitIdentity(raw string) (string, string, error) {
	for index := len(raw) - 1; index >= 0; index-- {
		if raw[index] != ':' {
			continue
		}
		skillName := raw[:index]
		collisionType := raw[index+1:]
		if skillName == "" || collisionType == "" {
			break
		}
		if _, ok := collide.ValidProposalTypes[collisionType]; !ok {
			return "", "", fmt.Errorf("unknown collision type %q; valid: %s", collisionType, collisionTypeList())
		}
		return skillName, collisionType, nil
	}
	return "", "", fmt.Errorf("expected `skill:collision_type`, got %q", raw)
}

// reportReviewLedger is the one-line ignore statistic `collider status` shows (需求
// :489). It counts what is actually in force now, so a decision that expired
// with its upstream is not reported as still muting anything.
func reportReviewLedger(out io.Writer, home string) {
	inForce, cooling, err := reviewIgnores(home)
	if err != nil {
		fmt.Fprintf(out, "Review ignores: unreadable (%v)\n", err)
		return
	}
	fmt.Fprintf(out, "Review ignores: %d in force, %d cooling down\n", inForce, cooling)
}

// upstreamHashes resolves the current upstream fingerprint per skill once, so a
// ledger with many decisions does not re-read the whole cache for each row.
type upstreamHashes struct {
	home   string
	loaded map[string]string
}

// of returns the fingerprint of the skill's cached upstream body, or "" when it
// cannot be read. Empty is the fail-open answer: an expiry that cannot be checked
// must re-open the decision rather than keep it muted forever, and a broken cache
// must never turn `collider status` into an error.
func (u *upstreamHashes) of(skillName string) string {
	if u.loaded == nil {
		u.loaded = map[string]string{}
	}
	if hash, ok := u.loaded[skillName]; ok {
		return hash
	}
	hash, err := currentUpstreamHash(u.home, skillName)
	if err != nil {
		hash = ""
	}
	u.loaded[skillName] = hash
	return hash
}

func printStanding(out io.Writer, store *ledger.Store, home string) {
	rows := store.Standing()
	if len(rows) == 0 {
		fmt.Fprintln(out, "No review decisions recorded yet.")
		return
	}
	now := time.Now().UTC()
	watched := &upstreamHashes{home: home}
	fmt.Fprintln(out, "DECISION  SKILL:COLLISION_TYPE                     SCOPE                 (in force)")
	for _, row := range rows {
		// `accepted` in the ledger means "lifted": it is how --remove cancels an
		// ignore without rewriting history.
		state := row.Action
		if row.Action == ledger.ActionAccepted {
			state = "lifted"
		} else if !store.InForce(row, watched.of(row.Skill), now, ledger.DefaultCooldown) {
			state = "expired"
		}
		scope := "global"
		if row.Scope == ledger.ScopeProject {
			scope = "project:" + row.Project
		}
		if runes := []rune(scope); len(runes) > 20 {
			scope = string(runes[:19]) + "…"
		}
		fmt.Fprintf(out, "%-9s %s:%s", state, row.Skill, row.CollisionType)
		fmt.Fprintf(out, "  %-20s", scope)
		if row.Until == ledger.UntilUpstreamChange {
			fmt.Fprintf(out, " until upstream change")
		}
		if row.Category != "" {
			fmt.Fprintf(out, " [%s]", row.Category)
		}
		if row.Reason != "" {
			fmt.Fprintf(out, "  — %s", row.Reason)
		}
		fmt.Fprintln(out)
	}
}

// describeScope is the human half of `collider ignore`: an empty project reads as a
// global decision, because that is what it is.
func describeScope(identity ledger.Identity) string {
	if identity.Scope == ledger.ScopeProject {
		return " in " + identity.Project
	}
	return " globally"
}

// currentUpstreamHash fingerprints the upstream body a skill was synced from, for
// `collider ignore --until-upstream-change`. A skill with no cached base cannot be
// watched: recording an expiry with nothing to compare against would either mute
// forever or re-open immediately, and neither is what the reviewer asked for.
func currentUpstreamHash(home, skillName string) (string, error) {
	bases, err := skill.LoadBases(home)
	if err != nil {
		return "", fmt.Errorf("read upstream bases: %w", err)
	}
	for _, base := range bases {
		if base.Name != skillName {
			continue
		}
		if strings.TrimSpace(base.Base) == "" {
			break
		}
		return skill.Fingerprint(base.Base), nil
	}
	return "", fmt.Errorf("skill %q has no cached upstream base (run `collider sync`), so an ignore that expires on an upstream change has nothing to watch; use a permanent ignore instead", skillName)
}
