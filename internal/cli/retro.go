package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/retro"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

func newRetroCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "retro",
		Short: "Run external pack triage (--upstream/--benchmark), Zero-Mem single-step retro, or full cognitive diff (--full)",
		Long: "Run four-bucket external pack triage and cognitive diff directly with\n" +
			"--upstream <pack> or --benchmark <path> (or pass --full for multi-section\n" +
			"reports across all cached packs, --graph, --sessions, --emit-report, --out).\n\n" +
			"Without --upstream, --benchmark, or --full, retro runs in Zero-Mem\n" +
			"single-step mode (no config.yaml or Nowledge Mem required, 0 persistent\n" +
			"writes): pass --input <file>, --stdin, or --current-project --source opencode\n" +
			"for a zero-network preview, and add --gateway <local-loopback-name> to emit\n" +
			"at most one verbatim-verified card.",
		RunE: runRetro,
	}
	cmd.Flags().Bool("full", false, "run the full v0.6 multi-section cognitive diff report across all cached packs")
	cmd.Flags().Bool("current-project", false, "read local sessions matching the current working directory (requires --source opencode)")
	cmd.Flags().String("space", "", "Nowledge Mem space ID to read graph context from (requires --full, --upstream, or --benchmark)")
	cmd.Flags().String("source", "", "limit trace sources (single-step: opencode with --current-project; pack/full: mem, claude-code, opencode, cursor, devin, omp)")
	cmd.Flags().Int("days", 7, "number of days of recent local sessions to include")
	cmd.Flags().String("upstream", "", "subscribed upstream pack name to triage into progressive-adoption buckets")
	cmd.Flags().String("benchmark", "", "external benchmark Markdown file or directory path to collide against")
	cmd.Flags().String("graph", "", "JSON file containing a pre-exported graph snapshot (requires --full, --upstream, or --benchmark)")
	cmd.Flags().String("sessions", "", "JSON file containing pre-exported session summaries (requires --full, --upstream, or --benchmark)")
	cmd.Flags().String("out", "", "write the Markdown Cognitive Diff report to this file (requires --full, --upstream, or --benchmark)")
	cmd.Flags().String("emit-report", "", "write three-way upstream upgrade proposals as a collider apply JSON report (requires --full, --upstream, or --benchmark)")
	cmd.Flags().String("input", "", "explicit UTF-8 text or retro-input/v1 JSON file for zero-Mem single-step retro")
	cmd.Flags().Bool("stdin", false, "read explicit UTF-8 text or retro-input/v1 JSON from stdin for zero-Mem single-step retro")
	cmd.Flags().String("gateway", "", "explicit local loopback gateway name for single-step retro (omit for zero-network preview)")
	cmd.Flags().Bool("json", false, "emit the retro report as a single JSON document on stdout")
	return cmd
}

func runRetro(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	fullMode, _ := flags.GetBool("full")
	upstreamMode := flags.Changed("upstream") || flags.Changed("benchmark")
	if !fullMode && !upstreamMode {
		return runNarrowRetro(cmd)
	}

	// Reject narrow-only flags BEFORE any config or I/O.
	for _, narrowOnly := range []string{"input", "stdin", "current-project"} {
		if flags.Changed(narrowOnly) {
			if fullMode {
				return withCode(2, "--%s cannot be combined with --full", narrowOnly)
			}
			return withCode(2, "--%s cannot be combined with --upstream or --benchmark", narrowOnly)
		}
	}
	if flags.Changed("upstream") {
		upstreamName, _ := flags.GetString("upstream")
		if strings.TrimSpace(upstreamName) == "" {
			return withCode(2, "--upstream must not be empty")
		}
	}
	if flags.Changed("benchmark") {
		benchmarkPath, _ := flags.GetString("benchmark")
		if strings.TrimSpace(benchmarkPath) == "" {
			return withCode(2, "--benchmark must not be empty")
		}
	}

	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}

	spaceFlag, _ := flags.GetString("space")
	sourceFlag, _ := flags.GetString("source")
	days, _ := flags.GetInt("days")
	upstreamName, _ := flags.GetString("upstream")
	benchmarkPath, _ := flags.GetString("benchmark")
	graphPath, _ := flags.GetString("graph")
	sessionsPath, _ := flags.GetString("sessions")
	outPath, _ := flags.GetString("out")
	emitReportPath, _ := flags.GetString("emit-report")
	gatewayFlag, _ := flags.GetString("gateway")
	asJSON, _ := flags.GetBool("json")

	engineName := cfg.Routing.CollisionEngine
	if strings.TrimSpace(gatewayFlag) != "" {
		engineName = strings.TrimSpace(gatewayFlag)
	}
	gw, ok := cfg.Gateways[engineName]
	if !ok {
		return withCode(2, "routing.collision_engine names unknown gateway %q", engineName)
	}
	isRemote := remoteGateway(gw)

	// 1. Load GraphSnapshot (from --graph or live Mem when enabled).
	snap, err := loadRetroGraph(cmd, cfg, graphPath, spaceFlag)
	if err != nil {
		return err
	}

	// 2. Load recent sessions across all enabled trace adapters (explicitly including smooth, zero-error sessions).
	sessions, err := loadRetroSessions(cmd, cfg, home, sessionsPath, sourceFlag, spaceFlag, days, isRemote, gw)
	if err != nil {
		return err
	}

	// 3. Load external benchmarks (from --benchmark and/or cache/bases).
	benchmarks, err := loadRetroBenchmarks(home, cfg, upstreamName, benchmarkPath)
	if err != nil {
		return err
	}

	// 4. Load canonical skills, tracked three-way skills, recurring audit violations, and unobserved rules.
	canonicalSkills := loadRetroCanonicalSkills(home)
	trackedSkills := loadRetroTrackedSkills(home)
	violations, unobserved := loadRetroAuditSignals(home, canonicalSkills)

	// 5. Load redaction engine.
	spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return withCode(2, "redaction dictionary: %v", err)
	}
	redactEngine := spaces.Global()
	if custom := spaces.For(snap.SpaceID); custom != nil {
		redactEngine = custom
	}

	// 6. Configure LLM client with run budget tracker.
	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})
	llmClient := llm.New(engineName, gw, cfg.Routing.PrivacySpaces)
	llmClient.SetBudgetTracker(tracker)

	mode := "retro"
	if strings.TrimSpace(upstreamName) != "" {
		mode = "triage"
	}

	report, err := retro.Run(cmd.Context(), llmClient, retro.Input{
		Mode:            mode,
		UpstreamName:    strings.TrimSpace(upstreamName),
		Graph:           snap,
		Sessions:        sessions,
		Benchmarks:      benchmarks,
		CanonicalSkills: canonicalSkills,
		TrackedSkills:   trackedSkills,
		Violations:      violations,
		UnobservedRules: unobserved,
	}, retro.Options{
		PrivacySpaces:   cfg.Routing.PrivacySpaces,
		Remote:          isRemote,
		RedactionEngine: redactEngine,
	})
	if err != nil {
		if errors.Is(err, llm.ErrPrivacy) || errors.Is(err, llm.ErrBudget) || errors.Is(err, retro.ErrAllBenchmarksQuarantined) {
			return withCode(2, "%v", err)
		}
		return withCode(1, "retro: %v", err)
	}

	mdReport := retro.FormatMarkdown(report)
	if strings.TrimSpace(outPath) != "" {
		if err := paths.WriteFile(outPath, []byte(mdReport), 0o600); err != nil {
			return withCode(1, "write --out %s: %v", outPath, err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "  report written to %s\n", outPath)
	}
	if strings.TrimSpace(emitReportPath) != "" {
		applyReport := collide.Report{
			GeneratedAt: report.GeneratedAt,
			Accepted:    report.UpgradeProposals,
		}
		rawReport, marshalErr := json.MarshalIndent(applyReport, "", "  ")
		if marshalErr != nil {
			return withCode(1, "marshal --emit-report: %v", marshalErr)
		}
		if err := paths.WriteFile(emitReportPath, rawReport, 0o600); err != nil {
			return withCode(1, "write --emit-report %s: %v", emitReportPath, err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "  apply report written to %s (%d upgrade proposal(s))\n", emitReportPath, len(report.UpgradeProposals))
	}

	if asJSON {
		return writeJSON(cmd.OutOrStdout(), report)
	}
	fmt.Fprint(cmd.OutOrStdout(), mdReport)
	return nil
}

func loadRetroGraph(cmd *cobra.Command, cfg *config.Config, graphPath, spaceFlag string) (mem.GraphSnapshot, error) {
	if strings.TrimSpace(graphPath) != "" {
		raw, err := os.ReadFile(graphPath)
		if err != nil {
			return mem.GraphSnapshot{}, withCode(2, "read --graph %s: %v", graphPath, err)
		}
		var snap mem.GraphSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return mem.GraphSnapshot{}, withCode(2, "parse --graph %s: %v", graphPath, err)
		}
		if strings.TrimSpace(spaceFlag) != "" {
			snap.SpaceID = strings.TrimSpace(spaceFlag)
		}
		return snap, nil
	}

	source := cfg.LocalSources.NowledgeMem
	if !source.Enabled || strings.TrimSpace(source.MCPURL) == "" {
		return mem.GraphSnapshot{SpaceID: strings.TrimSpace(spaceFlag)}, nil
	}
	spaceID := strings.TrimSpace(spaceFlag)
	if spaceID == "" && len(source.Spaces) > 0 {
		spaceID = source.Spaces[0]
	}
	client := mem.New(source.MCPURL, source.AppName, spaceID, 30)
	snap := mem.ReadGraphSnapshot(cmd.Context(), client, mem.GraphSnapshotOptions{
		SpaceID:        spaceID,
		CommunityLimit: 20,
		CrystalLimit:   20,
		BridgeLimit:    10,
	})
	for _, w := range snap.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: %s\n", w)
	}
	return snap, nil
}

func loadRetroSessions(cmd *cobra.Command, cfg *config.Config, home, sessionsPath, sourceFlag, spaceFlag string, days int, isRemote bool, gw config.Gateway) ([]retro.SessionSummary, error) {
	if strings.TrimSpace(sessionsPath) != "" {
		raw, err := os.ReadFile(sessionsPath)
		if err != nil {
			return nil, withCode(2, "read --sessions %s: %v", sessionsPath, err)
		}
		var out []retro.SessionSummary
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, withCode(2, "parse --sessions %s: %v", sessionsPath, err)
		}
		return out, nil
	}

	// Read recent sessions across all 6 configured trace adapters (Nowledge Mem,
	// Claude Code, OpenCode, Cursor, Devin, OMP), explicitly including smooth,
	// zero-error sessions.
	if days <= 0 {
		days = 7
	}
	const maxSessions = 20
	threads, err := readTraces(cmd.Context(), cmd, cfg, traceRead{
		Source: sourceFlag,
		Space:  spaceFlag,
		Days:   days,
		Limit:  maxSessions,
		Window: 40,
	})
	if err != nil {
		return nil, err
	}
	if len(threads) == 0 {
		return nil, nil
	}
	threads, _ = trace.Dedupe(threads)

	// Enforce project privacy registry before summarizing threads for remote runs.
	locked, err := settleProjects(cmd, home, threads, gw)
	if err != nil {
		return nil, err
	}
	if isRemote {
		threads, _ = filterWithheldThreads(cmd, threads, locked)
	}
	if len(threads) > maxSessions {
		threads = threads[len(threads)-maxSessions:]
	}
	summaries := make([]retro.SessionSummary, 0, len(threads))
	for _, th := range threads {
		summaries = append(summaries, summarizeThreadForRetro(th))
	}
	return summaries, nil
}

func summarizeThreadForRetro(th trace.Thread) retro.SessionSummary {
	errCount := 0
	var firstUser, lastAssistant string
	for _, m := range th.Messages {
		if m.IsError {
			errCount++
		}
		if m.Role == "user" && firstUser == "" {
			firstUser = trimExcerpt(m.Content, 240)
		}
		if m.Role == "assistant" {
			lastAssistant = trimExcerpt(m.Content, 240)
		}
	}
	outcome := "smooth"
	if errCount > 0 {
		outcome = "friction"
	}
	summary := firstUser
	if summary == "" {
		summary = th.Title
	}
	if lastAssistant != "" && lastAssistant != summary {
		summary = summary + " -> " + lastAssistant
	}
	reworkSpans := extractReworkSpans(th.Messages)
	if outcome == "smooth" && len(reworkSpans) > 0 {
		outcome = "mixed"
	}
	return retro.SessionSummary{
		ThreadID:     th.ID,
		Project:      th.ProjectHint,
		SpaceID:      th.SpaceID,
		Outcome:      outcome,
		Summary:      trimExcerpt(summary, 420),
		Excerpt:      firstUser,
		ReworkSpans:  reworkSpans,
		MessageCount: len(th.Messages),
		ErrorCount:   errCount,
	}
}

func trimExcerpt(s string, max int) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(clean)
	if len(runes) <= max {
		return clean
	}
	return string(runes[:max]) + "..."
}

func loadRetroBenchmarks(home string, cfg *config.Config, upstreamName, benchmarkPath string) ([]retro.Benchmark, error) {
	guards := map[string]config.UpstreamGuard{}
	for _, up := range cfg.Upstreams {
		guards[strings.ToLower(up.Name)] = up.Security
	}

	var out []retro.Benchmark
	if strings.TrimSpace(benchmarkPath) != "" {
		items, err := readBenchmarksFromPath(benchmarkPath)
		if err != nil {
			return nil, withCode(2, "read --benchmark %s: %v", benchmarkPath, err)
		}
		out = append(out, items...)
	}

	bases, err := skill.LoadBases(home)
	if err != nil {
		return nil, withCode(1, "load cached upstream benchmarks: %v", err)
	}
	filter := strings.ToLower(strings.TrimSpace(upstreamName))
	for _, sk := range bases {
		if filter != "" && strings.ToLower(sk.Upstream) != filter {
			continue
		}
		body := sk.UpstreamBody
		if body == "" {
			body = sk.Base
		}
		out = append(out, retro.Benchmark{
			Upstream: sk.Upstream,
			Name:     sk.Name,
			Path:     sk.BasePath,
			Body:     body,
			Guard:    guards[strings.ToLower(sk.Upstream)],
		})
	}
	if filter != "" && len(out) == 0 {
		onDisk, _ := filepath.Glob(filepath.Join(home, "cache", "bases", upstreamName, "*", "SKILL.md"))
		if len(onDisk) > 0 {
			return nil, withCode(2, "upstream %q has %d cached SKILL.md file(s) on disk, but none parsed cleanly (run `collider doctor` to inspect frontmatter errors)", upstreamName, len(onDisk))
		}
		return nil, withCode(2, "no cached benchmark skills found for upstream %q (run `collider sync` first)", upstreamName)
	}
	return out, nil
}

func readBenchmarksFromPath(path string) ([]retro.Benchmark, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if meta, _, parseErr := skill.Parse(string(raw)); parseErr == nil && meta.Name != "" {
			name = meta.Name
		}
		return []retro.Benchmark{{
			Upstream: "local-benchmark",
			Name:     name,
			Path:     path,
			Body:     string(raw),
		}}, nil
	}

	var out []retro.Benchmark
	err = filepath.WalkDir(path, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		name := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		if strings.EqualFold(d.Name(), "SKILL.md") {
			name = filepath.Base(filepath.Dir(p))
		}
		if meta, _, parseErr := skill.Parse(string(raw)); parseErr == nil && meta.Name != "" {
			name = meta.Name
		}
		out = append(out, retro.Benchmark{
			Upstream: filepath.Base(path),
			Name:     name,
			Path:     p,
			Body:     string(raw),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func loadRetroCanonicalSkills(home string) []retro.CanonicalSkill {
	skills, err := skill.LoadCanonical(home, "global")
	if err != nil {
		return nil
	}
	out := make([]retro.CanonicalSkill, 0, len(skills))
	for _, sk := range skills {
		out = append(out, retro.CanonicalSkill{
			Name:                   sk.Name,
			Scope:                  sk.Scope,
			Description:            sk.Description,
			DisableModelInvocation: sk.DisableModelInvocation,
		})
	}
	return out
}

func loadRetroTrackedSkills(home string) []retro.TrackedSkill {
	bases, err := skill.LoadBases(home)
	if err != nil || len(bases) == 0 {
		return nil
	}
	catalog, err := skill.AttachLocal(home, bases)
	if err != nil {
		return nil
	}
	var out []retro.TrackedSkill
	for _, sk := range catalog {
		if !sk.HasLocal || sk.Base == "" || sk.UpstreamBody == "" || sk.Base == sk.UpstreamBody {
			continue
		}
		out = append(out, retro.TrackedSkill{
			Name:         sk.Name,
			Scope:        sk.Scope,
			Upstream:     sk.Upstream,
			LocalPath:    sk.LocalPath,
			Base:         sk.Base,
			UpstreamBody: sk.UpstreamBody,
			Local:        sk.Local,
		})
	}
	return out
}

func loadRetroAuditSignals(home string, canonical []retro.CanonicalSkill) ([]retro.ViolationSummary, []retro.UnobservedRule) {
	manual := map[string]bool{}
	for _, sk := range canonical {
		if sk.DisableModelInvocation {
			manual[strings.ToLower(sk.Name)] = true
		}
	}

	ledgerRows, _ := audit.LoadLedger(home)
	rawViolations, _ := audit.LoadViolations(home)
	resolved := audit.ResolveViolationRuleTexts(rawViolations, ledgerRows)

	counts := map[string]retro.ViolationSummary{}
	for _, v := range resolved {
		key := strings.ToLower(v.Skill) + "\x00" + audit.NormalizeRuleText(v.RuleText)
		entry := counts[key]
		entry.SkillName = v.Skill
		entry.RuleText = v.RuleText
		entry.Count++
		counts[key] = entry
	}
	var violations []retro.ViolationSummary
	for _, v := range counts {
		if v.Count >= 2 {
			violations = append(violations, v)
		}
	}
	sort.Slice(violations, func(i, j int) bool { return violations[i].Count > violations[j].Count })

	noiseMap := audit.UnobservedNoise(ledgerRows, 3, 7)
	var unobserved []retro.UnobservedRule
	for skillName, rules := range noiseMap {
		if manual[strings.ToLower(skillName)] {
			continue
		}
		for _, r := range rules {
			unobserved = append(unobserved, retro.UnobservedRule{
				SkillName:              skillName,
				RuleText:               r.RuleText,
				Runs:                   r.Runs,
				DisableModelInvocation: false,
			})
		}
	}
	return violations, unobserved
}
