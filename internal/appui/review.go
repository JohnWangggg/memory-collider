package appui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/tui"
)

type reviewUI struct {
	items       []tui.Item
	cursor      int
	list        ui.ListState
	history     []int
	skinIndex   int
	editing     bool
	editIndex   int
	editDraft   string
	editError   string
	ignoreOpen  bool
	ignoreIndex int
	ignoreScope int
	ignoreNote  string
	ignoreError string
	confirmQuit bool
	finish      bool
	discard     bool
	window      *mygo.Window
}

// Review is the native-window counterpart of tui.Review. It owns no ledger,
// backup or compiler: the caller pre-renders every item and receives the same
// Decision-shaped answer back.
func Review(items []tui.Item, home string) (tui.Outcome, error) {
	if len(items) == 0 {
		return tui.Outcome{}, nil
	}
	prefs := loadUIPrefs(home)
	skinIndex := skinIndexFor(prefs.Skin)
	if skinIndex < 0 {
		skinIndex = 0
	}
	r := &reviewUI{items: items, skinIndex: skinIndex, editIndex: -1, ignoreIndex: -1}
	mygo.App.WhenReady(func() {
		r.window = mygo.NewWindow(mygo.WindowOptions{
			Title:   "Memory Collider Review",
			Width:   1180,
			Height:  780,
			Content: ui.View(r.view),
		})
		r.window.OnClose(func(e *mygo.CloseEvent) {
			if r.finish || r.decidedCount() == 0 {
				return
			}
			e.PreventDefault()
			r.confirmQuit = true
		})
	})
	err := mygo.App.Run()
	return r.outcome(), err
}

func (r *reviewUI) outcome() tui.Outcome {
	results := make([]tui.Result, 0, len(r.items))
	for _, item := range r.items {
		results = append(results, tui.Result{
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
	return tui.Outcome{Results: results, Discarded: r.discard}
}

func (r *reviewUI) view(c *ui.Context) {
	ui.Themed(c, skinForIndex(r.skinIndex)).Fill().Children(func() {
		r.body(c)
	})
}

func (r *reviewUI) body(c *ui.Context) {
	t := c.Theme()
	if r.editing && r.editIndex != r.cursor {
		r.cancelEdit()
	}
	if r.ignoreOpen && r.ignoreIndex != r.cursor {
		r.cancelIgnore()
	}
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		accepted, skipped, ignored := r.counts()
		ui.Row(c).AlignItems(ui.Center).Padding(14, 20).Gap(10).Children(func() {
			ui.Text(c, "碰撞审查").FontSize(18).Bold()
			ui.Textf(c, "%d 项 · 接受 %d · 跳过 %d · 忽略 %d", len(r.items), accepted, skipped, ignored).FontSize(12).TextColor(t.TextMuted)
			ui.Box(c).Grow(1)
			if ui.Button(c.Key("discard"), "放弃全部").Clicked() {
				r.discard = true
				r.finish = true
				r.window.Close()
			}
			if ui.PrimaryButton(c.Key("finish"), "完成审查").Clicked() {
				r.finish = true
				r.window.Close()
			}
		})
		hairline(c)
		ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(360).Shrink(0).Children(func() {
				r.list.Selected = &r.cursor
				r.list.Key = func(i int) any { return r.items[i].ID }
				r.list.Label = func(i int) string { return r.items[i].Skill + " " + r.items[i].CollisionType }
				ui.List(c, &r.list, len(r.items), func(i int) { r.reviewRow(c, &r.items[i]) }).Grow(1)
			})
			ui.Divider(c)
			if item := r.current(); item != nil {
				r.detail(c, item)
			}
		})
		if r.confirmQuit {
			hairline(c)
			ui.Row(c).AlignItems(ui.Center).Padding(12, 20).Gap(10).Background(t.Surface).Children(func() {
				ui.Textf(c, "已记录 %d 项决定。关闭前要写入这些决定，还是全部放弃？", r.decidedCount()).Grow(1).FontSize(12)
				if ui.Button(c.Key("quit-cancel"), "继续审查").Clicked() {
					r.confirmQuit = false
				}
				if ui.Button(c.Key("quit-discard"), "放弃全部").Clicked() {
					r.discard = true
					r.finish = true
					r.window.Close()
				}
				if ui.PrimaryButton(c.Key("quit-save"), "写入已定决定").Clicked() {
					r.finish = true
					r.window.Close()
				}
			})
		}
	})
}

func (r *reviewUI) reviewRow(c *ui.Context, item *tui.Item) {
	t := c.Theme()
	col := t.TextMuted
	mark := "·"
	switch item.Decision {
	case tui.Accept:
		col, mark = colCompliant, "✓"
	case tui.Skip:
		col, mark = t.Warning, "−"
	case tui.Ignore:
		col, mark = t.TextMuted, "~"
	}
	ui.Row(c).Padding(8, 10).Gap(9).AlignItems(ui.Center).Children(func() {
		ui.Text(c, mark).FontSize(13).Bold().TextColor(col).Width(16)
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			ui.Text(c, item.Skill).FontSize(13).SingleLine()
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, item.CollisionType).FontSize(11).TextColor(t.TextMuted)
				ui.Textf(c, "%.0f%%", item.Confidence*100).FontSize(11).TextColor(t.TextMuted)
				if item.Severity != "" {
					ui.Text(c, item.Severity).FontSize(11).TextColor(severityColor(c, item.Severity))
				}
			})
		})
	})
}

func (r *reviewUI) detail(c *ui.Context, item *tui.Item) {
	t := c.Theme()
	ui.Column(c).Grow(1).Fill().Padding(0, 22).Children(func() {
		ui.Scroll(c).Grow(1).Padding(12, 4).Children(func() {
			ui.Textf(c, "[%d/%d] %s · %s", r.cursor+1, len(r.items), item.ID, item.CollisionType).FontSize(17).Bold()
			ui.Row(c).Gap(12).Padding(8, 0).Children(func() {
				ui.Text(c, item.Skill).FontSize(12).TextColor(t.TextMuted)
				if item.Upstream != "" {
					ui.Text(c, "upstream "+item.Upstream).FontSize(12).TextColor(t.TextMuted)
				}
				ui.Textf(c, "%.0f%% · %d tok", item.Confidence*100, item.TokensAfter).FontSize(12).TextColor(t.TextMuted)
				if item.Severity != "" {
					ui.Text(c, item.Severity).FontSize(12).TextColor(severityColor(c, item.Severity))
				}
				if item.Project != "" {
					ui.Text(c, "project:"+item.Project).FontSize(12).TextColor(t.TextMuted)
				} else {
					ui.Text(c, "global").FontSize(12).TextColor(t.TextMuted)
				}
			})
			if item.Decision != tui.Pending {
				ui.Text(c, "当前决定："+decisionLabel(item.Decision)).FontSize(12).TextColor(decisionColor(c, item.Decision)).Padding(0, 0)
			}
			r.actionBar(c, item)
			if r.ignoreOpen {
				r.ignorePanel(c, item)
			}
			if item.Rationale != "" {
				sectionTitle(c, "判断理由")
				ui.Text(c, item.Rationale).FontSize(13)
			}
			for _, warning := range item.Warnings {
				ui.Text(c, "! "+warning).FontSize(12).TextColor(t.Warning).Padding(2, 0)
			}
			if item.RuleChange != "" {
				sectionTitle(c, "规则升级")
				ui.Text(c, item.RuleChange).FontSize(12)
			}
			if item.UpstreamRule != "" {
				sectionTitle(c, "上游法则")
				ui.Text(c, item.UpstreamRule).FontSize(12)
			}
			if len(item.Evidence) > 0 {
				sectionTitle(c, "证据摘录（已脱敏）")
				for _, quote := range item.Evidence {
					ui.Row(c).Padding(3, 0).Gap(8).Children(func() {
						ui.Text(c, "│").FontSize(12).TextColor(t.Accent)
						ui.Text(c, quote).FontSize(12).Grow(1)
					})
				}
			}
			if len(item.TargetPreview) > 0 {
				sectionTitle(c, "编译目标")
				ui.Text(c, strings.Join(item.TargetPreview, "\n")).FontSize(11).Font("monospace").TextColor(t.TextMuted)
			}
			if len(item.MemPreview) > 0 {
				sectionTitle(c, "Nowledge Mem payload")
				ui.Text(c, strings.Join(item.MemPreview, "\n")).FontSize(11).Font("monospace").TextColor(t.TextMuted)
			}
			if r.editing {
				r.editorPanel(c, item)
			} else {
				sectionTitle(c, "补丁 diff")
				diffView(c, item.Diff)
			}
		})
	})
}

func (r *reviewUI) actionBar(c *ui.Context, item *tui.Item) {
	t := c.Theme()
	ui.Row(c).Gap(8).Padding(12, 0).AlignItems(ui.Center).Children(func() {
		if ui.PrimaryButton(c.Key("accept"), "接受").Disabled(r.ignoreOpen || r.editing).Clicked() {
			r.decide(tui.Accept)
		}
		if ui.Button(c.Key("skip"), "跳过").Disabled(r.ignoreOpen || r.editing).Clicked() {
			r.decide(tui.Skip)
		}
		if ui.Button(c.Key("ignore"), "忽略…").Disabled(r.ignoreOpen || r.editing).Clicked() {
			r.ignoreOpen = true
			r.ignoreIndex = r.cursor
			r.ignoreScope = 0
			if item.Project != "" {
				r.ignoreScope = 1
			}
			r.ignoreNote = ""
			r.ignoreError = ""
		}
		mem := "Mem: 提议"
		if !item.MemEnabled {
			mem = "Mem: 关闭"
		}
		if ui.Button(c.Key("mem"), mem).Disabled(r.ignoreOpen || r.editing).Clicked() {
			item.MemEnabled = !item.MemEnabled
		}
		if ui.Button(c.Key("edit"), "编辑补丁").Disabled(r.ignoreOpen).Clicked() {
			if r.editing {
				r.cancelEdit()
			} else {
				r.editing = true
				r.editIndex = r.cursor
				r.editDraft = item.Patched
				r.editError = ""
			}
		}
		if ui.Button(c.Key("undo"), "撤销").Disabled(len(r.history) == 0 || r.ignoreOpen || r.editing).Clicked() {
			r.undo()
		}
		ui.Box(c).Grow(1)
		if item.Edited {
			ui.Text(c, "已手改").FontSize(11).TextColor(t.Success)
		}
	})
}

func (r *reviewUI) ignorePanel(c *ui.Context, item *tui.Item) {
	t := c.Theme()
	ui.Column(c).Padding(10, 12).Gap(8).Background(t.Surface).Radius(8).Children(func() {
		ui.Text(c, "忽略范围").FontSize(12).Bold()
		scope := r.ignoreScope
		if ui.Segmented(c.Key("ignore-scope"), &scope, "全局", "仅本项目", "上游变更前").Label("Ignore scope").Changed() {
			r.ignoreScope = scope
		}
		ui.TextInput(c.Key("ignore-note"), &r.ignoreNote).Placeholder("原因（可选，写入账本）").Label("Ignore reason")
		if r.ignoreError != "" {
			ui.Text(c, r.ignoreError).FontSize(11).TextColor(t.Danger)
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c.Key("ignore-cancel"), "取消").Clicked() {
				r.cancelIgnore()
			}
			if ui.PrimaryButton(c.Key("ignore-confirm"), "记录忽略").Clicked() {
				r.commitIgnore(item)
			}
		})
	})
}

func (r *reviewUI) editorPanel(c *ui.Context, item *tui.Item) {
	t := c.Theme()
	sectionTitle(c, "编辑补丁（保存前校验 frontmatter）")
	ui.TextArea(c.Key("editor-"+item.ID), &r.editDraft).Height(260).Font("monospace").Label("Patched skill")
	if r.editError != "" {
		ui.Text(c, r.editError).FontSize(11).TextColor(t.Danger).Padding(4, 0)
	}
	ui.Row(c).Gap(8).Padding(8, 0).Children(func() {
		if ui.Button(c.Key("edit-cancel"), "取消编辑").Clicked() {
			r.cancelEdit()
		}
		if ui.PrimaryButton(c.Key("edit-save"), "保存编辑").Clicked() {
			r.saveEdit(item)
		}
	})
}

func sectionTitle(c *ui.Context, label string) {
	ui.Text(c, label).FontSize(11).TextColor(c.Theme().TextMuted).Padding(16, 0)
}

func diffView(c *ui.Context, diff string) {
	if strings.TrimSpace(diff) == "" {
		ui.Text(c, "没有 diff 可显示").FontSize(12).TextColor(c.Theme().TextMuted)
		return
	}
	type block struct {
		kind byte
		text []string
	}
	var blocks []block
	for _, line := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		kind := byte(' ')
		if len(line) > 0 {
			kind = line[0]
		}
		if len(blocks) == 0 || blocks[len(blocks)-1].kind != kind {
			blocks = append(blocks, block{kind: kind})
		}
		blocks[len(blocks)-1].text = append(blocks[len(blocks)-1].text, line)
	}
	for _, b := range blocks {
		col := c.Theme().Text
		switch b.kind {
		case '+':
			col = colCompliant
		case '-':
			col = colViolated
		case '@':
			col = colAdded
		}
		ui.Text(c, strings.Join(b.text, "\n")).Font("monospace").FontSize(11).TextColor(col).Padding(1, 0)
	}
}

func severityColor(c *ui.Context, severity string) ui.Color {
	switch strings.ToLower(severity) {
	case "high":
		return c.Theme().Danger
	case "medium":
		return c.Theme().Warning
	default:
		return c.Theme().TextMuted
	}
}

func decisionLabel(d tui.Decision) string {
	switch d {
	case tui.Accept:
		return "接受"
	case tui.Skip:
		return "跳过"
	case tui.Ignore:
		return "忽略"
	default:
		return "待定"
	}
}

func decisionColor(c *ui.Context, d tui.Decision) ui.Color {
	switch d {
	case tui.Accept:
		return c.Theme().Success
	case tui.Skip:
		return c.Theme().Warning
	default:
		return c.Theme().TextMuted
	}
}

func (r *reviewUI) current() *tui.Item {
	if r.cursor < 0 || r.cursor >= len(r.items) {
		return nil
	}
	return &r.items[r.cursor]
}

func (r *reviewUI) decide(decision tui.Decision) {
	item := r.current()
	if item == nil {
		return
	}
	item.Decision = decision
	r.history = append(r.history, r.cursor)
	if r.cursor < len(r.items)-1 {
		r.cursor++
	}
}

func (r *reviewUI) undo() {
	if len(r.history) == 0 {
		return
	}
	last := r.history[len(r.history)-1]
	r.history = r.history[:len(r.history)-1]
	r.items[last].Decision = tui.Pending
	r.items[last].Scope = ""
	r.items[last].Until = ""
	r.items[last].Reason = ""
	r.cursor = last
}

func (r *reviewUI) counts() (accepted, skipped, ignored int) {
	for _, item := range r.items {
		switch item.Decision {
		case tui.Accept:
			accepted++
		case tui.Skip:
			skipped++
		case tui.Ignore:
			ignored++
		}
	}
	return
}

func (r *reviewUI) decidedCount() int {
	accepted, skipped, ignored := r.counts()
	return accepted + skipped + ignored
}

func (r *reviewUI) cancelIgnore() {
	r.ignoreOpen = false
	r.ignoreIndex = -1
	r.ignoreNote = ""
	r.ignoreError = ""
}

func (r *reviewUI) commitIgnore(item *tui.Item) {
	scope := "global"
	until := ""
	switch r.ignoreScope {
	case 1:
		scope = "project"
	case 2:
		if !item.HasHash {
			r.ignoreError = "没有可监视的上游指纹，不能使用“上游变更前”"
			return
		}
		scope = "global"
		until = "upstream_change"
	}
	if scope == "project" && item.Project == "" {
		scope = "global"
	}
	if len([]rune(r.ignoreNote)) > 160 {
		r.ignoreError = "原因最多 160 个字符"
		return
	}
	item.Scope = scope
	item.Until = until
	item.Reason = strings.TrimSpace(r.ignoreNote)
	r.cancelIgnore()
	r.decide(tui.Ignore)
}

func (r *reviewUI) cancelEdit() {
	r.editing = false
	r.editIndex = -1
	r.editDraft = ""
	r.editError = ""
}

func (r *reviewUI) saveEdit(item *tui.Item) {
	if r.editDraft == item.Patched {
		r.cancelEdit()
		return
	}
	meta, _, err := skill.Parse(r.editDraft)
	if err != nil {
		r.editError = fmt.Sprintf("edit rejected: %v", err)
		return
	}
	if meta.Name != item.Skill {
		r.editError = fmt.Sprintf("edit rejected: name %q does not match the bound skill %q", meta.Name, item.Skill)
		return
	}
	item.Patched = r.editDraft
	item.Diff = patch.Diff(item.Base(), item.Patched)
	item.Edited = true
	r.cancelEdit()
}
