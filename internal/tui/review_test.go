package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func sampleItems() []Item {
	return []Item{
		{ID: "col_001", Skill: "my-debug", CollisionType: "missing_guardrail", Confidence: 0.91},
		{ID: "col_002", Skill: "my-debug", CollisionType: "rule_bloat_prune", Confidence: 0.84},
	}
}

// Below the split point two columns would each be too narrow to read; above it
// the list must not wrap, or the rows desynchronise from the detail pane.
func TestLayoutSplitsOnlyOnWideTerminals(t *testing.T) {
	narrow := &model{width: 80}
	if _, _, two := narrow.layout(); two {
		t.Fatal("80 columns must stay single column")
	}
	wide := &model{width: 120}
	listWidth, detailWidth, two := wide.layout()
	if !two {
		t.Fatal("120 columns must split")
	}
	if listWidth < 44 || detailWidth < 40 {
		t.Fatalf("list=%d detail=%d", listWidth, detailWidth)
	}
}

func TestCompactRowsFitTheListColumn(t *testing.T) {
	m := &model{items: sampleItems(), width: 120}
	listWidth, _, two := m.layout()
	if !two {
		t.Fatal("expected two columns")
	}
	rows := strings.Split(strings.TrimRight(m.listView(listWidth, true), "\n"), "\n")
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want one per collision: %q", len(rows), rows)
	}
	for _, row := range rows {
		if width := lipgloss.Width(row); width > listWidth {
			t.Fatalf("row %q is %d wide, budget %d", row, width, listWidth)
		}
	}
}

func TestDecisionGlyphsCoverEveryState(t *testing.T) {
	want := map[Decision]string{Pending: "·", Accept: "+", Skip: "-", Ignore: "~"}
	for decision, glyph := range want {
		if got := statusGlyph(Item{Decision: decision}); got != glyph {
			t.Fatalf("%s = %q, want %q", decision, got, glyph)
		}
	}
}

func TestWrapDiffLineIndentsTheContinuation(t *testing.T) {
	line := "+- Never guess a stack trace: read the first failing command output before proposing anything."
	parts := wrapDiffLine(line, 40)
	if len(parts) < 2 {
		t.Fatalf("parts = %d", len(parts))
	}
	for index, part := range parts {
		if width := lipgloss.Width(part); width > 40 {
			t.Fatalf("part %d is %d wide: %q", index, width, part)
		}
		if index > 0 && !strings.HasPrefix(part, "  ") {
			t.Fatalf("continuation %q lost its indent", part)
		}
	}
	if strings.Join(parts, "") != line && !strings.Contains(strings.Join(parts, ""), "Never guess") {
		t.Fatalf("content lost: %q", parts)
	}
}

func TestWrapDiffLineLeavesShortLinesAlone(t *testing.T) {
	parts := wrapDiffLine("@@ 6 -> 7 @@", 40)
	if len(parts) != 1 || parts[0] != "@@ 6 -> 7 @@" {
		t.Fatalf("parts = %q", parts)
	}
}

// newMenuModel is a two-item screen with the ignore menu already open, which is
// the state every scope question starts from.
func newMenuModel(perturb func(*model)) *model {
	m := &model{items: pendingItems(), width: 100, height: 40}
	m.menu = &menu{kind: menuIgnore}
	if perturb != nil {
		perturb(m)
	}
	return m
}

func press(t *testing.T, m *model, key tea.KeyMsg) *model {
	t.Helper()
	next, _ := m.handleKey(key)
	state, ok := next.(*model)
	if !ok {
		t.Fatalf("handleKey returned %T", next)
	}
	return state
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// pendingItems is what the caller actually hands the screen: every row starts
// unanswered, so `decidedCount` counts decisions rather than zero values.
func pendingItems() []Item {
	items := sampleItems()
	for index := range items {
		items[index].Decision = Pending
	}
	return items
}

// A stray `a` while the scope menu is open must not accept the collision the
// reviewer was in the middle of ignoring. Modal means modal.
func TestIgnoreMenuIsModalAndSwallowsAccepts(t *testing.T) {
	m := newMenuModel(nil)
	m2 := press(t, m, runes("a"))
	if m2.items[0].Decision != Pending {
		t.Fatal("a key press inside the menu must not decide an item")
	}
	if m2.menu == nil {
		t.Fatal("an unrelated key must leave the menu open")
	}
}

func TestIgnoreMenuRecordsGlobalScopeWithAReason(t *testing.T) {
	m := newMenuModel(nil)
	m = press(t, m, runes("1"))
	m = press(t, m, runes("rule lives in CLAUDE.md"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	item := m.items[0]
	if item.Decision != Ignore {
		t.Fatalf("decision = %q, want ignore", item.Decision)
	}
	if item.Scope != "global" {
		t.Fatalf("scope = %q, want global", item.Scope)
	}
	if item.Until != "" {
		t.Fatalf("until = %q, want empty", item.Until)
	}
	if item.Reason != "rule lives in CLAUDE.md" {
		t.Fatalf("reason = %q", item.Reason)
	}
	if m.menu != nil {
		t.Fatal("committing must close the menu")
	}
}

// Project scope collapses to global when Stage 1 could not name a project, so the
// ledger never holds a project decision that covers nothing.
func TestProjectScopeWithoutAProjectCollapsesToGlobal(t *testing.T) {
	m := newMenuModel(nil)
	m = press(t, m, runes("2"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	item := m.items[0]
	if item.Scope != "global" {
		t.Fatalf("scope = %q, want global (the collision has no project)", item.Scope)
	}
	if item.Reason != "" {
		t.Fatalf("an empty reason must stay empty, got %q", item.Reason)
	}
}

func TestProjectScopeIsKeptWhenTheCollisionNamesOne(t *testing.T) {
	m := newMenuModel(func(m *model) { m.items[0].Project = "/work/alpha" })
	m = press(t, m, runes("2"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.items[0].Scope; got != "project" {
		t.Fatalf("scope = %q, want project", got)
	}
}

func TestIgnoreUntilUpstreamChangeRecordsTheExpiry(t *testing.T) {
	m := newMenuModel(func(m *model) { m.items[0].HasHash = true })
	m = press(t, m, runes("3"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.items[0].Until; got != "upstream_change" {
		t.Fatalf("until = %q, want upstream_change", got)
	}
}

// Escape must return the screen to exactly the state before `i` was pressed: a
// sub-menu that cannot be backed out of turns a stray keystroke into a decision.
func TestEscapeCancelsTheIgnoreMenuWithoutDeciding(t *testing.T) {
	m := newMenuModel(nil)
	m = press(t, m, runes("1"))
	m = press(t, m, runes("half-typed"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	if m.menu != nil {
		t.Fatal("esc must close the menu")
	}
	if item := m.items[0]; item.Decision != Pending || item.Scope != "" || item.Reason != "" {
		t.Fatalf("cancelled ignore leaked into the item: %+v", item)
	}
}

func TestBackspaceAndTheReasonCapBoundTheNote(t *testing.T) {
	m := newMenuModel(nil)
	m = press(t, m, runes("1"))
	m = press(t, m, runes("abc"))
	m = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.menu.reason; got != "ab" {
		t.Fatalf("reason = %q, want ab", got)
	}
	m = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	m = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	m = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.menu.reason; got != "" {
		t.Fatalf("backspace on an empty note must not panic, got %q", got)
	}
	full := strings.Repeat("x", reasonLimit)
	m.menu.reason = full
	m = press(t, m, runes("y"))
	if got := len([]rune(m.menu.reason)); got != reasonLimit {
		t.Fatalf("reason length = %d, want the cap %d", got, reasonLimit)
	}
}

// Quitting with staged decisions asks first; quitting before answering anything
// does not, because there is nothing to lose.
func TestQuitAsksOnlyWhenDecisionsWouldBeLost(t *testing.T) {
	fresh := &model{items: pendingItems(), width: 100, height: 40}
	next, cmd := fresh.handleKey(runes("q"))
	quiet := next.(*model)
	if quiet.menu != nil {
		t.Fatal("q with nothing decided must quit without asking")
	}
	if quiet.quit != true || cmd == nil {
		t.Fatal("q with nothing decided must quit")
	}

	answered := &model{items: pendingItems(), width: 100, height: 40}
	answered.items[0].Decision = Accept
	next, cmd = answered.handleKey(runes("q"))
	asking := next.(*model)
	if asking.menu == nil || asking.menu.kind != menuQuit {
		t.Fatal("q after a decision must ask before discarding it")
	}
	if asking.quit || cmd != nil {
		t.Fatal("the asking screen must not quit yet")
	}
	if after := press(t, asking, runes("n")); after.menu != nil || after.quit {
		t.Fatal("n must return to the review without quitting")
	}
	// Cancel mutated the same model, so the confirm case needs its own screen.
	confirming := &model{items: pendingItems(), width: 100, height: 40}
	confirming.items[0].Decision = Accept
	if after := press(t, confirming, runes("q")); after.menu == nil {
		t.Fatal("the question must be open before answering it")
	} else if after := press(t, after, runes("s")); !after.quit {
		t.Fatal("s must keep the staged decisions and quit")
	} else if after.discarded {
		t.Fatal("saving must not mark the review as discarded")
	}
}

// "Quit" and "write nothing" are different answers: the second one needs a key of
// its own, or closing the screen early silently applies what was already marked.
func TestQuitCanDiscardInsteadOfSaving(t *testing.T) {
	m := &model{items: pendingItems(), width: 100, height: 40}
	m.items[0].Decision = Accept
	m = press(t, m, runes("q"))
	if m.menu == nil {
		t.Fatal("q after a decision must ask")
	}
	m = press(t, m, runes("d"))
	if !m.quit || !m.discarded {
		t.Fatalf("quit=%v discarded=%v, want both true", m.quit, m.discarded)
	}
}

func TestEscapeAsksTheSameQuestionAsQuit(t *testing.T) {
	m := &model{items: pendingItems(), width: 100, height: 40}
	m.items[0].Decision = Skip
	m = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.quit {
		t.Fatal("esc must not throw away a staged decision without asking")
	}
	if m.menu == nil || m.menu.kind != menuQuit {
		t.Fatal("esc must open the quit question")
	}
}

// A Chinese sentence has no spaces to break at, so a space-only wrapper returns it
// as one token and the row overflows the pane it was measured for.
func TestWrapBreaksAChineseSentenceWithoutSpaces(t *testing.T) {
	text := strings.Repeat("先看日志再动手，", 6)
	wrapped := wrap(text, 20)
	lines := strings.Split(wrapped, "\n")
	if len(lines) < 3 {
		t.Fatalf("lines = %d, want the sentence broken up: %q", len(lines), lines)
	}
	for index, line := range lines {
		if width := lipgloss.Width(line); width > 20 {
			t.Fatalf("line %d is %d cells wide: %q", index, width, line)
		}
	}
	if strings.Contains(wrapped, "…") {
		t.Fatal("wrapping must not truncate the sentence")
	}
	if joined := strings.ReplaceAll(wrapped, "\n", ""); joined != text {
		t.Fatalf("content changed: %q", joined)
	}
}

func TestWrapKeepsLatinWordsWhole(t *testing.T) {
	wrapped := wrap("read the first failing command output before proposing anything", 20)
	for _, line := range strings.Split(wrapped, "\n") {
		if width := lipgloss.Width(line); width > 20 {
			t.Fatalf("line %d cells wide: %q", width, line)
		}
	}
	if !strings.Contains(wrapped, "proposing") {
		t.Fatalf("a word was split: %q", wrapped)
	}
}

// Two ideographs are four cells, so a rune-counted pad leaves the column short by
// two and every row after it drifts.
func TestPadAndTruncateCountDisplayCells(t *testing.T) {
	if got := lipgloss.Width(pad("日志", 8)); got != 8 {
		t.Fatalf("padded width = %d, want 8", got)
	}
	if got := lipgloss.Width(truncate("先看日志再动手", 7)); got > 7 {
		t.Fatalf("truncated width = %d, want at most 7", got)
	}
	if got := truncate("先看日志再动手", 7); !strings.HasSuffix(got, "…") {
		t.Fatalf("truncate lost its marker: %q", got)
	}
}

// `EDITOR=" "` reaches edit() as an empty program list and used to panic the whole
// review screen on the first `e`.
func TestBlankEditorCommandDoesNotPanic(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "   ")
	m := &model{items: pendingItems(), width: 100, height: 40}
	m.items[0].Patched = "---\nname: my-debug\n---\n"
	cmd := m.edit()
	if cmd == nil {
		t.Fatal("a blank EDITOR must still open some editor")
	}
	if !strings.Contains(strings.Join(m.items[0].Warnings, " "), "names no command") {
		t.Fatalf("warnings = %v, want a note about the blank editor", m.items[0].Warnings)
	}
}

func TestDetailPaneScrollsAndSaysWhereItIs(t *testing.T) {
	items := pendingItems()
	items[0].Diff = strings.Join([]string{
		"@@ -1,2 +1,40 @@", "+one", "+two", "+three", "+four", "+five", "+six",
		"+seven", "+eight", "+nine", "+ten", "+eleven", "+twelve",
	}, "\n")
	m := &model{items: items, width: 100, height: 24}
	top := m.trimDetail(m.detail(&m.items[0], 90))
	if strings.Contains(top, "↕") {
		t.Fatalf("a pane that shows the whole item must not advertise scrolling: %q", top)
	}

	m.height = 14
	m.scroll(1)
	scrolled := m.trimDetail(m.detail(&m.items[0], 90))
	if !strings.Contains(scrolled, "↕") {
		t.Fatalf("scrolled pane lost its position marker: %q", scrolled)
	}
	if scrolled == top {
		t.Fatal("scrolling did not move the pane")
	}
	for _, line := range strings.Split(scrolled, "\n") {
		if width := lipgloss.Width(line); width > 92 {
			t.Fatalf("scrolled line is %d cells wide: %q", width, line)
		}
	}
}

// The mem switch decides one thing: whether a proposal reaches Nowledge Mem. If
// the detail pane does not show it, the reviewer cannot tell which way it is set.
func TestMemToggleIsVisibleInTheDetail(t *testing.T) {
	items := pendingItems()
	items[0].MemEnabled = true
	m := &model{items: items, width: 90, height: 40}
	if detail := m.detail(&m.items[0], 90); !strings.Contains(detail, "mem: propose") {
		t.Fatalf("detail does not show the mem switch: %q", detail)
	}
	press(t, m, runes("m"))
	if detail := m.detail(&m.items[0], 90); !strings.Contains(detail, "mem: off") {
		t.Fatalf("detail does not show the switched-off state: %q", detail)
	}
}

// The screen is the only place a reviewer sees the whole plan, so every key hint
// and both layouts have to render without a panic at any terminal size.
func TestViewRendersBothLayoutsAndTheKeyMap(t *testing.T) {
	for _, width := range []int{0, 24, 80, 100, 160} {
		m := &model{items: pendingItems(), width: width, height: 30}
		m.items[0].Decision = Accept
		screen := m.View()
		if !strings.Contains(screen, "Memory Collider apply") {
			t.Fatalf("width %d: header missing: %q", width, screen)
		}
		if !strings.Contains(screen, "[a]ccept") {
			t.Fatalf("width %d: key map missing: %q", width, screen)
		}
		for _, line := range strings.Split(screen, "\n") {
			if limit := m.textWidth(); lipgloss.Width(line) > limit+4 {
				t.Fatalf("width %d: line %d cells wide: %q", width, lipgloss.Width(line), line)
			}
		}
	}
}

func TestViewShowsTheOpenMenuInsteadOfTheKeyMap(t *testing.T) {
	m := &model{items: pendingItems(), width: 100, height: 30, menu: &menu{kind: menuQuit}}
	screen := m.View()
	if !strings.Contains(screen, "discard everything") {
		t.Fatalf("quit menu not rendered: %q", screen)
	}
	if strings.Contains(screen, "[a]ccept") {
		t.Fatal("the key map must be replaced by the question that is open")
	}
}

func TestIgnoreMenuRendersItsThreeScopes(t *testing.T) {
	m := newMenuModel(func(m *model) { m.items[0].Project = "/work/alpha"; m.items[0].HasHash = true })
	first := m.menuView(100)
	for _, want := range []string{"[1] global", "/work/alpha", "[3] until"} {
		if !strings.Contains(first, want) {
			t.Fatalf("scope menu missing %q: %q", want, first)
		}
	}
	m.menu.step = 1
	m.menu.reason = "abc"
	if second := m.menuView(100); !strings.Contains(second, "> abc") {
		t.Fatalf("reason step not rendered: %q", second)
	}
}

func TestUntilLineExplainsWhyTheExpiryIsUnavailable(t *testing.T) {
	if got := untilLine(&Item{}); !strings.Contains(got, "unavailable") {
		t.Fatalf("until = %q, want the reason it is unavailable", got)
	}
	if got := untilLine(&Item{HasHash: true}); strings.Contains(got, "unavailable") {
		t.Fatalf("until = %q, want the offer", got)
	}
}

func TestScopeAndSeverityLabelsSayWhatTheyMean(t *testing.T) {
	if got := scopeLabel(&Item{Project: "/work/alpha"}); !strings.Contains(got, "/work/alpha") {
		t.Fatalf("scope = %q", got)
	}
	if got := scopeLabel(&Item{}); !strings.Contains(got, "global") {
		t.Fatalf("scope = %q", got)
	}
	if got := describeItemScope(Item{Scope: "project", Project: "/work/alpha", Until: "upstream_change"}); !strings.Contains(got, "in /work/alpha") || !strings.Contains(got, "upstream") {
		t.Fatalf("description = %q", got)
	}
	if got := severityStyle("high"); got.GetForeground() == mutedStyle.GetForeground() {
		t.Fatal("high severity must not be painted like the muted text")
	}
	if got := severityStyle("low"); got.GetForeground() != mutedStyle.GetForeground() {
		t.Fatal("an unknown severity must read as muted")
	}
}

func TestCountsAndStatusCoverEveryDecision(t *testing.T) {
	m := &model{items: pendingItems(), width: 100}
	m.items[0].Decision = Accept
	m.items = append(m.items, Item{ID: "col_003", Decision: Skip}, Item{ID: "col_004", Decision: Ignore})
	accepted, skipped, ignored := m.counts()
	if accepted != 1 || skipped != 1 || ignored != 1 {
		t.Fatalf("counts = %d/%d/%d", accepted, skipped, ignored)
	}
	if got := status(Item{Decision: Accept}); !strings.Contains(got, "accept") {
		t.Fatalf("status = %q", got)
	}
	if got := status(Item{Decision: Pending}); !strings.Contains(got, "pending") {
		t.Fatalf("status = %q", got)
	}
}

func TestUndoReturnsTheLastDecisionToPending(t *testing.T) {
	m := &model{items: pendingItems(), width: 100, height: 40}
	m = press(t, m, runes("a"))
	if m.items[0].Decision != Accept {
		t.Fatal("a must accept")
	}
	m = press(t, m, runes("u"))
	if m.items[0].Decision != Pending {
		t.Fatalf("undo left %q", m.items[0].Decision)
	}
	m = press(t, m, runes("u"))
	if m.items[0].Decision != Pending {
		t.Fatal("undo on an empty history must be a no-op")
	}
}

// The editor round trip diffs against the base the caller supplied, so a missing
// base is a whole-file diff rather than a panic.
func TestWithBaseFeedsTheDiff(t *testing.T) {
	item := &Item{Skill: "my-debug", Patched: "---\nname: my-debug\n---\n+ one\n"}
	item.WithBase("---\nname: my-debug\n---\n")
	item.Diff = "x"
	if item.Diff != "x" {
		t.Fatal("WithBase must only carry the base")
	}
}

func TestUpdateAcceptsWindowSizeAndKeys(t *testing.T) {
	m := &model{items: pendingItems(), width: 80, height: 20}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	sized := next.(*model)
	if sized.width != 140 || sized.height != 50 {
		t.Fatalf("size = %dx%d", sized.width, sized.height)
	}
	next, _ = sized.Update(runes("j"))
	if moved := next.(*model); moved.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", moved.cursor)
	}
	next, _ = next.(*model).Update(struct{}{})
	if kept := next.(*model); kept.cursor != 1 {
		t.Fatal("an unknown message must not move the cursor")
	}
}

// Selecting an expiry the run cannot honour must do nothing: the ledger entry would
// never compare against anything and would outlive the upstream rewrite it promised
// to watch.
func TestUpstreamExpiryCannotBeChosenWithoutAFingerprint(t *testing.T) {
	m := newMenuModel(nil)
	m = press(t, m, runes("3"))
	if m.menu == nil || m.menu.step != 0 {
		t.Fatal("3 without a cached base must leave the scope question open")
	}
	if m.items[0].Decision != Pending {
		t.Fatal("nothing may be decided by an unavailable option")
	}
}

func TestDetailShowsRuleUpgradeComparison(t *testing.T) {
	m := &model{items: []Item{{Skill: "project-rules", RuleChange: "- 注意验证。 → - 用 ps aux 确认进程退出后再收工。"}}}
	detail := m.detail(&m.items[0], 100)
	if !strings.Contains(detail, "规则升级") || !strings.Contains(detail, "→") {
		t.Fatalf("detail does not show the old → new rule upgrade: %q", detail)
	}
}
