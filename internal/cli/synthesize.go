package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/synthesize"
)

type synthesizeAdoptSummary struct {
	DryRun  bool            `json:"dry_run"`
	Stamp   string          `json:"stamp,omitempty"`
	Skills  []string        `json:"skills"`
	Targets []installedFile `json:"targets"`
}

type synthesizeJSONOutput struct {
	synthesize.Report
	Adopted *synthesizeAdoptSummary `json:"adopted,omitempty"`
}

func newSynthesizeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "synthesize",
		Short: "Distill cross-project engineering methodologies from a Nowledge Mem graph snapshot",
		Long: "Synthesize reads communities, crystals, and bridge nodes from Nowledge Mem\n" +
			"(or a pre-exported GraphSnapshot JSON file), extracts isomorphic engineering\n" +
			"principles repeated across at least two independent projects, enforces the\n" +
			"Portability & Scope Separation Gate, and optionally adopts reviewed global\n" +
			"candidates into canonical storage with transactional rollback.",
		RunE: runSynthesize,
	}
	cmd.Flags().String("space", "", "Nowledge Mem space ID to read the graph snapshot from")
	cmd.Flags().String("input", "", "JSON file containing a pre-exported graph snapshot")
	cmd.Flags().Int("min-projects", 2, "minimum distinct projects or communities required for a global skill")
	cmd.Flags().Int("communities", 20, "maximum number of communities to read from Mem")
	cmd.Flags().Int("crystals", 20, "maximum number of crystals to read from Mem")
	cmd.Flags().Int("bridges", 10, "maximum number of bridge nodes to read from Mem")
	cmd.Flags().String("out", "", "write the Markdown synthesis report to this file")
	cmd.Flags().Bool("adopt", false, "adopt reviewed global candidates into canonical storage and compile targets")
	cmd.Flags().String("select", "", "comma-separated candidate slugs to adopt")
	cmd.Flags().Bool("force", false, "overwrite existing canonical skills when adopting")
	cmd.Flags().Bool("yes", false, "skip interactive confirmation when adopting")
	cmd.Flags().Bool("dry-run", false, "preview canonical writes and target compilation without writing")
	cmd.Flags().Bool("json", false, "emit the synthesis report as a single JSON document on stdout")
	return cmd
}

func runSynthesize(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}

	flags := cmd.Flags()
	spaceFlag, _ := flags.GetString("space")
	inputPath, _ := flags.GetString("input")
	minProjects, _ := flags.GetInt("min-projects")
	communityLimit, _ := flags.GetInt("communities")
	crystalLimit, _ := flags.GetInt("crystals")
	bridgeLimit, _ := flags.GetInt("bridges")
	outPath, _ := flags.GetString("out")
	doAdopt, _ := flags.GetBool("adopt")
	selectRaw, _ := flags.GetString("select")
	force, _ := flags.GetBool("force")
	yes, _ := flags.GetBool("yes")
	dryRun, _ := flags.GetBool("dry-run")
	asJSON, _ := flags.GetBool("json")

	if minProjects < 2 {
		return withCode(2, "--min-projects must be at least 2 for cross-project global synthesis")
	}

	engineName := cfg.Routing.CollisionEngine
	gw, ok := cfg.Gateways[engineName]
	if !ok {
		return withCode(2, "routing.collision_engine names unknown gateway %q", engineName)
	}
	isRemote := remoteGateway(gw)

	// Load graph snapshot either from --input or live Nowledge Mem MCP.
	var snap mem.GraphSnapshot
	if strings.TrimSpace(inputPath) != "" {
		raw, readErr := os.ReadFile(inputPath)
		if readErr != nil {
			return withCode(2, "read --input %s: %v", inputPath, readErr)
		}
		if unmarshalErr := json.Unmarshal(raw, &snap); unmarshalErr != nil {
			return withCode(2, "parse --input %s: %v", inputPath, unmarshalErr)
		}
		if strings.TrimSpace(spaceFlag) != "" {
			snap.SpaceID = strings.TrimSpace(spaceFlag)
		}
	} else {
		source := cfg.LocalSources.NowledgeMem
		if !source.Enabled {
			return withCode(2, "local_sources.nowledge_mem is disabled; enable it or pass --input")
		}
		if strings.TrimSpace(source.MCPURL) == "" {
			return withCode(2, "local_sources.nowledge_mem.mcp_url is empty; configure it or pass --input")
		}
		spaceID := strings.TrimSpace(spaceFlag)
		if spaceID == "" && len(source.Spaces) > 0 {
			spaceID = source.Spaces[0]
		}
		client := mem.New(source.MCPURL, source.AppName, spaceID, 30)
		snap = mem.ReadGraphSnapshot(cmd.Context(), client, mem.GraphSnapshotOptions{
			SpaceID:        spaceID,
			CommunityLimit: communityLimit,
			CrystalLimit:   crystalLimit,
			BridgeLimit:    bridgeLimit,
		})
		for _, w := range snap.Warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: %s\n", w)
		}
	}

	spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return withCode(2, "redaction dictionary: %v", err)
	}
	redactEngine := spaces.Global()
	if custom := spaces.For(snap.SpaceID); custom != nil {
		redactEngine = custom
	}

	knownProjects := collectKnownProjects(home, cfg)
	existingSkills := collectExistingSkillNames(home, cfg)

	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})
	llmClient := llm.New(engineName, gw, cfg.Routing.PrivacySpaces)
	llmClient.SetBudgetTracker(tracker)

	report, err := synthesize.Run(cmd.Context(), llmClient, snap, synthesize.Options{
		MinProjects:     minProjects,
		KnownProjects:   knownProjects,
		PrivacySpaces:   cfg.Routing.PrivacySpaces,
		Remote:          isRemote,
		RedactionEngine: redactEngine,
		ExistingSkills:  existingSkills,
	})
	if err != nil {
		if errors.Is(err, llm.ErrPrivacy) || errors.Is(err, llm.ErrBudget) {
			return withCode(2, "%v", err)
		}
		return withCode(1, "synthesize: %v", err)
	}

	mdReport := synthesize.FormatMarkdown(report)
	if strings.TrimSpace(outPath) != "" && !dryRun {
		if err := paths.WriteFile(outPath, []byte(mdReport), 0o600); err != nil {
			return withCode(1, "write --out %s: %v", outPath, err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "  report written to %s\n", outPath)
	}

	var adoptSummary *synthesizeAdoptSummary
	blockedTargets := 0
	if doAdopt {
		selected, selErr := selectSynthesizedCandidates(report.GlobalCandidates, selectRaw)
		if selErr != nil {
			return withCode(2, "%v", selErr)
		}
		if len(selected) > 0 {
			approved, confirmErr := confirmSynthesizeAdopt(cmd, selected, dryRun, yes)
			if confirmErr != nil {
				return confirmErr
			}
			if approved {
				summary, blocked, adoptErr := adoptSynthesizedSkills(home, cfg, selected, force, dryRun)
				if adoptErr != nil {
					return adoptErr
				}
				adoptSummary = summary
				blockedTargets = blocked
			}
		} else {
			adoptSummary = &synthesizeAdoptSummary{DryRun: dryRun, Skills: []string{}, Targets: []installedFile{}}
		}
	}

	if asJSON {
		out := synthesizeJSONOutput{
			Report:  report,
			Adopted: adoptSummary,
		}
		if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
			return err
		}
		if blockedTargets > 0 {
			return withCode(2, "%d target(s) refused; those targets were left exactly as they were", blockedTargets)
		}
		return nil
	}

	fmt.Fprint(cmd.OutOrStdout(), mdReport)
	if adoptSummary != nil {
		if adoptSummary.DryRun {
			fmt.Fprintf(cmd.OutOrStdout(), "dry run: previewed %d synthesized skill(s) (nothing written)\n", len(adoptSummary.Skills))
		} else if len(adoptSummary.Skills) > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "adopted %d synthesized skill(s) (stamp %s): %s\n",
				len(adoptSummary.Skills), adoptSummary.Stamp, strings.Join(adoptSummary.Skills, ", "))
		}
		printInstalled(cmd.OutOrStdout(), adoptSummary.Targets)
	}
	if blockedTargets > 0 {
		return withCode(2, "%d target(s) refused; those targets were left exactly as they were", blockedTargets)
	}
	return nil
}

func collectKnownProjects(home string, cfg *config.Config) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		n := strings.TrimSpace(name)
		if len(n) < 3 || n == projects.Unattributed {
			return
		}
		key := strings.ToLower(n)
		if !seen[key] {
			seen[key] = true
			out = append(out, n)
		}
	}
	if reg, err := projects.Load(home); err == nil {
		for _, entry := range reg.Entries() {
			add(entry.Project)
			add(filepath.Base(entry.Project))
		}
	}
	for _, p := range cfg.Scopes.Projects {
		add(p.ID)
		if p.Root != "" {
			add(filepath.Base(config.ExpandPath(p.Root)))
		}
	}
	return out
}

func collectExistingSkillNames(home string, _ *config.Config) []string {
	catalog, err := skill.LoadCanonical(home, "global")
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(catalog))
	for _, sk := range catalog {
		if sk.Name != "" {
			names = append(names, sk.Name)
		}
	}
	return names
}

func selectSynthesizedCandidates(candidates []synthesize.Candidate, selectRaw string) ([]synthesize.Candidate, error) {
	if strings.TrimSpace(selectRaw) == "" {
		return candidates, nil
	}
	bySlug := make(map[string]synthesize.Candidate, len(candidates))
	for _, c := range candidates {
		bySlug[c.Slug] = c
	}
	var out []synthesize.Candidate
	seen := map[string]bool{}
	for _, part := range strings.Split(selectRaw, ",") {
		slug := strings.TrimSpace(part)
		if slug == "" {
			continue
		}
		cand, ok := bySlug[slug]
		if !ok {
			return nil, fmt.Errorf("--select names unknown global candidate %q", slug)
		}
		if !seen[slug] {
			seen[slug] = true
			out = append(out, cand)
		}
	}
	return out, nil
}

func confirmSynthesizeAdopt(cmd *cobra.Command, selected []synthesize.Candidate, dryRun, yes bool) (bool, error) {
	if dryRun || yes {
		return true, nil
	}
	if !isTerminal(cmd) {
		return false, withCode(2, "refusing to adopt synthesized skills without human review: pass --yes after reviewing or --dry-run to preview")
	}
	names := make([]string, 0, len(selected))
	for _, c := range selected {
		names = append(names, c.Slug)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Adopt %d global skill(s) (%s) into canonical storage? [y/N]: ", len(selected), strings.Join(names, ", "))
	reader := bufio.NewReader(cmd.InOrStdin())
	line, _ := reader.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func adoptSynthesizedSkills(home string, cfg *config.Config, selected []synthesize.Candidate, force, dryRun bool) (*synthesizeAdoptSummary, int, error) {
	release, err := lockRun(home, dryRun)
	if err != nil {
		return nil, 0, withCode(1, "%v", err)
	}
	defer release()

	tx := newTransaction(home, dryRun)
	entries := make([]skill.Skill, 0, len(selected))
	adoptedNames := make([]string, 0, len(selected))

	for _, cand := range selected {
		md := synthesize.RenderSkillMarkdown(cand)
		meta, body, err := skill.Parse(md)
		if err != nil {
			return nil, 0, withCode(2, "synthesized skill %s: %v", cand.Slug, err)
		}
		scope := config.NormalizeScope(cand.Scope)
		dest := filepath.Join(skill.CanonicalDir(home, scope), slug(cand.Slug), "SKILL.md")
		if existing, err := os.ReadFile(dest); err == nil && string(existing) != md && !force {
			return nil, 0, withCode(2, "%s already holds a different copy; merge by hand or pass --force", dest)
		}
		entry := skill.Skill{
			Name:        meta.Name,
			Scope:       scope,
			Description: meta.Description,
			Tags:        meta.Tags,
			LocalPath:   dest,
			Local:       md,
			Body:        body,
			HasLocal:    true,
		}.WithFrontmatter(meta)
		if err := compile.ValidateFrontmatter(entry); err != nil {
			return nil, 0, withCode(2, "synthesized skill %s: %v", cand.Slug, err)
		}
		if _, err := tx.stage(txnFile{
			Skill:  entry.Name,
			Target: "canonical",
			Scope:  scope,
			Path:   dest,
			Mode:   0o600,
		}, []byte(md)); err != nil {
			return nil, 0, withCode(2, "%v", err)
		}
		entries = append(entries, entry)
		adoptedNames = append(adoptedNames, entry.Name)
	}

	installed, err := installSkills(cfg, entries, tx)
	if err != nil {
		return nil, 0, withCode(1, "%v", err)
	}
	if err := tx.commit(); err != nil {
		return nil, 0, withCode(1, "record the run: %v", err)
	}

	return &synthesizeAdoptSummary{
		DryRun:  dryRun,
		Stamp:   tx.stamp,
		Skills:  jsonRows(adoptedNames),
		Targets: jsonRows(installed),
	}, countRefusedTargets(installed), nil
}
