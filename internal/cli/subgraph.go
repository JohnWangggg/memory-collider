package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/subgraph"
)

func newSubgraphCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "subgraph",
		Short: "Export anonymized Subgraph OKF bundles and diff peer OKF bundles against local context",
	}
	cmd.AddCommand(newSubgraphExportCmd(), newSubgraphDiffCmd())
	return cmd
}

func newSubgraphExportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export a sliced, redacted Subgraph OKF bundle and optional multi-harness adapters",
		Long: "Slices a Nowledge Mem GraphSnapshot (or pre-exported JSON snapshot) by community,\n" +
			"label, or entity, applies mandatory L1/L2 redaction and private-path scrubbing,\n" +
			"enforces fail-closed public-hygiene checks, writes a self-contained OKF bundle,\n" +
			"and optionally compiles multi-harness adapter directories.",
		RunE: runSubgraphExport,
	}
	cmd.Flags().String("space", "", "Nowledge Mem space ID to read the graph snapshot from")
	cmd.Flags().String("community", "", "filter subgraph slice by community ID or name")
	cmd.Flags().String("label", "", "filter subgraph slice by label")
	cmd.Flags().String("entity", "", "filter subgraph slice by bridge or entity name")
	cmd.Flags().String("graph", "", "JSON file containing a pre-exported graph snapshot")
	cmd.Flags().String("out", "", "output directory for the exported OKF bundle")
	cmd.Flags().Bool("include-skills", false, "include matching global canonical skills under skills/ (redacted and public-hygiene checked)")
	cmd.Flags().Bool("adapters", false, "compile multi-harness adapter directory (.claude/skills, .cursor/rules, AGENTS.md)")
	cmd.Flags().Bool("json", false, "emit the export summary as a single JSON document on stdout")
	return cmd
}

func runSubgraphExport(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	spaceFlag, _ := flags.GetString("space")
	community, _ := flags.GetString("community")
	label, _ := flags.GetString("label")
	entity, _ := flags.GetString("entity")
	graphPath, _ := flags.GetString("graph")
	outDir, _ := flags.GetString("out")
	includeSkills, _ := flags.GetBool("include-skills")
	adapters, _ := flags.GetBool("adapters")
	asJSON, _ := flags.GetBool("json")

	if strings.TrimSpace(outDir) == "" {
		return withCode(2, "--out directory is required for subgraph export")
	}

	snap, err := loadRetroGraph(cmd, cfg, graphPath, spaceFlag)
	if err != nil {
		return err
	}

	spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return withCode(2, "redaction dictionary: %v", err)
	}
	redactEngine := spaces.Global()
	if custom := spaces.For(snap.SpaceID); custom != nil {
		redactEngine = custom
	}

	var canonicalSkills []skill.Skill
	if includeSkills {
		loaded, _ := skill.LoadCanonical(home, "global")
		canonicalSkills = filterExportSkills(loaded, community, label, entity)
	}

	res, err := subgraph.Export(snap, subgraph.ExportOptions{
		SpaceID:         snap.SpaceID,
		Community:       community,
		Label:           label,
		Entity:          entity,
		OutDir:          outDir,
		Adapters:        adapters,
		RedactionEngine: redactEngine,
		KnownProjects:   collectKnownProjects(home, cfg),
		CanonicalSkills: canonicalSkills,
	})
	if err != nil {
		if errors.Is(err, subgraph.ErrHygieneViolation) {
			return withCode(2, "%v", err)
		}
		return withCode(1, "subgraph export: %v", err)
	}

	if asJSON {
		return writeJSON(cmd.OutOrStdout(), res)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "exported Subgraph OKF bundle to %s (%d procedure(s), %d crystal(s), %d skill(s), %d adapter file(s))\n",
		res.OutDir, res.Procedures, res.Crystals, res.Skills, len(res.AdapterFiles))
	return nil
}

func filterExportSkills(skills []skill.Skill, community, label, entity string) []skill.Skill {
	var filters []string
	for _, raw := range []string{community, label, entity} {
		if trimmed := strings.ToLower(strings.TrimSpace(raw)); trimmed != "" {
			filters = append(filters, trimmed)
		}
	}
	out := make([]skill.Skill, 0, len(skills))
	for _, sk := range skills {
		if strings.EqualFold(strings.TrimSpace(sk.Name), "user-preferences") {
			continue
		}
		if len(filters) == 0 {
			out = append(out, sk)
			continue
		}
		haystack := strings.ToLower(sk.Name + "\n" + sk.Description + "\n" + strings.Join(sk.Tags, " ") + "\n" + sk.Body)
		for _, f := range filters {
			if strings.Contains(haystack, f) {
				out = append(out, sk)
				break
			}
		}
	}
	return out
}

func newSubgraphDiffCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff <bundle-dir>",
		Short: "Scan and diff a peer OKF bundle against local graph communities and canonical skills",
		Long: "Runs static security scanning on a peer OKF bundle before comparing its clean\n" +
			"procedural notes against local graph communities, crystals, and canonical skills,\n" +
			"distinguishing missing procedures, already-covered practices, and local conflicts.",
		RunE: runSubgraphDiff,
	}
	cmd.Flags().String("space", "", "Nowledge Mem space ID to read local graph context from")
	cmd.Flags().String("graph", "", "JSON file containing a pre-exported local graph snapshot")
	cmd.Flags().String("out", "", "write the Markdown diff report to this file")
	cmd.Flags().Bool("semantic", false, "enable LLM cross-lingual semantic alignment (e.g. Chinese <-> English) with privacy and redaction gates")
	cmd.Flags().Bool("json", false, "emit the diff report as a single JSON document on stdout")
	return cmd
}

func runSubgraphDiff(cmd *cobra.Command, args []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return withCode(2, "subgraph diff needs exactly one bundle directory path")
	}
	bundleDir := args[0]

	flags := cmd.Flags()
	spaceFlag, _ := flags.GetString("space")
	graphPath, _ := flags.GetString("graph")
	outPath, _ := flags.GetString("out")
	semantic, _ := flags.GetBool("semantic")
	asJSON, _ := flags.GetBool("json")

	snap, err := loadRetroGraph(cmd, cfg, graphPath, spaceFlag)
	if err != nil {
		return err
	}
	localSkills, _ := skill.LoadCanonical(home, "global")

	var report subgraph.DiffReport
	if semantic {
		engineName := cfg.Routing.CollisionEngine
		gw, ok := cfg.Gateways[engineName]
		if !ok {
			return withCode(2, "routing.collision_engine names unknown gateway %q", engineName)
		}
		spaces, redactErr := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
		if redactErr != nil {
			return withCode(2, "redaction dictionary: %v", redactErr)
		}
		redactEngine := spaces.Global()
		if custom := spaces.For(snap.SpaceID); custom != nil {
			redactEngine = custom
		}
		tracker := llm.NewBudgetTracker(llm.Budget{
			MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
			MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
		})
		llmClient := llm.New(engineName, gw, cfg.Routing.PrivacySpaces)
		llmClient.SetBudgetTracker(tracker)
		report, err = subgraph.DiffWithStage(cmd.Context(), bundleDir, snap, localSkills, llmClient, subgraph.SemanticDiffOptions{
			PrivacySpaces:   cfg.Routing.PrivacySpaces,
			Remote:          remoteGateway(gw),
			RedactionEngine: redactEngine,
		})
	} else {
		report, err = subgraph.Diff(bundleDir, snap, localSkills)
	}
	if err != nil {
		if errors.Is(err, subgraph.ErrAllPeerSkillsQuarantined) || errors.Is(err, llm.ErrPrivacy) || errors.Is(err, llm.ErrBudget) {
			return withCode(2, "%v", err)
		}
		return withCode(2, "subgraph diff: %v", err)
	}

	md := subgraph.FormatDiffMarkdown(report)
	if strings.TrimSpace(outPath) != "" {
		if err := paths.WriteFile(outPath, []byte(md), 0o600); err != nil {
			return withCode(1, "write --out %s: %v", outPath, err)
		}
	}

	if asJSON {
		return writeJSON(cmd.OutOrStdout(), report)
	}
	fmt.Fprint(cmd.OutOrStdout(), md)
	return nil
}
