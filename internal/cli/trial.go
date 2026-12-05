package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/rulever"
	"github.com/johnwangggg/memory-collider/internal/trial"
)

// newTrialCmd wires the probation lifecycle: classify candidates by adoption
// risk, add additive ones to a skill's trial section, read the evidence the
// ordinary audit pipeline accrues, and promote or roll back on that evidence.
func newTrialCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trial",
		Short: "Probation lifecycle for rule candidates: evidence decides, not prediction",
	}
	cmd.AddCommand(newTrialClassifyCmd(), newTrialAddCmd(), newTrialStatusCmd(), newTrialResolveCmd(), newTrialHarvestCmd(), newTrialAdoptCmd())
	return cmd
}

func newTrialClassifyCmd() *cobra.Command {
	var input string
	cmd := &cobra.Command{
		Use:   "classify",
		Short: "Classify rule candidates: rule or not, additive or autonomy",
		Long: "Reads a JSONL file of {\"text\": ..., \"source\": ...} candidates and classifies each " +
			"with the cheap extraction-tier gateway. not_rule candidates are dropped, autonomy candidates " +
			"stay behind the human gate, additive candidates are eligible for probation. " +
			"Classifications append to the trial ledger as proposals.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(input)
			if err != nil {
				return withCode(2, "read candidates: %v", err)
			}
			var candidates []trial.Candidate
			for _, line := range strings.Split(string(data), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var c trial.Candidate
				if err := json.Unmarshal([]byte(line), &c); err != nil {
					return withCode(2, "candidates file line not JSON: %v", err)
				}
				if strings.TrimSpace(c.Text) != "" {
					candidates = append(candidates, c)
				}
			}
			if len(candidates) == 0 {
				return withCode(2, "no candidates in %s", input)
			}
			if len(candidates) > 100 {
				return withCode(2, "too many candidates (%d): classify in batches of at most 100", len(candidates))
			}
			gw, ok := cfg.Gateways[cfg.Routing.TraceExtractor]
			if !ok {
				return withCode(2, "routing.trace_extractor names unknown gateway %q", cfg.Routing.TraceExtractor)
			}
			client := llm.New(cfg.Routing.TraceExtractor, gw, cfg.Routing.PrivacySpaces)
			// Memory text leaves the machine through the extraction gateway, so
			// it passes the same L1/L2 redaction every other egress passes.
			spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
			if err != nil {
				return withCode(2, "redaction dictionary: %v", err)
			}
			engine := spaces.Global()
			var numbered strings.Builder
			for i, c := range candidates {
				masked, _ := engine.Redact(c.Text)
				fmt.Fprintf(&numbered, "\n[%d] %s\n", i+1, masked)
			}
			reply, err := client.CompleteJSON(cmd.Context(), trial.ClassifyPrompt(), numbered.String(), "default")
			if err != nil {
				return err
			}
			classes, err := trial.ParseClassifications(string(reply), len(candidates))
			if err != nil {
				return err
			}
			var rows []trial.Row
			counts := map[string]int{}
			for i, class := range classes {
				key := class.Kind + "/" + class.Risk
				counts[key]++
				action := trial.Rejected
				note := class.Reason
				if class.Kind == trial.KindRule {
					action = trial.Proposed
				}
				rows = append(rows, trial.Row{
					Action:   action,
					RuleText: candidates[i].Text,
					Risk:     class.Risk,
					Source:   candidates[i].Source,
					Note:     note,
				})
			}
			if err := trial.Append(home, rows...); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "classified %d candidates: %v\n", len(candidates), counts)
			fmt.Fprintf(cmd.OutOrStdout(), "proposals appended to %s — additive rules are eligible for `collider trial add`\n", trial.LedgerPath(home))
			return nil
		},
	}
	cmd.Flags().StringVar(&input, "input", "", "JSONL file of candidates (required)")
	_ = cmd.MarkFlagRequired("input")
	return cmd
}

func newTrialAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <skill-file> <rule text>",
		Short: "Add a rule to a skill's trial section (probation: additive rules only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			skillFile, ruleText := args[0], args[1]
			data, err := os.ReadFile(skillFile)
			if err != nil {
				return withCode(2, "read skill: %v", err)
			}
			body, err := trial.AddToBody(string(data), ruleText)
			if err != nil {
				return withCode(2, "%v", err)
			}
			_ = rulever.Capture(home, skillFile)
			if err := paths.WriteFile(skillFile, []byte(body), 0o644); err != nil {
				return err
			}
			if verr := rulever.Record(home, skillFile, "add", ruleText); verr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "  warn: rulever: %v\n", verr)
			}
			if err := trial.Append(home, trial.Row{
				Action: trial.Added, RuleText: ruleText, Skill: skillFile, Risk: trial.RiskAdditive,
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "added to trial section of %s — the audit pipeline now measures it like every other rule\n", skillFile)
			return nil
		},
	}
}

func newTrialStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Cross-reference trial rules with the audit verdict ledger",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			rows, err := trial.ReadLedger(home)
			if err != nil {
				return err
			}
			state := trial.State(rows)
			verdicts, err := readAuditVerdicts(home)
			if err != nil {
				return err
			}
			active := 0
			for hash, row := range state {
				if row.Action != trial.Added {
					continue
				}
				active++
				v := verdicts[hash]
				fmt.Fprintf(cmd.OutOrStdout(), "%s [%s] %s\n", hash, row.Skill, truncate(row.RuleText, 70))
				fmt.Fprintf(cmd.OutOrStdout(), "  evidence: %d compliant / %d violated / %d unobserved across audit runs\n", v[audit.Compliant], v[audit.Violated], v[audit.Unobserved])
			}
			if active == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no rules currently in trial")
			}
			return nil
		},
	}
}

func newTrialResolveCmd() *cobra.Command {
	var promote, rollback string
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Promote or roll back a trial rule, by hash",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if (promote == "") == (rollback == "") {
				return withCode(2, "exactly one of --promote or --rollback is required")
			}
			hash, action := promote, trial.Promoted
			if rollback != "" {
				hash, action = rollback, trial.RolledBack
			}
			rows, err := trial.ReadLedger(home)
			if err != nil {
				return err
			}
			row, ok := trial.State(rows)[hash]
			if !ok || row.Action != trial.Added {
				return withCode(2, "no active trial rule with hash %s", hash)
			}
			if err := resolveTrialRule(home, row, action); err != nil {
				return withCode(2, "%v", err)
			}
			if err := trial.Append(home, trial.Row{
				Action: action, RuleText: row.RuleText, Skill: row.Skill,
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s in %s\n", action, hash, row.Skill)
			return nil
		},
	}
	cmd.Flags().StringVar(&promote, "promote", "", "rule hash to promote out of probation")
	cmd.Flags().StringVar(&rollback, "rollback", "", "rule hash to roll back out of the skill")
	return cmd
}

// readAuditVerdicts scans the audit ledger into per-hash verdict tallies.
func readAuditVerdicts(home string) (map[string]map[string]int, error) {
	out := map[string]map[string]int{}
	data, err := os.ReadFile(audit.LedgerPath(home))
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row audit.LedgerRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("audit ledger: %w", err)
		}
		if out[row.RuleHash] == nil {
			out[row.RuleHash] = map[string]int{}
		}
		out[row.RuleHash][row.Verdict]++
	}
	return out, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
