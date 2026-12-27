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

// Selecting a unit reads `systemctl show` and the journal, both read-only.
func TestSystemServicesDetailAndJournal(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()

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
	read := strings.Join(*cmds, "\n")
	if !strings.Contains(read, wantShow) || !strings.Contains(read, wantJournal) {
		t.Fatalf("the show / journal reads did not run:\n%s", read)
	}
	if len(*cmds) != 3 {
		t.Fatalf("commands = %v, want the list plus show plus journal", *cmds)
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
		"日志 · nginx.service", "May 02 09:00:01 prod nginx[1234]: bind() to 0.0.0.0:80 failed",
		"启动", "停止", "重启", "重载", "启用", "禁用", "同时立即生效（--now）",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the detail view: %v", want, tt.Texts())
		}
	}
	if tb.systemPane.err != "" {
		t.Fatalf("err = %q", tb.systemPane.err)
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
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	reads := len(*cmds)

	// 重启 arms the strip; nothing leaves the machine.
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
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
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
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
	// The list (and the open unit) are read again after the write.
	after := (*cmds)[reads:]
	if len(after) < 2 || after[0] != systemd.ListCommand {
		t.Fatalf("the write did not re-read the list: %v", after)
	}
	showCmd, _ := systemd.ShowCommand("nginx.service")
	if !strings.Contains(strings.Join(after, "\n"), showCmd) {
		t.Fatalf("the write did not re-read the selected unit: %v", after)
	}

	// The --now switch decides what enable carries — and the strip shows it.
	if err := tt.Click("同时立即生效（--now）"); err != nil {
		t.Fatalf("click the --now switch: %v", err)
	}
	tt.Frame()
	if !st.now {
		t.Fatalf("the --now switch did not turn on")
	}
	if err := tt.Click("启用"); err != nil {
		t.Fatalf("click 启用: %v", err)
	}
	tt.Frame()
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
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("click 停止: %v", err)
	}
	tt.Frame()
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
	if err := tt.Click("禁用"); err != nil {
		t.Fatalf("click 禁用: %v", err)
	}
	tt.Frame()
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
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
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

// A journalctl failure is shown in the output card with its own message (a
// unit without journal entries exits non-zero on some systemd versions).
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
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	if st.detail["Id"] != "nginx.service" {
		t.Fatalf("detail = %+v (a journal failure must not hide the summary)", st.detail)
	}
	if st.journal != "exit 1: -- No entries --" {
		t.Fatalf("journal = %q, want journalctl's own message", st.journal)
	}
	if !tt.HasText("exit 1: -- No entries --") {
		t.Fatalf("the journal message is not in the output card: %v", tt.Texts())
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
// reason on the pane and leaves nothing armed.
func TestSystemServicesArmRefusesWhatCannotRun(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()
	st.sel = "nginx.service"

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
		if sp.err == "" || !strings.Contains(sp.err, tc.want) {
			t.Errorf("%s: err = %q, want a reason mentioning %q", tc.name, sp.err, tc.want)
		}
		tt.Frame()
		if !tt.HasText(sp.err) {
			t.Errorf("%s: the refusal reason is not on screen: %v", tc.name, tt.Texts())
		}
	}

	// And a valid one still arms.
	a.armServiceAction(tb, systemd.Restart, "nginx.service", false)
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v", st.pending)
	}
	if sp.err != "" {
		t.Fatalf("err = %q after a valid arm", sp.err)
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
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	// Arm a write too, so the confirmation strip is measured as well.
	if err := tt.Click("Restart"); err != nil {
		t.Fatalf("click Restart: %v", err)
	}
	tt.Frame()
	for _, txt := range tt.Texts() {
		for _, r := range txt {
			if r >= 0x4e00 && r <= 0x9fff {
				t.Fatalf("Chinese left in the English 服务 sub view: %q", txt)
			}
		}
	}
	for _, want := range []string{
		"Services", "Details · nginx.service", "Will run: systemctl restart 'nginx.service'",
		"Confirm", "Cancel", "Reload", "Enable", "Disable", "Restart", "Stop", "Start",
		"Description",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing English %q: %v", want, tt.Texts())
		}
	}
}
