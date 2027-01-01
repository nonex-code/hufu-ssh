package gui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
)

// schedCrontabSample is a real `crontab -l` answer with the things a
// replacement must not lose: comments, NAME=value settings and an @reboot line.
const schedCrontabSample = `# m h  dom mon dow   command
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/sbin:/bin:/usr/sbin:/usr/bin
MAILTO=deploy
0 3 * * * /usr/local/bin/backup.sh --dest /srv/backup
*/5 * * * * /usr/bin/curl -fsS http://127.0.0.1/health
@reboot /usr/local/bin/warmup
`

// schedTimersSample is real `systemctl list-timers --all --no-pager` output:
// header, two rows (one all "n/a"), blank line and the footer.
const schedTimersSample = `NEXT                        LEFT       LAST                        PASSED     UNIT             ACTIVATES
Mon 2024-06-03 06:00:00 UTC 5h 12min   Mon 2024-06-03 00:00:00 UTC 42min ago  logrotate.timer  logrotate.service
n/a                         n/a        n/a                         n/a        fstrim.timer     fstrim.service

2 timers listed.
Pass --all to see loaded but inactive timers, too.
`

// schedHost is a fake server for the 定时任务 sub view. Its run answers the two
// reads; its write installs the decoded crontab, so a test follows the whole
// round trip (plan -> approved write -> read back) instead of a canned string.
type schedHost struct {
	installed string // what `crontab -l` answers once a crontab exists
	none      bool   // answer `crontab -l` the way a host with no crontab does
	readErr   error  // `crontab -l` fails with this error
	timers    string
	timersErr error
	writeErr  error
	approval  string
}

func (h *schedHost) run(cmd string) (string, error) {
	switch cmd {
	case cronjobs.ListCrontabCommand:
		switch {
		case h.readErr != nil:
			return "", h.readErr
		case h.none:
			return "", errors.New("exit 1: no crontab for deploy")
		default:
			return h.installed, nil
		}
	case cronjobs.ListTimersCommand:
		if h.timersErr != nil {
			return "", h.timersErr
		}
		return h.timers, nil
	}
	return "", fmt.Errorf("unexpected read: %q", cmd)
}

func (h *schedHost) write(command string) (string, string, error) {
	if h.writeErr != nil {
		return "", "", h.writeErr
	}
	if strings.HasPrefix(command, "systemctl ") {
		return h.approval, "ok\n", nil
	}
	b64 := strings.TrimSuffix(strings.TrimPrefix(command, "printf %s '"), "' | base64 -d | crontab -")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", "", errors.New("exit 1: bad payload")
	}
	h.installed = string(raw)
	h.none = false
	return h.approval, "", nil
}

// schedRec records what the sub view asked the seam to do.
type schedRec struct {
	runCmds  []string
	writes   []string
	approves []bool
	hosts    []string
}

func (r *schedRec) reads(cmd string) int {
	n := 0
	for _, c := range r.runCmds {
		if c == cmd {
			n++
		}
	}
	return n
}

// schedRig builds one session tab wired to the fake host. The read seam is
// containers' stub (tail must stay false and the cap at containerExecMaxBytes);
// the write seam records the approval flag, so plan-first and RequireApproval
// are both checked at the seam the daemon actually receives.
func schedRig(t *testing.T, h *schedHost) (*App, *terminalTab, *schedRec) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	rec := &schedRec{}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		rec.runCmds = append(rec.runCmds, cmd)
		if tail {
			t.Errorf("a read asked for tail: %q", cmd)
		}
		if maxBytes != containerExecMaxBytes {
			t.Errorf("read maxBytes = %d, want %d", maxBytes, containerExecMaxBytes)
		}
		return h.run(cmd)
	})
	tb.containerPane.hooks.write = func(_ context.Context, host, command string, requireApproval bool) (string, string, error) {
		rec.hosts = append(rec.hosts, host)
		rec.writes = append(rec.writes, command)
		rec.approves = append(rec.approves, requireApproval)
		return h.write(command)
	}
	a := containerTabApp(tb)
	return a, tb, rec
}

// schedStateOf is the sub view's state, allocated the way the pane allocates it.
func schedStateOf(tb *terminalTab) *scheduleState {
	return tb.systemPane.scheduleState()
}

// #1/#4: opening 系统 reads both halves once with read-only hooks (no write, no
// approval), parses them into rows and shows them.
func TestSystemScheduleReadsBothHalves(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)

	if len(rec.runCmds) != 2 {
		t.Fatalf("opening the pane read %d times, want 2 (crontab -l and list-timers): %v", len(rec.runCmds), rec.runCmds)
	}
	if rec.runCmds[0] != cronjobs.ListCrontabCommand || rec.runCmds[1] != cronjobs.ListTimersCommand {
		t.Fatalf("reads = %v", rec.runCmds)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("opening the pane wrote something: %v", rec.writes)
	}

	st := schedStateOf(tb)
	if !st.crontabLoaded || st.crontabErr != "" || st.crontabNone || st.crontabBusy {
		t.Fatalf("crontab state = loaded %v err %q none %v busy %v",
			st.crontabLoaded, st.crontabErr, st.crontabNone, st.crontabBusy)
	}
	if len(st.crontab.Entries) != 3 {
		t.Fatalf("crontab entries = %d, want 3: %+v", len(st.crontab.Entries), st.crontab.Entries)
	}
	if !st.timersLoaded || st.timersErr != "" || len(st.timers) != 2 || st.timersBusy {
		t.Fatalf("timers state = loaded %v err %q n %d busy %v",
			st.timersLoaded, st.timersErr, len(st.timers), st.timersBusy)
	}
	if tb.systemPane.busy {
		t.Fatal("the pane stayed busy after both reads answered")
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{
		tr("定时任务"), tr("防火墙"), tr("服务"),
		tr("用户 crontab"),
		fmt.Sprintf(tr("共 %d 行，%d 条定时任务"), 7, 3),
		"/usr/local/bin/backup.sh --dest /srv/backup",
		"/usr/bin/curl -fsS http://127.0.0.1/health",
		"@reboot",
		tr("systemd timers"),
		fmt.Sprintf(tr("%d 个 timer"), 2),
		// one list: source, plan / next trigger, command or unit, state
		tr("来源"), tr("计划 / 下次触发"), tr("命令或 unit"), tr("状态"),
		"crontab", "timer",
		tr("可写"),
		"0 3 * * *",
		"Mon 2024-06-03 06:00:00 UTC",
		"5h 12min",
		"logrotate.timer",
		"fstrim.timer",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the 定时任务 sub view is missing %q: %v", want, tt.Texts())
		}
	}
	// Every row is folded until it is clicked: no panel, no row button, and
	// the chevron of every row is ▸.
	if st.expanded != "" || st.timerSel != "" {
		t.Fatalf("expanded = %q timerSel = %q before any click", st.expanded, st.timerSel)
	}
	if _, ok := tt.Find(tr("启动")); ok {
		t.Fatalf("a timer action is on the page while every row is folded: %v", tt.Texts())
	}
	if _, ok := tt.Find(tr("删除")); ok {
		t.Fatalf("a 删除 button is on the table while every row is folded: %v", tt.Texts())
	}
	if got := schedCountText(tt, "▸"); got != 5 {
		t.Fatalf("folded rows show %d ▸, want 5 (3 crontab entries and 2 timers): %v", got, tt.Texts())
	}
	if got := schedCountText(tt, "▾"); got != 0 {
		t.Fatalf("no row is open yet, but %d ▾ are drawn: %v", got, tt.Texts())
	}

	// Clicking a timer row opens its panel under the list row: the timer's own
	// list-timers columns, the activated service and the verbs.
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click the logrotate.timer row: %v", err)
	}
	tt.Frame()
	if st.expanded != "timer:logrotate.timer" || st.timerSel != "logrotate.timer" {
		t.Fatalf("expanded = %q timerSel = %q", st.expanded, st.timerSel)
	}
	if got := schedCountText(tt, "▾"); got != 1 {
		t.Fatalf("the open row shows %d ▾, want 1: %v", got, tt.Texts())
	}
	for _, want := range []string{
		"NEXT", "LEFT", "LAST", "PASSED", "UNIT", "ACTIVATES",
		"42min ago",
		"Mon 2024-06-03 00:00:00 UTC",
		tr("对应的 service") + ": logrotate.service",
		tr("启动"), tr("停止"), tr("启用"), tr("禁用"),
		tr("立即触发") + " logrotate.service",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the open timer panel is missing %q: %v", want, tt.Texts())
		}
	}
}

// #3: adding an entry is plan-first. The plan shows the whole crontab and the
// exact script; nothing reaches the host until 确认, which goes through the
// write seam with requireApproval=true and replaces the file with base64
// content. After a successful write the sub view reads `crontab -l` back.
// Delete works the same way and keeps comments and NAME=value settings.
func TestSystemScheduleCrontabAddThenDelete(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	st.minute, st.hour, st.dom, st.month, st.dow = "30", "2", "15", "6", "1"
	st.command = "echo hi"
	a.scheduleAskAdd(tb)
	if st.formErr != "" {
		t.Fatalf("formErr = %q", st.formErr)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("building a plan already wrote: %v", rec.writes)
	}
	if st.pendingText == "" || st.pendingCmd == "" {
		t.Fatal("no pending write after 生成写入计划")
	}
	wantText := schedCrontabSample + "30 2 15 6 1 echo hi\n"
	if st.pendingText != wantText {
		t.Fatalf("pending text = %q, want %q", st.pendingText, wantText)
	}
	if st.pendingCmd != cronjobs.WriteCommand(wantText) {
		t.Fatalf("pending command = %q", st.pendingCmd)
	}

	// The plan shows the line count, the lines and the exact command.
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{
		tr("将写入的 crontab"),
		tr("新增条目"),
		fmt.Sprintf(tr("共 %d 行，%d 条定时任务"), 8, 4),
		"8. 30 2 15 6 1 echo hi",
		"4. MAILTO=deploy",
		tr("将执行：") + st.pendingCmd,
		tr("确认"),
		tr("取消"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("the write plan is missing %q: %v", want, tt.Texts())
		}
	}
	if len(rec.writes) != 0 {
		t.Fatalf("the plan wrote before 确认: %v", rec.writes)
	}

	// 确认 sends the whole file once, through the approved write seam.
	a.scheduleConfirmWrite(tb)
	if len(rec.writes) != 1 {
		t.Fatalf("确认 wrote %d times, want 1: %v", len(rec.writes), rec.writes)
	}
	if !rec.approves[0] || rec.hosts[0] != "prod" {
		t.Fatalf("write went out as approval=%v host=%q", rec.approves[0], rec.hosts[0])
	}
	if rec.writes[0] != cronjobs.WriteCommand(wantText) {
		t.Fatalf("write command = %q, want %q", rec.writes[0], cronjobs.WriteCommand(wantText))
	}
	// The crontab's own text never appears in the script that runs on the host.
	for _, leak := range []string{"echo hi", "backup.sh", "MAILTO"} {
		if strings.Contains(rec.writes[0], leak) {
			t.Fatalf("the write script carries %q verbatim: %q", leak, rec.writes[0])
		}
	}
	if h.installed != wantText {
		t.Fatalf("host crontab = %q, want %q", h.installed, wantText)
	}
	// The read-back happened and the page now shows the new entry.
	if got := rec.reads(cronjobs.ListCrontabCommand); got != 2 {
		t.Fatalf("crontab -l reads = %d, want 2 (initial read + read-back)", got)
	}
	if len(st.crontab.Entries) != 4 || st.pendingText != "" || st.pendingCmd != "" {
		t.Fatalf("after the write: entries = %d pending = %q cmd = %q",
			len(st.crontab.Entries), st.pendingText, st.pendingCmd)
	}
	if st.writeErr != "" || st.writeApproval != "approved" {
		t.Fatalf("write result: err %q approval %q", st.writeErr, st.writeApproval)
	}
	tt.Frame()
	for _, want := range []string{"echo hi", tr("写入结果"), tr("审批") + ": approved"} {
		if !tt.HasText(want) {
			t.Fatalf("after the write the page is missing %q: %v", want, tt.Texts())
		}
	}

	// Delete = plan, then the same approved whole-file replace.
	a.scheduleAskDelete(tb, 0)
	if len(rec.writes) != 1 {
		t.Fatalf("deleting built a plan but wrote: %v", rec.writes)
	}
	if st.pendingFrom != fmt.Sprintf(tr("删除第 %d 条"), 1) {
		t.Fatalf("pendingFrom = %q", st.pendingFrom)
	}
	tt.Frame()
	if !tt.HasText("5. */5 * * * * /usr/bin/curl -fsS http://127.0.0.1/health") {
		t.Fatalf("the delete plan does not show the remaining lines: %v", tt.Texts())
	}
	a.scheduleConfirmWrite(tb)
	afterDelete := strings.Replace(wantText, "0 3 * * * /usr/local/bin/backup.sh --dest /srv/backup\n", "", 1)
	if h.installed != afterDelete {
		t.Fatalf("after the delete the host crontab = %q, want %q", h.installed, afterDelete)
	}
	if len(rec.writes) != 2 || !rec.approves[1] {
		t.Fatalf("the delete write = %v approvals %v", rec.writes, rec.approves)
	}
	for _, keep := range []string{"SHELL=/bin/bash", "MAILTO=deploy", "# m h  dom mon dow   command", "30 2 15 6 1 echo hi"} {
		if !strings.Contains(h.installed, keep) {
			t.Fatalf("the delete lost %q: %q", keep, h.installed)
		}
	}
	if st.crontabNone || len(st.crontab.Entries) != 3 {
		t.Fatalf("after the delete: none %v entries %d", st.crontabNone, len(st.crontab.Entries))
	}

	// 取消 drops the plan and sends nothing.
	st.minute, st.hour, st.dom, st.month, st.dow, st.command = "0", "4", "*", "*", "*", "/bin/true"
	a.scheduleAskAdd(tb)
	if st.pendingText == "" {
		t.Fatal("no plan to cancel")
	}
	a.scheduleCancelWrite(tb)
	if st.pendingText != "" || st.pendingCmd != "" {
		t.Fatalf("after 取消: pending = %q cmd = %q", st.pendingText, st.pendingCmd)
	}
	if len(rec.writes) != 2 {
		t.Fatalf("取消 wrote: %v", rec.writes)
	}
}

// #2: every field is validated before anything is planned, and a write plan
// needs a crontab that was actually read (a failed read must not let the form
// replace the host's crontab with a one-line file).
func TestSystemScheduleCrontabValidation(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	valid := func() {
		st.minute, st.hour, st.dom, st.month, st.dow = "0", "4", "*", "*", "*"
		st.command = "/bin/true"
	}

	// Each time field is refused with its own name.
	cases := []struct {
		field cronjobs.Field
		value string
		set   func()
	}{
		{cronjobs.FieldMinute, "60", func() { st.minute = "60" }},
		{cronjobs.FieldMinute, "5-1", func() { st.minute = "5-1" }},
		{cronjobs.FieldMinute, "*/0", func() { st.minute = "*/0" }},
		{cronjobs.FieldMinute, "abc", func() { st.minute = "abc" }},
		{cronjobs.FieldHour, "24", func() { st.hour = "24" }},
		{cronjobs.FieldDom, "0", func() { st.dom = "0" }},
		{cronjobs.FieldMonth, "13", func() { st.month = "13" }},
		{cronjobs.FieldDow, "8", func() { st.dow = "8" }},
	}
	for _, tc := range cases {
		valid()
		tc.set()
		a.scheduleAskAdd(tb)
		if st.formErr == "" {
			t.Errorf("%s = %s: no error", tc.field, tc.value)
			continue
		}
		label := map[cronjobs.Field]string{
			cronjobs.FieldMinute: tr("分"), cronjobs.FieldHour: tr("时"),
			cronjobs.FieldDom: tr("日"), cronjobs.FieldMonth: tr("月"),
			cronjobs.FieldDow: tr("周"),
		}[tc.field]
		prefix := fmt.Sprintf(tr("%s：%s"), label, "")
		if !strings.HasPrefix(st.formErr, prefix) {
			t.Errorf("%s = %s: error = %q, want it to name %q", tc.field, tc.value, st.formErr, label)
		}
		if st.pendingText != "" {
			t.Errorf("%s = %s: built a plan anyway", tc.field, tc.value)
		}
	}

	// The command cannot be empty and cannot hold a line break.
	valid()
	st.command = "  "
	a.scheduleAskAdd(tb)
	if want := fmt.Sprintf(tr("%s：%s"), tr("命令"), tr("不能为空")); st.formErr != want {
		t.Errorf("empty command error = %q, want %q", st.formErr, want)
	}
	valid()
	st.command = "echo hi\necho pwn"
	a.scheduleAskAdd(tb)
	if want := fmt.Sprintf(tr("%s：%s"), tr("命令"), tr("不能含换行")); st.formErr != want {
		t.Errorf("newline command error = %q, want %q", st.formErr, want)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("a refused form wrote: %v", rec.writes)
	}
	if st.pendingText != "" {
		t.Fatalf("a refused form built a plan: %q", st.pendingText)
	}

	// The error is shown in the page.
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText(st.formErr) {
		t.Fatalf("the form error %q is not on the page: %v", st.formErr, tt.Texts())
	}

	// A valid form builds the plan.
	valid()
	a.scheduleAskAdd(tb)
	if st.formErr != "" || st.pendingText == "" {
		t.Fatalf("valid form: err %q pending %q", st.formErr, st.pendingText)
	}

	// When the crontab could not be read, the form refuses to plan a write:
	// replacing the host's crontab with an empty-plus-one-line file would lose
	// everything that is in it.
	bad := &schedHost{readErr: errors.New("exit 1: crontab: permission denied"), timers: schedTimersSample}
	a2, tb2, rec2 := schedRig(t, bad)
	a2.showSystem(tb2)
	st2 := schedStateOf(tb2)
	if st2.crontabErr == "" {
		t.Fatal("the fake host's read failure was not reported")
	}
	st2.minute, st2.hour, st2.dom, st2.month, st2.dow, st2.command = "0", "4", "*", "*", "*", "/bin/true"
	a2.scheduleAskAdd(tb2)
	if st2.formErr != tr("先读取当前 crontab 再修改") {
		t.Fatalf("unread crontab error = %q", st2.formErr)
	}
	if st2.pendingText != "" || len(rec2.writes) != 0 {
		t.Fatalf("an unread crontab was planned: pending %q writes %v", st2.pendingText, rec2.writes)
	}
}

// #1: a failed write shows the exit status and the host's own words, keeps the
// plan so it can be retried or cancelled, and does not pretend the crontab
// changed.
func TestSystemScheduleWriteFailureShowsHostWords(t *testing.T) {
	h := &schedHost{
		installed: schedCrontabSample,
		timers:    schedTimersSample,
		writeErr:  errors.New("exit 1: crontab: permission denied"),
	}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)
	st.minute, st.hour, st.dom, st.month, st.dow, st.command = "0", "4", "*", "*", "*", "/bin/true"
	a.scheduleAskAdd(tb)
	a.scheduleConfirmWrite(tb)

	if len(rec.writes) != 1 || !rec.approves[0] {
		t.Fatalf("the failed write = %v approvals %v", rec.writes, rec.approves)
	}
	if st.writeErr == "" {
		t.Fatal("a rejected write reported no error")
	}
	for _, want := range []string{"1", "permission denied"} {
		if !strings.Contains(st.writeErr, want) {
			t.Fatalf("write error %q lost %q", st.writeErr, want)
		}
	}
	if st.writeApproval != "" {
		t.Fatalf("approval = %q, want none for a rejected write", st.writeApproval)
	}
	if st.pendingText == "" || st.pendingCmd == "" {
		t.Fatal("a failed write dropped the plan, so it cannot be retried")
	}
	if h.installed != schedCrontabSample {
		t.Fatal("a failed write changed the host's crontab")
	}
	if got := rec.reads(cronjobs.ListCrontabCommand); got != 1 {
		t.Fatalf("a failed write re-read the crontab %d times, want 1 (only the initial read)", got)
	}
	if tb.systemPane.busy || st.writeBusy {
		t.Fatalf("busy stayed on: pane %v write %v", tb.systemPane.busy, st.writeBusy)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{tr("写入结果"), "permission denied", tr("将执行：") + st.pendingCmd} {
		if !tt.HasText(want) {
			t.Fatalf("the failed-write view is missing %q: %v", want, tt.Texts())
		}
	}
}

// #1/#5: "no crontab" is an empty crontab, not an error, and other failures
// keep the exit status and words on the page; in both cases the timers half
// still works, and vice versa.
func TestSystemScheduleReadFailuresStayInTheirSection(t *testing.T) {
	t.Run("no-crontab-is-empty", func(t *testing.T) {
		h := &schedHost{none: true, timers: schedTimersSample}
		a, tb, _ := schedRig(t, h)
		a.showSystem(tb)
		st := schedStateOf(tb)
		if st.crontabErr != "" {
			t.Fatalf("no crontab was reported as an error: %q", st.crontabErr)
		}
		if !st.crontabLoaded || !st.crontabNone || len(st.crontab.Entries) != 0 {
			t.Fatalf("state = loaded %v none %v entries %d",
				st.crontabLoaded, st.crontabNone, len(st.crontab.Entries))
		}
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		for _, want := range []string{
			tr("这台主机还没有 crontab（crontab -l 报 no crontab），这不是错误：下面是空的，可以直接新增第一条。"),
			tr("没有定时任务条目"),
			"logrotate.timer",
		} {
			if !tt.HasText(want) {
				t.Fatalf("the empty-crontab view is missing %q: %v", want, tt.Texts())
			}
		}
		// The empty crontab can take its first entry: the plan is just that line.
		st.minute, st.hour, st.dom, st.month, st.dow, st.command = "0", "4", "*", "*", "*", "/bin/true"
		a.scheduleAskAdd(tb)
		if st.pendingText != "0 4 * * * /bin/true\n" {
			t.Fatalf("first entry plan = %q", st.pendingText)
		}
	})

	t.Run("crontab-error-keeps-timers", func(t *testing.T) {
		h := &schedHost{
			readErr: errors.New("exit 1: crontab: permission denied"),
			timers:  schedTimersSample,
		}
		a, tb, _ := schedRig(t, h)
		a.showSystem(tb)
		st := schedStateOf(tb)
		for _, want := range []string{"1", "permission denied"} {
			if !strings.Contains(st.crontabErr, want) {
				t.Fatalf("crontab error %q lost %q", st.crontabErr, want)
			}
		}
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if !tt.HasText(st.crontabErr) {
			t.Fatalf("the crontab error is not on the page: %v", tt.Texts())
		}
		if st.timersErr != "" || len(st.timers) != 2 || !tt.HasText("logrotate.timer") {
			t.Fatalf("timers broken by a crontab failure: err %q n %d", st.timersErr, len(st.timers))
		}
	})
}

// #5: a host without systemd says so in the timers card and leaves the
// crontab half fully usable.
func TestSystemScheduleNoSystemdLeavesCrontabUsable(t *testing.T) {
	h := &schedHost{
		installed: schedCrontabSample,
		timersErr: errors.New("exit 127: systemctl: command not found"),
	}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)
	for _, want := range []string{"127", "command not found"} {
		if !strings.Contains(st.timersErr, want) {
			t.Fatalf("timers error %q lost %q", st.timersErr, want)
		}
	}
	if st.crontabErr != "" || len(st.crontab.Entries) != 3 {
		t.Fatalf("crontab broken by a timers failure: err %q entries %d", st.crontabErr, len(st.crontab.Entries))
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{
		st.timersErr,
		tr("这台主机可能没有 systemd，或 list-timers 不可用；crontab 条目仍可管理。"),
		"/usr/local/bin/backup.sh --dest /srv/backup",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the view is missing %q: %v", want, tt.Texts())
		}
	}
	// No timer is listed, so there is nothing to pick or act on.
	if _, ok := tt.Find(tr("启动")); ok {
		t.Fatalf("a timer action is offered without a timer: %v", tt.Texts())
	}
	st.minute, st.hour, st.dom, st.month, st.dow, st.command = "0", "4", "*", "*", "*", "/bin/true"
	a.scheduleAskAdd(tb)
	if st.pendingText == "" || st.formErr != "" {
		t.Fatalf("crontab editing is unusable without systemd: err %q pending %q", st.formErr, st.pendingText)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("asking for a plan wrote: %v", rec.writes)
	}
}

// #4: timer actions are plan-first; 确认 goes through the write seam with
// requireApproval=true and then re-reads the timer list. The activated service
// can be started right away, and an invalid unit name (including one the host
// itself reported in ACTIVATES) is refused before any command exists.
func TestSystemScheduleTimerActions(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// Clicking the timer's row expands it; its verbs appear in the panel
	// under that row.
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click logrotate.timer: %v", err)
	}
	tt.Frame()
	if st.expanded != "timer:logrotate.timer" || st.timerSel != "logrotate.timer" {
		t.Fatalf("expanded = %q timerSel = %q", st.expanded, st.timerSel)
	}
	for _, want := range []string{
		tr("对应的 service") + ": logrotate.service",
		tr("启动"), tr("停止"), tr("启用"), tr("禁用"),
		tr("立即触发") + " logrotate.service",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the timer panel is missing %q: %v", want, tt.Texts())
		}
	}

	// 启动: the plan shows the exact command; nothing is sent yet.
	if err := tt.Click(tr("启动")); err != nil {
		t.Fatalf("click %s: %v", tr("启动"), err)
	}
	tt.Frame()
	if len(rec.writes) != 0 {
		t.Fatalf("arming a timer action wrote: %v", rec.writes)
	}
	if st.timerCmd != "systemctl start 'logrotate.timer'" {
		t.Fatalf("timer command = %q", st.timerCmd)
	}
	for _, want := range []string{tr("将执行：") + st.timerCmd, tr("确认"), tr("取消")} {
		if !tt.HasText(want) {
			t.Fatalf("the timer plan is missing %q: %v", want, tt.Texts())
		}
	}

	// 确认 sends it with requireApproval and reloads the timer list.
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click %s: %v", tr("确认"), err)
	}
	tt.Frame()
	if len(rec.writes) != 1 {
		t.Fatalf("确认 wrote %d times, want 1: %v", len(rec.writes), rec.writes)
	}
	if rec.writes[0] != "systemctl start 'logrotate.timer'" || !rec.approves[0] || rec.hosts[0] != "prod" {
		t.Fatalf("timer action = %q approval %v host %q", rec.writes[0], rec.approves[0], rec.hosts[0])
	}
	if st.timerCmd != "" || st.timerErr != "" || st.timerApproval != "approved" || st.timerOut != "ok" {
		t.Fatalf("after the action: cmd %q err %q approval %q out %q",
			st.timerCmd, st.timerErr, st.timerApproval, st.timerOut)
	}
	if got := rec.reads(cronjobs.ListTimersCommand); got != 2 {
		t.Fatalf("list-timers reads = %d, want 2 (initial read + after the action)", got)
	}
	for _, want := range []string{tr("执行结果"), "approved", "ok"} {
		if !tt.HasText(want) {
			t.Fatalf("the timer result is missing %q: %v", want, tt.Texts())
		}
	}

	// 立即触发 starts the service the timer activates, not the timer.
	if err := tt.Click(tr("立即触发") + " logrotate.service"); err != nil {
		t.Fatalf("click 立即触发: %v", err)
	}
	tt.Frame()
	if st.timerCmd != "systemctl start 'logrotate.service'" {
		t.Fatalf("trigger command = %q", st.timerCmd)
	}
	if len(rec.writes) != 1 {
		t.Fatalf("arming the trigger wrote: %v", rec.writes)
	}
	a.scheduleConfirmTimer(tb)
	if len(rec.writes) != 2 || rec.writes[1] != "systemctl start 'logrotate.service'" || !rec.approves[1] {
		t.Fatalf("trigger write = %v approvals %v", rec.writes, rec.approves)
	}

	// 取消 drops a pending action.
	a.scheduleAskTimer(tb, "stop", "logrotate.timer", tr("停止"))
	a.scheduleCancelTimer(tb)
	if st.timerCmd != "" || len(rec.writes) != 2 {
		t.Fatalf("after 取消: cmd %q writes %v", st.timerCmd, rec.writes)
	}

	// A unit name that is not a unit name is refused before a command exists.
	// ACTIVATES comes from the host's own output, so it is validated too.
	h.timers = "Mon 2024-06-03 06:00:00 UTC 5h 12min Mon 2024-06-03 00:00:00 UTC 42min ago evil.timer evil;id\n"
	a.scheduleLoadTimers(tb)
	var evilActivates string
	for _, tm := range st.timers {
		if tm.Unit == "evil.timer" {
			evilActivates = tm.Activates
		}
	}
	if evilActivates == "" {
		t.Fatalf("the injection fixture did not parse: %+v", st.timers)
	}
	tt.Frame()
	if err := tt.Click("evil.timer"); err != nil {
		t.Fatalf("click evil.timer: %v", err)
	}
	tt.Frame()
	if err := tt.Click(tr("立即触发") + " " + evilActivates); err != nil {
		t.Fatalf("click the trigger of the evil timer: %v", err)
	}
	tt.Frame()
	if st.timerCmd != "" {
		t.Fatalf("an invalid unit built the command %q", st.timerCmd)
	}
	if !strings.Contains(st.timerErr, tr("unit 名不合法：")) {
		t.Fatalf("invalid unit error = %q", st.timerErr)
	}
	if len(rec.writes) != 2 {
		t.Fatalf("an invalid unit wrote: %v", rec.writes)
	}
	if !tt.HasText(tr("unit 名不合法：")) {
		t.Fatalf("the invalid-unit error is not on the page: %v", tt.Texts())
	}
}

// schedCountText counts the labels of the last frame that show exactly s: the
// fold markers are counted this way to check which rows are open.
func schedCountText(tt *ui.Tester, s string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == s {
			n++
		}
	}
	return n
}

// schedBox is the box of the element showing label.
func schedBox(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is not on screen: %v", label, tt.Texts())
	}
	return r
}

// The one 定时任务 list carries a crontab entry and a timer as rows of the
// same table, and clicking a row opens its panel between the row and the next
// one: 删除 (danger) for a crontab entry, armed plan-first; the verbs for a
// timer. One row at a time, a second click folds it, switching rows moves the
// panel, and after a write the row list comes back folded.
func TestSystemScheduleUnifiedListRowExpand(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	const firstCmd = "/usr/local/bin/backup.sh --dest /srv/backup"
	const nextCmd = "/usr/bin/curl -fsS http://127.0.0.1/health"
	row := schedBox(t, tt, firstCmd)
	next := schedBox(t, tt, nextCmd)

	// Opening a crontab entry's panel draws 删除 right under that row and
	// above the next one, pushing the next row down.
	if err := tt.Click(firstCmd); err != nil {
		t.Fatalf("click the first crontab row: %v", err)
	}
	tt.Frame()
	if st.expanded != "cron:0" || st.timerSel != "" {
		t.Fatalf("expanded = %q timerSel = %q", st.expanded, st.timerSel)
	}
	del := schedBox(t, tt, tr("删除"))
	if del.Y < row.Y+row.H-0.5 {
		t.Errorf("删除 at y=%.0f is above the row's bottom at y=%.0f", del.Y, row.Y+row.H)
	}
	nextAfter := schedBox(t, tt, nextCmd)
	if nextAfter.Y <= next.Y {
		t.Fatalf("the next row did not move down under the panel: before %.0f, after %.0f", next.Y, nextAfter.Y)
	}
	if del.Y+del.H > nextAfter.Y {
		t.Errorf("删除 at y=%.0f..%.0f runs past the next row at y=%.0f", del.Y, del.Y+del.H, nextAfter.Y)
	}
	if got := schedCountText(tt, "▾"); got != 1 {
		t.Fatalf("the open row shows %d ▾, want 1: %v", got, tt.Texts())
	}

	// 删除 arms the whole-file write plan (shown with the form, nothing sent).
	if err := tt.Click(tr("删除")); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if st.pendingFrom != fmt.Sprintf(tr("删除第 %d 条"), 1) || st.pendingCmd == "" {
		t.Fatalf("armed plan: from %q cmd %q", st.pendingFrom, st.pendingCmd)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("arming the delete wrote: %v", rec.writes)
	}
	if !tt.HasText(tr("将写入的 crontab")) || !tt.HasText(tr("将执行：")+st.pendingCmd) {
		t.Fatalf("the plan and its confirmation strip are not on the page: %v", tt.Texts())
	}

	// 确认 writes the file once with requireApproval and reads it back; the
	// crontab row list is folded again (an index means a different line now).
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(rec.writes) != 1 || !rec.approves[0] || rec.hosts[0] != "prod" {
		t.Fatalf("the delete write = %v approvals %v hosts %v", rec.writes, rec.approves, rec.hosts)
	}
	if st.writeErr != "" {
		t.Fatalf("writeErr = %q", st.writeErr)
	}
	if len(st.crontab.Entries) != 2 {
		t.Fatalf("entries after the delete = %d, want 2: %+v", len(st.crontab.Entries), st.crontab.Entries)
	}
	if st.expanded != "" || st.timerSel != "" {
		t.Fatalf("a crontab row stayed open after the reload: expanded %q timerSel %q", st.expanded, st.timerSel)
	}
	tt.Frame()
	if _, ok := tt.Find(tr("删除")); ok {
		t.Fatalf("the crontab panel outlived its row: %v", tt.Texts())
	}

	// A timer row opens its own panel and closes the crontab one.
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click the logrotate.timer row: %v", err)
	}
	tt.Frame()
	if st.expanded != "timer:logrotate.timer" || st.timerSel != "logrotate.timer" {
		t.Fatalf("expanded = %q timerSel = %q", st.expanded, st.timerSel)
	}
	if _, ok := tt.Find(tr("启动")); !ok {
		t.Fatalf("the timer panel is missing its verbs: %v", tt.Texts())
	}
	// One row at a time: clicking the other timer switches the panel.
	if err := tt.Click("fstrim.timer"); err != nil {
		t.Fatalf("click the fstrim.timer row: %v", err)
	}
	tt.Frame()
	if st.expanded != "timer:fstrim.timer" || st.timerSel != "fstrim.timer" {
		t.Fatalf("expanded = %q timerSel = %q", st.expanded, st.timerSel)
	}
	if got := schedCountText(tt, "▾"); got != 1 {
		t.Fatalf("switching rows left %d ▾ open, want 1: %v", got, tt.Texts())
	}
	// A second click on the open row folds it again.
	if err := tt.Click("fstrim.timer"); err != nil {
		t.Fatalf("click the open fstrim.timer row again: %v", err)
	}
	tt.Frame()
	if st.expanded != "" || st.timerSel != "" {
		t.Fatalf("after folding: expanded %q timerSel %q", st.expanded, st.timerSel)
	}
	if _, ok := tt.Find(tr("启动")); ok {
		t.Fatalf("the timer panel stayed on the page after folding: %v", tt.Texts())
	}
	if got := schedCountText(tt, "▾"); got != 0 {
		t.Fatalf("%d ▾ are still drawn after folding: %v", got, tt.Texts())
	}
}

// A pending systemctl action belongs to the open row: folding it (or moving to
// another row) drops the armed command and its confirmation strip, so 确认 can
// never send an action for a panel that is closed. 停止 keeps the danger edge
// and still goes through the plan-first path.
func TestSystemScheduleTimerPanelDropsArmedActionOnFold(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click the logrotate.timer row: %v", err)
	}
	tt.Frame()
	if err := tt.Click(tr("停止")); err != nil {
		t.Fatalf("click 停止 in the open timer panel: %v", err)
	}
	tt.Frame()
	if st.timerCmd != "systemctl stop 'logrotate.timer'" {
		t.Fatalf("停止 armed %q", st.timerCmd)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("arming 停止 wrote: %v", rec.writes)
	}
	if !tt.HasText(tr("将执行：") + st.timerCmd) {
		t.Fatalf("the confirmation strip is missing the armed command: %v", tt.Texts())
	}

	// Folding the row drops the armed action and the strip.
	if err := tt.Click("logrotate.timer"); err != nil {
		t.Fatalf("click the open logrotate.timer row: %v", err)
	}
	tt.Frame()
	if st.expanded != "" || st.timerCmd != "" || st.timerUnit != "" || st.timerAction != "" {
		t.Fatalf("folding left state behind: expanded %q cmd %q unit %q action %q",
			st.expanded, st.timerCmd, st.timerUnit, st.timerAction)
	}
	if tt.HasText(tr("将执行：")) {
		t.Fatalf("the confirmation strip outlived its row: %v", tt.Texts())
	}
	if len(rec.writes) != 0 {
		t.Fatalf("folding the row wrote: %v", rec.writes)
	}
}

// 刷新 (and switching back to the sub view) folds the open row.
func TestSystemScheduleRefreshFoldsTheOpenRow(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, _ := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)

	st.expanded = "timer:logrotate.timer"
	st.timerSel = "logrotate.timer"
	a.refreshSystemSchedule(tb)
	if st.expanded != "" || st.timerSel != "" {
		t.Fatalf("after 刷新: expanded %q timerSel %q", st.expanded, st.timerSel)
	}
	// A crontab row that was open folds too, and a fresh read leaves the list
	// folded: opening the pane is a new picture of the host.
	st.expanded = "cron:1"
	a.refreshSystemSchedule(tb)
	if st.expanded != "" {
		t.Fatalf("after 刷新: expanded %q", st.expanded)
	}
}

// A crontab row that came from an earlier read stays listed after a failed
// re-read, marked 只读, and its panel explains instead of offering 删除: the
// whole-file replace could lose entries the page never saw.
func TestSystemScheduleReadOnlyCrontabRow(t *testing.T) {
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample}
	a, tb, rec := schedRig(t, h)
	a.showSystem(tb)
	st := schedStateOf(tb)
	if len(st.crontab.Entries) != 3 {
		t.Fatalf("entries = %d", len(st.crontab.Entries))
	}

	h.readErr = errors.New("exit 1: crontab: permission denied")
	a.scheduleLoadCrontab(tb)
	if st.crontabErr == "" {
		t.Fatal("the failed re-read was not reported")
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText(tr("只读")) {
		t.Fatalf("the stale crontab rows are not marked read-only: %v", tt.Texts())
	}
	if err := tt.Click("/usr/local/bin/backup.sh --dest /srv/backup"); err != nil {
		t.Fatalf("click the stale crontab row: %v", err)
	}
	tt.Frame()
	if st.expanded != "cron:0" {
		t.Fatalf("expanded = %q", st.expanded)
	}
	if _, ok := tt.Find(tr("删除")); ok {
		t.Fatalf("an unwritable crontab offers 删除: %v", tt.Texts())
	}
	if !tt.HasText(tr("先读取当前 crontab 再修改")) {
		t.Fatalf("the panel does not say why nothing can be deleted: %v", tt.Texts())
	}
	if len(rec.writes) != 0 {
		t.Fatalf("a read-only row wrote: %v", rec.writes)
	}
}

// #1: the English sub view shows no Chinese of its own — every label, button,
// hint and error message is translated.
func TestSystemScheduleEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	h := &schedHost{installed: schedCrontabSample, timers: schedTimersSample, approval: "approved"}
	a, tb, _ := schedRig(t, h)
	setLanguage("en")
	a.showSystem(tb)
	st := schedStateOf(tb)

	// Exercise every branch of the sub view at once: the form error, a pending
	// write with a result, a selected timer with a pending action and a result.
	st.minute, st.hour, st.dom, st.month, st.dow = "0", "4", "*", "*", "*"
	st.command = "/bin/true"
	a.scheduleAskAdd(tb)
	st.formErr = scheduleFieldError(&cronjobs.FieldError{
		Field: cronjobs.FieldMinute, Value: "99", Reason: cronjobs.ReasonRange, Min: 0, Max: 59,
	})
	a.scheduleSelectTimer(tb, "logrotate.timer")
	a.scheduleAskTimer(tb, "start", "logrotate.timer", tr("启动"))
	st.timerErr = tr("unit 名不合法：") + "invalid unit name"
	st.timerOut = "ok"
	st.timerApproval = "approved"
	st.writeOut = "ok"
	st.writeApproval = "approved"

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English 定时任务 sub view leaked Chinese: %q", text)
		}
	}
	for _, want := range []string{
		"Scheduled tasks", "User crontab", "Add entry", "Build write plan",
		"Crontab to write", "Will run:", "Write result",
		"systemd timers", "Schedule / next run", "Command or unit", "Status", "writable",
		"Activated service", "Start", "Stop", "Enable", "Disable",
		"Run now logrotate.service", "Confirm", "Cancel", "Result", "Approval",
		`Min: "99" is outside 0–59`,
	} {
		if !tt.HasText(want) {
			t.Fatalf("the English 定时任务 sub view is missing %q: %v", want, tt.Texts())
		}
	}

	// The failure branches are English too.
	st.crontabErr = tr("crontab -l 失败：") + "exit 1: crontab: permission denied"
	st.timersErr = tr("systemctl list-timers 失败：") + "exit 127: command not found"
	st.formErr = scheduleFieldError(&cronjobs.FieldError{
		Field: cronjobs.FieldCommand, Reason: cronjobs.ReasonNewline,
	})
	st.timerSel = ""
	st.expanded = ""
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("an English failure message leaked Chinese: %q", text)
		}
	}
	if !tt.HasText("crontab -l failed: exit 1: crontab: permission denied") {
		t.Fatalf("the translated read error is missing: %v", tt.Texts())
	}
}

// Every tr("…") literal in system_schedule.go has an English entry, so a new
// string cannot ship without one. Keys the rest of the window already
// translates must be found too, wherever they live.
func TestSystemScheduleLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	src, err := os.ReadFile("system_schedule.go")
	if err != nil {
		t.Fatalf("read system_schedule.go: %v", err)
	}
	keys := re.FindAllStringSubmatch(string(src), -1)
	if len(keys) == 0 {
		t.Fatal("no tr() literal found in system_schedule.go; the scan is broken")
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("missing English text for tr(%q)", m[1])
		}
	}
}
