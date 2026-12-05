// Package tui is the lightweight bubbletea review screen behind `collider apply`. It
// watches, never writes: every decision comes back to the caller, which owns the
// ledger, the backups and the compile step.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Decision is what the reviewer did with one collision.
type Decision string

const (
	Pending Decision = "pending"
	Accept  Decision = "accepted"
	Skip    Decision = "skipped"
	Ignore  Decision = "ignored"
)

// Item is one collision as the reviewer sees it. Everything is pre-rendered by the
// caller so the TUI itself never reads a model, a file or a gateway.
type Item struct {
	ID            string
	Skill         string
	Upstream      string
	CollisionType string
	Confidence    float64
	Severity      string
	Project       string
	Warnings      []string
	Rationale     string
	Evidence      []string
	UpstreamRule  string
	// RuleChange is the human-readable old → new comparison for a superseding
	// project rule. It is separate from UpstreamRule because a rules-file upgrade
	// is not upstream guidance and must not be mislabeled as one.
	RuleChange    string
	Patched       string
	Diff          string
	TargetPreview []string
	MemPreview    []string
	TokensAfter   int
	Decision      Decision
	// MemEnabled starts as the caller's default and can be flipped per item.
	MemEnabled bool
	Edited     bool
	// Scope/Project/Until/Reason are the ignore decision the reviewer chose. They
	// are empty until `[i]` was answered, so the caller can tell "ignored
	// globally" from "ignored here" from "not ignored".
	Scope   string
	Until   string
	Reason  string
	HasHash bool

	base string
}

// Result is the reviewer's final say over one item.
type Result struct {
	ID         string
	Skill      string
	Decision   Decision
	MemEnabled bool
	Patched    string
	Edited     bool
	Scope      string
	Project    string
	Until      string
	Reason     string
}

// Outcome is everything the review screen decided. Discarded means the reviewer
// chose to throw the staged decisions away: the caller must then write nothing,
// because "quit" and "apply what I had already marked" are different promises.
type Outcome struct {
	Results   []Result
	Discarded bool
}

var (
	badgeStyle  = lipgloss.NewStyle().Bold(true)
	acceptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	skipStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	ignoreStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	addStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	delStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	hunkStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	mutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	listStyle   = lipgloss.NewStyle().PaddingRight(2)
	detailStyle = lipgloss.NewStyle()
)

type model struct {
	items     []Item
	cursor    int
	expand    bool
	paneHints bool
	history   []int
	width     int
	height    int
	quit      bool
	menu      *menu
	// offset scrolls the detail pane. A diff of a long skill is taller than any
	// terminal, and without this the reviewer can only see its first screenful.
	offset    int
	discarded bool
}

// menuKind is which question is open. Both are modal: while a menu is up, the
// accept/skip keys are inert, because a stray `a` must never accept the collision
// the reviewer was in the middle of ignoring.
type menuKind int

const (
	menuIgnore menuKind = iota
	menuQuit
)

// menu is the one open modal. Ignore asks twice (scope, then an optional reason);
// quit asks once, because it discards staged decisions.
type menu struct {
	kind   menuKind
	step   int
	scope  string
	until  string
	reason string
	note   string
}

// Review runs the review screen. It returns the reviewer's decisions in input
// order; a quit leaves whatever was still pending as skipped by the caller.
func Review(items []Item) (Outcome, error) {
	if len(items) == 0 {
		return Outcome{}, nil
	}
	m := &model{items: items, width: 100, height: 40}
	program := tea.NewProgram(m, tea.WithAltScreen())
	final, err := program.Run()
	if err != nil {
		return Outcome{}, err
	}
	state, ok := final.(*model)
	if !ok {
		return Outcome{}, fmt.Errorf("review screen returned %T", final)
	}
	results := make([]Result, 0, len(state.items))
	for _, item := range state.items {
		results = append(results, Result{
			ID:         item.ID,
			Skill:      item.Skill,
			Decision:   item.Decision,
			MemEnabled: item.MemEnabled,
			Patched:    item.Patched,
			Edited:     item.Edited,
			Scope:      item.Scope,
			Project:    item.Project,
			Until:      item.Until,
			Reason:     item.Reason,
		})
	}
	return Outcome{Results: results, Discarded: state.discarded}, nil
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.menu != nil {
		return m.handleMenuKey(msg)
	}
	item := m.current()
	switch msg.String() {
	case "q", "ctrl+c":
		// Closing the screen is the one destructive action here: staged decisions
		// become skips. Ask, but only when there is something to lose.
		if m.decidedCount() == 0 {
			m.quit = true
			return m, tea.Quit
		}
		m.menu = &menu{kind: menuQuit}
		return m, nil
	case "esc":
		// esc means the same thing as q: closing the screen. Treating it as an
		// instant quit while q asks would make the safe key the destructive one.
		if m.decidedCount() == 0 {
			m.quit = true
			return m, tea.Quit
		}
		m.menu = &menu{kind: menuQuit}
		return m, nil
	case "down", "j", "tab":
		if m.cursor < len(m.items)-1 {
			m.cursor++
			m.offset = 0
		}
	case "up", "k", "shift+tab":
		if m.cursor > 0 {
			m.cursor--
			m.offset = 0
		}
	case "home", "g":
		m.cursor = 0
		m.offset = 0
	case "end", "G":
		m.cursor = len(m.items) - 1
		m.offset = 0
	case "pgdown", "ctrl+d":
		m.scroll(1)
	case "pgup", "ctrl+u":
		m.scroll(-1)
	case "a":
		m.decide(Accept)
	case "s":
		m.decide(Skip)
	case "i":
		// Ignore is not a one-key decision: global and project-scoped mean
		// different things, and the reason is what makes the ledger readable later.
		m.menu = &menu{kind: menuIgnore}
	case "u":
		m.undo()
	case "v":
		m.expand = !m.expand
		m.offset = 0
	case "t":
		m.paneHints = !m.paneHints
		m.offset = 0
	case "m":
		if item != nil {
			item.MemEnabled = !item.MemEnabled
		}
	case "e":
		return m, m.edit()
	case "enter":
		if item != nil && item.Decision == Pending {
			m.decide(Accept)
		}
	}
	return m, nil
}

// handleMenuKey drives whichever question is open. Every menu accepts esc as
// "cancel and keep the previous state": a sub-menu that cannot be backed out of
// turns a stray keystroke into a recorded decision.
func (m *model) handleMenuKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	current := m.menu
	key := msg.String()
	if key == "esc" || key == "ctrl+c" {
		m.menu = nil
		return m, nil
	}

	switch current.kind {
	case menuQuit:
		switch key {
		case "s", "enter":
			m.quit = true
			return m, tea.Quit
		case "d":
			// Discard is a third answer, not a synonym for "save": the reviewer who
			// closes the screen early may want the run to change nothing at all.
			m.discarded = true
			m.quit = true
			return m, tea.Quit
		case "c", "n", "q":
			m.menu = nil
		}
		return m, nil

	case menuIgnore:
		if current.step == 0 {
			switch key {
			case "1":
				current.scope = "global"
				current.until = ""
				current.step = 1
			case "2":
				current.scope = "project"
				current.until = ""
				current.step = 1
			case "3":
				// An ignore that expires on an upstream change needs a fingerprint to
				// compare against. Offering the key without one produced a ledger entry
				// that could never expire, which is a permanent ignore wearing the
				// wrong label.
				if item := m.current(); item == nil || !item.HasHash {
					return m, nil
				}
				current.scope = "global"
				current.until = "upstream_change"
				current.step = 1
			}
			return m, nil
		}
		// Step 1 is the optional one-line reason. Enter with nothing typed keeps
		// the ledger free of a sentence that says nothing.
		switch msg.Type {
		case tea.KeyEnter:
			m.commitIgnore(current.scope, current.until, strings.TrimSpace(current.reason))
			m.menu = nil
		case tea.KeyBackspace:
			runes := []rune(current.reason)
			if len(runes) > 0 {
				current.reason = string(runes[:len(runes)-1])
			}
		case tea.KeyRunes, tea.KeySpace:
			if len([]rune(current.reason)) < reasonLimit {
				current.reason += msg.String()
			}
		}
		return m, nil
	}
	return m, nil
}

// reasonLimit bounds the note without truncating a real explanation: a reviewer
// who needs more than this is writing documentation, not a comment.
const reasonLimit = 160

// commitIgnore records the choice on the current item and moves on, because the
// reviewer already answered the question the key opened.
func (m *model) commitIgnore(scope, until, reason string) {
	item := m.current()
	if item == nil {
		return
	}
	if scope == "project" && item.Project == "" {
		// A collision Stage 1 could not attribute to a project has no project
		// scope to record, so the narrower choice has to collapse to the wider
		// one rather than write an entry that covers nothing.
		scope = "global"
	}
	item.Scope = scope
	item.Until = until
	item.Reason = reason
	m.decide(Ignore)
}

// decidedCount is how many items the reviewer already answered, which is what
// makes quitting lose something.
func (m *model) decidedCount() int {
	total := 0
	for _, item := range m.items {
		if item.Decision != Pending {
			total++
		}
	}
	return total
}

// decide records a decision and moves on, because a reviewer who answers should not
// have to also hunt for the next row.
func (m *model) decide(decision Decision) {
	item := m.current()
	if item == nil {
		return
	}
	item.Decision = decision
	m.history = append(m.history, m.cursor)
	if m.cursor < len(m.items)-1 {
		m.cursor++
	}
}

func (m *model) undo() {
	if len(m.history) == 0 {
		return
	}
	last := m.history[len(m.history)-1]
	m.history = m.history[:len(m.history)-1]
	m.items[last].Decision = Pending
	m.cursor = last
}

func (m *model) current() *Item {
	if m.cursor < 0 || m.cursor >= len(m.items) {
		return nil
	}
	return &m.items[m.cursor]
}

// edit hands the patched markdown to $EDITOR and takes it back only if the
// frontmatter still validates — an editor session must not be able to write a skill
// every harness will reject.
func (m *model) edit() tea.Cmd {
	item := m.current()
	if item == nil {
		return nil
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	dir, err := os.MkdirTemp("", "memory-collider-edit-")
	if err != nil {
		item.Warnings = append(item.Warnings, "editor: "+err.Error())
		return nil
	}
	path := filepath.Join(dir, "SKILL.md")
	if err := paths.WriteSecretFile(path, []byte(item.Patched)); err != nil {
		item.Warnings = append(item.Warnings, "editor: "+err.Error())
		os.RemoveAll(dir)
		return nil
	}
	parts := strings.Fields(editor)
	if len(parts) == 0 {
		// `EDITOR=" "` reaches here as an empty program list, and indexing it used
		// to panic the whole review screen. Say so and open the usual editor.
		parts = []string{"vi"}
		item.Warnings = append(item.Warnings, fmt.Sprintf("editor: %q names no command; using vi", editor))
	}
	args := append(parts[1:], path)
	command := exec.Command(parts[0], args...)
	return tea.ExecProcess(command, func(err error) tea.Msg {
		defer os.RemoveAll(dir)
		edited, readErr := os.ReadFile(path)
		switch {
		case err != nil:
			item.Warnings = append(item.Warnings, "editor: "+err.Error())
		case readErr != nil:
			item.Warnings = append(item.Warnings, "editor: "+readErr.Error())
		case string(edited) == item.Patched:
			return nil
		default:
			meta, _, parseErr := skill.Parse(string(edited))
			if parseErr != nil {
				item.Warnings = append(item.Warnings, fmt.Sprintf("edit rejected: %v", parseErr))
				return nil
			}
			// An empty name means the frontmatter is gone: an edited skill that
			// cannot say what it is must not be written over the canonical copy.
			if meta.Name != item.Skill {
				item.Warnings = append(item.Warnings, fmt.Sprintf("edit rejected: name %q does not match the bound skill %q", meta.Name, item.Skill))
				return nil
			}
			item.Patched = string(edited)
			item.Diff = patch.Diff(item.base, item.Patched)
			item.Edited = true
		}
		return nil
	})
}

// WithBase supplies the pre-patch text so a hand edit can re-render the diff. The
// TUI never reads the file itself: it shows what the caller planned.
func (i *Item) WithBase(base string) *Item {
	i.base = base
	return i
}

// Base returns the pre-patch text WithBase supplied. The native review window
// needs the same input when it re-renders a hand edit; keeping it private is
// what prevents either UI from reading the target file behind the caller's back.
func (i *Item) Base() string { return i.base }

func (m *model) View() string {
	listWidth, detailWidth, twoColumn := m.layout()

	var b strings.Builder
	accepted, skipped, ignored := m.counts()
	header := fmt.Sprintf("Memory Collider apply — %d collision(s)   accept %d · skip %d · ignore %d",
		len(m.items), accepted, skipped, ignored)
	b.WriteString(titleStyle.Render(wrap(header, m.textWidth())))
	b.WriteString("\n")
	b.WriteString(mutedStyle.Render(strings.Repeat("─", min(m.width, 100))))
	b.WriteString("\n")

	// Below the split point every row already lives in one column, so the wide row
	// has nowhere to go: it is the compact form or it spills over the pane.
	list := m.listView(listWidth, twoColumn || listWidth < wideRowWidth)
	detail := ""
	if item := m.current(); item != nil {
		detail = m.trimDetail(m.detail(item, detailWidth))
	}
	if twoColumn {
		// Wide terminal: the list stays visible while the detail scrolls, so a
		// reviewer can compare two proposals without losing their place.
		body := lipgloss.JoinHorizontal(lipgloss.Top,
			listStyle.Width(listWidth).Render(list),
			detailStyle.Width(detailWidth).Render(detail))
		b.WriteString(body)
		b.WriteString("\n")
	} else {
		b.WriteString(list)
		if detail != "" {
			b.WriteString("\n")
			b.WriteString(mutedStyle.Render(strings.Repeat("─", listWidth)))
			b.WriteString("\n")
			b.WriteString(detail)
		}
	}

	b.WriteString("\n")
	b.WriteString(mutedStyle.Render(strings.Repeat("─", min(m.width, 100))))
	b.WriteString("\n")
	if m.menu != nil {
		b.WriteString(m.menuView(m.width))
		return b.String()
	}
	// Wrapped, not shortened: at 80 columns the full key map is two lines, and a
	// hint that runs past the pane is a hint nobody reads the end of.
	b.WriteString(mutedStyle.Render(wrap(
		"[a]ccept  [e]dit  [s]kip  [i]gnore  [v] evidence  [t] targets  [m] mem  [u]ndo  [pgup/pgdn] scroll  [q]uit",
		m.textWidth())))
	return b.String()
}

// trimDetail clips the detail pane to what fits and remembers the offset it
// settled on, so the next scroll starts from where the reviewer is looking.
func (m *model) trimDetail(detail string) string {
	lines := strings.Split(detail, "\n")
	visible := m.detailRows()
	if len(lines) <= visible {
		m.offset = 0
		return detail
	}
	if m.offset > len(lines)-visible {
		m.offset = len(lines) - visible
	}
	if m.offset < 0 {
		m.offset = 0
	}
	window := lines[m.offset:min(len(lines), m.offset+visible)]
	// Say where in the diff the reviewer is: a pane that starts mid-hunk without
	// a marker reads as a diff that starts mid-hunk.
	window[0] += mutedStyle.Render(fmt.Sprintf("  ↕ %d-%d/%d", m.offset+1, m.offset+len(window), len(lines)))
	return strings.Join(window, "\n")
}

// layout splits the screen: below splitAt columns a single column reads better
// than two cramped ones, and the list needs ~44 to show badge, skill and score
// without truncating every name.
func (m *model) layout() (listWidth, detailWidth int, twoColumn bool) {
	const (
		splitAt         = 96
		listWidthTarget = 48
	)
	width := m.textWidth()
	if width < splitAt {
		return width, width, false
	}
	return listWidthTarget, width - listWidthTarget - 2, true
}

// listView renders the collision rows. In two-column mode each row must fit in
// listWidthTarget, so the decision becomes a single glyph and the warning count
// lives in the detail pane; a wrapped row would desynchronise the columns.
// wideRowWidth is what the two-column row needs: marker, badge, skill, and status.
const wideRowWidth = 68

func (m *model) listView(width int, compact bool) string {
	var b strings.Builder
	for index := range m.items {
		item := &m.items[index]
		marker := "  "
		if index == m.cursor {
			marker = "▸ "
		}
		b.WriteString(marker)
		if compact {
			// The skill column takes whatever the fixed parts leave. Without this a
			// narrow terminal gets a row wider than its own pane, and every line
			// below it drifts.
			glyph := statusGlyph(*item) + " "
			badge := badgeStyle.Render(pad(truncate(item.CollisionType, 18), 18))
			available := width - cellWidth(marker)
			skillWidth := available - cellWidth(glyph) - 18 - 1 - 5
			if skillWidth < 6 {
				skillWidth = 6
			}
			row := glyph + badge + " " +
				pad(truncate(item.Skill, skillWidth), skillWidth+1) +
				fmt.Sprintf("%4.0f%%", item.Confidence*100)
			b.WriteString(truncate(row, available))
			b.WriteString("\n")
			continue
		}
		b.WriteString(badgeStyle.Render(pad(item.CollisionType, 18)))
		b.WriteString(" ")
		b.WriteString(pad(truncate(item.Skill, 28), 30))
		b.WriteString(fmt.Sprintf(" %4.0f%%  ", item.Confidence*100))
		b.WriteString(status(*item))
		if len(item.Warnings) > 0 {
			b.WriteString(skipStyle.Render(fmt.Sprintf("  ! %d warn", len(item.Warnings))))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// statusGlyph is the compact form of status(): one character, because a table
// with wrapped rows is not a table.
func statusGlyph(item Item) string {
	switch item.Decision {
	case Accept:
		return acceptStyle.Render("+")
	case Skip:
		return skipStyle.Render("-")
	case Ignore:
		return ignoreStyle.Render("~")
	default:
		return mutedStyle.Render("·")
	}
}

// styledPart is one coloured fragment of a line. Colours carry meaning here — the
// severity, whether a proposal will reach Nowledge Mem — so wrapping must keep them
// instead of flattening the line into plain text.
type styledPart struct {
	text  string
	style lipgloss.Style
}

// writeWrapped lays fragments out on as many lines as the width needs. A fragment
// is never split, and one wider than the whole line is truncated rather than left
// to spill over the pane.
func writeWrapped(b *strings.Builder, width int, parts ...styledPart) {
	used := 0
	for _, part := range parts {
		if used > 0 && used+cellWidth(part.text) > width {
			b.WriteString("\n")
			used = 0
			part.text = strings.TrimLeft(part.text, " ")
		}
		if used == 0 && cellWidth(part.text) > width {
			part.text = truncate(part.text, width)
		}
		b.WriteString(part.style.Render(part.text))
		used += cellWidth(part.text)
	}
	b.WriteString("\n")
}

func (m *model) detail(item *Item, width int) string {
	var b strings.Builder
	// Progress first: a reviewer needs to know how much attention is still owed
	// before deciding how much to spend on this one.
	b.WriteString(titleStyle.Render(wrap(
		fmt.Sprintf("[%d/%d]  %s  ·  %s", m.cursor+1, len(m.items), item.ID, item.CollisionType), width)))
	b.WriteString("\n")
	meta := []styledPart{{item.Skill, mutedStyle}}
	if item.Upstream != "" {
		meta = append(meta, styledPart{"   upstream " + item.Upstream, mutedStyle})
	}
	meta = append(meta, styledPart{
		fmt.Sprintf("   %.0f%%   %d tok", item.Confidence*100, item.TokensAfter), mutedStyle,
	})
	if item.Severity != "" {
		meta = append(meta, styledPart{"   " + item.Severity, severityStyle(item.Severity)})
	}
	meta = append(meta, styledPart{scopeLabel(item), mutedStyle})
	if item.MemEnabled {
		meta = append(meta, styledPart{"   mem: propose", mutedStyle})
	} else {
		meta = append(meta, styledPart{"   mem: off", skipStyle})
	}
	if item.Edited {
		meta = append(meta, styledPart{"   edited", acceptStyle})
	}
	writeWrapped(&b, width, meta...)
	if item.Decision == Ignore {
		b.WriteString(ignoreStyle.Render("ignored " + describeItemScope(*item)))
		b.WriteString("\n")
	}

	if item.Rationale != "" {
		b.WriteString(wrap(item.Rationale, width))
		b.WriteString("\n")
	}
	for _, warning := range item.Warnings {
		b.WriteString(skipStyle.Render("! " + warning))
		b.WriteString("\n")
	}

	if item.RuleChange != "" {
		b.WriteString(mutedStyle.Render("规则升级: "))
		b.WriteString(wrap(item.RuleChange, width-10))
		b.WriteString("\n")
	}
	if item.UpstreamRule != "" {
		b.WriteString(mutedStyle.Render("上游法则: "))
		b.WriteString(wrap(item.UpstreamRule, width-10))
		b.WriteString("\n")
	}
	if len(item.Evidence) > 0 {
		label := "证据摘录（已脱敏）:"
		if m.expand {
			label = "证据摘录（已脱敏，全文）:"
		}
		b.WriteString(mutedStyle.Render(label))
		b.WriteString("\n")
		limit := len(item.Evidence)
		if !m.expand && limit > 3 {
			limit = 3
		}
		for _, quote := range item.Evidence[:limit] {
			text := quote
			if !m.expand {
				text = truncate(quote, width-4)
			}
			b.WriteString("  │ " + wrap(text, width-4) + "\n")
		}
		if !m.expand && len(item.Evidence) > limit {
			b.WriteString(mutedStyle.Render(fmt.Sprintf("  … %d more ([v] expand)", len(item.Evidence)-limit)))
			b.WriteString("\n")
		}
	}

	if m.paneHints {
		if len(item.TargetPreview) > 0 {
			b.WriteString(mutedStyle.Render("四端编译目标:"))
			b.WriteString("\n")
			for _, line := range item.TargetPreview {
				b.WriteString("  " + truncate(line, width-2) + "\n")
			}
		}
		if len(item.MemPreview) > 0 {
			b.WriteString(mutedStyle.Render("Nowledge Mem payload:"))
			b.WriteString("\n")
			for _, line := range item.MemPreview {
				b.WriteString("  " + truncate(line, width-2) + "\n")
			}
		}
	}

	b.WriteString("\n")
	for _, line := range strings.Split(item.Diff, "\n") {
		for _, part := range wrapDiffLine(line, width) {
			b.WriteString(colorDiffLine(part))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// severityStyle colors the Stage 1 severity badge. `high` is the only value that
// earns a loud color: a screen where everything shouts gets read as if nothing does.
func severityStyle(severity string) lipgloss.Style {
	switch strings.ToLower(severity) {
	case "high":
		return delStyle
	case "medium":
		return skipStyle
	default:
		return mutedStyle
	}
}

// scopeLabel shows which project the collision belongs to, because the ignore
// sub-menu offers "this project only" and that offer is meaningless if the
// reviewer cannot see which project they are in.
func scopeLabel(item *Item) string {
	if item.Project == "" {
		return mutedStyle.Render("   global")
	}
	return mutedStyle.Render("   project:" + item.Project)
}

// describeItemScope is the phrase shown after an ignore was recorded.
func describeItemScope(item Item) string {
	scope := "globally"
	if item.Scope == "project" {
		scope = "in " + item.Project
	}
	if item.Until == "upstream_change" {
		return scope + " until the upstream changes"
	}
	return scope
}

// menuView renders the open question over the bottom of the screen, so the diff
// stays readable while the reviewer answers.
func (m *model) menuView(width int) string {
	current := m.menu
	var b strings.Builder
	switch current.kind {
	case menuQuit:
		b.WriteString(titleStyle.Render("Quit the review — what happens to what you decided?"))
		b.WriteString("\n")
		pending := 0
		for _, item := range m.items {
			if item.Decision == Pending {
				pending++
			}
		}
		b.WriteString(mutedStyle.Render(fmt.Sprintf("%d decision(s) staged, %d still pending.", m.decidedCount(), pending)))
		b.WriteString("\n")
		b.WriteString("[s] save what I decided and write it   [d] discard everything, write nothing   [c] stay here")
	case menuIgnore:
		item := m.current()
		if current.step == 0 {
			b.WriteString(titleStyle.Render("Ignore this collision — where?"))
			b.WriteString("\n")
			if item != nil {
				b.WriteString(mutedStyle.Render("  " + item.Skill + ":" + item.CollisionType))
				b.WriteString("\n")
			}
			b.WriteString("[1] global — never propose it again, in any project\n")
			location := "this project only"
			if item != nil && item.Project != "" {
				location = "this project only (" + item.Project + ")"
			} else if item != nil {
				location = "this project only (unknown project — recorded globally)"
			}
			b.WriteString("[2] " + location + "\n")
			b.WriteString(untilLine(item) + "\n")
			b.WriteString(mutedStyle.Render("[esc] cancel"))
			return b.String()
		}
		b.WriteString(titleStyle.Render("Reason (optional) — stored in the ledger"))
		b.WriteString("\n")
		b.WriteString("> " + current.reason)
		b.WriteString(mutedStyle.Render(fmt.Sprintf("   %d/%d", len([]rune(current.reason)), reasonLimit)))
		b.WriteString("\n")
		b.WriteString(mutedStyle.Render("[enter] record   [esc] cancel   [backspace] delete"))
	}
	_ = width
	return b.String()
}

// untilLine is the third option, which only exists when the caller could supply an
// upstream fingerprint. Offering it without one would record an expiry that can
// never be evaluated.
func untilLine(item *Item) string {
	const label = "[3] until this skill's upstream section changes — tell me again if it does"
	if item == nil || !item.HasHash {
		return mutedStyle.Render("[3] (unavailable: no cached upstream base to watch)")
	}
	return label
}

// wrapDiffLine splits one diff line at the column budget, indenting the
// continuation by the line's own marker so a wrapped hunk still reads as a
// table instead of collapsing to column zero.
func wrapDiffLine(line string, width int) []string {
	if width < 20 {
		width = 20
	}
	if cellWidth(line) <= width {
		return []string{line}
	}
	indent := 0
	for indent < len(line) && (line[indent] == ' ' || line[indent] == '+' || line[indent] == '-' || line[indent] == '@') {
		indent++
	}
	indentPad := strings.Repeat(" ", indent)
	rest := line
	var out []string
	for rest != "" {
		take := width
		if len(out) > 0 {
			take = width - indent
			if take < 10 {
				take = 10
			}
		}
		head, tail := cutCells(rest, take)
		if head == "" {
			// A single wide rune cannot fit the budget; keep one so the loop ends.
			head, tail = string([]rune(rest)[:1]), string([]rune(rest)[1:])
		}
		if len(out) > 0 {
			head = indentPad + head
		}
		out = append(out, head)
		rest = tail
	}
	return out
}

// scroll moves the detail pane by one screen. The real clamp happens in View,
// where the rendered line count is known; this only keeps the sign honest so a
// scroll up from the top is a no-op rather than a jump back to the first screen.
func (m *model) scroll(direction int) {
	page := m.detailRows() - 1
	if page < 1 {
		page = 1
	}
	m.offset += direction * page
	if m.offset < 0 {
		m.offset = 0
	}
}

// detailRows is how many lines the detail pane can show. The chrome is the title,
// two rules and the footer; in single-column mode the list takes part of the
// screen too, and the reviewer would otherwise lose sight of what they picked.
func (m *model) detailRows() int {
	rows := m.height
	if rows <= 0 {
		rows = 40
	}
	rows -= 6
	if _, _, twoColumn := m.layout(); !twoColumn {
		rows -= min(len(m.items), rows/2)
	}
	if rows < 5 {
		rows = 5
	}
	return rows
}

func (m *model) counts() (int, int, int) {
	var accepted, skipped, ignored int
	for _, item := range m.items {
		switch item.Decision {
		case Accept:
			accepted++
		case Skip:
			skipped++
		case Ignore:
			ignored++
		}
	}
	return accepted, skipped, ignored
}

func status(item Item) string {
	switch item.Decision {
	case Accept:
		return acceptStyle.Render("accept")
	case Skip:
		return skipStyle.Render("skip  ")
	case Ignore:
		return ignoreStyle.Render("ignore")
	default:
		// "…" read as truncation; a reviewer needs to know the row is undecided.
		return mutedStyle.Render("pending")
	}
}

func colorDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "@@"):
		return hunkStyle.Render(line)
	case strings.HasPrefix(line, "+"):
		return addStyle.Render(line)
	case strings.HasPrefix(line, "-"):
		return delStyle.Render(line)
	default:
		return line
	}
}

// cellWidth is how many terminal cells a string occupies. A CJK character takes
// two, so counting runes leaves Chinese text overflowing a pane the terminal sized
// in cells — the columns drift apart as soon as one row holds an ideograph.
func cellWidth(text string) int { return runewidth.StringWidth(text) }

func pad(text string, width int) string {
	if w := cellWidth(text); w < width {
		return text + strings.Repeat(" ", width-w)
	}
	return text
}

func truncate(text string, width int) string {
	text = strings.ReplaceAll(text, "\n", " ")
	if width <= 0 {
		return ""
	}
	if cellWidth(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	return runewidth.Truncate(text, width-1, "") + "…"
}

// wrap breaks text at the column budget in cells. Latin words break at spaces;
// a token wider than the budget — a Chinese sentence, which has no spaces at all,
// or a long path — is cut anywhere, because there is no space to break at.
func wrap(text string, width int) string {
	if width < 20 {
		width = 20
	}
	var lines []string
	for _, paragraph := range strings.Split(text, "\n") {
		lines = append(lines, wrapParagraph(paragraph, width)...)
	}
	return strings.Join(lines, "\n")
}

func wrapParagraph(text string, width int) []string {
	tokens := strings.Fields(text)
	if len(tokens) == 0 {
		return []string{""}
	}
	var lines []string
	line := ""
	for _, token := range tokens {
		switch {
		case line == "":
			line = token
		case cellWidth(line)+1+cellWidth(token) <= width:
			line += " " + token
		default:
			lines = append(lines, line)
			line = token
		}
		for cellWidth(line) > width {
			head, rest := cutCells(line, width)
			lines = append(lines, head)
			line = rest
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// cutCells splits text after at most width cells, never inside a wide character.
func cutCells(text string, width int) (string, string) {
	used := 0
	for index, r := range text {
		w := runewidth.RuneWidth(r)
		if used+w > width && used > 0 {
			return text[:index], text[index:]
		}
		used += w
	}
	return text, ""
}

// textWidth clamps the render width: a pty can report 0 columns, and a negative
// budget used to slice backwards.
func (m *model) textWidth() int {
	width := m.width
	if width <= 0 {
		width = 100
	}
	if width > 100 {
		width = 100
	}
	if width < 24 {
		width = 24
	}
	return width
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
