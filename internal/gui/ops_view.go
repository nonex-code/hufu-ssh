package gui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The 运维 window's task pages and the entries that open it (issue #41). The
// window is one column: a fixed header (host drop-down with status dots, the
// one-line conclusion, 体检 / 只读采集事实 / 导出报告…) → the tab strip → the
// scrolling page → the confirm strip pinned at the bottom of the window.

// ── shared widgets of the window ───────────────────────────────────────────

// opsCard is one rounded, bordered box on the window's background: the card the
// workbench pages and the runbook steps read alike at 1200×900 and 900×600.
func opsCard(c *ui.Context, t *ui.Theme, title string, fn func()) {
	ui.Column(c).FillWidth().Background(t.SurfaceHover).Border(1, t.Border).
		Radius(radiusCard).Padding(gapMid).Gap(gapSmall).Children(func() {
		if title != "" {
			section(c, t, title)
		}
		fn()
	})
}

// opsTint is a pale wash of one role colour: the badge backgrounds.
func opsTint(col ui.Color, t *ui.Theme) ui.Color { return col.Mix(t.Background, 0.84) }

// opsButton is one text button of the window. ButtonBase paints only its children
// and .Label() is the accessible name, so the label has to be a Text child
// through buttonText (issue #30: without it every button here was an empty box).
func opsButton(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	buttonText(c, el, label, t.Text)
	if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	if el.Clicked() {
		on()
	}
}

// opsPrimary is opsButton for the action a page exists for (体检, 确认执行):
// the accent background makes it the one thing the eye finds first.
func opsPrimary(c *ui.Context, t *ui.Theme, key, label string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(12, 4).Radius(radiusTab).
		Background(t.Accent)
	buttonText(c, el, label, t.AccentText)
	if el.Hovered() {
		el.Background(t.AccentHover)
	}
	if el.Clicked() {
		on()
	}
}

// opsChip is a selectable label (a filter, a boolean, an enum value): the
// chosen one carries the accent border and a pressed background.
func opsChip(c *ui.Context, t *ui.Theme, key, label string, active bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(controlH).Padding(10, 4).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border)
	color := t.TextMuted
	if active {
		el.Background(t.SurfacePressed).BorderColor(t.Accent)
		color = t.Text
	} else if el.Hovered() {
		el.Background(t.SurfacePressed)
	}
	buttonText(c, el, label, color)
	if el.Clicked() && !active {
		on()
	}
}

// opsChoice is a selectable chip whose Chinese title is the main text and whose
// machine name (a pack id, a profile id, a wrapper id) is the small subtitle:
// a user-facing title is never a machine id (issue #41 I).
func opsPickChip(c *ui.Context, t *ui.Theme, key, title, id string, active bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(title).Tooltip(title+" · "+id).
		Padding(10, 4).Radius(radiusTab).Gap(6).AlignItems(ui.Center).
		Background(t.Surface).Border(1, t.Border)
	if active {
		el.Background(t.SurfacePressed).BorderColor(t.Accent)
	} else if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	el.Children(func() {
		ui.Text(c, title).FontSize(fontSmall).SingleLine()
		ui.Text(c, id).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
	if el.Clicked() && !active {
		on()
	}
}

// opsRowAction is the small right-hand button of one row (整改, 预览, 详情). Its
// visible text is a short word; its accessible name says which row it belongs
// to, so a screen reader (and a test) can name the exact row.
func opsRowAction(c *ui.Context, t *ui.Theme, key, text, aria string, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(aria).Tooltip(aria).
		Height(24).Padding(10, 2).Radius(radiusTab).Background(t.SurfacePressed)
	buttonText(c, el, text, t.Accent)
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		on()
	}
}

// opsBadge is the coloured verdict pill of one finding: the word on a wash of
// its own colour, so the table scans by colour before it reads.
func opsBadge(c *ui.Context, t *ui.Theme, text string, col ui.Color) {
	ui.Row(c).Width(opsResultW).Height(20).Radius(6).
		Background(opsTint(col, t)).AlignItems(ui.Center).Justify(ui.Center).
		Children(func() {
			ui.Text(c, text).FontSize(fontMicro).Bold().TextColor(col)
		})
}

// opsPill is an auto-width tinted marker: the status marker beside a fact row.
func opsPill(c *ui.Context, t *ui.Theme, text string, col ui.Color) {
	ui.Row(c).Padding(3, 7).Radius(6).Background(opsTint(col, t)).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, text).FontSize(fontMicro).TextColor(col)
	})
}

// opsEmpty is a page with nothing in it yet: one sentence and what to press.
func opsEmpty(c *ui.Context, t *ui.Theme, title, hint string) {
	opsCard(c, t, "", func() {
		ui.Text(c, title).FontSize(fontBody)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// opsChips lays a set of chips out in a wrapping row: sixteen safe wrappers or
// five runbook titles do not fit on one line of a 900 pixel window.
func opsChips(c *ui.Context, fn func()) {
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(fn)
}

// opsLines splits an output block into its first max lines, so a chatty command
// cannot push the rest of the window away.
func opsLines(out string, max int) []string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = append(lines[:max], fmt.Sprintf(tr("… 其余 %d 行"), len(lines)-max))
	}
	return lines
}

// opsAllLines is the expanded form of opsLines: every line, capped so a huge
// output cannot hang the layout.
func opsAllLines(out string, max int) []string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = append(lines[:max], fmt.Sprintf(tr("… 其余 %d 行"), len(lines)-max))
	}
	return lines
}

// opsLineCount is how many lines an output block has.
func opsLineCount(out string) int {
	trimmed := strings.TrimRight(out, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// Column widths of the facts table and the finding table.
const (
	opsResultW  = 56
	opsFactKeyW = 130
	opsSceneW   = 260
)

// ── the window ─────────────────────────────────────────────────────────────

// opsWindowView is the 运维 workbench's whole content (issue #41): the fixed
// header, the five task pages under it (概览 / 巡检 / 事实 ‖ 整改 ‖ 场景), and
// the confirm strip pinned at the bottom of the window so a confirmation never
// scrolls out of sight.
func (a *App) opsWindowView(c *ui.Context) {
	t := a.applyTheme(c)
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeOps() })
	op := a.ensureOps()
	op.loadLists()
	op.ensureStatuses()
	hosts := a.opsHostNames()
	if op.host == "" {
		op.host = a.opsDefaultHost()
		op.loadCachedFacts(op.host)
	}
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		a.opsHeader(c, t, op, hosts)
		ui.Divider(c)
		if op.host == "" {
			a.opsNoHostsView(c, t)
			return
		}
		ui.Column(c).Grow(1).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).Children(func() {
			a.opsTabBar(c, t, op)
			if op.err != "" {
				ui.Text(c, op.err).FontSize(fontSmall).TextColor(t.Danger).SingleLine()
			}
			if op.exportMsg != "" {
				ui.Text(c, op.exportMsg).FontSize(fontSmall).TextColor(t.Success).SingleLine()
			}
			ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
				switch op.tab {
				case opsTabChecks:
					a.opsChecksView(c, t, op)
				case opsTabFacts:
					a.opsFactsView(c, t, op)
				case opsTabFix:
					a.opsFixView(c, t, op)
				case opsTabScenes:
					a.opsScenesView(c, t, op)
				default:
					a.opsOverviewView(c, t, op)
				}
			})
		})
		a.opsConfirmBar(c, t, op)
	})
}

// opsStatusDot paints one host's status dot: red any failure, yellow warnings
// only, green clean, grey never checked. The label names the host so the dot
// can be found and told apart.
func opsStatusDot(c *ui.Context, t *ui.Theme, op *opsState, host string) {
	st, ok := op.status(host)
	tone := opsStatusTone(ok && !st.At.IsZero(), st.Counts)
	ui.Row(c).Width(8).Height(8).Radius(4).Background(opsToneColor(tone, t)).
		Label(tr("状态点") + ":" + host)
}

// opsHeader is the fixed top bar: the host drop-down (each host with its
// status dot), the one-line conclusion, 体检, 只读采集事实 and 导出报告….
func (a *App) opsHeader(c *ui.Context, t *ui.Theme, op *opsState, hosts []string) {
	ui.Row(c).FillWidth().Padding(gapMid, gapWide).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("wrench")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("运维")).FontSize(fontPage).Bold()
		if len(hosts) > 0 {
			ui.Text(c, tr("主机")).FontSize(fontSmall).TextColor(t.TextMuted)
			labels := hosts
			// A temporary connection has no saved entry, but the window may
			// have opened on it: it stays in the list and stays selected.
			if op.host != "" && !slices.Contains(labels, op.host) {
				labels = append([]string{op.host}, labels...)
			}
			chosen := op.host
			sel := ui.SelectBase[string](c.Key("ops:host"), &chosen)
			sel.Trigger.Height(controlH).Padding(10, 4).Radius(radiusTab).
				Background(t.Surface).Border(1, t.Border).Gap(gapSmall).AlignItems(ui.Center)
			sel.Trigger.Children(func() {
				ui.Text(c, chosen).FontSize(fontSmall).SingleLine()
				ui.Text(c, "▾").FontSize(fontMicro).TextColor(t.TextMuted)
				opsStatusDot(c, t, op, chosen)
			})
			sel.Popup(func(panel ui.Element) {
				panel.Padding(4).Background(t.Surface).Border(1, t.Border).Radius(radiusTab).Gap(2)
				for _, h := range labels {
					it := sel.Item(h).Height(controlH).Padding(10, 4).Radius(radiusTab).
						Gap(gapSmall).AlignItems(ui.Center)
					if it.Highlighted() {
						it.Background(t.SurfaceHover)
					}
					h := h
					it.Children(func() {
						ui.Text(c, h).FontSize(fontSmall)
						opsStatusDot(c, t, op, h)
					})
				}
			})
			if sel.Trigger.Changed() && chosen != "" {
				a.opsSetHost(chosen)
			}
		}
		counts, at, has := op.conclusion()
		line := tr("还没体检过")
		if has {
			line = opsConclusionLine(opsHostStatus{Counts: counts, At: at}, true)
		}
		ui.Text(c, line).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine().Shrink(1)
		if op.busy {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		if op.host != "" {
			checkup := ui.ButtonBase(c.Key("ops:checkup")).Label(tr("体检")).Tooltip(tr("体检（巡检：采集事实 + 跑默认巡检）")).
				Height(controlH).Padding(12, 4).Radius(radiusTab).Background(t.Accent)
			buttonText(c, checkup, tr("体检"), t.AccentText)
			if checkup.Hovered() {
				checkup.Background(t.AccentHover)
			}
			if checkup.Clicked() {
				a.opsCheckup()
			}
			opsButton(c, t, "ops:facts:collect", tr("只读采集事实"), func() { a.collectFacts() })
			opsButton(c, t, "ops:export:report", tr("导出报告…"), func() { a.opsExportReport() })
		}
	})
}

// opsNoHostsView is the window with nothing to act on: no saved connection and
// no session. One sentence says what to do instead.
func (a *App) opsNoHostsView(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Children(func() {
		opsEmpty(c, t, tr("先添加或连接主机"),
			tr("运维窗口按主机工作：到『服务器管理』添加一台，或先连接一个会话。"))
	})
}

// opsTabRows are the five task pages, in three groups: 概览 · 巡检 · 事实 ‖
// 整改 ‖ 场景. The group number draws a hairline between groups.
var opsTabRows = []struct {
	key   string
	label string
	group int
}{
	{opsTabOverview, "概览", 0},
	{opsTabChecks, "巡检", 0},
	{opsTabFacts, "事实", 0},
	{opsTabFix, "整改", 1},
	{opsTabScenes, "场景", 2},
}

func (a *App) opsTabBar(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		lastGroup := -1
		for _, tab := range opsTabRows {
			if lastGroup >= 0 && tab.group != lastGroup {
				ui.Box(c).Width(1).Height(16).Background(t.Border).Margin(0, gapTight)
			}
			lastGroup = tab.group
			tab := tab
			active := op.tab == tab.key
			label := tr(tab.label)
			el := ui.ButtonBase(c.Key("ops:tab:"+tab.key)).Label(label).Tooltip(label).
				Height(controlH).Padding(12, 4).Radius(radiusTab).
				Background(t.Surface).Border(1, t.Border)
			color := t.TextMuted
			if active {
				el.Background(t.SurfacePressed).BorderColor(t.Accent)
				color = t.Text
			} else if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			buttonText(c, el, label, color)
			if el.Clicked() && !active {
				op.tab = tab.key
				op.err = ""
			}
		}
	})
}

// opsConfirmBar is the confirmation strip pinned at the bottom of the window
// (issue #41 E): it does not scroll with the page, so the human always sees
// what they are about to run and the two ways out of it.
func (a *App) opsConfirmBar(c *ui.Context, t *ui.Theme, op *opsState) {
	var (
		prompt string
		yes    func()
		no     func()
		yesKey string
		noKey  string
	)
	switch {
	case op.awaitConfirm:
		summary := opsActionSummary(op.safeSel, op.fields, op.plan)
		if addr := a.opsHostAddr(op.host); addr != "" {
			prompt = fmt.Sprintf(tr("确认对 %s（%s）执行「%s」？"), op.host, addr, summary)
		} else {
			prompt = fmt.Sprintf(tr("确认对 %s 执行「%s」？"), op.host, summary)
		}
		yes, no = a.opsSafeExecute, a.opsSafeCancelConfirm
		yesKey, noKey = "ops:safe:confirm:yes", "ops:safe:confirm:no"
	case op.rbConfirm:
		title := op.runbookInfo(op.rbSel).Title
		if title == "" {
			title = op.rbSel
		}
		prompt = tr("确认真实运行：") + tr(title)
		yes, no = func() { a.opsRunbookStart(false) }, a.opsRunbookCancel
		yesKey, noKey = "ops:rb:confirm:yes", "ops:rb:confirm:no"
	default:
		return
	}
	ui.Divider(c)
	ui.Row(c).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).AlignItems(ui.Center).
		Background(opsTint(t.Warning, t)).Children(func() {
		ui.Text(c, prompt).FontSize(fontSmall).Bold().TextColor(t.Warning).SingleLine().Shrink(1)
		ui.Spacer(c)
		opsPrimary(c, t, yesKey, tr("确认执行"), yes)
		opsButton(c, t, noKey, tr("取消"), no)
	})
}

// ── 概览 page ───────────────────────────────────────────────────────────────

func (a *App) opsOverviewView(c *ui.Context, t *ui.Theme, op *opsState) {
	counts, at, has := op.conclusion()
	// ① 结论横幅: 正常 / 需注意 / 有风险 in one big word, the counts and the time.
	word, col := tr("还没体检过"), t.TextMuted
	if has {
		word = opsVerdictWord(counts)
		col = opsToneColor(opsStatusTone(true, counts), t)
	}
	ui.Column(c).FillWidth().Background(opsTint(col, t)).Border(1, col).Radius(radiusCard).
		Padding(gapMid).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, word).FontSize(fontPage).Bold().TextColor(col)
			if has {
				ui.Text(c, fmt.Sprintf(tr("通过 %d · 失败 %d · 警告 %d · 跳过 %d"),
					counts.Pass, counts.Fail, counts.Warn, counts.Skip)).
					FontSize(fontSmall).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			if has && !at.IsZero() {
				ui.Text(c, tr("体检时间 ")+at.Format("2006-01-02 15:04:05")).
					FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
	})

	// ② 体检趋势 (issue #41 phase 3): the mini bar, 上次体检, the expandable
	// history list and 导出历史报告… live in ops_trends.go.
	a.opsTrendCard(c, t, op)

	// ③ 最该处理的: the top three failed/warned findings, each with a 整改 button
	// that jumps to 整改 and selects the action or runbook that fixes it.
	opsCard(c, t, tr("最该处理的"), func() {
		worst := opsWorst(op.currentFindings(), 3)
		if len(worst) == 0 {
			hint := tr("这份巡检没有失败或警告项，先不用处理什么。")
			if !has {
				hint = tr("还没体检过：点上面的「体检」看看这台主机有没有问题。")
			}
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		for _, f := range worst {
			f := f
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				opsBadge(c, t, string(f.Result), opsResultColor(f.Result, t))
				ui.Column(c).Grow(1).Shrink(1).Gap(1).Children(func() {
					ui.Text(c, opsFindingTitle(f)).FontSize(fontSmall).Bold().SingleLine()
					ui.Text(c, opsPlainEvidence(f)).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				})
				if _, ok := a.opsSuggestionFor(op, f); ok {
					opsRowAction(c, t, "ops:ov:fix:"+f.ID, tr("整改"),
						tr("整改")+"："+opsFindingTitle(f), func() { a.opsRemediate(f) })
				}
			})
		}
	})

	// ④ 摘要卡: the listening sockets at a glance; a click shows the facts.
	opsCard(c, t, tr("摘要"), func() {
		text := tr("还没有采集事实")
		if op.facts != nil {
			text = fmt.Sprintf(tr("已开放 %d 个"), len(op.facts.Net.Listening))
		}
		row := ui.ButtonBase(c.Key("ops:ov:listen")).Label(tr("看监听端口")).
			FillWidth().Height(controlH).Padding(8, 6).Radius(radiusTab).
			Gap(gapSmall).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, tr("监听端口")).FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Text(c, text).FontSize(fontSmall)
			ui.Spacer(c)
			ui.Text(c, "→").FontSize(fontBody).TextColor(t.Accent)
		})
		if row.Hovered() {
			row.Background(t.SurfaceHover)
		}
		if row.Clicked() {
			op.tab = opsTabFacts
			op.err = ""
		}
	})

	// ⑤ 最近做过的动作: at most three, newest first.
	opsCard(c, t, tr("最近做过的动作"), func() {
		acts := op.recentActions(op.host, 3)
		if len(acts) == 0 {
			ui.Text(c, tr("还没有做过改动主机的动作。")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		for _, act := range acts {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, shortAgo(act.At)).Width(84).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				ui.Text(c, act.Text).Grow(1).Shrink(1).FontSize(fontSmall).SingleLine()
			})
		}
	})

	// ⑥ 快捷入口.
	opsCard(c, t, tr("快捷入口"), func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "ops:ov:checkup", tr("体检"), func() { a.opsCheckup() })
			opsButton(c, t, "ops:ov:facts", tr("看事实"), func() { op.tab = opsTabFacts; op.err = "" })
			opsButton(c, t, "ops:ov:scenes", tr("按场景做…"), func() { op.tab = opsTabScenes; op.err = "" })
		})
	})
}

// ── 巡检 page ───────────────────────────────────────────────────────────────

// opsCheckFilters are the 巡检 page's result filters.
var opsCheckFilters = []struct {
	key   string
	label string
}{
	{"", "全部"},
	{"fail", "只看失败"},
	{"warn", "只看警告"},
	{"skip", "只看跳过"},
}

// opsVisibleFindings is what the 巡检 list shows: sorted fail → warn → skip →
// pass, filtered by result and with passes folded away by default.
func opsVisibleFindings(op *opsState) []checks.Finding {
	out := make([]checks.Finding, 0, len(op.findings))
	for _, f := range opsSortedFindings(op.findings) {
		switch op.checksFilter {
		case "fail":
			if f.Result != checks.Fail {
				continue
			}
		case "warn":
			if f.Result != checks.Warn {
				continue
			}
		case "skip":
			if f.Result != checks.Skip {
				continue
			}
		default:
			if f.Result == checks.Pass && op.foldPass {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

func (a *App) opsChecksView(c *ui.Context, t *ui.Theme, op *opsState) {
	// ① the pack/profile selector: Chinese title first, machine name small.
	opsCard(c, t, tr("策略包 / 配置档"), func() {
		opsChips(c, func() {
			for _, name := range op.packs {
				name := name
				opsPickChip(c, t, "ops:pack:"+name, op.packLabel(name), name,
					op.target == name && !op.targetProfile, func() { a.opsSelectTarget(name, false) })
			}
			for _, name := range op.profiles {
				name := name
				opsPickChip(c, t, "ops:profile:"+name, op.profileLabel(name), tr("配置档")+" · "+name,
					op.target == name && op.targetProfile, func() { a.opsSelectTarget(name, true) })
			}
		})
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:chk:run", tr("重新体检"), func() { a.opsCheckup() })
			opsButton(c, t, "ops:chk:cached", tr("用上次采集离线复算"), func() { a.runChecks(false) })
			if op.findingsFor != "" {
				ui.Text(c, tr("策略：")+op.findingsFor).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
	})
	if op.counts == nil {
		ui.Text(c, tr("选择策略包或配置档，然后运行巡检；「用上次采集离线复算」不连接主机。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}

	// ② the counts, the result filter and the 折叠通过的 switch.
	summary := opsCountsText(*op.counts)
	if op.findingsCache {
		summary += " · " + tr("基于缓存事实")
	}
	opsCard(c, t, summary, func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			for _, f := range opsCheckFilters {
				f := f
				opsChip(c, t, "ops:chk:filter:"+f.key, tr(f.label), op.checksFilter == f.key, func() {
					a.opsSetChecksFilter(f.key)
				})
			}
			ui.Box(c).Width(1).Height(16).Background(t.Border).Margin(0, gapTight)
			fold := ui.ButtonBase(c.Key("ops:chk:fold")).Label(tr("折叠通过的")).Tooltip(tr("折叠通过的")).
				Height(controlH).Padding(10, 4).Radius(radiusTab).Background(t.Surface).Border(1, t.Border)
			foldColor := t.TextMuted
			if op.foldPass {
				fold.Background(t.SurfacePressed).BorderColor(t.Accent)
				foldColor = t.Text
			}
			buttonText(c, fold, tr("折叠通过的"), foldColor)
			if fold.Hovered() {
				fold.Background(t.SurfaceHover)
			}
			if fold.Clicked() {
				op.foldPass = !op.foldPass
			}
		})
	})

	// ③ 上次 vs 本次 (issue #41 phase 3): 新失败 / 已修复 / 第一次体检, in
	// ops_trends.go.
	a.opsCheckCompare(c, t, op)

	// ④ the list, fail → warn → skip → pass.
	rows := opsVisibleFindings(op)
	if len(rows) == 0 {
		ui.Text(c, tr("这个筛选下没有检查项。")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, "", func() {
		for _, f := range rows {
			f := f
			a.opsCheckRow(c, t, op, f)
		}
	})
}

// opsCheckRow is one finding row: verdict pill, Chinese title with the check id
// as a small subtitle, the plain-language evidence (the raw condition string
// stays under 详情), and 整改 when the finding maps to an action or runbook.
func (a *App) opsCheckRow(c *ui.Context, t *ui.Theme, op *opsState, f checks.Finding) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsBadge(c, t, string(f.Result), opsResultColor(f.Result, t))
			ui.Column(c).Grow(1).Shrink(1).Gap(1).Children(func() {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, opsFindingTitle(f)).FontSize(fontSmall).SingleLine().Shrink(1)
					ui.Text(c, f.ID).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Shrink(1)
				})
				ui.Text(c, opsPlainEvidence(f)).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
			opsRowAction(c, t, "ops:chk:detail:"+f.ID, tr("查看详情"),
				tr("查看详情")+"："+opsFindingTitle(f), func() { a.opsToggleCheckDetail(f.ID) })
			// 整改 only where there is something to fix: a passing or skipped
			// check offers no button even when its id matches a remedy.
			if f.Result == checks.Fail || f.Result == checks.Warn {
				if _, ok := a.opsSuggestionFor(op, f); ok {
					opsRowAction(c, t, "ops:chk:fix:"+f.ID, tr("整改"),
						tr("整改")+"："+opsFindingTitle(f), func() { a.opsRemediate(f) })
				}
			}
		})
		if op.checksOpen != nil && op.checksOpen[f.ID] {
			ui.Text(c, tr("原条件：")+f.Evidence).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
	})
}

// ── 事实 page ───────────────────────────────────────────────────────────────

func (a *App) opsFactsView(c *ui.Context, t *ui.Theme, op *opsState) {
	if op.facts == nil {
		opsEmpty(c, t, tr("还没有这台主机的事实快照"),
			tr("点上面的「只读采集事实」跑一次只读采集：系统、sshd、重启需求、账号、监听端口与防火墙。"))
		return
	}
	meta := fmt.Sprintf(tr("采集于 %s"), op.factsAt.Format("2006-01-02 15:04:05"))
	if op.factsFromCache {
		meta += " · " + tr("来自缓存")
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, meta).FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).Shrink(1).SingleLine()
		opsButton(c, t, "ops:facts:recollect", tr("重新采集"), func() { a.collectFacts() })
	})
	for _, g := range opsFactGroups(*op.facts) {
		opsCard(c, t, g.Title, func() {
			for _, row := range g.Rows {
				ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
					ui.Text(c, row.Label).Width(opsFactKeyW).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
					val := ui.Text(c, row.Value).Grow(1).Shrink(1).FontSize(fontSmall).SingleLine()
					if row.Mono {
						val = val.Font(mono)
					}
					if row.Badge != "" {
						opsPill(c, t, row.Badge, opsToneColor(row.Tone, t))
					}
				})
			}
		})
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		opsButton(c, t, "ops:facts:export", tr("导出快照"), func() { a.opsExportFacts() })
	})
}

// ── 场景 page (issue #43) ──────────────────────────────────────────────────

// opsScenesView is the 场景 page: the scene catalogue of this machine — every
// pack, profile and runbook with its optional metadata. The chips filter by
// category (全部 plus the categories that really exist), the search box narrows
// by title, id, description or tag, and each card shows its title, one
// sentence, category, source, size and last run on the selected host. 详情
// opens the definition below the grid; 运行 drives the same code 巡检 and 整改
// use: a check scene runs 体检 at once, a runbook scene opens its preview and
// stops at 试运行.
func (a *App) opsScenesView(c *ui.Context, t *ui.Theme, op *opsState) {
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("场景目录")).FontSize(fontCard).Bold()
			ui.Text(c, tr("点「运行」：巡检类立刻体检；流程类打开预览，停在试运行")).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsChip(c, t, "ops:scene:cat:all", tr("全部"), op.sceneCat == "", func() { a.opsSceneSetCat("") })
			for _, cat := range op.sceneCategories() {
				cat := cat
				opsChip(c, t, "ops:scene:cat:"+cat, tr(cat), op.sceneCat == cat, func() { a.opsSceneSetCat(cat) })
			}
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("ops:scene:search"), &op.sceneQuery).
				Label(tr("搜索场景")).
				Placeholder(tr("搜索场景（标题、id、说明或标签）")).Grow(1)
			opsButton(c, t, "ops:scene:new", tr("新建自定义策略包"), func() { a.opsPackNew() })
		})
		if op.packMsg != "" {
			ui.Text(c, op.packMsg).FontSize(fontSmall).TextColor(t.Success)
		}
		if op.packErr != "" {
			ui.Text(c, op.packErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		scenes := op.visibleScenes()
		if len(scenes) == 0 {
			opsEmpty(c, t, tr("这个筛选下没有场景"), tr("换一个分类，或清空搜索再试。"))
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapMid).GapY(gapMid).Children(func() {
			for _, sc := range scenes {
				sc := sc
				a.opsSceneCard(c, t, op, sc)
			}
		})
	})
	if sc, ok := op.sceneByID(op.sceneSel); ok {
		a.opsSceneDetail(c, t, op, sc)
	}
	if op.packEdit != nil {
		a.opsPackEditor(c, t, op)
	}
}

// opsSceneCard is one card of the catalogue: its title (a click opens the
// definition), category and source pills, size, one sentence, its last run on
// this host, and the 运行 / 查看详情 buttons. It is not a button itself: a
// button cannot hold two buttons, so the title is one and 运行 is the other.
func (a *App) opsSceneCard(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	selected := op.sceneSel == sc.id
	border := t.Border
	if selected {
		border = t.Accent
	}
	ui.Column(c).Width(opsSceneW).Radius(radiusCard).Padding(gapMid).Gap(gapSmall).
		AlignItems(ui.Start).Background(t.Surface).Border(1, border).Children(func() {
		title := ui.ButtonBase(c.Key("ops:scene:card:"+sc.id)).Label(sc.titleText()).
			Tooltip(tr("点开看这个场景的说明与定义")).Radius(radiusTab).Padding(0, 0)
		title.Children(func() {
			ui.Text(c, sc.titleText()).FontSize(fontBody).Bold().TextColor(t.Text).SingleLine()
		})
		if title.Clicked() {
			a.opsSceneToggle(sc.id)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(2).AlignItems(ui.Center).Children(func() {
			opsPill(c, t, tr(sc.category), t.Accent)
			opsPill(c, t, tr(opsSceneSourceLabel(sc.source)), opsSceneSourceTone(t, sc.source))
			opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
			ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Text(c, sc.descText()).FontSize(fontSmall).TextColor(t.TextMuted)
		if run, ok := op.sceneRun(op.host, sc.id); ok {
			ui.Text(c, opsSceneRunLine(sc, run)).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsRowAction(c, t, "ops:scene:run:"+sc.id, tr("运行"),
				tr("运行")+"："+sc.titleText(), func() { a.opsSceneRun(sc) })
			label := tr("查看详情")
			if selected {
				label = tr("收起")
			}
			opsRowAction(c, t, "ops:scene:detail:"+sc.id, label,
				label+"："+sc.titleText(), func() { a.opsSceneToggle(sc.id) })
		})
	})
}

// opsSceneDetail is the definition of the expanded card, below the grid: the
// description, category, tags and what it applies to, then the definition
// itself — a pack's every check (id, title, severity, operator, value) and raw
// JSON, a profile's member packs, or the runbook's full definition through
// opsRunbookDetailFor, the very view the 整改 page shows. The source pill says
// whether it is read-only; only a custom pack in ~/.hufu-ssh/policies offers
// 编辑 / 删除, and 复制为自定义 is always offered for a pack.
func (a *App) opsSceneDetail(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	opsCard(c, t, sc.titleText(), func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPill(c, t, tr(sc.category), t.Accent)
			opsPill(c, t, tr(opsSceneSourcePill(sc.source)), opsSceneSourceTone(t, sc.source))
			opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
			ui.Text(c, sc.id).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Text(c, sc.descText()).FontSize(fontSmall).TextColor(t.TextMuted)
		opsSceneMetaRows(c, t, sc)
		switch sc.kind {
		case opsSceneKindPack:
			a.opsScenePackDetail(c, t, op, sc)
		case opsSceneKindProfile:
			a.opsSceneProfileDetail(c, t, op, sc)
		default:
			rb, err := runbook.LoadByName(sc.id)
			if err != nil {
				ui.Text(c, fmt.Sprintf(tr("打不开这个处置流程（Runbook）：%s"), err.Error())).
					FontSize(fontSmall).TextColor(t.Danger)
				return
			}
			opsRunbookDetailFor(c, t, op, &rb)
		}
	})
}

// opsSceneAILabel is the AI badge of a scene (issue #44 phase 2): what the
// effective declaration — the scene's (or runbook steps') own `ai`, else the
// global AI participation — allows the in-app AI to do. It is a label only:
// the enforcement stays in opstools and the AI write tools.
func opsSceneAILabel(mode string) string {
	switch mode {
	case checks.AIModeAllow:
		return "AI 可执行"
	case checks.AIModeDeny:
		return "仅人处理"
	}
	return "需人确认"
}

// opsSceneAITone is the badge colour: allow green, deny red, ask amber.
func opsSceneAITone(t *ui.Theme, mode string) ui.Color {
	switch mode {
	case checks.AIModeAllow:
		return t.Success
	case checks.AIModeDeny:
		return t.Danger
	}
	return t.Warning
}

// opsSceneMetaRows is the optional metadata of the expanded scene beyond the
// description: its tags and what it applies to (stored and shown only).
func opsSceneMetaRows(c *ui.Context, t *ui.Theme, sc opsScene) {
	if len(sc.tags) > 0 {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("标签")+"：").FontSize(fontMicro).TextColor(t.TextMuted)
			for _, tag := range sc.tags {
				opsPill(c, t, tag, t.Accent)
			}
		})
	}
	if sc.applies == nil {
		return
	}
	if len(sc.applies.OS) > 0 {
		ui.Text(c, fmt.Sprintf(tr("适用系统：%s"), strings.Join(sc.applies.OS, ", "))).
			FontSize(fontMicro).TextColor(t.TextMuted)
	}
	if len(sc.applies.Requires) > 0 {
		ui.Text(c, fmt.Sprintf(tr("依赖：%s"), strings.Join(sc.applies.Requires, ", "))).
			FontSize(fontMicro).TextColor(t.TextMuted)
	}
}

// opsScenePackDetail is the pack half of the detail panel: every check as id,
// title, severity, operator and value, the copy / edit / delete actions the
// source allows, and the raw JSON.
func (a *App) opsScenePackDetail(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	pk, err := checks.LoadPack(sc.id)
	if err != nil {
		ui.Text(c, fmt.Sprintf(tr("打不开这个策略包：%s"), opsPackErrText(err))).
			FontSize(fontSmall).TextColor(t.Danger)
		return
	}
	ui.Text(c, tr("检查项")).FontSize(fontSmall).Bold()
	for _, ck := range pk.Checks {
		for i, line := range opsPackCheckLines(ck) {
			if i == 0 {
				ui.Text(c, "· "+line).FontSize(fontSmall)
				continue
			}
			ui.Text(c, "  "+line).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	}
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
		opsButton(c, t, "ops:pack:copy", tr("复制为自定义"), func() { a.opsPackCopy() })
		if sc.source == opsSceneSourceUser {
			opsButton(c, t, "ops:pack:edit", tr("编辑"), func() { a.opsPackEdit() })
			opsButton(c, t, "ops:pack:del", tr("删除"), func() { a.opsPackAskDelete() })
		}
	})
	if op.packDel {
		ui.Text(c, fmt.Sprintf(tr("确认删除自定义策略包 %s？删除后不能恢复。"), sc.id)).
			FontSize(fontSmall).Bold().TextColor(t.Warning)
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:pack:del:yes", tr("确认删除"), func() { a.opsPackDelete() })
			opsButton(c, t, "ops:pack:del:no", tr("取消"), func() { a.opsPackCancelDelete() })
		})
	}
	ui.Text(c, tr("原始 JSON")).FontSize(fontSmall).Bold()
	b, err := json.MarshalIndent(pk, "", "  ")
	if err != nil {
		ui.Text(c, err.Error()).FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		opsRunbookCode(c, line)
	}
}

// opsPackCheckLines is one check of a pack as the detail panel reads it: id and
// title, severity, then path, operator and value; a combined check (all / any)
// lists its children below it.
func opsPackCheckLines(ck checks.Check) []string {
	head := opsRunbookCheckLine(ck)
	if ck.Severity != "" {
		head += " · " + tr("级别") + " " + ck.Severity
	}
	switch {
	case len(ck.All) > 0:
		out := []string{head + " · all"}
		for _, child := range ck.All {
			out = append(out, opsPackCheckLines(child)...)
		}
		return out
	case len(ck.Any) > 0:
		out := []string{head + " · any"}
		for _, child := range ck.Any {
			out = append(out, opsPackCheckLines(child)...)
		}
		return out
	}
	op := ck.Op
	if op == "" {
		op = "eq"
	}
	head += fmt.Sprintf(" · %s %s %s", ck.Path, op, checks.Stringify(ck.Value))
	return []string{head}
}

// opsSceneProfileDetail is the profile half of the detail panel: the packs it
// runs together (title and id) and the raw JSON.
func (a *App) opsSceneProfileDetail(c *ui.Context, t *ui.Theme, op *opsState, sc opsScene) {
	pf, err := checks.LoadProfile(sc.id)
	if err != nil {
		ui.Text(c, fmt.Sprintf(tr("打不开这个配置档：%s"), opsPackErrText(err))).
			FontSize(fontSmall).TextColor(t.Danger)
		return
	}
	ui.Text(c, tr("包含的策略包")).FontSize(fontSmall).Bold()
	for _, name := range pf.Packs {
		ui.Text(c, "· "+fmt.Sprintf("%s（%s）", op.packLabel(name), name)).FontSize(fontSmall)
	}
	ui.Text(c, tr("原始 JSON")).FontSize(fontSmall).Bold()
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		ui.Text(c, err.Error()).FontSize(fontMicro).TextColor(t.Danger)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		opsRunbookCode(c, line)
	}
}

// opsPackEditor is the custom-pack JSON editor: one multi-line input, the
// 校验并保存 / 关闭编辑器 buttons and the Chinese reason the last save was
// refused. Nothing is written until checks.SavePack accepted the document.
func (a *App) opsPackEditor(c *ui.Context, t *ui.Theme, op *opsState) {
	ed := op.packEdit
	title := tr("新建自定义策略包")
	switch ed.mode {
	case "copy":
		title = tr("复制为自定义策略包")
	case "edit":
		title = tr("编辑自定义策略包")
	}
	opsCard(c, t, title, func() {
		ui.Text(c, fmt.Sprintf(tr("写一份策略包（schema %d）：每条检查是 path、all 或 any 加 op / value；保存前会先校验。"), checks.Schema)).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextArea(c.Key("ops:pack:editor"), &ed.text).Height(opsRunbookEditorH)
		if ed.err != "" {
			ui.Text(c, ed.err).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "ops:pack:editor:save", tr("校验并保存"), func() { a.opsPackSave() })
			opsButton(c, t, "ops:pack:editor:close", tr("关闭编辑器"), func() { a.opsPackEditorClose() })
			ui.Text(c, tr("保存到 ~/.hufu-ssh/policies/<id>.json；内置策略包和仓库里的文件不会被改动。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
}

// ── entries on the main window ─────────────────────────────────────────────

// opsStripHost is the host the title bar's 运维 button speaks for: the active
// session's host, otherwise the first configured connection.
func (a *App) opsStripHost() string {
	return a.opsDefaultHost()
}

// opsStripButton is the title bar's 运维 button (issue #41 H): a click opens
// the window; a status dot shows whether the host has unresolved failures (red)
// or only warnings (yellow) and stays away when it is clean; a right click
// shows the host's last conclusion with 体检 and 打开运维.
func (a *App) opsStripButton(c *ui.Context, t *ui.Theme) {
	host := a.opsStripHost()
	tone := opsToneNone
	if host != "" {
		tone = a.opsStatusToneFor(host)
	}
	label := tr("运维")
	el := ui.ButtonBase(c.Key("strip:ops")).Label(label).Tooltip(withShortcut(label, "strip:ops")).
		Width(controlH).Height(controlH).Radius(radiusTab)
	el.Children(func() {
		ui.Icon(c, icon("wrench")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		if tone == opsToneFail || tone == opsToneWarn {
			ui.Row(c).Width(7).Height(7).Radius(4).Background(opsToneColor(tone, t)).
				Label(tr("主机状态"))
		}
	})
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	el.ContextMenu(func(m *ui.Menu) {
		if host == "" {
			m.Item(tr("还没有可运维的主机")).Disabled(true)
			return
		}
		op := a.ensureOps()
		st, ok := op.status(host)
		m.Item(host + "：" + opsMenuConclusion(st, ok)).Disabled(true)
		m.Separator()
		if m.Item(tr("体检")).Chosen() {
			a.openOpsHost(host)
			a.opsCheckup()
		}
		if m.Item(tr("打开运维")).Chosen() {
			a.openOpsHost(host)
		}
	})
	if el.Clicked() {
		a.openOps()
		a.askTerminalFocus()
	}
}

// opsStatusToneFor is the tone of one host's last conclusion.
func (a *App) opsStatusToneFor(host string) opsTone {
	op := a.ensureOps()
	op.ensureStatuses()
	st, ok := op.statuses[host]
	return opsStatusTone(ok && !st.At.IsZero(), st.Counts)
}
