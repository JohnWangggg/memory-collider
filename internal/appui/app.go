package appui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	iconOverview = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="20" x2="12" y2="10"/><line x1="18" y1="20" x2="18" y2="4"/><line x1="6" y1="20" x2="6" y2="16"/></svg>`))
	iconTrials   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="8" y1="6" x2="21" y2="6"/><line x1="8" y1="12" x2="21" y2="12"/><line x1="8" y1="18" x2="21" y2="18"/><line x1="3" y1="6" x2="3.01" y2="6"/><line x1="3" y1="12" x2="3.01" y2="12"/><line x1="3" y1="18" x2="3.01" y2="18"/></svg>`))
	iconVerdicts = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg>`))
	iconSignals  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12h4l3-8 4 16 3-8h4"/></svg>`))
)

// skinObsidian is the first skin: bowel's flat-on-black language. Pure
// black ground, hairline separators, data as display type, yellow-green
// accent. More skins plug in here later; the window takes one at startup.
func skinObsidian() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = ui.Hex("#000000")
	t.Surface = ui.Hex("#101012")
	t.SurfaceHover = ui.Hex("#18181C")
	t.SurfacePressed = ui.Hex("#202026")
	t.Border = ui.Hex("#232328")
	t.Text = ui.Hex("#F2F2F5")
	t.TextMuted = ui.Hex("#7E7E88")
	t.Accent = ui.Hex("#C6F53F")
	t.AccentText = ui.Hex("#0A0A0A")
	return t
}

// skinPaper is the second skin: warm paper rather than a terminal. It keeps
// the same flat surfaces and hairline borders, but lifts the ground so long
// evidence reads like a document. The accent is deliberately interchangeable —
// blue for the quiet default, orange for people who want the evidence machine
// to feel more industrial.
func skinPaper(accent string) *ui.Theme {
	t := ui.LightTheme()
	t.Dark = false
	t.Background = ui.Hex("#F6F1E7")
	t.Surface = ui.Hex("#FFFDF8")
	t.SurfaceHover = ui.Hex("#EFE8DA")
	t.SurfacePressed = ui.Hex("#E4DAC8")
	t.Border = ui.Hex("#D8CFBD")
	t.Text = ui.Hex("#171713")
	t.TextMuted = ui.Hex("#6F695D")
	if accent == "orange" {
		t.Accent = ui.Hex("#D95F18")
		t.AccentHover = ui.Hex("#C65312")
		t.AccentPressed = ui.Hex("#AE480F")
	} else {
		t.Accent = ui.Hex("#2458D8")
		t.AccentHover = ui.Hex("#1F4CC0")
		t.AccentPressed = ui.Hex("#1A42A8")
	}
	t.AccentText = ui.Hex("#FFFFFF")
	t.InactiveAccent = t.Accent
	t.Danger = ui.Hex("#B42318")
	t.Warning = ui.Hex("#B54708")
	t.Success = ui.Hex("#067647")
	t.Selection = ui.Hex("#D9E4FF")
	if accent == "orange" {
		t.Selection = ui.Hex("#FFE1CC")
	}
	return t
}

func skinForIndex(index int) *ui.Theme {
	if index < 0 || index >= len(skinOrder) {
		return skinObsidian()
	}
	switch skinOrder[index] {
	case skinPaperBlueName:
		return skinPaper("blue")
	case skinPaperOrangeName:
		return skinPaper("orange")
	default:
		return skinObsidian()
	}
}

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
	snap          *Snapshot
	page          string
	sections      map[string]bool
	chosen        int
	list          ui.ListState
	vlist         ui.ListState
	filter        string
	skinIndex     int
	prefsNotice   string
	verdictFilter int
	projectFilter string
	home          string
}

// Run loads the snapshot and opens the window. It blocks until the window
// closes, like any GUI app's main loop. The home comes from the CLI so the
// global --home contract means the same thing on every command.
func Run(home string) error {
	prefs := loadUIPrefs(home)
	skinIndex := skinIndexFor(prefs.Skin)
	if skinIndex < 0 {
		skinIndex = 0
	}
	a := &app{
		snap:      LoadSnapshot(home),
		page:      "overview",
		sections:  map[string]bool{"main": true},
		skinIndex: skinIndex,
		home:      home,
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
	ui.Themed(c, skinForIndex(a.skinIndex)).Fill().Children(func() {
		a.body(c)
	})
}

func (a *app) body(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Stretch).Background(t.Background).Children(func() {
		// Sidebar: pages of the evidence machine.
		ui.Column(c).Width(200).Background(t.Surface).Children(func() {
			ui.Text(c, "Memory Collider").FontSize(15).Bold().Padding(18, 16)
			page := a.page
			if ui.Sidebar(c, &page, func() {
				open := a.sections["main"]
				ui.SidebarSection(c, "证据", &open, func() {
					ui.SidebarItem(c, "overview", iconOverview, "总览")
					ui.SidebarItem(c, "signals", iconSignals, "信号")
					ui.SidebarItem(c, "trials", iconTrials, "试用规则")
					ui.SidebarItem(c, "verdicts", iconVerdicts, "裁决记录")
				})
				a.sections["main"] = open
			}).Grow(1).Label("Pages").Changed() {
				a.page = page
				a.chosen = 0
			}
			ui.Text(c, "外观").FontSize(11).TextColor(t.TextMuted).Padding(8, 16)
			skin := a.skinIndex
			if ui.Segmented(c.Key("skin"), &skin, "黑", "纸蓝", "纸橙").FillEqually().Label("Skin").Changed() {
				a.skinIndex = skin
				if err := saveUIPrefs(a.home, uiPreferences{Skin: skinOrder[skin]}); err != nil {
					a.prefsNotice = "外观偏好写入失败: " + err.Error()
				} else {
					a.prefsNotice = ""
				}
			}
			if a.prefsNotice != "" {
				ui.Text(c, a.prefsNotice).FontSize(10).TextColor(t.Danger).Padding(6, 16)
			}
			ui.Text(c, "只读视图 · 不写证据账本").FontSize(11).TextColor(t.TextMuted).Padding(12, 16)
		})
		// Content.
		ui.Column(c).Grow(1).Fill().Padding(0, 24).Children(func() {
			switch a.page {
			case "signals":
				a.signalsView(c)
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

	ui.Scroll(c).Fill().Padding(0, 4).Children(func() {
		ui.Text(c, "证据机器").FontSize(12).TextColor(t.TextMuted).Padding(20, 0)
		ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, fmt.Sprint(active)).FontSize(52).Bold()
			ui.Text(c, "条规则在试用中").FontSize(15).TextColor(t.TextMuted).Padding(18, 0)
		})
		ui.Text(c, "巡逻自动测量它们是否被遵守；证据决定晋升还是回滚。").FontSize(12).TextColor(t.TextMuted).Padding(6, 0)
		// A window that shows fewer rows than the ledgers hold must say so: "nothing
		// recorded" and "nothing readable" look identical otherwise.
		for _, warning := range a.snap.Warnings {
			ui.Text(c, warning).FontSize(11).TextColor(colViolated).Padding(6, 0)
		}

		hairline(c)
		ui.Row(c).Children(func() {
			a.stat(c, "有违规证据", fmt.Sprint(violated), colViolated)
			a.stat(c, "裁决总量", fmt.Sprint(len(a.snap.Verdicts)), t.Text)
			a.stat(c, "合规", fmt.Sprint(compliant), colCompliant)
			a.stat(c, "违规", fmt.Sprint(viol), colViolated)
		})

		hairline(c)
		ui.Text(c, "裁决构成").FontSize(12).TextColor(t.TextMuted).Padding(0, 0)
		a.verdictBar(c, compliant, viol, unobs)
		ui.Text(c, "证据只在测量后积累：未观测不是违规，是还没轮到。").FontSize(11).TextColor(t.TextMuted).Padding(10, 0)
	})
}

// hairline is bowel's separator: 1px of border color, not a chunky bar.
func hairline(c *ui.Context) {
	ui.Row(c).Padding(10, 0).Children(func() {
		ui.Box(c).Grow(1).Height(1).Background(c.Theme().Border)
	})
}

// stat is one dense column of the grid: big number over a small muted
// label, bowel's data-as-display-type language.
func (a *app) stat(c *ui.Context, label, value string, col ui.Color) {
	ui.Column(c).Grow(1).Gap(2).Padding(8, 0).Children(func() {
		ui.Text(c, value).FontSize(30).Bold().TextColor(col)
		ui.Text(c, label).FontSize(11).TextColor(c.Theme().TextMuted)
	})
}

func (a *app) statCard(c *ui.Context, label, value string, col ui.Color) {
	t := c.Theme()
	ui.Column(c).Grow(1).Background(t.Surface).Radius(10).Padding(14, 16).Gap(4).Children(func() {
		ui.Text(c, value).FontSize(28).Bold().TextColor(col)
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
	})
}

func unobservedTrack(c *ui.Context) ui.Color {
	if c.Theme().Dark {
		return ui.Hex("#2A2A30")
	}
	return ui.Hex("#D9D2C3")
}

func (a *app) verdictBar(c *ui.Context, compliant, viol, unobs int) {
	total := compliant + viol + unobs
	if total > 0 {
		ui.Row(c).Padding(8, 0).Gap(2).Children(func() {
			seg := func(n int, col ui.Color) {
				if n > 0 {
					ui.Box(c).Grow(float32(n) / float32(total)).Height(10).Background(col)
				}
			}
			seg(compliant, colCompliant)
			seg(viol, colViolated)
			seg(unobs, unobservedTrack(c))
		})
	}
	legend := func(mark string, col ui.Color, label string, n int) {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, mark).FontSize(9).TextColor(col)
			ui.Textf(c, "%s %d", label, n).FontSize(11).TextColor(c.Theme().TextMuted)
		})
	}
	ui.Row(c).Gap(16).Padding(6, 0).Children(func() {
		legend("●", colCompliant, "合规", compliant)
		legend("●", colViolated, "违规", viol)
		legend("○", colUnobserved, "未观测", unobs)
	})
}

// signalsView is the operating picture: whether patrol spend is buying
// interruptions that matter, where probation rules are stuck, whether verdict
// evidence is thickening, and which skills are hurting now. It aggregates only
// ledgers and reports that already exist; the window remains a reader.
func (a *app) signalsView(c *ui.Context) {
	t := c.Theme()
	p := a.snap.Patrol
	ui.Scroll(c).Fill().Padding(0, 4).Children(func() {
		ui.Text(c, "信号面板").FontSize(12).TextColor(t.TextMuted).Padding(20, 0)
		ui.Row(c).Gap(10).Children(func() {
			a.statCard(c, "近 30 次报告", fmt.Sprint(p.Runs), t.Text)
			a.statCard(c, "值得打断", fmt.Sprint(p.HighValueRuns), colAdded)
			a.statCard(c, "验证碰撞", fmt.Sprint(p.Collisions), colCompliant)
			a.statCard(c, "复发", fmt.Sprint(p.Recurrences), colViolated)
		})
		ui.Row(c).Gap(10).Padding(8, 0).Children(func() {
			a.statCard(c, "网关成本", patrolCostLabel(p), t.Text)
			a.statCard(c, "输入 tokens", compactNumber(p.InTokens), t.Text)
			a.statCard(c, "输出 tokens", compactNumber(p.OutTokens), t.Text)
			a.statCard(c, "最近报告", shortStamp(p.LatestAt), t.Text)
		})
		costNote := "“值得打断”沿用巡逻通知标准：有验证碰撞或复发。成本只统计已定价调用，缺 pricing 不按零成本猜测。"
		if p.CostUnknownRuns > 0 {
			costNote = fmt.Sprintf("“值得打断”沿用巡逻通知标准：有验证碰撞或复发。%d / %d 次报告成本未知；面板只把已定价部分计入下限。", p.CostUnknownRuns, p.Runs)
		}
		ui.Text(c, costNote).FontSize(11).TextColor(t.TextMuted).Padding(8, 0)

		hairline(c)
		ui.Text(c, "试用漏斗").FontSize(12).TextColor(t.TextMuted).Padding(4, 0)
		ui.Row(c).Gap(8).Padding(6, 0).Children(func() {
			a.funnelStage(c, "待审", a.snap.Funnel.Proposed, t.Text)
			a.funnelStage(c, "试用中", a.snap.Funnel.Active, colAdded)
			a.funnelStage(c, "已晋升", a.snap.Funnel.Promoted, colCompliant)
			a.funnelStage(c, "已回滚", a.snap.Funnel.RolledBack, colViolated)
			a.funnelStage(c, "已拒绝", a.snap.Funnel.Rejected, colMuted)
			a.funnelStage(c, "已蒸馏", a.snap.Funnel.Distilled, colCompliant)
		})

		hairline(c)
		ui.Text(c, "裁决趋势").FontSize(12).TextColor(t.TextMuted).Padding(4, 0)
		if len(a.snap.Trend) == 0 {
			ui.Text(c, "还没有裁决趋势——巡逻轮换审计后，这里会显示最近七个有证据的日期").FontSize(12).TextColor(t.TextMuted).Padding(8, 0)
		}
		for _, point := range a.snap.Trend {
			a.trendRow(c, point)
		}

		hairline(c)
		ui.Text(c, "技能热点").FontSize(12).TextColor(t.TextMuted).Padding(4, 0)
		if len(a.snap.Skills) == 0 {
			ui.Text(c, "还没有技能信号——违规、合规或复发出现后，这里会按证据强度排序").FontSize(12).TextColor(t.TextMuted).Padding(8, 0)
		}
		for _, sig := range a.snap.Skills {
			a.skillSignalRow(c, sig)
		}
	})
}

func (a *app) funnelStage(c *ui.Context, label string, n int, col ui.Color) {
	t := c.Theme()
	ui.Column(c).Grow(1).Background(t.Surface).Radius(8).Padding(10, 12).Gap(2).Children(func() {
		ui.Text(c, fmt.Sprint(n)).FontSize(22).Bold().TextColor(col)
		ui.Text(c, label).FontSize(11).TextColor(t.TextMuted)
	})
}

func (a *app) trendRow(c *ui.Context, point VerdictTrendPoint) {
	t := c.Theme()
	total := point.Compliant + point.Violated + point.Unobserved
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(3, 0).Children(func() {
		ui.Column(c).Width(48).Children(func() {
			ui.Text(c, shortDay(point.Day)).FontSize(11).TextColor(t.TextMuted)
		})
		ui.Row(c).Grow(1).Height(8).Gap(1).Children(func() {
			seg := func(n int, col ui.Color) {
				if n > 0 && total > 0 {
					ui.Box(c).Grow(float32(n) / float32(total)).Height(8).Background(col)
				}
			}
			seg(point.Compliant, colCompliant)
			seg(point.Violated, colViolated)
			seg(point.Unobserved, unobservedTrack(c))
		})
		ui.Column(c).Width(92).Children(func() {
			ui.Textf(c, "✓%d ✗%d ○%d", point.Compliant, point.Violated, point.Unobserved).FontSize(10).TextColor(t.TextMuted)
		})
	})
}

func (a *app) skillSignalRow(c *ui.Context, sig SkillSignal) {
	t := c.Theme()
	evidence := sig.evidence()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(5, 0).Children(func() {
		ui.Column(c).Width(190).Children(func() {
			ui.Text(c, sig.Label).FontSize(12).SingleLine()
		})
		ui.Row(c).Grow(1).Height(8).Gap(1).Children(func() {
			seg := func(n int, col ui.Color) {
				if n > 0 && evidence > 0 {
					ui.Box(c).Grow(float32(n) / float32(evidence)).Height(8).Background(col)
				}
			}
			seg(sig.Compliant, colCompliant)
			seg(sig.Violated, colViolated)
			seg(sig.Unobserved, unobservedTrack(c))
		})
		ui.Column(c).Width(150).Children(func() {
			label := fmt.Sprintf("✓%d ✗%d ○%d", sig.Compliant, sig.Violated, sig.Unobserved)
			if sig.Recurrences > 0 {
				label += fmt.Sprintf("  复发%d", sig.Recurrences)
			}
			ui.Text(c, label).FontSize(10).TextColor(t.TextMuted)
		})
	})
}

func patrolCostLabel(p PatrolSummary) string {
	if p.Runs == 0 {
		return "—"
	}
	if p.CostUnknownRuns == 0 {
		return fmt.Sprintf("$%.4f", p.CostUSD)
	}
	if p.CostKnownRuns == 0 {
		return "未知"
	}
	return fmt.Sprintf("≥$%.4f", p.CostUSD)
}

// compactNumber shortens a count for a stat card. The thresholds round-trip: a
// value that would read "1000.0k" is promoted to millions instead, because a
// number nobody would write by hand reads as a bug in the panel.
func compactNumber(n int) string {
	if n >= 999950 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

func shortStamp(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	if ts == "" {
		return "—"
	}
	return ts
}

func shortDay(day string) string {
	if len(day) >= 10 {
		return day[5:10]
	}
	return day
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

	ui.Text(c, "试用规则").FontSize(12).TextColor(t.TextMuted).Padding(20, 0)
	input := ui.TextInputBase(c, &a.filter).Placeholder("过滤规则或项目…").Label("Filter rules")
	input.Changed()
	ui.Divider(c).Padding(8, 0)

	if a.chosen >= len(shown) {
		a.chosen = 0
	}
	ui.Row(c).Grow(1).Gap(0).Children(func() {
		ui.Column(c).Width(400).Shrink(0).Children(func() {
			a.list.Selected = &a.chosen
			a.list.Key = func(i int) any { return rules[shown[i]].Hash }
			a.list.Label = func(i int) string { return rules[shown[i]].Summary }
			ui.List(c, &a.list, len(shown), func(i int) { a.trialRow(c, rules[shown[i]]) }).Grow(1).Children(func() {
				if len(shown) == 0 {
					ui.Text(c, emptyTrialsText(len(rules) == 0)).TextColor(t.TextMuted).Padding(16)
				}
			})
			ui.Row(c).Padding(8, 0).Children(func() {
				ui.Textf(c, "%d / %d 条", len(shown), len(rules)).FontSize(11).TextColor(t.TextMuted)
			})
		})
		ui.Divider(c)
		if len(shown) > 0 {
			a.detailView(c, rules[shown[a.chosen]])
		}
	})
}

// detailView is the evidence drill-down for one rule: full text, lifecycle
// and the verdict timeline the audits have recorded against it.
func (a *app) detailView(c *ui.Context, r RuleState) {
	t := c.Theme()
	ui.Scroll(c).Grow(1).Padding(0, 20).Children(func() {
		ui.Text(c, "规则全文").FontSize(11).TextColor(t.TextMuted).Padding(16, 0)
		ui.Text(c, r.Text).FontSize(13)
		ui.Row(c).Gap(14).Padding(12, 0).Children(func() {
			ui.Text(c, actionLabel(r.Action)).FontSize(12).TextColor(colAdded)
			if r.Skill != "" {
				ui.Text(c, r.Skill).FontSize(12).TextColor(t.TextMuted)
			}
		})
		ui.Row(c).Gap(14).Padding(0, 0).Children(func() {
			chip := func(label string, n int, col ui.Color) {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "●").FontSize(10).TextColor(col)
					ui.Textf(c, "%s %d", label, n).FontSize(12)
				})
			}
			chip("合规", r.Compliant, colCompliant)
			chip("违规", r.Violated, colViolated)
			chip("未观测", r.Unobserved, colUnobserved)
		})
		ui.Text(c, "裁决时间线").FontSize(11).TextColor(t.TextMuted).Padding(20, 0)
		hist := a.snap.History[r.Hash]
		if len(hist) == 0 {
			ui.Text(c, "还没有裁决记录——轮换尚未覆盖或证据未出现").FontSize(12).TextColor(t.TextMuted).Padding(4, 0)
		}
		for _, v := range hist {
			col := colUnobserved
			mark := "○"
			switch v.Verdict {
			case "compliant":
				col, mark = colCompliant, "●"
			case "violated":
				col, mark = colViolated, "●"
			}
			ui.Row(c).Gap(8).Padding(3, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, mark).FontSize(11).TextColor(col)
				ui.Text(c, strings.TrimSuffix(strings.TrimPrefix(v.TS, "20"), "Z")).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, v.Verdict).FontSize(11).TextColor(col)
			})
		}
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
			ui.Text(c, r.Summary).FontSize(13).SingleLine()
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
	var shown []int
	for i, v := range vs {
		if a.verdictFilter != 0 {
			want := map[int]string{1: "compliant", 2: "violated", 3: "unobserved"}[a.verdictFilter]
			if v.Verdict != want {
				continue
			}
		}
		if strings.TrimSpace(a.projectFilter) != "" {
			needle := strings.ToLower(strings.TrimSpace(a.projectFilter))
			hay := strings.ToLower(v.Skill + " " + verdictProject(v.Skill))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		shown = append(shown, i)
	}

	ui.Text(c, "裁决记录").FontSize(12).TextColor(t.TextMuted).Padding(20, 0)
	ui.Row(c).Gap(12).AlignItems(ui.Center).Padding(0, 0).Children(func() {
		filter := a.verdictFilter
		if ui.Segmented(c.Key("verdict-filter"), &filter, "全部", "合规", "违规", "未观测").Label("Verdict kind").Changed() {
			a.verdictFilter = filter
		}
		ui.TextInputBase(c.Key("verdict-project"), &a.projectFilter).Placeholder("项目或 skill 过滤…").Width(220).Label("Filter verdict projects")
	})
	ui.Divider(c).Padding(8, 0)
	a.vlist.Key = func(i int) any { return vs[shown[i]].TS + vs[shown[i]].RuleHash }
	a.vlist.Label = func(i int) string { return vs[shown[i]].RuleText }
	ui.List(c, &a.vlist, len(shown), func(i int) { a.verdictRow(c, vs[shown[i]]) }).Grow(1).Children(func() {
		if len(shown) == 0 {
			ui.Text(c, emptyVerdictsText(len(vs) == 0)).TextColor(t.TextMuted).Padding(16)
		}
	})
	ui.Row(c).Padding(8, 0).Children(func() {
		ui.Textf(c, "%d / %d 条", len(shown), len(vs)).FontSize(11).TextColor(t.TextMuted)
	})
}

// verdictProject is the display form of a project-attributed audit row. Skill
// rows have no project; project rows carry project:<absolute path> as their
// skill because that is how the audit ledger joins them.
func verdictProject(skill string) string {
	if !strings.HasPrefix(skill, "project:") {
		return "skills"
	}
	path := strings.TrimPrefix(skill, "project:")
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 && i+1 < len(path) {
		base = path[i+1:]
	}
	return base
}

func emptyTrialsText(noRules bool) string {
	if noRules {
		return "还没有试用规则——碰撞审查或 trial adopt 通过后，规则会先在这里进入试用期"
	}
	return "没有匹配的试用规则——放宽过滤条件试试"
}

func emptyVerdictsText(noVerdicts bool) string {
	if noVerdicts {
		return "还没有裁决入账——巡逻轮换审计后，证据会在这里积累"
	}
	return "当前过滤条件下没有裁决——清空项目过滤或切换类别"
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

// trimTo collapses whitespace and cuts to at most n runes.
//
// It used to slice bytes, so a Chinese rule text was cut mid-rune and the panel
// rendered a replacement character. `strings.Fields` had already made the string
// valid UTF-8, which is why the damage looked like a font problem rather than a
// slicing bug. Runes, not bytes: every label in this window is user text.
func trimTo(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return s
}
