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

	// systemd timers: the list and the pending action.
	timersLoaded bool
	timersBusy   bool
	timers       []cronjobs.Timer
	timersErr    string
	timersGen    int32

	// expanded is the row whose panel is open right under the one 定时任务
	// list: "cron:<i>" for the i-th crontab entry, "timer:<unit>" for a
	// systemd timer, "" while every row is folded. One row at a time; a
	// switch or a 刷新 folds it again (refreshSystemSchedule).
	expanded string
	// timerSel mirrors the unit of the expanded timer row ("" while a crontab
	// entry is open or nothing is): expanded owns the open row, and timerSel
	// stays in step so "which timer is picked" has one answer.
	timerSel string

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
// button, opening the pane and switching back to this sub view all land here.
// The open row is folded first: a fresh read is a new picture of the host, so
// the panel that was open belongs to the picture before it.
func (a *App) refreshSystemSchedule(tb *terminalTab) {
	if tb.systemPane == nil {
		return
	}
	a.scheduleFoldAll(tb.systemPane.scheduleState())
	a.scheduleLoadCrontab(tb)
	a.scheduleLoadTimers(tb)
}

// scheduleFoldAll folds the open row and forgets the timer it mirrored.
func (a *App) scheduleFoldAll(st *scheduleState) {
	st.expanded = ""
	st.timerSel = ""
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
		// A crontab entry is named by its index, and a reload shifts the
		// indices, so an open crontab row (never a timer's) is folded.
		if strings.HasPrefix(st.expanded, "cron:") {
			st.expanded = ""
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
		// An open timer row that is no longer in the list is folded, so the
		// panel can never act on a timer the host does not have; the timer
		// that is still there keeps its panel open across the reload, so the
		// result of the action that triggered it stays on screen.
		if unit, ok := strings.CutPrefix(st.expanded, "timer:"); ok && !schedHasTimer(timers, unit) {
			st.expanded = ""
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

// scheduleSelectTimer opens the named timer's row (making it the one whose
// panel the action buttons live in) and drops a pending action that belonged
// to the row open before. It is the named form of clicking a timer row
// (scheduleToggleRow); an already open timer stays open.
func (a *App) scheduleSelectTimer(tb *terminalTab, unit string) {
	key := "timer:" + unit
	if tb.systemPane.scheduleState().expanded != key {
		a.scheduleToggleRow(tb, key)
	}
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

// systemScheduleView renders the 定时任务 sub view of the 系统 pane: the add
// form — with the write plan and its result right under it, so what appears
// after 生成写入计划 appears where the click was — and one 定时任务 list: the
// user's crontab entries and the systemd timers as rows of one table, each row
// opening its own panel underneath (删除 for a crontab entry; the start / stop /
// enable / disable / run-now verbs and the timer's state for a timer). One row
// is open at a time. The cards sit at their natural height in the pane's page
// scroll, so a short window scrolls to them instead of squeezing the rows to
// nothing.
func (a *App) systemScheduleView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	if sp == nil {
		return
	}
	st := sp.scheduleState()
	a.scheduleFormCard(c, t, tb, st)
	a.scheduleWritePlanCard(c, t, tb, st)
	a.scheduleWriteResultCard(c, t, st)
	a.scheduleListCard(c, t, tb, st)
}

// Widths of the one 定时任务 table, in DIPs. They are sized for the narrowest
// window this repository supports (780 wide, tested at 900): the source and
// state columns hold short words, the plan / next-trigger column takes
// systemctl's own date, and a timer's unit keeps the fixed cell it had when
// the two lists were two tables (a longer unit name ends in an ellipsis inside
// its column and stays there). They are untyped constants so a test can print
// them with %d (system_pane_test.go does).
const (
	// schedSourceW is the 来源 column: "crontab" or "timer".
	schedSourceW = 64
	// schedDateW is the 计划 / 下次触发 column: the five cron fields
	// ("0 3 * * *", or "@reboot") or the timer's NEXT
	// ("Mon 2024-06-03 06:00:00 UTC").
	schedDateW = 178
	// schedUnitW is the width of a timer's unit cell: the unit name is a
	// fixed cell so a long name cannot push the state column around, and a
	// Spacer takes the rest of the row (a crontab row's command grows into it).
	schedUnitW = 150
	// schedStateW is the 状态 column: 可写/只读 for a crontab entry (whether
	// its 删除 is offered), LEFT ("5h 12min") for a timer.
	schedStateW = 96
)

// schedCell is one fixed-width monospace cell of the table.
func schedCell(c *ui.Context, t *ui.Theme, s string, w float32) {
	ui.Text(c, s).Width(w).Font(mono).FontSize(fontMicro).TextColor(t.Text).SingleLine()
}

// schedRow is one row of the one 定时任务 list: a crontab entry or a systemd
// timer. key is what expanded holds while the row is open ("cron:<i>" or
// "timer:<unit>"); cron and timer tell the two apart (exactly one is set).
type schedRow struct {
	key    string
	source string
	plan   string
	text   string // the entry's command, or the timer's unit
	status string
	idx    int // crontab entry index (scheduleAskDelete)
	cron   *cronjobs.Entry
	timer  *cronjobs.Timer
}

// schedPlan is an entry's schedule on one line: the five time fields, or the
// keyword of a special line (@reboot, @daily, …) which the parser keeps in
// Minute and leaves the other four empty.
func schedPlan(e cronjobs.Entry) string {
	fields := []string{e.Minute, e.Hour, e.Dom, e.Month, e.Dow}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if s := strings.TrimSpace(f); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

// schedCrontabWritable says whether the crontab half can be changed right now:
// a failed read means a whole-file replace could lose entries the page never
// saw, so nothing is planned and the panel says so.
func schedCrontabWritable(st *scheduleState) bool {
	return st.crontabLoaded && st.crontabErr == ""
}

// scheduleListCard renders the one 定时任务 list: the crontab's summary and
// the timers' beside it, each half's own error or note in its own line (one
// failing read never hides the other half), then the table: one row per
// crontab entry and per systemd timer, with the fold marker at the end of the
// row. A click opens that row's panel under it (scheduleRow).
func (a *App) scheduleListCard(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	ctCard(c, t, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("定时任务")).FontSize(fontBody).Bold().SingleLine()
			ui.Text(c, tr("用户 crontab")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			if st.crontabLoaded && st.crontabErr == "" {
				ui.Text(c, fmt.Sprintf(tr("共 %d 行，%d 条定时任务"), len(st.crontab.Lines), len(st.crontab.Entries))).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			ui.Text(c, tr("systemd timers")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			if st.timersLoaded && st.timersErr == "" && len(st.timers) > 0 {
				ui.Text(c, fmt.Sprintf(tr("%d 个 timer"), len(st.timers))).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
		})
		if st.crontabErr != "" {
			ui.Text(c, st.crontabErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if st.crontabErr == "" && st.crontabLoaded && st.crontabNone {
			ui.Text(c, tr("这台主机还没有 crontab（crontab -l 报 no crontab），这不是错误：下面是空的，可以直接新增第一条。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if st.crontabErr == "" && st.crontabLoaded && len(st.crontab.Entries) == 0 {
			ui.Text(c, tr("没有定时任务条目")+" — "+tr("用上面的表单新增一条；修改一条 = 先删除再新增。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if st.timersErr != "" {
			ui.Text(c, st.timersErr).FontSize(fontSmall).TextColor(t.Danger)
			ui.Text(c, tr("这台主机可能没有 systemd，或 list-timers 不可用；crontab 条目仍可管理。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
		}
		if st.timersErr == "" && st.timersLoaded && len(st.timers) == 0 {
			ui.Text(c, tr("这台主机没有 systemd timer")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		a.scheduleRows(c, t, tb, st)
	})
}

// scheduleRows draws the table header and the rows of the one 定时任务 list:
// the crontab entries first, then the systemd timers, one divider between two
// rows. Nothing is drawn while neither half answered with something to list.
func (a *App) scheduleRows(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState) {
	rows := make([]schedRow, 0, len(st.crontab.Entries)+len(st.timers))
	// A crontab entry that came from an earlier read is still listed after a
	// failed re-read, as 只读: it is what the page last saw, and the error line
	// above says the host did not answer this time.
	if len(st.crontab.Entries) > 0 {
		status := tr("只读")
		if schedCrontabWritable(st) {
			status = tr("可写")
		}
		for i := range st.crontab.Entries {
			e := &st.crontab.Entries[i]
			rows = append(rows, schedRow{
				key: fmt.Sprintf("cron:%d", i), source: "crontab",
				plan: schedPlan(*e), text: e.Command, status: status, idx: i, cron: e,
			})
		}
	}
	if st.timersLoaded && st.timersErr == "" {
		for i := range st.timers {
			tm := &st.timers[i]
			rows = append(rows, schedRow{
				key: "timer:" + tm.Unit, source: "timer",
				plan: tm.Next, text: tm.Unit, status: tm.Left, timer: tm,
			})
		}
	}
	if len(rows) == 0 {
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctColHeader(c, t, tr("来源"), schedSourceW, false)
		ctColHeader(c, t, tr("计划 / 下次触发"), schedDateW, false)
		ctColHeader(c, t, tr("命令或 unit"), 0, true)
		ctColHeader(c, t, tr("状态"), schedStateW, false)
		ctColHeader(c, t, "", panelsChevronW, false)
	})
	ui.Divider(c)
	for i := range rows {
		a.scheduleRow(c, t, tb, st, rows[i])
		if i < len(rows)-1 {
			ui.Divider(c)
		}
	}
}

// scheduleRow is one row of the one 定时任务 list: a list entry only — the
// source, the plan (or the timer's next trigger), the command or unit and the
// state — with the fold marker at its end. A click opens the row's panel right
// under it and a second click folds it again; one row is open at a time.
func (a *App) scheduleRow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState, row schedRow) {
	open := st.expanded == row.key
	clicked := panelsRow(c, t, "sys:sched:row:"+row.key, open, func() {
		ui.Text(c, row.source).Width(schedSourceW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		schedCell(c, t, row.plan, schedDateW)
		if row.timer != nil {
			// The unit keeps its own fixed cell (schedUnitW) and a Spacer
			// fills the rest of the command column, so the state column lines
			// up with the crontab rows above it.
			ui.Text(c, row.text).Width(schedUnitW).Shrink(0).Font(mono).FontSize(fontMicro).TextColor(t.Text).
				SingleLine().Tooltip(row.text + tr(" · 点击展开操作"))
			ui.Spacer(c)
		} else {
			ui.Text(c, row.text).Grow(1).Shrink(1).Font(mono).FontSize(fontMicro).TextColor(t.Text).
				SingleLine().Tooltip(row.text)
		}
		ui.Text(c, row.status).Width(schedStateW).FontSize(fontMicro).TextColor(t.TextMuted).
			SingleLine().Tooltip(row.status)
	})
	if clicked {
		a.scheduleToggleRow(tb, row.key)
		open = st.expanded == row.key
	}
	if !open {
		return
	}
	if row.timer != nil {
		a.scheduleTimerPanel(c, t, tb, st, *row.timer)
		return
	}
	a.scheduleCronPanel(c, t, tb, st, *row.cron, row.idx)
}

// scheduleToggleRow opens or folds the panel of one row of the list: one row
// at a time, a second click folds it. A pending systemctl action belongs to
// the row that was open, so switching or folding drops it (its confirmation
// strip on the pane goes with it), the way picking another timer did before.
func (a *App) scheduleToggleRow(tb *terminalTab, key string) {
	st := tb.systemPane.scheduleState()
	if st.expanded == key {
		st.expanded = ""
	} else {
		st.expanded = key
	}
	st.timerSel = ""
	if unit, ok := strings.CutPrefix(st.expanded, "timer:"); ok {
		st.timerSel = unit
	}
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

// scheduleCronPanel is the panel under an open crontab entry: what deleting it
// does — the whole crontab is written back without this line, comments and
// shell settings kept — and the 删除 button in the danger colour (the same
// button, key, tooltip and plan path the crontab card used to carry in the
// row). When the crontab cannot be changed right now the panel says why
// instead of offering a button that could only fail.
func (a *App) scheduleCronPanel(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState, e cronjobs.Entry, i int) {
	panelsExpand(c, t, func() {
		ui.Text(c, tr("这一条在用户 crontab 里：删除会把整份 crontab 写回（去掉这一行），注释和 SHELL/PATH 等设置原样保留。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		if !schedCrontabWritable(st) {
			ui.Text(c, tr("先读取当前 crontab 再修改")).FontSize(fontSmall).TextColor(t.Danger)
			return
		}
		panelsActions(c, func() {
			ctButton(c, t, fmt.Sprintf("sys:sched:del:%d", i), tr("删除"), ctButtonRowDanger,
				tr("删除这一条（整份写回时去掉这一行）"), func() {
					a.scheduleAskDelete(tb, i)
				})
		})
	})
}

// scheduleTimerPanel is the panel under an open systemd timer: the timer's own
// row of `systemctl list-timers` (NEXT / LEFT / LAST / PASSED, the unit and
// the service it activates), the verbs (启动 / 停止 / 启用 / 禁用 / 立即触发
// — the same labels, kinds, key ids and arm path as before), the pending
// command's hint and the result of the last action that ran on this timer.
func (a *App) scheduleTimerPanel(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scheduleState, tm cronjobs.Timer) {
	panelsExpand(c, t, func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapMid).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			schedCellInfo(c, t, "NEXT", tm.Next)
			schedCellInfo(c, t, "LEFT", tm.Left)
			schedCellInfo(c, t, "LAST", tm.Last)
			schedCellInfo(c, t, "PASSED", tm.Passed)
			schedCellInfo(c, t, "UNIT", tm.Unit)
			if tm.Activates != "" {
				schedCellInfo(c, t, "ACTIVATES", tm.Activates)
			}
		})
		if tm.Activates != "" {
			ui.Text(c, tr("对应的 service")+": "+tm.Activates).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Tooltip(tm.Activates)
		}
		panelsActions(c, func() {
			// 启动 is the sub view's main action on a timer; stopping or
			// disabling it takes it out of service, so those two carry the
			// danger edge.
			ctButton(c, t, "sys:sched:timer:start", tr("启动"), ctButtonPrimary,
				tr("启动这个 timer"), func() {
					a.scheduleAskTimer(tb, "start", tm.Unit, tr("启动"))
				})
			systemDangerButton(c, t, "sys:sched:timer:stop", tr("停止"), tr("停止这个 timer"), func() {
				a.scheduleAskTimer(tb, "stop", tm.Unit, tr("停止"))
			})
			ctButton(c, t, "sys:sched:timer:enable", tr("启用"), ctButtonPlain, tr("启用这个 timer"), func() {
				a.scheduleAskTimer(tb, "enable", tm.Unit, tr("启用"))
			})
			systemDangerButton(c, t, "sys:sched:timer:disable", tr("禁用"), tr("禁用这个 timer"), func() {
				a.scheduleAskTimer(tb, "disable", tm.Unit, tr("禁用"))
			})
			if tm.Activates != "" {
				acts := tm.Activates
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
			// The command and 确认 live on the pane's confirmation strip.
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

// schedCellInfo is one labelled value of an open timer's panel: the name of a
// `systemctl list-timers` column and its value.
func schedCellInfo(c *ui.Context, t *ui.Theme, label, val string) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, val).Font(mono).FontSize(fontMicro).TextColor(t.Text).SingleLine().Tooltip(val)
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
