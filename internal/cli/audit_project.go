package cli

// E4a 项目规则审计 (设计规格 §13): the skills audit measures catalog skills, but
// most rules memory-collider actually produces live in project AGENTS.md marker
// blocks — and those were never audited at all. Project mode closes that hole:
// a project's own rules are judged only by that project's own threads, which
// is a stricter routing than the skill audit's lexical prescreen, so the
// prescreen gate is skipped entirely (see the call site for the reasoning).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

type projectAuditOptions struct {
	Path        string
	All         bool
	Days        int
	Source      string
	Space       string
	Limit       int
	TraceWindow int
	AsJSON      bool
}

// projectAuditTarget is one project whose marker-block rules are about to be
// audited: the resolved root threads are routed by, the ledger identity the
// verdicts are recorded under, and the extracted rules themselves.
type projectAuditTarget struct {
	root  string
	key   string
	rules []audit.Rule
}

// projectLedgerKey is the ledger identity of a project's rules. 设计规格 §13.5
// asks for a form the existing consumers survive; `project:<id>` (configured)
// or `project:<abs path>` (unconfigured) qualifies because of two structural
// facts verified before choosing it:
//
//   - Skill names cannot contain a colon (the Agent Skills name rule is
//     [a-z0-9-] with no leading or trailing hyphen), so a project key can never collide with — or
//     be lowercased into — a catalog skill. UnobservedNoise groups by the
//     skill string and NoiseByLowerSkill rekeys it for stage2's per-skill
//     lookups, neither of which ever names a project: project rules are an
//     independent track and never feed skill prune evidence.
//   - patrol's auditRotation builds its candidates from the skill catalog
//     only, so project rules never enter the skill rotation either — exactly
//     what the spec demands, because rotation scheduling for projects is the
//     (deliberately deferred) patrol integration, not a side effect of the
//     key shape.
func projectLedgerKey(cfg *config.Config, root string) string {
	for _, project := range cfg.Scopes.Projects {
		candidate := filepath.Clean(config.ExpandPath(project.Root))
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
			candidate = resolved
		}
		if candidate == root {
			return config.ScopeForProject(project.ID)
		}
	}
	return "project:" + root
}

// resolveProjectRoot normalises a user-supplied or historically recovered
// project path the same way newProjectFilter does, so the audit routes threads
// by exactly the root the filter will match.
func resolveProjectRoot(raw string) (string, error) {
	root := config.ExpandPath(strings.TrimSpace(raw))
	absolute, err := filepath.Abs(root)
	if err == nil {
		root = absolute
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return filepath.Clean(root), nil
}

// projectRulesTarget reads one project's rules file and extracts the auditable
// bullets from the memory-collider marker block. Only the owned block is audited:
// the prose outside the markers is the user's own hand-written rules, and collider
// does not sit in judgement over rules it does not manage (设计规格 §13.3).
// The discovery order (AGENTS.md before CLAUDE.md) is apply's own resolution
// order, reused via collide.RulesFileOfRoot, because auditing a file proposals
// never land in would measure rules nobody executes.
func projectRulesTarget(cfg *config.Config, root string) (projectAuditTarget, string) {
	content, ok := collide.RulesFileOfRoot(root)
	if !ok {
		return projectAuditTarget{}, "no AGENTS.md or CLAUDE.md"
	}
	block := collide.MarkerBlockRules(content)
	if strings.TrimSpace(block) == "" {
		return projectAuditTarget{}, "no memory-collider rules block"
	}
	key := projectLedgerKey(cfg, root)
	rules := audit.ExtractRules(key, block)
	for i := range rules {
		rules[i].Source = rulesFilePathOfRoot(root)
	}
	if len(rules) == 0 {
		return projectAuditTarget{}, "the marker block carries no bullet rules"
	}
	return projectAuditTarget{root: root, key: key, rules: rules}, ""
}

// rulesFilePathOfRoot resolves which file the project audit extracted from,
// in the same discovery order as collide.RulesFileOfRoot.
func rulesFilePathOfRoot(root string) string {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		path := filepath.Join(root, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// collectProjectTargets resolves the audit's project set. An explicit
// --project is a hard contract — a project without auditable rules is an
// error, because the user asked about that project by name and silence would
// read as "the rules are fine". The --projects rotation is the opposite
// contract: it exists to find the projects that carry rules, so rule-less
// projects are skipped with a note rather than failing the sweep.
func collectProjectTargets(cmd *cobra.Command, cfg *config.Config, home string, opts projectAuditOptions) ([]projectAuditTarget, error) {
	if !opts.All {
		root, err := resolveProjectRoot(opts.Path)
		if err != nil {
			return nil, withCode(2, "project path: %v", err)
		}
		target, problem := projectRulesTarget(cfg, root)
		if problem != "" {
			return nil, withCode(2, "%s: %s — project mode audits the memory-collider marker block of a project's rules file", root, problem)
		}
		return []projectAuditTarget{target}, nil
	}

	var roots []string
	seen := map[string]bool{}
	for _, project := range cfg.Scopes.Projects {
		root, err := resolveProjectRoot(project.Root)
		if err != nil || seen[root] {
			continue
		}
		seen[root] = true
		roots = append(roots, root)
	}
	// 设计规格 §13.2: the project set is the union of the configured registry
	// and every project a rule was ever applied into — the same two sources
	// the cross-project summary uses, because a project need not be configured
	// for its rules to exist and need auditing.
	for _, historical := range historicalRuleRoots(home, cfg.GlobalRulesPath()) {
		root, err := resolveProjectRoot(historical)
		if err != nil || seen[root] {
			continue
		}
		seen[root] = true
		roots = append(roots, root)
	}

	var targets []projectAuditTarget
	for _, root := range roots {
		target, problem := projectRulesTarget(cfg, root)
		if problem != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "  skipping %s: %s\n", root, problem)
			continue
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// runProjectAudit is the E4a project mode: for each target project, read the
// window's threads, keep only the ones whose ProjectHint sits under the
// project root, and judge the project's own marker-block rules against them.
func runProjectAudit(ctx context.Context, cmd *cobra.Command, cfg *config.Config, home string, opts projectAuditOptions) error {
	if _, ok := cfg.Gateways[cfg.Routing.CollisionEngine]; !ok {
		return withCode(2, "routing.collision_engine names unknown gateway %q", cfg.Routing.CollisionEngine)
	}
	targets, err := collectProjectTargets(cmd, cfg, home, opts)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return withCode(0, "no project carries memory-collider rules; nothing to audit")
	}

	// One tracker across the whole rotation: --projects is one run, and its
	// budget is the run's allowance, not a fresh one per project.
	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})

	var failed []string
	audited := 0
	for _, target := range targets {
		if len(targets) > 1 {
			fmt.Fprintf(cmd.ErrOrStderr(), "project %s — %d rule(s)\n", target.root, len(target.rules))
		}
		filter, err := newProjectFilter(cfg, target.root)
		if err != nil {
			return withCode(2, "project filter: %v", err)
		}
		if problem := projectSpaceProblem(cfg, filter.spaces); problem != "" {
			return withCode(2, "%s", problem)
		}
		// The judge cap is per-project, but the scan cannot share it: the limit
		// applies per source across every project at once, so the newest
		// handful of threads is dominated by whatever was recently active and
		// the project being audited keeps almost none. Reading is cheap local
		// parsing — judging is the expensive part and stays capped below.
		scanLimit := opts.Limit * 20
		if scanLimit < 200 {
			scanLimit = 200
		}
		threads, err := readTraces(ctx, cmd, cfg, traceRead{
			Source:        opts.Source,
			Space:         opts.Space,
			ProjectSpaces: filter.spaces,
			Days:          opts.Days,
			Limit:         scanLimit,
			Window:        opts.TraceWindow,
		})
		if err != nil {
			return err
		}
		threads, _ = trace.Dedupe(threads)
		kept := make([]trace.Thread, 0, len(threads))
		for _, thread := range threads {
			if filter.keeps(thread) {
				kept = append(kept, thread)
			}
		}
		if len(kept) > opts.Limit {
			kept = kept[:opts.Limit]
		}
		if len(kept) == 0 {
			// 设计规格 §13.4 / spec item 3: a window with no threads of this
			// project is an honest empty window — nothing is recorded, exactly
			// as the skill mode records nothing when no session happened. An
			// all-unobserved ledger written here would fabricate absence
			// evidence no thread ever backed.
			fmt.Fprintf(cmd.ErrOrStderr(), "  %s: no thread of this project in the window; nothing recorded\n", target.root)
			continue
		}
		// The first-seen privacy gate is not part of the skip: even though every
		// kept thread belongs to this project, the judge is still a remote-capable
		// gateway, and a project confirmed local must never reach it.
		settleWithheld, err := settleProjects(cmd, home, kept, cfg.Gateways[cfg.Routing.TraceExtractor], cfg.Gateways[cfg.Routing.CollisionEngine])
		if err != nil {
			return err
		}
		kept, _ = filterWithheldThreads(cmd, kept, settleWithheld)
		if len(kept) == 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %s: every thread withheld by the privacy lock; nothing recorded\n", target.root)
			continue
		}
		// 设计规格 §13.1: the prescreen gate is skipped in project mode, and the
		// reason is load-bearing — project membership (thread.ProjectHint under
		// the project root) is a far stronger relevance signal than anything a
		// lexical gate can measure. The only question left is whether a rule
		// applied to what the session actually did, which is the judge's own
		// job; paying a gate to re-answer a question the routing already
		// answered would be pure cost.
		if err := judgeAndRecord(ctx, cmd, cfg, home, target.rules, nil, kept, false, tracker, opts.AsJSON); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", target.root, err))
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: audit %s: %v\n", target.root, err)
			continue
		}
		audited++
	}
	if audited == 0 && len(failed) > 0 {
		return withCode(1, "every project audit failed: %s", strings.Join(failed, "; "))
	}
	return nil
}
