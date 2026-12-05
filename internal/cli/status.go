package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/ledger"
	"github.com/johnwangggg/memory-collider/internal/outcome"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/team"
	"github.com/johnwangggg/memory-collider/internal/upstream"
	"github.com/johnwangggg/memory-collider/internal/watermark"
)

func newStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show gateways, upstreams, canonical skills and the last collision run",
		RunE:  runStatus,
	}
	cmd.Flags().Bool("json", false, "emit skills, targets, review ignores and team drift as JSON")
	// The activation budget lives on status, not audit: it is a property of the
	// installed inventory (which skills the harness surfaces, and what their
	// descriptions cost), and audit's pipeline needs gateways, traces and an LLM
	// that a read-only measurement has no use for.
	cmd.Flags().Bool("activation-budget", false, "measure description+when_to_use sizes against the shared 15,000-char activation budget")
	cmd.Flags().String("project", "", "also scan <path>/.claude/skills for project-level skills")
	return cmd
}

func runStatus(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadStatusConfig(cmd)
	if err != nil {
		return err
	}
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	activation, err := cmd.Flags().GetBool("activation-budget")
	if err != nil {
		return err
	}
	if activation {
		projectPath, _ := cmd.Flags().GetString("project")
		roots := activationSkillDirs(cfg)
		if projectPath != "" {
			roots = append(roots, activationRoot{
				Dir:    filepath.Join(config.ExpandPath(projectPath), ".claude", "skills"),
				Policy: "skip_with_warning",
			})
		}
		printActivationBudget(cmd.OutOrStdout(), scanActivationSkills(roots))
		// Warnings are text, never a non-zero exit: the measurement succeeded.
		// The team gate still applies afterwards, as it does for plain status.
		return refuseDriftedTeam(cmd, cfg, home)
	}
	if asJSON {
		return writeStatusJSON(cmd, cfg, home)
	}
	out := cmd.OutOrStdout()

	fmt.Fprintf(out, "Home: %s\n", home)
	fmt.Fprintf(out, "Routing: traces -> %s, collisions -> %s (fail-closed: %t)\n",
		cfg.Routing.TraceExtractor, cfg.Routing.CollisionEngine, cfg.Routing.PrivacyFailClosed)
	fmt.Fprintf(out, "Gateways:\n")
	for _, name := range cfg.SortedGatewayNames() {
		gw := cfg.Gateways[name]
		where := "remote"
		if gw.IsLocal {
			where = "local"
		}
		fmt.Fprintf(out, "  %-16s %-10s %-28s %s\n", name, where, gw.Model, gw.BaseURL)
	}

	fmt.Fprintf(out, "Upstreams (%d):\n", len(cfg.Upstreams))
	if len(cfg.Upstreams) == 0 {
		fmt.Fprintf(out, "  none subscribed yet\n")
	}
	lock, err := upstream.LoadLockfile(paths.LockfileFile(home))
	if err != nil {
		return withCode(1, "%v", err)
	}
	for _, up := range cfg.Upstreams {
		ref := up.Ref
		if ref == "" {
			ref = "(unpinned)"
		}
		target := up.URL
		if up.Type == "local_dir" {
			target = up.Path
		}
		// Show what was actually pinned, not just what the config asks for: a
		// subscription whose last sync failed must not look healthy here.
		pinned := ""
		if entry, ok := lock.Upstreams[up.Name]; ok {
			rev := entry.Commit
			if rev == "" {
				rev = entry.ETag
			}
			if rev == "" {
				rev = "synced"
			}
			pinned = fmt.Sprintf("  pinned %s @ %s", shortRev(rev), entry.FetchedAt)
		} else {
			pinned = "  never synced"
		}
		fmt.Fprintf(out, "  %-24s %-10s %-40s %s%s\n", up.Name, up.Type, target, ref, pinned)
	}

	for _, scope := range skill.CanonicalScopes(home) {
		names := listDirs(skill.CanonicalDir(home, scope))
		fmt.Fprintf(out, "Canonical %s skills (%d):\n", scope, len(names))
		for _, name := range names {
			fmt.Fprintf(out, "  %s\n", name)
		}
	}

	targets := activeTargets(cfg)
	fmt.Fprintf(out, "Targets (%d):\n", len(targets))
	for _, tgt := range targets {
		where := tgt.Path
		if where == "" {
			where = tgt.MCPURL
		}
		fmt.Fprintf(out, "  %-18s %-20s %s\n", tgt.Type, tgt.Scope, where)
	}

	table, err := bindingTable(home)
	if err != nil {
		return withCode(1, "%v", err)
	}
	fmt.Fprintf(out, "Bindings: %d\n", len(table.Bindings))

	reportSkillHealth(out, home, cfg)

	reports, last := lastReport(home)
	fmt.Fprintf(out, "Reports: %d in %s\n", reports, filepath.Join(home, "reports"))
	if !last.IsZero() {
		fmt.Fprintf(out, "Last collision run: %s\n", last.Format(time.RFC3339))
	} else {
		fmt.Fprintf(out, "Last collision run: never\n")
	}

	if watermarks, err := watermark.Load(home); err == nil {
		fmt.Fprintf(out, "Watermarks: %d thread(s) consumed\n", watermarks.Len())
	} else {
		fmt.Fprintf(out, "Watermarks: unreadable (%v)\n", err)
	}
	if dec := countDecisions(filepath.Join(home, "state", "decisions.jsonl")); dec >= 0 {
		fmt.Fprintf(out, "Decision ledger: %d entries\n", dec)
	}
	reportReviewLedger(out, home)
	reportOutcomeHealth(out, home)
	reportTeam(out, cfg, home)
	reportTraceSources(out, cfg)
	// The team gate runs last: the whole point of status is to show a drifted
	// member what drifted, so refusing before the report made it unreachable.
	return refuseDriftedTeam(cmd, cfg, home)
}

// loadStatusConfig is loadConfig without the team gate. Every other command may
// refuse a drifted config; status has to be able to describe it.
func loadStatusConfig(cmd *cobra.Command) (*config.Config, string, error) {
	home, err := resolveHome(cmd)
	if err != nil {
		return nil, "", err
	}
	cfgPath := paths.ConfigFile(home)
	if _, err := os.Stat(cfgPath); err != nil {
		return nil, home, withCode(2, "%s not found: run `collider init`", cfgPath)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, home, withCode(2, "%v", err)
	}
	problems := cfg.Validate()
	for _, p := range problems {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", p)
	}
	if config.HasErrors(problems) {
		return nil, home, withCode(2, "%s has %d blocking problem(s)", cfgPath, countErrors(problems))
	}
	return cfg, home, nil
}

// refuseDriftedTeam re-applies the gate loadConfig used to apply. It returns
// non-zero so a script sees the drift, but only after the report was written.
func refuseDriftedTeam(cmd *cobra.Command, cfg *config.Config, home string) error {
	reasons := team.Verify(cfg, home)
	if len(reasons) == 0 {
		return nil
	}
	for _, reason := range reasons {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", reason)
	}
	return withCode(2, "team enforcement: run `collider team pull` to accept %s", cfg.Team.Repository)
}

// statusDocument is the machine-readable status. Stage 3 requires every --json
// command to have a stable shape, and the drift report has to survive automation,
// not only a terminal.
type statusDocument struct {
	Home    string         `json:"home"`
	Skills  []statusSkill  `json:"skills"`
	Targets []statusTarget `json:"targets"`
	Ignores statusIgnores  `json:"ignores"`
	Team    *teamStatus    `json:"team,omitempty"`
	Errors  []string       `json:"errors,omitempty"`
}

type statusSkill struct {
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	Tokens     int    `json:"tokens"`
	Status     string `json:"status"`
	OverBudget bool   `json:"over_budget"`
}

type statusTarget struct {
	Type          string `json:"type"`
	Scope         string `json:"scope"`
	Mode          string `json:"mode,omitempty"`
	Path          string `json:"path,omitempty"`
	MCPURL        string `json:"mcp_url,omitempty"`
	SymlinkPolicy string `json:"symlink_policy,omitempty"`
}

type statusIgnores struct {
	InForce  int  `json:"in_force"`
	Cooling  int  `json:"cooling"`
	Readable bool `json:"readable"`
}

func writeStatusJSON(cmd *cobra.Command, cfg *config.Config, home string) error {
	doc := statusDocument{
		Home:    home,
		Skills:  []statusSkill{},
		Targets: []statusTarget{},
		Team:    inspectTeam(cfg, home),
	}
	skills, err := managedSkills(home)
	if err != nil {
		doc.Errors = append(doc.Errors, "skills: "+err.Error())
	}
	for _, entry := range skills {
		doc.Skills = append(doc.Skills, statusSkill{
			Name:       entry.Name,
			Scope:      config.NormalizeScope(entry.Scope),
			Tokens:     entry.Tokens,
			Status:     skillStatus(cfg, entry),
			OverBudget: entry.Tokens > skillTokenBudget,
		})
	}
	for _, tgt := range activeTargets(cfg) {
		doc.Targets = append(doc.Targets, statusTarget{
			Type:          tgt.Type,
			Scope:         tgt.Scope,
			Mode:          tgt.Mode,
			Path:          tgt.Resolved().Path,
			MCPURL:        tgt.MCPURL,
			SymlinkPolicy: tgt.SymlinkPolicy,
		})
	}
	if inForce, cooling, ignoreErr := reviewIgnores(home); ignoreErr != nil {
		doc.Errors = append(doc.Errors, "ignores: "+ignoreErr.Error())
	} else {
		doc.Ignores = statusIgnores{InForce: inForce, Cooling: cooling, Readable: true}
	}
	if err := writeJSON(cmd.OutOrStdout(), doc); err != nil {
		return err
	}
	if len(doc.Errors) > 0 {
		return withCode(1, "status incomplete: %s", strings.Join(doc.Errors, "; "))
	}
	return refuseDriftedTeam(cmd, cfg, home)
}

// reviewIgnores mirrors the statistic reportReviewLedger prints: a machine
// consumer needs the same numbers as the human one.
func reviewIgnores(home string) (inForce, cooling int, err error) {
	store, err := ledger.Load(home)
	if err != nil {
		return 0, 0, err
	}
	watched := &upstreamHashes{home: home}
	now := time.Now()
	for _, entry := range store.Standing() {
		if !store.InForce(entry, watched.of(entry.Skill), now, ledger.DefaultCooldown) {
			continue
		}
		if entry.Action == ledger.ActionIgnored {
			inForce++
			continue
		}
		cooling++
	}
	return inForce, cooling, nil
}

// reportTraceSources names every trajectory source and whether it is on. Without
// it a run that finds nothing gives the reviewer no way to tell "the work was
// clean" from "the sources were all disabled".
func reportTraceSources(out io.Writer, cfg *config.Config) {
	fmt.Fprintln(out, "Trace sources:")
	row := func(name, state, detail string) {
		fmt.Fprintf(out, "  %-14s %-8s %s\n", name, state, detail)
	}
	row("nowledge_mem", enabledWord(cfg.LocalSources.NowledgeMem.Enabled), cfg.LocalSources.NowledgeMem.MCPURL)
	row("claude_code", enabledWord(cfg.LocalSources.ClaudeCode.Enabled), config.ExpandPath(cfg.LocalSources.ClaudeCode.LogsDir))
	row("opencode", enabledWord(cfg.LocalSources.OpenCode.Enabled), config.ExpandPath(cfg.LocalSources.OpenCode.DBPath))
	row("cursor", enabledWord(cfg.LocalSources.Cursor.Enabled), config.ExpandPath(cfg.LocalSources.Cursor.DBPath))
}

func enabledWord(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

// teamStatus is the one view of the team manifest the text line, the JSON
// document and the refusal all read, so they cannot disagree.
type teamStatus struct {
	Repository string       `json:"repository"`
	Name       string       `json:"name,omitempty"`
	Commit     string       `json:"commit,omitempty"`
	Enforce    bool         `json:"enforce"`
	Upstreams  int          `json:"upstreams"`
	Pulled     bool         `json:"manifest_pulled"`
	Drift      []team.Drift `json:"drift"`
}

func inspectTeam(cfg *config.Config, home string) *teamStatus {
	if cfg.Team == nil || cfg.Team.Repository == "" {
		return nil
	}
	status := &teamStatus{Repository: cfg.Team.Repository, Enforce: cfg.Team.Enforce}
	manifest, err := team.LoadState(home)
	if err != nil {
		return status
	}
	status.Name = manifest.Name
	status.Commit = cfg.Team.Commit
	status.Upstreams = len(manifest.Upstreams)
	status.Pulled = true
	status.Drift = jsonRows(team.Compare(cfg.Upstreams, manifest.Upstreams))
	return status
}

// reportTeam names the organization and whether this machine still matches it.
// Without it a member cannot tell an aligned rule set from one nobody has pulled.
func reportTeam(out io.Writer, cfg *config.Config, home string) {
	status := inspectTeam(cfg, home)
	if status == nil {
		fmt.Fprintln(out, "Team: none (upstreams are yours to choose)")
		return
	}
	if !status.Pulled {
		fmt.Fprintf(out, "Team: %s, enforce %s, no pulled manifest (run `collider team pull`)\n",
			status.Repository, enforcementWord(cfg.Team))
		return
	}
	fmt.Fprintf(out, "Team: %s @ %s, %d upstream(s), enforce %s, %d difference(s)\n",
		status.Name, shortCommit(status.Commit), status.Upstreams, enforcementWord(cfg.Team), len(status.Drift))
	// A count alone sends the member to diff files by hand; name each field.
	for _, drift := range status.Drift {
		fmt.Fprintf(out, "  %s\n", drift.String())
	}
}

// reportOutcomeHealth answers the question a reviewer actually asks after a
// patch landed: did the friction come back? A guardrail that keeps recurring is
// the one signal that the patch was wrong, so it belongs in the daily view.
func reportOutcomeHealth(out io.Writer, home string) {
	store, err := outcome.Load(home)
	if err != nil {
		fmt.Fprintf(out, "Outcomes: unreadable (%v)\n", err)
		return
	}
	if store.Len() == 0 {
		fmt.Fprintln(out, "Outcomes: no applied guardrail tracked yet")
		return
	}
	recurrences, err := outcome.LoadRecurrences(home)
	if err != nil {
		fmt.Fprintf(out, "Outcomes: %d guardrail(s) tracked; recurrences unreadable (%v)\n", store.Len(), err)
		return
	}
	line := fmt.Sprintf("Outcomes: %d guardrail(s) tracked, %d recurrence", store.Len(), len(recurrences))
	if len(recurrences) != 1 {
		line += "s"
	}
	if len(recurrences) > 0 {
		line += fmt.Sprintf(" (last %s %s/%s)", shortDate(recurrences[len(recurrences)-1].ObservedAt),
			recurrences[len(recurrences)-1].Skill, recurrences[len(recurrences)-1].CollisionType)
	}
	fmt.Fprintln(out, line)
}

// shortRev trims a commit or etag for the one-line status view.
func shortRev(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

const skillTokenBudget = 2500

// reportSkillHealth answers the one question `collider status` exists for: is what each
// harness loads still what canonical/ says, and does any skill blow its budget?
func reportSkillHealth(out io.Writer, home string, cfg *config.Config) {
	skills, err := managedSkills(home)
	if err != nil {
		fmt.Fprintf(out, "Managed skills: unreadable (%v)\n", err)
		return
	}
	fmt.Fprintf(out, "Managed skills (%d in canonical/):\n", len(skills))
	if len(skills) == 0 {
		fmt.Fprintf(out, "  none yet; run `collider adopt` or `collider apply`\n")
		return
	}
	for _, entry := range skills {
		flag := ""
		if entry.Tokens > skillTokenBudget {
			flag = fmt.Sprintf("  over budget: %d > %d tokens", entry.Tokens, skillTokenBudget)
		}
		fmt.Fprintf(out, "  %-28s %-14s %5d tok  %s%s\n", entry.Name, config.NormalizeScope(entry.Scope), entry.Tokens, skillStatus(cfg, entry), flag)
	}
}

// managedSkills is the canonical list both the text report and the JSON document
// print; two outputs that load their own copy drift apart.
func managedSkills(home string) ([]skill.Skill, error) {
	var skills []skill.Skill
	for _, scope := range skill.CanonicalScopes(home) {
		loaded, err := skill.LoadCanonical(home, scope)
		if err != nil {
			return nil, err
		}
		skills = append(skills, loaded...)
	}
	return skills, nil
}

// skillStatus is how far a managed skill is from its configured targets.
func skillStatus(cfg *config.Config, entry skill.Skill) string {
	targets := scopeTargets(cfg, entry.Scope)
	if len(targets) == 0 {
		return "no targets"
	}
	status := "in sync"
	drift := 0
	for _, target := range targets {
		plans, err := compile.Plan(entry, target)
		if err != nil {
			return "invalid: " + err.Error()
		}
		for _, plan := range plans {
			if plan.Action == compile.ActionSkip {
				continue
			}
			drift++
		}
	}
	if drift > 0 {
		// Not adopt: adopting a skill copies its source over canonical/, which is
		// exactly the edit this drift is made of. apply finishes the compile and
		// leaves canonical alone.
		status = fmt.Sprintf("%d file(s) to compile; run `collider apply`", drift)
	}
	return status
}

func listDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func lastReport(home string) (int, time.Time) {
	matches, err := filepath.Glob(filepath.Join(home, "reports", "*.json"))
	if err != nil {
		return 0, time.Time{}
	}
	var newest time.Time
	for _, match := range matches {
		info, statErr := os.Stat(match)
		if statErr != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return len(matches), newest
}

func countDecisions(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return -1
	}
	lines := 0
	for _, b := range raw {
		if b == '\n' {
			lines++
		}
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		lines++
	}
	return lines
}
