// Package notify delivers one desktop notification, on the platforms this binary
// builds for. A notification is a courtesy, never a contract: every failure is
// reported to the caller and no caller may treat it as fatal.
package notify

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// Command is one external program invocation. It exists so tests can assert what
// would run without launching osascript or notify-send on the developer's machine.
type Command struct {
	Name string
	Args []string
}

// Runner executes a command and returns its combined output.
type Runner func(Command) (string, error)

// defaultRunner runs the command for real.
func defaultRunner(c Command) (string, error) {
	out, err := exec.Command(c.Name, c.Args...).CombinedOutput()
	return string(out), err
}

// Notifier posts one notification titled title with body text.
type Notifier struct {
	runner Runner
	GOOS   string
}

// New returns a Notifier for the host platform.
func New() *Notifier { return &Notifier{runner: defaultRunner, GOOS: runtime.GOOS} }

// NewWith returns a Notifier that shells out through runner. goos is required so a
// unit test can exercise the macOS and Linux branches from either host.
func NewWith(runner Runner, goos string) *Notifier {
	return &Notifier{runner: runner, GOOS: goos}
}

// Supported reports whether the platform has a notifier wired up.
func (n *Notifier) Supported() bool {
	switch n.GOOS {
	case "darwin", "linux", "windows":
		return true
	}
	// Every other GOOS has no desktop to notify: a headless BSD box, a mobile
	// target. Patrol treats this as a warning, not a failure.
	return false
}

// Build returns the command Send would run, without running it.
func (n *Notifier) Build(title, body string) (Command, error) {
	switch n.GOOS {
	case "darwin":
		// `display notification` needs the text inside an AppleScript string, so the
		// quotes are escaped rather than left to the shell to mangle.
		// Quoting is done by hand: Go's %q would also escape the backslashes that
		// AppleScript needs, producing \\" where the script requires \".
		script := `display notification "` + applescript(body) + `" with title "` + applescript(title) + `"`
		return Command{Name: "osascript", Args: []string{"-e", script}}, nil
	case "linux":
		return Command{Name: "notify-send", Args: []string{"--app-name=Memory Collider", title, body}}, nil
	case "windows":
		// -NoProfile: a user profile script that fails to parse must not be able to
		// silence every patrol notification. -NonInteractive because a scheduler has
		// no one to answer a prompt.
		return Command{Name: "powershell", Args: []string{
			"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
			"-Command", windowsToastScript(title, body),
		}}, nil
	default:
		return Command{}, fmt.Errorf("no desktop notifier on %s", n.GOOS)
	}
}

// Send posts the notification.
func (n *Notifier) Send(title, body string) error {
	command, err := n.Build(title, body)
	if err != nil {
		return err
	}
	if n.runner == nil {
		return errors.New("no runner configured")
	}
	out, err := n.runner(command)
	if err != nil {
		trimmed := strings.TrimSpace(out)
		if trimmed != "" {
			return fmt.Errorf("%s: %w: %s", command.Name, err, trimmed)
		}
		return fmt.Errorf("%s: %w", command.Name, err)
	}
	return nil
}

// applescript escapes a value for a double-quoted AppleScript string literal.
func applescript(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	// A newline ends the AppleScript statement and a carriage return breaks the
	// string the same way; "\r\n" collapses to one space, not two.
	replacer := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")
	return replacer.Replace(value)
}

// OneLine collapses whitespace so a multi-line summary fits in a notification body.
func OneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// windowsToastScript renders the PowerShell that raises a toast. Windows has no
// built-in CLI for notifications, so this goes through the WinRT toast API from
// PowerShell; it is the one platform where a notifier needs a script rather than
// a single argv.
func windowsToastScript(title, body string) string {
	// The text goes through two parsers: the PowerShell literal this script is
	// written in, and the toast XML. Only the first one needs escaping here —
	// CreateTextNode escapes its argument for XML itself, so pre-replacing `&`
	// would make the toast show a literal `&amp;`.
	text := powershellLiteral(title + " — " + body)
	return `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null;` +
		`$template = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02);` +
		`$texts = $template.GetElementsByTagName("text");` +
		`$texts.Item(0).AppendChild($template.CreateTextNode('` + text + `')) > $null;` +
		`$texts.Item(1).AppendChild($template.CreateTextNode('Memory Collider')) > $null;` +
		`$toast = [Windows.UI.Notifications.ToastNotification]::new($template);` +
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Memory Collider').Show($toast)`
}

// powershellLiteral makes value safe inside a single-quoted PowerShell string.
//
// PowerShell closes a single-quoted string on any of U+2018–U+201B as well as on
// an ASCII apostrophe, and its only escape is doubling the quote. Typographic
// quotes are folded to an ASCII apostrophe first, so doubling is the single rule
// this script relies on and no character with quote meaning reaches it raw.
func powershellLiteral(value string) string {
	value = strings.NewReplacer(
		"\u2018", "'",
		"\u2019", "'",
		"\u201a", "'",
		"\u201b", "'",
	).Replace(value)
	return strings.ReplaceAll(value, "'", "''")
}
