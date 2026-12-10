package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// auditThreadCap bounds one run: one LLM call per thread, so the cap is the
// cost ceiling. Auditing is a weekly question, not a per-session one, and a
// corpus this size already answers it.
const auditThreadCap = 30

// auditMessagesPerThread and auditRunesPerMessage bound what one thread costs
// inside the payload. Friction concentrates at the tail, which is why the view
// keeps the newest messages rather than the first.
const auditMessagesPerThread = 60
const auditRunesPerMessage = 300

// newAuditCmd is the measurement half of the feedback loop: `collider collide` asks
// what went wrong, `collider audit` asks whether the rules that already exist are
// working. It consumes no watermark and writes no skill — the one thing it does
// write is the verdict ledger that lets repeated absence become evidence.
func newAuditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Classify every rule in your skills as compliant, violated, or unobserved against real sessions",
		Long: "Reads recent agent sessions and judges every bullet rule in your local skills against them.\n\n" +
			"Violated rules surface with verbatim, verified evidence; unobserved rules are the dead\n" +
			"weight candidates for rule_bloat_prune. The audit consumes no watermark and writes no skill.\n" +
			"Each run appends its verdicts to the local audit ledger, so repeated absence can corroborate a later prune.",
		RunE: runAudit,
	}
	cmd.Flags().Int("days", 7, "read threads from the last N days (0 means today only)")
	cmd.Flags().String("skill", "", "audit one skill only")
	cmd.Flags().String("project", "", "audit the memory-collider rules of one project (the marker block of its AGENTS.md/CLAUDE.md) against that project's own threads")
	cmd.Flags().Bool("projects", false, "audit every project that carries memory-collider rules, one project at a time")
	cmd.Flags().String("source", "", "trace source families or Mem source tags, comma separated")
	cmd.Flags().String("space", "", "one Nowledge Mem space")
	cmd.Flags().Int("limit", auditThreadCap, "max threads to audit (one LLM call per thread)")
	cmd.Flags().Int("trace-window", 0, "only the newest N messages per thread (0 = whole thread)")
	cmd.Flags().Bool("json", false, "print the audit report as one JSON document")
	// The relevance pre-filter exists to save budget, but a filter you cannot
	// switch off is a filter you cannot audit: this flag is the escape hatch for
	// verifying that the threads it skips really would have come back unobserved.
	cmd.Flags().Bool("no-relevance-filter", false, "judge every thread, bypassing the lexical relevance pre-filter")
	cmd.Flags().String("judge", "", "gateway to judge with instead of routing.collision_engine — fast gateways make history-sized baseline sweeps affordable; their verdicts are recorded with the gateway name so high-stakes consumers can tell them apart")
	return cmd
}

func runAudit(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	days, _ := flags.GetInt("days")
	skillName, _ := flags.GetString("skill")
	projectPath, _ := flags.GetString("project")
	allProjects, _ := flags.GetBool("projects")
	source, _ := flags.GetString("source")
	space, _ := flags.GetString("space")
	limit, _ := flags.GetInt("limit")
	traceWindow, _ := flags.GetInt("trace-window")
	asJSON, _ := flags.GetBool("json")
	noRelevanceFilter, _ := flags.GetBool("no-relevance-filter")

	// 设计规格 §13: project mode and skill mode are different questions. Skill
	// mode asks "are my skills working" against every session; project mode
	// asks "are this project's own rules working" against only its sessions.
	// Mixing them would judge skill rules by project threads or project rules
	// by foreign threads — both answers are meaningless, so the combination is
	// an error rather than a silent precedence.
	if skillName != "" && (projectPath != "" || allProjects) {
		return withCode(2, "--skill and --project/--projects are mutually exclusive: skill rules and project rules are audited in separate modes")
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// Project mode (E4a): the rules live in the project's own AGENTS.md/
	// CLAUDE.md marker block, and only this project's threads may judge them.
	if projectPath != "" || allProjects {
		return runProjectAudit(ctx, cmd, cfg, home, projectAuditOptions{
			Path:        projectPath,
			All:         allProjects,
			Days:        days,
			Source:      source,
			Space:       space,
			Limit:       limit,
			TraceWindow: traceWindow,
			AsJSON:      asJSON,
		})
	}

	if _, ok := cfg.Gateways[cfg.Routing.CollisionEngine]; !ok {
		return withCode(2, "routing.collision_engine names unknown gateway %q", cfg.Routing.CollisionEngine)
	}

	threads, err := readTraces(ctx, cmd, cfg, traceRead{
		Source: source,
		Space:  space,
		Days:   days,
		Limit:  limit,
		Window: traceWindow,
	})
	if err != nil {
		return err
	}
	if len(threads) == 0 {
		return withCode(2, "no traces matched the filters")
	}
	threads, _ = trace.Dedupe(threads)
	if len(threads) > limit {
		threads = threads[:limit]
	}
	if len(threads) == 0 {
		return withCode(0, "nothing to audit after filtering")
	}

	// FR-3 L3 applies to the audit exactly as to the collision: the judge is a
	// remote-capable gateway and thread text is what it reads. Redaction is not
	// attribution — an unconfirmed project stops a remote audit, and a
	// confirmed-local project's threads are withheld rather than judged.
	settleWithheld, err := settleProjects(cmd, home, threads, cfg.Gateways[cfg.Routing.TraceExtractor], cfg.Gateways[cfg.Routing.CollisionEngine])
	if err != nil {
		return err
	}
	threads, _ = filterWithheldThreads(cmd, threads, settleWithheld)
	if len(threads) == 0 {
		return withCode(0, "nothing to audit after privacy withholding")
	}

	bases, err := skill.LoadBases(home)
	if err != nil {
		return withCode(2, "load base snapshots: %v", err)
	}
	catalog, err := skill.AttachLocal(home, bases)
	if err != nil {
		return withCode(2, "load canonical skills: %v", err)
	}
	if len(catalog) == 0 {
		return withCode(2, "skill catalog is empty: run `collider sync` after subscribing upstreams")
	}

	var rules []audit.Rule
	// skillsText is how the prescreen gate learns what the audited skills are
	// about: names plus the frontmatter descriptions, no rule texts. The gate
	// answers "could this thread concern this kind of work", for which the
	// description is the skill's own summary; rule texts would balloon the
	// cheap call toward the cost it exists to avoid.
	var skillsText []string
	for _, entry := range catalog {
		if skillName != "" && entry.Name != skillName {
			continue
		}
		// Passive audit rotation excludes unbound benchmark-only upstreams and
		// intentionally manual skills (disable-model-invocation: true) so they do
		// not inflate `unobserved` verdicts. Explicitly naming --skill overrides.
		if skillName == "" {
			if entry.Upstream != "" && !entry.HasLocal && cfg.IsBenchmarkUpstream(entry.Upstream) {
				continue
			}
			if entry.DisableModelInvocation {
				continue
			}
		}
		target := entry.Target()
		rules = append(rules, audit.ExtractRules(entry.Name, target)...)
		desc := entry.Name
		if meta, _, err := skill.Parse(target); err == nil {
			desc = fmt.Sprintf("%s: %s %s", entry.Name, meta.Description, meta.WhenToUse)
		}
		skillsText = append(skillsText, desc)
	}
	if skillName != "" && len(rules) == 0 {
		return withCode(2, "skill %q: not in the catalog, or it carries no bullet rules", skillName)
	}
	if len(rules) == 0 {
		return withCode(2, "no bullet rules found in any skill; audit needs rules written as bullets")
	}
	rules = audit.ReindexRules(rules)

	tracker := llm.NewBudgetTracker(llm.Budget{
		MaxTokensPerRun:  cfg.Routing.Budgets.MaxTokensPerRun,
		MaxRemoteCostUSD: cfg.Routing.Budgets.MaxRemoteCostUSD,
	})
	return judgeAndRecord(ctx, cmd, cfg, home, rules, skillsText, threads, !noRelevanceFilter, tracker, asJSON)
}

// judgeAndRecord is the shared tail of every audit mode: redact, prescreen
// (when the mode uses a gate), judge one thread per call, and append the
// aggregate verdicts plus the violation details to the ledger. The caller owns
// the budget tracker so a multi-project rotation shares one budget across all
// its projects — five projects must not cost five allowances.
func judgeAndRecord(ctx context.Context, cmd *cobra.Command, cfg *config.Config, home string, rules []audit.Rule, skillsText []string, threads []trace.Thread, useGate bool, tracker *llm.BudgetTracker, asJSON bool) error {
	rules = audit.ReindexRules(rules)
	judgeName := cfg.Routing.CollisionEngine
	if override, err := cmd.Flags().GetString("judge"); err == nil && override != "" {
		if _, ok := cfg.Gateways[override]; !ok {
			return withCode(2, "--judge names unknown gateway %q", override)
		}
		judgeName = override
	}
	judgeGW := cfg.Gateways[judgeName]
	spaces, err := redact.LoadSpaces(cfg.Redaction.CustomRulesFile)
	if err != nil {
		return withCode(2, "redaction dictionary: %v", err)
	}
	// Redact in a copy: the audit never mutates the shared thread, and the judge
	// may only ever see what L1/L2 leave behind.
	redacted := make([]trace.Thread, 0, len(threads))
	for _, thread := range threads {
		engine := spaces.Global()
		if custom := spaces.For(thread.SpaceID); custom != nil {
			engine = custom
		}
		copyThread := thread
		copyThread.Messages = make([]trace.Message, len(thread.Messages))
		for index, message := range thread.Messages {
			masked, _ := engine.Redact(message.Content)
			message.Content = masked
			copyThread.Messages[index] = message
		}
		redacted = append(redacted, copyThread)
	}

	client := llm.New(judgeName, judgeGW, cfg.Routing.PrivacySpaces)
	client.SetBudgetTracker(tracker)

	// The gate runs on the extraction tier — the cheap fast model — because
	// "could this thread concern a presentation" is a much easier question than
	// the judgment it protects, and the audit cascade mirrors the collision
	// one: cheap screening in front of expensive judgment. It shares the run's
	// budget tracker so a runaway gate cannot spend outside the user's cap.
	var gate *llm.Client
	if useGate {
		if gateGW, ok := cfg.Gateways[cfg.Routing.TraceExtractor]; ok {
			gate = llm.New(cfg.Routing.TraceExtractor, gateGW, cfg.Routing.PrivacySpaces)
			gate.SetBudgetTracker(tracker)
		}
	}

	if isTerminal(cmd) && !asJSON {
		fmt.Fprintf(cmd.ErrOrStderr(), "  auditing %d rule(s) across %d thread(s), one call per thread\n", len(rules), len(redacted))
	}
	stage := collide.StageFunc(client.CompleteJSON)
	var verdicts []audit.Verdict
	// covered counts the threads that actually contributed verdicts — judged or
	// gate-skipped — as opposed to len(redacted), which is what the run intended
	// to cover. The two differ exactly when the budget gate truncates the loop,
	// and the ledger must record the honest number: an unjudged thread is no
	// evidence at all, not even evidence of absence.
	covered := 0
	budgetTruncated := false
	for index, thread := range redacted {
		// The gate reads the redacted copy, not the original: it is a remote
		// call like the judge, so masking law applies to it exactly the same.
		if gate != nil {
			relevant, reason, gateErr := audit.PrescreenThread(ctx, audit.StageFunc(gate.CompleteJSON), strings.Join(skillsText, "\n"), thread, thread.SpaceID)
			switch {
			case gateErr != nil:
				// The gate failing is never a reason to skip: err toward spending.
				fmt.Fprintf(cmd.ErrOrStderr(), "  warn: prescreen %s: %v (auditing anyway)\n", thread.ID, gateErr)
			case !relevant:
				if isTerminal(cmd) && !asJSON {
					fmt.Fprintf(cmd.ErrOrStderr(), "  [%d/%d] %s skipped — prescreened irrelevant (%s), recorded unobserved\n", index+1, len(redacted), thread.ID, reason)
				}
				// The skip is bookkeeping, not absence: the thread still contributes
				// its one observation per rule, because unobserved is exactly the
				// evidence a later prune reads. What changes is only that no judge
				// call was paid to confirm what the gate already ruled out.
				verdicts = append(verdicts, audit.UnobservedVerdicts(rules, thread.ID)...)
				covered++
				continue
			}
		}
		if isTerminal(cmd) && !asJSON {
			fmt.Fprintf(cmd.ErrOrStderr(), "  [%d/%d] %s\n", index+1, len(redacted), thread.ID)
		}
		batch, err := audit.JudgeThreads(ctx, audit.StageFunc(stage), rules, []trace.Thread{thread}, thread.SpaceID, auditMessagesPerThread, auditRunesPerMessage)
		if err != nil {
			// Budget exhaustion is a coverage problem, not a correctness problem:
			// every verdict already collected was paid for and verified against its
			// thread, so it is exactly as trustworthy as a full run's — the run
			// simply saw fewer threads. The partial results are kept, recorded, and
			// the run exits successfully with the shortfall printed loud. Any other
			// failure (gateway down, unparseable replies) is a correctness problem:
			// the model's answers themselves cannot be trusted, partial results
			// would be poison, and the run dies fast as before.
			if !errors.Is(err, llm.ErrBudget) {
				return withCode(1, "%v", err)
			}
			// batch is whatever JudgeThreads verified before the gate fired; with
			// one thread per call that is normally empty, but partial verdicts are
			// still honest verdicts and cost nothing to keep.
			verdicts = append(verdicts, batch...)
			budgetTruncated = true
			fmt.Fprintf(cmd.ErrOrStderr(), "  [%d/%d] %s — budget exhausted, no further threads will be judged\n", index+1, len(redacted), thread.ID)
			break
		}
		verdicts = append(verdicts, batch...)
		covered++
	}

	if budgetTruncated && covered == 0 {
		// Nothing was observed at all: writing an all-unobserved ledger now would
		// fabricate absence evidence no thread ever backed. Dying here is also
		// what the scheduler needs — nothing was recorded, so a retry loses
		// nothing.
		return withCode(1, "budget exhausted before any thread could be judged; nothing recorded")
	}

	report := audit.Aggregate(rules, verdicts)
	report.Judge = judgeName
	// Threads is the count the verdicts actually cover, not the count the run
	// intended: the ledger rows carry it, and inflating it would make a partial
	// run indistinguishable from a full one. Aggregate itself needs no knowledge
	// of the truncation — it folds whatever verdicts exist, and a rule no judged
	// thread exercised still reads unobserved, which stays honest because it
	// only ever claims "across the threads this run covered". What the truncated
	// threads must never do is contribute synthetic unobserved verdicts the way
	// gate-skipped threads do: a gate skip is an observed ruling of irrelevance,
	// while a budget-truncated thread was never observed at all.
	report.Threads = covered
	now := time.Now()
	if err := audit.AppendLedger(home, report, now); err != nil {
		return withCode(1, "%v", err)
	}
	// The aggregate ledger keeps which rules broke; the violation log keeps why
	// a reviewer should believe it. Both writes are the run's one record, so a
	// failure here is an error for the same reason the ledger's is.
	if err := audit.AppendViolations(home, rules, verdicts, now); err != nil {
		return withCode(1, "%v", err)
	}
	audit.SortForReading(&report)

	if budgetTruncated {
		// Loud in both modes and on both streams: the exit code stays 0 because
		// the run is a success with reduced coverage — a scheduler that retried
		// it as a failure would just spend the same budget again — so the text
		// is the only place a human can learn the coverage is partial. stderr
		// carries it even when stdout is a JSON document for a pipe.
		fmt.Fprintf(cmd.ErrOrStderr(), "\n*** PARTIAL COVERAGE — budget exhausted: judged %d of %d thread(s); partial results recorded in the ledger ***\n", covered, len(redacted))
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), report)
	}
	printAuditReport(cmd, report, audit.ViolationsPath(home))
	if budgetTruncated {
		fmt.Fprintf(cmd.OutOrStdout(), "\n*** PARTIAL COVERAGE — budget exhausted: judged %d of %d thread(s). The verdicts above and the\nledger rows record only the judged portion; the remaining threads were never observed. ***\n", covered, len(redacted))
	}
	return nil
}

// printAuditReport renders the verdicts the way a reviewer reads them:
// violations first with their evidence, then the long tail one line per rule.
func printAuditReport(cmd *cobra.Command, report audit.Report, violationsPath string) {
	out := cmd.OutOrStdout()
	counts := map[string]int{}
	for _, rule := range report.Rules {
		counts[rule.Verdict]++
	}
	fmt.Fprintf(out, "\nAudit: %d rule(s), %d thread(s) — %d violated, %d compliant, %d unobserved, %d unverified\n\n",
		len(report.Rules), report.Threads, counts[audit.Violated], counts[audit.Compliant], counts[audit.Unobserved], counts[audit.Unverified])

	for _, rule := range report.Rules {
		if rule.Verdict != audit.Violated && rule.Verdict != audit.Unverified {
			continue
		}
		fmt.Fprintf(out, "[%s] %s — %s\n", strings.ToUpper(rule.Verdict), rule.Skill, rule.Text)
		if rule.Section != "" {
			fmt.Fprintf(out, "  section: %s\n", rule.Section)
		}
		if len(rule.ViolatedIn) > 0 {
			fmt.Fprintf(out, "  violated in: %s\n", strings.Join(rule.ViolatedIn, ", "))
		}
		if len(rule.UnverifiedIn) > 0 {
			fmt.Fprintf(out, "  unverifiable claims in: %s\n", strings.Join(rule.UnverifiedIn, ", "))
		}
		for _, quote := range rule.Evidence {
			fmt.Fprintf(out, "  evidence: %q\n", quote)
		}
		if rule.Note != "" {
			fmt.Fprintf(out, "  note: %s\n", rule.Note)
		}
		fmt.Fprintln(out)
	}

	var tail []string
	for _, rule := range report.Rules {
		if rule.Verdict == audit.Compliant {
			tail = append(tail, fmt.Sprintf("  compliant    %s — %s (%d thread(s))", rule.Skill, rule.Text, len(rule.CompliantIn)))
		}
	}
	if len(tail) > 0 {
		fmt.Fprintln(out, "Compliant rules:")
		for _, line := range tail {
			fmt.Fprintln(out, line)
		}
		fmt.Fprintln(out)
	}
	unobserved := counts[audit.Unobserved]
	if unobserved > 0 {
		fmt.Fprintf(out, "%d rule(s) were never observed. Not proof they are dead weight — but a rule no session\n", unobserved)
		fmt.Fprintln(out, "ever touches is the first candidate a prune should examine.")
	}
	if counts[audit.Violated] > 0 {
		fmt.Fprintf(out, "Per-thread violation details (verbatim quotes, notes) appended to %s\n", violationsPath)
	}
}
