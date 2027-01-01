package gui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// The 服务 sub view of the 系统 pane: the systemd service list, and the panel a
// row opens under itself with the six changing verbs (启动 / 停止 / 重启 / 重载 /
// 启用 / 禁用), the --now switch, the unit's `systemctl show` summary and its
// journal. A row is a list entry only: a click on it opens that panel and a
// second click folds it again, one row at a time (the same shape as the 镜像 and
// 网络 / 存储卷 / 配置 tables). Every write is plan-first inside the sub view
// (将执行：<exact command> then 确认) and the write itself carries
// RequireApproval, so the daemon's approval window and the audit trail stay the
// only path to the host. Reads (list, show, journalctl) never ask for approval.

// Widths of the 服务 table columns and of the property-name column of the 详情
// block. The description column takes what is left (Grow).
//
// The last column of the table is the fold marker: panelsChevronW (22 DIP), the
// same column the 镜像 and 资源 tables close with, with an empty cell of that
// width in the header so the columns above the rows line up. There is no 操作
// column any more: the actions of a unit live in the panel under its row, not in
// the line.
// The other fixed columns keep what their own content measures: 190px of unit
// name, 64px of load state (not-found is the longest), 84px for the active
// pill and 72px of sub state.
const (
	svcUnitW   float32 = 190
	svcLoadW   float32 = 64
	svcActiveW float32 = 84
	svcSubW    float32 = 72
	svcPropW   float32 = 120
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

	sel    string            // the unit whose summary and journal were read, "" while neither is shown
	detail map[string]string // systemctl show of sel, nil until it answers
	// journal is the journal tail of sel; a failed read keeps journalctl's own
	// message and exit code there, where the log is expected.
	journal string

	// expanded is the unit whose panel is open right under the table ("" when
	// every row is folded): one row at a time, none by default. detailOpen and
	// journalOpen are the two on-demand blocks of that panel — the 查看详情 and
	// 日志 buttons turn each on and off again, and sel is set only while one of
	// them is on (or being read for).
	expanded    string
	detailOpen  bool
	journalOpen bool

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

	// armErr is why the last click on a verb of the open row armed nothing (a
	// critical unit, a unit name the builder refuses, --now on a verb that does
	// not take it): it is drawn in that row's panel, under the buttons, and
	// never on the page's error line (sp.err is for a read or a confirmed write
	// that failed for the whole view). armErrFor names the unit it belongs to,
	// so opening another row drops it.
	armErr    string
	armErrFor string

	// detailErr is why `systemctl show` of the open row did not answer: the
	// 详情 block of that row says so instead of waiting forever, and the page's
	// error line keeps what belongs to the whole list.
	detailErr string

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

// serviceRowVerbs is what the panel under a row carries first: the everyday
// lifecycle of a service, the way a container panel carries 启动 / 停止 / 重启 /
// 删除. None of them takes --now, so their clicks pass false.
func serviceRowVerbs() []systemd.Verb {
	return []systemd.Verb{systemd.Start, systemd.Stop, systemd.Restart}
}

// serviceDetailVerbs is the rest of the six: 重载, and 启用 / 禁用 with the --now
// switch that decides whether they carry it (the switch only applies to those
// two, verb.TakesNow()). serviceRowVerbs and serviceDetailVerbs together cover
// systemd.Verbs exactly once; the open row's panel draws both lists in that
// order, so every verb is offered once and only while its row is open.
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
		// A fresh list starts from a clean panel: a refusal of an action and
		// the detail error of a unit were about the list read before.
		st.armErr, st.armErrFor = "", ""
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
			// The open row's unit left the list (removed from the box): its panel
			// and the blocks in it go with it instead of showing a unit that is
			// gone.
			if st.expanded != "" && !serviceListed(list, st.expanded) {
				st.expanded = ""
				st.detailOpen, st.journalOpen = false, false
				st.closeServiceReads()
			}
			// A refresh also re-reads what is open in the panel, so a restart
			// from here (or elsewhere) updates the state the pane shows.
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
		// The read of this one unit could not even be built: the 详情 block of
		// its row says so (#520), not the page's error line.
		st.detailErr = err.Error()
		a.invalidate()
		return
	}
	journalCmd, err := systemd.JournalCommand(unit)
	if err != nil {
		st.detailErr = err.Error()
		a.invalidate()
		return
	}
	st.detailGen++
	st.detailErr = ""
	gen := st.detailGen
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
			st.detailErr = ans.showErr.Error()
			st.detail = nil
		} else {
			st.detailErr = ""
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
// does not take it) never arms the strip: the reason shows in the open row's
// own panel (st.armErr), under the buttons that asked, and nothing can be
// sent. A critical system service is refused before the command is even built:
// the row draws no button for it, and this is the second belt for anything
// that calls the arm without a button.
func (a *App) armServiceAction(tb *terminalTab, verb systemd.Verb, unit string, now bool) {
	sp := tb.systemPane
	st := sp.serviceState()
	if systemd.IsCritical(unit) {
		// The reason in the operator's language: unlike the builder's
		// messages below, this one is the app's own decision.
		st.armErr = tr("关键系统服务不在此处操作，请在终端自行处理") + " · " + unit
		st.armErrFor = unit
		a.invalidate()
		return
	}
	cmd, err := systemd.WriteCommand(verb, unit, now)
	if err != nil {
		st.armErr = err.Error()
		st.armErrFor = unit
		a.invalidate()
		return
	}
	st.armErr, st.armErrFor = "", ""
	sp.err = ""
	st.pending = &servicePending{verb: verb, unit: unit, now: now, cmd: cmd}
	st.done = ""
	a.invalidate()
}

// closeServiceReads drops the summary and the journal that were read for a
// unit and bumps the generation, so an answer still in flight is dropped
// instead of landing in a block that is closed.
func (st *serviceState) closeServiceReads() {
	st.detailGen++
	st.sel = ""
	st.detail = nil
	st.journal = ""
	st.detailErr = ""
}

// toggleServiceRow opens the panel under one row, or folds it when unit is
// already the open one. One row at a time: opening another closes the one
// before it, together with the 详情 and 日志 blocks it had open, and drops the
// last action's result line (it belonged to the unit before). A click on a row
// reads nothing, writes nothing and arms nothing — the reads happen only when
// 查看详情 or 日志 is pressed in the panel.
func (a *App) toggleServiceRow(tb *terminalTab, unit string) {
	st := tb.systemPane.serviceState()
	if st.expanded != unit {
		st.done = ""
	}
	if st.expanded == unit {
		st.expanded = ""
	} else {
		st.expanded = unit
	}
	st.detailOpen, st.journalOpen = false, false
	st.armErr, st.armErrFor = "", ""
	st.closeServiceReads()
	a.invalidate()
}

// toggleServiceSubView turns the open row's 详情 block (journal false) or its
// 日志 block (journal true) on or off again. The first press reads
// `systemctl show` and the journal, both read-only; both blocks share that one
// read, so the second one has its answer at once. Switching the last block off
// drops what was read and bumps the generation; a press for a row that is no
// longer open is ignored.
func (a *App) toggleServiceSubView(tb *terminalTab, unit string, journal bool) {
	st := tb.systemPane.serviceState()
	if st.expanded != unit {
		return
	}
	on, other := &st.detailOpen, &st.journalOpen
	if journal {
		on, other = &st.journalOpen, &st.detailOpen
	}
	if *on {
		*on = false
		if !*other {
			st.closeServiceReads()
		}
		a.invalidate()
		return
	}
	*on = true
	switch {
	case st.sel != unit:
		a.loadServiceDetail(tb, unit)
	default:
		a.invalidate()
	}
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
// to the open row's panel instead of squeezing the table to nothing.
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
	if st.expanded != "" {
		// The open row's panel is inside the table, above its 详情 and 日志
		// blocks; nothing else of the unit is drawn at the bottom of the page.
		return
	}
	ctCard(c, t, 0).Children(func() {
		ui.Text(c, tr("点表格里的 unit 查看详情和最近日志")).FontSize(fontSmall).TextColor(t.TextMuted)
		// A row action armed and confirmed without opening a unit still says
		// what ran: the open row's panel is not on the page to say it.
		serviceDoneLine(c, t, st)
	})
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
// the fold marker. A row is a list entry only; its actions and the on-demand
// 详情 / 日志 blocks live in the panel a click on the row opens.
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
			ctColHeader(c, t, "", panelsChevronW, false)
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

// serviceRow is one unit: a list entry only — its name, the load, active and sub
// state and the description — with the fold marker at its end. A click on the
// row opens the unit's panel right under it and a second click folds it again;
// one row is open at a time, and none by default.
func (a *App) serviceRow(c *ui.Context, t *ui.Theme, tb *terminalTab, s systemd.Service) {
	st := tb.systemPane.serviceState()
	open := st.expanded == s.Unit
	clicked := panelsRow(c, t, "sys:svc:row:"+s.Unit, open, func() {
		color := t.Text
		if s.Failed() {
			color = t.Danger
		}
		ui.Text(c, s.Unit).Width(svcUnitW).Font(mono).FontSize(fontSmall).TextColor(color).
			SingleLine().Tooltip(s.Unit + tr(" · 点击展开操作和详情"))
		ui.Text(c, s.Load).Width(svcLoadW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ctBadge(c, t, s.Active, serviceActiveColor(s, t), svcActiveW)
		ui.Text(c, s.Sub).Width(svcSubW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, s.Description).Grow(1).FontSize(fontSmall).TextColor(t.TextMuted).
			SingleLine().Tooltip(s.Description)
	})
	if clicked {
		a.toggleServiceRow(tb, s.Unit)
		open = st.expanded == s.Unit
	}
	if !open {
		return
	}
	a.servicePanel(c, t, tb, s)
}

// serviceDoneLine says what the last action ran: the open row's panel shows it
// when a row is open, the hint card when none is, so a write that succeeded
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

// servicePanel is the panel under an open row: the unit's verbs (启动 / 停止 /
// 重启 from the row, 重载 / 启用 / 禁用 from the old detail card — the same
// labels, kinds, key ids and arm logic as before), the --now switch that decides
// whether 启用 / 禁用 carry --now, and on demand the 详情 (the `systemctl show`
// summary) and the 日志 (the journal) blocks. 查看详情 and 日志 start closed: a
// press reads the unit and opens its block, a second press closes it again.
//
// A critical system service gets no verb and no --now switch here either: the
// panel says why, and armServiceAction refuses it as well, so the panel cannot
// become a way round the missing buttons. Its 查看详情 and 日志 buttons stay: both
// only read the host, so reading the unit is still allowed where changing it is
// not.
func (a *App) servicePanel(c *ui.Context, t *ui.Theme, tb *terminalTab, s systemd.Service) {
	st := tb.systemPane.serviceState()
	critical := systemd.IsCritical(s.Unit)
	panelsExpand(c, t, func() {
		if critical {
			ui.Text(c, tr("关键系统服务不在此处操作，请在终端自行处理")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		panelsActions(c, func() {
			if !critical {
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
				for _, verb := range serviceDetailVerbs() {
					verb := verb
					kind := ctButtonRow
					if serviceVerbDanger(verb) {
						kind = ctButtonRowDanger
					}
					ctButton(c, t, "sys:svc:detail:act:"+s.Unit+":"+string(verb), tr(serviceVerbLabels[verb]), kind,
						string(verb)+" · "+s.Unit, func() {
							// --now is only carried by the verbs that have it; the
							// switch does not turn a restart into an error.
							a.armServiceAction(tb, verb, s.Unit, st.now && verb.TakesNow())
						})
				}
			}
			a.serviceSubViewButton(c, t, tb, s.Unit, false)
			a.serviceSubViewButton(c, t, tb, s.Unit, true)
		})
		if st.armErr != "" && st.armErrFor == s.Unit {
			// The reason the last click on a verb of this row armed nothing:
			// in this row's panel, under the buttons that asked.
			ui.Text(c, st.armErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if !critical {
			ui.Checkbox(c.Key("sys:svc:now"), &st.now, tr("同时立即生效（--now）"))
		}
		serviceDoneLine(c, t, st)
		if st.detailOpen {
			serviceDetailBlock(c, t, s.Unit, st.detail, st.detailErr)
		}
		if st.journalOpen {
			out := st.journal
			if out == "" {
				out = tr("还没有日志输出")
			}
			panelsDetail(c, t, tr("日志 · ")+s.Unit,
				strings.Join(containerTextLines(out, containerLogLines), "\n"))
		}
	})
}

// serviceSubViewButton draws the 查看详情 or 日志 button of an open row's panel.
// Each toggles its own block inside that panel and is highlighted while the
// block is open. 查看详情 and not 详情: the window's toolbar has a 详情 button of
// its own (the monitor mode), and two of the same name in one window is
// ambiguous to screen readers and to tests.
func (a *App) serviceSubViewButton(c *ui.Context, t *ui.Theme, tb *terminalTab, unit string, journal bool) {
	st := tb.systemPane.serviceState()
	key, label, tip, on := "sys:svc:detail:"+unit, tr("查看详情"), tr("查看这个 unit 的详情"), st.detailOpen
	if journal {
		key, label, tip, on = "sys:svc:journal:"+unit, tr("日志"), tr("查看这个 unit 的最近日志"), st.journalOpen
	}
	el := ctButton(c, t, key, label, ctButtonRow, tip, func() {
		a.toggleServiceSubView(tb, unit, journal)
	})
	if on {
		el.Background(t.SurfaceHover)
	}
}

// serviceDetailBlock is the 详情 block of an open row's panel: the `systemctl
// show` summary of that unit in a bounded scroll, so a long answer scrolls
// inside its own box instead of pushing the table out of the window. detailErr
// is why the read failed: the block says so instead of waiting for an answer
// that is not coming (#520).
func serviceDetailBlock(c *ui.Context, t *ui.Theme, unit string, detail map[string]string, detailErr string) {
	ui.Column(c).FillWidth().Gap(6).Padding(8, 10).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, tr("详情 · ")+unit).Font(mono).FontSize(fontSmall).Bold().SingleLine().Tooltip(unit)
		if detail == nil {
			if detailErr != "" {
				ui.Text(c, detailErr).FontSize(fontSmall).TextColor(t.Danger)
				return
			}
			ui.Text(c, tr("正在读取 unit 详情…")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		// The property names are systemctl's own identifiers (Id, ActiveState,
		// ...), shown as they are: they are what `systemctl show -p` takes.
		// The rows sit in a tight column of their own: eleven properties at the
		// panel's own gap would make the block taller than a 900-high window.
		ui.Scroll(c).MaxHeight(panelsDetailMaxH).Children(func() {
			for _, k := range systemd.ShowKeys {
				v := strings.TrimSpace(detail[k])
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
