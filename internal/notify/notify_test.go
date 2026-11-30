package notify

import (
	"errors"
	"strings"
	"testing"
)

func record(seen *[]Command, fail error) Runner {
	return func(c Command) (string, error) {
		*seen = append(*seen, c)
		return "", fail
	}
}

func TestDarwinUsesOsascriptWithEscapedText(t *testing.T) {
	var seen []Command
	n := NewWith(record(&seen, nil), "darwin")
	if err := n.Send(`2 collision(s) in "my-debug"`, "line1\nline2"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(seen) != 1 || seen[0].Name != "osascript" {
		t.Fatalf("expected one osascript call: %+v", seen)
	}
	script := seen[0].Args[1]
	if !strings.Contains(script, `in \"my-debug\"`) {
		t.Fatalf("quotes must be escaped exactly once for AppleScript: %q", script)
	}
	if strings.Contains(script, `\\`) {
		t.Fatalf("backslashes were escaped twice; osascript would print a backslash: %q", script)
	}
	if !strings.HasPrefix(script, `display notification "`) || !strings.HasSuffix(script, `"`) {
		t.Fatalf("not a well-formed AppleScript statement: %q", script)
	}
	if strings.Contains(script, "\n") {
		t.Fatalf("a newline breaks the AppleScript literal: %q", script)
	}
	if !strings.Contains(script, "with title") {
		t.Fatalf("title missing: %q", script)
	}
}

func TestDarwinCollapsesCarriageReturns(t *testing.T) {
	var seen []Command
	n := NewWith(record(&seen, nil), "darwin")
	// A bare \r ends the AppleScript line just like \n does; leaving it in broke
	// the osascript string into two statements.
	if err := n.Send("Memory Collider", "line1\r\nline2\rline3"); err != nil {
		t.Fatalf("send: %v", err)
	}
	script := seen[0].Args[1]
	if strings.ContainsAny(script, "\r\n") {
		t.Fatalf("a line break ends the AppleScript literal: %q", script)
	}
	if !strings.Contains(script, "line1 line2 line3") {
		t.Fatalf("every line break must become one space: %q", script)
	}
}

func TestLinuxUsesNotifySend(t *testing.T) {
	var seen []Command
	n := NewWith(record(&seen, nil), "linux")
	if err := n.Send("Memory Collider", "nothing new"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(seen) != 1 || seen[0].Name != "notify-send" {
		t.Fatalf("expected notify-send: %+v", seen)
	}
	if got := seen[0].Args[len(seen[0].Args)-1]; got != "nothing new" {
		t.Fatalf("body = %q", got)
	}
}

func TestSendReportsTheFailureWithItsOutput(t *testing.T) {
	var seen []Command
	n := NewWith(func(c Command) (string, error) {
		seen = append(seen, c)
		return "notify-send: command not found\n", errors.New("exit status 127")
	}, "linux")
	err := n.Send("t", "b")
	if err == nil || !strings.Contains(err.Error(), "command not found") {
		t.Fatalf("the failure must carry the tool's own words: %v", err)
	}
}

func TestUnsupportedPlatformIsNotSilentlyAccepted(t *testing.T) {
	// Windows is supported as of v0.3, so a platform that still is not has to be
	// named explicitly here; otherwise this test would quietly follow the notifier
	// and stop testing the unsupported branch at all.
	n := NewWith(record(&[]Command{}, nil), "freebsd")
	if n.Supported() {
		t.Fatal("freebsd has no notifier wired up")
	}
	if err := n.Send("t", "b"); err == nil {
		t.Fatal("an unsupported platform must say so, not pretend it notified")
	}
}

func TestBuildDoesNotRunAnything(t *testing.T) {
	ran := false
	n := NewWith(func(Command) (string, error) { ran = true; return "", nil }, "darwin")
	if _, err := n.Build("t", "b"); err != nil {
		t.Fatalf("build: %v", err)
	}
	if ran {
		t.Fatal("Build must be side-effect free; dry runs depend on it")
	}
}

func TestOneLineCollapsesWhitespace(t *testing.T) {
	if got := OneLine("  a\n b\t c  "); got != "a b c" {
		t.Fatalf("got %q", got)
	}
}

func TestWindowsUsesASilentPowerShellToast(t *testing.T) {
	var ran []Command
	notifier := NewWith(func(c Command) (string, error) {
		ran = append(ran, c)
		return "", nil
	}, "windows")
	if err := notifier.Send("Memory Collider: 2 collision(s)", "skill x · review: collider apply r.json"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(ran) != 1 {
		t.Fatalf("one notification, one process: %+v", ran)
	}
	command := ran[0]
	if command.Name != "powershell" {
		t.Fatalf("Windows Runtime is reachable from PowerShell without extra modules: %q", command.Name)
	}
	joined := strings.Join(command.Args, " ")
	if !strings.Contains(joined, "-NoProfile") || !strings.Contains(joined, "-NonInteractive") {
		t.Fatalf("a scheduler has no one to answer a prompt and no profile to load: %s", joined)
	}
	if !strings.Contains(joined, "ToastNotificationManager") {
		t.Fatalf("the toast API must be what runs: %s", joined)
	}
}

// toastLiteral returns the argument of the first CreateTextNode('…') call in a
// toast script and fails the test if that literal is malformed — i.e. if any
// apostrophe inside it is not doubled, which is what lets the text close the
// PowerShell string and run as code.
func toastLiteral(t *testing.T, script string) string {
	t.Helper()
	const open = "CreateTextNode('"
	i := strings.Index(script, open)
	if i < 0 {
		t.Fatalf("the toast text is not a CreateTextNode literal: %s", script)
	}
	rest := script[i+len(open):]
	// The literal ends where an undoubled apostrophe is followed by the rest of
	// the expression, ")) > $null". Walking the quotes also proves that no
	// earlier apostrophe closed the string.
	end := -1
	for k := 0; k < len(rest); k++ {
		if rest[k] != '\'' {
			continue
		}
		if k+1 < len(rest) && rest[k+1] == '\'' {
			k++
			continue
		}
		if strings.HasPrefix(rest[k:], "')) > $null") {
			end = k
			break
		}
		t.Fatalf("apostrophe at %d closes the PowerShell string early: %q", k, rest[:k+1])
	}
	if end < 0 {
		t.Fatalf("the toast literal is never closed: %s", script)
	}
	return strings.ReplaceAll(rest[:end], "''", "'")
}

func TestWindowsToastCannotBeClosedByAnApostrophe(t *testing.T) {
	var ran []Command
	notifier := NewWith(func(c Command) (string, error) {
		ran = append(ran, c)
		return "", nil
	}, "windows")
	// A single quote closed the literal; everything after it was PowerShell
	// statements, so a crafted skill name could run any command as the user.
	const payload = `'; calc; '#`
	title := payload
	body := `C:\reports\' + (Get-Process) + '.md`
	if err := notifier.Send(title, body); err != nil {
		t.Fatalf("send: %v", err)
	}
	script := strings.Join(ran[0].Args, " ")
	if !strings.Contains(script, `''; calc; ''#`) {
		t.Fatalf("the apostrophes must be doubled, not dropped: %s", script)
	}
	if got, want := toastLiteral(t, script), title+" — "+body; got != want {
		t.Fatalf("the toast text must survive escaping unchanged:\n got %q\nwant %q", got, want)
	}
}

func TestWindowsToastHandlesTypographicQuotes(t *testing.T) {
	var ran []Command
	notifier := NewWith(func(c Command) (string, error) {
		ran = append(ran, c)
		return "", nil
	}, "windows")
	// PowerShell treats U+2018–U+201B as string delimiters too, so they must not
	// reach the script raw.
	if err := notifier.Send("don’t panic ‘x’", "body"); err != nil {
		t.Fatalf("send: %v", err)
	}
	script := strings.Join(ran[0].Args, " ")
	for _, quote := range []string{"\u2018", "\u2019", "\u201a", "\u201b"} {
		if strings.Contains(script, quote) {
			t.Fatalf("%q reached the PowerShell script: %s", quote, script)
		}
	}
	if got, want := toastLiteral(t, script), "don't panic 'x' — body"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWindowsToastLeavesMarkupToTheXMLParser(t *testing.T) {
	var ran []Command
	notifier := NewWith(func(c Command) (string, error) {
		ran = append(ran, c)
		return "", nil
	}, "windows")
	if err := notifier.Send(`1 < 2 & "x"`, "a > b"); err != nil {
		t.Fatalf("send: %v", err)
	}
	script := strings.Join(ran[0].Args, " ")
	// CreateTextNode escapes its argument for XML; pre-escaping here would show
	// the user a literal "&amp;".
	if got, want := toastLiteral(t, script), `1 < 2 & "x" — a > b`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if strings.Contains(script, "&amp;") || strings.Contains(script, "&lt;") {
		t.Fatalf("XML entities are the XML parser's job and would render literally: %s", script)
	}
}

func TestWindowsIsSupportedAndOtherPlatformsAreNot(t *testing.T) {
	if !NewWith(nil, "windows").Supported() {
		t.Fatal("windows now has a notifier")
	}
	if NewWith(nil, "freebsd").Supported() {
		t.Fatal("a platform with no notifier must say so, not fail at send time like a bug")
	}
}
