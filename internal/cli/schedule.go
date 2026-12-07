package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/schedule"
)

// userHomeDir is the seam tests replace with a temp dir: a test that installed a
// real launchd agent would leave a job behind in the developer's own session.
var userHomeDir = os.UserHomeDir

// schedulerRunner is the seam tests replace: installing an agent must not enroll
// a real launchd job or rewrite the developer's crontab during `go test`.
var schedulerRunner = func(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func newScheduleCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Register a recurring `collider patrol` with launchd, cron or Task Scheduler",
		Long: "Write the timer that runs `collider patrol` unattended. macOS gets a launchd\n" +
			"agent under ~/Library/LaunchAgents, Linux a crontab line, and Windows a\n" +
			"Task Scheduler job running a generated .cmd wrapper. Nothing is applied by\n" +
			"a patrol: it surfaces work for a human.",
	}
	cmd.AddCommand(newScheduleInstallCmd(), newScheduleStatusCmd(), newScheduleRemoveCmd())
	return cmd
}

func newScheduleInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write and load the timer",
		RunE:  runScheduleInstall,
	}
	cmd.Flags().String("interval", "weekly", "daily or weekly")
	cmd.Flags().Int("hour", 9, "local hour (0-23) the patrol should start")
	cmd.Flags().Int("days", 7, "trace window in days handed to the patrol")
	cmd.Flags().Bool("dry-run", false, "print the artifact instead of writing it")
	return cmd
}

func newScheduleStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether a timer is installed and when it next runs",
		RunE:  runScheduleStatus,
	}
}

func newScheduleRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove",
		Short: "Unload and delete the timer",
		RunE:  runScheduleRemove,
	}
}

// buildSpec assembles the patrol the scheduler will run. The binary path is
// resolved, never assumed: a scheduler has no PATH from this shell.
// resolveBinaryPath is deliberately absolute-but-not-resolved.
//
// A first attempt resolved symlinks, on the theory that a link can go stale. Measured
// against a real package manager that is backwards: brew's target is
// Caskroom/<name>/<version>/<binary>, and an upgrade DELETES the old version directory
// and creates a new one. Resolving therefore writes a path that is guaranteed to vanish
// at the next upgrade — strictly worse than the problem it set out to fix. The stable
// thing on that machine is the entry link, /opt/homebrew/bin/<name>, which brew repoints
// and which is what a scheduler should exec.
//
// So: absolute, untouched. `os.Executable` already reports the path the process was
// invoked as, which is the entry point.
func resolveBinaryPath(invoked string) string {
	if resolved, err := filepath.Abs(invoked); err == nil {
		return resolved
	}
	return invoked
}

func buildSpec(cmd *cobra.Command, home string) (schedule.Spec, error) {
	interval, _ := cmd.Flags().GetString("interval")
	if !schedule.ValidInterval(interval) {
		return schedule.Spec{}, withCode(2, "interval must be daily or weekly, got %q", interval)
	}
	hour, _ := cmd.Flags().GetInt("hour")
	if hour < 0 || hour > 23 {
		return schedule.Spec{}, withCode(2, "hour must be 0-23, got %d", hour)
	}
	days, _ := cmd.Flags().GetInt("days")
	if days < 1 {
		// The hour and the interval are validated; the trace window was not, so
		// `--days 0` installed a plist carrying "0" — an unattended timer whose
		// window nobody defined. A scheduler that reads nothing is worse than no
		// scheduler: it reports a quiet week forever.
		return schedule.Spec{}, withCode(2, "days must be at least 1, got %d", days)
	}
	binary, err := os.Executable()
	if err != nil {
		return schedule.Spec{}, withCode(2, "cannot resolve this binary's path: %v", err)
	}
	return schedule.Spec{Binary: resolveBinaryPath(binary), Home: home, Days: days, Interval: interval, Hour: hour}, nil
}

func runScheduleInstall(cmd *cobra.Command, _ []string) error {
	_, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	spec, err := buildSpec(cmd, home)
	if err != nil {
		return err
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	out := cmd.OutOrStdout()

	if runtime.GOOS == "windows" {
		return installWindowsSchedule(cmd, home, spec, dryRun)
	}
	if runtime.GOOS != "darwin" {
		// A crontab is the user's own file: printing the exact line is honest, and
		// silently appending to it would be the sort of side effect nobody finds.
		fmt.Fprintln(out, "add this line to your crontab (`crontab -e`):")
		fmt.Fprintln(out)
		fmt.Fprintln(out, spec.CronLine())
		return nil
	}

	userHome, homeErr := userHomeDir()
	if homeErr != nil {
		return withCode(2, "cannot resolve the user home launchd scans: %v", homeErr)
	}
	plistPath := schedule.PlistPath(userHome)
	content := spec.Plist(schedule.LogPath(home))
	if dryRun {
		fmt.Fprintf(out, "# %s\n%s", plistPath, content)
		return nil
	}
	if err := writePrivateFile(plistPath, []byte(content)); err != nil {
		return withCode(1, "write %s: %v", plistPath, err)
	}
	if err := os.Chmod(plistPath, 0o644); err != nil {
		return withCode(1, "chmod %s: %v", plistPath, err)
	}
	// load -w is idempotent: reloading an already-loaded label is what makes
	// `install` safe to re-run after changing the hour.
	if _, err := schedulerRunner("launchctl", "unload", plistPath); err != nil {
		// A label that was never loaded is the normal first install; launchctl says
		// so on stderr and the load below is what matters.
	}
	if _, err := schedulerRunner("launchctl", "load", "-w", plistPath); err != nil {
		return withCode(1, "launchctl load %s: %v", plistPath, err)
	}
	fmt.Fprintf(out, "installed %s\n", plistPath)
	fmt.Fprintf(out, "runs %s at %02d:00, log: %s\n", schedule.Cadence(spec.Interval), spec.Hour, schedule.LogPath(home))
	fmt.Fprintf(out, "next run: %s\n", spec.NextRun(time.Now()).Format(time.RFC3339))
	return nil
}

func runScheduleStatus(cmd *cobra.Command, _ []string) error {
	_, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if runtime.GOOS == "windows" {
		return statusWindowsSchedule(cmd, home)
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "cron: check `crontab -l` for a line containing `collider patrol`")
		return nil
	}
	userHome, homeErr := userHomeDir()
	if homeErr != nil {
		return withCode(2, "cannot resolve the user home launchd scans: %v", homeErr)
	}
	plistPath := schedule.PlistPath(userHome)
	info, err := os.Stat(plistPath)
	if err != nil {
		fmt.Fprintf(out, "not installed (%s is absent)\n", plistPath)
		fmt.Fprintln(out, "install with: collider schedule install")
		return nil
	}
	fmt.Fprintf(out, "agent:  %s\n", plistPath)
	fmt.Fprintf(out, "wrote:  %s\n", info.ModTime().Format(time.RFC3339))
	logPath := schedule.LogPath(home)
	if logInfo, err := os.Stat(logPath); err == nil {
		fmt.Fprintf(out, "log:    %s (%d bytes, last write %s)\n", logPath, logInfo.Size(), logInfo.ModTime().Format(time.RFC3339))
	} else {
		fmt.Fprintf(out, "log:    %s (never ran)\n", logPath)
	}
	loaded, err := schedulerRunner("launchctl", "list", schedule.AgentLabel)
	if err != nil || loaded == "" {
		fmt.Fprintln(out, "loaded: no (launchctl does not know the label)")
		fmt.Fprintln(out, "load with: collider schedule install")
		return nil
	}
	fmt.Fprintf(out, "loaded: yes\n%s\n", loaded)
	reportStaleArtifact(out, plistPath)
	return nil
}

// reportStaleArtifact compares the installed timer against what this release's
// `install` writes. An artifact outlives the binary that wrote it: the one on this
// machine was written by an older release and still passes `--throttle-hours 144`, so a
// daily timer has been skipping six fires out of seven — and the log said so in a line
// nobody reads, while `loaded: yes` was all status reported.
//
// Only flags the artifact carries that `install` would not write are reported. The
// reverse direction is not a staleness signal: `--days` is an install-time choice, so an
// artifact whose window differs is a decision someone made, not an old binary.
func reportStaleArtifact(out io.Writer, plistPath string) {
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return
	}
	installed := schedule.FlagValues(schedule.ProgramArgsFromPlist(string(raw)))
	if len(installed) == 0 {
		return
	}
	writable := map[string]bool{"--home": true, "--days": true}
	var extra []string
	for name, value := range installed {
		if !writable[name] {
			extra = append(extra, strings.TrimSpace(name+" "+value))
		}
	}
	if len(extra) == 0 {
		fmt.Fprintln(out, "timer:  carries only the flags this release writes")
		return
	}
	sort.Strings(extra)
	fmt.Fprintln(out, "stale:  the installed timer carries flags this release does not write")
	for _, flag := range extra {
		fmt.Fprintf(out, "          %s\n", flag)
	}
	if throttle, ok := installed["--throttle-hours"]; ok {
		fmt.Fprintf(out, "          --throttle-hours %s means the timer's fires are skipped until the last\n"+
			"          successful patrol is older than that, so a daily timer runs about once every %s\n",
			throttle, throttlePeriod(throttle))
	}
	fmt.Fprintln(out, "refresh with: collider schedule install")
}

// throttlePeriod renders a throttle in the unit a reader thinks in.
func throttlePeriod(hours string) string {
	value, err := strconv.Atoi(hours)
	if err != nil || value <= 0 {
		return hours + "h"
	}
	if value%24 == 0 {
		return fmt.Sprintf("%d days", value/24)
	}
	return fmt.Sprintf("%dh", value)
}

func runScheduleRemove(cmd *cobra.Command, _ []string) error {
	// No loadConfig: a broken config.yaml must not be able to keep a timer alive.
	out := cmd.OutOrStdout()
	if runtime.GOOS == "windows" {
		// No loadConfig here either: removing the timer must work when the config is
		// broken, and --home is the only input the file locations need.
		home, err := resolveHome(cmd)
		if err != nil {
			return withCode(2, "%v", err)
		}
		return removeWindowsSchedule(cmd, home)
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "remove the `collider patrol` line from your crontab (`crontab -e`)")
		return nil
	}
	userHome, homeErr := userHomeDir()
	if homeErr != nil {
		return withCode(2, "cannot resolve the user home launchd scans: %v", homeErr)
	}
	plistPath := schedule.PlistPath(userHome)
	if _, err := schedulerRunner("launchctl", "unload", plistPath); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: launchctl unload: %v\n", err)
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return withCode(1, "remove %s: %v", plistPath, err)
	}
	fmt.Fprintf(out, "removed %s\n", plistPath)
	return nil
}
