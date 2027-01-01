package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The 系统 pane: the server's own scheduled tasks (crontab and systemd timers),
// its firewall and its systemd services. It belongs to the session tab — it is
// about the server the tab is connected to — not to the window-wide 运维 window,
// whose host selector is a different thing. Each of the three sub views lives
// in a file of its own (system_schedule.go, system_firewall.go,
// system_services.go) and keeps its state in the struct its file defines.
//
// The pane owns the parts the three sub views must not each invent for
// themselves: the header (host, the current sub view's one-line summary, 刷新),
// the 定时任务 | 防火墙 | 服务 switch, the error banner, the page scroll and the
// confirmation strip pinned at the bottom. A sub view only renders its cards
// and hands the pane the command it wants confirmed (systemConfirms).

// systemTab is the 系统 pane's sub view.
type systemTab uint8

const (
	systemTabSchedule systemTab = iota
	systemTabFirewall
	systemTabServices
)

// systemPane is the 系统 pane of one session tab. It is a pointer on
// terminalTab so a tab that never opens it pays nothing (perf_test.go).
type systemPane struct {
	open bool
	busy bool
	err  string
	tab  systemTab

	// hooks is the seam a headless test replaces; nil means the real daemon
	// over OpExec, the same shape the container pane uses (a.containerHooks).
	hooks *containerHooks

	// one state per sub view, allocated on first use
	sched *scheduleState
	fw    *firewallState
	svc   *serviceState
}

// scheduleState, firewallState and serviceState are allocated on first use:
// opening 系统 on one sub view pays nothing for the other two.
func (sp *systemPane) scheduleState() *scheduleState {
	if sp.sched == nil {
		sp.sched = &scheduleState{}
	}
	return sp.sched
}

func (sp *systemPane) firewallState() *firewallState {
	if sp.fw == nil {
		sp.fw = &firewallState{}
	}
	return sp.fw
}

func (sp *systemPane) serviceState() *serviceState {
	if sp.svc == nil {
		sp.svc = &serviceState{}
	}
	return sp.svc
}

// systemHooks returns the run/write seams for this tab: the test hooks when set
// on the system pane, the container pane's seams when a test stubbed those, the
// daemon otherwise.
func (a *App) systemHooks(tb *terminalTab) containerHooks {
	if tb.systemPane != nil && tb.systemPane.hooks != nil {
		return *tb.systemPane.hooks
	}
	return a.containerHooks(tb)
}

// closeSystem closes the 系统 pane when this tab has one: every other pane's
// show function calls it, so opening 文件 / 转发 / 详情 / 容器 / 终端 leaves
// 系统 behind instead of keeping two panes open at once.
func (tb *terminalTab) closeSystem() {
	if tb.systemPane != nil {
		tb.systemPane.open = false
	}
}

// showSystem opens the 系统 pane and closes the other panes.
func (a *App) showSystem(tb *terminalTab) {
	a.stopMonitor(tb)
	tb.monitorPane.open = false
	tb.forwardPane.open = false
	tb.filesPane.open = false
	tb.containerPane.open = false
	tb.closeScript()
	if tb.systemPane == nil {
		tb.systemPane = &systemPane{}
	}
	tb.systemPane.open = true
	a.refreshSystem(tb)
	a.invalidate()
}

// refreshSystem re-reads whichever sub view is showing.
func (a *App) refreshSystem(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	sp.err = ""
	switch sp.tab {
	case systemTabFirewall:
		a.refreshSystemFirewall(tb)
	case systemTabServices:
		a.refreshSystemServices(tb)
	default:
		a.refreshSystemSchedule(tb)
	}
}

// systemSummary is the one line of state the pane header shows for whichever
// sub view is open, so the three sub views answer "what is on this page" in
// the same place and the same voice. An empty string means "nothing to say
// yet" (not read, or the sub view's own card explains itself).
func (a *App) systemSummary(tb *terminalTab) string {
	sp := tb.systemPane
	if sp == nil {
		return ""
	}
	switch sp.tab {
	case systemTabFirewall:
		fw := sp.firewallState()
		if !fw.probed {
			return ""
		}
		eff := tr("未发现")
		if fw.probe.Effective != "" {
			eff = fw.probe.Effective
		}
		return tr("当前生效的：") + eff
	case systemTabServices:
		st := sp.serviceState()
		if st.notSystemd || len(st.list) == 0 {
			return ""
		}
		failed := 0
		for _, s := range st.list {
			if s.Failed() {
				failed++
			}
		}
		return fmt.Sprintf(tr("共 %d 个服务 · 失败 %d 个"), len(st.list), failed)
	default:
		st := sp.scheduleState()
		var parts []string
		switch {
		case st.crontabErr != "":
			parts = append(parts, tr("crontab 读取失败"))
		case st.crontabLoaded:
			parts = append(parts, fmt.Sprintf(tr("crontab %d 条"), len(st.crontab.Entries)))
		}
		switch {
		case st.timersErr != "":
			parts = append(parts, tr("timers 读取失败"))
		case st.timersLoaded:
			parts = append(parts, fmt.Sprintf(tr("timers %d 个"), len(st.timers)))
		}
		return strings.Join(parts, " · ")
	}
}

// systemConfirmBar is one change waiting for 确认. The sub views hand these to
// the pane instead of drawing their own strip: one place at the bottom of the
// page (systemConfirmArea) shows the exact command, so a confirmation armed at
// the bottom of a long list is still in view, and 确认 / 取消 behave the same
// in all three sub views. Nothing is sent until 确认 runs onYes.
type systemConfirmBar struct {
	// title says what will change (新增条目, 停止 logrotate.timer, 打开端口 …).
	title string
	// cmd is the exact command the daemon will run.
	cmd string
	// danger marks a destructive or host-wide change: the strip and its 确认
	// button take the danger colour instead of the accent.
	danger bool
	// busy reports that the action is already in flight: 确认 is disabled, so
	// a double click cannot send the command twice.
	busy  bool
	onYes func()
	onNo  func()
}

// systemConfirms collects what the sub view on screen has armed and not yet
// confirmed. A sub view keeps its armed confirmation while the operator looks
// at another tab; only the active tab's strip is drawn, so the strip can never
// belong to a sub view the operator is not looking at.
func (a *App) systemConfirms(tb *terminalTab) []systemConfirmBar {
	sp := tb.systemPane
	if sp == nil {
		return nil
	}
	switch sp.tab {
	case systemTabFirewall:
		return a.firewallConfirms(tb)
	case systemTabServices:
		return a.serviceConfirms(tb)
	default:
		return a.scheduleConfirms(tb)
	}
}

// systemView renders the 系统 pane: the header with the host, the summary of
// the current sub view and 刷新, the 定时任务 | 防火墙 | 服务 switch, the error
// banner, the sub view's cards in a page scroll, and the confirmation strip
// pinned under the scroll.
func (a *App) systemView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	root := ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid)
	root.Children(func() {
		a.systemHeaderCard(c, t, tb, sp)
		ctSegmented(c, t, func() {
			for _, tab := range []struct {
				kind  systemTab
				key   string
				label string
			}{
				{systemTabSchedule, "schedule", tr("定时任务")},
				{systemTabFirewall, "firewall", tr("防火墙")},
				{systemTabServices, "services", tr("服务")},
			} {
				active := tab.kind == sp.tab
				el := ctSegment(c, t, "sys:tab:"+tab.key, tab.label, active)
				if el.Clicked() && !active {
					sp.tab = tab.kind
					a.refreshSystem(tb)
				}
			}
		})
		if sp.err != "" {
			systemErrorBanner(c, t, sp.err)
		}
		// The page scrolls as a whole: the sub views lay their cards out at
		// their natural height, so a short window scrolls to the rest instead
		// of squeezing every list to zero height.
		ui.Scroll(c).Grow(1).FillWidth().Gap(gapMid).Children(func() {
			switch sp.tab {
			case systemTabFirewall:
				a.systemFirewallView(c, t, tb)
			case systemTabServices:
				a.systemServicesView(c, t, tb)
			default:
				a.systemScheduleView(c, t, tb)
			}
		})
		a.systemConfirmArea(c, t, tb)
	})
	// Esc drops what the strip is asking about, the way 取消 does. The
	// handler sits on the pane, not on the window: it is there only while a
	// confirmation is armed, and it only hears keys that reach this pane's
	// focus subtree, so a terminal showing Esc keeps it.
	if len(a.systemConfirms(tb)) > 0 {
		root.OnShortcut(0, ui.KeyEscape, func() {
			for _, bar := range a.systemConfirms(tb) {
				if bar.onNo != nil {
					bar.onNo()
				}
			}
		})
	}
}

// systemHeaderCard is the card above the switch: the host, the current sub
// view's one-line summary, the shared 读取中… marker and 刷新.
func (a *App) systemHeaderCard(c *ui.Context, t *ui.Theme, tb *terminalTab, sp *systemPane) {
	title := tr("系统 · ") + tb.host
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("gear")).Size(iconSize+2, iconSize+2).TextColor(t.Accent)
			// The title takes the free width and ends in an ellipsis, so a
			// long host name cannot push 刷新 off the card.
			ui.Text(c, title).FontSize(fontCard).Bold().SingleLine().Grow(1).Shrink(1).Tooltip(title)
			if sum := a.systemSummary(tb); sum != "" {
				ui.Text(c, sum).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine().Tooltip(sum)
			}
			if sp.busy {
				// One 读取中… marker for the whole pane: the sub views no
				// longer repeat it in their card headers.
				ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
			}
			ctButton(c, t, "sys:refresh", tr("刷新"), ctButtonPrimary, tr("刷新当前页"), func() {
				a.refreshSystem(tb)
			})
		})
	})
}

// systemErrorBanner is the page's one error line, and it carries only what
// belongs to the whole view: a read that did not answer and a confirmed write
// that failed on the host. The refusal of one card's form, of one row's action
// or of one unit's detail stays in that card, that row's panel or that detail
// block (systemScheduleCrontabCard's formErr, the firewall form's formErr,
// system_services.go's armErr / detailErr), so the same words never appear
// twice and a refusal is read where it was asked for.
func systemErrorBanner(c *ui.Context, t *ui.Theme, msg string) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
		Radius(radiusCard).Background(t.Surface).Border(1, t.Danger).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
		ui.Text(c, msg).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
	})
}

// systemConfirmArea draws every confirmation the active sub view has armed,
// pinned under the page scroll.
func (a *App) systemConfirmArea(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	bars := a.systemConfirms(tb)
	if len(bars) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		for i, bar := range bars {
			systemConfirmStrip(c, t, fmt.Sprintf("sys:confirm:%d", i), bar)
		}
	})
}

// systemConfirmStrip is one armed confirmation: what will change, the exact
// command, 确认 and 取消. A destructive change is drawn in the danger colour
// (border, icon, title and the 确认 button), an action already in flight shows
// 执行中… and cannot be clicked again.
func systemConfirmStrip(c *ui.Context, t *ui.Theme, key string, bar systemConfirmBar) {
	edge := t.Warning
	if bar.danger {
		edge = t.Danger
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
		Radius(radiusCard).Background(t.Surface).Border(1, edge).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(edge)
		ui.Column(c).Grow(1).Shrink(1).Gap(2).Children(func() {
			if bar.title != "" {
				ui.Text(c, bar.title).FontSize(fontSmall).Bold().TextColor(edge).SingleLine().Tooltip(bar.title)
			}
			ui.Text(c, fmt.Sprintf(tr("将执行：%s"), bar.cmd)).Font(mono).FontSize(fontMicro).
				TextColor(t.Text).SingleLine().Tooltip(bar.cmd)
		})
		switch {
		case bar.busy:
			// The action is in flight: the button keeps its place but takes
			// no click, so the same command cannot be sent twice.
			ctButton(c, t, key+":yes", tr("执行中…"), ctButtonPlain, "", nil)
		case bar.danger:
			systemDangerButton(c, t, key+":yes", tr("确认"), bar.cmd, bar.onYes)
		default:
			ctButton(c, t, key+":yes", tr("确认"), ctButtonPrimary, bar.cmd, bar.onYes)
		}
		ctButton(c, t, key+":no", tr("取消"), ctButtonPlain, tr("取消"), bar.onNo)
	})
}

// systemDangerButton is the full-height destructive button of the confirmation
// strip: ctButton has no danger kind at that size (ctButtonRowDanger is the
// compact row button), so the same danger edge and label colour are drawn
// here, with the tint the row button uses for its hover.
func systemDangerButton(c *ui.Context, t *ui.Theme, key, label, tooltip string, on func()) ui.Element {
	el := ui.ButtonBase(c.Key(key)).Label(label).Height(controlH).Padding(0, 12).
		Radius(radiusTab).Border(1, t.Danger).Background(t.Danger.Alpha(0.10))
	if tooltip != "" {
		el = el.Tooltip(tooltip)
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(fontSmall).TextColor(t.Danger).SingleLine()
	})
	if el.Hovered() {
		el.Background(t.Danger.Alpha(0.20))
	}
	if el.Clicked() && on != nil {
		on()
	}
	return el
}
