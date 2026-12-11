package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/binding"
	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/ledger"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/outcome"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/team"
	"github.com/johnwangggg/memory-collider/internal/trace"
	"github.com/johnwangggg/memory-collider/internal/trial"
	"github.com/johnwangggg/memory-collider/internal/watermark"
)

type checkResult struct {
	name   string
	status string // ok | warn | fail
	detail string
}

func newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose permissions, gateways, privacy routing, git/nmem and target paths",
		Long: "Diagnose the install: directory permissions, config validity, gateway and\n" +
			"privacy routing, git and nmem availability, and whether every compile target\n" +
			"path exists. Exits 2 when a check fails.",
		RunE: runDoctor,
	}
	cmd.Flags().Bool("json", false, "emit the checks and their summary as one JSON document")
	return cmd
}

func runDoctor(cmd *cobra.Command, _ []string) error {
	home, err := resolveHome(cmd)
	if err != nil {
		return err
	}
	asJSON, _ := cmd.Flags().GetBool("json")

	checks, _ := collectChecks(home)
	return reportChecks(cmd, home, checks, asJSON)
}

// collectChecks runs every diagnosis and returns the rows with the loaded config.
//
// It is separate from the printing because the MCP endpoint answers the same
// question an agent would otherwise shell out for: "is this install healthy". Two
// implementations of a diagnosis would drift, and the one an agent reads would be
// the one nobody fixed.
func collectChecks(home string) ([]checkResult, *config.Config) {
	checks := []checkResult{checkHome(home)}

	cfgPath := paths.ConfigFile(home)
	cfg, loadErr := config.Load(cfgPath)
	if loadErr != nil {
		return append(checks, checkResult{"config", "fail", loadErr.Error()}), nil
	}
	checks = append(checks, checkResult{"config", "ok", cfgPath + " parses (strict)"})

	for _, p := range cfg.Validate() {
		if p.Severity == config.SeverityError {
			checks = append(checks, checkResult{p.Field, "fail", p.Detail})
			continue
		}
		checks = append(checks, checkResult{p.Field, "warn", p.Detail})
	}

	checks = append(checks, checkSpecVersions())
	checks = append(checks, checkStateFiles(home)...)
	checks = append(checks, checkRedaction(cfg))
	checks = append(checks, checkBindings(home))
	checks = append(checks, checkGateways(cfg)...)
	checks = append(checks, checkTools()...)
	checks = append(checks, checkTraceSources(cfg)...)
	checks = append(checks, checkSkillFiles(cfg, home)...)
	checks = append(checks, checkTargets(cfg, home)...)
	checks = append(checks, checkTeamManifest(cfg, home)...)
	return checks, cfg
}

func checkHome(home string) checkResult {
	perm, err := paths.Perm(home)
	if err != nil {
		return checkResult{"home", "fail", fmt.Sprintf("%s: %v (run `collider init`)", home, err)}
	}
	if perm != 0o700 {
		return checkResult{"home", "warn", fmt.Sprintf("%s is %#o, want 0700", home, perm)}
	}
	return checkResult{"home", "ok", fmt.Sprintf("%s (0700)", home)}
}

func checkGateways(cfg *config.Config) []checkResult {
	var out []checkResult
	for _, name := range cfg.SortedGatewayNames() {
		gw := cfg.Gateways[name]
		field := "gateways." + name
		if gw.IsLocal {
			local, detail := probeLocalGateway(gw.BaseURL)
			status := "ok"
			if !local {
				status = "warn"
			}
			out = append(out, checkResult{field, status, detail})
			continue
		}
		// `${KEY}` is six characters, so a length floor dropped it into the literal
		// branch and failed a config that is exactly what the tool asks for.
		key := gw.APIKey
		if strings.HasPrefix(key, "${") && strings.HasSuffix(key, "}") && len(key) > 3 {
			envName := key[2 : len(key)-1]
			if os.Getenv(envName) == "" {
				out = append(out, checkResult{field, "warn", fmt.Sprintf("$%s is unset; this gateway will not run", envName)})
				continue
			}
			out = append(out, checkResult{field, "ok", fmt.Sprintf("remote, key from $%s", envName)})
			continue
		}
		if key == "" {
			out = append(out, checkResult{field, "fail", "remote gateway has no api_key"})
			continue
		}
		// A loopback endpoint is the one place a literal key cannot leak, so it is a
		// warning rather than a failure — and config.Validate() already emits that
		// warning under the precise field name (gateways.<name>.api_key). Repeating
		// it here under the coarser gateway name double-counted every warning in the
		// summary line, which is the first thing a user reads.
		if config.LoopbackURL(gw.BaseURL) {
			continue
		}
		out = append(out, checkResult{field, "fail", "literal key in config: use ${ENV_VAR} instead"})
	}
	return out
}

// probeLocalGateway dials the socket only: doctor must never spend tokens, and a
// TCP connect is enough to separate "gateway is down" from "gateway is slow".
func probeLocalGateway(baseURL string) (bool, string) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return false, "unparsable base_url: " + baseURL
	}
	host := parsed.Host
	if parsed.Port() == "" {
		host = net.JoinHostPort(parsed.Hostname(), "80")
	}
	conn, err := net.DialTimeout("tcp", host, 500*time.Millisecond)
	if err != nil {
		return false, "no answer at " + host + ": " + err.Error()
	}
	_ = conn.Close()
	return true, "reachable at " + host
}

func checkTools() []checkResult {
	var out []checkResult
	for _, tool := range []struct {
		name string
		sev  string
	}{
		{"git", "fail"},
		{"nmem", "warn"},
	} {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			out = append(out, checkResult{tool.name, tool.sev, "not on PATH"})
			continue
		}
		out = append(out, checkResult{tool.name, "ok", path})
	}
	return out
}

// checkTraceSources proves the trajectory path can actually open. MCP is the primary
// read path, so a dead endpoint is a warn (the CLI may still serve) and a missing
// CLI next to a dead endpoint is the fail case: nothing can read a thread.
func checkTraceSources(cfg *config.Config) []checkResult {
	out := checkNowledgeMem(cfg)
	out = append(append(out, checkClaudeCodeLogs(cfg)...), checkOpenCode(cfg)...)
	out = append(out, checkCursor(cfg)...)
	out = append(out, checkDevin(cfg)...)
	return append(out, checkOmp(cfg)...)
}

// checkClaudeCodeLogs proves the second adapter has something to read. A missing
// directory is a warn, not a fail: the machine may simply not run Claude Code.
func checkClaudeCodeLogs(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.ClaudeCode
	if !source.Enabled {
		return []checkResult{{"claude_code", "warn", "disabled; only Nowledge Mem threads are read"}}
	}
	if source.LogsDir == "" {
		return []checkResult{{"claude_code", "warn", "logs_dir is empty; collider collide reads --session files only"}}
	}
	sessions, err := trace.FindClaudeCodeSessions(source.LogsDir, time.Now().AddDate(0, 0, -7))
	if err != nil {
		return []checkResult{{"claude_code", "warn", err.Error()}}
	}
	if len(sessions) == 0 {
		return []checkResult{{"claude_code", "warn", config.ExpandPath(source.LogsDir) + " has no session from the last 7 days"}}
	}
	return []checkResult{{"claude_code", "ok", fmt.Sprintf("%s: %d session(s) in the last 7 days", config.ExpandPath(source.LogsDir), len(sessions))}}
}

// checkOpenCode proves the SQLite adapter can open the store and that it holds
// recent sessions. A store that opens but is empty is a warn, not an ok: the
// adapter is wired but will contribute nothing to a patrol.
func checkOpenCode(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.OpenCode
	if !source.Enabled {
		return []checkResult{{"opencode", "warn", "disabled; tool errors must be inferred from prose instead"}}
	}
	if source.DBPath == "" {
		return []checkResult{{"opencode", "warn", "db_path is empty"}}
	}
	threads, skipped, err := trace.LoadOpenCode(trace.OpenCodeOptions{DBPath: source.DBPath, Days: 7, Limit: 50, MinMessages: 1})
	if err != nil {
		return []checkResult{{"opencode", "warn", err.Error()}}
	}
	detail := fmt.Sprintf("%s: %d session(s) in the last 7 days", config.ExpandPath(source.DBPath), len(threads))
	if len(skipped) > 0 {
		detail += fmt.Sprintf(", %d unreadable", len(skipped))
	}
	if len(threads) == 0 {
		return []checkResult{{"opencode", "warn", detail}}
	}
	return []checkResult{{"opencode", "ok", detail}}
}

// checkDevin proves the devin adapter can open its store and sees recent sessions.
func checkDevin(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.Devin
	if !source.Enabled {
		return []checkResult{{"devin", "warn", "disabled; devin sessions are not read"}}
	}
	if source.DBPath == "" {
		return []checkResult{{"devin", "warn", "db_path is empty"}}
	}
	threads, skipped, err := trace.LoadDevin(trace.DevinOptions{DBPath: source.DBPath, Days: 7, Limit: 50, MinMessages: 1})
	if err != nil {
		return []checkResult{{"devin", "warn", err.Error()}}
	}
	detail := fmt.Sprintf("%s: %d session(s) in the last 7 days", config.ExpandPath(source.DBPath), len(threads))
	if len(skipped) > 0 {
		detail += fmt.Sprintf(", %d unreadable", len(skipped))
	}
	if len(threads) == 0 {
		return []checkResult{{"devin", "warn", detail}}
	}
	return []checkResult{{"devin", "ok", detail}}
}

// checkOmp proves the omp adapter can open its sessions directory and sees
// recent sessions.
func checkOmp(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.Omp
	if !source.Enabled {
		return []checkResult{{"omp", "warn", "disabled; omp sessions are not read"}}
	}
	if source.Dir == "" {
		return []checkResult{{"omp", "warn", "dir is empty"}}
	}
	threads, skipped, err := trace.LoadOmp(trace.OmpOptions{Dir: source.Dir, Days: 7, Limit: 50, MinMessages: 1})
	if err != nil {
		return []checkResult{{"omp", "warn", err.Error()}}
	}
	detail := fmt.Sprintf("%s: %d session(s) in the last 7 days", config.ExpandPath(source.Dir), len(threads))
	if len(skipped) > 0 {
		detail += fmt.Sprintf(", %d unreadable", len(skipped))
	}
	if len(threads) == 0 {
		return []checkResult{{"omp", "warn", detail}}
	}
	return []checkResult{{"omp", "ok", detail}}
}

// checkCursor proves the P2 adapter can open its store. An empty store is a
// warn: Cursor is the least stable format of the three, so silence is expected
// on a machine that uses it lightly.
func checkCursor(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.Cursor
	if !source.Enabled {
		return []checkResult{{"cursor", "warn", "disabled; Cursor composers are not read"}}
	}
	if source.DBPath == "" {
		return []checkResult{{"cursor", "warn", "db_path is empty"}}
	}
	threads, skipped, err := trace.LoadCursor(trace.CursorOptions{DBPath: source.DBPath, Days: 7, Limit: 20, MinMessages: 1})
	if err != nil {
		return []checkResult{{"cursor", "warn", err.Error()}}
	}
	detail := fmt.Sprintf("%s: %d composer(s) in the last 7 days", config.ExpandPath(source.DBPath), len(threads))
	if len(skipped) > 0 {
		detail += fmt.Sprintf(", %d unreadable", len(skipped))
	}
	if len(threads) == 0 {
		return []checkResult{{"cursor", "warn", detail}}
	}
	return []checkResult{{"cursor", "ok", detail}}
}

func checkNowledgeMem(cfg *config.Config) []checkResult {
	source := cfg.LocalSources.NowledgeMem
	if !source.Enabled {
		return []checkResult{{"nowledge_mem", "warn", "disabled; collider collide can only read --session files"}}
	}
	if source.MCPURL == "" {
		return []checkResult{{"nowledge_mem", "warn", "enabled but mcp_url is empty; falling back to the nmem CLI"}}
	}
	client := mem.New(source.MCPURL, source.AppName, firstSpace(source.Spaces), 10)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Probe(ctx); err != nil {
		if _, lookErr := exec.LookPath("nmem"); lookErr != nil {
			return []checkResult{{"nowledge_mem", "fail", fmt.Sprintf("%s unreachable (%v) and nmem is not on PATH: no thread source", source.MCPURL, err)}}
		}
		return []checkResult{{"nowledge_mem", "warn", fmt.Sprintf("%s unreachable (%v); collider collide will use the nmem CLI", source.MCPURL, err)}}
	}
	return []checkResult{{"nowledge_mem", "ok", source.MCPURL + " answers initialize"}}
}

func firstSpace(spaces []string) string {
	if len(spaces) > 0 {
		return spaces[0]
	}
	return "default"
}

// checkTeam reports the organization picture, so a member can tell "my rules are
// out of date" apart from "my rules are the ones my team approved".
func checkTeamManifest(cfg *config.Config, home string) []checkResult {
	if cfg.Team == nil || cfg.Team.Repository == "" {
		return nil
	}
	manifest, err := team.LoadState(home)
	if err != nil {
		// "No manifest yet" and "the manifest is unreadable" used to share one line,
		// and the shared line said the friendlier of the two. A corrupt pinned
		// manifest is the state an enforced team cannot start from, so it is a fail
		// that names the file; only a genuinely absent one is a warn.
		if errors.Is(err, os.ErrNotExist) {
			return []checkResult{{"team", "warn", "no pulled manifest; run `collider team pull`"}}
		}
		return []checkResult{{"team", "fail", err.Error()}}
	}
	drift := team.Compare(cfg.Upstreams, manifest.Upstreams)
	detail := fmt.Sprintf("%s @ %s, %d upstream(s), enforce %s",
		manifest.Name, shortCommit(cfg.Team.Commit), len(manifest.Upstreams), enforcementWord(cfg.Team))
	if len(drift) > 0 {
		// Severity follows what the install can actually do. With enforcement on, a
		// drifted list is not a warning: sync, collide and everything that reads the
		// upstream set refuse to run (measured: sync exits 2, collide exits 1), so the
		// machine cannot do its job until this is resolved. Reporting it as a warn let
		// `doctor` exit 0 on an install that was entirely blocked — the diagnosis
		// saying "fine, mostly" about the one state it exists to explain.
		severity := "warn"
		if cfg.Team != nil && cfg.Team.Enforce {
			severity = "fail"
		}
		return []checkResult{{"team", severity, fmt.Sprintf("%s; %d upstream difference(s), run `collider team pull`", detail, len(drift))}}
	}
	return []checkResult{{"team", "ok", detail + ", no drift"}}
}

// checkSpecVersions reports which revisions this binary speaks. It is what a reader
// needs when a client refuses to connect: the answer is a version string, and the
// binary already knows it.
func checkSpecVersions() checkResult {
	return checkResult{
		"spec",
		"ok",
		fmt.Sprintf("MCP %s (modern, per-request _meta) + legacy %s; Agent Skills frontmatter bounds enforced at compile",
			mcpModernVersions[0], strings.Join(mcpProtocolVersions, "/")),
	}
}

// checkStateFiles parses every ledger and store this install keeps, because each one
// is read by a command that fails when it is corrupt: outcome exits 2 on a bad
// outcomes.jsonl, trial status exits 1 on a bad verdict ledger, and so on through
// watermarks, the decision ledger, recurrences and the project registry.
//
// The list is table-driven on purpose. This is the fourth such gap found in doctor
// (skills dropped silently, warnings printed twice, redaction and bindings never
// loaded); the shape of the bug is always "a file grew a reader and the diagnosis
// did not", so the diagnosis enumerates the readers a user can actually hit.
func checkStateFiles(home string) []checkResult {
	loaders := []struct {
		name string
		load func() error
	}{
		{"outcomes", func() error { _, err := outcome.Load(home); return err }},
		{"outcome-recurrences", func() error { _, err := outcome.LoadRecurrences(home); return err }},
		{"audit-verdicts", func() error { _, err := audit.LoadLedger(home); return err }},
		{"audit-violations", func() error { _, err := audit.LoadViolations(home); return err }},
		{"trial-ledger", func() error { _, err := trial.ReadLedger(home); return err }},
		{"watermarks", func() error { _, err := watermark.Load(home); return err }},
		{"decision-ledger", func() error { _, err := ledger.Load(home); return err }},
		{"project-registry", func() error { _, err := projects.Load(home); return err }},
	}
	var out []checkResult
	for _, entry := range loaders {
		if err := entry.load(); err != nil {
			// fail, not warn: a command that reads this file stops when it is corrupt,
			// and "some evidence is unreadable" is the state a diagnosis exists for.
			out = append(out, checkResult{"state:" + entry.name, "fail", err.Error()})
		}
	}
	if len(out) == 0 {
		out = append(out, checkResult{"state", "ok", "every ledger and store parses"})
	}
	return out
}

// checkRedaction loads the custom dictionary. A pattern that does not compile stops
// every command that masks — collide, audit, trial — because a dictionary that cannot
// be compiled is not a reason to mask less. Returning `ok` here without loading it
// made doctor report a healthy install on a machine where nothing could run.
func checkRedaction(cfg *config.Config) checkResult {
	_, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return checkResult{"redaction", "fail", err.Error()}
	}
	if cfg.Redaction.CustomRulesFile == "" {
		return checkResult{"redaction", "ok", "built-in rules only (no custom dictionary configured)"}
	}
	return checkResult{"redaction", "ok", cfg.Redaction.CustomRulesFile + " loads"}
}

// checkBindings loads the canonical↔source table. A corrupt one stops `adopt` from
// recording anything, and doctor never read it.
func checkBindings(home string) checkResult {
	table, err := binding.Load(paths.BindingsFile(home))
	if err != nil {
		return checkResult{"bindings", "fail", err.Error()}
	}
	return checkResult{"bindings", "ok", fmt.Sprintf("%s (%d binding(s))", paths.BindingsFile(home), len(table.Bindings))}
}

// checkSkillFiles reads every SKILL.md this install would compile and names the
// ones that cannot be parsed.
//
// The catalog loaders `continue` on a parse error, so a skill with a broken
// frontmatter simply disappears: the run reports "skill recall returned nothing",
// which reads as "no upstream skills" rather than "one skill is malformed". A
// loader has no writer to warn on, so the diagnosis belongs here, where a human is
// looking and the path can be named.
func checkSkillFiles(cfg *config.Config, home string) []checkResult {
	var out []checkResult
	roots := []struct {
		label string
		root  string
	}{
		{"canonical", filepath.Join(home, "canonical")},
		{"bases", filepath.Join(home, "cache", "bases")},
	}
	for _, entry := range roots {
		matches, err := filepath.Glob(filepath.Join(entry.root, "*", "*", "SKILL.md"))
		if err != nil {
			continue
		}
		more, _ := filepath.Glob(filepath.Join(entry.root, "*", "*", "*", "SKILL.md"))
		for _, path := range append(matches, more...) {
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				out = append(out, checkResult{"skill:" + filepath.Base(filepath.Dir(path)), "warn", path + ": " + readErr.Error()})
				continue
			}
			var (
				meta     skill.Frontmatter
				parseErr error
			)
			if entry.label == "bases" {
				meta, _, parseErr = skill.ParseExternal(string(raw))
			} else {
				meta, _, parseErr = skill.Parse(string(raw))
			}
			if parseErr != nil {
				// The loader drops this skill without a word; say which one and why.
				out = append(out, checkResult{"skill:" + filepath.Base(filepath.Dir(path)), "warn", path + ": " + parseErr.Error()})
				continue
			}
			if validateErr := compile.ValidateFrontmatter(skill.Skill{Name: meta.Name, Description: meta.Description, Compatibility: meta.Compatibility}); validateErr != nil {
				out = append(out, checkResult{"skill:" + filepath.Base(filepath.Dir(path)), "warn", path + ": " + validateErr.Error()})
			}
		}
	}
	return out
}

func checkTargets(cfg *config.Config, home string) []checkResult {
	var out []checkResult
	record := func(scope string, targets []config.ResolvedTarget) {
		for _, tgt := range targets {
			if tgt.Path == "" {
				continue
			}
			path := filepath.Clean(tgt.Resolved().Path)
			field := scope + "." + tgt.Type
			info, err := os.Lstat(path)
			switch {
			case err != nil:
				out = append(out, checkResult{field, "warn", "missing: " + path})
			case info.Mode()&os.ModeSymlink != 0:
				// Lstat, not Stat: Stat follows the link, so the symlink case could
				// only fire for a link whose target was also a link.
				target, _ := os.Readlink(path)
				out = append(out, checkResult{field, "warn", fmt.Sprintf("%s: symlink -> %s (%s)", path, target, tgt.SymlinkPolicy)})
			default:
				out = append(out, checkResult{field, "ok", path})
			}
		}
	}
	for _, target := range activeTargets(cfg) {
		record("scopes."+target.Scope, []config.ResolvedTarget{target})
	}
	out = append(out, checkTargetLinks(cfg, home)...)
	return out
}

// checkTargetLinks looks at where each managed skill would actually land, not only at
// the directory holding them.
//
// The directory can be a perfectly ordinary directory while the skill inside it is a
// symlink into someone else's package — which is exactly the case `compile.Plan`
// skips. doctor reported that target as `ok` and the compile skipped it, so the
// diagnosis described the wrong question.
func checkTargetLinks(cfg *config.Config, home string) []checkResult {
	skills, err := managedSkills(home)
	if err != nil {
		return nil
	}
	var out []checkResult
	for _, entry := range skills {
		for _, target := range scopeTargets(cfg, entry.Scope) {
			// Only the skill-directory layouts place a per-skill path; a fenced-block
			// target (agents_md) has one file for every skill.
			if target.Type != "claude_code" && target.Type != "agents_standard" {
				continue
			}
			dir := filepath.Join(filepath.Clean(target.Resolved().Path), entry.Name)
			info, statErr := os.Lstat(dir)
			if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			resolved, _ := os.Readlink(dir)
			out = append(out, checkResult{
				"scopes." + target.Scope + "." + target.Type + ":" + entry.Name,
				"warn",
				fmt.Sprintf("%s: symlink -> %s (%s); a compile skips this skill", dir, resolved, target.SymlinkPolicy),
			})
		}
	}
	return out
}

// doctorCheck and doctorSummary are the JSON shapes. checkResult keeps its fields
// unexported so nothing outside this file can invent a status, and the document
// spells them out for a consumer.
type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type doctorSummary struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

func reportChecks(cmd *cobra.Command, home string, checks []checkResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	fails, warns := 0, 0
	width := 0
	for _, c := range checks {
		if len(c.name) > width {
			width = len(c.name)
		}
	}
	if asJSON {
		// The document comes first: a failing run still owes its consumer one, and a
		// parser that gets prose on the broken day is a parser nobody trusts.
		document := struct {
			Home    string        `json:"home"`
			Checks  []doctorCheck `json:"checks"`
			Summary doctorSummary `json:"summary"`
		}{Home: home}
		for _, c := range checks {
			document.Checks = append(document.Checks, doctorCheck{Name: c.name, Status: c.status, Detail: c.detail})
			switch c.status {
			case "ok":
				document.Summary.OK++
			case "warn":
				document.Summary.Warn++
			case "fail":
				document.Summary.Fail++
			}
		}
		if err := writeJSON(out, document); err != nil {
			return err
		}
		if document.Summary.Fail > 0 {
			return withCode(2, "%d check(s) failed", document.Summary.Fail)
		}
		return nil
	}
	for _, c := range checks {
		mark := map[string]string{"ok": "OK  ", "warn": "WARN", "fail": "FAIL"}[c.status]
		if c.status == "fail" {
			fails++
		}
		if c.status == "warn" {
			warns++
		}
		fmt.Fprintf(out, "  %s  %-*s  %s\n", mark, width, c.name, c.detail)
	}
	fmt.Fprintf(out, "\n%d ok, %d warn, %d fail\n", len(checks)-fails-warns, warns, fails)
	if fails > 0 {
		return withCode(2, "%d check(s) failed", fails)
	}
	return nil
}
