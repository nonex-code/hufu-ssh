package gui

import (
	"github.com/egoist/mygo/ui"
)

// The 系统 pane: the server's own scheduled tasks (crontab and systemd timers),
// its firewall and its systemd services. It belongs to the session tab — it is
// about the server the tab is connected to — not to the window-wide 运维 window,
// whose host selector is a different thing. Each of the three sub views lives
// in a file of its own (system_schedule.go, system_firewall.go,
// system_services.go) and keeps its state in the struct its file defines.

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

// systemView renders the 系统 pane: the header with the host and 刷新, the
// 定时任务 | 防火墙 | 服务 switch and the current sub view.
func (a *App) systemView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	ui.Column(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		ctCard(c, t, 0).Children(func() {
			ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon("gear")).Size(iconSize+2, iconSize+2).TextColor(t.Accent)
				ui.Text(c, tr("系统 · ")+tb.host).FontSize(fontCard).Bold().SingleLine()
				if sp.busy {
					ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
				}
				ui.Spacer(c)
				ctButton(c, t, "sys:refresh", tr("刷新"), ctButtonPrimary, tr("刷新当前页"), func() {
					a.refreshSystem(tb)
				})
			})
		})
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
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
				Radius(radiusCard).Background(t.Surface).Border(1, t.Danger).Children(func() {
				ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
				ui.Text(c, sp.err).FontSize(fontSmall).TextColor(t.Danger)
			})
		}
		switch sp.tab {
		case systemTabFirewall:
			a.systemFirewallView(c, t, tb)
		case systemTabServices:
			a.systemServicesView(c, t, tb)
		default:
			a.systemScheduleView(c, t, tb)
		}
	})
}
