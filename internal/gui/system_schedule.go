package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
)

// The 定时任务 sub view of the 系统 pane: the server's user crontab (read, add,
// delete, replaced as one whole file) and its systemd timers (read-only list
// plus start/stop/enable/disable and "run the activated service now").
//
// Both halves read with hooks.run (a plain read-only OpExec, no approval) and
// change with hooks.write(..., true), which carries RequireApproval so the
// daemon's approval window and the audit trail stay the only path. Every
// changing action is plan-first: the sub view shows the exact command and only
// 确认 sends it.
//
// The parsing, the field validation and the command strings all come from
// internal/cronjobs: nothing here concatenates a command by hand, and no text
// from the host or the form is ever pasted into a shell line.

// scheduleState is the 定时任务 sub view's state (the crontab and systemd timer
// lists, the form being filled and the last answer). Reached through
// systemPane.scheduleState().
type scheduleState struct {
	// crontab: read on open and on 刷新.
	crontabLoaded bool
	crontabBusy   bool
	crontab       cronjobs.Crontab
	crontabNone   bool
	crontabErr    string
	crontabGen    int32

	// The new-entry form. Every value is validated by cronjobs before it can
	// reach a write plan.
	minute, hour, dom, month, dow, command string
	formErr                                string

	// The pending write: the whole crontab text an edit produced. Nothing is
	// sent until 确认; pendingCmd is the exact script shown with it.
	pendingText   string
	pendingFrom   string
	pendingCmd    string
	writeBusy     bool
	writeOut      string
	writeErr      string
	writeApproval string
	writeAt       time.Time
	writeGen      int32

	// systemd timers: the list, which one is picked and the pending action.
	timersLoaded bool
	timersBusy   bool
	timers       []cronjobs.Timer
	timersErr    string
	timersGen    int32
	timerSel     string

	timerAction   string
	timerUnit     string
	timerCmd      string
	timerLabel    string
	timerBusy     bool
	timerOut      string
	timerErr      string
	timerApproval string
	timerAt       time.Time
	timerGen      int32
}

// ── reading ────────────────────────────────────────────────────────────────

// refreshSystemSchedule re-reads both halves of the sub view: the pane's 刷新
// button and switching to this sub view both land here.
func (a *App) refreshSystemSchedule(tb *terminalTab) {
	if tb.systemPane == nil {
		return
	}
	a.scheduleLoadCrontab(tb)
	a.scheduleLoadTimers(tb)
}

// scheduleLoadCrontab reads the host's crontab with a plain read-only hook. A
// failed `crontab -l` that only says "no crontab" is an empty crontab, not an
// error (cronjobs.ParseRead says so); any other failure keeps the error text
// the seam returned — its exit status and the host's own words.
func (a *App) scheduleLoadCrontab(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if st.crontabBusy || tb.host == "" {
		return
	}
	st.crontabBusy = true
	st.crontabErr = ""
	st.crontabGen++
	gen := st.crontabGen
	host := tb.host
	hooks := a.systemHooks(tb)
	prefix := tr("crontab -l 失败：")
	sp.scheduleBusy(st)
	a.invalidate()

	var loaded cronjobs.Crontab
	var none bool
	var fail string
	work := func() {
		out, err := hooks.run(context.Background(), host, cronjobs.ListCrontabCommand, false, containerExecMaxBytes)
		c, n, perr := cronjobs.ParseRead(out, err)
		if perr != nil {
			fail = prefix + perr.Error()
			return
		}
		loaded, none = c, n
	}
	apply := func() {
		if st.crontabGen != gen {
			return
		}
		st.crontabBusy = false
		st.crontabLoaded = true
		sp.scheduleBusy(st)
		if fail != "" {
			st.crontabErr = fail
			a.invalidate()
			return
		}
		st.crontabErr = ""
		st.crontab = loaded
		st.crontabNone = none
		a.invalidate()
	}
	if a.window() == nil {
		work()
		apply()
		return
	}
	go func() {
		work()
		a.onMain(apply)
	}()
}

// scheduleLoadTimers reads `systemctl list-timers --all --no-pager` with a
// plain read-only hook. A host without systemd fails here and only here: the
// error stays in the timers card and the crontab half stays usable.
func (a *App) scheduleLoadTimers(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if st.timersBusy || tb.host == "" {
		return
	}
	st.timersBusy = true
	st.timersErr = ""
	st.timersGen++
	gen := st.timersGen
	host := tb.host
	hooks := a.systemHooks(tb)
	prefix := tr("systemctl list-timers 失败：")
	sp.scheduleBusy(st)
	a.invalidate()

	var timers []cronjobs.Timer
	var fail string
	work := func() {
		out, err := hooks.run(context.Background(), host, cronjobs.ListTimersCommand, false, containerExecMaxBytes)
		if err != nil {
			fail = prefix + err.Error()
			return
		}
		timers = cronjobs.ParseTimers(out)
	}
	apply := func() {
		if st.timersGen != gen {
			return
		}
		st.timersBusy = false
		st.timersLoaded = true
		sp.scheduleBusy(st)
		if fail != "" {
			st.timersErr = fail
			a.invalidate()
			return
		}
		st.timersErr = ""
		st.timers = timers
		// A selection that is no longer in the list is dropped, so the action
		// card can never act on a timer the host does not have.
		if st.timerSel != "" && !schedHasTimer(timers, st.timerSel) {
			st.timerSel = ""
		}
		a.invalidate()
	}
	if a.window() == nil {
		work()
		apply()
		return
	}
	go func() {
		work()
		a.onMain(apply)
	}()
}

func schedHasTimer(timers []cronjobs.Timer, unit string) bool {
	for _, t := range timers {
		if t.Unit == unit {
			return true
		}
	}
	return false
}

// scheduleBusy keeps the pane header's 读取中… in step with the four calls this
// sub view can have in flight.
func (sp *systemPane) scheduleBusy(st *scheduleState) {
	sp.busy = st.crontabBusy || st.timersBusy || st.writeBusy || st.timerBusy
}

// ── editing the crontab (plan-first) ───────────────────────────────────────

// schedulePlanWrite arms one whole-crontab write: the text, what the edit was
// and the exact script that will replace the file. Nothing is sent until 确认.
func (a *App) schedulePlanWrite(tb *terminalTab, text, from string) {
	st := tb.systemPane.scheduleState()
	st.pendingText = text
	st.pendingFrom = from
	st.pendingCmd = cronjobs.WriteCommand(text)
	st.writeErr = ""
	st.writeOut = ""
	st.writeApproval = ""
	st.writeAt = time.Time{}
	a.invalidate()
}

// scheduleAskAdd validates the form and builds the write plan. An invalid
// field or a crontab that was not read first shows an error in the card and
// sends nothing.
func (a *App) scheduleAskAdd(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if !st.crontabLoaded || st.crontabErr != "" {
		st.formErr = tr("先读取当前 crontab 再修改")
		a.invalidate()
		return
	}
	next := cronjobs.ParseCrontab(st.crontab.Text())
	if err := next.Add(st.minute, st.hour, st.dom, st.month, st.dow, st.command); err != nil {
		st.formErr = scheduleFieldError(err)
		a.invalidate()
		return
	}
	st.formErr = ""
	a.schedulePlanWrite(tb, next.Text(), tr("新增条目"))
}

// scheduleAskDelete builds the write plan for "remove the i-th entry". The
// whole file is rewritten without that line, so a comment, a NAME=value
// setting and the other entries survive.
func (a *App) scheduleAskDelete(tb *terminalTab, i int) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if !st.crontabLoaded || st.crontabErr != "" {
		st.writeErr = tr("先读取当前 crontab 再修改")
		a.invalidate()
		return
	}
	next := cronjobs.ParseCrontab(st.crontab.Text())
	if err := next.Delete(i); err != nil {
		st.writeErr = err.Error()
		a.invalidate()
		return
	}
	a.schedulePlanWrite(tb, next.Text(), fmt.Sprintf(tr("删除第 %d 条"), i+1))
}

// scheduleCancelWrite drops the pending write: nothing was sent, so there is
// nothing to undo.
func (a *App) scheduleCancelWrite(tb *terminalTab) {
	st := tb.systemPane.scheduleState()
	st.pendingText = ""
	st.pendingFrom = ""
	st.pendingCmd = ""
	a.invalidate()
}

// scheduleConfirmWrite sends the pending write through hooks.write with
// requireApproval=true, so the daemon's approval window asks the human once
// more and the audit trail records it. On success the crontab is read back, so
// the page shows what the host now has.
func (a *App) scheduleConfirmWrite(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if tb.host == "" || st.pendingCmd == "" || st.writeBusy {
		return
	}
	script := st.pendingCmd
	st.writeErr = ""
	st.writeOut = ""
	st.writeApproval = ""
	st.writeAt = time.Time{}
	st.writeBusy = true
	st.writeGen++
	gen := st.writeGen
	host := tb.host
	hooks := a.systemHooks(tb)
	prefix := tr("写入失败：")
	sp.scheduleBusy(st)
	a.invalidate()

	var approval, out string
	var fail string
	work := func() {
		ap, so, err := hooks.write(context.Background(), host, script, true)
		approval, out = ap, so
		if err != nil {
			fail = prefix + err.Error()
		}
	}
	apply := func() {
		if st.writeGen != gen {
			return
		}
		st.writeBusy = false
		sp.scheduleBusy(st)
		st.writeOut = strings.TrimSpace(out)
		st.writeApproval = approval
		st.writeAt = time.Now()
		if fail != "" {
			st.writeErr = fail
			a.invalidate()
			return
		}
		st.writeErr = ""
		st.pendingText = ""
		st.pendingFrom = ""
		st.pendingCmd = ""
		a.invalidate()
		// The page must show what the host really has now.
		a.scheduleLoadCrontab(tb)
	}
	if a.window() == nil {
		work()
		apply()
		return
	}
	go func() {
		work()
		a.onMain(apply)
	}()
}

// scheduleFieldError turns a cronjobs field refusal into the user's language,
// naming the field that was refused.
func scheduleFieldError(err error) string {
	var fe *cronjobs.FieldError
	if !errors.As(err, &fe) {
		return err.Error()
	}
	label := tr("字段")
	switch fe.Field {
	case cronjobs.FieldMinute:
		label = tr("分")
	case cronjobs.FieldHour:
		label = tr("时")
	case cronjobs.FieldDom:
		label = tr("日")
	case cronjobs.FieldMonth:
		label = tr("月")
	case cronjobs.FieldDow:
		label = tr("周")
	case cronjobs.FieldCommand:
		label = tr("命令")
	}
	switch fe.Reason {
	case cronjobs.ReasonEmpty:
		return fmt.Sprintf(tr("%s：%s"), label, tr("不能为空"))
	case cronjobs.ReasonChars:
		return fmt.Sprintf(tr("%s：%s"), label, fmt.Sprintf(tr("%q 含非法字符"), fe.Value))
	case cronjobs.ReasonRange:
		return fmt.Sprintf(tr("%s：%s"), label, fmt.Sprintf(tr("%q 超出范围 %d–%d"), fe.Value, fe.Min, fe.Max))
	case cronjobs.ReasonOrder:
		return fmt.Sprintf(tr("%s：%s"), label, fmt.Sprintf(tr("%q 的区间起点大于终点"), fe.Value))
	case cronjobs.ReasonStep:
		return fmt.Sprintf(tr("%s：%s"), label, fmt.Sprintf(tr("%q 的步长必须是正整数"), fe.Value))
	case cronjobs.ReasonNewline:
		return fmt.Sprintf(tr("%s：%s"), label, tr("不能含换行"))
	case cronjobs.ReasonNUL:
		return fmt.Sprintf(tr("%s：%s"), label, tr("不能含 NUL 字符"))
	}
	return err.Error()
}

// ── acting on timers (plan-first) ──────────────────────────────────────────

// scheduleSelectTimer picks the timer the action buttons act on and drops a
// pending action that belonged to the one picked before.
func (a *App) scheduleSelectTimer(tb *terminalTab, unit string) {
	st := tb.systemPane.scheduleState()
	st.timerSel = unit
	st.timerAction = ""
	st.timerUnit = ""
	st.timerCmd = ""
	st.timerLabel = ""
	st.timerErr = ""
	st.timerOut = ""
	st.timerApproval = ""
	st.timerAt = time.Time{}
	a.invalidate()
}

// scheduleAskTimer validates the unit name, builds the command and shows it.
// Nothing is sent until 确认.
func (a *App) scheduleAskTimer(tb *terminalTab, action, unit, label string) {
	st := tb.systemPane.scheduleState()
	cmd, err := cronjobs.TimerCommand(action, unit)
	if err != nil {
		st.timerErr = tr("unit 名不合法：") + err.Error()
		a.invalidate()
		return
	}
	st.timerErr = ""
	st.timerAction = action
	st.timerUnit = unit
	st.timerCmd = cmd
	st.timerLabel = label
	st.timerOut = ""
	st.timerApproval = ""
	st.timerAt = time.Time{}
	a.invalidate()
}

// scheduleCancelTimer drops the pending timer action.
func (a *App) scheduleCancelTimer(tb *terminalTab) {
	st := tb.systemPane.scheduleState()
	st.timerAction = ""
	st.timerUnit = ""
	st.timerCmd = ""
	st.timerLabel = ""
	a.invalidate()
}

// scheduleConfirmTimer sends the pending systemd command through hooks.write
// with requireApproval=true and then re-reads the timer list.
func (a *App) scheduleConfirmTimer(tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	if tb.host == "" || st.timerCmd == "" || st.timerBusy {
		return
	}
	script := st.timerCmd
	st.timerErr = ""
	st.timerOut = ""
	st.timerApproval = ""
	st.timerAt = time.Time{}
	st.timerBusy = true
	st.timerGen++
	gen := st.timerGen
	host := tb.host
	hooks := a.systemHooks(tb)
	prefix := tr("systemctl 失败：")
	sp.scheduleBusy(st)
	a.invalidate()

	var approval, out string
	var fail string
	work := func() {
		ap, so, err := hooks.write(context.Background(), host, script, true)
		approval, out = ap, so
		if err != nil {
			fail = prefix + err.Error()
		}
	}
	apply := func() {
		if st.timerGen != gen {
			return
		}
		st.timerBusy = false
		sp.scheduleBusy(st)
		st.timerOut = strings.TrimSpace(out)
		st.timerApproval = approval
		st.timerAt = time.Now()
		if fail != "" {
			st.timerErr = fail
			a.invalidate()
			return
		}
		st.timerErr = ""
		st.timerAction = ""
		st.timerUnit = ""
		st.timerCmd = ""
		st.timerLabel = ""
		a.invalidate()
		a.scheduleLoadTimers(tb)
	}
	if a.window() == nil {
		work()
		apply()
		return
	}
	go func() {
		work()
		a.onMain(apply)
	}()
}

// ── confirmation ───────────────────────────────────────────────────────────
// ── view ───────────────────────────────────────────────────────────────────

// scheduleConfirms hands the pane the two things this sub view can have armed:
// the whole-crontab write and the selected timer's action. Both are shown by
// the pane's confirmation strip (systemConfirmArea) — this file draws no strip
// of its own.
func (a *App) scheduleConfirms(tb *terminalTab) []systemConfirmBar {
	sp := tb.systemPane
	if sp == nil || sp.sched == nil {
		return nil
	}
	st := sp.sched
	var bars []systemConfirmBar
	if st.pendingCmd != "" {
		bars = append(bars, systemConfirmBar{
			title:  tr("写入整份 crontab") + " · " + st.pendingFrom,
			cmd:    st.pendingCmd,
			danger: true,
			busy:   st.writeBusy,
			onYes:  func() { a.scheduleConfirmWrite(tb) },
			onNo:   func() { a.scheduleCancelWrite(tb) },
		})
	}
	if st.timerCmd != "" {
		bars = append(bars, systemConfirmBar{
			title:  "systemctl · " + st.timerLabel + " " + st.timerUnit,
			cmd:    st.timerCmd,
			danger: scheduleTimerDanger(st.timerAction),
			busy:   st.timerBusy,
			onYes:  func() { a.scheduleConfirmTimer(tb) },
			onNo:   func() { a.scheduleCancelTimer(tb) },
		})
	}
	return bars
}

// scheduleTimerDanger says which timer verbs count as destructive: stopping
// and disabling a unit takes a service off the host, while starting and
// enabling put it in service.
func scheduleTimerDanger(action string) bool {
	return action == "stop" || action == "disable"
}

// systemScheduleView renders the 定时任务 sub view of the 系统 pane: the
// crontab card, the add form, the pending write's plan, the result, the timer
// table and the selected timer's actions. The cards sit at their natural
// height in the pane's page scroll, so a short window scrolls to them instead
// of squeezing the tables to nothing.
func (a *App) systemScheduleView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	a.scheduleCrontabCard(c, t, tb, st)
	a.scheduleFormCard(c, t, tb, st)
	a.scheduleWritePlanCard(c, t, tb, st)
	a.scheduleWriteResultCard(c, t, st)
	a.scheduleTimersCard(c, t, tb, st)
	a.scheduleTimerActionCard(c, t, tb, st)
}

// Widths of the two tables, in DIPs. They are sized for the narrowest window
// this repository supports (780 wide, tested at 900): the time fields are
// short, and the date, unit and activated-service columns get what mono 10.5
// needs for systemctl's own words without pushing the table out of its card.
const (
	schedFieldW = 44
	schedRelW   = 64
	schedDateW  = 178
	schedUnitW  = 150
)

// schedCell is one fixed-width monospace cell of the tables.
func schedCell(c *ui.Context, t *ui.Theme, s string, w float32) {
	ui.Text(c, s).Width(w).Font(mono).FontSize(fontMicro).TextColor(t.Text).SingleLine()
}

// scheduleCrontabCard is the host's crontab: what `crontab -l` answered, one
// row per entry with its 删除 button.
func (a *App) scheduleCrontabCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("用户 crontab")).FontSize(fontBody).Bold().SingleLine()
			if st.crontabLoaded && st.crontabErr == "" {
				ui.Text(c, fmt.Sprintf(tr("共 %d 行，%d 条定时任务"), len(st.crontab.Lines), len(st.crontab.Entries))).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			// The pane header already says 读取中…: the card does not repeat it.
			ui.Spacer(c)
		})
		if st.crontabErr != "" {
			ui.Text(c, st.crontabErr).FontSize(fontSmall).TextColor(t.Danger)
			return
		}
		if !st.crontabLoaded {
			return
		}
		if st.crontabNone {
			ui.Text(c, tr("这台主机还没有 crontab（crontab -l 报 no crontab），这不是错误：下面是空的，可以直接新增第一条。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if len(st.crontab.Entries) == 0 {
			ctEmptyState(c, t, "server", tr("没有定时任务条目"),
				tr("在下面的表单里新增一条；修改一条 = 先删除再新增"))
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			for _, h := range []string{tr("分"), tr("时"), tr("日"), tr("月"), tr("周")} {
				ctColHeader(c, t, h, schedFieldW, false)
			}
			ctColHeader(c, t, tr("命令"), 0, true)
			ctColHeader(c, t, tr("操作"), 56, false)
		})
		ui.Divider(c)
		for i, e := range st.crontab.Entries {
			i, e := i, e
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				schedCell(c, t, e.Minute, schedFieldW)
				schedCell(c, t, e.Hour, schedFieldW)
				schedCell(c, t, e.Dom, schedFieldW)
				schedCell(c, t, e.Month, schedFieldW)
				schedCell(c, t, e.Dow, schedFieldW)
				ui.Text(c, e.Command).Grow(1).Shrink(1).Font(mono).FontSize(fontMicro).TextColor(t.Text).
					SingleLine().Tooltip(e.Command)
				ctButton(c, t, fmt.Sprintf("sys:sched:del:%d", i), tr("删除"), ctButtonRowDanger,
					tr("删除这一条（整份写回时去掉这一行）"), func() {
						a.scheduleAskDelete(tb, i)
					})
			})
		}
	})
}

// scheduleFormCard is the add-entry form: the five time fields, the command
// and 生成写入计划, which validates everything and then shows the plan. It
// never sends anything by itself.
func (a *App) scheduleFormCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("新增条目")).FontSize(fontBody).Bold().SingleLine()
			ui.Text(c, tr("修改一条 = 先删除再新增；写入时整份 crontab 一起替换（注释和 SHELL/PATH 等设置原样保留）。")).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			schedFormField(c, t, "sys:sched:f:min", tr("分"), &st.minute, "0-59")
			schedFormField(c, t, "sys:sched:f:hour", tr("时"), &st.hour, "0-23")
			schedFormField(c, t, "sys:sched:f:dom", tr("日"), &st.dom, "1-31")
			schedFormField(c, t, "sys:sched:f:month", tr("月"), &st.month, "1-12")
			schedFormField(c, t, "sys:sched:f:dow", tr("周"), &st.dow, "0-7")
			ui.Text(c, tr("命令")).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
			ui.TextInput(c.Key("sys:sched:f:cmd"), &st.command).
				Label(tr("定时任务的命令")).
				Placeholder(tr("要执行的命令，不能含换行")).Grow(1).
				OnSubmit(func() { a.scheduleAskAdd(tb) })
			ctButton(c, t, "sys:sched:add:plan", tr("生成写入计划"), ctButtonPrimary,
				tr("先校验并展示将写入的 crontab 和精确命令，确认后才发"), func() {
					a.scheduleAskAdd(tb)
				})
		})
		// Every field is required: the placeholders carry the accepted range
		// and this line says what is mandatory and that Enter submits.
		ui.Text(c, tr("五个时间字段和命令都必填，时间字段可用 * 表示任意；在命令框里按 Enter 等于点「生成写入计划」。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		if st.formErr != "" {
			ui.Text(c, st.formErr).FontSize(fontSmall).TextColor(t.Danger)
		}
	})
}

func schedFormField(c *ui.Context, t *ui.Theme, key, label string, value *string, placeholder string) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
		ui.TextInput(c.Key(key), value).Width(52).Placeholder(placeholder)
	})
}

// scheduleWritePlanCard shows the whole crontab that is about to replace the
// host's, line by line, next to the exact command that will do it (the pane's
// confirmation strip carries 将执行 and 确认). The write button only exists on
// that strip, so nothing reaches the host before the human has seen both.
func (a *App) scheduleWritePlanCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	if st.pendingText == "" {
		return
	}
	next := cronjobs.ParseCrontab(st.pendingText)
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("将写入的 crontab")).FontSize(fontBody).Bold().SingleLine()
			ui.Text(c, st.pendingFrom).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprintf(tr("共 %d 行，%d 条定时任务"), len(next.Lines), len(next.Entries))).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ui.Spacer(c)
		})
		lines := next.Lines
		const maxPlanLines = 12
		if len(lines) > maxPlanLines {
			lines = lines[:maxPlanLines]
		}
		for i, line := range lines {
			ui.Text(c, fmt.Sprintf("%d. %s", i+1, line)).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(line)
		}
		if len(next.Lines) > len(lines) {
			ui.Text(c, fmt.Sprintf(tr("… 还有 %d 行"), len(next.Lines)-len(lines))).
				FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Text(c, tr("确认前不会改动主机：命令在页面底部，点「确认」才会写入。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

// scheduleWriteResultCard is the answer of the last write: the approval
// verdict, the output, and the error (exit status and the host's words) when
// it failed.
func (a *App) scheduleWriteResultCard(c *ui.Context, t *ui.Theme, st *scheduleState) {
	if st.writeErr == "" && st.writeOut == "" && st.writeApproval == "" && st.writeAt.IsZero() {
		return
	}
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("写入结果")).FontSize(fontBody).Bold().SingleLine()
			if st.writeApproval != "" {
				ui.Text(c, tr("审批")+": "+st.writeApproval).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
		})
		if st.writeErr != "" {
			ui.Text(c, st.writeErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if st.writeOut == "" {
			if st.writeErr == "" {
				ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			return
		}
		for _, line := range containerTextLines(st.writeOut, 8) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(line)
		}
	})
}

// scheduleTimersCard is the read-only timer table. A host without systemd
// shows why here and nowhere else, and the crontab card above stays usable.
func (a *App) scheduleTimersCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("systemd timers")).FontSize(fontBody).Bold().SingleLine()
			if st.timersLoaded && st.timersErr == "" && len(st.timers) > 0 {
				ui.Text(c, fmt.Sprintf(tr("%d 个 timer"), len(st.timers))).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
		})
		if st.timersErr != "" {
			ui.Text(c, st.timersErr).FontSize(fontSmall).TextColor(t.Danger)
			ui.Text(c, tr("这台主机可能没有 systemd，或 list-timers 不可用；上面的 crontab 管理不受影响。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		if !st.timersLoaded {
			return
		}
		if len(st.timers) == 0 {
			ctEmptyState(c, t, "server", tr("这台主机没有 systemd timer"), "")
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, "NEXT", schedDateW, false)
			ctColHeader(c, t, "LEFT", schedRelW, false)
			ctColHeader(c, t, "LAST", schedDateW, false)
			ctColHeader(c, t, "PASSED", schedRelW, false)
			ctColHeader(c, t, "UNIT", schedUnitW, false)
			ctColHeader(c, t, "ACTIVATES", 0, true)
		})
		ui.Divider(c)
		for _, tm := range st.timers {
			tm := tm
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				schedCell(c, t, tm.Next, schedDateW)
				schedCell(c, t, tm.Left, schedRelW)
				schedCell(c, t, tm.Last, schedDateW)
				schedCell(c, t, tm.Passed, schedRelW)
				active := st.timerSel == tm.Unit
				// A unit name longer than its column ends in an ellipsis; the
				// full name stays in the tooltip (ctSegment sets it from the
				// label) and in the action card below.
				el := ctSegment(c, t, "sys:sched:timer:"+tm.Unit, tm.Unit, active).Width(schedUnitW).Shrink(0)
				if el.Clicked() && !active {
					a.scheduleSelectTimer(tb, tm.Unit)
				}
				ui.Text(c, tm.Activates).Grow(1).Shrink(1).Font(mono).FontSize(fontMicro).TextColor(t.Text).
					SingleLine().Tooltip(tm.Activates)
			})
		}
	})
}

// scheduleTimerActionCard is the selected timer's actions, the pending command
// (plan-first) and the last answer.
func (a *App) scheduleTimerActionCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	if st.timerSel == "" {
		return
	}
	var sel *cronjobs.Timer
	for i := range st.timers {
		if st.timers[i].Unit == st.timerSel {
			sel = &st.timers[i]
			break
		}
	}
	if sel == nil {
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("选中的 timer")+": "+sel.Unit).FontSize(fontBody).Bold().SingleLine().
				Grow(1).Shrink(1).Tooltip(sel.Unit)
			if sel.Activates != "" {
				ui.Text(c, tr("对应的 service")+": "+sel.Activates).
					FontSize(fontSmall).TextColor(t.TextMuted).SingleLine().Tooltip(sel.Activates)
			}
		})
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			// 启动 is the sub view's main action on a timer; stopping or
			// disabling it takes it out of service, so those two carry the
			// danger edge.
			ctButton(c, t, "sys:sched:timer:start", tr("启动"), ctButtonPrimary,
				tr("启动这个 timer"), func() {
					a.scheduleAskTimer(tb, "start", sel.Unit, tr("启动"))
				})
			systemDangerButton(c, t, "sys:sched:timer:stop", tr("停止"), tr("停止这个 timer"), func() {
				a.scheduleAskTimer(tb, "stop", sel.Unit, tr("停止"))
			})
			ctButton(c, t, "sys:sched:timer:enable", tr("启用"), ctButtonPlain, tr("启用这个 timer"), func() {
				a.scheduleAskTimer(tb, "enable", sel.Unit, tr("启用"))
			})
			systemDangerButton(c, t, "sys:sched:timer:disable", tr("禁用"), tr("禁用这个 timer"), func() {
				a.scheduleAskTimer(tb, "disable", sel.Unit, tr("禁用"))
			})
			if sel.Activates != "" {
				acts := sel.Activates
				ctButton(c, t, "sys:sched:timer:trigger", tr("立即触发")+" "+acts, ctButtonPlain,
					tr("现在启动这个 timer 触发的 service"), func() {
						a.scheduleAskTimer(tb, "start", acts, tr("立即触发"))
					})
			}
		})
		if st.timerErr != "" {
			ui.Text(c, st.timerErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if st.timerCmd != "" {
			// The command and 确认 live on the pane's confirmation strip, at
			// the bottom of the page.
			ui.Text(c, tr("确认条在页面底部：点「确认」才会执行。")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if st.timerOut == "" && st.timerApproval == "" && st.timerAt.IsZero() {
			return
		}
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("执行结果")).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
			if st.timerApproval != "" {
				ui.Text(c, tr("审批")+": "+st.timerApproval).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
		})
		if st.timerOut == "" {
			if st.timerErr == "" {
				ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			return
		}
		for _, line := range containerTextLines(st.timerOut, 8) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
		}
	})
}
