package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// settleProjects enforces FR-3 L3's first-seen rule for one run.
//
// "Remote" here means what the run is actually about to do — not what the config
// allows in general. A local gateway cannot leak, so an unregistered project on a
// local run is recorded and the run continues; the same project on a remote run stops
// the run and names the command that answers the question.
//
// Both gateways are consulted, because a run has two egress paths and either can
// carry the project name: Stage 1 sends the threads (and their ProjectHint), Stage 2
// sends the clusters (and their ProjectHint). Checking only the collision engine
// would let a project that reached Stage 1 remotely be settled as "local" by a
// local Stage 2, and the registry would then carry a privacy decision about a
// transfer that already happened.
func settleProjects(cmd *cobra.Command, home string, threads []trace.Thread, gateways ...config.Gateway) (map[string]bool, error) {
	registry, err := projects.Load(home)
	if err != nil {
		return nil, withCode(2, "%v", err)
	}
	var names []string
	for _, thread := range threads {
		if thread.ProjectHint != "" {
			names = append(names, thread.ProjectHint)
		} else {
			// A thread with no attribution still leaves the machine when the run is
			// remote: cursor's store records no working directory, so its sessions
			// would otherwise bypass the first-seen gate entirely. They settle under
			// one sentinel the user confirms once, honestly named for what it is.
			names = append(names, projects.Unattributed)
		}
	}
	remote := false
	for _, gateway := range gateways {
		if remoteGateway(gateway) {
			remote = true
			break
		}
	}
	verdicts, settleErr := projects.Settle(registry, names, remote)
	if saveErr := registry.Save(); saveErr != nil {
		// A registry that could not be written is not a reason to lose the run, but it
		// is a reason to say so: the next run will ask the same question again.
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: project registry not saved: %v\n", saveErr)
	}
	if settleErr != nil {
		return nil, withCode(2, "privacy: %v", settleErr)
	}
	// Only the first-seen settlements are worth a line: an established project is the
	// normal case and printing it every hour is how a useful notice becomes noise.
	for _, verdict := range verdicts {
		if verdict.Confirmed != "" {
			continue
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "  project %s: not seen before, recorded as %s (no remote gateway was called this run)\n", projects.Key(verdict.Project), verdict.Privacy)
	}
	withheld := map[string]bool{}
	for _, verdict := range verdicts {
		if verdict.Withheld {
			withheld[projects.Key(verdict.Project)] = true
		}
	}
	return withheld, nil
}

// checkProjectsReadOnly evaluates the project privacy registry without writing
// anything back to disk, preserving the zero-write invariant for narrow entries.
func checkProjectsReadOnly(home string, names []string, remote bool) (map[string]bool, error) {
	registry, err := projects.Load(home)
	if err != nil {
		return nil, withCode(2, "%v", err)
	}
	verdicts, settleErr := projects.Settle(registry, names, remote)
	if settleErr != nil {
		return nil, withCode(2, "privacy: %v", settleErr)
	}
	withheld := map[string]bool{}
	for _, verdict := range verdicts {
		if verdict.Withheld {
			withheld[projects.Key(verdict.Project)] = true
		}
	}
	return withheld, nil
}

// threadWithheld reports whether one thread belongs to a project the run must
// keep home. The unattributed sentinel covers threads with no project hint: they
// settle under it, so they withhold under it too.
func threadWithheld(thread trace.Thread, withheld map[string]bool) bool {
	if len(withheld) == 0 {
		return false
	}
	if thread.ProjectHint == "" {
		return withheld[projects.Unattributed]
	}
	return withheld[projects.Key(thread.ProjectHint)]
}

// filterWithheldThreads drops the threads a remote run must keep home, loudly:
// a quiet absence reads as "no friction this week", which is the one answer a
// privacy lock must never impersonate. The withheld threads are not watermarked
// either — they were never processed, so a later local run must still see them.
func filterWithheldThreads(cmd *cobra.Command, threads []trace.Thread, withheld map[string]bool) ([]trace.Thread, []collide.WithheldProject) {
	if len(withheld) == 0 {
		return threads, nil
	}
	counts := map[string]int{}
	order := []string{}
	kept := make([]trace.Thread, 0, len(threads))
	for _, thread := range threads {
		if !threadWithheld(thread, withheld) {
			kept = append(kept, thread)
			continue
		}
		key := thread.ProjectHint
		if key == "" {
			key = projects.Unattributed
		}
		key = projects.Key(key)
		if counts[key] == 0 {
			order = append(order, key)
		}
		counts[key]++
	}
	var out []collide.WithheldProject
	for _, key := range order {
		fmt.Fprintf(cmd.ErrOrStderr(), "  privacy: withheld %d thread(s) for %s — confirmed local, never leaves this machine (not processed, not watermarked)\n", counts[key], key)
		out = append(out, collide.WithheldProject{Project: key, Threads: counts[key]})
	}
	return kept, out
}

// settleCheckpointProjects applies the same first-seen rule to a --from-stage1
// checkpoint, whose clusters carry project hints and whose Stage 2 call is the only
// egress left in the run. Without this, resuming a checkpoint would skip the gate
// that the original run had to pass, because the threads (and their hints) are not
// loaded on the resume path.
//
// The returned keys must travel into collide.Options.WithheldProjects. The engine
// reloads the checkpoint itself, so handing it a filtered slice would be undone by
// that reload; the decision is what keeps a locked cluster home.
func settleCheckpointProjects(cmd *cobra.Command, home string, clusters []collide.Cluster, gateway config.Gateway) (map[string]bool, error) {
	threads := make([]trace.Thread, 0, len(clusters))
	for _, cluster := range clusters {
		// A hintless cluster is not exempt: Stage 2 sends it just the same, and the
		// source that records no working directory (cursor) is the case the
		// unattributed sentinel exists for. settleProjects maps the empty hint onto
		// that sentinel, so skipping it here would be the one way a cluster reaches
		// a remote engine without ever being confirmed.
		threads = append(threads, trace.Thread{ID: cluster.ClusterID, ProjectHint: cluster.ProjectHint})
	}
	if len(threads) == 0 {
		return nil, nil
	}
	return settleProjects(cmd, home, threads, gateway)
}

// remoteGateway reports whether this run can reach a remote model, which is what the
// first-seen rule actually cares about. A gateway with is_local unset is a remote one:
// the config default is fail-closed, so silence must not be read as permission.
func remoteGateway(gateway config.Gateway) bool { return !gateway.IsLocal }

func newProjectsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "Confirm which project directories may leave this machine",
		Long: "Every project directory a run reads from has to be confirmed once: either\n" +
			"local-locked (its conversation never leaves this machine) or remote (its\n" +
			"payloads may reach a remote gateway after L1/L2 masking).\n\n" +
			"A local-only run records an unknown project as local and continues, because\n" +
			"nothing can leave. A run that would reach a remote gateway stops and names\n" +
			"the project, since that is the case the requirement exists for.",
	}
	cmd.AddCommand(newProjectsListCmd(), newProjectsConfirmCmd(), newProjectsForgetCmd())
	return cmd
}

func newProjectsListCmd() *cobra.Command {
	var asJSON bool
	list := &cobra.Command{
		Use:   "list",
		Short: "Show the confirmed projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return err
			}
			registry, err := projects.Load(home)
			if err != nil {
				return withCode(2, "%v", err)
			}
			entries := registry.Entries()
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"projects": jsonRows(entries), "total": len(entries),
				})
			}
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no project confirmed yet; a run records the first ones it reads")
				return nil
			}
			printProjectTable(cmd, entries)
			return nil
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "print the registry as JSON")
	return list
}

func newProjectsConfirmCmd() *cobra.Command {
	var (
		level  string
		note   string
		asJSON bool
	)
	confirm := &cobra.Command{
		Use:   "confirm <project-dir>",
		Short: "Record whether a project may leave this machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return err
			}
			registry, err := projects.Load(home)
			if err != nil {
				return withCode(2, "%v", err)
			}
			privacy := projects.Privacy(level)
			if err := registry.Confirm(args[0], privacy, "cli", note); err != nil {
				return withCode(2, "%v", err)
			}
			if err := registry.Save(); err != nil {
				return withCode(2, "%v", err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"project": projects.Key(args[0]), "privacy": string(privacy),
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", projects.Key(args[0]), privacy)
			return nil
		},
	}
	confirm.Flags().StringVar(&level, "privacy", string(projects.Local), "local (never leaves) or remote (masked egress allowed)")
	confirm.Flags().StringVar(&note, "note", "", "why this level, kept next to the entry")
	confirm.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return confirm
}

func newProjectsForgetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "forget <project-dir>",
		Short: "Drop a confirmation so the project is asked about again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return err
			}
			registry, err := projects.Load(home)
			if err != nil {
				return withCode(2, "%v", err)
			}
			if !registry.Forget(args[0]) {
				return withCode(2, "%s is not registered", args[0])
			}
			if err := registry.Save(); err != nil {
				return withCode(2, "%v", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s forgotten; the next run asks again\n", projects.Key(args[0]))
			return nil
		},
	}
}

func printProjectTable(cmd *cobra.Command, entries []projects.Entry) {
	out := cmd.OutOrStdout()
	width := len("PROJECT")
	for _, entry := range entries {
		if len(entry.Project) > width {
			width = len(entry.Project)
		}
	}
	fmt.Fprintf(out, "%-*s  %-7s  %s\n", width, "PROJECT", "PRIVACY", "CONFIRMED")
	for _, entry := range entries {
		fmt.Fprintf(out, "%-*s  %-7s  %s\n", width, entry.Project, entry.Privacy, entry.ConfirmedAt)
	}
}
