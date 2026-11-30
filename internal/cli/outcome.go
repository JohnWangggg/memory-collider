package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/outcome"
)

// outcomeRecords turns what `collider apply` wrote into effect-tracking records.
// `report` names the report the patch came from and `stamp` the apply, so a
// reader can find both.
func outcomeRecords(applied []collide.Accepted, report, applyStamp string, targets []string, now time.Time) []outcome.Record {
	records := make([]outcome.Record, 0, len(applied))
	for _, item := range applied {
		threads := make([]string, 0, len(item.EvidenceRefs))
		seen := map[string]bool{}
		for _, ref := range item.EvidenceRefs {
			if ref.ThreadID == "" || seen[ref.ThreadID] {
				continue
			}
			seen[ref.ThreadID] = true
			threads = append(threads, ref.ThreadID)
		}
		scope := config.NormalizeScope(item.TargetScope)
		if item.CollisionType == "new_rule" {
			scope = item.TargetScope
			// Semantic gap (design E1): outcome.Record identities are only
			// (skill, collision_type, scope); they do not carry rule text or a rule
			// lineage id, so the v1 record cannot be marked `superseded` without
			// changing the outcomes format. The replacement lineage is preserved in
			// the collision report (`new_rule.supersedes`) and its effect is in the
			// rules file, while outcome recurrence continues to match friction rather
			// than rule text.
		}
		records = append(records, outcome.Record{
			At:               now.UTC().Format(time.RFC3339),
			Apply:            applyStamp,
			Skill:            item.SkillName,
			CollisionType:    item.CollisionType,
			Confidence:       item.Confidence,
			Report:           report,
			Upstream:         item.Upstream,
			BaseHash:         item.BaseHash,
			TokensAfter:      item.TokensAfter,
			Scope:            scope,
			FrictionCategory: item.FrictionCategory,
			Targets:          targets,
			EvidenceThreads:  threads,
		})
	}
	return records
}

// observedFrom describes this run's verified collisions for the tracker. Only
// accepted (gatekeeper-verified) collisions count: a hallucinated cluster must
// not be able to mark a good guardrail as broken.
func observedFrom(accepted []collide.Accepted, clusters []collide.Cluster) []outcome.Observed {
	// Evidence timestamps live on the cluster; the candidate only carries refs.
	when := map[string]time.Time{}
	for _, cluster := range clusters {
		for _, evidence := range cluster.Evidences {
			at := outcome.ParseTime(evidence.Timestamp)
			if at.IsZero() || evidence.ThreadID == "" {
				continue
			}
			index := cluster.ClusterID + "\x00" + evidence.ThreadID
			if existing, ok := when[index]; !ok || at.After(existing) {
				when[index] = at
			}
		}
	}
	out := make([]outcome.Observed, 0, len(accepted))
	for _, item := range accepted {
		threads := map[string]time.Time{}
		for _, ref := range item.EvidenceRefs {
			at := outcome.ParseTime(ref.Timestamp)
			if at.IsZero() {
				at = when[ref.ClusterID+"\x00"+ref.ThreadID]
			}
			if at.IsZero() || ref.ThreadID == "" {
				continue
			}
			if existing, ok := threads[ref.ThreadID]; !ok || at.After(existing) {
				threads[ref.ThreadID] = at
			}
		}
		if len(threads) == 0 {
			continue
		}
		out = append(out, outcome.Observed{Skill: item.SkillName, CollisionType: item.CollisionType, Threads: threads})
	}
	return out
}

// recordOutcomes persists this apply. A failure is a warning, not an abort: the
// patch is already written and rolling the report back would be a lie.
func recordOutcomes(cmd *cobra.Command, home string, records []outcome.Record) {
	if len(records) == 0 {
		return
	}
	store, err := outcome.Load(home)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: outcomes not recorded: %v\n", err)
		return
	}
	if err := store.Append(records); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: outcomes not recorded: %v\n", err)
		return
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "  %d guardrail(s) tracked in %s\n", len(records), outcome.FilePath(home))
}

// newOutcomeCmd answers "did the guardrails I applied actually hold?".
func newOutcomeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "outcome",
		Short: "Show whether applied guardrails held, by looking for the same friction later",
		Long: "Every `collider apply` records what it changed in state/outcomes.jsonl.\n\n" +
			"`collider collide` then reports a recurrence when the same skill and collision\n" +
			"type is verified again from threads younger than the patch. A guardrail\n" +
			"with no recurrence has earned its tokens; one with recurrences has not.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return withCode(2, "%v", err)
			}
			asJSON, _ := cmd.Flags().GetBool("json")
			store, err := outcome.Load(home)
			if err != nil {
				return withCode(2, "outcomes: %v", err)
			}
			recurrences, err := outcome.LoadRecurrences(home)
			if err != nil {
				return withCode(2, "recurrences: %v", err)
			}
			summaries := outcome.Summaries(store.Records(), recurrences)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{
					"outcomes_file": outcome.FilePath(home),
					"applied":       store.Len(),
					"skills":        summaries,
				})
			}
			printOutcomes(cmd.OutOrStdout(), home, store.Records(), summaries)
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "machine-readable output")
	return cmd
}

func printOutcomes(out io.Writer, home string, records []outcome.Record, summaries []outcome.Summary) {
	if len(records) == 0 {
		fmt.Fprintln(out, "No guardrails applied yet; nothing to track.")
		return
	}
	fmt.Fprintf(out, "Outcomes: %s (%d guardrail(s))\n\n", outcome.FilePath(home), len(records))
	fmt.Fprintln(out, "SKILL / COLLISION_TYPE                         APPLIED  LAST APPLIED          RECURRENCES")
	for _, summary := range summaries {
		state := "—"
		if summary.Recurrences > 0 {
			state = fmt.Sprintf("%d (last %s)", summary.Recurrences, shortDate(summary.LastRecurrence))
		}
		fmt.Fprintf(out, "%-44s %7d  %-20s %s\n", summary.Skill+"/"+summary.CollisionType, summary.Applied, shortDate(summary.LastApplied), state)
	}
	fmt.Fprintln(out)
	for _, record := range records {
		if len(record.EvidenceThreads) == 0 {
			continue
		}
		fmt.Fprintf(out, "  %s learned from %s\n", record.Skill, strings.Join(record.EvidenceThreads, ", "))
	}
	fmt.Fprintln(out, "A recurrence means the same friction was verified again from threads newer than the patch: that guardrail did not hold.")
}

func shortDate(raw string) string {
	at := outcome.ParseTime(raw)
	if at.IsZero() {
		return raw
	}
	return at.Format("2006-01-02 15:04")
}

// detectRecurrences asks the outcomes file whether any guardrail this run just
// re-derived is one the repo already applied. It never fails a run: a missing or
// unreadable file only means the question cannot be answered yet.
func detectRecurrences(home string, report collide.Report) ([]collide.Recurrence, error) {
	store, err := outcome.Load(home)
	if err != nil {
		return nil, err
	}
	if store.Len() == 0 {
		return nil, nil
	}
	observed := observedFrom(report.Accepted, report.Clusters)
	if len(observed) == 0 {
		return nil, nil
	}
	found := store.Recurrences(observed, time.Now().UTC())
	if len(found) == 0 {
		return nil, nil
	}
	// The log is what makes `collider outcome` answer without another patrol.
	if err := outcome.AppendRecurrences(home, found); err != nil {
		return nil, err
	}
	out := make([]collide.Recurrence, 0, len(found))
	for _, recurrence := range found {
		out = append(out, collide.Recurrence{
			Skill:         recurrence.Skill,
			CollisionType: recurrence.CollisionType,
			AppliedAt:     recurrence.At,
			Days:          recurrence.Days,
			Threads:       recurrence.Threads,
			Report:        recurrence.Report,
		})
	}
	return out, nil
}

// recurrenceNotes summarises, per skill, the last guardrail that did not hold.
//
// It is loaded before Stage 2 runs so the engine can be told "you already fixed
// this surface and it came back". Without it the second proposal for the same
// skill is blind to the first having failed, and the reviewer sees the same patch
// twice — which is how a tool trains its user to ignore it.
//
// A note per skill, newest recurrence winning: the map is keyed by the lowercased
// skill name because persisted records are written by earlier binaries that did
// not normalise it.
func recurrenceNotes(home string) map[string]string {
	list, err := outcome.LoadRecurrences(home)
	if err != nil || len(list) == 0 {
		return nil
	}
	type seen struct {
		at      string
		days    int
		threads int
		categor string
	}
	newest := map[string]seen{}
	for _, item := range list {
		name := strings.ToLower(strings.TrimSpace(item.Skill))
		if name == "" {
			continue
		}
		if prior, ok := newest[name]; ok && prior.at > item.ObservedAt {
			continue
		}
		newest[name] = seen{at: item.ObservedAt, days: item.Days, threads: len(item.Threads), categor: item.FrictionCategory}
	}
	notes := make(map[string]string, len(newest))
	for name, item := range newest {
		note := fmt.Sprintf("a guardrail for this skill was already applied and the same friction came back %d day(s) later in %d newer thread(s)", item.days, item.threads)
		if item.categor != "" {
			note += " (" + item.categor + ")"
		}
		note += "; the previous patch fixed the symptom, so this one has to reach the cause — prefer changing description/globs so the skill loads on time, or a script the agent cannot forget"
		notes[name] = note
	}
	return notes
}
