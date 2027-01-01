package gui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// Real shaped fixtures: a `systemctl list-units --type=service --all --plain
// --no-legend` answer, a `systemctl show -p ...` answer and two journal lines.
const (
	guiServiceListFixture = "ssh.service                loaded active running OpenBSD Secure Shell server\n" +
		"nginx.service              loaded failed failed  A high performance web server and a reverse proxy server\n" +
		"cron.service               loaded inactive dead   Regular background program processing daemon\n"
	guiServiceShowFixture = "Id=nginx.service\n" +
		"Description=A high performance web server and a reverse proxy server\n" +
		"LoadState=loaded\n" +
		"ActiveState=failed\n" +
		"SubState=failed\n" +
		"UnitFileState=enabled\n" +
		"MainPID=0\n" +
		"ExecMainStatus=1\n" +
		"FragmentPath=/lib/systemd/system/nginx.service\n" +
		"Triggers=\n" +
		"TriggeredBy=\n"
	guiServiceJournalFixture = "May 02 09:00:00 prod nginx[1234]: starting\n" +
		"May 02 09:00:01 prod nginx[1234]: bind() to 0.0.0.0:80 failed\n"
)

// svcApp builds a tab with the read seam stubbed and opens 系统 on the 服务
// sub view, the way a click on the 服务 segment does. It returns the tab, the
// app and a pointer to every read command the pane sent.
//
// The sub view is picked before showSystem so this file never reads the 系统
// pane's other sub views: showSystem refreshes whichever tab is current, and
// 定时任务 reads crontab / systemd timers there (another file's tests own
// those). Asserting on the commands the pane sent must stay the 服务 view's
// own three reads.
func svcApp(t *testing.T, run func(cmd string, tail bool, maxBytes int64) (string, error)) (*terminalTab, *App, *[]string) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	cmds := &[]string{}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		*cmds = append(*cmds, cmd)
		return run(cmd, tail, maxBytes)
	})
	a := containerTabApp(tb)
	tb.systemPane = &systemPane{tab: systemTabServices}
	a.showSystem(tb)
	return tb, a, cmds
}

// svcFakeRun answers the three reads the 服务 sub view makes.
func svcFakeRun(t *testing.T) func(cmd string, tail bool, maxBytes int64) (string, error) {
	t.Helper()
	return func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case cmd == systemd.ListCommand:
			if tail {
				t.Fatalf("the unit list must not ask for Tail: %q", cmd)
			}
			return guiServiceListFixture, nil
		case strings.HasPrefix(cmd, "systemctl show "):
			if tail {
				t.Fatalf("systemctl show must not ask for Tail: %q", cmd)
			}
			return guiServiceShowFixture, nil
		case strings.HasPrefix(cmd, "journalctl "):
			if !tail {
				t.Fatalf("a journal read must ask for Tail (newest lines): %q", cmd)
			}
			return guiServiceJournalFixture, nil
		}
		t.Fatalf("unexpected read command: %q", cmd)
		return "", nil
	}
}

// svcNoWrite installs a write seam that fails the test if anything writes.
func svcNoWrite(t *testing.T, tb *terminalTab) {
	t.Helper()
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		t.Fatalf("nothing may be written here: %q (approval=%v)", command, requireApproval)
		return "", "", nil
	}
}

// The list is read with the documented command, failed units come first, the
// filter narrows the table and 刷新 reads again — all read-only.
func TestSystemServicesListAndFilter(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()

	if sp.busy {
		t.Fatal("busy stayed on after the list read")
	}
	if sp.err != "" {
		t.Fatalf("err = %q, want none", sp.err)
	}
	if len(*cmds) != 1 || (*cmds)[0] != systemd.ListCommand {
		t.Fatalf("commands = %v, want exactly the documented list command", *cmds)
	}
	if len(st.list) != 3 {
		t.Fatalf("list = %+v, want 3 rows", st.list)
	}
	if st.list[0].Unit != "nginx.service" || !st.list[0].Failed() {
		t.Fatalf("the failed unit is not first: %+v", st.list)
	}
	if st.notSystemd {
		t.Fatal("a systemd host must not be flagged as not-systemd")
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{
		"系统 · prod", "服务", "nginx.service", "ssh.service", "cron.service",
		"loaded", "failed", "active", "running", "inactive", "dead",
		"A high performance web server and a reverse proxy server",
		"Regular background program processing daemon",
		"点表格里的 unit 查看详情和最近日志",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the 服务 sub view: %v", want, tt.Texts())
		}
	}

	// The in-page filter matches the unit name and the description, and the
	// table follows it without another read.
	st.filter = "NGINX"
	tt.Frame()
	if !tt.HasText("nginx.service") || tt.HasText("ssh.service") {
		t.Fatalf("the filter did not narrow the table: %v", tt.Texts())
	}
	st.filter = "daemon"
	tt.Frame()
	if !tt.HasText("cron.service") || tt.HasText("nginx.service") {
		t.Fatalf("the filter did not match the description: %v", tt.Texts())
	}
	st.filter = "nope"
	tt.Frame()
	if !tt.HasText("没有匹配的服务") {
		t.Fatalf("the empty filter state is missing: %v", tt.Texts())
	}
	// 清空 clears the filter (the button shows only while a filter is set).
	if err := tt.Click("清空"); err != nil {
		t.Fatalf("click 清空: %v", err)
	}
	tt.Frame()
	if st.filter != "" {
		t.Fatalf("filter = %q after 清空, want empty", st.filter)
	}

	// 刷新 reads again.
	before := len(*cmds)
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click 刷新: %v", err)
	}
	tt.Frame()
	if len(*cmds) != before+1 || (*cmds)[len(*cmds)-1] != systemd.ListCommand {
		t.Fatalf("刷新 did not read the list again: %v", *cmds)
	}
	if tb.systemPane.busy {
		t.Fatal("busy stayed on after 刷新")
	}
}

// The 服务 sub view guards on its own in-flight flag, not on the pane header's
// shared 读取中… hint: a read of another sub view (定时任务, 防火墙) that is
// still in flight when the user switches to 服务 must not swallow this
// refresh. The header hint still follows this read.
func TestSystemServicesBusyFlagsAreItsOwn(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var cmds []string
	headerBusyDuringRead := false
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		cmds = append(cmds, cmd)
		if tb.systemPane != nil && tb.systemPane.busy {
			headerBusyDuringRead = true
		}
		if cmd != systemd.ListCommand {
			t.Fatalf("unexpected read: %q", cmd)
		}
		return guiServiceListFixture, nil
	})
	a := containerTabApp(tb)
	tb.systemPane = &systemPane{tab: systemTabServices}
	a.showSystem(tb)
	sp := tb.systemPane
	st := sp.serviceState()

	if !headerBusyDuringRead {
		t.Fatal("the pane header did not show 读取中… (sp.busy) while the list was read")
	}
	if sp.busy || st.busy {
		t.Fatalf("busy flags stayed on: header=%v own=%v", sp.busy, st.busy)
	}
	if len(cmds) != 1 {
		t.Fatalf("commands = %v, want one list read", cmds)
	}

	// Another sub view's read is in flight: the shared header flag is up.
	// 服务 must still read its list instead of returning early.
	sp.busy = true
	a.refreshSystemServices(tb)
	if len(cmds) != 2 {
		t.Fatalf("the 服务 refresh was swallowed while another sub view was reading: %v", cmds)
	}
	if len(st.list) != 3 {
		t.Fatalf("list = %+v, want the three rows read", st.list)
	}
	if sp.busy || st.busy {
		t.Fatalf("busy flags stayed on after the read: header=%v own=%v", sp.busy, st.busy)
	}

	// This sub view's own flag still refuses a concurrent read, but the
	// request is remembered instead of dropped (see the coalescing test).
	st.busy = true
	a.refreshSystemServices(tb)
	if len(cmds) != 2 {
		t.Fatalf("a second refresh ran while the first was in flight: %v", cmds)
	}
	if !st.refreshQueued {
		t.Fatal("the refresh asked for during a read in flight was dropped, not remembered")
	}
	st.busy = false
	st.refreshQueued = false
}

// A refresh asked for while the 服务 list read is still in flight — a write's
// read-back after 确认, or 刷新 pressed twice — is not lost: one more read runs
// when that answer lands, so the pane ends on the state after the write.
func TestSystemServicesRefreshDuringInFlightRunsOnceMore(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var a *App
	calls := 0
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		calls++
		if cmd != systemd.ListCommand {
			t.Fatalf("unexpected read: %q", cmd)
		}
		if calls == 1 {
			// The first read is still in flight when another refresh is asked
			// for: the in-flight window only the async path has in production.
			a.refreshSystemServices(tb)
		}
		return guiServiceListFixture, nil
	})
	a = containerTabApp(tb)
	tb.systemPane = &systemPane{tab: systemTabServices}
	a.showSystem(tb)
	st := tb.systemPane.serviceState()

	if calls != 2 {
		t.Fatalf("list reads = %d, want 2 (the read in flight plus the one asked for during it)", calls)
	}
	if st.busy || st.refreshQueued || tb.systemPane.busy {
		t.Fatalf("flags left on: busy=%v queued=%v header=%v", st.busy, st.refreshQueued, tb.systemPane.busy)
	}
	if len(st.list) != 3 {
		t.Fatalf("list = %+v, want the three rows", st.list)
	}
	// A queued refresh runs once, not in a loop: asking again after the queue
	// drained is a plain refresh.
	st.busy = true
	st.refreshQueued = false
	a.refreshSystemServices(tb)
	if calls != 2 || !st.refreshQueued {
		t.Fatalf("calls=%d queued=%v after asking during an in-flight read", calls, st.refreshQueued)
	}
	st.busy = false
	st.refreshQueued = false
}

// A row opens its panel without reading anything; 查看详情 and 日志 are what read
// `systemctl show` and the journal (both read-only), each showing its block
// inside the panel and closing it again on a second press.
func TestSystemServicesDetailAndJournal(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	listReads := len(*cmds)
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "nginx.service" {
		t.Fatalf("expanded = %q, want nginx.service", st.expanded)
	}
	if len(*cmds) != listReads {
		t.Fatalf("opening a row read the host: %v", (*cmds)[listReads:])
	}
	if st.sel != "" || tt.HasText("详情 · nginx.service") || tt.HasText("日志 · nginx.service") {
		t.Fatalf("a block opened before its button was pressed: sel=%q %v", st.sel, tt.Texts())
	}

	// 查看详情 reads both (show and journal) and shows the summary in place.
	svcPanelClick(t, tt, tr("查看详情"))
	if st.sel != "nginx.service" {
		t.Fatalf("sel = %q, want nginx.service", st.sel)
	}
	showCmd, _ := systemd.ShowCommand("nginx.service")
	journalCmd, _ := systemd.JournalCommand("nginx.service")
	wantShow := "systemctl show 'nginx.service' -p Id,Description,LoadState,ActiveState,SubState,UnitFileState,MainPID,ExecMainStatus,FragmentPath,Triggers,TriggeredBy --no-pager"
	if showCmd != wantShow {
		t.Fatalf("show command = %q, want %q", showCmd, wantShow)
	}
	wantJournal := "journalctl -u 'nginx.service' -n 200 --no-pager"
	if journalCmd != wantJournal {
		t.Fatalf("journal command = %q, want %q", journalCmd, wantJournal)
	}
	read := strings.Join((*cmds)[listReads:], "\n")
	if !strings.Contains(read, wantShow) || !strings.Contains(read, wantJournal) {
		t.Fatalf("the show / journal reads did not run:\n%s", read)
	}
	if len(*cmds) != listReads+2 {
		t.Fatalf("commands = %v, want the show plus the journal read", (*cmds)[listReads:])
	}
	if st.detail["ActiveState"] != "failed" || st.detail["UnitFileState"] != "enabled" ||
		st.detail["FragmentPath"] != "/lib/systemd/system/nginx.service" {
		t.Fatalf("detail = %+v", st.detail)
	}
	if !strings.Contains(st.journal, "bind() to 0.0.0.0:80 failed") {
		t.Fatalf("journal = %q", st.journal)
	}
	for _, want := range []string{
		"详情 · nginx.service", "ActiveState", "failed", "UnitFileState", "enabled",
		"FragmentPath", "/lib/systemd/system/nginx.service",
		// 启动 / 停止 / 重启 and 重载 / 启用 / 禁用 are all in the panel now, with
		// 查看详情 / 日志 and the --now switch: the page offers each of them once.
		"启动", "停止", "重启", "重载", "启用", "禁用", "同时立即生效（--now）",
		"查看详情", "日志",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the open row's panel: %v", want, tt.Texts())
		}
	}
	if tt.HasText("日志 · nginx.service") {
		t.Fatalf("the journal block opened before 日志 was pressed: %v", tt.Texts())
	}

	// 日志 shows the journal of the same read: no further command is sent.
	svcPanelClick(t, tt, tr("日志"))
	if got := len(*cmds); got != listReads+2 {
		t.Fatalf("日志 read the host again: %v", (*cmds)[listReads+2:])
	}
	wantLine := "May 02 09:00:01 prod nginx[1234]: bind() to 0.0.0.0:80 failed"
	for _, want := range []string{"日志 · nginx.service", wantLine} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the journal block: %v", want, tt.Texts())
		}
	}
	if tb.systemPane.err != "" {
		t.Fatalf("err = %q", tb.systemPane.err)
	}

	// 日志 again closes only the journal; the summary stays.
	svcPanelClick(t, tt, tr("日志"))
	if tt.HasText("日志 · nginx.service") || !tt.HasText("详情 · nginx.service") {
		t.Fatalf("the journal button closed the wrong block: %v", tt.Texts())
	}
	if st.journalOpen || !st.detailOpen {
		t.Fatalf("detailOpen=%v journalOpen=%v", st.detailOpen, st.journalOpen)
	}

	// 查看详情 again closes the summary and drops what was read.
	gen := st.detailGen
	svcPanelClick(t, tt, tr("查看详情"))
	if st.sel != "" || st.detail != nil || st.journal != "" || st.detailOpen || st.journalOpen {
		t.Fatalf("closing left state behind: sel=%q detail=%v journal=%q open=%v/%v",
			st.sel, st.detail, st.journal, st.detailOpen, st.journalOpen)
	}
	if st.detailGen == gen {
		t.Error("closing did not bump detailGen: an answer still in flight would reopen the block")
	}
	if tt.HasText("详情 · nginx.service") || tt.HasText("ActiveState") {
		t.Fatalf("the summary survived the close: %v", tt.Texts())
	}
	if len(*cmds) != listReads+2 {
		t.Fatalf("closing read the host: %v", (*cmds)[listReads+2:])
	}
}

// Every action is plan-first: the click arms the strip with the exact command,
// nothing is sent until 确认, 取消 drops it, and the write carries
// RequireApproval. The --now switch decides whether enable / disable has --now.
func TestSystemServicesPlanFirstWrite(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	var wrote []string
	var approvals []bool
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "done", nil
	}
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	reads := len(*cmds)

	// 重启 in the row's panel arms the strip; nothing leaves the machine.
	svcPanelClick(t, tt, tr("重启"))
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v, want the quoted restart", st.pending)
	}
	if !tt.HasText("将执行：systemctl restart 'nginx.service'") {
		t.Fatalf("the confirmation strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}

	// 取消 drops it and still sends nothing.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if st.pending != nil {
		t.Fatalf("取消 left the action armed: %+v", st.pending)
	}
	if len(wrote) != 0 {
		t.Fatalf("取消 must not write: %v", wrote)
	}

	// 确认 sends exactly that command with RequireApproval and re-reads.
	svcPanelClick(t, tt, tr("重启"))
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "systemctl restart 'nginx.service'" {
		t.Fatalf("wrote = %v", wrote)
	}
	if !approvals[0] {
		t.Fatal("the write must carry RequireApproval")
	}
	if st.pending != nil || tb.systemPane.busy {
		t.Fatalf("after the write: pending=%+v busy=%v", st.pending, tb.systemPane.busy)
	}
	after := (*cmds)[reads:]
	if len(after) < 1 || after[0] != systemd.ListCommand {
		t.Fatalf("the write did not re-read the list: %v", after)
	}

	// The --now switch decides what enable carries — and the strip shows it.
	if err := tt.Click("同时立即生效（--now）"); err != nil {
		t.Fatalf("click the --now switch: %v", err)
	}
	tt.Frame()
	if !st.now {
		t.Fatalf("the --now switch did not turn on")
	}
	svcPanelClick(t, tt, tr("启用"))
	if st.pending == nil || st.pending.cmd != "systemctl enable --now 'nginx.service'" {
		t.Fatalf("pending = %+v, want enable --now", st.pending)
	}
	if !tt.HasText("将执行：systemctl enable --now 'nginx.service'") {
		t.Fatalf("the strip does not show --now: %v", tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 2 || wrote[1] != "systemctl enable --now 'nginx.service'" || !approvals[1] {
		t.Fatalf("wrote = %v approvals = %v", wrote, approvals)
	}

	// A verb without a --now option never gets one, whatever the switch says.
	svcPanelClick(t, tt, tr("停止"))
	if st.pending == nil || st.pending.cmd != "systemctl stop 'nginx.service'" {
		t.Fatalf("pending = %+v, want a plain stop (no --now)", st.pending)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()

	// Switching the switch off drops --now from disable.
	if err := tt.Click("同时立即生效（--now）"); err != nil {
		t.Fatalf("click the --now switch: %v", err)
	}
	tt.Frame()
	if st.now {
		t.Fatal("the --now switch did not turn off")
	}
	svcPanelClick(t, tt, tr("禁用"))
	if st.pending == nil || st.pending.cmd != "systemctl disable 'nginx.service'" {
		t.Fatalf("pending = %+v, want disable without --now", st.pending)
	}
}

// A failed write keeps systemctl's own message and exit code on the pane.
func TestSystemServicesWriteErrorKeepsTheOriginalMessage(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	fail := "exit 1: Failed to restart nginx.service: Access denied"
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		if !requireApproval {
			t.Fatal("a write must carry RequireApproval")
		}
		return "", "", errors.New(fail)
	}
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("重启"))
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if tb.systemPane.err != fail {
		t.Fatalf("err = %q, want %q", tb.systemPane.err, fail)
	}
	if !tt.HasText(fail) {
		t.Fatalf("the failure is not on screen: %v", tt.Texts())
	}
	if st.pending != nil {
		t.Fatalf("a failed write left the action armed: %+v", st.pending)
	}
}

// A journalctl failure is shown in the 日志 block with its own message (a unit
// without journal entries exits non-zero on some systemd versions).
func TestSystemServicesJournalErrorIsShown(t *testing.T) {
	tb, a, _ := svcApp(t, func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case cmd == systemd.ListCommand:
			return guiServiceListFixture, nil
		case strings.HasPrefix(cmd, "systemctl show "):
			return guiServiceShowFixture, nil
		case strings.HasPrefix(cmd, "journalctl "):
			return "", errors.New("exit 1: -- No entries --")
		}
		t.Fatalf("unexpected read: %q", cmd)
		return "", nil
	})
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("查看详情"))
	if st.detail["Id"] != "nginx.service" {
		t.Fatalf("detail = %+v (a journal failure must not hide the summary)", st.detail)
	}
	if st.journal != "exit 1: -- No entries --" {
		t.Fatalf("journal = %q, want journalctl's own message", st.journal)
	}
	svcPanelClick(t, tt, tr("日志"))
	if !tt.HasText("exit 1: -- No entries --") {
		t.Fatalf("the journal message is not in the 日志 block: %v", tt.Texts())
	}
}

// A host without systemd gets an explanation, not an error — both ways a host
// says so. Any other failure stays an error with its own words.
func TestSystemServicesNotSystemdIsAnExplanation(t *testing.T) {
	cases := []struct {
		name string
		fail string
		not  bool
		want string
	}{
		{"not booted with systemd", "exit 1: System has not been booted with systemd as init system (PID 1). Can't operate.\nFailed to connect to bus: Host is down", true,
			"这台主机没有运行 systemd"},
		{"no systemctl binary", "exit 127: sh: 1: systemctl: not found", true,
			"这台主机没有运行 systemd"},
		{"a real failure", "exit 1: Unit nope.service not found.", false,
			"exit 1: Unit nope.service not found."},
	}
	for _, tc := range cases {
		tb, a, _ := svcApp(t, func(cmd string, tail bool, maxBytes int64) (string, error) {
			return "", errors.New(tc.fail)
		})
		svcNoWrite(t, tb)
		sp := tb.systemPane
		st := sp.serviceState()
		if st.notSystemd != tc.not {
			t.Errorf("%s: notSystemd = %v, want %v", tc.name, st.notSystemd, tc.not)
		}
		if tc.not {
			if sp.err != "" {
				t.Errorf("%s: a host without systemd must not be an error: %q", tc.name, sp.err)
			}
		} else if sp.err != tc.fail {
			t.Errorf("%s: err = %q, want the host's own words %q", tc.name, sp.err, tc.fail)
		}
		if sp.busy {
			t.Errorf("%s: busy stayed on", tc.name)
		}
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if !tt.HasText(tc.want) {
			t.Errorf("%s: missing %q: %v", tc.name, tc.want, tt.Texts())
		}
		if tc.not && tt.HasText(tc.fail) {
			t.Errorf("%s: the raw error text must not be on screen: %v", tc.name, tt.Texts())
		}
		if tc.not && len(st.list) != 0 {
			t.Errorf("%s: list = %+v, want none", tc.name, st.list)
		}
	}
}

// The explanation of a non-systemd host does not outlive that answer: a later
// refresh failing for another reason resets the flag, so the explanation card
// and the error banner never stand on the page together.
func TestSystemServicesNotSystemdFlagResetsOnAnotherError(t *testing.T) {
	other := "exit 255: ssh: connection to prod lost"
	calls := 0
	tb, a, _ := svcApp(t, func(cmd string, tail bool, maxBytes int64) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("exit 1: System has not been booted with systemd as init system (PID 1). Can't operate.")
		}
		return "", errors.New(other)
	})
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()
	if !st.notSystemd || sp.err != "" {
		t.Fatalf("after the not-systemd answer: notSystemd=%v err=%q", st.notSystemd, sp.err)
	}

	a.refreshSystemServices(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if st.notSystemd {
		t.Fatal("the not-systemd flag survived a different failure")
	}
	if sp.err != other {
		t.Fatalf("err = %q, want the host's own words %q", sp.err, other)
	}
	if !tt.HasText(other) {
		t.Fatalf("the failure is not on screen: %v", tt.Texts())
	}
	if tt.HasText("这台主机没有运行 systemd") {
		t.Fatalf("the stale explanation is still on the page: %v", tt.Texts())
	}
	if sp.busy {
		t.Fatal("busy stayed on")
	}
}

// The pure command builder refuses a unit outside the whitelist, a non-service
// unit and --now on a verb that has no such option; arming refuses with the
// reason in the open row's panel (st.armErr) and leaves nothing armed —
// nothing on the page's error line (sp.err).
func TestSystemServicesArmRefusesWhatCannotRun(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()
	st.expanded = "nginx.service"

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	cases := []struct {
		name string
		verb systemd.Verb
		unit string
		now  bool
		want string
	}{
		{"shell in the unit", systemd.Restart, "nginx.service;rm", false, "whitelist"},
		{"quote in the unit", systemd.Stop, "nginx.service'x", false, "whitelist"},
		{"space in the unit", systemd.Start, "nginx service", false, "whitespace"},
		{"newline in the unit", systemd.Restart, "nginx.service\nid", false, "control character"},
		{"not a service unit", systemd.Start, "nginx.timer", false, ".service"},
		{"--now on restart", systemd.Restart, "nginx.service", true, "--now"},
		{"unknown verb", systemd.Verb("mask"), "nginx.service", false, "verb"},
	}
	for _, tc := range cases {
		a.armServiceAction(tb, tc.verb, tc.unit, tc.now)
		if st.pending != nil {
			t.Errorf("%s: armed %+v, want nothing armed", tc.name, st.pending)
		}
		if st.armErr == "" || !strings.Contains(st.armErr, tc.want) {
			t.Errorf("%s: armErr = %q, want a reason mentioning %q", tc.name, st.armErr, tc.want)
		}
		if st.armErrFor != tc.unit {
			t.Errorf("%s: armErrFor = %q, want the unit that asked (%q)", tc.name, st.armErrFor, tc.unit)
		}
		if sp.err != "" {
			t.Errorf("%s: the refusal went to the page's error line: %q", tc.name, sp.err)
		}
	}

	// The refusal of the open row is drawn in that row's panel, under the
	// buttons that asked — not on the page's error line.
	a.armServiceAction(tb, systemd.Restart, "nginx.service", true)
	tt.Frame()
	if sp.err != "" {
		t.Fatalf("the refusal went to the page's error line: %q", sp.err)
	}
	msg := st.armErr
	if !strings.Contains(msg, "--now") {
		t.Fatalf("armErr = %q", msg)
	}
	if !tt.HasText(msg) {
		t.Fatalf("the refusal reason %q is not on screen: %v", msg, tt.Texts())
	}

	// And a valid one still arms — and clears the line it raised before.
	a.armServiceAction(tb, systemd.Restart, "nginx.service", false)
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v", st.pending)
	}
	if st.armErr != "" || sp.err != "" {
		t.Fatalf("after a valid arm: armErr = %q sp.err = %q", st.armErr, sp.err)
	}
	tt.Frame()
	if tt.HasText(msg) {
		t.Fatalf("the old refusal stayed after a valid arm: %v", tt.Texts())
	}
}

// Every tr("…") literal in system_services.go (and every verb label the button
// loop translates at runtime) has an English entry; the language file adds no
// key another file already defines.
func TestSystemServicesLangCoversEveryTrInSource(t *testing.T) {
	src, err := os.ReadFile("system_services.go")
	if err != nil {
		t.Fatalf("read system_services.go: %v", err)
	}
	keys := map[string]bool{}
	for _, m := range regexp.MustCompile(`tr\("([^"]+)"\)`).FindAllStringSubmatch(string(src), -1) {
		keys[m[1]] = true
	}
	// Labels reached through tr(serviceVerbLabels[verb]).
	for _, verb := range systemd.Verbs {
		label := serviceVerbLabels[verb]
		if label == "" {
			t.Fatalf("no button label for verb %q", verb)
		}
		keys[label] = true
	}
	if len(keys) < 10 {
		t.Fatalf("only %d tr() keys found; the scan is broken", len(keys))
	}
	for k := range keys {
		ascii := true
		for _, r := range k {
			if r > 0x7f {
				ascii = false
				break
			}
		}
		if ascii {
			continue
		}
		if enCatalog[k] == "" {
			t.Errorf("missing English text for tr(%q)", k)
		}
	}
	// The keys the view reaches through tr() as a variable or through a
	// format string are pinned by name too.
	for _, zh := range []string{
		"这台主机没有运行 systemd", "将执行：%s", "详情 · ", "日志 · ",
		"同时立即生效（--now）", "正在读取 unit 详情…", "还没有日志输出",
		"没有服务", "没有匹配的服务", "描述", "启动", "停止", "重启", "重载", "启用", "禁用",
		// The two buttons of an open row's panel: 查看详情 (Details) and 日志
		// (Logs) already have their English elsewhere; 查看详情 and not 详情
		// because the window's toolbar has a 详情 button of its own.
		"查看详情", "日志", "查看这个 unit 的详情", "查看这个 unit 的最近日志",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}

	// The language file only adds keys the shared catalog does not already
	// have ("enCatalog 里没有才写"). The 系统 pane's sub views are written on
	// separate branches, so a phrase two of them need (将执行：%s — firewall's
	// sub view uses it too) can land in two lang files with the same English
	// text: harmless, since init() only fills what is absent and both say the
	// same thing. Two *different* English texts for one key would silently
	// lose to whichever init() ran first, so that is what is refused here.
	langSrc, err := os.ReadFile("lang_system_services.go")
	if err != nil {
		t.Fatalf("read lang_system_services.go: %v", err)
	}
	entryRe := regexp.MustCompile(`"([^"]+)":\s+"([^"]*)"`)
	own := map[string]string{}
	for _, m := range entryRe.FindAllStringSubmatch(string(langSrc), -1) {
		own[m[1]] = m[2]
	}
	if len(own) == 0 {
		t.Fatal("no entry found in lang_system_services.go; the scan is broken")
	}
	others, err := filepath.Glob("lang*.go")
	if err != nil {
		t.Fatalf("glob lang*.go: %v", err)
	}
	for _, f := range others {
		if f == "lang_system_services.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		text, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		for _, m := range entryRe.FindAllStringSubmatch(string(text), -1) {
			if en, ok := own[m[1]]; ok && en != m[2] {
				t.Errorf("lang_system_services.go translates %q as %q, but %s already says %q", m[1], en, f, m[2])
			}
		}
	}
}

// The English 服务 sub view shows no Chinese of its own: every label, button,
// header and empty state is translated (host content — unit names,
// descriptions, systemctl's property names and values — stays as the host sent
// it, so the fixtures are ASCII).
func TestSystemServicesEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	setLanguage("en")

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("查看详情"))
	svcPanelClick(t, tt, tr("日志"))
	// Arm a write too, so the confirmation strip is measured as well.
	svcPanelClick(t, tt, "Restart")
	for _, txt := range tt.Texts() {
		for _, r := range txt {
			if r >= 0x4e00 && r <= 0x9fff {
				t.Fatalf("Chinese left in the English 服务 sub view: %q", txt)
			}
		}
	}
	for _, want := range []string{
		"Services", "Details · nginx.service", "Logs · nginx.service",
		"Will run: systemctl restart 'nginx.service'",
		"Confirm", "Cancel", "Reload", "Enable", "Disable", "Restart", "Stop", "Start",
		"Description", "Details", "Logs",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing English %q: %v", want, tt.Texts())
		}
	}
}

// ── row actions ─────────────────────────────────────────────────────────────

// svcBox is the rectangle of one label the pane drew, failing with what is on
// screen instead when it is missing.
func svcBox(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is not on screen: %v", label, tt.Texts())
	}
	return r
}

// svcOpenRow clicks a unit's row to open its panel right under it (folding
// whichever row was open before).
func svcOpenRow(t *testing.T, tt *ui.Tester, unit string) {
	t.Helper()
	if err := tt.Click(unit); err != nil {
		t.Fatalf("click the %s row: %v", unit, err)
	}
	tt.Frame()
}

// svcPanelClick presses a button of the open row's panel. One row is open at a
// time, so the panel's buttons are the only ones with those labels.
func svcPanelClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q in the open row's panel: %v", label, err)
	}
	tt.Frame()
}

// svcEdgeIsRed reports whether a button's own left edge is painted in the
// theme's danger colour: the strip between the border and the label carries a
// red the neutral buttons do not have. The strip is scanned instead of the
// whole button because the glyphs of an ordinary label carry subpixel fringes
// of their own.
func svcEdgeIsRed(tt *ui.Tester, r ui.Rect) bool {
	img := tt.Image()
	for y := int(r.Y) + 6; y < int(r.Y+r.H)-6; y++ {
		for x := int(r.X); x < int(r.X)+5 && x < int(r.X+r.W); x++ {
			c := img.RGBAAt(x, y)
			if int(c.R) > int(c.G)+60 && int(c.R) > int(c.B)+60 {
				return true
			}
		}
	}
	return false
}

// svcTextCount is how many label nodes the last frame shows with this exact
// text. A ctButton draws its label twice (the element's label and its text
// child), so one button is two nodes.
func svcTextCount(tt *ui.Tester, text string) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == text {
			n++
		}
	}
	return n
}

// The page offers each of the six verbs exactly once: 启动 / 停止 / 重启 and
// 重载 / 启用 / 禁用 all sit in the panel under the open row. No verb is repeated
// anywhere else, and the verbs that never take --now are the three that pass
// now=false — a verb that takes --now there would silently drop the switch.
func TestSystemServicesVerbSplitCoversEveryVerbOnce(t *testing.T) {
	count := map[systemd.Verb]int{}
	for _, v := range serviceRowVerbs() {
		count[v]++
	}
	for _, v := range serviceDetailVerbs() {
		count[v]++
	}
	for _, v := range systemd.Verbs {
		if count[v] != 1 {
			t.Errorf("verb %q is offered %d times on the page, want exactly once (row + detail card)", v, count[v])
		}
		if serviceVerbLabels[v] == "" {
			t.Errorf("verb %q has no button label", v)
		}
	}
	if len(count) != len(systemd.Verbs) {
		t.Errorf("the page offers %d verbs, want the %d of systemd.Verbs", len(count), len(systemd.Verbs))
	}
	for _, v := range serviceRowVerbs() {
		if v.TakesNow() {
			t.Errorf("%q takes --now but sits on a row button, which never passes now", v)
		}
	}
}

// The rendered page obeys the split: while every row is folded the page offers
// no verb, no 查看详情 / 日志 and no --now switch at all; the open row's panel
// holds all six verbs, the two on-demand buttons and the --now switch, and
// opening another row moves the whole panel to that row.
func TestSystemServicesPageOffersEachVerbOnce(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	st := tb.systemPane.serviceState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Folded: no action of any kind is on the page.
	for _, verb := range systemd.Verbs {
		if got := svcTextCount(tt, tr(serviceVerbLabels[verb])); got != 0 {
			t.Errorf("%q is drawn %d times while every row is folded", verb, got)
		}
	}
	for _, label := range []string{tr("查看详情"), tr("日志"), tr("同时立即生效（--now）")} {
		if got := svcTextCount(tt, label); got != 0 {
			t.Errorf("%q is drawn %d times while every row is folded", label, got)
		}
	}

	// Open nginx (the failed unit sorts first): one button per verb, one
	// 查看详情, one 日志, one --now switch. A button is two label nodes.
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "nginx.service" {
		t.Fatalf("expanded = %q", st.expanded)
	}
	for _, verb := range systemd.Verbs {
		label := tr(serviceVerbLabels[verb])
		if got, want := svcTextCount(tt, label), 2; got != want {
			t.Errorf("%q is drawn %d times with one row open, want one button (%d)", verb, got, want)
		}
	}
	for _, label := range []string{tr("查看详情"), tr("日志")} {
		if got, want := svcTextCount(tt, label), 2; got != want {
			t.Errorf("%q is drawn %d times with one row open, want one button (%d)", label, got, want)
		}
	}
	if got := svcTextCount(tt, tr("同时立即生效（--now）")); got == 0 {
		t.Error("the --now switch is missing from the open row's panel")
	}

	// Opening another row moves the panel: still one of each, under cron now.
	svcOpenRow(t, tt, "cron.service")
	for _, verb := range systemd.Verbs {
		label := tr(serviceVerbLabels[verb])
		if got := svcTextCount(tt, label); got != 2 {
			t.Errorf("%q is drawn %d times with cron.service open, want one button", verb, got)
		}
	}
	cron := svcBox(t, tt, "cron.service")
	if start := svcBox(t, tt, tr("启动")); start.Y < cron.Y {
		t.Errorf("the 启动 button at y=%.0f is not under the open row at y=%.0f", start.Y, cron.Y)
	}
}

// 停止 and 禁用 are the destructive verbs and are painted as such: their buttons
// carry the theme's danger colour while 启动 and 重载 beside them do not.
func TestSystemServicesRowActionDangerStyleIsRed(t *testing.T) {
	_, a, _ := svcApp(t, svcFakeRun(t))
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	start := svcBox(t, tt, tr("启动"))
	stop := svcBox(t, tt, tr("停止"))
	if !svcEdgeIsRed(tt, stop) {
		t.Errorf("the 停止 button carries no danger colour: %+v", stop)
	}
	if svcEdgeIsRed(tt, start) {
		t.Errorf("the 启动 button is painted in the danger colour too: %+v", start)
	}
	disable := svcBox(t, tt, tr("禁用"))
	if !svcEdgeIsRed(tt, disable) {
		t.Errorf("the 禁用 button carries no danger colour: %+v", disable)
	}
	reload := svcBox(t, tt, tr("重载"))
	if svcEdgeIsRed(tt, reload) {
		t.Errorf("the 重载 button is painted in the danger colour too: %+v", reload)
	}
}

// A row's buttons belong to that row and only arm the confirmation strip: the
// click reads nothing, writes nothing until 确认, the strip names the unit, a
// row verb never carries --now whatever the switch says, and a write re-reads
// the list and (when 查看详情 is open) the unit.
func TestSystemServicesRowActionsArmTheirOwnUnit(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	var wrote []string
	var approvals []bool
	tb.containerPane.hooks.write = func(_ context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "done", nil
	}
	sp := tb.systemPane
	st := sp.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// Folded rows carry no button at all.
	for _, label := range []string{
		tr("启动"), tr("停止"), tr("重启"), tr("重载"), tr("启用"), tr("禁用"),
		tr("查看详情"), tr("日志"),
	} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("%q is on the page while every row is folded: %v", label, tt.Texts())
		}
	}

	// Opening a row reads nothing; 重启 arms its own unit's command.
	reads := len(*cmds)
	svcOpenRow(t, tt, "cron.service")
	if len(*cmds) != reads {
		t.Fatalf("opening a row read the host: %v", (*cmds)[reads:])
	}
	svcPanelClick(t, tt, tr("重启"))
	if st.pending == nil || st.pending.cmd != "systemctl restart 'cron.service'" {
		t.Fatalf("pending = %+v, want the quoted restart of cron.service", st.pending)
	}
	if st.pending.verb != systemd.Restart || st.pending.unit != "cron.service" {
		t.Fatalf("pending = %+v, want restart of cron.service", st.pending)
	}
	if st.sel != "" {
		t.Fatalf("sel = %q after a row action, want nothing read", st.sel)
	}
	if len(*cmds) != reads {
		t.Fatalf("a row action read the host: %v", (*cmds)[reads:])
	}
	if !tt.HasText("将执行：systemctl restart 'cron.service'") {
		t.Fatalf("the confirmation strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}

	// 确认 sends exactly that command with RequireApproval, re-reads the list
	// and says what ran in the open row's panel.
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "systemctl restart 'cron.service'" || !approvals[0] {
		t.Fatalf("wrote = %v approvals = %v", wrote, approvals)
	}
	if st.pending != nil {
		t.Fatalf("the confirm left the action armed: %+v", st.pending)
	}
	if after := (*cmds)[reads:]; len(after) == 0 || after[0] != systemd.ListCommand {
		t.Fatalf("the write did not re-read the list: %v", after)
	}
	if want := "已执行：systemctl restart 'cron.service'"; !tt.HasText(want) {
		t.Fatalf("the page does not say what ran (%q): %v", want, tt.Texts())
	}

	// 取消 drops what the panel armed and still sends nothing. Opening nginx's
	// row folds cron's and drops the result line that belonged to it.
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "nginx.service" || st.done != "" {
		t.Fatalf("expanded=%q done=%q after opening another row", st.expanded, st.done)
	}
	writes := len(wrote)
	svcPanelClick(t, tt, tr("停止"))
	if st.pending == nil || st.pending.cmd != "systemctl stop 'nginx.service'" {
		t.Fatalf("pending = %+v, want the quoted stop of nginx.service", st.pending)
	}
	if err := tt.Click(tr("取消")); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if st.pending != nil {
		t.Fatalf("取消 left the action armed: %+v", st.pending)
	}
	if len(wrote) != writes {
		t.Fatalf("取消 must not write: %v", wrote[writes:])
	}

	// With 查看详情 open, the write re-reads the list and the unit again.
	svcPanelClick(t, tt, tr("查看详情"))
	if st.sel != "nginx.service" {
		t.Fatalf("sel = %q, want nginx.service", st.sel)
	}
	reads = len(*cmds)
	svcPanelClick(t, tt, tr("重启"))
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v", st.pending)
	}
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != writes+1 || wrote[writes] != "systemctl restart 'nginx.service'" || !approvals[writes] {
		t.Fatalf("wrote = %v approvals = %v", wrote, approvals)
	}
	if !strings.HasPrefix((*cmds)[reads], systemd.ListCommand) {
		t.Fatalf("the write did not re-read the list: %v", (*cmds)[reads:])
	}
	showCmd, _ := systemd.ShowCommand("nginx.service")
	if !strings.Contains(strings.Join((*cmds)[reads:], "\n"), showCmd) {
		t.Fatalf("the write did not re-read the open unit: %v", (*cmds)[reads:])
	}

	// --now is carried by 启用 / 禁用 only: the three row verbs never get it,
	// even with the switch on.
	if err := tt.Click(tr("同时立即生效（--now）")); err != nil {
		t.Fatalf("click the --now switch: %v", err)
	}
	tt.Frame()
	if !st.now {
		t.Fatal("the --now switch did not turn on")
	}
	for _, verb := range serviceRowVerbs() {
		svcPanelClick(t, tt, tr(serviceVerbLabels[verb]))
		if st.pending == nil {
			t.Fatalf("%s in the panel did not arm", verb)
		}
		if st.pending.now || strings.Contains(st.pending.cmd, "--now") {
			t.Fatalf("%s carried --now: %+v", verb, st.pending)
		}
		if want := "systemctl " + string(verb) + " 'nginx.service'"; st.pending.cmd != want {
			t.Fatalf("%s pending = %q, want %q", verb, st.pending.cmd, want)
		}
	}
	svcPanelClick(t, tt, tr("启用"))
	if st.pending == nil || st.pending.cmd != "systemctl enable --now 'nginx.service'" {
		t.Fatalf("启用 pending = %+v, want the --now form", st.pending)
	}
	// The strip of a panel action is the same one the pane always used: the
	// armed command and who it belongs to are on it.
	if bars := a.serviceConfirms(tb); len(bars) != 1 || bars[0].cmd != st.pending.cmd {
		t.Fatalf("confirmation bars = %+v, want the armed command", bars)
	}
}

// The 服务 table has no 操作 column any more: the header closes with an empty
// cell as wide as the fold marker, the columns above the rows line up at every
// window size and in both languages, the unit name and the description keep a
// usable width, and the open row's panel (six verbs, 查看详情, 日志 and the --now
// switch) fits the narrow window without drawing anything over anything else or
// out of the window.
func TestSystemServicesRowActionsLayoutAtEveryWidth(t *testing.T) {
	for _, lang := range []string{"zh", "en"} {
		for _, sz := range []struct {
			name string
			w, h int
		}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"780x600", 780, 600}} {
			t.Run(lang+"/"+sz.name, func(t *testing.T) {
				old := currentLanguage()
				t.Cleanup(func() { setLanguage(old) })
				_, a, _ := svcApp(t, svcFakeRun(t))
				setLanguage(lang)
				tt := ui.NewTester(a.view, sz.w, sz.h)
				tt.Frame()

				// No 操作 column; every row ends in the 22 DIP fold marker.
				if _, ok := tt.Find(tr("操作")); ok {
					t.Errorf("the table still offers an 操作 column: %v", tt.Texts())
				}
				if n := countExactLabel(tt, "▸"); n != 3 {
					t.Errorf("%d folded rows carry ▸, want 3 (one per row): %v", n, tt.Texts())
				}
				chev, ok := tt.Find("▸")
				if !ok {
					t.Fatalf("the fold marker is missing: %v", tt.Texts())
				}
				if chev.W != panelsChevronW {
					t.Errorf("the fold marker is %.0f wide, want panelsChevronW (%.0f)", chev.W, panelsChevronW)
				}

				// The unit name keeps its column, the description keeps its
				// own width, and the marker closes the row after it.
				unit := svcBox(t, tt, "nginx.service")
				if unit.W < 120 {
					t.Errorf("the unit column collapsed: nginx.service is %.0f wide at %dx%d", unit.W, sz.w, sz.h)
				}
				desc := svcBox(t, tt, "A high performance web server and a reverse proxy server")
				if desc.W < 40 {
					t.Errorf("the description column is squeezed to %.0fpx at %dx%d", desc.W, sz.w, sz.h)
				}
				if desc.X+desc.W > chev.X+1 {
					t.Errorf("the description ends at %.0f, past the fold marker at %.0f", desc.X+desc.W, chev.X)
				}

				// Every header lines up with its cells.
				for _, tc := range []struct{ head, cell string }{
					{"UNIT", "nginx.service"}, {"LOAD", "loaded"}, {"SUB", "running"},
					{tr("描述"), "A high performance web server and a reverse proxy server"},
				} {
					h, cell := svcBox(t, tt, tc.head), svcBox(t, tt, tc.cell)
					if h.X != cell.X || h.W != cell.W {
						t.Errorf("%s column: header at %.0f..%.0f, cell at %.0f..%.0f",
							tc.head, h.X, h.X+h.W, cell.X, cell.X+cell.W)
					}
				}
				// The active pill stays inside its column.
				activeHead := svcBox(t, tt, "ACTIVE")
				pill := svcBox(t, tt, "failed")
				if pill.X < activeHead.X || pill.X+pill.W > activeHead.X+activeHead.W {
					t.Errorf("the active pill at %.0f..%.0f is outside the ACTIVE column %.0f..%.0f",
						pill.X, pill.X+pill.W, activeHead.X, activeHead.X+activeHead.W)
				}

				// Nothing is drawn over another label, out of the window or
				// past the page padding while every row is folded.
				for _, problem := range systemPaneLayoutProblems(tt, "prod", sz.w, sz.h) {
					t.Errorf("%dx%d: %s", sz.w, sz.h, problem)
				}
				checkPageInsideWindow(t, tt, sz.w, sz.h)

				// With a row open the panel holds the six verbs, 查看详情, 日志
				// and the --now switch: every button keeps a usable width and
				// the page still fits.
				svcOpenRow(t, tt, "nginx.service")
				labels := []string{}
				for _, verb := range systemd.Verbs {
					labels = append(labels, tr(serviceVerbLabels[verb]))
				}
				labels = append(labels, tr("查看详情"), tr("日志"))
				var boxes []ui.Rect
				for _, label := range labels {
					r := svcBox(t, tt, label)
					if r.W < 20 {
						t.Errorf("%q is squeezed to %.0fpx wide at %dx%d", label, r.W, sz.w, sz.h)
					}
					if r.X < 0 || r.X+r.W > float32(sz.w)-gapWide+1 {
						t.Errorf("%q at %.0f..%.0f runs past the page padding in a %d wide window", label, r.X, r.X+r.W, sz.w)
					}
					boxes = append(boxes, r)
				}
				for i := 1; i < len(boxes); i++ {
					for j := 0; j < i; j++ {
						a, b := boxes[i], boxes[j]
						if a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H {
							t.Errorf("the panel's buttons overlap: %+v and %+v", b, a)
						}
					}
				}
				if now := svcBox(t, tt, tr("同时立即生效（--now）")); now.X < 0 || now.X+now.W > float32(sz.w)-gapWide+1 {
					t.Errorf("the --now switch runs past the page padding: %+v in a %d wide window", now, sz.w)
				}
				// 查看详情 opens the summary inside the panel, and the page
				// still has nothing drawn over another label.
				svcPanelClick(t, tt, tr("查看详情"))
				if !tt.HasText(tr("详情 · ") + "nginx.service") {
					t.Errorf("the summary did not open in the panel: %v", tt.Texts())
				}
				for _, problem := range systemPaneLayoutProblems(tt, "prod", sz.w, sz.h) {
					t.Errorf("%dx%d with a row open: %s", sz.w, sz.h, problem)
				}
			})
		}
	}
}

// ── critical system services ─────────────────────────────────────────────────

// The critical units of the fixture (ssh.service) carry no verb and no --now
// switch: their panel says why instead, and the ordinary rows keep their
// buttons in their own panels.
func TestSystemServicesCriticalUnitHasNoRowActions(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()
	if !systemd.IsCritical("ssh.service") {
		t.Fatal("the fixture's ssh.service must be a critical unit for this case")
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// Folded rows carry no button, critical or ordinary.
	for _, label := range []string{tr("启动"), tr("停止"), tr("重启"), tr("重载"), tr("启用"), tr("禁用")} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("a folded row offered %q: %v", label, tt.Texts())
		}
	}
	reads := len(*cmds)
	svcOpenRow(t, tt, "ssh.service")
	if st.expanded != "ssh.service" {
		t.Fatalf("expanded = %q, want ssh.service", st.expanded)
	}
	if len(*cmds) != reads {
		t.Fatalf("opening the row read the host: %v", (*cmds)[reads:])
	}
	why := tr("关键系统服务不在此处操作，请在终端自行处理")
	if !tt.HasText(why) {
		t.Fatalf("the critical unit's panel does not say why: %v", tt.Texts())
	}
	for _, verb := range systemd.Verbs {
		if got := svcTextCount(tt, tr(serviceVerbLabels[verb])); got != 0 {
			t.Errorf("%q is drawn %d times in a critical unit's panel, want none", verb, got)
		}
	}
	if got := svcTextCount(tt, tr("同时立即生效（--now）")); got != 0 {
		t.Errorf("the --now switch is drawn %d times for a critical unit, want none", got)
	}
	// Reading it stays possible: 查看详情 and 日志 are still in the panel.
	if _, ok := tt.Find(tr("查看详情")); !ok {
		t.Errorf("a critical unit lost 查看详情: %v", tt.Texts())
	}
	if _, ok := tt.Find(tr("日志")); !ok {
		t.Errorf("a critical unit lost 日志: %v", tt.Texts())
	}
	ssh := svcBox(t, tt, "ssh.service")
	if r := svcBox(t, tt, why); r.Y < ssh.Y {
		t.Errorf("the reason at y=%.0f is above its row at y=%.0f", r.Y, ssh.Y)
	}

	// The ordinary rows keep their buttons in their own panels: opening nginx
	// folds ssh and offers the six verbs again.
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "nginx.service" {
		t.Fatalf("expanded = %q, want nginx.service", st.expanded)
	}
	if tt.HasText(why) {
		t.Errorf("the critical reason stayed on the page with another row open: %v", tt.Texts())
	}
	for _, verb := range systemd.Verbs {
		if got := svcTextCount(tt, tr(serviceVerbLabels[verb])); got != 2 {
			t.Errorf("%q is drawn %d times with nginx open, want one button", verb, got)
		}
	}
	if st.sel != "" {
		t.Fatalf("sel = %q, want nothing read by the rendering alone", st.sel)
	}
}

// The arm refuses a critical unit on its own: even with no button to click, a
// caller that reaches armServiceAction cannot arm it, the reason is kept for
// that unit (st.armErr) and shown in its row's panel when the row is open —
// not on the page's error line — and nothing is ever written.
func TestSystemServicesArmRefusesCriticalUnits(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	units := []string{"ssh.service", "sshd.service", "SSH.SERVICE", "sshd@1.service", "dbus.service", "systemd-networkd.service", "firewalld.service", "auditd.service"}
	for _, unit := range units {
		for _, verb := range systemd.Verbs {
			a.armServiceAction(tb, verb, unit, verb.TakesNow())
			if st.pending != nil {
				t.Fatalf("%s %s armed: %+v", verb, unit, st.pending)
			}
			if st.armErr == "" || !strings.Contains(st.armErr, tr("关键系统服务不在此处操作，请在终端自行处理")) {
				t.Fatalf("%s %s: armErr = %q, want the critical-service reason", verb, unit, st.armErr)
			}
			if !strings.Contains(st.armErr, unit) {
				t.Errorf("%s %s: armErr = %q, want it to name the unit", verb, unit, st.armErr)
			}
			if st.armErrFor != unit {
				t.Errorf("%s %s: armErrFor = %q, want the unit that asked", verb, unit, st.armErrFor)
			}
			if sp.err != "" {
				t.Fatalf("%s %s: the refusal went to the page's error line: %q", verb, unit, sp.err)
			}
		}
	}
	// The row of that critical unit, opened, states the reason in its panel.
	svcOpenRow(t, tt, "ssh.service")
	a.armServiceAction(tb, systemd.Start, "ssh.service", false)
	tt.Frame()
	if sp.err != "" {
		t.Fatalf("the refusal went to the page's error line: %q", sp.err)
	}
	if !tt.HasText(st.armErr) {
		t.Fatalf("the refusal is not on screen in the open row's panel: %v", tt.Texts())
	}

	// An ordinary unit still arms right after: the refusal is about the unit,
	// not about the view — and the line it raised there goes with it.
	a.armServiceAction(tb, systemd.Restart, "nginx.service", false)
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v, want the ordinary unit's restart", st.pending)
	}
	if st.armErr != "" || sp.err != "" {
		t.Fatalf("after an ordinary arm: armErr = %q sp.err = %q", st.armErr, sp.err)
	}
}

// Opening a critical unit's panel shows why it cannot be changed: no verb, no
// --now switch, nothing armed, nothing written — and 查看详情 / 日志 still read
// its summary and journal (both read-only).
func TestSystemServicesCriticalPanelIsReadOnly(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	reads := len(*cmds)
	svcOpenRow(t, tt, "ssh.service")
	if st.expanded != "ssh.service" {
		t.Fatalf("expanded = %q, want ssh.service", st.expanded)
	}
	if len(*cmds) != reads {
		t.Fatalf("opening the row read the host: %v", (*cmds)[reads:])
	}

	svcPanelClick(t, tt, tr("查看详情"))
	if st.sel != "ssh.service" {
		t.Fatalf("sel = %q, want ssh.service", st.sel)
	}
	showCmd, _ := systemd.ShowCommand("ssh.service")
	journalCmd, _ := systemd.JournalCommand("ssh.service")
	got := strings.Join((*cmds)[reads:], "\n")
	if len(*cmds) != reads+2 || !strings.Contains(got, showCmd) || !strings.Contains(got, journalCmd) {
		t.Fatalf("查看详情 did not read show + journal only: %v", (*cmds)[reads:])
	}
	svcPanelClick(t, tt, tr("日志"))
	for _, want := range []string{
		tr("详情 · ") + "ssh.service", tr("关键系统服务不在此处操作，请在终端自行处理"),
		tr("日志 · ") + "ssh.service",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the critical unit's panel: %v", want, tt.Texts())
		}
	}
	for _, verb := range systemd.Verbs {
		if got := svcTextCount(tt, tr(serviceVerbLabels[verb])); got != 0 {
			t.Errorf("%q is drawn %d times in a critical unit's panel, want none", verb, got)
		}
	}
	if got := svcTextCount(tt, tr("同时立即生效（--now）")); got != 0 {
		t.Errorf("the --now switch is drawn %d times for a critical unit, want none", got)
	}
	if st.pending != nil {
		t.Fatalf("opening the panel armed an action: %+v", st.pending)
	}
	if sp.err != "" {
		t.Fatalf("err = %q", sp.err)
	}

	// The panel fits the narrow window too.
	tt2 := ui.NewTester(a.view, 780, 600)
	tt2.Frame()
	for _, problem := range systemPaneLayoutProblems(tt2, "prod", 780, 600) {
		t.Errorf("780x600: %s", problem)
	}
}

// ── the panel toggles open and closed ───────────────────────────────────────

// A click on a unit's row opens its panel and a second click folds it again:
// the operator asked for "点一下展开，再点一下关闭". Opening reads nothing (the
// reads belong to 查看详情 / 日志), closing drops the blocks and what they read,
// and one row is open at a time.
func TestSystemServicesPanelTogglesOpenAndClosed(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	hint := tr("点表格里的 unit 查看详情和最近日志")
	if !tt.HasText(hint) {
		t.Fatalf("the closed page lost its hint: %v", tt.Texts())
	}
	if _, ok := tt.Find(tr("启动")); ok {
		t.Fatalf("a panel is open before anything was clicked: %v", tt.Texts())
	}

	// 1. One click opens it: the panel draws the actions and reads nothing.
	reads := len(*cmds)
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "nginx.service" {
		t.Fatalf("expanded = %q after the row click, want nginx.service", st.expanded)
	}
	if len(*cmds) != reads {
		t.Fatalf("opening the panel read the host: %v", (*cmds)[reads:])
	}
	if _, ok := tt.Find(tr("启动")); !ok {
		t.Fatalf("the open panel has no actions: %v", tt.Texts())
	}
	if tt.HasText(hint) {
		t.Fatalf("the hint card is still on the page under an open panel: %v", tt.Texts())
	}

	// 2. 查看详情 and 日志 read the unit and open their blocks; a second click
	// on the row folds the panel and drops both blocks and what they read.
	svcPanelClick(t, tt, tr("查看详情"))
	svcPanelClick(t, tt, tr("日志"))
	if !tt.HasText(tr("详情 · ") + "nginx.service") {
		t.Fatalf("the summary did not open: %v", tt.Texts())
	}
	if !tt.HasText(tr("日志 · ") + "nginx.service") {
		t.Fatalf("the journal block did not open: %v", tt.Texts())
	}
	gen := st.detailGen
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "" || st.sel != "" || st.detail != nil || st.journal != "" {
		t.Fatalf("closing left state behind: expanded=%q sel=%q detail=%v journal=%q",
			st.expanded, st.sel, st.detail, st.journal)
	}
	if st.detailOpen || st.journalOpen {
		t.Fatalf("the blocks stayed on: detailOpen=%v journalOpen=%v", st.detailOpen, st.journalOpen)
	}
	if st.detailGen == gen {
		t.Error("closing did not bump detailGen: an answer still in flight would reopen a block")
	}
	for _, gone := range []string{
		tr("详情 · ") + "nginx.service", tr("日志 · ") + "nginx.service", "ActiveState", tr("启动"),
	} {
		if tt.HasText(gone) {
			t.Errorf("%q is still on the page after closing the panel: %v", gone, tt.Texts())
		}
	}
	if !tt.HasText(hint) {
		t.Fatalf("the hint did not come back after closing: %v", tt.Texts())
	}

	// 3. One panel at a time: opening another unit's row folds the open one,
	// with its summary, and the panel that remains belongs to the new unit.
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("查看详情"))
	svcOpenRow(t, tt, "cron.service")
	if st.expanded != "cron.service" || st.sel != "" || st.detail != nil || st.journal != "" {
		t.Fatalf("expanded=%q sel=%q after opening another row", st.expanded, st.sel)
	}
	if tt.HasText(tr("详情 · ") + "nginx.service") {
		t.Fatalf("the first unit's summary is still on the page: %v", tt.Texts())
	}
	if n := svcTextCount(tt, tr("启动")); n != 2 {
		t.Errorf("%d 启动 labels, want one button (2): %v", n, tt.Texts())
	}
	cron := svcBox(t, tt, "cron.service")
	if start := svcBox(t, tt, tr("启动")); start.Y < cron.Y {
		t.Errorf("the open panel is not under cron.service: 启动 at y=%.0f, row at y=%.0f", start.Y, cron.Y)
	}

	// 4. Closing the second one leaves the page closed again.
	svcOpenRow(t, tt, "cron.service")
	if st.expanded != "" {
		t.Fatalf("the second row did not close: expanded=%q", st.expanded)
	}
}

// A row's panel sits between its own row and the next one: the verbs, 查看详情,
// 日志 and the --now switch first, then the 详情 and 日志 blocks once their
// buttons were pressed. A second click on the row folds it again, and the same
// panel still fits a 900x600 window.
func TestSystemServicesRowPanelSitsBetweenItsRowAndTheNext(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// Default: every row folded, no panel, no 详情 / 日志 block.
	if st.expanded != "" {
		t.Fatalf("expanded = %q before any click", st.expanded)
	}
	for _, label := range []string{tr("启动"), tr("查看详情"), tr("日志")} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("%q is on the page while every row is folded: %v", label, tt.Texts())
		}
	}
	if tt.HasText(tr("详情 · ")) || tt.HasText(tr("日志 · ")) {
		t.Fatalf("a detail or journal block is on the page while every row is folded: %v", tt.Texts())
	}

	// nginx sorts first (failed); ssh.service is the row after it.
	row, ok := tt.Find("nginx.service")
	if !ok {
		t.Fatalf("the nginx.service row is missing: %v", tt.Texts())
	}
	next, ok := tt.Find("ssh.service")
	if !ok {
		t.Fatalf("the row after nginx.service is missing: %v", tt.Texts())
	}
	svcOpenRow(t, tt, "nginx.service")
	for _, label := range []string{
		"启动", "停止", "重启", "重载", "启用", "禁用",
		tr("查看详情"), tr("日志"), tr("同时立即生效（--now）"),
	} {
		r := svcBox(t, tt, label)
		if r.Y < row.Y+row.H-0.5 {
			t.Errorf("%q at y=%.0f is above the row's bottom at y=%.0f", label, r.Y, row.Y+row.H)
		}
		if r.Y+r.H > next.Y {
			t.Errorf("%q at y=%.0f..%.0f runs past the next row at y=%.0f", label, r.Y, r.Y+r.H, next.Y)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > 1200 || r.Y+r.H > 900 {
			t.Errorf("%q at (%.0f,%.0f) %.0fx%.0f runs out of the window", label, r.X, r.Y, r.W, r.H)
		}
	}
	nextAfter, ok := tt.Find("ssh.service")
	if !ok || nextAfter.Y <= next.Y {
		t.Fatalf("the next row did not move down under the panel: before %.0f, after %.0f", next.Y, nextAfter.Y)
	}
	next = nextAfter

	// 查看详情 opens the summary under the buttons, still above the next row,
	// which the block pushes further down.
	svcPanelClick(t, tt, tr("查看详情"))
	if n, ok := tt.Find("ssh.service"); ok {
		next = n
	}
	title := svcBox(t, tt, tr("详情 · ")+"nginx.service")
	if title.Y < row.Y || title.Y+title.H > next.Y {
		t.Errorf("the summary at y=%.0f..%.0f is not between its row (%.0f) and the next (%.0f)",
			title.Y, title.Y+title.H, row.Y, next.Y)
	}
	// 日志 opens the journal under the summary, still above the next row.
	svcPanelClick(t, tt, tr("日志"))
	if n, ok := tt.Find("ssh.service"); ok {
		next = n
	}
	jtitle := svcBox(t, tt, tr("日志 · ")+"nginx.service")
	if jtitle.Y < title.Y {
		t.Errorf("the journal block at y=%.0f is above the summary at y=%.0f", jtitle.Y, title.Y)
	}
	if jtitle.Y+jtitle.H > next.Y {
		t.Errorf("the journal block at y=%.0f..%.0f runs past the next row at y=%.0f",
			jtitle.Y, jtitle.Y+jtitle.H, next.Y)
	}
	line := svcBox(t, tt, "May 02 09:00:01 prod nginx[1234]: bind() to 0.0.0.0:80 failed")
	if line.Y < jtitle.Y || line.Y+line.H > next.Y {
		t.Errorf("the journal line at y=%.0f..%.0f is not inside the block (below %.0f, above %.0f)",
			line.Y, line.Y+line.H, jtitle.Y, next.Y)
	}

	// A second click on the row folds the panel: the blocks and the buttons
	// leave the page and the next row moves back up.
	svcOpenRow(t, tt, "nginx.service")
	if st.expanded != "" {
		t.Fatalf("expanded = %q after the second click", st.expanded)
	}
	back, ok := tt.Find("ssh.service")
	if !ok || back.Y >= next.Y {
		t.Fatalf("the next row did not move back up after folding: before %.0f, after %.0f", next.Y, back.Y)
	}
	for _, gone := range []string{
		"启动", tr("查看详情"), tr("日志"),
		tr("详情 · ") + "nginx.service", tr("日志 · ") + "nginx.service",
	} {
		if _, ok := tt.Find(gone); ok {
			t.Errorf("%q survived the fold: %v", gone, tt.Texts())
		}
	}

	// The same panel still fits a 900x600 window, reached by scrolling.
	tt.SetSize(900, 600)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("查看详情"))
	svcPanelClick(t, tt, tr("日志"))
	for _, problem := range systemPaneLayoutProblems(tt, "prod", 900, 600) {
		t.Errorf("900x600: %s", problem)
	}
	for _, label := range []string{
		"启动", tr("查看详情"), tr("日志"),
		tr("详情 · ") + "nginx.service", tr("日志 · ") + "nginx.service",
	} {
		if !systemScrollPage(t, tt, label) {
			t.Errorf("900x600: %q never came into view: %v", label, tt.Texts())
		}
	}
}

// A `systemctl show` that fails says so in the open row's 详情 block — the
// place the answer would have been — and not on the page's error line (which
// is for a read that failed for the whole list). Opening another row drops it
// with the block.
func TestSystemServicesDetailReadErrorShowsInItsBlock(t *testing.T) {
	inner := svcFakeRun(t)
	tb, a, _ := svcApp(t, func(cmd string, tail bool, maxBytes int64) (string, error) {
		if strings.HasPrefix(cmd, "systemctl show ") {
			return "", errors.New("Failed to get properties: Access denied")
		}
		return inner(cmd, tail, maxBytes)
	})
	sp := tb.systemPane
	st := sp.serviceState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	svcPanelClick(t, tt, tr("查看详情"))
	tt.Frame()
	if sp.err != "" {
		t.Fatalf("a per-unit detail failure went to the page's error line: %q", sp.err)
	}
	if !strings.Contains(st.detailErr, "Access denied") {
		t.Fatalf("detailErr = %q, want the host's words", st.detailErr)
	}
	if !tt.HasText(st.detailErr) {
		t.Fatalf("the detail error is not drawn in the 详情 block: %v", tt.Texts())
	}
	if tt.HasText(tr("正在读取 unit 详情…")) {
		t.Fatalf("the block still says it is reading after the read failed: %v", tt.Texts())
	}
	// Opening another row drops the line with the block it belonged to.
	svcOpenRow(t, tt, "cron.service")
	if st.detailErr != "" {
		t.Fatalf("opening another row kept the detail error: %q", st.detailErr)
	}
}

// Switching the open row (or a fresh list read) drops a verb refusal: it
// belonged to the row that asked, and the next row must not inherit it.
func TestSystemServicesArmRefusalGoesWithItsRow(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	svcOpenRow(t, tt, "nginx.service")
	a.armServiceAction(tb, systemd.Restart, "nginx.service", true) // --now on restart: refused
	tt.Frame()
	msg := st.armErr
	if msg == "" || !tt.HasText(msg) {
		t.Fatalf("the refusal of the open row is not drawn: %q %v", msg, tt.Texts())
	}
	svcOpenRow(t, tt, "cron.service")
	if st.armErr != "" || st.armErrFor != "" {
		t.Fatalf("opening another row kept the refusal: %q for %q", st.armErr, st.armErrFor)
	}
	if tt.HasText(msg) {
		t.Fatalf("the refusal is still on screen for another row: %v", tt.Texts())
	}
	// A refresh of the list clears it too.
	svcOpenRow(t, tt, "nginx.service")
	a.armServiceAction(tb, systemd.Restart, "nginx.service", true)
	if st.armErr == "" {
		t.Fatal("expected a refusal to clear")
	}
	a.refreshSystemServices(tb)
	tt.Frame()
	if st.armErr != "" || st.armErrFor != "" {
		t.Fatalf("a refresh kept the refusal: %q for %q", st.armErr, st.armErrFor)
	}
}
