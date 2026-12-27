package gui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// The 服务 sub view of the 系统 pane: the systemd service list, the selected
// unit's `systemctl show` summary and its journal, and the six changing verbs,
// which the page offers once each: 启动 / 停止 / 重启 (and 更多) on the unit's
// row, 重载 / 启用 / 禁用 in the detail card. Every write is plan-first inside
// the sub view (将执行：<exact command> then 确认) and the write itself carries
// RequireApproval, so the daemon's approval window and the audit trail stay
// the only path to the host. Reads (list, show, journalctl) never ask for
// approval.

// Widths of the 服务 table columns and of the property-name column of the
// detail card. The description column takes what is left (Grow).
//
// 操作 is the same shape as the container table's: a fixed-width cell so the
// header above the rows lines up with the buttons in them, and svcActionsW
// holds 启动 / 停止 / 重启 and 更多 in either language (168px in Chinese, 193px
// in English at a 4px button gap), so 更多 is never pushed out of the row.
// The other fixed columns keep what their own content measures: 190px of unit
// name, 64px of load state (not-found is the longest), 84px for the active
// pill and 72px of sub state. The five fixed columns add up to 610 and the
// five gaps to 40, which leaves the description 56px at the 780 minimum,
// 176px at 900 and 476px at 1200.
const (
	svcUnitW    float32 = 190
	svcLoadW    float32 = 64
	svcActiveW  float32 = 84
	svcSubW     float32 = 72
	svcActionsW float32 = 200
	svcPropW    float32 = 120
)

// serviceDetailAnswer is what one detail read came back with: the `systemctl
// show` output, the journal output and each one's error, computed off the main
// thread and applied on it.
type serviceDetailAnswer struct {
	gen        int32
	showOut    string
	showErr    error
	journalOut string
	journalErr error
}

// serviceState is the 服务 sub view's state: the unit list, the unit looked at
// (its summary and journal) and the armed confirmation. Reached through
// systemPane.serviceState().
type serviceState struct {
	// busy is this sub view's own in-flight flag: a read of another sub view
	// (定时任务, 防火墙) does not hold the 服务 list back, and a refresh asked
	// for while this one is in flight does not start a second concurrent read.
	// The pane header's tb.systemPane.busy is a separate, shared "读取中…" hint.
	busy bool
	// refreshQueued remembers a refresh asked for while busy: the request is
	// newer than the answer in flight (a write's read-back, or 刷新 pressed
	// again), so one more read runs as soon as that answer lands instead of
	// being dropped and leaving the pre-write state on screen.
	refreshQueued bool

	list []systemd.Service
	// notSystemd is set when the host answered "there is no systemd here":
	// the sub view explains the host instead of showing an error.
	notSystemd bool
	filter     string

	sel    string            // the unit whose detail and journal are below
	detail map[string]string // systemctl show of sel, nil until it answers
	// journal is the journal tail of sel; a failed read keeps journalctl's own
	// message and exit code there, where the log is expected.
	journal string

	// now is the --now switch of enable / disable. Its value is copied into
	// the armed confirmation, so the strip always shows the command it will
	// send.
	now bool

	// pending is the armed action: its exact command is on the strip.
	pending *servicePending

	// done is the command the last successful action ran, shown in the detail
	// card until the operator picks another unit or arms another action: a
	// write that succeeded should say so instead of only refreshing silently.
	done string

	// detailGen drops a late answer for a unit the cursor already left.
	detailGen int32
}

// servicePending is one armed changing action. cmd is the exact line built when
// it was armed, so the strip and the write use the very same string.
type servicePending struct {
	verb systemd.Verb
	unit string
	now  bool
	cmd  string
}

// serviceVerbLabels is the button label of each verb. The loop that renders
// the buttons walks systemd.Verbs, so every entry is reachable and the labels
// are passed through tr() like every other chrome string.
var serviceVerbLabels = map[systemd.Verb]string{
	systemd.Start:   "启动",
	systemd.Stop:    "停止",
	systemd.Restart: "重启",
	systemd.Reload:  "重载",
	systemd.Enable:  "启用",
	systemd.Disable: "禁用",
}

// serviceRowVerbs is what a unit's row carries as buttons: the everyday
// lifecycle of a service, the way a container row carries 启动 / 停止 / 重启 /
// 删除. The remaining verbs (重载 / 启用 / 禁用) sit in the detail card, which
// 更多 or a click on the unit name opens — so no verb is offered twice on one
// page and the row stays inside its column at 780.
func serviceRowVerbs() []systemd.Verb {
	return []systemd.Verb{systemd.Start, systemd.Stop, systemd.Restart}
}

// serviceDetailVerbs is what the detail card keeps: 重载, and 启用 / 禁用 with
// the --now switch that decides whether they carry it (the switch only
// applies to those two, verb.TakesNow()). serviceRowVerbs and
// serviceDetailVerbs together cover systemd.Verbs exactly once.
func serviceDetailVerbs() []systemd.Verb {
	return []systemd.Verb{systemd.Reload, systemd.Enable, systemd.Disable}
}

// refreshSystemServices reads the service list for the 服务 sub view. A host
// without systemd (no systemctl, or systemd not PID 1) gets an explanation
// instead of an error, in the words the host itself used to say so.
func (a *App) refreshSystemServices(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.serviceState()
	// Guard on this sub view's own in-flight flag: 定时任务 or 防火墙 may be
	// mid-read (sp.busy up) when the user switches to 服务, and that read must
	// not swallow this refresh. A refresh asked for while this list is already
	// being read does not stack a second read either — it is remembered and
	// runs when the answer in flight lands.
	if st.busy {
		st.refreshQueued = true
		return
	}
	st.busy = true
	sp.busy = true
	host := tb.host
	hooks := a.systemHooks(tb)
	a.invalidate()

	apply := func(out string, err error) {
		st.busy = false
		sp.busy = false
		if err != nil {
			st.list = nil
			if systemd.IsNotSystemd(err.Error()) {
				st.notSystemd = true
				sp.err = ""
			} else {
				// A different failure: the explanation of the previous answer
				// is stale and would sit beside the error banner as if both
				// were true.
				st.notSystemd = false
				sp.err = err.Error()
			}
		} else {
			st.notSystemd = false
			sp.err = ""
			list := systemd.ParseList(out)
			systemd.SortFailedFirst(list)
			st.list = list
			// The selected unit left the list (removed from the box): its
			// detail goes with it instead of showing a unit that is gone.
			if st.sel != "" && !serviceListed(list, st.sel) {
				st.sel = ""
				st.detail = nil
				st.journal = ""
			}
			// A refresh also re-reads what is open below the table, so a
			// restart from here (or elsewhere) updates the state the pane
			// shows.
			if st.sel != "" {
				a.loadServiceDetail(tb, st.sel)
			}
		}
		a.invalidate()
		// A refresh asked for while this read was in flight (a write's
		// read-back, or 刷新 pressed again) runs now: it was asked for after
		// this read started, so this answer is the older one.
		if st.refreshQueued {
			st.refreshQueued = false
			a.refreshSystemServices(tb)
		}
	}
	work := func() (string, error) {
		return hooks.run(context.Background(), host, systemd.ListCommand, false, containerExecMaxBytes)
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		out, err := work()
		a.onMain(func() { apply(out, err) })
	}()
}

// serviceListed reports whether the unit is one of the rows.
func serviceListed(list []systemd.Service, unit string) bool {
	for _, s := range list {
		if s.Unit == unit {
			return true
		}
	}
	return false
}

// loadServiceDetail reads `systemctl show` and the last journal lines of one
// unit. Both are read-only; neither asks for approval.
func (a *App) loadServiceDetail(tb *terminalTab, unit string) {
	sp := tb.systemPane
	st := sp.serviceState()
	showCmd, err := systemd.ShowCommand(unit)
	if err != nil {
		sp.err = err.Error()
		a.invalidate()
		return
	}
	journalCmd, err := systemd.JournalCommand(unit)
	if err != nil {
		sp.err = err.Error()
		a.invalidate()
		return
	}
	st.detailGen++
	gen := st.detailGen
	// The last result belongs to the unit on screen: picking another one
	// drops it, while the refresh after an action keeps it.
	if st.sel != unit {
		st.done = ""
	}
	st.sel = unit
	st.detail = nil
	st.journal = ""
	host := tb.host
	hooks := a.systemHooks(tb)
	a.invalidate()

	apply := func(ans serviceDetailAnswer) {
		if st.detailGen != ans.gen {
			return // the cursor moved on: this answer is for an older unit
		}
		if ans.showErr != nil {
			sp.err = ans.showErr.Error()
			st.detail = nil
		} else {
			sp.err = ""
			st.detail = systemd.ParseShow(ans.showOut)
		}
		if ans.journalErr != nil {
			st.journal = ans.journalErr.Error()
		} else {
			st.journal = ans.journalOut
		}
		a.invalidate()
	}
	work := func() serviceDetailAnswer {
		showOut, showErr := hooks.run(context.Background(), host, showCmd, false, containerExecMaxBytes)
		// tail: a journal long enough to hit the cap keeps its newest lines.
		journalOut, journalErr := hooks.run(context.Background(), host, journalCmd, true, containerLogMaxBytes)
		return serviceDetailAnswer{gen: gen, showOut: showOut, showErr: showErr, journalOut: journalOut, journalErr: journalErr}
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		ans := work()
		a.onMain(func() { apply(ans) })
	}()
}

// armServiceAction arms the in-sub-view confirmation for one changing action
// after checking that the command builds. An action that cannot be built (a
// unit name outside the whitelist, a non-.service unit, --now on a verb that
// does not take it) never arms the strip: the reason shows in the pane's error
// banner and nothing can be sent. A critical system service is refused before
// the command is even built: the row draws no button for it, and this is the
// second belt for anything that calls the arm without a button.
func (a *App) armServiceAction(tb *terminalTab, verb systemd.Verb, unit string, now bool) {
	sp := tb.systemPane
	st := sp.serviceState()
	if systemd.IsCritical(unit) {
		// The reason in the operator's language: unlike the builder's
		// messages below, this one is the app's own decision.
		sp.err = tr("关键系统服务不在此处操作，请在终端自行处理") + " · " + unit
		a.invalidate()
		return
	}
	cmd, err := systemd.WriteCommand(verb, unit, now)
	if err != nil {
		sp.err = err.Error()
		a.invalidate()
		return
	}
	sp.err = ""
	st.pending = &servicePending{verb: verb, unit: unit, now: now, cmd: cmd}
	st.done = ""
	a.invalidate()
}

// toggleServiceDetail opens or closes the unit panel. The unit's name and the
// row's 更多 button both call it: a closed unit opens (reading `systemctl show`
// and the journal), the unit that is already open closes again — the operator
// asked for "再点一下关闭" — and any other unit replaces what is open, so one
// panel is on the page at a time. Opening reads through loadServiceDetail,
// which is read-only; closing reads nothing, writes nothing and arms nothing.
func (a *App) toggleServiceDetail(tb *terminalTab, unit string) {
	sp := tb.systemPane
	st := sp.serviceState()
	if st.sel != unit {
		a.loadServiceDetail(tb, unit)
		return
	}
	// Closing: bump the generation so an answer still in flight for this unit
	// is dropped instead of reopening the card, and drop what was read.
	st.detailGen++
	st.sel = ""
	st.detail = nil
	st.journal = ""
	sp.err = ""
	// st.done is kept: the last action's result is the page's report, not the
	// closed panel's.
	a.invalidate()
}

// confirmServiceAction sends the armed command with RequireApproval and then
// re-reads the list (and the selected unit's detail). Headless (tests) it runs
// inline. Nothing reaches the host before 确认 calls this.
func (a *App) confirmServiceAction(tb *terminalTab) {
	sp := tb.systemPane
	st := sp.serviceState()
	p := st.pending
	if p == nil {
		return
	}
	st.pending = nil
	sp.err = ""
	sp.busy = true
	host := tb.host
	cmd := p.cmd
	hooks := a.systemHooks(tb)
	a.invalidate()

	apply := func(err error) {
		sp.busy = false
		if err != nil {
			st.done = ""
			sp.err = err.Error()
			a.invalidate()
			return
		}
		sp.err = ""
		st.done = cmd
		a.refreshSystemServices(tb)
	}
	// RequireApproval is true, always: this changes the host, so the daemon's
	// approval window asks the human and the audit trail records the answer.
	work := func() error {
		_, _, werr := hooks.write(context.Background(), host, cmd, true)
		return werr
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		werr := work()
		a.onMain(func() { apply(werr) })
	}()
}

// serviceConfirms hands the pane the armed service action: the exact systemctl
// command, with 停止 and 禁用 marked destructive. The pane's confirmation strip
// shows it at the bottom of the page; this file draws no strip of its own.
func (a *App) serviceConfirms(tb *terminalTab) []systemConfirmBar {
	sp := tb.systemPane
	if sp == nil || sp.svc == nil || sp.svc.pending == nil {
		return nil
	}
	st := sp.svc
	p := st.pending
	return []systemConfirmBar{{
		title:  tr("服务操作") + " · " + tr(serviceVerbLabels[p.verb]) + " " + p.unit,
		cmd:    p.cmd,
		danger: serviceVerbDanger(p.verb),
		onYes:  func() { a.confirmServiceAction(tb) },
		onNo: func() {
			st.pending = nil
			a.invalidate()
		},
	}}
}

// serviceVerbDanger says which verbs are destructive: 停止 and 禁用 take the
// unit out of service, while the others start it or reload its configuration.
func serviceVerbDanger(v systemd.Verb) bool {
	return v == systemd.Stop || v == systemd.Disable
}

// systemServicesView renders the 服务 sub view of the 系统 pane. Its cards sit
// at their natural height in the pane's page scroll, so a short window scrolls
// to the detail and the journal instead of squeezing the table to nothing.
func (a *App) systemServicesView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	st := sp.serviceState()
	if st.notSystemd {
		ctCard(c, t, 0).Children(func() {
			ctEmptyState(c, t, "gear", tr("这台主机没有运行 systemd"),
				tr("没有 systemctl 或者系统不是由 systemd 启动（容器、sysvinit、WSL 都是这样）：服务子页在这台主机上不可用"))
		})
		return
	}
	a.serviceFilterRow(c, t, tb)
	a.serviceTableCard(c, t, tb)
	if st.sel == "" {
		ctCard(c, t, 0).Children(func() {
			ui.Text(c, tr("点表格里的 unit 查看详情和最近日志")).FontSize(fontSmall).TextColor(t.TextMuted)
			// A row action armed and confirmed without opening a unit still
			// says what ran: the detail card is not on the page to say it.
			serviceDoneLine(c, t, st)
		})
		return
	}
	a.serviceDetailCard(c, t, tb)
	out := st.journal
	if out == "" {
		out = tr("还没有日志输出")
	}
	serviceJournalCard(c, t, tr("日志 · ")+st.sel, out)
}

// serviceFilterRow is the in-page filter on unit name and description.
func (a *App) serviceFilterRow(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := tb.systemPane.serviceState()
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("筛选")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("sys:svc:filter"), &st.filter).Label(tr("筛选服务")).
			Placeholder(tr("unit 名或描述")).Grow(1)
		if st.filter != "" {
			ctButton(c, t, "sys:svc:filter-clear", tr("清空"), ctButtonPlain, tr("清空筛选"), func() {
				st.filter = ""
			})
		}
	})
}

// serviceTableCard is the unit table: unit, load, active, sub, description and
// the row's own actions.
// Failed units come first (the list is sorted when it is read) and carry the
// danger colour, so a failed service is at the top and visible. The card is as
// tall as its rows: the pane's page scroll moves over a long list.
func (a *App) serviceTableCard(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := tb.systemPane.serviceState()
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		if len(st.list) == 0 {
			ctEmptyState(c, t, "gear", tr("没有服务"),
				tr("点右上『刷新』重新读取；列表来自 systemctl list-units --type=service"))
			return
		}
		shown := make([]systemd.Service, 0, len(st.list))
		for _, s := range st.list {
			if systemd.Match(s, st.filter) {
				shown = append(shown, s)
			}
		}
		if len(shown) == 0 {
			ctEmptyState(c, t, "gear", tr("没有匹配的服务"), tr("换个关键字，或点『清空』"))
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, "UNIT", svcUnitW, false)
			ctColHeader(c, t, "LOAD", svcLoadW, false)
			ctColHeader(c, t, "ACTIVE", svcActiveW, false)
			ctColHeader(c, t, "SUB", svcSubW, false)
			ctColHeader(c, t, tr("描述"), 0, true)
			ctColHeader(c, t, tr("操作"), svcActionsW, false)
		})
		ui.Divider(c)
		for i, s := range shown {
			a.serviceRow(c, t, tb, s)
			if i < len(shown)-1 {
				ui.Divider(c)
			}
		}
	})
}

// serviceRow is one unit: its name (a click opens the detail and the journal),
// the load, active and sub state, the description and the row's own action
// buttons. The buttons belong to this unit and not to whatever unit happens to
// be selected: each one only arms the confirmation strip at the bottom of the
// page for this row (armServiceAction), so nothing reaches the host until 确认;
// the row itself does not change what is open below the table.
func (a *App) serviceRow(c *ui.Context, t *ui.Theme, tb *terminalTab, s systemd.Service) {
	st := tb.systemPane.serviceState()
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		name := ui.ButtonBase(c.Key("sys:svc:open:"+s.Unit)).Label(s.Unit).Tooltip(s.Unit+tr(" · 点击查看详情和日志")).
			Width(svcUnitW).Height(controlH-4).Padding(0, 4).Radius(radiusTab).Justify(ui.Start)
		color := t.Text
		if s.Failed() {
			color = t.Danger
		}
		name.Children(func() {
			ui.Text(c, s.Unit).Font(mono).FontSize(fontSmall).TextColor(color).SingleLine()
		})
		if st.sel == s.Unit || name.Hovered() {
			name.Background(t.SurfaceHover)
		}
		if name.Clicked() {
			// A click opens the unit's panel and a second click closes it: the
			// name is the same toggle as the row's 更多 button.
			a.toggleServiceDetail(tb, s.Unit)
		}
		ui.Text(c, s.Load).Width(svcLoadW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ctBadge(c, t, s.Active, serviceActiveColor(s, t), svcActiveW)
		ui.Text(c, s.Sub).Width(svcSubW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, s.Description).Grow(1).FontSize(fontSmall).TextColor(t.TextMuted).
			SingleLine().Tooltip(s.Description)
		// The row actions sit in one cell of svcActionsW, the width of the 操作
		// header above them, the way the container rows do it. 启动 / 停止 / 重启
		// are the verbs the row carries; none of them takes --now, so the
		// click passes false. 停止 is destructive and painted as such. 更多
		// toggles this unit's panel, where the remaining verbs (重载 / 启用 /
		// 禁用), the --now switch, the properties and the journal are; it is
		// highlighted while the panel is open so a second click reads as
		// "close".
		//
		// A critical system service gets no button at all: the cell says so
		// instead, with the reason in its tooltip, and armServiceAction
		// refuses it as well.
		ui.Row(c).Width(svcActionsW).Gap(4).AlignItems(ui.Center).Children(func() {
			if systemd.IsCritical(s.Unit) {
				ui.Text(c, tr("关键系统服务")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().
					Tooltip(tr("关键系统服务不在此处操作，请在终端自行处理"))
				return
			}
			for _, verb := range serviceRowVerbs() {
				verb := verb
				label := tr(serviceVerbLabels[verb])
				kind := ctButtonRow
				if serviceVerbDanger(verb) {
					kind = ctButtonRowDanger
				}
				ctButton(c, t, "sys:svc:act:"+s.Unit+":"+string(verb), label, kind,
					label+" · "+s.Unit, func() {
						a.armServiceAction(tb, verb, s.Unit, false)
					})
			}
			moreTip := tr("展开：详情、日志和更多动作")
			if st.sel == s.Unit {
				moreTip = tr("收起：详情、日志和更多动作")
			}
			more := ctButton(c, t, "sys:svc:more:"+s.Unit, tr("更多"), ctButtonRow,
				moreTip, func() {
					a.toggleServiceDetail(tb, s.Unit)
				})
			if st.sel == s.Unit {
				more.Background(t.SurfaceHover)
			}
		})
	})
}

// serviceDoneLine says what the last action ran: the detail card shows it
// when a unit is open, the hint card when none is, so a write that succeeded
// always reports on the page that is there.
func serviceDoneLine(c *ui.Context, t *ui.Theme, st *serviceState) {
	if st.done == "" {
		return
	}
	ui.Text(c, tr("已执行：")+st.done).Font(mono).FontSize(fontMicro).TextColor(t.Success).
		SingleLine().Tooltip(st.done)
}

// serviceActiveColor colours the active state pill: failed red, active green,
// a state in transition amber, inactive grey.
func serviceActiveColor(s systemd.Service, t *ui.Theme) ui.Color {
	switch strings.ToLower(strings.TrimSpace(s.Active)) {
	case "failed":
		return t.Danger
	case "active":
		return t.Success
	case "activating", "deactivating", "reloading", "refreshing", "maintenance":
		return t.Warning
	case "inactive":
		return t.TextMuted
	}
	return t.Text
}

// serviceDetailCard is the open unit's panel: the `systemctl show` summary,
// the verbs the row does not carry (each only arms the confirmation strip) and
// the --now switch that decides whether enable / disable carries --now. It is
// opened and closed by toggleServiceDetail (the unit's name or the row's 更多),
// and it is the only place those things are drawn: the same unit is never
// rendered twice on the page.
//
// A critical system service has no write action here either: its card says why
// and offers no verb and no --now switch, so the panel cannot become a way
// round the missing row buttons.
func (a *App) serviceDetailCard(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := tb.systemPane.serviceState()
	critical := systemd.IsCritical(st.sel)
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("详情 · ")+st.sel).Font(mono).FontSize(fontSmall).Bold().SingleLine().
				Grow(1).Shrink(1).Tooltip(st.sel)
			if !critical {
				ui.Checkbox(c.Key("sys:svc:now"), &st.now, tr("同时立即生效（--now）"))
			}
		})
		if critical {
			ui.Text(c, tr("关键系统服务不在此处操作，请在终端自行处理")).FontSize(fontSmall).TextColor(t.TextMuted)
		} else {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				for _, verb := range serviceDetailVerbs() {
					verb := verb
					kind := ctButtonRow
					if serviceVerbDanger(verb) {
						kind = ctButtonRowDanger
					}
					ctButton(c, t, "sys:svc:detail:act:"+st.sel+":"+string(verb), tr(serviceVerbLabels[verb]), kind,
						string(verb)+" · "+st.sel, func() {
							// --now is only carried by the verbs that have it; the
							// switch does not turn a restart into an error.
							a.armServiceAction(tb, verb, st.sel, st.now && verb.TakesNow())
						})
				}
			})
		}
		serviceDoneLine(c, t, st)
		if st.detail == nil {
			ui.Text(c, tr("正在读取 unit 详情…")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		// The property names are systemctl's own identifiers (Id, ActiveState,
		// ...), shown as they are: they are what `systemctl show -p` takes.
		// The rows sit in a tight column of their own: eleven properties at the
		// card's own gap would push the journal out of a 900-high window.
		ui.Divider(c)
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			for _, k := range systemd.ShowKeys {
				v := strings.TrimSpace(st.detail[k])
				if v == "" {
					v = "—"
				}
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, k).Width(svcPropW).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
					ui.Text(c, v).Grow(1).Shrink(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(v)
				})
			}
		})
	})
}

// serviceJournalH is the height of the journal box: enough for a handful of
// lines in a short window, with its own scrollbar when the unit logged more.
const serviceJournalH float32 = 132

// serviceJournalCard is the journal of the selected unit: a titled card with a
// bounded, scrolling body. The page itself scrolls, so the box may not grow
// with the journal (ctOutputCard grows to fill its parent, which is nothing
// inside a page scroll: its body would collapse to a sliver).
func serviceJournalCard(c *ui.Context, t *ui.Theme, title, out string) {
	ui.Column(c).FillWidth().Padding(12, paddingCard).Radius(radiusCard).
		Background(t.Surface).Border(1, t.Border).Gap(gapSmall).Children(func() {
		ui.Text(c, title).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine().Tooltip(title)
		ui.Scroll(c).MaxHeight(serviceJournalH).Children(func() {
			for _, line := range containerTextLines(out, containerLogLines) {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(line)
			}
		})
	})
}
