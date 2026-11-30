package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/binding"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/mem"
)

// memPlan is one proposal derived from a reviewed apply. SkillID comes from
// bindings.yaml, never from the model, so a report can only improve a skill the
// user actually bound.
type memPlan struct {
	mem.Payload
	SkillName string `json:"skill_name"`
	Source    string `json:"path,omitempty"`
}

// planMemActions turns accepted collisions into MCP proposals. The model's own
// nowledge_mem_actions are used for text only; the binding table decides targets.
//
// mode is the target's `mode:` ("" behaves as propose_and_check). `propose_only`
// means the reviewer asked for proposals and nothing else, so a regression check —
// a different kind of object in Mem, with its own review — is not sent.
func planMemActions(table *binding.Table, items []collide.Accepted, mode string) ([]memPlan, []string) {
	skipChecks := mode == "propose_only"
	var plans []memPlan
	var warnings []string
	for _, item := range items {
		actions := item.MemActions
		if skipChecks && actions.SuggestCheck != nil {
			warnings = append(warnings, fmt.Sprintf(
				"%s: mode propose_only; the regression check is not pushed", item.SkillName))
			actions.SuggestCheck = nil
		}
		// The binding table is keyed by scope. A project-scoped skill asked for a
		// global binding never finds one, which used to look exactly like "Mem does
		// not know this skill yet" and took the create_skill path instead.
		row := table.Find(item.SkillName, config.NormalizeScope(item.TargetScope))
		skillID := ""
		if row != nil {
			skillID = row.MemID
		}
		if skillID == "" && actions.SkillID != "" {
			warnings = append(warnings, fmt.Sprintf(
				"%s: report names skill_id %s but it is not bound in bindings.yaml; skipping the Mem push", item.SkillName, actions.SkillID))
			continue
		}
		if skillID == "" {
			if actions.ProposeImprovement == "" && actions.SuggestCheck == nil && strings.TrimSpace(item.Rationale) == "" {
				continue
			}
			// Mem does not know this skill yet, so it cannot be improved and has no id
			// to hang a check on. The contract for a new skill is create_skill (设计规格
			// D5); the check waits for the id Mem assigns on approval.
			purpose := strings.TrimSpace(actions.ProposeImprovement)
			if purpose == "" {
				purpose = strings.TrimSpace(item.Rationale)
			}
			if purpose == "" {
				warnings = append(warnings, fmt.Sprintf(
					"%s: no purpose to open a Mem skill with; skipping the Mem push", item.SkillName))
				continue
			}
			plans = append(plans, memPlan{
				Payload: mem.Payload{
					Action:    mem.ActionCreate,
					SkillName: item.SkillName,
					Purpose:   purpose,
					ThreadIDs: evidenceThreads(item),
				},
				Source: item.Path,
			})
			if actions.SuggestCheck != nil {
				warnings = append(warnings, fmt.Sprintf(
					"%s: create_skill runs first; the regression check waits until Mem assigns a skill id", item.SkillName))
			}
			continue
		}
		if actions.ProposeImprovement == "" && actions.SuggestCheck == nil {
			continue
		}
		if actions.ProposeImprovement != "" {
			plans = append(plans, memPlan{
				Payload: mem.Payload{
					Action:    mem.ActionImprove,
					SkillName: item.SkillName,
					SkillID:   skillID,
					What:      actions.ProposeImprovement,
				},
				Source: item.Path,
			})
		}
		if actions.SuggestCheck != nil {
			plans = append(plans, memPlan{
				Payload: mem.Payload{
					Action:      mem.ActionSuggest,
					SkillName:   item.SkillName,
					SkillID:     skillID,
					Task:        actions.SuggestCheck.Task,
					MustInclude: actions.SuggestCheck.MustInclude,
				},
				Source: item.Path,
			})
		}
	}
	return plans, warnings
}

// evidenceThreads lists the transcripts a collision rests on, once each, so a Mem
// proposal carries the same provenance the report does.
func evidenceThreads(item collide.Accepted) []string {
	seen := map[string]bool{}
	var out []string
	for _, ref := range item.EvidenceRefs {
		if ref.ThreadID == "" || seen[ref.ThreadID] {
			continue
		}
		seen[ref.ThreadID] = true
		out = append(out, ref.ThreadID)
	}
	return out
}

// pushMemActions sends every plan. A Mem outage is reported, never fatal: the
// local files are already written.
func pushMemActions(cfg *config.Config, plans []memPlan, dryRun bool) []mem.Result {
	var results []mem.Result
	target := memTarget(cfg)
	if target == nil {
		return results
	}
	client := mem.New(target.MCPURL, cfg.LocalSources.NowledgeMem.AppName, "default", 20)
	if dryRun {
		for _, plan := range plans {
			results = append(results, mem.Result{Action: plan.Action, SkillID: plan.SkillID, Skipped: true, Detail: "dry run"})
		}
	} else if len(plans) > 0 {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		for _, plan := range plans {
			results = append(results, client.Push(ctx, plan.Payload))
		}
	}
	return results
}

// printMemResults reports one line per proposal.
func printMemResults(out io.Writer, results []mem.Result) {
	for _, result := range results {
		switch {
		case result.OK:
			fmt.Fprintf(out, "  mem %-26s ok      %s\n", result.Action, result.SkillID)
		case result.Skipped:
			fmt.Fprintf(out, "  mem %-26s skip    %s\n", result.Action, result.Detail)
		default:
			fmt.Fprintf(out, "  mem %-26s FAILED  %s\n", result.Action, result.Detail)
		}
	}
}

// countMemFailures separates a real failure from a dry run, which reports every
// plan as skipped.
func countMemFailures(results []mem.Result) int {
	failed := 0
	for _, result := range results {
		if !result.OK && !result.Skipped {
			failed++
		}
	}
	return failed
}

// memMode is the nowledge_mem_mcp target's `mode:`. An absent target behaves as
// propose_and_check, which is every action the proposal path can send.
func memMode(cfg *config.Config) string {
	if target := memTarget(cfg); target != nil {
		return target.Mode
	}
	return ""
}

func memTarget(cfg *config.Config) *config.Target {
	if !cfg.LocalSources.NowledgeMem.Enabled {
		return nil
	}
	for _, target := range cfg.Scopes.Global.Targets {
		if target.Type != "nowledge_mem_mcp" || target.Mode == "disabled" {
			continue
		}
		if target.MCPURL == "" {
			continue
		}
		return &target
	}
	return nil
}

func newMemCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mem",
		Short: "Inspect and push Nowledge Mem skill proposals",
	}
	cmd.AddCommand(newMemProbeCmd(), newMemPushCmd())
	return cmd
}

func newMemProbeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "probe",
		Short: "Check the Nowledge Mem MCP endpoint answers initialize",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			target := memTarget(cfg)
			if target == nil {
				return withCode(2, "no enabled nowledge_mem_mcp target in config.yaml")
			}
			client := mem.New(target.MCPURL, cfg.LocalSources.NowledgeMem.AppName, "default", 15)
			if err := client.Probe(context.Background()); err != nil {
				return withCode(2, "%v", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "nowledge mem reachable: %s\n", target.MCPURL)
			return nil
		},
	}
}

func newMemPushCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "push [report]",
		Short: "Propose a reviewed report's skill changes to Nowledge Mem",
		Long: "Push sends propose_skill_improvement and suggest_skill_check for skills that\n" +
			"bindings.yaml binds to a Nowledge Mem skill id. Mem runs its own A/B review;\n" +
			"nothing is activated here.",
		RunE: runMemPush,
	}
	cmd.Flags().String("report", "", "report JSON path (default: newest in reports/)")
	cmd.Flags().String("only", "", "push just one skill")
	cmd.Flags().Bool("dry-run", false, "print the payloads without sending")
	cmd.Flags().Bool("json", false, "emit a JSON summary")
	return cmd
}

func runMemPush(cmd *cobra.Command, args []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	reportPath, _ := flags.GetString("report")
	only, _ := flags.GetString("only")
	dryRun, _ := flags.GetBool("dry-run")
	asJSON, _ := flags.GetBool("json")

	if reportPath == "" && len(args) > 0 {
		reportPath = args[0]
	}
	if reportPath == "" {
		reportPath, err = newestReport(home)
		if err != nil {
			return withCode(2, "%v", err)
		}
	}
	report, err := readReport(reportPath)
	if err != nil {
		return withCode(2, "%v", err)
	}
	table, err := bindingTable(home)
	if err != nil {
		return withCode(1, "%v", err)
	}

	var items []collide.Accepted
	for _, accepted := range report.Accepted {
		if only != "" && accepted.SkillName != only {
			continue
		}
		items = append(items, accepted)
	}
	plans, warnings := planMemActions(table, items, memMode(cfg))
	for _, warning := range warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "warn: %s\n", warning)
	}
	if len(plans) == 0 {
		// An empty push is a result, not a note: the JSON consumer must see the
		// envelope it parses on every other run.
		if asJSON {
			if err := writeJSON(cmd.OutOrStdout(), map[string]any{
				"report": reportPath, "dry_run": dryRun,
				"plans": jsonRows(plans), "results": jsonRows([]mem.Result{}),
			}); err != nil {
				return err
			}
			return nil
		}
		fmt.Fprintln(cmd.OutOrStdout(), "nothing to push: no bound skill has a Nowledge Mem proposal")
		return nil
	}
	results := pushMemActions(cfg, plans, dryRun)
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), map[string]any{
			"report": reportPath, "dry_run": dryRun,
			"plans": plans, "results": jsonRows(results),
		}); err != nil {
			return err
		}
	} else {
		printMemResults(cmd.OutOrStdout(), results)
	}
	// A push that failed for every plan is a failed run whichever way it was
	// printed; exiting 0 turned a dead Mem connection into a green timer.
	if failed := countMemFailures(results); failed > 0 {
		return withCode(2, "%d Mem proposal(s) failed", failed)
	}
	return nil
}
