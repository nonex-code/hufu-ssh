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
		// 启动 / 停止 / 重启 are the table rows' buttons, 重载 / 启用 / 禁用 the
		// detail card's: the page offers each of the six verbs once.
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

	// 重启 on the unit's own row arms the strip; nothing leaves the machine.
	// The rows repeat the same three verbs, so the button is the one in
	// nginx's row (see svcRowAction), not the first 重启 on the page.
	svcRowAction(t, tt, "nginx.service", "重启")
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
	svcRowAction(t, tt, "nginx.service", "重启")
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
	svcRowAction(t, tt, "nginx.service", "停止")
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
	svcRowAction(t, tt, "nginx.service", "重启")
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
		// The 操作 column and its 更多 button are the container table's words.
		"操作", "更多",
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
	svcRowAction(t, tt, "nginx.service", "Restart")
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

// svcRowAction clicks one unit's own row action. Every row carries the same
// three verbs, so tt.Click(tr("重启")) would always hit whichever row the
// renderer listed first instead of the unit meant. All rows share the column
// layout, so the button's x comes from the first run's button of that label
// and its y from the unit's own name on the same line; the row is not a fixed
// pitch, so the two are read from the frame rather than computed.
func svcRowAction(t *testing.T, tt *ui.Tester, unit, label string) {
	t.Helper()
	cell := svcBox(t, tt, tr("操作"))
	first := svcBox(t, tt, label)
	name, ok := tt.Find(unit)
	if !ok {
		t.Fatalf("%q is not on screen: %v", unit, tt.Texts())
	}
	x := first.X + first.W/2
	if x < cell.X || x > cell.X+cell.W {
		t.Fatalf("the %q button at %.0f is outside the 操作 column %.0f..%.0f",
			label, x, cell.X, cell.X+cell.W)
	}
	tt.ClickAt(x, name.Y+name.H/2)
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

// The page offers each of the six verbs exactly once: 启动 / 停止 / 重启 on the
// unit's row and 重载 / 启用 / 禁用 in the detail card. No verb is repeated in
// both places, and the verbs a row carries never take --now — a row button
// passes now=false, so a --now verb there would silently drop the switch.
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

// The rendered page obeys the same split: one 启动 / 停止 / 重启 / 更多 button per
// row that may be changed (the critical units have none), and one panel holding
// 重载 / 启用 / 禁用 and the --now switch.
func TestSystemServicesPageOffersEachVerbOnce(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	st := tb.systemPane.serviceState()
	// The fixture holds one critical unit (ssh.service) and two ordinary ones,
	// so only the ordinary rows carry buttons.
	ordinary := 0
	for _, s := range st.list {
		if !systemd.IsCritical(s.Unit) {
			ordinary++
		}
	}
	if ordinary == 0 {
		t.Fatal("the fixture has no ordinary unit: the row buttons cannot be counted")
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// One button is two label nodes; each ordinary row carries each row verb.
	for _, verb := range serviceRowVerbs() {
		label := tr(serviceVerbLabels[verb])
		if got, want := svcTextCount(tt, label), 2*ordinary; got != want {
			t.Errorf("%q is drawn %d times in the table, want %d (one button per ordinary row)", label, got, want)
		}
	}
	if got, want := svcTextCount(tt, tr("更多")), 2*ordinary; got != want {
		t.Errorf("更多 is drawn %d times, want one button per ordinary row (%d)", got, want)
	}
	// Before a unit is open, the detail card's verbs are not on the page.
	for _, verb := range serviceDetailVerbs() {
		label := tr(serviceVerbLabels[verb])
		if got := svcTextCount(tt, label); got != 0 {
			t.Errorf("%q is drawn %d times while no unit is open", label, got)
		}
	}
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	for _, verb := range serviceDetailVerbs() {
		label := tr(serviceVerbLabels[verb])
		if got := svcTextCount(tt, label); got != 2 {
			t.Errorf("%q is drawn %d times with a unit open, want one button (%d)", label, got, 2)
		}
	}
	// The row verbs are not repeated in the detail card: still one button per
	// ordinary row and nothing more.
	for _, verb := range serviceRowVerbs() {
		label := tr(serviceVerbLabels[verb])
		if got, want := svcTextCount(tt, label), 2*ordinary; got != want {
			t.Errorf("%q is drawn %d times with a unit open, want %d (the rows only)", label, got, want)
		}
	}
	if got := svcTextCount(tt, tr("同时立即生效（--now）")); got == 0 {
		t.Error("the --now switch is missing from the detail card")
	}
}

// 停止 is the destructive verb of a row and is painted as one: its button
// carries the theme's danger colour while 启动 beside it does not. 禁用 in the
// detail card is the other destructive verb and is painted the same way.
func TestSystemServicesRowActionDangerStyleIsRed(t *testing.T) {
	_, a, _ := svcApp(t, svcFakeRun(t))
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	start := svcBox(t, tt, tr("启动"))
	stop := svcBox(t, tt, tr("停止"))
	if !svcEdgeIsRed(tt, stop) {
		t.Errorf("the 停止 row button carries no danger colour: %+v", stop)
	}
	if svcEdgeIsRed(tt, start) {
		t.Errorf("the 启动 row button is painted in the danger colour too: %+v", start)
	}
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	disable := svcBox(t, tt, tr("禁用"))
	if !svcEdgeIsRed(tt, disable) {
		t.Errorf("the 禁用 button of the detail card carries no danger colour: %+v", disable)
	}
	reload := svcBox(t, tt, tr("重载"))
	if svcEdgeIsRed(tt, reload) {
		t.Errorf("the 重载 button is painted in the danger colour too: %+v", reload)
	}
}

// A row's buttons belong to that row: the click arms the confirmation strip
// with this unit's exact command, nothing is written before 确认, the unit that
// is open below the table is not changed, and a row verb never carries --now
// whatever the --now switch says.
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
	// Every row carries the three verbs and the way into its detail card.
	for _, label := range []string{tr("启动"), tr("停止"), tr("重启"), tr("更多")} {
		if r := svcBox(t, tt, label); r.W < 20 || r.H < 10 {
			t.Fatalf("row action %q has no real box: %+v", label, r)
		}
	}

	// Nothing is selected: the row button still arms its own unit, and it
	// reads nothing more than the list.
	reads := len(*cmds)
	svcRowAction(t, tt, "cron.service", tr("重启"))
	if st.pending == nil || st.pending.cmd != "systemctl restart 'cron.service'" {
		t.Fatalf("pending = %+v, want the quoted restart of cron.service", st.pending)
	}
	if st.pending.verb != systemd.Restart || st.pending.unit != "cron.service" {
		t.Fatalf("pending = %+v, want restart of cron.service", st.pending)
	}
	if st.sel != "" {
		t.Fatalf("sel = %q after a row action, want nothing opened", st.sel)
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
	// and says what ran — even though no unit's detail card is open.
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
	if st.sel != "" {
		t.Fatalf("sel = %q after the write, want nothing opened", st.sel)
	}

	// 取消 drops what the row armed and still sends nothing. nginx is an
	// ordinary unit: ssh.service is critical and has no row button at all.
	writes := len(wrote)
	svcRowAction(t, tt, "nginx.service", tr("停止"))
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

	// With a unit open, a row action of another unit arms that other unit's
	// command and leaves the open one where it is.
	if err := tt.Click("ssh.service"); err != nil {
		t.Fatalf("click ssh.service: %v", err)
	}
	tt.Frame()
	if st.sel != "ssh.service" {
		t.Fatalf("sel = %q, want ssh.service", st.sel)
	}
	reads = len(*cmds)
	svcRowAction(t, tt, "cron.service", tr("停止"))
	if st.pending == nil || st.pending.cmd != "systemctl stop 'cron.service'" {
		t.Fatalf("pending = %+v, want the quoted stop of cron.service", st.pending)
	}
	if st.sel != "ssh.service" {
		t.Fatalf("sel = %q: a row action changed the open unit", st.sel)
	}
	if len(*cmds) != reads {
		t.Fatalf("a row action read the host: %v", (*cmds)[reads:])
	}
	if err := tt.Click(tr("确认")); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != writes+1 || wrote[writes] != "systemctl stop 'cron.service'" || !approvals[writes] {
		t.Fatalf("wrote = %v approvals = %v", wrote, approvals)
	}
	// The list and the open unit are read again, and the detail card says
	// what ran.
	if !strings.HasPrefix((*cmds)[reads], systemd.ListCommand) {
		t.Fatalf("the write did not re-read the list: %v", (*cmds)[reads:])
	}
	showCmd, _ := systemd.ShowCommand("ssh.service")
	if !strings.Contains(strings.Join((*cmds)[reads:], "\n"), showCmd) {
		t.Fatalf("the write did not re-read the open unit: %v", (*cmds)[reads:])
	}
	if want := "已执行：systemctl stop 'cron.service'"; !tt.HasText(want) {
		t.Fatalf("the detail card does not say what ran (%q): %v", want, tt.Texts())
	}

	// 更多 opens that unit's detail and journal; it arms nothing.
	svcRowAction(t, tt, "nginx.service", tr("更多"))
	if st.sel != "nginx.service" {
		t.Fatalf("sel = %q after 更多, want nginx.service", st.sel)
	}
	showNginx, _ := systemd.ShowCommand("nginx.service")
	if !strings.Contains(strings.Join(*cmds, "\n"), showNginx) {
		t.Fatalf("更多 did not read the unit's detail: %v", *cmds)
	}
	if st.pending != nil {
		t.Fatalf("更多 armed an action of its own: %+v", st.pending)
	}

	// --now is carried by 启用 / 禁用 only: a row verb never gets it, even
	// with the switch on.
	if err := tt.Click(tr("同时立即生效（--now）")); err != nil {
		t.Fatalf("click the --now switch: %v", err)
	}
	tt.Frame()
	if !st.now {
		t.Fatal("the --now switch did not turn on")
	}
	for _, verb := range serviceRowVerbs() {
		svcRowAction(t, tt, "cron.service", tr(serviceVerbLabels[verb]))
		if st.pending == nil {
			t.Fatalf("%s on the row did not arm", verb)
		}
		if st.pending.now || strings.Contains(st.pending.cmd, "--now") {
			t.Fatalf("%s carried --now: %+v", verb, st.pending)
		}
		if want := "systemctl " + string(verb) + " 'cron.service'"; st.pending.cmd != want {
			t.Fatalf("%s pending = %q, want %q", verb, st.pending.cmd, want)
		}
	}
	// The strip of a row action is the same one the detail card uses: the
	// armed command and who it belongs to are on it.
	if bars := a.serviceConfirms(tb); len(bars) != 1 || bars[0].cmd != st.pending.cmd {
		t.Fatalf("confirmation bars = %+v, want the armed row command", bars)
	}
}

// The 操作 column lines up with the row's buttons at every window size and in
// both languages, the buttons keep a usable width, and the columns that must
// survive the narrow window do: the unit name, the description and the detail
// card's own three verbs. Nothing overlaps and nothing runs out of the window
// or past the page padding.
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

				actions := svcBox(t, tt, tr("操作"))
				if actions.W != svcActionsW {
					t.Errorf("the 操作 column is %.0f wide, want svcActionsW (%.0f)", actions.W, svcActionsW)
				}
				labels := []string{}
				for _, verb := range serviceRowVerbs() {
					labels = append(labels, tr(serviceVerbLabels[verb]))
				}
				labels = append(labels, tr("更多"))
				if first := svcBox(t, tt, labels[0]); first.X != actions.X {
					t.Errorf("the row's actions start at %.0f, their column at %.0f", first.X, actions.X)
				}
				var prev ui.Rect
				for i, label := range labels {
					r := svcBox(t, tt, label)
					if r.W < 20 {
						t.Errorf("%q is squeezed to %.0fpx wide at %dx%d", label, r.W, sz.w, sz.h)
					}
					if r.X < actions.X-1 || r.X+r.W > actions.X+actions.W+1 {
						t.Errorf("%q at %.0f..%.0f is outside the 操作 column %.0f..%.0f",
							label, r.X, r.X+r.W, actions.X, actions.X+actions.W)
					}
					if i > 0 && r.X < prev.X+prev.W {
						t.Errorf("%q at %.0f overlaps the button before it, which ends at %.0f",
							label, r.X, prev.X+prev.W)
					}
					prev = r
				}

				// The unit name keeps its column, the description keeps its
				// own width, and neither runs into the 操作 column.
				unit := svcBox(t, tt, "nginx.service")
				if unit.W < 120 {
					t.Errorf("the unit column collapsed: nginx.service is %.0f wide at %dx%d", unit.W, sz.w, sz.h)
				}
				desc := svcBox(t, tt, "A high performance web server and a reverse proxy server")
				if desc.W < 40 {
					t.Errorf("the description column is squeezed to %.0fpx at %dx%d", desc.W, sz.w, sz.h)
				}
				if desc.X+desc.W > actions.X+1 {
					t.Errorf("the description ends at %.0f, past the 操作 column at %.0f",
						desc.X+desc.W, actions.X)
				}

				// Every other header lines up with its cells.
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
				// past the page padding.
				for _, problem := range systemPaneLayoutProblems(tt, "prod", sz.w, sz.h) {
					t.Errorf("%dx%d: %s", sz.w, sz.h, problem)
				}
				checkPageInsideWindow(t, tt, sz.w, sz.h)

				// With a unit open, the detail card holds the other three
				// verbs in one row, and the page still fits.
				if err := tt.Click("nginx.service"); err != nil {
					t.Fatalf("click nginx.service: %v", err)
				}
				tt.Frame()
				var detail []ui.Rect
				for _, verb := range serviceDetailVerbs() {
					r := svcBox(t, tt, tr(serviceVerbLabels[verb]))
					if r.W < 20 {
						t.Errorf("the detail card's %s is squeezed to %.0fpx wide", verb, r.W)
					}
					detail = append(detail, r)
				}
				for i := 1; i < len(detail); i++ {
					if detail[i].Y != detail[0].Y {
						t.Errorf("the detail card's verbs are not on one line: %+v", detail)
					}
					if detail[i].X < detail[i-1].X+detail[i-1].W {
						t.Errorf("the detail card's verbs overlap: %+v", detail)
					}
				}
				if now := svcBox(t, tt, tr("同时立即生效（--now）")); now.X < 0 || now.X+now.W > float32(sz.w)-gapWide+1 {
					t.Errorf("the --now switch runs past the page padding: %+v in a %d wide window", now, sz.w)
				}
				for _, problem := range systemPaneLayoutProblems(tt, "prod", sz.w, sz.h) {
					t.Errorf("%dx%d with a unit open: %s", sz.w, sz.h, problem)
				}
			})
		}
	}
}

// ── critical system services ─────────────────────────────────────────────────

// svcSameLine reports whether two boxes are drawn on the same row of the table.
func svcSameLine(a, b ui.Rect) bool {
	return a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// The critical units of the fixture (ssh.service) carry no action button at
// all: the cell says why instead, and the buttons of the ordinary rows stay on
// their own rows.
func TestSystemServicesCriticalUnitHasNoRowActions(t *testing.T) {
	tb, a, _ := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	st := tb.systemPane.serviceState()
	if !systemd.IsCritical("ssh.service") {
		t.Fatal("the fixture's ssh.service must be a critical unit for this case")
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	ssh := svcBox(t, tt, "ssh.service")
	why := svcBox(t, tt, tr("关键系统服务"))
	if !svcSameLine(ssh, why) {
		t.Fatalf("the reason at %+v is not on ssh.service's line %+v", why, ssh)
	}
	if why.X < svcBox(t, tt, tr("操作")).X-1 || why.X+why.W > svcBox(t, tt, tr("操作")).X+svcActionsW+1 {
		t.Errorf("the reason at %.0f..%.0f is outside the 操作 column", why.X, why.X+why.W)
	}
	labels := []string{tr("更多")}
	for _, verb := range serviceRowVerbs() {
		labels = append(labels, tr(serviceVerbLabels[verb]))
	}
	for _, label := range labels {
		r := svcBox(t, tt, label)
		if svcSameLine(r, ssh) {
			t.Errorf("the critical row ssh.service still has a %q button on its line: %+v vs %+v", label, r, ssh)
		}
		if !svcSameLine(r, svcBox(t, tt, "nginx.service")) && !svcSameLine(r, svcBox(t, tt, "cron.service")) {
			t.Errorf("the %q button at %+v belongs to no ordinary row", label, r)
		}
	}
	// The ordinary rows keep their buttons: one per ordinary row, found by the
	// y of the row it belongs to.
	for _, unit := range []string{"nginx.service", "cron.service"} {
		name := svcBox(t, tt, unit)
		if svcSameLine(name, why) {
			t.Errorf("the reason was drawn on %s's line too", unit)
		}
	}
	if st.sel != "" {
		t.Fatalf("sel = %q, want nothing opened by the rendering alone", st.sel)
	}
}

// The arm refuses a critical unit on its own: even with no button to click, a
// caller that reaches armServiceAction cannot arm it, the reason is on screen
// in the operator's language, and nothing is ever written.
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
			if sp.err == "" || !strings.Contains(sp.err, tr("关键系统服务不在此处操作，请在终端自行处理")) {
				t.Fatalf("%s %s: err = %q, want the critical-service reason", verb, unit, sp.err)
			}
			if !strings.Contains(sp.err, unit) {
				t.Errorf("%s %s: err = %q, want it to name the unit", verb, unit, sp.err)
			}
		}
	}
	tt.Frame()
	if !tt.HasText(tr("关键系统服务不在此处操作，请在终端自行处理")) {
		t.Fatalf("the refusal is not on screen: %v", tt.Texts())
	}

	// An ordinary unit still arms right after: the refusal is about the unit,
	// not about the view.
	a.armServiceAction(tb, systemd.Restart, "nginx.service", false)
	if st.pending == nil || st.pending.cmd != "systemctl restart 'nginx.service'" {
		t.Fatalf("pending = %+v, want the ordinary unit's restart", st.pending)
	}
	if sp.err != "" {
		t.Fatalf("err = %q after an ordinary arm", sp.err)
	}
}

// Opening a critical unit's panel shows its summary and journal (both reads)
// and says why it cannot be changed: no verb, no --now switch, nothing armed,
// nothing written.
func TestSystemServicesCriticalPanelIsReadOnly(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	reads := len(*cmds)
	if err := tt.Click("ssh.service"); err != nil {
		t.Fatalf("click ssh.service: %v", err)
	}
	tt.Frame()
	if st.sel != "ssh.service" {
		t.Fatalf("sel = %q, want ssh.service", st.sel)
	}
	showCmd, _ := systemd.ShowCommand("ssh.service")
	journalCmd, _ := systemd.JournalCommand("ssh.service")
	got := strings.Join((*cmds)[reads:], "\n")
	if len(*cmds) != reads+2 || !strings.Contains(got, showCmd) || !strings.Contains(got, journalCmd) {
		t.Fatalf("opening the panel did not read show + journal only: %v", (*cmds)[reads:])
	}
	for _, want := range []string{
		tr("详情 · ") + "ssh.service", tr("关键系统服务不在此处操作，请在终端自行处理"),
		tr("日志 · ") + "ssh.service",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the critical unit's panel: %v", want, tt.Texts())
		}
	}
	for _, verb := range serviceDetailVerbs() {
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

	// The panel fits the narrow window too, with the reason on the row.
	tt2 := ui.NewTester(a.view, 780, 600)
	tt2.Frame()
	for _, problem := range systemPaneLayoutProblems(tt2, "prod", 780, 600) {
		t.Errorf("780x600: %s", problem)
	}
}

// ── the panel toggles open and closed ───────────────────────────────────────

// 更多 (and the unit's own name) opens the unit's panel, and a second click on
// the same place closes it again: the operator asked for "点一下展开，再点一下
// 关闭". Both directions read and write nothing beyond the read of the unit's
// own summary and journal, and one unit is open at a time.
func TestSystemServicesPanelTogglesOpenAndClosed(t *testing.T) {
	tb, a, cmds := svcApp(t, svcFakeRun(t))
	svcNoWrite(t, tb)
	sp := tb.systemPane
	st := sp.serviceState()

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	hint := tr("点表格里的 unit 查看详情和最近日志")
	if !tt.HasText(hint) {
		t.Fatalf("the closed page lost its hint: %v", tt.Texts())
	}
	if tt.HasText(tr("详情 · ")+"nginx.service") || tt.HasText(tr("日志 · ")+"nginx.service") {
		t.Fatalf("a panel is open before anything was clicked: %v", tt.Texts())
	}

	// 1. One click opens it: the summary and the journal are read (read-only).
	reads := len(*cmds)
	svcRowAction(t, tt, "nginx.service", tr("更多"))
	if st.sel != "nginx.service" {
		t.Fatalf("sel = %q after 更多, want nginx.service", st.sel)
	}
	showCmd, _ := systemd.ShowCommand("nginx.service")
	journalCmd, _ := systemd.JournalCommand("nginx.service")
	got := strings.Join((*cmds)[reads:], "\n")
	if len(*cmds) != reads+2 || !strings.Contains(got, showCmd) || !strings.Contains(got, journalCmd) {
		t.Fatalf("opening the panel did not read show + journal only: %v", (*cmds)[reads:])
	}
	if !tt.HasText(tr("详情 · ") + "nginx.service") {
		t.Fatalf("the panel did not open: %v", tt.Texts())
	}
	if !tt.HasText(tr("日志 · ") + "nginx.service") {
		t.Fatalf("the journal card did not open with the panel: %v", tt.Texts())
	}
	if tt.HasText(hint) {
		t.Fatalf("the hint card is still on the page under an open panel: %v", tt.Texts())
	}

	// 2. A second click on the same button closes it: the panel, its journal
	// and its summary leave the page, and no read or write is sent.
	gen := st.detailGen
	svcRowAction(t, tt, "nginx.service", tr("更多"))
	if st.sel != "" || st.detail != nil || st.journal != "" {
		t.Fatalf("closing left state behind: sel=%q detail=%v journal=%q", st.sel, st.detail, st.journal)
	}
	if st.detailGen == gen {
		t.Error("closing did not bump detailGen: an answer still in flight would reopen the panel")
	}
	if len(*cmds) != reads+2 {
		t.Fatalf("closing read the host: %v", (*cmds)[reads+2:])
	}
	for _, gone := range []string{tr("详情 · ") + "nginx.service", tr("日志 · ") + "nginx.service", "ActiveState"} {
		if tt.HasText(gone) {
			t.Errorf("%q is still on the page after closing the panel: %v", gone, tt.Texts())
		}
	}
	if !tt.HasText(hint) {
		t.Fatalf("the hint did not come back after closing: %v", tt.Texts())
	}

	// 3. The unit's name is the same toggle: a click opens, a second closes.
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service: %v", err)
	}
	tt.Frame()
	if st.sel != "nginx.service" || !tt.HasText(tr("详情 · ")+"nginx.service") {
		t.Fatalf("the name click did not open the panel: sel=%q", st.sel)
	}
	if err := tt.Click("nginx.service"); err != nil {
		t.Fatalf("click nginx.service again: %v", err)
	}
	tt.Frame()
	if st.sel != "" || tt.HasText(tr("详情 · ")+"nginx.service") {
		t.Fatalf("the second name click did not close the panel: sel=%q", st.sel)
	}

	// 4. One panel at a time: opening another unit replaces the open one, and
	// the page draws exactly one summary and one journal.
	svcRowAction(t, tt, "nginx.service", tr("更多"))
	svcRowAction(t, tt, "cron.service", tr("更多"))
	if st.sel != "cron.service" {
		t.Fatalf("sel = %q, want cron.service", st.sel)
	}
	if tt.HasText(tr("详情 · ") + "nginx.service") {
		t.Fatalf("the first unit's panel is still on the page: %v", tt.Texts())
	}
	if !tt.HasText(tr("详情 · ")+"cron.service") || !tt.HasText(tr("日志 · ")+"cron.service") {
		t.Fatalf("the second unit's panel is missing: %v", tt.Texts())
	}
	headers := 0
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, tr("详情 · ")) {
			headers++
		}
	}
	if headers != 1 {
		t.Errorf("the page draws %d panels, want exactly one", headers)
	}
	// 5. Closing the second one leaves the page closed again.
	svcRowAction(t, tt, "cron.service", tr("更多"))
	if st.sel != "" || tt.HasText(tr("详情 · ")+"cron.service") {
		t.Fatalf("the second unit's panel did not close: sel=%q", st.sel)
	}
}
