// Package schedule renders the three ways this binary is meant to run on a timer:
// a launchd agent on macOS, a crontab line on Linux, and a Task Scheduler job on
// Windows. It writes text, never invokes the scheduler, so the command layer decides
// what to run and a unit test can read the exact artifact without touching the host.
package schedule

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AgentLabel is the reverse-DNS name launchd files the agent under.
const AgentLabel = "com.memory-collider.patrol"

// Spec is one scheduled patrol.
type Spec struct {
	// Binary is the absolute path to the collider executable. A scheduler runs with a
	// minimal PATH, so a bare "collider" would resolve to nothing.
	Binary string
	// Home is the Memory Collider home to pass through as --home.
	Home string
	// Days is the --days window handed to `collider patrol`.
	Days int
	// Interval is "daily" or "weekly".
	Interval string
	// Hour is the local hour (0-23) the run should start.
	Hour int
	// Extra are additional patrol arguments.
	Extra []string
}

// ProgramArgsFromPlist pulls the argv out of a launchd plist's ProgramArguments
// array. It exists so `schedule status` can compare what is installed against what
// this release would write: an artifact outlives the binary that wrote it, and a flag
// that no longer exists is invisible in a rendered dump.
func ProgramArgsFromPlist(plist string) []string {
	start := strings.Index(plist, "<key>ProgramArguments</key>")
	if start < 0 {
		return nil
	}
	arrayStart := strings.Index(plist[start:], "<array>")
	arrayEnd := strings.Index(plist[start:], "</array>")
	if arrayStart < 0 || arrayEnd < arrayStart {
		return nil
	}
	body := plist[start+arrayStart : start+arrayEnd]
	var args []string
	for {
		open := strings.Index(body, "<string>")
		if open < 0 {
			break
		}
		closeAt := strings.Index(body[open:], "</string>")
		if closeAt < 0 {
			break
		}
		args = append(args, body[open+len("<string>")+0:open+closeAt])
		body = body[open+closeAt+len("</string>"):]
	}
	return args
}

// FlagValues maps a patrol argv's flags to their values. Positional args (the binary,
// "patrol") are skipped: two installs legitimately differ in which path they run from,
// and that is not the staleness this comparison is about.
func FlagValues(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "--") {
			continue
		}
		name := args[i]
		value := ""
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			value = args[i+1]
			i++
		}
		out[name] = value
	}
	return out
}

// FlagDiff reports the flags an installed artifact carries that desired does not write,
// and the ones desired writes that the artifact lacks. Both are staleness in one
// direction or the other, and both are invisible in a dump of the raw artifact.
func FlagDiff(desired, installed map[string]string) (extra, missing []string) {
	for name, value := range installed {
		if want, ok := desired[name]; !ok {
			extra = append(extra, name+" "+value)
			continue
		} else if want != value {
			extra = append(extra, fmt.Sprintf("%s %s (now %s)", name, value, want))
		}
	}
	for name, value := range desired {
		if _, ok := installed[name]; !ok {
			missing = append(missing, name+" "+value)
		}
	}
	sort.Strings(extra)
	sort.Strings(missing)
	return extra, missing
}

// Cadence is how often a spec fires, in the words a sentence can carry. The interval
// string is a key, not a sentence part: "runs every weekly at 09:00" was what printing
// it directly produced, on both install paths.
func Cadence(interval string) string {
	switch interval {
	case "daily":
		return "every day"
	case "weekly":
		return "every Monday"
	default:
		return interval
	}
}

// ValidInterval reports whether interval is supported.
func ValidInterval(interval string) bool {
	return interval == "daily" || interval == "weekly"
}

// Args is the argv a scheduler should run: the patrol, pinned to this home.
func (s Spec) Args() []string {
	args := []string{s.Binary, "patrol", "--home", s.Home, "--days", fmt.Sprint(s.Days)}
	args = append(args, s.Extra...)
	return args
}

// CommandLine is the shell form a crontab entry needs.
func (s Spec) CommandLine() string {
	quoted := make([]string, 0, len(s.Args()))
	for _, arg := range s.Args() {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

// CronLine renders the crontab entry: a fixed minute, the requested hour, and on
// weekly schedules every Monday. `0 9 * * 1` is not configurable because a
// team agent wants the audit before the week starts, not on a random weekday.
func (s Spec) CronLine() string {
	if s.Interval == "weekly" {
		return fmt.Sprintf("0 %d * * 1 %s", s.Hour, s.CommandLine())
	}
	return fmt.Sprintf("0 %d * * * %s", s.Hour, s.CommandLine())
}

// Plist renders a launchd agent that runs the patrol at the requested hour. The
// plist is the whole contract: launchd restarts it, logs its output to the given
// path, and never prompts.
func (s Spec) Plist(logPath string) string {
	calendar := fmt.Sprintf("\t\t<dict>\n\t\t\t<key>Hour</key>\n\t\t\t<integer>%d</integer>\n\t\t\t<key>Minute</key>\n\t\t\t<integer>0</integer>\n", s.Hour)
	if s.Interval == "weekly" {
		// launchd numbers weekdays 0 (Sunday) and 1 (Monday), matching cron.
		calendar += "\t\t\t<key>Weekday</key>\n\t\t\t<integer>1</integer>\n"
	}
	calendar += "\t\t</dict>\n"

	var args strings.Builder
	for _, arg := range s.Args() {
		fmt.Fprintf(&args, "\t\t<string>%s</string>\n", escapeXML(arg))
	}

	return "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n" +
		"<plist version=\"1.0\">\n" +
		"<dict>\n" +
		"\t<key>Label</key>\n" +
		"\t<string>" + AgentLabel + "</string>\n" +
		"\t<key>ProgramArguments</key>\n" +
		"\t<array>\n" +
		args.String() +
		"\t</array>\n" +
		"\t<key>StartCalendarInterval</key>\n" +
		calendar +
		"\t<key>RunAtLoad</key>\n" +
		"\t<false/>\n" +
		"\t<key>StandardOutPath</key>\n" +
		"\t<string>" + escapeXML(logPath) + "</string>\n" +
		"\t<key>StandardErrorPath</key>\n" +
		"\t<string>" + escapeXML(logPath) + "</string>\n" +
		"\t<key>ProcessType</key>\n" +
		"\t<string>Background</string>\n" +
		"</dict>\n" +
		"</plist>\n"
}

// PlistPath is where the agent file belongs: launchd only scans the logged-in
// user's ~/Library/LaunchAgents at login, so the Memory Collider home is the wrong
// base. A file anywhere else runs for one session and disappears at reboot.
func PlistPath(userHome string) string {
	return filepath.Join(userHome, "Library", "LaunchAgents", AgentLabel+".plist")
}

// LogPath is where launchd collects the patrol's output.
func LogPath(sfHome string) string {
	return filepath.Join(sfHome, "reports", "patrol.log")
}

// NextRun is the next time this schedule fires, for `collider schedule status`.
func (s Spec) NextRun(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), s.Hour, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	if s.Interval != "weekly" {
		return next
	}
	for next.Weekday() != time.Monday {
		next = next.Add(24 * time.Hour)
	}
	return next
}

// shellQuote single-quotes an argument when it holds anything a shell would read.
func shellQuote(arg string) string {
	if arg == "" {
		return "''"
	}
	safe := true
	for _, r := range arg {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%_+=:,./-", r) {
			safe = false
			break
		}
	}
	if safe {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// escapeXML escapes the five characters XML reserves.
func escapeXML(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return replacer.Replace(value)
}

// TaskName is the Task Scheduler name the patrol is filed under.
const TaskName = "MemoryColliderPatrol"

// WindowsScriptPath is where the generated wrapper lives. Task Scheduler cannot
// express "run this exe with these arguments" in a way `schtasks /create` accepts
// from a single command line without quoting surprises, so one .cmd wrapper holds
// the argv and the task points at that.
func WindowsScriptPath(forceDir string) string {
	return filepath.Join(forceDir, "patrol.cmd")
}

// CmdScript renders the wrapper Task Scheduler runs.
//
// `cd /d` is not cosmetic: the patrol resolves relative paths (the binary's own
// config, --home) against the working directory a scheduler hands it, which on
// Windows defaults to system32.
func (s Spec) CmdScript() string {
	var quoted strings.Builder
	for index, arg := range s.Args() {
		if index > 0 {
			quoted.WriteByte(' ')
		}
		quoted.WriteString(cmdQuote(arg))
	}
	return "@echo off\r\n" +
		"rem generated by collider schedule install; edit the config, not this file\r\n" +
		"cd /d \"%~dp0\"\r\n" +
		quoted.String() + " >> \"" + windowsLogName + "\" 2>&1\r\n"
}

// windowsLogName is the file the wrapper appends to, relative to its own directory.
const windowsLogName = "patrol.log"

// SchtasksCreate is the argv that files the task. /f makes `install` re-runnable
// after an hour change, like `launchctl load -w` does on macOS.
func (s Spec) SchtasksCreate(scriptPath string) []string {
	schedule := "DAILY"
	if s.Interval == "weekly" {
		schedule = "WEEKLY"
	}
	// /tr needs one command line string; every embedded quote is doubled by the
	// caller-visible contract of schtasks, so the path is quoted once here.
	return []string{
		"/create", "/tn", TaskName, "/f",
		"/sc", schedule, "/st", fmt.Sprintf("%02d:00", s.Hour),
		"/tr", `"` + scriptPath + `"`,
		"/rl", "LIMITED",
	}
}

// SchtasksQuery and SchtasksDelete are the other two calls the command layer makes.
func SchtasksQuery() []string  { return []string{"/query", "/tn", TaskName} }
func SchtasksDelete() []string { return []string{"/delete", "/tn", TaskName, "/f"} }

// cmdQuote wraps an argument for cmd.exe. Go's exec does its own quoting on
// Windows, which is why this exists rather than strconv.Quote: the .cmd file is
// read by the interpreter, not by CreateProcess.
func cmdQuote(arg string) string {
	if arg == "" {
		return `""`
	}
	if !strings.ContainsAny(arg, " \t\"&|<>^%") {
		return arg
	}
	// Percent signs expand inside a .cmd file even within double quotes, so they
	// are doubled to survive as themselves.
	escaped := strings.ReplaceAll(arg, "%", "%%")
	if strings.HasSuffix(escaped, `\`) {
		// Windows parses "a b\" as a literal quote inside the string, not as the
		// terminator, so a trailing backslash has to be doubled to keep the
		// closing quote closing.
		escaped += `\`
	}
	return `"` + escaped + `"`
}
