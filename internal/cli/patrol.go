package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/notify"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// notifier is the seam tests replace: a patrol must never open a real notification
// window on the developer's machine.
var notifier = func() *notify.Notifier { return notify.New() }

func newPatrolCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "patrol",
		Short: "Sync, collide and notify once — the command a scheduler runs",
		Long: "Run `sync` then `collide` unattended, and post one desktop notification\n" +
			"only when the run produced a verified collision or a recurrence. Nothing is\n" +
			"applied: a patrol surfaces work for a human, it never writes a target.\n\n" +
			"Register it with `collider schedule install` so launchd (macOS) or cron runs it.",
		RunE: runPatrol,
	}
	cmd.Flags().Int("days", 7, "only threads created within N days (0 = no limit)")
	cmd.Flags().Int("limit", 20, "max threads to list from each source")
	cmd.Flags().Int("max-traces", 3, "max selected threads to replay into the model")
	cmd.Flags().Int("replay", 80, "messages per selected thread for the replay window")
	cmd.Flags().String("space", "", "Nowledge Mem space to read")
	cmd.Flags().String("source", "", "only read these sources: nowledge_mem, claude_code, opencode, cursor, devin, omp")
	cmd.Flags().Int("trace-window", 600, "newest N messages read from each thread (0 = the whole thread)")
	cmd.Flags().Bool("no-sync", false, "skip the sync step and collide against the snapshots already on disk")
	cmd.Flags().Bool("no-notify", false, "run the patrol without posting a desktop notification")
	cmd.Flags().Bool("dry-run", false, "estimate the collide cost without calling a gateway, and do not notify")
	cmd.Flags().Bool("json", false, "emit the collide report as JSON (a scheduler capturing output)")
	cmd.Flags().Int("audit-count", 3, "rotate-audit this many least-recently-audited skills (0 = skip); feeds the prune evidence ledger")
	cmd.Flags().Bool("health", false, "run only the consolidation and budget pass, printing its digest")
	cmd.Flags().Int("throttle-hours", 0, "skip when the last successful patrol is younger than this (0 = never skip; for schedulers that fire daily so a missed week self-heals)")
	return cmd
}

func runPatrol(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	days, _ := flags.GetInt("days")
	limit, _ := flags.GetInt("limit")
	maxTraces, _ := flags.GetInt("max-traces")
	replay, _ := flags.GetInt("replay")
	space, _ := flags.GetString("space")
	source, _ := flags.GetString("source")
	traceWindow, _ := flags.GetInt("trace-window")
	noSync, _ := flags.GetBool("no-sync")
	noNotify, _ := flags.GetBool("no-notify")
	dryRun, _ := flags.GetBool("dry-run")
	asJSON, _ := flags.GetBool("json")
	auditCount, _ := flags.GetInt("audit-count")
	healthOnly, _ := flags.GetBool("health")
	throttleHours, _ := flags.GetInt("throttle-hours")

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	if healthOnly {
		for _, line := range ruleHealthPass(home, errOut) {
			fmt.Fprintln(out, line)
		}
		return nil
	}

	// Schedulers on laptops miss their slot whenever the machine is off, so the
	// robust arrangement is firing daily and letting the patrol itself decide
	// whether the week already had its run. Throttling keys off the last
	// *successful* patrol: a failed run leaves no timestamp, so tomorrow's
	// trigger retries automatically. Manual runs simply omit the flag.
	if throttleHours > 0 {
		if last, ok := lastPatrolSuccess(home); ok {
			if age := time.Since(last); age < time.Duration(throttleHours)*time.Hour {
				fmt.Fprintf(errOut, "patrol: last successful run %s ago (< %dh throttle); skipping\n", age.Round(time.Hour), throttleHours)
				return nil
			}
		}
	}

	// One patrol at a time: a scheduled run and a manual one would otherwise both
	// collide, both write a report and both consume the same watermark. A dry run
	// writes nothing, so lockRun treats it as a no-op.
	release, err := lockRun(home, dryRun)
	if err != nil {
		return withCode(1, "patrol: %v", err)
	}
	defer func() { release() }()

	// Only a patrol that ran the work counts for the throttle: dry runs and
	// health passes return before this point, and failures return without
	// setting the flag — tomorrow's trigger retries them automatically.
	patrolSucceeded := false
	defer func() {
		if patrolSucceeded {
			recordPatrolSuccess(home, time.Now())
		}
	}()
	// Every failure path returns an error; none of them used to leave a line behind.
	// Recording here rather than at each return keeps one decision in one place — the
	// shape that has drifted every time it was written twice.
	var patrolErr error
	defer func() {
		if patrolErr != nil {
			recordPatrolFailure(home, patrolErr)
		}
	}()

	collideArgs := []string{
		"collide",
		"--days", fmt.Sprint(days),
		"--limit", fmt.Sprint(limit),
		"--max-traces", fmt.Sprint(maxTraces),
		"--replay", fmt.Sprint(replay),
		"--trace-window", fmt.Sprint(traceWindow),
	}
	if space != "" {
		collideArgs = append(collideArgs, "--space", space)
	}
	if source != "" {
		collideArgs = append(collideArgs, "--source", source)
	}
	if asJSON {
		collideArgs = append(collideArgs, "--json")
	}
	if dryRun {
		// A dry run that ran `sync` would rewrite cache/bases, cache/fetched and the
		// lockfile, and one that ran `collide` would settle the project registry —
		// nothing a dry run may do. It prints the plan instead.
		var wouldSync []string
		if !noSync {
			for _, up := range cfg.Upstreams {
				wouldSync = append(wouldSync, up.Name)
			}
		}
		planArgs := append(append([]string{}, collideArgs...), "--dry-run")
		return printPatrolPlan(cmd, home, wouldSync, noSync, planArgs, asJSON)
	}

	var syncFailed error
	if !noSync && len(cfg.Upstreams) > 0 {
		// `collider sync` takes this same marker for itself, and the marker is exclusive to
		// the run rather than to the process: holding it across the nested run would
		// make that run wait out its grace period and fail. The patrol steps aside
		// for the sync — which is serialized on the same lock — and takes the marker
		// back for the collide that writes the report and the watermark.
		release()
		syncErr := runSubcommand(cmd, errOut, errOut, "sync")
		retaken, lockErr := lockRun(home, false)
		if lockErr != nil {
			// The marker belongs to the run that beat us now; releasing it would
			// delete that run's lock.
			release = func() {}
			return withCode(1, "patrol: %v", lockErr)
		}
		release = retaken
		// A sync error used to stop the patrol, but that made a transient network
		// failure cost the whole week: the watermark already prevents re-colliding
		// the same threads, so colliding against the snapshots on disk is strictly
		// better than colliding against nothing. The degradation is loud — the
		// patrol notifies about it even when the week is otherwise quiet, because
		// a sync that fails every week is exactly the infrastructure rot an
		// unattended system must surface.
		if syncErr != nil {
			syncFailed = syncErr
			fmt.Fprintf(errOut, "  warn: sync failed (%v); colliding against the snapshots already on disk\n", syncErr)
		}
	} else if !noSync {
		fmt.Fprintln(errOut, "  no upstreams configured; colliding against the snapshots on disk")
	}

	collideQuiet := false
	if runErr := runSubcommand(cmd, out, errOut, collideArgs...); runErr != nil {
		// "nothing new" is the ordinary outcome of an hourly patrol: the watermark
		// already consumed every candidate. It is not a failure and must not page.
		if isNothingNew(runErr) {
			fmt.Fprintln(errOut, "patrol: nothing new since the last run")
			collideQuiet = true
		} else {
			notifyFailure(noNotify, errOut, "collide failed", runErr)
			patrolErr = fmt.Errorf("collide failed: %w", runErr)
			return withCode(1, "patrol: collide failed: %w", runErr)
		}
	}

	// The rotation is independent of what collide found: a quiet week still adds
	// one more observation round to the prune evidence ledger, and absence across
	// weeks is exactly what that evidence is made of. A week with no sessions at
	// all records nothing — audit refuses empty windows and the ledger stays as
	// it was, which is the honest outcome: no work happened, so nothing was learned.
	if auditCount > 0 {
		auditRotation(cmd, home, errOut, auditCount, days)
	}
	// Probation rules are measured by the ordinary audit pipeline, so after the
	// rotation the evidence may have earned transitions. Auto-resolved trials are
	// always worth one notification: a rollback means a rule hurt in production,
	// a promotion means a rule proved itself — the human audits outcomes here,
	// they never predicted anything.
	trialDigest := autoResolveTrials(home, errOut)
	// Consolidation and budget accounting run every patrol, quiet weeks
	// included: instruction load grows exactly when nothing else is happening,
	// because additions accumulate while collisions and verdicts come and go.
	healthDigest := ruleHealthPass(home, errOut)
	trialDigest = append(trialDigest, healthDigest...)
	if len(trialDigest) > 0 && !noNotify {
		body := "Trial rules resolved on evidence:\n" + strings.Join(trialDigest, "\n")
		if err := notifier().Send("Memory Collider: trial evidence in", notify.OneLine(body)); err != nil {
			fmt.Fprintf(errOut, "  warn: desktop notification failed: %v\n", err)
		}
	}
	if collideQuiet {
		if syncFailed != nil {
			notifyFailure(noNotify, errOut, "upstream sync failed", syncFailed)
		}
		patrolSucceeded = true
		return nil
	}

	reportPath, err := newestReport(home)
	if err != nil {
		patrolErr = err
		return withCode(1, "patrol: %v", err)
	}
	report, err := collide.LoadReport(reportPath)
	if err != nil {
		patrolErr = err
		return withCode(1, "patrol: %v", err)
	}
	if !report.HighValue() {
		fmt.Fprintf(errOut, "patrol: nothing worth interrupting for (%d verified, %d recurrence)\n",
			len(report.Accepted), len(report.Recurrences))
		if syncFailed != nil {
			notifyFailure(noNotify, errOut, "upstream sync failed", syncFailed)
		}
		patrolSucceeded = true
		return nil
	}
	if noNotify {
		fmt.Fprintf(errOut, "patrol: %d item(s) waiting in %s (notification suppressed)\n", len(report.Accepted), reportPath)
		patrolSucceeded = true
		return nil
	}
	title, body := patrolMessage(report, reportPath)
	if syncFailed != nil {
		body = notify.OneLine(body + " · upstream sync failed; results against stale snapshots")
	}
	if err := notifier().Send(title, body); err != nil {
		// The finding is already on disk. A notification that cannot be shown must
		// not turn a successful patrol into a failed one.
		fmt.Fprintf(errOut, "  warn: desktop notification failed: %v\n", err)
		fmt.Fprintf(errOut, "patrol: %d item(s) waiting in %s\n", len(report.Accepted), reportPath)
		patrolSucceeded = true
		return nil
	}
	fmt.Fprintf(errOut, "patrol: notified — %s\n", notify.OneLine(report.Summary()))
	patrolSucceeded = true
	return nil
}

// patrolPlan is what a dry run prints instead of doing the work: the same
// information a scheduler operator needs to see before trusting it.
type patrolPlan struct {
	DryRun        bool     `json:"dry_run"`
	WouldSync     int      `json:"would_sync"`
	Upstreams     []string `json:"upstreams"`
	ReportsDir    string   `json:"reports_dir"`
	ReportPattern string   `json:"report_pattern"`
	Report        string   `json:"report"`
	Collisions    int      `json:"collisions"`
	Recurrences   int      `json:"recurrences"`
	CollideArgs   []string `json:"collide_args"`
}

// printPatrolPlan says what the run would do and exits. The report name is a
// pattern, not a path: collide stamps the report when it writes it.
func printPatrolPlan(cmd *cobra.Command, home string, wouldSync []string, noSync bool, collideArgs []string, asJSON bool) error {
	plan := patrolPlan{
		DryRun:        true,
		WouldSync:     len(wouldSync),
		Upstreams:     jsonRows(wouldSync),
		ReportsDir:    filepath.Join(home, "reports"),
		ReportPattern: "collide-<UTC stamp>.json",
		CollideArgs:   jsonRows(collideArgs),
	}
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, plan)
	}
	switch {
	case noSync:
		fmt.Fprintln(out, "dry run: would skip sync (--no-sync)")
	case len(wouldSync) == 0:
		fmt.Fprintln(out, "dry run: no upstreams configured; would collide against the snapshots on disk")
	default:
		fmt.Fprintf(out, "dry run: would sync %d upstream(s): %s\n", len(wouldSync), strings.Join(wouldSync, ", "))
	}
	fmt.Fprintf(out, "  then run: collider %s\n", strings.Join(collideArgs, " "))
	fmt.Fprintf(out, "  then write %s/%s\n", plan.ReportsDir, plan.ReportPattern)
	fmt.Fprintln(out, "nothing was written; run without --dry-run to execute.")
	return nil
}

// auditRotation audits the least-recently-audited skills, one audit call each, so
// the verdict ledger thickens on a predictable cadence instead of only when someone
// remembers to run `collider audit`. The ledger itself is the rotation state: a skill
// with no rows has never been audited and goes first, and ties break alphabetically
// so two patrols never argue about order. Failures are warnings, not patrol
// failures — a patrol that collided fine must not go red because one skill's audit
// hit an empty window.
func auditRotation(cmd *cobra.Command, home string, errOut io.Writer, count, days int) {
	bases, err := skill.LoadBases(home)
	if err != nil {
		fmt.Fprintf(errOut, "  warn: audit rotation: load bases: %v\n", err)
		return
	}
	catalog, err := skill.AttachLocal(home, bases)
	if err != nil || len(catalog) == 0 {
		return
	}
	rows, err := audit.LoadLedger(home)
	if err != nil {
		fmt.Fprintf(errOut, "  warn: audit rotation: %v\n", err)
		return
	}
	lastAudit := map[string]time.Time{}
	for _, row := range rows {
		if ts, err := time.Parse(time.RFC3339, row.TS); err == nil {
			if ts.After(lastAudit[row.Skill]) {
				lastAudit[row.Skill] = ts
			}
		}
	}
	// The ledger alone cannot carry rotation state: a quiet target records
	// nothing, so ledger-only ordering leaves it at the front of the queue
	// forever and every patrol burns all its slots re-visiting the same
	// dormant surfaces. Visits are therefore tracked in their own file —
	// the measurement ledger stays pure evidence, and a visited-but-empty
	// target still rotates to the back.
	visits := loadRotationVisits(home)
	for key, ts := range visits {
		if ts.After(lastAudit[key]) {
			lastAudit[key] = ts
		}
	}
	type candidate struct {
		name    string
		last    time.Time
		project string // non-empty: audit this project's rules block instead of a skill
	}
	var candidates []candidate
	for _, sk := range catalog {
		candidates = append(candidates, candidate{name: sk.Name, last: lastAudit[sk.Name]})
	}
	// Projects join the same rotation pool: trial-adopted rules live in project
	// rules blocks, and a rotation that only measured skills would leave probation
	// evidence permanently starving. The pool stays one — least-recently-audited
	// first — so a quiet project cannot starve the skill sweep either.
	if cfg, _, cfgErr := loadConfig(cmd); cfgErr == nil {
		targets, _ := collectProjectTargets(cmd, cfg, home, projectAuditOptions{All: true})
		for _, target := range targets {
			candidates = append(candidates, candidate{
				name:    target.key,
				last:    lastAudit[target.key],
				project: target.root,
			})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].last.Equal(candidates[j].last) {
			return candidates[i].last.Before(candidates[j].last)
		}
		return candidates[i].name < candidates[j].name
	})
	if len(candidates) > count {
		candidates = candidates[:count]
	}
	var names []string
	for _, c := range candidates {
		names = append(names, c.name)
	}
	fmt.Fprintf(errOut, "patrol: audit rotation — %s\n", strings.Join(names, ", "))
	now := time.Now().UTC()
	for _, c := range candidates {
		visits[c.name] = now
		args := []string{"audit", "--days", fmt.Sprint(days)}
		if c.project != "" {
			args = append(args, "--project", c.project)
		} else {
			args = append(args, "--skill", c.name)
		}
		if err := runSubcommand(cmd, errOut, errOut, args...); err != nil {
			// An empty week is not a warning worth printing every time: audit
			// refuses empty windows and that is the common case in quiet periods.
			if strings.Contains(err.Error(), "no traces matched the filters") {
				fmt.Fprintf(errOut, "  audit %s: no sessions in the window; nothing recorded\n", c.name)
				// A quiet target must not starve the rest of the rotation:
				// different surfaces have different activity rhythms, and the
				// least-recently-audited sort puts the quiet ones first.
				continue
			}
			fmt.Fprintf(errOut, "  warn: audit %s: %v\n", c.name, err)
		}
	}
	saveRotationVisits(home, visits)
}

// Patrol success bookkeeping for --throttle-hours: one timestamp in one small
// file. It is ordering state, not evidence, so it stays out of every ledger.
func patrolSuccessPath(home string) string {
	return filepath.Join(home, "state", "last_patrol_success")
}

func lastPatrolSuccess(home string) (time.Time, bool) {
	data, err := os.ReadFile(patrolSuccessPath(home))
	if err != nil {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func recordPatrolSuccess(home string, ts time.Time) {
	_ = os.MkdirAll(filepath.Dir(patrolSuccessPath(home)), 0o700)
	_ = paths.WriteSecretFile(patrolSuccessPath(home), []byte(ts.UTC().Format(time.RFC3339)))
}

// Rotation visit state: one small JSON file beside the ledgers. Visits are
// not evidence — they only order the queue — so they do not belong in the
// verdict ledger that decide logic reads.
func rotationVisitsPath(home string) string {
	return filepath.Join(home, "state", "rotation_visits.json")
}

func loadRotationVisits(home string) map[string]time.Time {
	out := map[string]time.Time{}
	data, err := os.ReadFile(rotationVisitsPath(home))
	if err != nil {
		return out
	}
	var raw map[string]string
	if json.Unmarshal(data, &raw) != nil {
		return out
	}
	for key, ts := range raw {
		if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
			out[key] = parsed
		}
	}
	return out
}

func saveRotationVisits(home string, visits map[string]time.Time) {
	raw := map[string]string{}
	for key, ts := range visits {
		raw[key] = ts.UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(rotationVisitsPath(home)), 0o700)
	_ = paths.WriteSecretFile(rotationVisitsPath(home), data)
}

// notifyFailure posts the one notification a patrol must never stay silent about:
// the patrol itself broke. A patrol that only announces findings tells the operator
// nothing when it dies week after week — the exact failure mode the whole system
// exists to catch. Failure to show the notification is a warning, never fatal.
// recordPatrolFailure appends a failed patrol to the same log the scheduler writes.
//
// patrol never wrote its own log: it printed to stderr and relied on the caller's
// redirect, which only exists when launchd (or crontab, or the task scheduler) started
// it. A manual run, a diagnostic re-run, or a `collider patrol` from a terminal left no
// trace at all — and the failure notification told the reader to "see reports/patrol.log"
// for a line that was never written. Success reached the log; failure did not, which is
// the one case anyone needs the log for.
//
// Best-effort by design: a log that cannot be written must not turn a patrol failure
// into a different failure, so this reports and continues.
func recordPatrolFailure(home string, cause error) {
	dir := filepath.Join(home, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "patrol.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	stamp := time.Now().UTC().Format(time.RFC3339)
	fmt.Fprintf(f, "%s patrol failed: %v\n", stamp, notify.OneLine(cause.Error()))
}

func notifyFailure(noNotify bool, errOut io.Writer, what string, cause error) {
	if noNotify {
		return
	}
	body := fmt.Sprintf("%s: %v — see reports/patrol.log or rerun `collider patrol` in a terminal", what, cause)
	if err := notifier().Send("Memory Collider patrol needs attention", notify.OneLine(body)); err != nil {
		fmt.Fprintf(errOut, "  warn: failure notification itself failed: %v\n", err)
	}
}

// patrolMessage builds the pair of strings the notifier posts.
func patrolMessage(report collide.Report, reportPath string) (string, string) {
	title := fmt.Sprintf("Memory Collider: %d collision(s) to review", len(report.Accepted))
	if len(report.Accepted) == 0 {
		title = fmt.Sprintf("Memory Collider: %d guardrail(s) regressed", len(report.Recurrences))
	}
	var lines []string
	for _, item := range report.Accepted {
		lines = append(lines, fmt.Sprintf("%s / %s (%d%%)", item.SkillName, item.CollisionType, int(item.Confidence*100)))
	}
	for _, rec := range report.Recurrences {
		lines = append(lines, fmt.Sprintf("%s came back after %d day(s)", rec.Skill, rec.Days))
	}
	// The absolute path, not the base name: `collider apply <name>` only resolves a name
	// inside reports/ when it has no extension, so the stamped file name it used to
	// print was a command that always failed with "no such file".
	lines = append(lines, "review: collider apply "+reportPath)
	return title, notify.OneLine(strings.Join(lines, " · "))
}

// isNothingNew reports whether the collide run stopped for the two quiet
// outcomes an unattended patrol must treat as a normal week, not a failure:
// the watermark already covered every candidate, or the window simply has no
// sessions yet — a week without agent work is not an error worth logging as
// one, and a scheduler that mails on non-zero exit would cry wolf weekly.
func isNothingNew(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "nothing new") ||
		strings.Contains(err.Error(), "no traces matched the filters")
}

// runSubcommand executes one of this CLI's own subcommands, sharing the parent's
// stdout/stderr and context so a scheduler sees one coherent log. Building the
// command instead of duplicating its body is what keeps `patrol` and `collide`
// from drifting apart.
func runSubcommand(cmd *cobra.Command, out, errOut io.Writer, args ...string) error {
	root := NewRootCmd()
	root.SetOut(out)
	root.SetErr(errOut)
	root.SetArgs(args)
	if home, err := cmd.Flags().GetString("home"); err == nil && home != "" {
		root.PersistentFlags().Set("home", home)
	}
	root.SetContext(cmd.Context())
	return root.Execute()
}
