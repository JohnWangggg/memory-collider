package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/schedule"
)

func TestScheduleInstallWritesALoadableAgent(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the launchd branch only exists on darwin")
	}
	home := compiledHome(t)
	// The plist must land under a user home, not the Memory Collider home: launchd
	// only scans ~/Library/LaunchAgents. Redirect that home so the test never
	// enrolls a job in the developer's own session.
	userHome := t.TempDir()
	previousHome := userHomeDir
	userHomeDir = func() (string, error) { return userHome, nil }
	defer func() { userHomeDir = previousHome }()

	var calls [][]string
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		if name == "launchctl" && len(args) > 0 && args[0] == "unload" {
			// The first install has nothing loaded; launchctl complains and the
			// install must carry on to the load.
			return "", errors.New("Could not find specified service")
		}
		return "", nil
	}
	defer func() { schedulerRunner = previous }()

	out, errOut, err := runCLI(t, "--home", home, "schedule", "install", "--interval", "daily", "--hour", "3")
	if err != nil {
		t.Fatalf("install: %v (%s)", err, errOut)
	}
	plistPath := schedule.PlistPath(userHome)
	raw, readErr := os.ReadFile(plistPath)
	if readErr != nil {
		t.Fatalf("the agent file must exist: %v", readErr)
	}
	body := string(raw)
	for _, want := range []string{"com.memory-collider.patrol", "<key>Hour</key>", "<integer>3</integer>", "patrol", "--home", home} {
		if !strings.Contains(body, want) {
			t.Fatalf("plist missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Weekday") {
		t.Fatal("a daily agent must not be pinned to one weekday")
	}
	if !strings.Contains(out, "installed ") || !strings.Contains(out, "next run: ") {
		t.Fatalf("install must report what it did: %q", out)
	}
	loaded := false
	for _, call := range calls {
		if len(call) >= 2 && call[0] == "launchctl" && call[1] == "load" {
			loaded = true
		}
	}
	if !loaded {
		t.Fatalf("the agent must be loaded, calls = %v", calls)
	}
}

func TestScheduleInstallRefusesABadIntervalOrHour(t *testing.T) {
	home := compiledHome(t)
	if _, _, err := runCLI(t, "--home", home, "schedule", "install", "--interval", "hourly"); err == nil {
		t.Fatal("hourly is not a supported interval")
	}
	if _, _, err := runCLI(t, "--home", home, "schedule", "install", "--hour", "24"); err == nil {
		t.Fatal("hour 24 does not exist")
	}
}

func TestScheduleStatusSaysWhenNothingIsInstalled(t *testing.T) {
	home := compiledHome(t)
	userHome := t.TempDir()
	previousHome := userHomeDir
	userHomeDir = func() (string, error) { return userHome, nil }
	defer func() { userHomeDir = previousHome }()
	previous := schedulerRunner
	schedulerRunner = func(string, ...string) (string, error) { return "", errors.New("not loaded") }
	defer func() { schedulerRunner = previous }()

	out, _, err := runCLI(t, "--home", home, "schedule", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if runtime.GOOS == "darwin" && !strings.Contains(out, "not installed") {
		t.Fatalf("status must name the absence: %q", out)
	}
}

func TestScheduleRemoveDeletesTheAgent(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the launchd branch only exists on darwin")
	}
	home := compiledHome(t)
	userHome := t.TempDir()
	previousHome := userHomeDir
	userHomeDir = func() (string, error) { return userHome, nil }
	defer func() { userHomeDir = previousHome }()
	previous := schedulerRunner
	schedulerRunner = func(string, ...string) (string, error) { return "", nil }
	defer func() { schedulerRunner = previous }()

	if _, _, err := runCLI(t, "--home", home, "schedule", "install"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(schedule.PlistPath(userHome)); err != nil {
		t.Fatalf("expected the agent file: %v", err)
	}
	out, _, err := runCLI(t, "--home", home, "schedule", "remove")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !strings.Contains(out, "removed ") {
		t.Fatalf("remove must say so: %q", out)
	}
	if _, err := os.Stat(schedule.PlistPath(userHome)); !os.IsNotExist(err) {
		t.Fatalf("the agent file must be gone: %v", err)
	}
	_ = filepath.Join(home, "reports")
}

// The Windows branch is unreachable behind runtime.GOOS on this host, so these
// tests call the three entry points directly with the schtasks seam replaced.
// That is the difference between "it compiles for Windows" and "the argv is right".

func windowsHome(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func specForWindows(t *testing.T) schedule.Spec {
	t.Helper()
	return schedule.Spec{
		Binary:   `C:\Program Files\Memory Collider\collider.exe`,
		Home:     `C:\Users\me\.memory-collider`,
		Days:     7,
		Interval: "weekly",
		Hour:     9,
		Extra:    []string{"--limit", "20"},
	}
}

func TestWindowsInstallWritesTheWrapperThenFilesTheTask(t *testing.T) {
	home := windowsHome(t)
	var calls [][]string
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		return "", nil
	}
	defer func() { schedulerRunner = previous }()

	cmd, out, _ := newTestCmd(t)
	if err := installWindowsSchedule(cmd, home, specForWindows(t), false); err != nil {
		t.Fatalf("install: %v", err)
	}
	scriptPath := schedule.WindowsScriptPath(home)
	body, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("wrapper must be on disk for the task to run: %v", err)
	}
	if !strings.Contains(string(body), "patrol --home") {
		t.Fatalf("wrapper must run patrol:\n%s", body)
	}
	if len(calls) != 1 || calls[0][0] != "schtasks" {
		t.Fatalf("exactly one schtasks call, got %v", calls)
	}
	if !argvHas(calls[0], "/tn", schedule.TaskName) || !argvHas(calls[0], "/tr", `"`+scriptPath+`"`) {
		t.Fatalf("task must be filed against the wrapper, got %v", calls[0])
	}
	if !strings.Contains(out.String(), schedule.TaskName) {
		t.Fatalf("install must report the task name: %s", out.String())
	}
}

func TestWindowsInstallDoesNotFileATaskWhenTheWrapperCannotBeWritten(t *testing.T) {
	// A path that cannot exist: a file where the directory should be.
	home := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(home, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		return "", nil
	}
	defer func() { schedulerRunner = previous }()

	cmd, _, _ := newTestCmd(t)
	if err := installWindowsSchedule(cmd, home, specForWindows(t), false); err == nil {
		t.Fatal("a wrapper that could not be written must fail the install")
	}
	if len(calls) != 0 {
		t.Fatalf("a task pointing at a missing wrapper would fail silently every run: %v", calls)
	}
}

func TestWindowsInstallDryRunTouchesNothing(t *testing.T) {
	home := windowsHome(t)
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		t.Fatalf("dry run must not call %s", name)
		return "", nil
	}
	defer func() { schedulerRunner = previous }()

	cmd, out, _ := newTestCmd(t)
	if err := installWindowsSchedule(cmd, home, specForWindows(t), true); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if _, err := os.Stat(schedule.WindowsScriptPath(home)); !os.IsNotExist(err) {
		t.Fatal("dry run must not write the wrapper")
	}
	if !strings.Contains(out.String(), "schtasks") || !strings.Contains(out.String(), "/create") {
		t.Fatalf("dry run must print the command it would run: %s", out.String())
	}
}

func TestWindowsStatusSeparatesAMissingTaskFromAMissingWrapper(t *testing.T) {
	home := windowsHome(t)
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		return "", errors.New("ERROR: The system cannot find the file specified.")
	}
	defer func() { schedulerRunner = previous }()

	cmd, out, _ := newTestCmd(t)
	if err := statusWindowsSchedule(cmd, home); err != nil {
		t.Fatalf("an unregistered task is a normal state: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "absent") || !strings.Contains(got, "never ran") || !strings.Contains(got, "not registered") {
		t.Fatalf("status must name all three facts, got:\n%s", got)
	}
}

func TestWindowsRemoveIsSafeBeforeTheTaskEverExisted(t *testing.T) {
	home := windowsHome(t)
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) {
		return "", errors.New("ERROR: The system cannot find the file specified.")
	}
	defer func() { schedulerRunner = previous }()

	cmd, out, errOut := newTestCmd(t)
	if err := removeWindowsSchedule(cmd, home); err != nil {
		t.Fatalf("remove on a clean machine must succeed: %v", err)
	}
	if !strings.Contains(errOut.String(), "warn: schtasks delete") {
		t.Fatalf("the failed delete must be reported, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "removed task") {
		t.Fatalf("remove must confirm, got %q", out.String())
	}
}

func TestWindowsRemoveDeletesTheWrapper(t *testing.T) {
	home := windowsHome(t)
	if err := writePrivateFile(schedule.WindowsScriptPath(home), []byte("@echo off\r\n")); err != nil {
		t.Fatal(err)
	}
	previous := schedulerRunner
	schedulerRunner = func(name string, args ...string) (string, error) { return "", nil }
	defer func() { schedulerRunner = previous }()

	cmd, _, _ := newTestCmd(t)
	if err := removeWindowsSchedule(cmd, home); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(schedule.WindowsScriptPath(home)); !os.IsNotExist(err) {
		t.Fatal("a wrapper left behind would keep the old schedule visible to a human")
	}
}

// argvHas reports whether the flag/value pair appears in one argv, which is what
// `schtasks /tr "<path>"` has to say for the task to point at the wrapper.
func argvHas(argv []string, flag, value string) bool {
	for index := 0; index+1 < len(argv); index++ {
		if argv[index] == flag && argv[index+1] == value {
			return true
		}
	}
	return false
}

// pflag treats the first word of a usage string as the flag's argument name, so a
// backticked phrase in it is rendered as if it were the value placeholder. The days
// flag read "trace window handed to `collider patrol`" and `--help` printed
// `--days collider patrol` — the user is shown a command where a number belongs.
func TestScheduleFlagUsageReadsAsAFlagNotACommand(t *testing.T) {
	root := NewRootCmd()
	root.SetOut(io.Discard)
	for _, args := range [][]string{{"schedule", "install", "--help"}} {
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	install := newScheduleInstallCmd()
	days := install.Flags().Lookup("days")
	if days == nil {
		t.Fatal("--days is gone")
	}
	if strings.Contains(days.Usage, "`") || strings.Contains(days.Usage, "collider ") {
		t.Fatalf("--days usage must describe a value, not name a command: %q", days.Usage)
	}
	if days.DefValue != "7" {
		t.Fatalf("--days default = %q, want 7", days.DefValue)
	}
}

// --hour and --interval were validated; --days was not, so `--days 0` installed a
// plist carrying "0" — an unattended timer whose window nobody defined. A scheduler
// that reads nothing is worse than no scheduler: it reports a quiet week forever.
func TestScheduleRejectsATraceWindowThatCannotWork(t *testing.T) {
	home := setupHome(t)
	for _, days := range []string{"0", "-3"} {
		_, _, err := runCLI(t, "schedule", "install", "--dry-run", "--days", days)
		if err == nil {
			t.Fatalf("--days %s must be refused", days)
		}
		var coded *exitError
		if !errors.As(err, &coded) || coded.code != 2 {
			t.Fatalf("--days %s: exit = %v, want 2", days, err)
		}
		if !strings.Contains(err.Error(), "at least 1") {
			t.Fatalf("--days %s: the refusal must state the bound: %v", days, err)
		}
	}
	// The flag's own default has to keep working.
	if out, errOut, err := runCLI(t, "schedule", "install", "--dry-run", "--home", home); err != nil {
		t.Fatalf("the default window must install: %v\n%s", err, errOut+out)
	}
}

// `loaded: yes` was all status said about an artifact written by an older release. This
// drives the real command against a temp user home and asserts the staleness is named,
// along with what the stale flag does to the timer's actual cadence.
func TestScheduleStatusNamesAStaleInstalledTimer(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("launchd status is macOS-only")
	}
	home := setupHome(t)
	userHome := t.TempDir()
	originalHome := userHomeDir
	userHomeDir = func() (string, error) { return userHome, nil }
	t.Cleanup(func() { userHomeDir = originalHome })
	originalRunner := schedulerRunner
	schedulerRunner = func(string, ...string) (string, error) { return "loaded output", nil }
	t.Cleanup(func() { schedulerRunner = originalRunner })

	plistPath := schedule.PlistPath(userHome)
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stalePlist := schedule.Spec{
		Binary: "/usr/local/bin/collider", Home: home, Days: 7, Interval: "daily", Hour: 9,
		Extra: []string{"--throttle-hours", "144"},
	}.Plist(schedule.LogPath(home))
	if err := os.WriteFile(plistPath, []byte(stalePlist), 0o600); err != nil {
		t.Fatalf("write plist: %v", err)
	}

	out, _, err := runCLI(t, "schedule", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"stale:", "--throttle-hours 144", "once every 6 days", "collider schedule install"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status must report %q:\n%s", want, out)
		}
	}

	// A plist this release would write must not be called stale.
	fresh := schedule.Spec{Binary: "/usr/local/bin/collider", Home: home, Days: 7, Interval: "daily", Hour: 9}.
		Plist(schedule.LogPath(home))
	if err := os.WriteFile(plistPath, []byte(fresh), 0o600); err != nil {
		t.Fatalf("rewrite plist: %v", err)
	}
	out, _, err = runCLI(t, "schedule", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if strings.Contains(out, "stale:") {
		t.Fatalf("a current artifact must not be called stale:\n%s", out)
	}
	if !strings.Contains(out, "carries only the flags this release writes") {
		t.Fatalf("status should say the timer matches:\n%s", out)
	}
}

// A first attempt resolved symlinks, believing a link can go stale. Measured against a
// real package manager the opposite is true: brew's target is
// Caskroom/<name>/<version>/<binary>, and `brew upgrade` DELETES the old version
// directory (confirmed on this machine: Caskroom/memory-collider/0.3.3 was gone after
// the upgrade, and only 0.5.47 remained). Resolving writes a path guaranteed to vanish,
// while the entry link /opt/homebrew/bin/<name> is repointed and survives.
//
// The property that actually matters: whatever is written must still exist after the
// package manager replaces the version directory.
func TestResolveBinaryPathKeepsTheStableEntryPoint(t *testing.T) {
	root := t.TempDir()
	caskroom := filepath.Join(root, "Caskroom", "collider")
	oldCellar := filepath.Join(caskroom, "0.3.3")
	if err := os.MkdirAll(oldCellar, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	oldBinary := filepath.Join(oldCellar, "collider")
	if err := os.WriteFile(oldBinary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	link := filepath.Join(root, "bin", "collider")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(oldBinary, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	installed := resolveBinaryPath(link)

	// Simulate the upgrade: the versioned directory is deleted and recreated, the entry
	// link is repointed at the new cell.
	if err := os.RemoveAll(oldCellar); err != nil {
		t.Fatalf("remove cellar: %v", err)
	}
	newCellar := filepath.Join(caskroom, "0.5.48")
	if err := os.MkdirAll(newCellar, 0o755); err != nil {
		t.Fatalf("mkdir new: %v", err)
	}
	newBinary := filepath.Join(newCellar, "collider")
	if err := os.WriteFile(newBinary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write new binary: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatalf("unlink: %v", err)
	}
	if err := os.Symlink(newBinary, link); err != nil {
		t.Fatalf("relink: %v", err)
	}

	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("the installed timer path must survive an upgrade, %q did not: %v", installed, err)
	}

	// And it must be the invoked path, absolute — not the resolved target.
	if filepath.Clean(installed) != filepath.Clean(link) {
		t.Fatalf("resolveBinaryPath(%q) = %q; the entry link is what survives", link, installed)
	}
}
