package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/golden"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/valueeval"
)

func newEvalCmd() *cobra.Command {
	var (
		only             []string
		repeat           int
		casesPath        string
		catalog          string
		bucket           string
		limit            int
		live             bool
		asJSON           bool
		bloat            bool
		value            bool
		fixedStage1      bool
		maxSkillTokens   int
		stage1PromptPath string
		stage2PromptPath string
	)
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Replay the golden set through this binary and score the five redlines",
		Long: "Replays the frozen 50-case golden set through the shipping pipeline.\n\n" +
			"Without --live each case's pre-baked stage replies answer, so the score\n" +
			"measures plumbing only — exactly what `phase0 --mode mock` measures. With\n" +
			"--live the configured gateways answer instead, which is how a model swap\n" +
			"gets measured. The set ships with the binary; --cases audits a newer one.\n\n" +
			"--bloat replays the three-case rule_bloat_prune set instead. It is a\n" +
			"separate set on purpose: the frozen fifty are phase0's exit evidence and\n" +
			"must stay byte-identical, while rule_bloat_prune is a v0.2 collision type\n" +
			"that needs evidence of its own. --live --bloat is therefore the second\n" +
			"half of the audit's \"50 cases + 3 bloat cases\" run.\n\n" +
			"--stage1-prompt/--stage2-prompt replace the embedded system prompts for a live\n" +
			"ablation arm. They are rejected in mock mode because mock replies never read\n" +
			"system prompts; the JSON report records each override's sha256 and byte count.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if value {
				if bloat || casesPath != "" {
					return withCode(2, "--value is mutually exclusive with --bloat and --cases")
				}
				var liveStage llm.Stage
				if live {
					_, stage2, err := liveStages(cmd)
					if err != nil {
						return withCode(2, "%v", err)
					}
					liveStage = stage2
				}
				rep, err := valueeval.Run(cmd.Context(), valueeval.Options{LiveStage: liveStage})
				if err != nil {
					return withCode(1, "%v", err)
				}
				if asJSON {
					if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "value-eval (%s): %d/%d passed\n", rep.Mode, rep.PassedCount, rep.Total)
					for _, c := range rep.Cases {
						mark := "PASS"
						if !c.Passed {
							mark = "FAIL"
						}
						fmt.Fprintf(cmd.OutOrStdout(), "  [%s] %s (%s): %s\n", mark, c.ID, c.Category, c.Detail)
					}
				}
				if !rep.Passed {
					return withCode(1, "value-eval failed (%d/%d passed)", rep.PassedCount, rep.Total)
				}
				return nil
			}
			if (stage1PromptPath != "" || stage2PromptPath != "") && !live {
				return withCode(2, "--stage1-prompt/--stage2-prompt only affect live model calls; mock replies ignore system prompts, so pass --live")
			}
			if fixedStage1 && !live {
				return withCode(2, "--fixed-stage1 keeps the case extraction reply fixed while a live stage answers; without --live both stages are already fixed")
			}
			if maxSkillTokens < 0 {
				return withCode(2, "--max-skill-tokens must be >= 0; zero uses the pipeline default")
			}
			stage1Override, stage1Provenance, err := promptOverride(stage1PromptPath, "stage1")
			if err != nil {
				return withCode(2, "%v", err)
			}
			stage2Override, stage2Provenance, err := promptOverride(stage2PromptPath, "stage2")
			if err != nil {
				return withCode(2, "%v", err)
			}
			if bloat && casesPath != "" {
				return withCode(2, "--bloat replays the embedded rule_bloat_prune set; --cases names a file, so pass only one")
			}
			cases, base, err := loadGolden(casesPath, catalog, bloat)
			if err != nil {
				return withCode(2, "%v", err)
			}
			if bucket != "" {
				filtered := cases[:0]
				for _, c := range cases {
					if c.Bucket == bucket {
						filtered = append(filtered, c)
					}
				}
				if len(filtered) == 0 {
					return withCode(2, "no case in bucket %q", bucket)
				}
				cases = filtered
			}
			if len(only) > 0 {
				wanted := map[string]bool{}
				for _, id := range only {
					wanted[strings.TrimSpace(id)] = true
				}
				filtered := make([]golden.Case, 0, len(wanted))
				for _, c := range cases {
					if wanted[c.CaseID] {
						filtered = append(filtered, c)
						delete(wanted, c.CaseID)
					}
				}
				if len(wanted) > 0 {
					missing := make([]string, 0, len(wanted))
					for id := range wanted {
						missing = append(missing, id)
					}
					sort.Strings(missing)
					return withCode(2, "unknown case id(s): %s", strings.Join(missing, ", "))
				}
				cases = filtered
			}
			if limit > 0 && limit < len(cases) {
				cases = cases[:limit]
			}

			options := golden.Options{Mode: "mock", UseMock: true}
			if live {
				stage1, stage2, err := liveStages(cmd)
				if err != nil {
					return withCode(2, "%v", err)
				}
				options = golden.Options{Mode: "live", Stage1: stage1, Stage2: stage2}
			}
			options.Repeat = repeat
			options.FixedStage1 = fixedStage1
			options.MaxSkillTokens = maxSkillTokens
			options.Stage1Prompt = stage1Override
			options.Stage2Prompt = stage2Override
			options.Progress = evalProgress(cmd, len(cases), asJSON)
			report, err := golden.Run(cases, base, options)
			if err != nil {
				return withCode(1, "%v", err)
			}
			provenance := map[string]golden.PromptProvenance{}
			if stage1Override != nil {
				provenance["stage1"] = stage1Provenance
			}
			if stage2Override != nil {
				provenance["stage2"] = stage2Provenance
			}
			if len(provenance) > 0 {
				report.PromptOverrides = provenance
			}
			if asJSON {
				raw, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), string(raw))
				return evalExit(report)
			}
			printEval(cmd, report)
			return evalExit(report)
		},
	}
	cmd.Flags().StringVar(&casesPath, "cases", "", "golden cases file (default: the frozen fifty embedded in this binary)")
	cmd.Flags().BoolVar(&bloat, "bloat", false, "replay the embedded rule_bloat_prune set instead of the frozen fifty (mutually exclusive with --cases)")
	cmd.Flags().BoolVar(&value, "value", false, "run the v0.6 value-quality benchmark suite (synthesis purity, zero-error retro, anti-fluff, subgraph diff)")
	cmd.Flags().StringVar(&catalog, "catalog", "", "skill catalog file (default: the set embedded in this binary)")
	cmd.Flags().StringVar(&bucket, "bucket", "", "only positive, negative or preservation")
	cmd.Flags().StringSliceVar(&only, "case", nil, "only these case ids (e.g. --case pos_01,pos_03)")
	cmd.Flags().IntVar(&limit, "limit", 0, "only the first N cases")
	cmd.Flags().IntVar(&repeat, "repeat", 1, "run each case N times and count it only when every run passes")
	cmd.Flags().BoolVar(&live, "live", false, "let the configured gateways answer instead of the case's mock replies")
	cmd.Flags().BoolVar(&fixedStage1, "fixed-stage1", false, "use each case's fixed extraction reply and keep later stages live (requires --live)")
	cmd.Flags().IntVar(&maxSkillTokens, "max-skill-tokens", 0, "override the per-skill token budget exercised by the eval gatekeeper (0 uses the pipeline default)")
	cmd.Flags().StringVar(&stage1PromptPath, "stage1-prompt", "", "override the embedded stage 1 prompt from a file (requires --live)")
	cmd.Flags().StringVar(&stage2PromptPath, "stage2-prompt", "", "override the embedded stage 2 prompt from a file (requires --live)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable report")
	return cmd
}

// promptOverride reads one ablation arm. The pointer is meaningful even for an
// empty file: an empty prompt is a valid arm, while a nil pointer means "use the
// embedded shipping prompt".
func promptOverride(path, stage string) (*string, golden.PromptProvenance, error) {
	if path == "" {
		return nil, golden.PromptProvenance{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, golden.PromptProvenance{}, fmt.Errorf("read %s prompt override: %w", stage, err)
	}
	text := string(raw)
	sum := sha256.Sum256(raw)
	return &text, golden.PromptProvenance{SHA256: fmt.Sprintf("%x", sum), Bytes: len(raw)}, nil
}

// evalExit mirrors phase0: an exit status that says whether the gate held, so a
// CI job can gate on `collider eval` without parsing.
func evalExit(report golden.Report) error {
	if !report.GatePassed {
		return withCode(1, "golden gate failed: %s", failing(report))
	}
	return nil
}

func failing(report golden.Report) string {
	var out []string
	for name, threshold := range report.Thresholds {
		if report.Metrics[name] < threshold {
			out = append(out, fmt.Sprintf("%s %.4f < %.2f", name, report.Metrics[name], threshold))
		}
	}
	return strings.Join(out, ", ")
}

func loadGolden(casesPath, catalogPath string, bloat bool) ([]golden.Case, map[string]golden.CatalogEntry, error) {
	cases, err := loadCases(casesPath, bloat)
	if err != nil {
		return nil, nil, err
	}
	base, err := loadCatalog(catalogPath)
	if err != nil {
		return nil, nil, err
	}
	return cases, base, nil
}

// loadCases picks the case set: the bloat set when asked, the file named by
// --cases, or the frozen fifty embedded in the binary.
func loadCases(casesPath string, bloat bool) ([]golden.Case, error) {
	if bloat {
		return golden.BloatCases()
	}
	var casesRaw []byte
	if casesPath == "" {
		embeddedCases, _, err := golden.EmbeddedSet()
		if err != nil {
			return nil, err
		}
		casesRaw = embeddedCases
	} else {
		var err error
		if casesRaw, err = os.ReadFile(casesPath); err != nil {
			return nil, fmt.Errorf("read cases: %w", err)
		}
	}
	return golden.ParseCases(casesRaw)
}

// loadCatalog reads the catalog named by --catalog, or the one embedded in the
// binary. The two case sets share one catalog, so --bloat keeps --catalog.
func loadCatalog(catalogPath string) (map[string]golden.CatalogEntry, error) {
	var catalogRaw []byte
	if catalogPath == "" {
		_, embeddedCatalog, err := golden.EmbeddedSet()
		if err != nil {
			return nil, err
		}
		catalogRaw = embeddedCatalog
	} else {
		var err error
		if catalogRaw, err = os.ReadFile(catalogPath); err != nil {
			return nil, fmt.Errorf("read catalog: %w", err)
		}
	}
	return golden.ParseCatalog(catalogRaw)
}

// liveStages wires the configured gateways, so `collider eval --live` measures the
// same path `collider collide` drives.
func liveStages(cmd *cobra.Command) (llm.Stage, llm.Stage, error) {
	cfg, _, err := loadConfig(cmd)
	if err != nil {
		return nil, nil, err
	}
	stage1, err := gatewayClient(cfg, cfg.Routing.TraceExtractor)
	if err != nil {
		return nil, nil, err
	}
	stage2, err := gatewayClient(cfg, cfg.Routing.CollisionEngine)
	if err != nil {
		return nil, nil, err
	}
	// A live eval is a real model run, not a free test harness: it must spend from
	// the same run-wide allowance `collider collide` gets. Without the shared
	// tracker the configured token budget silently did not apply here at all.
	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})
	stage1.SetBudgetTracker(tracker)
	stage2.SetBudgetTracker(tracker)
	return stage1, stage2, nil
}

func gatewayClient(cfg *config.Config, name string) (*llm.Client, error) {
	gateway, ok := cfg.Gateways[name]
	if !ok {
		return nil, fmt.Errorf("routing names gateway %q, which config.yaml does not define", name)
	}
	return llm.New(name, gateway, cfg.Routing.PrivacySpaces), nil
}

func printEval(cmd *cobra.Command, report golden.Report) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Memory Collider golden eval (%s)\n", report.Mode)
	fmt.Fprintf(out, "  Cases: %v\n", report.Counts)
	names := []string{
		"anti_fluff_silence_rate",
		"positive_recall_rate",
		"groundedness_rate",
		"patch_applicability_rate",
		"local_preservation_rate",
	}
	for _, name := range names {
		got := report.Metrics[name]
		status := "PASS"
		if got < report.Thresholds[name] {
			status = "FAIL"
		}
		fmt.Fprintf(out, "  [%s] %-26s: %6.2f%%  (target >= %.0f%%)\n", status, name, got*100, report.Thresholds[name]*100)
	}
	for _, result := range report.Results {
		if result.Passed {
			continue
		}
		fmt.Fprintf(out, "  %s (%s): %s\n", result.CaseID, result.Bucket, result.Note)
	}
	if report.GatePassed {
		fmt.Fprintln(out, "Phase 0 Exit Gate: PASSED")
		return
	}
	fmt.Fprintln(out, "Phase 0 Exit Gate: FAILED")
}

// evalProgress prints one line per case to stderr on a terminal. It is silent
// for --json and for redirected output, where interleaved progress would corrupt
// a machine-readable stream.
func evalProgress(cmd *cobra.Command, total int, asJSON bool) func(int, int, string) {
	if asJSON || !isTerminal(cmd) {
		return nil
	}
	errOut := cmd.ErrOrStderr()
	return func(done, cases int, caseID string) {
		fmt.Fprintf(errOut, "  [%d/%d] %s\n", done+1, cases, caseID)
	}
}
