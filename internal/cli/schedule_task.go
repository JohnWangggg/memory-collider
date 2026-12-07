package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/schedule"
)

// installWindowsSchedule files the Task Scheduler job that runs the generated
// wrapper.
//
// The wrapper exists because `schtasks /tr` takes one command-line string and
// re-parses it with Windows' own rules; putting a binary plus five arguments in
// there is where a path with a space silently becomes two arguments. A .cmd file
// has none of that ambiguity and can also hold the redirection.
func installWindowsSchedule(cmd *cobra.Command, home string, spec schedule.Spec, dryRun bool) error {
	out := cmd.OutOrStdout()
	scriptPath := schedule.WindowsScriptPath(home)
	script := spec.CmdScript()
	create := append([]string{"schtasks"}, spec.SchtasksCreate(scriptPath)...)

	if dryRun {
		fmt.Fprintf(out, "# %s\n%s", scriptPath, script)
		fmt.Fprintf(out, "\n# %s\n# then: %s\n", schedule.TaskName, joinArgs(create))
		return nil
	}
	if err := writePrivateFile(scriptPath, []byte(script)); err != nil {
		return withCode(1, "write %s: %v", scriptPath, err)
	}
	// schtasks writes to the user's task store and is not reversible by deleting a
	// file, so it runs only after the wrapper is on disk and readable.
	if _, err := schedulerRunner(create[0], create[1:]...); err != nil {
		return withCode(1, "schtasks create: %v", err)
	}
	fmt.Fprintf(out, "installed task %s\n", schedule.TaskName)
	fmt.Fprintf(out, "wrapper: %s\n", scriptPath)
	fmt.Fprintf(out, "runs %s at %02d:00, log: %s\n", schedule.Cadence(spec.Interval), spec.Hour, schedule.LogPath(home))
	fmt.Fprintf(out, "next run: %s\n", spec.NextRun(time.Now()).Format(time.RFC3339))
	return nil
}

func statusWindowsSchedule(cmd *cobra.Command, home string) error {
	out := cmd.OutOrStdout()
	scriptPath := schedule.WindowsScriptPath(home)
	if info, err := os.Stat(scriptPath); err == nil {
		fmt.Fprintf(out, "wrapper: %s (%d bytes, wrote %s)\n", scriptPath, info.Size(), info.ModTime().Format(time.RFC3339))
	} else {
		fmt.Fprintf(out, "wrapper: %s (absent)\n", scriptPath)
	}
	logPath := schedule.LogPath(home)
	if logInfo, err := os.Stat(logPath); err == nil {
		fmt.Fprintf(out, "log:    %s (%d bytes, last write %s)\n", logPath, logInfo.Size(), logInfo.ModTime().Format(time.RFC3339))
	} else {
		fmt.Fprintf(out, "log:    %s (never ran)\n", logPath)
	}
	query := append([]string{"schtasks"}, schedule.SchtasksQuery()...)
	listed, err := schedulerRunner(query[0], query[1:]...)
	if err != nil || listed == "" {
		fmt.Fprintln(out, "task:   not registered (schtasks does not know the name)")
		fmt.Fprintln(out, "load with: collider schedule install")
		return nil
	}
	fmt.Fprintf(out, "task:   registered\n%s\n", listed)
	return nil
}

func removeWindowsSchedule(cmd *cobra.Command, home string) error {
	out := cmd.OutOrStdout()
	deleteArgs := append([]string{"schtasks"}, schedule.SchtasksDelete()...)
	if _, err := schedulerRunner(deleteArgs[0], deleteArgs[1:]...); err != nil {
		// A task that was never created is the normal first run; schtasks reports it
		// as an error and deleting the wrapper below is still correct.
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: schtasks delete: %v\n", err)
	}
	scriptPath := schedule.WindowsScriptPath(home)
	if err := os.Remove(scriptPath); err != nil && !os.IsNotExist(err) {
		return withCode(1, "remove %s: %v", scriptPath, err)
	}
	fmt.Fprintf(out, "removed task %s and %s\n", schedule.TaskName, scriptPath)
	return nil
}

// joinArgs renders an argv the way an operator would paste it, which is the only
// purpose of printing it in --dry-run.
func joinArgs(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\"") {
			quoted = append(quoted, `"`+arg+`"`)
			continue
		}
		quoted = append(quoted, arg)
	}
	return strings.Join(quoted, " ")
}
