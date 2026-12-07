package schedule

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func spec() Spec {
	return Spec{Binary: "/usr/local/bin/collider", Home: "/Users/me/.memory-collider", Days: 7, Interval: "weekly", Hour: 9}
}

func TestArgsPinTheBinaryAndTheHome(t *testing.T) {
	// A scheduler runs with a minimal PATH and no shell profile, so every path has
	// to be absolute in the artifact itself.
	args := spec().Args()
	want := []string{"/usr/local/bin/collider", "patrol", "--home", "/Users/me/.memory-collider", "--days", "7"}
	if len(args) != len(want) {
		t.Fatalf("args = %v", args)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestCronLineWeeklyAndDaily(t *testing.T) {
	weekly := spec()
	if got := weekly.CronLine(); !strings.HasPrefix(got, "0 9 * * 1 ") {
		t.Fatalf("weekly cron = %q", got)
	}
	daily := spec()
	daily.Interval = "daily"
	if got := daily.CronLine(); !strings.HasPrefix(got, "0 9 * * * ") {
		t.Fatalf("daily cron = %q", got)
	}
}

func TestCronLineQuotesAPathWithSpaces(t *testing.T) {
	s := spec()
	s.Binary = "/Users/me/My Tools/collider"
	line := s.CronLine()
	if !strings.Contains(line, `'/Users/me/My Tools/collider'`) {
		t.Fatalf("an unquoted space breaks the crontab entry: %q", line)
	}
}

func TestPlistCarriesTheCalendarAndTheLog(t *testing.T) {
	plist := spec().Plist("/Users/me/.memory-collider/reports/patrol.log")
	for _, want := range []string{
		"<string>com.memory-collider.patrol</string>",
		"<string>/usr/local/bin/collider</string>",
		"<string>patrol</string>",
		"<key>Hour</key>\n\t\t\t<integer>9</integer>",
		"<key>Weekday</key>\n\t\t\t<integer>1</integer>",
		"<string>/Users/me/.memory-collider/reports/patrol.log</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}
	if !strings.HasPrefix(plist, `<?xml version="1.0"`) || !strings.HasSuffix(plist, "</plist>\n") {
		t.Fatal("not a complete plist document")
	}
}

func TestDailyPlistHasNoWeekdayKey(t *testing.T) {
	s := spec()
	s.Interval = "daily"
	if strings.Contains(s.Plist("/tmp/log"), "Weekday") {
		t.Fatal("a daily agent must not be constrained to one weekday")
	}
}

func TestPlistEscapesReservedCharacters(t *testing.T) {
	s := spec()
	s.Home = "/Users/a&b/<memory-collider>"
	plist := s.Plist("/tmp/log")
	if !strings.Contains(plist, "/Users/a&amp;b/&lt;memory-collider&gt;") {
		t.Fatalf("home not escaped:\n%s", plist)
	}
}

func TestNextRunRespectsHourAndWeekday(t *testing.T) {
	// 2026-11-26 is a Thursday.
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	s := spec()
	s.Interval = "daily"
	if got := s.NextRun(now); !got.Equal(time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("daily next = %v", got)
	}
	s.Interval = "weekly"
	if got := s.NextRun(now); !got.Equal(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("weekly next = %v (want the following Monday)", got)
	}
	late := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	if got := s.NextRun(late); !got.Equal(time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("a run already past must roll to next week: %v", got)
	}
}

func TestValidInterval(t *testing.T) {
	if !ValidInterval("daily") || !ValidInterval("weekly") {
		t.Fatal("daily and weekly are the supported intervals")
	}
	if ValidInterval("hourly") {
		t.Fatal("hourly is not supported")
	}
}

func TestPlistPathAndLogPath(t *testing.T) {
	if got, want := PlistPath("/Users/me"), filepath.Join("/Users/me", "Library", "LaunchAgents", "com.memory-collider.patrol.plist"); got != want {
		t.Fatalf("plist path = %q", got)
	}
	if got, want := LogPath("/Users/me/.memory-collider"), filepath.Join("/Users/me/.memory-collider", "reports", "patrol.log"); got != want {
		t.Fatalf("log path = %q", got)
	}
}

func TestCmdScriptQuotesEveryArgumentAndRedirects(t *testing.T) {
	s := spec()
	s.Binary = `C:\Program Files\Memory Collider\collider.exe`
	s.Home = `C:\Users\me\.memory-collider`
	script := s.CmdScript()
	if !strings.HasPrefix(script, "@echo off") {
		t.Fatalf("a wrapper must silence command echo first: %q", script)
	}
	if !strings.Contains(script, `cd /d "%~dp0"`) {
		t.Fatal("Task Scheduler starts in system32; the wrapper has to move to its own directory")
	}
	// A path without a space stays bare: quoting it would only add a pair of
	// characters for cmd.exe to strip.
	if !strings.Contains(script, `"C:\Program Files\Memory Collider\collider.exe" patrol --home C:\Users\me\.memory-collider --days 7`) {
		t.Fatalf("every path with a space must be quoted for cmd.exe, and only those:\n%s", script)
	}
	if !strings.Contains(script, `>> "patrol.log" 2>&1`) {
		t.Fatalf("an unattended run whose output is discarded cannot be diagnosed:\n%s", script)
	}
	if strings.Count(script, "\r\n") < 3 {
		t.Fatal("cmd.exe wants CRLF line endings")
	}
}

func TestCmdQuoteKeepsATrailingBackslashFromEatingTheClosingQuote(t *testing.T) {
	if got := cmdQuote(`C:\Program Files\`); got != `"C:\Program Files\\"` {
		t.Fatalf("a trailing backslash must be doubled once quoted: %q", got)
	}
	// A path with neither a space nor a metacharacter must not be quoted at all.
	if got := cmdQuote(`C:\Users\me`); got != `C:\Users\me` {
		t.Fatalf("no quoting is needed here: %q", got)
	}
}

func TestCmdScriptDoublesPercentSigns(t *testing.T) {
	s := spec()
	// %USERPROFILE% in a .cmd file is expanded by the interpreter, so a literal
	// percent in an argument would reach the binary as something else entirely.
	s.Home = `C:\Users\100%\home`
	script := s.CmdScript()
	if !strings.Contains(script, `100%%\home`) {
		t.Fatalf("a literal %% must be doubled to survive cmd.exe expansion:\n%s", script)
	}
}

func TestSchtasksCreateCarriesTheScheduleAndTheWrapper(t *testing.T) {
	s := spec()
	args := s.SchtasksCreate(`C:\Users\me\.memory-collider\patrol.cmd`)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "/sc WEEKLY") || !strings.Contains(joined, "/st 09:00") {
		t.Fatalf("the weekly hour must reach schtasks: %s", joined)
	}
	if !strings.Contains(joined, `"C:\Users\me\.memory-collider\patrol.cmd"`) {
		t.Fatalf("the wrapper path must be quoted as one argument: %s", joined)
	}
	if !strings.Contains(joined, "/f") {
		t.Fatal("without /f, re-installing after an hour change fails instead of replacing")
	}
	if !strings.Contains(joined, "/rl LIMITED") {
		t.Fatal("the patrol needs no elevation; asking for it would prompt every install")
	}
	daily := Spec{Binary: "collider", Home: "h", Days: 1, Interval: "daily", Hour: 0}
	if !strings.Contains(strings.Join(daily.SchtasksCreate("p.cmd"), " "), "/sc DAILY") {
		t.Fatal("a daily schedule must not be filed as weekly")
	}
}

// An artifact outlives the binary that wrote it, and a flag that binary no longer emits
// is invisible in a dump of the raw plist — which is exactly what happened on a real
// install: a daily timer carried `--throttle-hours 144` from an older release and
// skipped six fires out of seven.
func TestProgramArgsAndFlagDiffReadAnInstalledPlist(t *testing.T) {
	spec := Spec{Binary: "/usr/local/bin/collider", Home: "/tmp/home", Days: 7, Interval: "daily", Hour: 9,
		Extra: []string{"--throttle-hours", "144"}}
	args := ProgramArgsFromPlist(spec.Plist("/tmp/patrol.log"))
	if len(args) < 4 || args[1] != "patrol" {
		t.Fatalf("plist argv not read: %v", args)
	}
	installed := FlagValues(args)
	if installed["--home"] != "/tmp/home" || installed["--days"] != "7" || installed["--throttle-hours"] != "144" {
		t.Fatalf("flags not read: %v", installed)
	}

	writable := map[string]string{"--home": "/tmp/home", "--days": "7"}
	extra, missing := FlagDiff(writable, installed)
	if len(extra) != 1 || !strings.Contains(extra[0], "--throttle-hours 144") {
		t.Fatalf("the stale flag must be named: %v", extra)
	}
	if len(missing) != 0 {
		t.Fatalf("nothing is missing here: %v", missing)
	}

	// A windows-watch window is a decision, not staleness, so it must not show up as
	// "missing" when the artifact carries 14.
	_, missing = FlagDiff(writable, map[string]string{"--home": "/tmp/home", "--days": "14"})
	if len(missing) != 0 {
		t.Fatalf("a differing --days is not a missing flag: %v", missing)
	}

	// A plist without the array says nothing rather than guessing.
	if got := ProgramArgsFromPlist("<plist></plist>"); got != nil {
		t.Fatalf("a plist with no ProgramArguments must return nothing, got %v", got)
	}
}

// "runs every weekly at 09:00" — the interval is a key, not a part of speech, and both
// install paths printed it straight into a sentence.
func TestCadenceReadsAsASentence(t *testing.T) {
	for _, tc := range []struct{ interval, want string }{
		{"daily", "every day"},
		{"weekly", "every Monday"},
	} {
		if got := Cadence(tc.interval); got != tc.want {
			t.Errorf("Cadence(%q) = %q, want %q", tc.interval, got, tc.want)
		}
		if strings.Contains("runs "+Cadence(tc.interval)+" at 09:00", "every every") {
			t.Errorf("Cadence(%q) doubles the adverb", tc.interval)
		}
	}
}
