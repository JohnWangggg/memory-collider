package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
	"github.com/johnwangggg/memory-collider/internal/trial"
	"github.com/johnwangggg/memory-collider/internal/watermark"
)

func newCollideCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "collide",
		Short: "Screen traces, extract friction, collide with upstream skills, verify patches",
		Long: "Run Stage 0 (friction screen) -> Stage 1 (extract clusters) -> Stage 2 (collide\n" +
			"with recalled skills) -> Stage 2.5 (gatekeeper: types, citations, patch\n" +
			"applicability, preserve markers, budgets). Nothing is written to a target;\n" +
			"the report is reviewed first and applied with `collider apply`.",
		RunE: runCollide,
	}
	cmd.Flags().Int("days", 7, "only threads created within N days (0 = no limit)")
	cmd.Flags().String("space", "", "read only this Nowledge Mem space (skips the local adapters)")
	cmd.Flags().String("thread", "", "collide one thread id, reading only the adapter that can hold it")
	cmd.Flags().String("session", "", "collide a Claude Code JSONL session file")
	cmd.Flags().String("project", "", "only collide threads whose working directory is inside this project")
	cmd.Flags().String("source", "", "only read these sources: nowledge_mem, claude_code, opencode, cursor, devin, omp (comma separated); a Nowledge Mem source tag such as omp also works")
	cmd.Flags().Int("limit", 20, "max threads to read per source")
	cmd.Flags().Int("max-traces", 5, "max selected threads to replay into the model")
	cmd.Flags().Int("replay", 80, "messages per selected thread for the replay window")
	cmd.Flags().Bool("stage1-only", false, "stop after friction clusters and save the checkpoint for --from-stage1")
	cmd.Flags().String("from-stage1", "", "reuse a --stage1-only checkpoint instead of running Stage 1 (L4 manual audit)")
	cmd.Flags().Bool("dry-run", false, "estimate threads, tokens and cost without calling a gateway")
	cmd.Flags().Bool("inspect-redaction", false, "print the masked payload Stage 1 would send, then exit (L4 audit)")
	cmd.Flags().Bool("all", false, "re-read threads the watermark already consumed")
	cmd.Flags().Bool("debug-unsafe", false, "print request bodies to stderr (the only way conversation text reaches a log)")
	cmd.Flags().Int("trace-window", 600, "newest N messages read from each thread (0 = the whole thread)")
	cmd.Flags().Bool("json", false, "emit the full report as JSON")
	return cmd
}

func runCollide(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	days, _ := flags.GetInt("days")
	space, _ := flags.GetString("space")
	threadID, _ := flags.GetString("thread")
	session, _ := flags.GetString("session")
	projectPath, _ := flags.GetString("project")
	source, _ := flags.GetString("source")
	limit, _ := flags.GetInt("limit")
	maxTraces, _ := flags.GetInt("max-traces")
	replay, _ := flags.GetInt("replay")
	stage1Only, _ := flags.GetBool("stage1-only")
	fromStage1, _ := flags.GetString("from-stage1")
	dryRun, _ := flags.GetBool("dry-run")
	allThreads, _ := flags.GetBool("all")
	debugUnsafe, _ := flags.GetBool("debug-unsafe")
	traceWindow, _ := flags.GetInt("trace-window")
	inspect, _ := flags.GetBool("inspect-redaction")
	asJSON, _ := flags.GetBool("json")

	traceGW, ok := cfg.Gateways[cfg.Routing.TraceExtractor]
	if !ok {
		return withCode(2, "routing.trace_extractor names unknown gateway %q", cfg.Routing.TraceExtractor)
	}
	collideGW, ok := cfg.Gateways[cfg.Routing.CollisionEngine]
	if !ok {
		return withCode(2, "routing.collision_engine names unknown gateway %q", cfg.Routing.CollisionEngine)
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// The project scope is resolved before the read, not after it: a project that
	// declares its Mem spaces must not page the other spaces first and throw the
	// results away. Narrowing the read is the only place the declaration can
	// actually protect anything.
	filter, err := newProjectFilter(cfg, projectPath)
	if err != nil {
		return withCode(2, "project filter: %v", err)
	}
	if problem := projectSpaceProblem(cfg, filter.spaces); problem != "" {
		return withCode(2, "%s", problem)
	}

	var threads []trace.Thread
	switch {
	case fromStage1 != "":
		// The checkpoint carries the clusters and every thread they quote. Reaching
		// back into the trace source would re-read conversations the reviewer has
		// already approved, and would fail whenever that source is down.
	case session != "":
		thread, err := trace.LoadClaudeCodeJSONL(session)
		if err != nil {
			return withCode(2, "%v", err)
		}
		threads = []trace.Thread{thread}
		// The same session usually exists in Nowledge Mem too (an `omp-<uuid>` or
		// `cursor-<uuid>` thread). Loading both and folding them is the cross-source
		// path FR-2 requires: Mem supplies the Space, the JSONL supplies is_error.
		if cfg.LocalSources.NowledgeMem.Enabled {
			if mirrored := mirroredThreads(ctx, cmd, cfg, thread); len(mirrored) > 0 {
				threads = append(threads, mirrored...)
			}
		}
	default:
		loaded, readErr := readTraces(ctx, cmd, cfg, traceRead{
			Source:        source,
			Space:         space,
			ProjectSpaces: filter.spaces,
			ThreadID:      threadID,
			Days:          days,
			Limit:         limit,
			Window:        traceWindow,
		})
		if readErr != nil {
			return readErr
		}
		threads = loaded
	}
	fromCheckpoint := fromStage1 != ""

	// E4b evidence is independent of the thread window: a violation adjudicated
	// by audit remains actionable after the thread itself was consumed by the
	// watermark. Load it before the quiet exits so "nothing new" cannot suppress
	// the one rewrite the outcome lifecycle exists to demand. Both logs fail
	// closed when corrupt because they are now evidence inputs, not decoration.
	auditRows, err := audit.LoadLedger(home)
	if err != nil {
		return withCode(2, "%v", err)
	}
	violationRows, err := audit.LoadViolations(home)
	if err != nil {
		return withCode(2, "%v", err)
	}
	violationRows = audit.ResolveViolationRuleTexts(violationRows, auditRows)
	violationFeedbackPending := !fromCheckpoint && len(violationRows) > 0

	if !fromCheckpoint && len(threads) == 0 && !violationFeedbackPending {
		if threadID != "" {
			return withCode(2, "thread %s: no enabled source returned it", threadID)
		}
		return withCode(2, "no traces matched the filters")
	}
	// Dedupe runs before the project filter on purpose: a Nowledge Mem copy carries
	// the Space but no working directory, while the local copy carries the directory
	// but only `default` as its Space. Filtering first would drop the Mem copy for
	// having no path, and the merged thread would then lose the Space it was filed
	// under — which is the one field the privacy gate acts on.
	threads, dedupeNotes := trace.Dedupe(threads)
	if filter.active() {
		before := len(threads)
		threads, err = applyProjectFilter(threads, filter)
		if err != nil {
			return withCode(0, "%v", err)
		}
		if before != len(threads) {
			fmt.Fprintf(cmd.ErrOrStderr(), "  project filter %s: %d of %d thread(s) kept\n", filter.describe(), len(threads), before)
		}
	}
	// 需求 §4.4: a sliding --days window re-reads the same conversations every week.
	// The watermark is what makes a weekly patrol cheap; --all re-reads on purpose.
	watermarks, err := watermark.Load(home)
	if err != nil {
		return withCode(2, "%v", err)
	}
	if !allThreads && !fromCheckpoint {
		kept := threads[:0]
		skipped := 0
		for _, thread := range threads {
			if _, fresh := watermarks.Consumed(thread); fresh {
				kept = append(kept, thread)
			} else {
				skipped++
			}
		}
		threads = kept
		if skipped > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d thread(s) already consumed; --all re-reads them\n", skipped)
		}
		if len(threads) == 0 && !violationFeedbackPending {
			return withCode(0, "nothing new: every candidate thread is already consumed")
		}
	}
	if len(dedupeNotes) > 0 {
		for _, note := range dedupeNotes {
			fmt.Fprintf(cmd.ErrOrStderr(), "  deduped %s into %s (%s)\n", note.Merged, note.Kept, note.Reason)
		}
	}

	bases, err := skill.LoadBases(home)
	if err != nil {
		return withCode(2, "load base snapshots: %v", err)
	}
	catalog, err := skill.AttachLocal(home, bases)
	if err != nil {
		return withCode(2, "load canonical skills: %v", err)
	}
	if len(catalog) == 0 && !inspect {
		// --inspect-redaction audits what would leave the machine; it needs no skills,
		// and demanding a synced upstream first would block the audit that is supposed
		// to happen before anything is subscribed.
		return withCode(2, "skill catalog is empty: run `collider sync` after subscribing upstreams")
	}

	runner := collide.NewRunner(traceGW, collideGW, cfg)
	// The ledger is asked before Stage 2 spends a call, not only after it. Only a
	// global decision can mute a skill here: a project-scoped ignore speaks for one
	// directory, and Stage 2 has not picked a project yet.
	runner.Options.Suppressed = reviewMute(home, catalog)
	// A guardrail that failed to hold is the one piece of history Stage 2 needs:
	// it turns "add another rule" into "the rule was not the problem".
	runner.Options.Recurred = recurrenceNotes(home)
	// The audit ledger is the other piece: several independent observations of
	// absence are the multi-sample evidence a prune cannot get from one collision
	// corpus. A missing ledger is the normal first-run case; a corrupt one fails
	// closed because guessing at observation history is how protective rules die.
	unobserved := audit.NoiseByLowerSkill(audit.UnobservedNoise(auditRows, 2, 7))
	for _, entry := range catalog {
		if entry.DisableModelInvocation {
			delete(unobserved, strings.ToLower(entry.Name))
		}
	}
	runner.Options.Unobserved = unobserved
	runner.Options.Violations = violationRows
	runner.Options.MaxTraces = maxTraces
	runner.Options.ReplayMessages = replay
	runner.Options.Stage1Only = stage1Only
	runner.Options.FromStage1 = fromStage1
	for _, project := range cfg.Scopes.Projects {
		scope := config.ScopeForProject(project.ID)
		runner.Options.Projects = append(runner.Options.Projects, scope)
		runner.Options.ProjectRoots = append(runner.Options.ProjectRoots, collide.ProjectRoot{Scope: scope, Root: project.Root})
	}
	// 设计规格 §11: cross-project promotion evidence comes from every project collider
	// knows about — the configured registry plus any project a rule was ever
	// applied into. The history half exists because a project need not be
	// configured for friction in it to have produced a rule before.
	runner.Options.GlobalRulesPath = cfg.GlobalRulesPath()
	seen := map[string]bool{}
	for _, entry := range runner.Options.ProjectRoots {
		seen[filepath.Clean(config.ExpandPath(entry.Root))] = true
	}
	for _, root := range historicalRuleRoots(home, cfg.GlobalRulesPath()) {
		clean := filepath.Clean(root)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		// No scope id: these roots were never registered, and inventing one
		// would let a proposal claim a scope the config never declared.
		runner.Options.ProjectRoots = append(runner.Options.ProjectRoots, collide.ProjectRoot{Root: root})
	}
	spaces, redactErr := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if redactErr != nil {
		return withCode(2, "redaction dictionary: %v", redactErr)
	}
	engine := spaces.Global()
	runner.Redactor = engine
	runner.Redactors = spaces
	if debugUnsafe {
		// The one sanctioned way conversation text reaches a log (设计规格:498). The
		// bodies are dumped after masking, which is why the warning says "may".
		fmt.Fprintln(cmd.ErrOrStderr(), "WARNING: --debug-unsafe prints request bodies to stderr. They are masked by L1/L2 but may still contain sensitive detail; do not paste them into a bug report.")
		runner.SetDebugWriter(cmd.ErrOrStderr())
	}
	// Stage 1 is a network call that can take a minute; a silent wait reads as a hang.
	if isTerminal(cmd) && !asJSON {
		runner.SetProgress(func(stage string) {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", stage)
		})
	}
	if cfg.Routing.Budgets.MinConfidence > 0 {
		runner.Options.MinConfidence = cfg.Routing.Budgets.MinConfidence
	}
	if cfg.Routing.Budgets.MaxSuggestionsPerReport > 0 {
		runner.Options.MaxSuggestions = cfg.Routing.Budgets.MaxSuggestionsPerReport
	}

	var withheldProjects []collide.WithheldProject
	// FR-3 L3 新项目首检: a project seen for the first time is not sent to a remote
	// gateway until a human says what it is. It runs before --dry-run, because a plan
	// for a transfer that is not allowed is a misleading answer.
	//
	// --inspect-redaction is the exception, and only because it sends nothing: L4
	// exists so a human can read the masked text before deciding, and blocking the
	// audit on the decision it informs would leave them confirming blind.
	if !inspect {
		// Both gateways, not just the collision engine: Stage 1 sends the threads and
		// their project hints, so a remote extractor with a local Stage 2 still moves
		// the project name off the machine.
		settleWithheld, err := settleProjects(cmd, home, threads, traceGW, collideGW)
		if err != nil {
			return err
		}
		// Confirmed-local threads never leave the machine. They are dropped here —
		// before the dry-run estimate, before the watermark, before one byte of
		// pipeline — because everything downstream of this line is something a
		// remote gateway can see, and an estimate that counts them is already a
		// misleading answer.
		var settleList []collide.WithheldProject
		threads, settleList = filterWithheldThreads(cmd, threads, settleWithheld)
		withheldProjects = settleList
		if fromStage1 != "" {
			// A resumed run has no threads to read hints from: the clusters on disk are
			// the only record of which projects Stage 2 is about to receive.
			clusters, err := collide.LoadStage1Checkpoint(fromStage1)
			if err != nil {
				return withCode(2, "%v", err)
			}
			cpWithheld, err := settleCheckpointProjects(cmd, home, clusters, collideGW)
			if err != nil {
				return err
			}
			// The checkpoint is re-read inside the engine, so the lock has to travel
			// as a decision: filtering the slice here would be dropped on the floor
			// and the confirmed-local clusters would reach Stage 2 anyway.
			runner.Options.WithheldProjects = cpWithheld
		}
	}

	if inspect {
		// L4: a human reads exactly what would leave the machine, after L1/L2 masking,
		// before a single byte is sent. No gateway, no file write.
		preview := collide.PreviewRedaction(threads, runner.Options, engine)
		if asJSON {
			payload := map[string]any{"layout": "inspect-redaction", "threads": preview}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(payload)
		}
		printRedactionPreview(cmd, preview)
		return nil
	}

	if dryRun {
		// 需求 §6.3: --dry-run 输出待处理会话数、预计 Stage 1/2 Token 与费用. Running the
		// pipeline first and then not writing would have already paid for the answer.
		var known []collide.Cluster
		if fromStage1 != "" {
			known, err = collide.LoadStage1Checkpoint(fromStage1)
			if err != nil {
				return withCode(2, "%v", err)
			}
		} else {
			known = nil
		}
		estimate, err := collide.Preflight(threads, catalog, runner.Options, engine, traceGW, collideGW, known)
		if err != nil {
			return withCode(1, "estimate: %v", err)
		}
		if asJSON {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(estimate)
		}
		printEstimate(cmd, estimate)
		return nil
	}

	// FR-2 step 4: the rulings a human already settled travel with the run so Stage 2
	// does not reopen them, and the gatekeeper can refuse a patch that erases one.
	// A stage-1-only run never reaches Stage 2, so it spends no Mem call on them.
	// Steps 1–3 are read even for a stage-1-only run: they are what makes the
	// extractor able to tell a deviation from a space's own standing instructions.
	runSpace := spaceOrDefault(space)
	if space == "" && len(cfg.LocalSources.NowledgeMem.Spaces) > 0 {
		// The trace read spans every configured space; the run itself still needs
		// one, and the first configured space is the install's home Space.
		runSpace = cfg.LocalSources.NowledgeMem.Spaces[0]
	}
	briefing, rulings := readMemPipeline(cmd, cfg, runSpace, briefingQuery(threads), days)
	runner.Options.Briefing = briefing
	if !stage1Only {
		runner.Options.Constraints = rulings
	}

	report, err := runner.Run(ctx, threads, catalog, runSpace, collideGW.Model)
	report.Dedupe = dedupeNotes
	// Both halves matter on a resume: the engine withheld the checkpoint's clusters
	// and this side withheld the threads, and each is the size of a blind spot.
	report.WithheldLocalProjects = append(withheldProjects, report.WithheldLocalProjects...)
	if err == nil {
		// Applying the review ledger here, not inside the gatekeeper, keeps the
		// gatekeeper a pure function of the model output: it verifies claims, the
		// ledger remembers the human. Everything it withholds is named in the
		// report so a silent absence can never look like a clean run.
		if recurrences, recErr := detectRecurrences(home, report); recErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: recurrence check skipped: %v\n", recErr)
		} else {
			report.Recurrences = recurrences
		}
		if _, ledgerErr := suppressReviewed(home, &report); ledgerErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: review ledger ignored: %v\n", ledgerErr)
		} else if withheld := len(report.SuppressedByReview); withheld > 0 {
			// Counted from the report, not from what this call removed: the ledger
			// now answers before Stage 2 spends a call, so most of what it withholds
			// never reaches the accepted list this function prunes.
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d collision(s) withheld by an earlier review decision; `collider ignore --list` shows them\n", withheld)
		}
	}
	if err != nil {
		// Stage 1 is the expensive half. If Stage 2 fails or the user hit Ctrl+C,
		// the clusters are already paid for and must not evaporate: keep the
		// checkpoint and say where it is, then report the failure.
		if len(report.Clusters) > 0 && fromStage1 == "" {
			if checkpoint, saveErr := writeStage1Checkpoint(home, report, threads); saveErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "  warn: could not keep the stage 1 checkpoint: %v\n", saveErr)
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "  stage 1 checkpoint kept: %s\n  resume with: collider collide --from-stage1 %s\n", checkpoint, checkpoint)
			}
		}
		return withCode(1, "%v", err)
	}

	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		printReport(cmd, report)
	}

	if stage1Only {
		checkpoint, err := writeStage1Checkpoint(home, report, threads)
		if err != nil {
			return withCode(1, "checkpoint: %v", err)
		}
		if !asJSON {
			fmt.Fprintf(cmd.OutOrStdout(), "\nstage 1 checkpoint: %s\n"+
				"review it, then finish with: collider collide --from-stage1 %s\n", checkpoint, checkpoint)
			fmt.Fprintln(cmd.OutOrStdout(), "nothing was sent to the collision engine.")
		}
		return nil
	}
	if fromCheckpoint {
		if err := resumeWatermarks(home, fromStage1); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: watermarks: %v\n", err)
		}
	}
	path, markdown, err := collide.WriteReportWithMarkdown(home, "", report)
	if err != nil {
		return err
	}
	if !asJSON {
		fmt.Fprintf(cmd.OutOrStdout(), "\nreport: %s\n", path)
		if markdown != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "   read: %s\n", markdown)
		}
	}
	if err := appendLedger(home, report); err != nil {
		return withCode(1, "decision ledger: %v", err)
	}
	// Record progress only after the report exists: a run that crashed mid-Stage-2
	// must not make next week skip the thread it never finished reading.
	for _, thread := range threads {
		watermarks.Record(thread, filepath.Base(path))
	}
	if err := watermarks.Save(); err != nil {
		return withCode(1, "watermarks: %v", err)
	}
	return nil
}

// writeStage1Checkpoint is the L4 audit artifact: the redacted clusters, and only
// the clusters, so a human can read exactly what Stage 2 is about to receive.
func writeStage1Checkpoint(home string, report collide.Report, consumed []trace.Thread) (string, error) {
	dir := filepath.Join(home, "cache", "stage1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("stage1-%s.json", time.Now().UTC().Format("20060102T150405Z"))
	path := filepath.Join(dir, name)
	records := make([]map[string]any, 0, len(consumed))
	for _, thread := range consumed {
		records = append(records, map[string]any{
			"thread_id":          thread.ID,
			"source":             thread.Source,
			"space_id":           thread.SpaceID,
			"last_message_index": lastMessageIndex(thread),
		})
	}
	// A nil slice marshals to null, which the loader cannot tell apart from a
	// truncated file. An empty run still wrote a checkpoint, so it says so.
	clusters := report.Clusters
	if clusters == nil {
		clusters = []collide.Cluster{}
	}
	payload := map[string]any{
		"version":    "1",
		"generated":  report.GeneratedAt,
		"model":      report.Model,
		"redactions": report.Redactions,
		"clusters":   clusters,
		// What Stage 1 consumed, so the resume can advance the watermark without
		// re-reading the trace source it was written to avoid.
		"consumed": records,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	if err := paths.WriteSecretFile(path, append(raw, '\n')); err != nil {
		return "", err
	}
	return path, nil
}

func spaceOrDefault(space string) string {
	if space == "" {
		return "default"
	}
	return space
}

func printReport(cmd *cobra.Command, report collide.Report) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Screened %d thread(s) -> %d selected; tokens scanned %d, sent %d\n",
		report.Screened, report.Selected, report.TokensScanned, report.TokensSent)
	if report.Redactions.Total() > 0 {
		fmt.Fprintf(out, "\nRedactions: secrets %d, network %d, entropy %d, custom %d\n",
			report.Redactions.Secrets, report.Redactions.Network, report.Redactions.Entropy, report.Redactions.CustomTerm)
	}
	if len(report.Clusters) > 0 {
		fmt.Fprintf(out, "\nFriction clusters (%d):\n", len(report.Clusters))
		for _, cluster := range report.Clusters {
			skillHint := cluster.SkillHint
			if skillHint == "" {
				skillHint = "-"
			}
			fmt.Fprintf(out, "  %-10s %-20s %-24s %d evidence\n",
				cluster.ClusterID, cluster.FrictionCategory, skillHint, len(cluster.Evidences))
		}
	}
	if len(report.Recalled) > 0 && len(report.Clusters) > 0 {
		fmt.Fprintf(out, "\nRecalled skills: %s\n", strings.Join(report.Recalled, ", "))
	}
	if len(report.Accepted) > 0 {
		fmt.Fprintf(out, "\nAccepted collisions (%d):\n", len(report.Accepted))
		for _, item := range report.Accepted {
			fmt.Fprintf(out, "  %-28s %-19s %.2f  tokens %d\n", item.SkillName, item.CollisionType, item.Confidence, item.TokensAfter)
			if item.Rationale != "" {
				fmt.Fprintf(out, "      %s\n", item.Rationale)
			}
			for _, warning := range item.Warnings {
				fmt.Fprintf(out, "      warn: %s\n", warning)
			}
		}
		for _, item := range report.Accepted {
			if item.Diff == "" {
				continue
			}
			fmt.Fprintf(out, "\n--- %s ---\n%s", item.SkillName, item.Diff)
		}
	}
	if len(report.Rejected) > 0 {
		fmt.Fprintf(out, "\nRejected by gatekeeper (%d):\n", len(report.Rejected))
		for _, item := range report.Rejected {
			fmt.Fprintf(out, "  %-28s %-19s %s\n", item.SkillName, item.CollisionType, strings.Join(item.Reasons, "; "))
		}
	}
	if report.SuppressedByCap > 0 {
		fmt.Fprintf(out, "\nSuppressed by max_suggestions: %d\n", report.SuppressedByCap)
	}
	for _, item := range report.SuppressedByReview {
		fmt.Fprintf(out, "Withheld %s / %s (%.2f): %s\n", item.Skill, item.CollisionType, item.Confidence, item.Reason)
	}
	for _, item := range report.Recurrences {
		fmt.Fprintf(out, "Recurrence %s / %s: applied %s, friction returned after %d day(s) in %d thread(s)\n",
			item.Skill, item.CollisionType, shortDate(item.AppliedAt), item.Days, len(item.Threads))
	}
	for _, warning := range report.Warnings {
		fmt.Fprintf(out, "  warn: %s\n", warning)
	}
	if report.Usage.Calls > 0 {
		cost := "unknown"
		if report.Usage.CostKnown {
			cost = fmt.Sprintf("$%.4f", report.Usage.CostUSD)
		}
		fmt.Fprintf(out, "\nGateway calls %d (retries %d, repairs %d), tokens in/out %d/%d, cost %s\n",
			report.Usage.Calls, report.Usage.Retries, report.Usage.Repairs, report.Usage.InTokens, report.Usage.OutTokens, cost)
	}
}

// appendLedger records one line per run so `collider history` can explain why a skill
// changed without re-running a model.
func appendLedger(home string, report collide.Report) error {
	dir := filepath.Join(home, "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "decisions.jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()

	names := make([]string, 0, len(report.Accepted))
	for _, item := range report.Accepted {
		names = append(names, item.SkillName+":"+item.CollisionType)
	}
	sort.Strings(names)
	entry := map[string]any{
		"at":       report.GeneratedAt,
		"model":    report.Model,
		"accepted": names,
		"rejected": len(report.Rejected),
		"screened": report.Screened,
		"selected": report.Selected,
		"layout":   report.Layout,
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// mirroredThreads finds the Nowledge Mem copy of a local session so the two can be
// folded. It asks for the two ids Nowledge Mem derives from a session UUID instead of
// listing every thread: a 2600-message thread costs seconds to page, and this path
// runs on every `collider collide --session`.
//
// A missing mirror is not an error. The local JSONL alone is a complete trace, and
// refusing to run because a mirror is absent would make Mem's availability a hard
// dependency of the whole command.
func mirroredThreads(ctx context.Context, cmd *cobra.Command, cfg *config.Config, local trace.Thread) []trace.Thread {
	key := trace.CanonicalSessionKey(local)
	uuid := strings.TrimPrefix(key, "session:")
	if !strings.HasPrefix(key, "session:") {
		return nil
	}
	var mirrored []trace.Thread
	var failures []string
	for _, prefix := range []string{"omp", "cursor", "alma", "grok"} {
		loaded, err := trace.Load(ctx, trace.NmemOptions{
			ThreadID: prefix + "-" + uuid,
			MCPURL:   cfg.LocalSources.NowledgeMem.MCPURL,
			APIURL:   cfg.LocalSources.NowledgeMem.MCPURL,
		})
		if err != nil {
			failures = append(failures, prefix)
			continue
		}
		if len(loaded) > 0 && trace.CanonicalSessionKey(loaded[0]) == key {
			mirrored = append(mirrored, loaded[0])
		}
	}
	if len(mirrored) == 0 && len(failures) == 4 {
		fmt.Fprintf(cmd.ErrOrStderr(), "  note: Nowledge Mem mirror not reachable; using the local session only\n")
	}
	return mirrored
}

// printEstimate renders the preflight before any token is spent.
func printEstimate(cmd *cobra.Command, estimate collide.Estimate) {
	out := cmd.OutOrStdout()
	if estimate.Stage1.InTokens == 0 && estimate.Stage2.InTokens == 0 {
		fmt.Fprintf(out, "Dry run: %d thread(s) screened, %d selected; %d token(s) read locally\n", estimate.Screened, estimate.Selected, estimate.TokensScanned)
		for _, note := range estimate.Notes {
			fmt.Fprintf(out, "  %s\n", note)
		}
		return
	}
	if estimate.Selected > 0 {
		fmt.Fprintf(out, "Dry run: %d thread(s) screened, %d selected; %d token(s) read locally\n", estimate.Screened, estimate.Selected, estimate.TokensScanned)
	} else {
		fmt.Fprintln(out, "Dry run: resuming from a reviewed stage 1 checkpoint")
	}
	fmt.Fprintln(out, "")
	fmt.Fprintf(out, "  %-8s %-28s %10s %10s %10s\n", "stage", "gateway/model", "in", "out", "usd")
	for _, row := range []struct {
		name  string
		stage collide.StageEstimate
	}{
		{"stage 1", estimate.Stage1},
		{"stage 2", estimate.Stage2},
		{"total", estimate.Total},
	} {
		bound := ""
		if row.stage.UpperBound {
			bound = " (bound)"
		}
		model := row.stage.Model
		if len(model) > 28 {
			model = model[:27] + "…"
		}
		cost := "unknown"
		if row.stage.CostKnown {
			cost = fmt.Sprintf("%.4f", row.stage.TotalUSD)
		}
		fmt.Fprintf(out, "  %-8s %-28s %10d %10d %10s%s\n", row.name, model, row.stage.InTokens, row.stage.OutTokens, cost, bound)
	}
	for _, note := range estimate.Notes {
		fmt.Fprintf(out, "  note: %s\n", note)
	}
	fmt.Fprintln(out, "nothing was sent; run without --dry-run to execute.")
}

// printRedactionPreview shows one line per message so a reviewer can spot a leak the
// pattern engine missed; the full body is printed, not a summary, because the point is
// reading it.
func printRedactionPreview(cmd *cobra.Command, preview []collide.RedactedThread) {
	out := cmd.OutOrStdout()
	if len(preview) == 0 {
		fmt.Fprintln(out, "Nothing to inspect: no thread passed the friction screen.")
		return
	}
	total := 0
	var stats struct{ secrets, network, entropy, custom int }
	for _, thread := range preview {
		fmt.Fprintf(out, "\n%s  (%s, space %s, %d message(s))\n", thread.ThreadID, thread.Source, thread.SpaceID, len(thread.Messages))
		for _, msg := range thread.Messages {
			tool := ""
			if msg.ToolName != "" {
				tool = " tool=" + msg.ToolName
			}
			if msg.IsError {
				tool += " is_error=true"
			}
			fmt.Fprintf(out, "  [%d] %s%s\n", msg.Index, msg.Role, tool)
			for _, line := range strings.Split(strings.TrimRight(msg.Content, "\n"), "\n") {
				fmt.Fprintf(out, "      %s\n", line)
			}
		}
		fmt.Fprintf(out, "  redactions: secrets %d, network %d, entropy %d, custom %d\n",
			thread.Stats.Secrets, thread.Stats.Network, thread.Stats.Entropy, thread.Stats.CustomTerm)
		stats.secrets += thread.Stats.Secrets
		stats.network += thread.Stats.Network
		stats.entropy += thread.Stats.Entropy
		stats.custom += thread.Stats.CustomTerm
		total += len(thread.Messages)
	}
	fmt.Fprintf(out, "\n%d thread(s), %d message(s) would leave this machine after masking (%d secret, %d network, %d entropy, %d custom).\n",
		len(preview), total, stats.secrets, stats.network, stats.entropy, stats.custom)
	if total > 0 && stats.secrets+stats.network+stats.entropy+stats.custom == 0 {
		fmt.Fprintln(out, "No masking applied: confirm these bodies carry no secrets before sending them to a remote gateway.")
	}
}

// lastMessageIndex is the highest message index in a thread, which is the watermark
// the resume path records.
func lastMessageIndex(thread trace.Thread) int {
	last := 0
	for _, msg := range thread.Messages {
		if msg.Index > last {
			last = msg.Index
		}
	}
	return last
}

// sourceSelection says which trajectory families a run reads. `--source` used to
// mean "a Nowledge Mem source tag"; with four adapters it also names the family,
// so a reviewer can re-read only the SQLite stores after a store-side change.
type sourceSelection struct {
	nowledgeMem bool
	claudeCode  bool
	openCode    bool
	cursorStore bool
	devinStore  bool
	ompStore    bool
	memSource   string
}

// parseSources accepts a comma separated mix of families and Mem source tags.
// An unrecognised token is a Mem source tag: `--source omp` must keep meaning
// what it always meant.
func parseSources(raw string) sourceSelection {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return sourceSelection{nowledgeMem: true, claudeCode: true, openCode: true, cursorStore: true, devinStore: true, ompStore: true}
	}
	selection := sourceSelection{}
	for _, token := range strings.Split(raw, ",") {
		switch strings.ToLower(strings.TrimSpace(token)) {
		case "":
			continue
		case "nowledge_mem", "mem":
			selection.nowledgeMem = true
		case "claude_code", "claude":
			selection.claudeCode = true
		case "opencode":
			selection.openCode = true
		case "devin":
			selection.devinStore = true
		case "omp":
			// `omp` is both a Mem source tag and a local store, the same shape of
			// overlap as `cursor`: selecting it reads both, because the reviewer
			// asking for omp work wants all of it.
			selection.ompStore = true
			selection.nowledgeMem = true
			if selection.memSource == "" {
				selection.memSource = "omp"
			}
		case "cursor":
			// `cursor` is both a Mem source tag and a local store. Selecting it
			// reads both, because the reviewer asking for Cursor work wants all
			// of it; excluding Mis a `--source omp` away.
			selection.cursorStore = true
			selection.nowledgeMem = true
			if selection.memSource == "" {
				selection.memSource = "cursor"
			}
		default:
			selection.nowledgeMem = true
			selection.memSource = strings.TrimSpace(token)
		}
	}
	return selection
}

// traceRead is the narrowed form of the collide flags a trace read needs.
// Keeping the narrowing here rather than in runCollide lets it be tested
// without a skill catalog or a reachable gateway.
type traceRead struct {
	Source string
	Space  string
	// ProjectSpaces are the Mem spaces the selected project scope declares. They
	// narrow the read; the flag still wins.
	ProjectSpaces []string
	ThreadID      string
	Days          int
	Limit         int
	Window        int
}

// readTraces reads the enabled adapters. A thread id or a space narrows the
// read itself: a filter applied after the fact still pays for every page.
func readTraces(ctx context.Context, cmd *cobra.Command, cfg *config.Config, read traceRead) ([]trace.Thread, error) {
	var threads []trace.Thread
	selection := parseSources(read.Source)
	if read.ThreadID != "" {
		// A named thread is the narrowest query the tool has. Paging every
		// enabled adapter to return one conversation makes `--thread` cost a
		// full patrol, so start from the family whose ids can match it.
		selection = selection.intersect(threadAdapter(read.ThreadID))
	}
	if read.Space != "" {
		// A Space exists only in Nowledge Mem. The local adapters file every
		// thread under `default`, so reading them for `--space work` can only
		// return threads that were never in it.
		selection.claudeCode, selection.openCode, selection.cursorStore, selection.devinStore, selection.ompStore = false, false, false, false, false
		if !selection.nowledgeMem {
			return nil, withCode(2, "--space reads Nowledge Mem only; --source %q names no Mem family", read.Source)
		}
	}
	// `local_sources.nowledge_mem.enabled: false` has to be enough to stop the
	// read. A source that is switched off in config and still queried is a
	// privacy promise the user cannot verify by reading their own file.
	if cfg.LocalSources.NowledgeMem.Enabled && selection.nowledgeMem {
		// Say which spaces were read when a project narrowed them: otherwise a
		// quiet run reads as "no friction", and the declaration looks like it did
		// nothing either way.
		if read.Space == "" && len(read.ProjectSpaces) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  reading the Mem space(s) the project declares: %s\n",
				strings.Join(memSpaces(cfg, read.Space, read.ProjectSpaces), ", "))
		}
		loaded, loadErr := loadMemThreads(ctx, cmd, trace.NmemOptions{
			Limit:    read.Limit,
			Source:   selection.memSource,
			ThreadID: read.ThreadID,
			Days:     read.Days,
			MCPURL:   cfg.LocalSources.NowledgeMem.MCPURL,
			APIURL:   cfg.LocalSources.NowledgeMem.MCPURL,
			MinMsgs:  8,
			MaxMsgs:  read.Window,
			PageSize: 200,
		}, memSpaces(cfg, read.Space, read.ProjectSpaces))
		if loadErr != nil {
			return nil, withCode(2, "load traces: %v", loadErr)
		}
		threads = loaded
	}
	// Mem mirrors Cursor composers under the same `cursor-` prefix as the local
	// store. When it answered the named thread, paging the store for the same
	// conversation is wasted work.
	if read.ThreadID != "" && len(threads) > 0 {
		selection.claudeCode, selection.openCode, selection.cursorStore, selection.devinStore, selection.ompStore = false, false, false, false, false
	}
	// Claude Code JSONL is the second first-class adapter (设计规格:511). Without
	// this, `--days 7` only ever watched Nowledge Mem and a machine without it
	// produced nothing to collide against.
	if cfg.LocalSources.ClaudeCode.Enabled && selection.claudeCode {
		var (
			local   []trace.Thread
			skipped []string
			logErr  error
		)
		if read.ThreadID != "" {
			local, skipped, logErr = trace.LoadClaudeCodeThread(
				cfg.LocalSources.ClaudeCode.LogsDir, read.ThreadID)
		} else {
			local, skipped, logErr = trace.LoadClaudeCodeSessions(
				cfg.LocalSources.ClaudeCode.LogsDir, read.Days, read.Limit)
		}
		if logErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: claude code logs: %v\n", logErr)
		}
		for _, name := range skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: skipped session %s\n", name)
		}
		if len(local) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d claude code session(s) on disk\n", len(local))
			threads = append(threads, local...)
		}
	}
	// opencode stores tool results as structured rows, so its failures need
	// no inference from prose. This is the strongest signal of the three
	// sources, which is why it is read whenever the store exists.
	if cfg.LocalSources.OpenCode.Enabled && selection.openCode {
		ocThreads, skipped, openErr := trace.LoadOpenCode(trace.OpenCodeOptions{
			DBPath:      cfg.LocalSources.OpenCode.DBPath,
			Days:        read.Days,
			Limit:       read.Limit,
			MinMessages: 8,
			MaxMessages: read.Window,
			ThreadID:    read.ThreadID,
		})
		if openErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: opencode sessions: %v\n", openErr)
		}
		for _, name := range skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: skipped opencode session %s\n", name)
		}
		// The adapter filters by id too; this is the belt to that braces, because
		// returning its newest sessions instead of the named one would collide the
		// wrong conversation.
		if read.ThreadID != "" {
			ocThreads = onlyThread(ocThreads, read.ThreadID)
		}
		if len(ocThreads) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d opencode session(s) on disk\n", len(ocThreads))
			threads = append(threads, ocThreads...)
		}
	}
	// Cursor's store is an internal format, so this source is opt-in and
	// conservative: bubble type, text and tool status only.
	if cfg.LocalSources.Cursor.Enabled && selection.cursorStore {
		cursorThreads, skipped, cursorErr := trace.LoadCursor(trace.CursorOptions{
			DBPath:      cfg.LocalSources.Cursor.DBPath,
			Days:        read.Days,
			Limit:       read.Limit,
			MinMessages: 8,
			MaxMessages: read.Window,
			ThreadID:    read.ThreadID,
		})
		if cursorErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: cursor sessions: %v\n", cursorErr)
		}
		for _, name := range skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: skipped cursor session %s\n", name)
		}
		if read.ThreadID != "" {
			cursorThreads = onlyThread(cursorThreads, read.ThreadID)
		}
		if len(cursorThreads) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d cursor composer(s) on disk\n", len(cursorThreads))
			threads = append(threads, cursorThreads...)
		}
	}
	// Devin's store is the same shape of win as opencode's: structured end status
	// on every tool call, plus a working directory on every session — the one
	// local source whose project attribution needs no inference at all.
	if cfg.LocalSources.Devin.Enabled && selection.devinStore {
		devinThreads, skipped, devinErr := trace.LoadDevin(trace.DevinOptions{
			DBPath:      cfg.LocalSources.Devin.DBPath,
			Days:        read.Days,
			Limit:       read.Limit,
			MinMessages: 8,
			MaxMessages: read.Window,
			ThreadID:    read.ThreadID,
		})
		if devinErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: devin sessions: %v\n", devinErr)
		}
		for _, name := range skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: skipped devin session %s\n", name)
		}
		if read.ThreadID != "" {
			devinThreads = onlyThread(devinThreads, read.ThreadID)
		}
		if len(devinThreads) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d devin session(s) on disk\n", len(devinThreads))
			threads = append(threads, devinThreads...)
		}
	}
	// omp's logs carry the same structured win as devin's rows: isError is a fact
	// on every toolResult, and the session line names the working directory, so
	// project attribution again needs no inference.
	if cfg.LocalSources.Omp.Enabled && selection.ompStore {
		ompThreads, skipped, ompErr := trace.LoadOmp(trace.OmpOptions{
			Dir:         cfg.LocalSources.Omp.Dir,
			Days:        read.Days,
			Limit:       read.Limit,
			MinMessages: 8,
			MaxMessages: read.Window,
			ThreadID:    read.ThreadID,
		})
		if ompErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: omp sessions: %v\n", ompErr)
		}
		for _, name := range skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: skipped omp session %s\n", name)
		}
		if read.ThreadID != "" {
			ompThreads = onlyThread(ompThreads, read.ThreadID)
		}
		if len(ompThreads) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d omp session(s) on disk\n", len(ompThreads))
			threads = append(threads, ompThreads...)
		}
	}
	return threads, nil
}

// threadAdapter is the family whose ids can match a named thread. Mem ids are its
// own (`omp-`, `alma-`, `grok-`, or a bare uuid), the local ids carry their
// adapter's prefix, and `cursor-` is ambiguous: Mem mirrors Cursor composers under
// the same prefix as the local store, so both are read and the mirror answers first.
func threadAdapter(id string) sourceSelection {
	switch {
	case strings.HasPrefix(id, "claude-code-"):
		return sourceSelection{claudeCode: true}
	case strings.HasPrefix(id, "opencode-"):
		return sourceSelection{openCode: true}
	case strings.HasPrefix(id, "cursor-"):
		return sourceSelection{nowledgeMem: true, cursorStore: true}
	case strings.HasPrefix(id, "devin-"):
		return sourceSelection{devinStore: true}
	case strings.HasPrefix(id, "omp-"):
		// Mem mirrors omp sessions under the same `omp-` prefix as the local
		// logs, so like `cursor-` both are read and the mirror answers first.
		return sourceSelection{nowledgeMem: true, ompStore: true}
	default:
		return sourceSelection{nowledgeMem: true}
	}
}

// intersect keeps only the families both selections allow. A `--thread` naming a
// Mem id and a `--source claude_code` are contradictory, and reading nothing is a
// truer answer than silently dropping one of the two flags.
func (s sourceSelection) intersect(other sourceSelection) sourceSelection {
	out := sourceSelection{
		nowledgeMem: s.nowledgeMem && other.nowledgeMem,
		claudeCode:  s.claudeCode && other.claudeCode,
		openCode:    s.openCode && other.openCode,
		cursorStore: s.cursorStore && other.cursorStore,
		devinStore:  s.devinStore && other.devinStore,
		ompStore:    s.ompStore && other.ompStore,
	}
	if out.nowledgeMem {
		out.memSource = s.memSource
		if out.memSource == "" {
			out.memSource = other.memSource
		}
	}
	return out
}

// memSpaces is every Mem space this run reads. `--space` names exactly one;
// otherwise the configured list is read in full, because a second subscribed space
// used to be dead config. A config that subscribes to none keeps the old single
// read with no space, so the server's default space still answers.
// memSpaces is the set of Nowledge Mem spaces one run reads. A flag narrows to
// exactly that space. A project narrows to the spaces its scope declares, so a
// project whose threads live in `work` cannot pull `personal` into its run just
// because the global config lists both. Otherwise every configured space.
func memSpaces(cfg *config.Config, flagSpace string, projectSpaces []string) []string {
	if flagSpace != "" {
		return []string{flagSpace}
	}
	configured := cfg.LocalSources.NowledgeMem.Spaces
	if len(projectSpaces) == 0 {
		if len(configured) == 0 {
			return []string{""}
		}
		return configured
	}
	if len(configured) == 0 {
		return projectSpaces
	}
	declared := map[string]bool{}
	for _, space := range configured {
		declared[space] = true
	}
	kept := make([]string, 0, len(projectSpaces))
	for _, space := range projectSpaces {
		if declared[space] {
			kept = append(kept, space)
		}
	}
	return kept
}

// projectSpaceProblem names a project scope that asks for a Space the Mem config
// does not list. Reading nothing would look like "this project has no friction",
// which is the one answer a silent mismatch must not produce.
func projectSpaceProblem(cfg *config.Config, projectSpaces []string) string {
	if len(projectSpaces) == 0 {
		return ""
	}
	configured := map[string]bool{}
	for _, space := range cfg.LocalSources.NowledgeMem.Spaces {
		configured[space] = true
	}
	if len(configured) == 0 {
		return ""
	}
	var missing []string
	for _, space := range projectSpaces {
		if !configured[space] {
			missing = append(missing, space)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("scopes.projects[].spaces names %s, which local_sources.nowledge_mem.spaces does not list",
		strings.Join(missing, ", "))
}

// loadMemThreads runs one Mem query against every space and folds the results.
// Duplicate ids are dropped: two spaces can mirror the same conversation, and a
// reviewer should see it once. A named thread stops the loop at the first space
// that has it.
func loadMemThreads(ctx context.Context, cmd *cobra.Command, opts trace.NmemOptions, spaces []string) ([]trace.Thread, error) {
	var (
		threads []trace.Thread
		failed  []string
		seen    = map[string]bool{}
	)
	for _, space := range spaces {
		opts.Space = space
		loaded, err := trace.Load(ctx, opts)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%q: %v", spaceOrDefault(space), err))
			continue
		}
		for _, thread := range loaded {
			if thread.ID != "" && seen[thread.ID] {
				continue
			}
			seen[thread.ID] = true
			threads = append(threads, thread)
		}
		if opts.ThreadID != "" && len(threads) > 0 {
			break
		}
	}
	if len(threads) == 0 && len(failed) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	// A space that failed while another answered is a hole the reviewer has to
	// know about; an all-failed run is the error above instead of four warnings.
	for _, failure := range failed {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: nowledge mem space %s\n", failure)
	}
	return threads, nil
}

// onlyThread keeps the named thread's own row when an adapter could not narrow its
// read itself.
func onlyThread(threads []trace.Thread, id string) []trace.Thread {
	for _, thread := range threads {
		if thread.ID == id {
			return []trace.Thread{thread}
		}
	}
	return nil
}

// resumeWatermarks advances the watermark from a checkpoint's own record of what
// Stage 1 consumed. It exists because --from-stage1 deliberately never touches the
// trace source, so without this a weekly L4 loop would re-extract the same threads.
func resumeWatermarks(home string, checkpoint string) error {
	data, err := os.ReadFile(checkpoint)
	if err != nil {
		return nil
	}
	var payload struct {
		Consumed []struct {
			ThreadID string `json:"thread_id"`
			Source   string `json:"source"`
			SpaceID  string `json:"space_id"`
			Last     int    `json:"last_message_index"`
		} `json:"consumed"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil
	}
	if len(payload.Consumed) == 0 {
		return nil
	}
	store, err := watermark.Load(home)
	if err != nil {
		return err
	}
	for _, record := range payload.Consumed {
		store.Record(trace.Thread{
			ID: record.ThreadID, Source: record.Source, SpaceID: record.SpaceID,
			Messages: []trace.Message{{Index: record.Last}},
		}, filepath.Base(checkpoint))
	}
	return store.Save()
}

// historicalRuleRoots recovers the projects rules were applied into before, from
// the append-only apply ledger. 设计规格 §11 wants cross-project evidence from
// "projects that ever landed a rule", and most of those are configured already —
// but --rule-target and unconfigured hints exist, and forgetting them would make
// the cross-project summary silently depend on whether the user bothered to
// register the project. The global file's own directory is excluded: a global
// rule is not a project's rules, and treating ~/.claude as a project root would
// misroute every future resolution near the user home.
func historicalRuleRoots(home, globalRulesPath string) []string {
	rows := readJSONL[appliedEntry](filepath.Join(home, "state", "applied.jsonl"))
	globalClean := filepath.Clean(config.ExpandPath(globalRulesPath))
	var roots []string
	seen := map[string]bool{}
	// Trial adoptions write rules into project files through a different ledger
	// than collision applies, but a rule in a project is a rule needing audit
	// whoever wrote it. Rolled-back trials drop out because their state row is
	// no longer "added".
	if trialRows, err := trial.ReadLedger(home); err == nil {
		for _, row := range trial.State(trialRows) {
			if row.Action != trial.Added {
				continue
			}
			base := filepath.Base(row.Skill)
			if base != "AGENTS.md" && base != "CLAUDE.md" {
				continue
			}
			root := filepath.Dir(row.Skill)
			if !seen[root] {
				seen[root] = true
				roots = append(roots, root)
			}
		}
	}
	for _, row := range rows {
		if row.CollisionType != "new_rule" {
			continue
		}
		base := filepath.Base(row.Path)
		if base != "AGENTS.md" && base != "CLAUDE.md" {
			continue
		}
		if filepath.Clean(row.Path) == globalClean {
			continue
		}
		root := filepath.Dir(row.Path)
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	return roots
}
