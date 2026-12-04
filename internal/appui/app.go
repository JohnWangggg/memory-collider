package appui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// verdict colors, shared by the log and the per-rule evidence chips.
var (
	colCompliant  = ui.Hex("#3FB950")
	colViolated   = ui.Hex("#F85149")
	colUnobserved = ui.Hex("#8B949E")
	colAdded      = ui.Hex("#58A6FF")
	colMuted      = ui.Hex("#6E7681")
)

// app is the state the window shows. The snapshot loads once; the view reads
// it on the main thread every frame.
type app struct {
	snap     *Snapshot
	page     string
	sections map[string]bool
	chosen   int
	list     ui.ListState
	vlist    ui.ListState
	filter   string
}

// Run loads the snapshot and opens the window. It blocks until the window
// closes, like any GUI app's main loop.
func Run() error {
	a := &app{
		snap:     LoadSnapshot(),
		page:     "overview",
		sections: map[string]bool{"main": true},
	}
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   "Memory Collider",
			Width:   1080,
			Height:  720,
			Content: ui.View(a.view),
		})
	})
	return mygo.App.Run()
}

func (a *app) view(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Fill().Children(func() {
		// Sidebar: pages of the evidence machine.
		ui.Column(c).Width(200).Background(t.Surface).Children(func() {
			ui.Text(c, "Memory Collider").FontSize(15).Bold().Padding(18, 16)
			page := a.page
			if ui.Sidebar(c, &page, func() {
				open := a.sections["main"]
				ui.SidebarSection(c, "证据", &open, func() {
					ui.SidebarItem(c, "overview", nil, "总览")
					ui.SidebarItem(c, "trials", nil, "试用规则")
					ui.SidebarItem(c, "verdicts", nil, "裁决记录")
				})
				a.sections["main"] = open
			}).Grow(1).Label("Pages").Changed() {
				a.page = page
				a.chosen = 0
			}
			ui.Text(c, "只读视图 · 不写状态").FontSize(11).TextColor(t.TextMuted).Padding(12, 16)
		})
		// Content.
		ui.Column(c).Grow(1).Fill().Padding(0, 24).Children(func() {
			switch a.page {
			case "trials":
				a.trialsView(c)
			case "verdicts":
				a.verdictsView(c)
			default:
				a.overviewView(c)
			}
		})
	})
}

func (a *app) overviewView(c *ui.Context) {
	t := c.Theme()
	active, violated := 0, 0
	for _, r := range a.snap.Rules {
		if r.Action == "added" || r.Action == "adopted" {
			active++
			if r.Violated > 0 {
				violated++
			}
		}
	}
	compliant, viol, unobs := 0, 0, 0
	for _, v := range a.snap.Verdicts {
		switch v.Verdict {
		case "compliant":
			compliant++
		case "violated":
			viol++
		default:
			unobs++
		}
	}

	ui.Scroll(c).Fill().Children(func() {
		ui.Text(c, "总览").FontSize(24).Bold().Padding(20, 0)
		ui.Row(c).Gap(12).Padding(12, 0).Children(func() {
			a.statCard(c, "活跃试用规则", fmt.Sprint(active), colAdded)
			a.statCard(c, "有违规证据", fmt.Sprint(violated), colViolated)
			a.statCard(c, "裁决总量", fmt.Sprint(len(a.snap.Verdicts)), t.Text)
		})
		ui.Row(c).Gap(12).Padding(0, 0).Children(func() {
			a.statCard(c, "合规", fmt.Sprint(compliant), colCompliant)
			a.statCard(c, "违规", fmt.Sprint(viol), colViolated)
			a.statCard(c, "未观测", fmt.Sprint(unobs), colUnobserved)
		})
		ui.Text(c, "裁决构成").FontSize(15).Bold().Padding(24, 0)
		a.verdictBar(c, compliant, viol, unobs)
		ui.Text(c, "证据只在测量后积累：未观测不是违规，是还没轮到。").FontSize(12).TextColor(t.TextMuted).Padding(8, 0)
	})
}

func (a *app) statCard(c *ui.Context, label, value string, col ui.Color) {
	t := c.Theme()
	ui.Column(c).Grow(1).Background(t.Surface).Radius(10).Padding(14, 16).Gap(4).Children(func() {
		ui.Text(c, value).FontSize(28).Bold().TextColor(col)
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
	})
}

func (a *app) verdictBar(c *ui.Context, compliant, viol, unobs int) {
	legend := func(mark string, col ui.Color, label string, n int) {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, mark).TextColor(col)
			ui.Textf(c, "%s %d", label, n).FontSize(12)
		})
	}
	ui.Row(c).Gap(18).Padding(4, 0).Children(func() {
		legend("●", colCompliant, "合规", compliant)
		legend("●", colViolated, "违规", viol)
		legend("○", colUnobserved, "未观测", unobs)
	})
}

func (a *app) trialsView(c *ui.Context) {
	t := c.Theme()
	rules := a.snap.Rules
	var shown []int
	for i, r := range rules {
		if a.filter != "" {
			f := strings.ToLower(a.filter)
			if !strings.Contains(strings.ToLower(r.Text), f) && !strings.Contains(strings.ToLower(r.Skill), f) {
				continue
			}
		}
		shown = append(shown, i)
	}

	ui.Text(c, "试用规则").FontSize(24).Bold().Padding(20, 0)
	input := ui.TextInputBase(c, &a.filter).Placeholder("过滤规则或项目…").Label("Filter rules")
	input.Changed()
	ui.Divider(c).Padding(8, 0)

	a.list.Selected = &a.chosen
	a.list.Key = func(i int) any { return rules[shown[i]].Hash }
	a.list.Label = func(i int) string { return rules[shown[i]].Text }
	ui.List(c, &a.list, len(shown), func(i int) { a.trialRow(c, rules[shown[i]]) }).Grow(1).Children(func() {
		if len(shown) == 0 {
			ui.Text(c, "没有匹配的规则").TextColor(t.TextMuted).Padding(16)
		}
	})
	ui.Row(c).Padding(8, 0).Children(func() {
		ui.Textf(c, "%d / %d 条", len(shown), len(rules)).FontSize(11).TextColor(t.TextMuted)
	})
}

func (a *app) trialRow(c *ui.Context, r RuleState) {
	t := c.Theme()
	actionColor := colMuted
	switch r.Action {
	case "added", "adopted":
		actionColor = colAdded
	case "rolled_back":
		actionColor = colViolated
	case "distilled", "promoted":
		actionColor = colCompliant
	}
	ui.Row(c).Padding(8, 4).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			ui.Text(c, r.Text).FontSize(13).SingleLine()
			ui.Row(c).Gap(8).Children(func() {
				if r.Skill != "" {
					ui.Text(c, r.Skill).FontSize(11).TextColor(t.TextMuted)
				}
				ui.Text(c, actionLabel(r.Action)).FontSize(11).TextColor(actionColor)
			})
		})
		if r.Compliant > 0 {
			ui.Badge(c, fmt.Sprintf("✓ %d", r.Compliant)).TextColor(colCompliant)
		}
		if r.Violated > 0 {
			ui.Badge(c, fmt.Sprintf("✗ %d", r.Violated)).TextColor(colViolated)
		}
	})
}

func (a *app) verdictsView(c *ui.Context) {
	t := c.Theme()
	vs := a.snap.Verdicts
	ui.Text(c, "裁决记录").FontSize(24).Bold().Padding(20, 0)
	ui.Divider(c).Padding(8, 0)
	a.vlist.Key = func(i int) any { return vs[i].TS + vs[i].RuleHash }
	a.vlist.Label = func(i int) string { return vs[i].RuleText }
	ui.List(c, &a.vlist, len(vs), func(i int) { a.verdictRow(c, vs[i]) }).Grow(1).Children(func() {
		if len(vs) == 0 {
			ui.Text(c, "还没有裁决入账").TextColor(t.TextMuted).Padding(16)
		}
	})
}

func (a *app) verdictRow(c *ui.Context, v VerdictRow) {
	t := c.Theme()
	col := colUnobserved
	mark := "○"
	switch v.Verdict {
	case "compliant":
		col, mark = colCompliant, "●"
	case "violated":
		col, mark = colViolated, "●"
	}
	ui.Row(c).Padding(7, 4).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, mark).TextColor(col).FontSize(13)
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Text(c, trimTo(v.RuleText, 140)).FontSize(12).SingleLine()
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, shortSkill(v.Skill)).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, strings.TrimSuffix(strings.TrimPrefix(v.TS, "20"), "Z")).FontSize(11).TextColor(t.TextMuted)
			})
		})
		ui.Text(c, v.Verdict).FontSize(11).TextColor(col)
	})
}

func actionLabel(a string) string {
	switch a {
	case "added":
		return "试用中"
	case "adopted":
		return "已采用"
	case "promoted":
		return "已晋升"
	case "rolled_back":
		return "已回滚"
	case "distilled":
		return "已蒸馏"
	case "rejected":
		return "已拒绝"
	case "proposed":
		return "待审"
	}
	return a
}

func trimTo(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
