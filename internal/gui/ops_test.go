package gui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// opsFactsGolden is one complete collector answer (the shape facts.Parse reads
// from a Debian/Ubuntu host): root can log in and passwords are allowed, so the
// baseline pack has something to fail on.
const opsFactsGolden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8.0-45-generic
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1 Ubuntu-3ubuntu13.5, OpenSSL 3.0.13 30 Jan 2024
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
passwordauthentication yes
maxauthenticationtries 6
## hufu-facts:sshd-files
644 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1-3ubuntu13.5
## hufu-facts:reboot
/var/run/reboot-required
rc=1
## hufu-facts:users
empty:guest
%deploy ALL=(ALL) NOPASSWD: /bin/systemctl restart nginx
## hufu-facts:audit
auditd=active
rsyslog=active
systemd-journald=active
NTPSynchronized=yes
## hufu-facts:listen
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*
## hufu-facts:firewall
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
## hufu-facts:end
`

// opsHome points the facts cache and the policy/runbook directories at a temp
// directory, so a test never reads or writes the developer's home.
func opsHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	return dir
}

func opsTab() *terminalTab {
	return &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
}

func opsApp(tb *terminalTab) *App {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

// stubOpsCall replaces the daemon with a canned answer and records every
// request, so a test can assert what would have been sent (and with which
// RequireApproval).
func stubOpsCall(a *App, answer func(proto.Request) opsResult) *[]proto.Request {
	st := a.ensureOps()
	seen := &[]proto.Request{}
	st.hooks = &opsHooks{call: func(_ context.Context, req proto.Request) opsResult {
		*seen = append(*seen, req)
		if answer == nil {
			return opsResult{}
		}
		return answer(req)
	}}
	return seen
}

// opsAnswerFacts answers the collection script with the golden output and every
// other command with ok, the way a live host would.
func opsAnswerFacts(req proto.Request) opsResult {
	if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
		return opsResult{stdout: opsFactsGolden}
	}
	return opsResult{stdout: "ok\n"}
}

// #37: 运维 is a window of its own, opened from the title bar menu's tool
// group. The session toolbar has no sixth mode button any more, the tab has no
// 运维 pane to switch to, and the window opens on the host of the session in
// front.
func TestOpsWindowOpensFromTheTitleBarMenu(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.showTerminal(tb)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()

	// The button reads 运维, exactly once in the window: on the menu row.
	n := 0
	for _, txt := range tt.Texts() {
		if txt == tr("运维") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("运维 appears %d times in the window, want 1 (the title bar button): %v", n, tt.Texts())
	}
	r, ok := tt.Find("运维")
	if !ok {
		t.Fatalf("no 运维 button in the title bar menu: %v", tt.Texts())
	}
	if r.Y+r.H > titleBarH {
		t.Fatalf("the 运维 button is at y=%.0f..%.0f, not on the menu row (%.0f)", r.Y, r.Y+r.H, titleBarH)
	}
	// The session toolbar still has its five modes; 运维 is not one of them.
	for _, mode := range []string{"终端", "文件", "转发", "详情", "容器"} {
		if _, ok := tt.Find(mode); !ok {
			t.Fatalf("the session toolbar lost %q: %v", mode, tt.Texts())
		}
	}

	// A click opens the window on the active tab's host and leaves the tab
	// showing its terminal: 运维 is not a pane of the tab any more.
	if err := tt.Click("运维"); err != nil {
		t.Fatalf("click 运维: %v", err)
	}
	tt.Frame()
	if a.ops == nil || !a.ops.open {
		t.Fatal("clicking the title bar 运维 button did not open the window")
	}
	if a.ops.host != "prod" {
		t.Fatalf("the window opened on host %q, want the active tab's prod", a.ops.host)
	}
	if a.opsWin != nil {
		t.Fatal("headless must not create an ops window")
	}
	if tb.mode() != modeTerminal {
		t.Fatalf("the click switched the tab to %v: 运维 is not a tab pane", tb.mode())
	}
	// The other panes keep working and are unaffected by the open window.
	for name, show := range map[string]func(*terminalTab){
		"monitor":  a.showMonitor,
		"forward":  a.showForward,
		"files":    a.showFiles,
		"terminal": a.showTerminal,
	} {
		show(tb)
		if a.ops == nil || !a.ops.open {
			t.Fatalf("show%s closed the ops window", name)
		}
	}
}

// A window of its own: the toolbar button is gone for a local shell tab too,
// and the window still opens there (on the first configured host, since a
// local shell has none).
func TestOpsWindowOpensWithoutARemoteSession(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	sh := localshell.Shell{Key: "cmd", Label: "命令提示符 (cmd)"}
	lt := &terminalTab{
		id: 1, host: sh.Label, label: sh.Label, status: tabLive,
		forwardPane: newForwardPane(), localShell: &sh,
	}
	a.tabs = []*terminalTab{lt}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if err := tt.Click("运维"); err != nil {
		t.Fatalf("click 运维 from a local shell tab: %v", err)
	}
	tt.Frame()
	if a.ops == nil || !a.ops.open || a.ops.host != "prod" {
		t.Fatalf("ops window state = %+v, want open on the first configured host", a.ops)
	}
	// The local shell's toolbar only offers the terminal; 运维 did not appear
	// in it.
	if lt.mode() != modeTerminal {
		t.Fatalf("the local tab switched to %v", lt.mode())
	}
}

// The 事实 tab: the empty state first, then the collected snapshot's key rows,
// and the same snapshot read back from the cache without touching the host.
func TestOpsFactsTabCollectsAndReadsTheCache(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabFacts

	tt := ui.NewTester(a.opsWindowView, 1100, 700)
	if !tt.HasText("还没有这台主机的事实快照") {
		t.Fatalf("facts empty state missing: %v", tt.Texts())
	}

	a.collectFacts()
	if len(*seen) != 1 {
		t.Fatalf("collect sent %d requests, want 1", len(*seen))
	}
	req := (*seen)[0]
	if req.Op != proto.OpExec || req.Source != proto.SourceGUI || req.Tool != "ops_facts" {
		t.Fatalf("collect request = %+v", req)
	}
	if len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
		t.Fatalf("collect command = %v", req.Command)
	}
	if req.RequireApproval {
		t.Fatal("collecting facts is read-only and must not ask for approval")
	}
	op := a.ops
	if op.facts == nil || op.factsFromCache {
		t.Fatalf("facts = %v fromCache = %v", op.facts != nil, op.factsFromCache)
	}
	if op.err != "" {
		t.Fatalf("err = %q", op.err)
	}

	tt.Frame()
	for _, want := range []string{
		"ubuntu 24.04",
		"6.8.0-45-generic x86_64",
		"OpenSSH_9.6p1",
		"1 个：guest",
		"NTP 已同步",
		"采集于 ",
	} {
		if !tt.HasText(want) {
			t.Fatalf("facts row %q missing: %v", want, tt.Texts())
		}
	}

	// The cache file is what makes the offline rerun possible.
	cached, err := facts.Load("prod")
	if err != nil {
		t.Fatalf("facts cache was not written: %v", err)
	}
	if cached.OS.ID != "ubuntu" || cached.OS.Kernel != "6.8.0-45-generic" {
		t.Fatalf("cached snapshot = %+v", cached.OS)
	}

	// A fresh tab reads the snapshot from the cache and says so.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	seen2 := stubOpsCall(a2, nil)
	a2.openOps()
	if a2.ops.facts == nil || !a2.ops.factsFromCache {
		t.Fatal("showOps did not load the cached snapshot")
	}
	if len(*seen2) != 0 {
		t.Fatalf("opening the pane touched the host: %+v", *seen2)
	}
	a2.ops.tab = opsTabFacts
	tt2 := ui.NewTester(a2.opsWindowView, 1100, 700)
	if !tt2.HasText("来自缓存") {
		t.Fatalf("cached snapshot is not marked: %v", tt2.Texts())
	}
}

// One click goes from the host to findings; the cached path evaluates without
// any request at all, and a host with neither a snapshot nor a cache says what
// to do instead of failing silently.
func TestOpsChecksRunsAndRerunsOffline(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	a.ops.tab = opsTabChecks

	// Nothing picked yet: the pane says so and sends nothing.
	a.runChecks(true)
	if len(*seen) != 0 || a.ops.err == "" {
		t.Fatalf("runChecks without a target sent %d requests, err = %q", len(*seen), a.ops.err)
	}

	a.opsSelectTarget("ssh-baseline", false)
	a.runChecks(true)
	if len(*seen) != 1 {
		t.Fatalf("collect-and-check sent %d requests, want 1", len(*seen))
	}
	op := a.ops
	if op.counts == nil || len(op.findings) == 0 {
		t.Fatalf("no findings: counts = %v", op.counts)
	}
	if op.findingsCache {
		t.Fatal("the findings of a fresh collection are not from the cache")
	}
	failed := false
	for _, f := range op.findings {
		if f.Result == checks.Fail && f.ID == "ssh.no-root-login" {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("the baseline pack found no FAIL for the root login: %+v", op.findings)
	}

	tt := ui.NewTester(a.opsWindowView, 1100, 700)
	for _, want := range []string{"FAIL", "ssh.no-root-login", opsCountsText(*op.counts), "策略：ssh-baseline"} {
		if !tt.HasText(want) {
			t.Fatalf("findings view is missing %q: %v", want, tt.Texts())
		}
	}

	// The offline rerun: a fresh tab, the facts file on disk, no request.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	seen2 := stubOpsCall(a2, nil)
	a2.openOps()
	a2.ops.tab = opsTabChecks
	a2.opsSelectTarget("ssh-baseline", false)
	a2.runChecks(false)
	if len(*seen2) != 0 {
		t.Fatalf("the cached rerun touched the host: %+v", *seen2)
	}
	if !a2.ops.findingsCache || a2.ops.findingsFor != "ssh-baseline" {
		t.Fatalf("cached rerun = cache %v for %q", a2.ops.findingsCache, a2.ops.findingsFor)
	}
	if a2.ops.counts == nil || a2.ops.counts.Fail == 0 {
		t.Fatalf("cached rerun counts = %v", a2.ops.counts)
	}
	a2.ops.tab = opsTabChecks
	tt2 := ui.NewTester(a2.opsWindowView, 1100, 700)
	if !tt2.HasText("基于缓存事实") {
		t.Fatalf("cached rerun is not marked: %v", tt2.Texts())
	}

	// A profile runs more than one pack.
	a2.opsSelectTarget("dengbao-l3", true)
	a2.runChecks(false)
	if a2.ops.findingsFor != "dengbao-l3" || len(a2.ops.findings) == 0 {
		t.Fatalf("profile run = %q, %d findings", a2.ops.findingsFor, len(a2.ops.findings))
	}
	packOnly := a.ops.counts
	if got := a2.ops.counts; got.Pass+got.Fail+got.Warn+got.Skip <= packOnly.Pass+packOnly.Fail+packOnly.Warn+packOnly.Skip {
		t.Fatalf("profile counts %v are not bigger than the single pack %v", *got, *packOnly)
	}

	// No snapshot and no cache: an instruction, not a silent no-op.
	tb3 := opsTab()
	a3 := opsApp(tb3)
	stubOpsCall(a3, nil)
	// Point the cache lookup at an empty home so tb3 really has no cache.
	empty := t.TempDir()
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	a3.openOps()
	a3.opsSelectTarget("ssh-baseline", false)
	a3.runChecks(false)
	if !strings.Contains(a3.ops.err, "事实缓存") {
		t.Fatalf("err = %q, want a hint about the missing cache", a3.ops.err)
	}
}

// The safe flow: pick a wrapper, its schema becomes the form, Plan builds the
// plan and runs only the read-only guard, 确认 sends the real script with
// RequireApproval and the approval verdict is shown.
func TestOpsSafePlanThenConfirm(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
	})
	a.openOps()
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	op := a.ops
	if op.safeSel != "ssh_safe_write" || len(op.fields) == 0 {
		t.Fatalf("fields = %+v", op.fields)
	}
	// The pane owns host/confirm/dry_run: the form must not offer them.
	for _, f := range op.fields {
		if f.name == "host" || f.name == "confirm" || f.name == "dry_run" {
			t.Fatalf("the form offers %q, which the pane owns", f.name)
		}
	}
	for i := range op.fields {
		switch op.fields[i].name {
		case "path":
			op.fields[i].value = "/etc/motd"
		case "content":
			op.fields[i].value = "welcome\n"
		}
	}

	// Missing a required argument: the builder refuses before anything is sent.
	// Clear the path field first so the form really is incomplete.
	for i := range op.fields {
		if op.fields[i].name == "path" {
			op.fields[i].value = ""
		}
	}
	a.opsSafePlan()
	if len(*seen) != 0 {
		t.Fatalf("an incomplete form still reached the host: %+v", *seen)
	}
	if op.err == "" || op.plan != nil {
		t.Fatalf("err = %q plan = %v", op.err, op.plan != nil)
	}
	for i := range op.fields {
		if op.fields[i].name == "path" {
			op.fields[i].value = "/etc/motd"
		}
	}

	// Fill the form and plan: one read-only guard request, no approval.
	a.opsSafePlan()
	if op.err != "" {
		t.Fatalf("plan err = %q", op.err)
	}
	if op.plan == nil || len(op.plan.Plan) == 0 || op.plan.Real == "" {
		t.Fatal("the plan has nothing to show")
	}
	if len(*seen) != 1 {
		t.Fatalf("plan sent %d requests, want 1 (the guard)", len(*seen))
	}
	guard := (*seen)[0]
	if guard.RequireApproval {
		t.Fatal("the read-only guard must not ask for approval")
	}
	if guard.Tool != "ssh_safe_write" || guard.Source != proto.SourceGUI || guard.Host != "prod" {
		t.Fatalf("guard request = %+v", guard)
	}
	if !strings.HasPrefix(guard.Command[0], safeops.LinuxGuard) {
		t.Fatalf("the guard script lost its Linux prefix: %q", guard.Command[0])
	}
	if guard.Command[0] == opsRealScript(op.plan) {
		t.Fatal("the plan request carried the changing script")
	}

	tt := ui.NewTester(a.opsWindowView, 1100, 1600)
	for _, want := range []string{"计划（Plan）", "会改什么", "影响", "怎么回滚", "只读预检（guard）"} {
		if !tt.HasText(want) {
			t.Fatalf("plan view is missing %q: %v", want, tt.Texts())
		}
	}
	// The raw plan lines and the guard output stay folded until asked for.
	if tt.HasText("guard ok") {
		t.Fatal("the raw guard output should be folded under 原始输出")
	}
	if err := tt.Click("技术细节"); err != nil {
		t.Fatalf("open 技术细节: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"备份", "回滚"} {
		if !tt.HasText(want) {
			t.Fatalf("technical details are missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("原始输出"); err != nil {
		t.Fatalf("open 原始输出: %v", err)
	}
	tt.Frame()
	if !tt.HasText("guard ok") {
		t.Fatalf("the raw guard output is not shown: %v", tt.Texts())
	}

	// Nothing is sent until 确认, and 确认 carries RequireApproval.
	a.opsSafeAskReal()
	if len(*seen) != 1 {
		t.Fatal("arming the confirmation sent a request")
	}
	if !op.awaitConfirm {
		t.Fatal("awaitConfirm is not set")
	}
	tt.Frame()
	wantPrompt := "确认对 prod（10.0.0.5）执行「写入 /etc/motd」？"
	if !tt.HasText(wantPrompt) {
		t.Fatalf("confirm strip is missing %q: %v", wantPrompt, tt.Texts())
	}
	a.opsSafeExecute()
	if len(*seen) != 2 {
		t.Fatalf("execute sent %d requests, want 2", len(*seen))
	}
	real := (*seen)[1]
	if !real.RequireApproval {
		t.Fatal("the real run must carry RequireApproval")
	}
	if op.plan == nil || !strings.Contains(real.Command[0], op.plan.Real) {
		t.Fatalf("the real script is not the plan's: %q", real.Command[0])
	}
	if op.safeApproval != "approved" {
		t.Fatalf("approval = %q", op.safeApproval)
	}
	if op.awaitConfirm {
		t.Fatal("the confirmation strip must close after the run")
	}
	tt.Frame()
	for _, want := range []string{"执行结果", "审批", "approved", "wrote /etc/motd"} {
		if !tt.HasText(want) {
			t.Fatalf("result view is missing %q: %v", want, tt.Texts())
		}
	}
}

// Review B1: with a guard in flight a second chip click is ignored, so the
// pane's selection cannot change under a job that started with the old one (the
// guard also takes tool/host from the main thread before it is spawned).
func TestOpsSelectSafeIgnoresAClickWhileBusy(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, nil)
	a.openOps()
	a.opsSelectSafe("ssh_safe_write")
	op := a.ops
	op.busy = true
	a.opsSelectSafe("ssh_safe_rm")
	if op.safeSel != "ssh_safe_write" {
		t.Fatalf("a click while busy switched the tool to %q", op.safeSel)
	}
	op.busy = false
	a.opsSelectSafe("ssh_safe_rm")
	if op.safeSel != "ssh_safe_rm" || len(op.fields) == 0 {
		t.Fatalf("after busy: safeSel = %q, %d fields", op.safeSel, len(op.fields))
	}
}

// opsSetField is the form edit a human makes: the TextInput binds &f.value, so
// a test writes the same field the view renders.
func opsSetField(a *App, name, value string) bool {
	st := a.ensureOps()
	for i := range st.fields {
		if st.fields[i].name == name {
			st.fields[i].value = value
			return true
		}
	}
	return false
}

// Review S1: a plan belongs to the arguments it was built from. Editing the
// form drops the stale plan (the view forbids showing one) and 确认 refuses to
// run the old plan until Plan is built again.
func TestOpsSafePlanIsDroppedWhenTheFormChanges(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote\n", approval: "approved"}
	})
	a.openOps()
	a.ops.tab = opsTabFix
	a.opsSelectSafe("ssh_safe_write")
	op := a.ops
	if !opsSetField(a, "path", "/etc/motd") || !opsSetField(a, "content", "first") {
		t.Fatalf("fields = %+v", op.fields)
	}
	a.opsSafePlan()
	if op.plan == nil || op.planArgs == "" {
		t.Fatalf("plan = %v, args = %q", op.plan != nil, op.planArgs)
	}
	if len(*seen) != 1 {
		t.Fatalf("plan sent %d requests, want 1", len(*seen))
	}
	a.opsSafeAskReal()

	// Edit the form: the old plan is no longer a plan for these arguments.
	opsSetField(a, "content", "second")
	a.opsSafeExecute()
	if len(*seen) != 1 {
		t.Fatalf("a changed form ran the old plan: %+v", *seen)
	}
	if !strings.Contains(op.err, "重新生成计划") {
		t.Fatalf("err = %q, want a re-plan hint", op.err)
	}

	// Rendering the pane drops the stale plan and the armed confirmation.
	opsSetField(a, "content", "third")
	tt := ui.NewTester(a.opsWindowView, 1100, 700)
	if op.plan != nil {
		t.Fatal("the view kept a plan the form no longer matches")
	}
	if op.awaitConfirm || tt.HasText("确认对 prod") {
		t.Fatal("the view kept the armed confirmation")
	}

	// Planning again makes it executable, and the request carries the new
	// arguments.
	*seen = nil
	a.opsSafePlan()
	if op.plan == nil || op.err != "" {
		t.Fatalf("re-plan: plan = %v err = %q", op.plan != nil, op.err)
	}
	if len(*seen) == 1 {
		if !strings.Contains((*seen)[0].Command[0], "/etc/motd") {
			t.Fatalf("the guard did not carry the plan's path: %q", (*seen)[0].Command[0])
		}
	}
	a.opsSafeExecute()
	if len(*seen) != 2 || !(*seen)[1].RequireApproval {
		t.Fatalf("the re-planned run = %+v", *seen)
	}
	if op.safeApproval != "approved" {
		t.Fatalf("approval = %q", op.safeApproval)
	}
}

// The safe form accepts what the schema says: booleans, integers, arrays and
// enumerations, and it always pins host/confirm/dry_run itself.
func TestOpsPlanArgsTypesAndIntent(t *testing.T) {
	fields := []opsField{
		{name: "paths", kind: "array"},
		{name: "mode", kind: "string"},
		{name: "force", kind: "boolean"},
		{name: "count", kind: "integer"},
		{name: "ratio", kind: "number"},
	}
	for i := range fields {
		switch fields[i].name {
		case "paths":
			fields[i].value = "/etc/a, /etc/b;/tmp/c"
		case "mode":
			fields[i].value = "0644"
		case "force":
			fields[i].value = "yes"
		case "count":
			fields[i].value = "3"
		case "ratio":
			fields[i].value = "1.5"
		}
	}
	raw, err := opsPlanArgs(fields, "prod", false, true)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{
		`"host":"prod"`, `"confirm":false`, `"dry_run":true`,
		`"paths":["/etc/a","/etc/b","/tmp/c"]`, `"mode":"0644"`, `"force":true`,
		`"count":3`, `"ratio":1.5`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("args %s is missing %s", got, want)
		}
	}
	// An empty optional field is left out, so the tool's own default applies.
	raw, err = opsPlanArgs([]opsField{{name: "mode", kind: "string"}}, "prod", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "mode") {
		t.Fatalf("an empty field was sent: %s", raw)
	}
	if !strings.Contains(string(raw), `"confirm":true`) || !strings.Contains(string(raw), `"dry_run":false`) {
		t.Fatalf("the intent was not pinned: %s", raw)
	}
	// A bad value is refused with the field name, not silently dropped.
	if _, err := opsPlanArgs([]opsField{{name: "count", kind: "integer", value: "many"}}, "prod", false, true); err == nil {
		t.Fatal("a non-numeric integer was accepted")
	}
	// An array may also be pasted as JSON.
	if got, err := opsArrayValue(`["/etc/x","/etc/y"]`); err != nil || len(got) != 2 {
		t.Fatalf("JSON array = %v, %v", got, err)
	}
}

// The form of a real wrapper: the schema's properties, the required marks, and
// the enum values of ssh_safe_service.
func TestOpsFieldsComeFromTheSchema(t *testing.T) {
	schema, err := safeops.Schema("ssh_safe_service")
	if err != nil {
		t.Fatal(err)
	}
	fields := opsEditableFields(schema)
	if len(fields) != 2 || fields[0].name != "action" || fields[1].name != "name" {
		t.Fatalf("fields = %+v", fields)
	}
	for _, f := range fields {
		if !f.required {
			t.Fatalf("%s must be required: %+v", f.name, f)
		}
	}
	if len(fields[0].enum) != 7 || fields[0].enum[0] != "start" {
		t.Fatalf("enum = %v", fields[0].enum)
	}
	// Every registered wrapper yields a form and every form field has a type
	// the pane knows how to convert.
	for _, n := range safeops.Names() {
		sc, err := safeops.Schema(n.Name)
		if err != nil {
			t.Fatalf("schema %s: %v", n.Name, err)
		}
		for _, f := range opsEditableFields(sc) {
			if f.name == "" {
				t.Fatalf("%s has an unnamed field", n.Name)
			}
		}
	}
}

// The runbook tab: pick a runbook, preview its steps, dry-run (only the guards,
// no approval), then a real run whose changing step carries RequireApproval.
func TestOpsRunbookDryRunThenReal(t *testing.T) {
	home := opsHome(t)
	dir := filepath.Join(home, ".hufu-ssh", "runbooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const body = `{"schema":1,"id":"ops-test","title":"Ops test","on_failure":"stop","steps":[
	  {"name":"collect facts","facts":["os"]},
	  {"name":"write motd","safe":"ssh_safe_write","args":{"path":"/etc/motd","content":"hi"}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "ops-test.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(a, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsFactsGolden}
		}
		return opsResult{stdout: "backup: /var/backups/hufu-ssh/motd.20260101-000000\n"}
	})
	a.openOps()
	a.ops.tab = opsTabFix

	tt := ui.NewTester(a.opsWindowView, 1100, 700)
	if !tt.HasText("选一个处置流程（Runbook）预览它的步骤") {
		t.Fatalf("runbook empty state missing: %v", tt.Texts())
	}
	if !tt.HasText("ops-test") {
		t.Fatalf("the user runbook is not listed: %v", tt.Texts())
	}

	a.opsSelectRunbook("ops-test")
	op := a.ops
	if op.rb == nil || len(op.rb.Steps) != 2 {
		t.Fatalf("preview = %+v", op.rb)
	}
	tt.Frame()
	for _, want := range []string{"collect facts", "write motd", "dry-run", "真实运行", "还没有处置流程运行记录"} {
		if !tt.HasText(want) {
			t.Fatalf("preview is missing %q: %v", want, tt.Texts())
		}
	}

	// Dry-run: one facts collect and one guard, no approval asked.
	a.opsRunbookStart(true)
	if op.rbRunning {
		t.Fatal("the run is still marked running")
	}
	if op.rbPanel == nil || len(op.rbPanel.report.Steps) != 2 {
		t.Fatalf("panel report = %+v", op.rbPanel)
	}
	if got := op.rbPanel.report.Result; got != runbook.ResultOK {
		t.Fatalf("dry-run result = %q (%s)", got, op.rbPanel.report.Error)
	}
	if op.rbPanel.report.Steps[1].State != runbook.StateDryRun {
		t.Fatalf("step 2 state = %q, want dry_run", op.rbPanel.report.Steps[1].State)
	}
	if len(*seen) != 2 {
		t.Fatalf("dry-run sent %d requests, want 2", len(*seen))
	}
	for i, req := range *seen {
		if req.RequireApproval {
			t.Fatalf("dry-run request %d asked for approval", i)
		}
		if req.Source != proto.SourceGUI || req.Host != "prod" {
			t.Fatalf("dry-run request %d = %+v", i, req)
		}
		if !strings.HasPrefix(req.SessionID, "run-ops-test-") {
			t.Fatalf("request %d session = %q, want the run id", i, req.SessionID)
		}
	}
	tt.Frame()
	for _, want := range []string{"结果: ok", "回滚: none", "1 · collect facts", "2 · write motd"} {
		if !tt.HasText(want) {
			t.Fatalf("report view is missing %q: %v", want, tt.Texts())
		}
	}

	// A real run needs the in-pane confirmation first, and its changing step
	// carries RequireApproval.
	*seen = nil
	a.opsRunbookAskReal()
	if len(*seen) != 0 || !op.rbConfirm {
		t.Fatalf("arming the confirmation sent %d requests, confirm = %v", len(*seen), op.rbConfirm)
	}
	tt.Frame()
	if !tt.HasText("确认真实运行：") {
		t.Fatalf("runbook confirm strip missing: %v", tt.Texts())
	}
	a.opsRunbookStart(false)
	if op.rbConfirm {
		t.Fatal("the confirmation strip must close after the run")
	}
	if got := op.rbPanel.report.Result; got != runbook.ResultOK {
		t.Fatalf("real run result = %q (%s)", got, op.rbPanel.report.Error)
	}
	if op.rbPanel.report.Steps[1].State != runbook.StateOK {
		t.Fatalf("step 2 state = %q, want ok", op.rbPanel.report.Steps[1].State)
	}
	if op.rbPanel.report.Steps[1].BackupPath != "/var/backups/hufu-ssh/motd.20260101-000000" {
		t.Fatalf("backup path = %q", op.rbPanel.report.Steps[1].BackupPath)
	}
	approved := 0
	for _, req := range *seen {
		if req.Tool == "ssh_safe_write" && req.RequireApproval {
			approved++
		}
	}
	if approved != 1 {
		t.Fatalf("real run sent %d approved writes, want 1 (%+v)", approved, *seen)
	}
	// Cancelling the armed run sends nothing.
	*seen = nil
	a.opsRunbookAskReal()
	a.opsRunbookCancel()
	if op.rbConfirm || len(*seen) != 0 {
		t.Fatalf("cancel left confirm = %v and sent %d requests", op.rbConfirm, len(*seen))
	}
}

// The skeleton a run starts from: every step known, nothing decided yet, and
// the footer says the run is going instead of showing an empty result.
func TestOpsRunbookSkeletonAndLiveStates(t *testing.T) {
	rb := runbook.Runbook{ID: "rb-1", Title: "Rb one", Steps: []runbook.Step{
		{Name: "collect", Facts: []string{"os"}},
		{Safe: "ssh_safe_write"},
	}}
	rep := opsRunbookSkeleton(rb, "prod", true)
	if len(rep.Steps) != 2 || rep.Runbook != "rb-1" || !rep.DryRun {
		t.Fatalf("skeleton = %+v", rep)
	}
	if rep.Steps[1].Kind != runbook.KindSafe || rep.Steps[1].Safe != "ssh_safe_write" {
		t.Fatalf("step 2 = %+v", rep.Steps[1])
	}
	p := newRunbookPanel()
	p.setReport(rep)
	if len(p.cards) != 2 {
		t.Fatalf("cards = %d, want one per step", len(p.cards))
	}
	p.setStepState(0, runbook.StateRunning)
	p.setStepState(0, runbook.StateOK)
	p.setStepState(1, runbook.StateRunning)
	if p.live[0] != runbook.StateOK || p.live[1] != runbook.StateRunning {
		t.Fatalf("live = %+v", p.live)
	}
	if footer := runbookFooter(rep); !strings.Contains(footer, "运行中") {
		t.Fatalf("footer = %q, want it to say the run is going", footer)
	}
	// The step line of the preview names the index, the kind and the target.
	line := opsRunbookLine(0, rb.Steps[0])
	if !strings.HasPrefix(line, "1 · ") || !strings.Contains(line, "os") || !strings.Contains(line, "collect") {
		t.Fatalf("line = %q", line)
	}
}

// Every tr("…") literal in ops.go and runbook.go has an English entry, so a new
// string cannot ship without one (the same guard containers.go has).
func TestOpsLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	for _, file := range []string{"ops.go", "ops_bench.go", "ops_view.go", "ops_fix.go", "runbook.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		keys := re.FindAllStringSubmatch(string(src), -1)
		if len(keys) == 0 {
			t.Fatalf("no tr() literal found in %s; the scan is broken", file)
		}
		for _, m := range keys {
			if enCatalog[m[1]] == "" {
				t.Errorf("%s: missing English text for tr(%q)", file, m[1])
			}
		}
	}
	// The keys the view passes through tr() as a variable (the task pages,
	// the flow stages, the filters, the action groups and names, the field
	// labels and hints, the plan wording, the suggestions) cannot be found by
	// the scan, so they are walked from the tables themselves.
	need := []string{"运维", "确认真实运行：", "计划", "确认"}
	for _, tab := range opsTabRows {
		need = append(need, tab.label)
	}
	need = append(need, opsStageNames...)
	for _, f := range opsCheckFilters {
		need = append(need, f.label)
	}
	need = append(need, opsSafeGroupOrder...)
	for _, m := range opsSafeMetas {
		need = append(need, m.Group, m.Name)
	}
	for _, f := range opsFieldTexts {
		need = append(need, f.Label, f.Hint)
	}
	for _, r := range opsRemedyRules {
		need = append(need, r.what, r.rollback)
	}
	// The scene catalogue: every card's own title, category and description,
	// the built-in fallbacks (the table that gives the old objects a category
	// and a sentence) and the source markers.
	opsHome(t)
	p := &opsState{runbooks: runbook.List()}
	for _, sc := range p.buildScenes() {
		need = append(need, sc.title, sc.category)
		if sc.desc != "" {
			need = append(need, sc.desc)
		}
	}
	for _, c := range opsSceneCategoryDefaults {
		need = append(need, c)
	}
	for _, d := range opsSceneDescDefaults {
		need = append(need, d)
	}
	need = append(need, "内置", "自定义", "工作区", "内置·只读", "工作区·只读")
	for _, zh := range need {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}

	// The language file only adds keys the shared catalog does not already
	// have ("enCatalog 里没有才写"). Two different English texts for one key
	// would silently lose to whichever init() ran first, so that is refused
	// here (the same guard the 系统 pane's lang files carry).
	entryRe := regexp.MustCompile(`"((?:[^"\\]|\\.)*)":\s+"((?:[^"\\]|\\.)*)"`)
	ownSrc, err := os.ReadFile("lang_ops_bench.go")
	if err != nil {
		t.Fatalf("read lang_ops_bench.go: %v", err)
	}
	own := map[string]string{}
	for _, m := range entryRe.FindAllStringSubmatch(string(ownSrc), -1) {
		own[m[1]] = m[2]
	}
	if len(own) == 0 {
		t.Fatal("no entry found in lang_ops_bench.go; the scan is broken")
	}
	others, err := filepath.Glob("lang*.go")
	if err != nil {
		t.Fatalf("glob lang*.go: %v", err)
	}
	for _, f := range others {
		if f == "lang_ops_bench.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		text, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		for _, m := range entryRe.FindAllStringSubmatch(string(text), -1) {
			if en, ok := own[m[1]]; ok && en != m[2] {
				t.Errorf("lang_ops_bench.go translates %q as %q, but %s already says %q", m[1], en, f, m[2])
			}
		}
	}
}

// The English ops pane shows no Chinese of its own: every label, button, row
// and empty state is translated. Kernel content (a safe wrapper's description,
// a pack's check title, a runbook's step name) stays as authored, so the
// fixtures here use ASCII content — what is asserted is the pane's own text.
func TestOpsPaneEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	opsHome(t)

	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	// readyApp resets the language to zh, so switch after building it.
	setLanguage("en")
	op := a.ops
	op.loadLists()
	// ASCII fixtures so only the pane's chrome is measured.
	snap := facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		OS:            facts.OSFact{ID: "ubuntu", VersionID: "24.04", Kernel: "6.8.0-45-generic", Arch: "x86_64"},
		SSHd:          facts.SSHdFact{Version: "OpenSSH_9.6p1", ConfigTestRC: 0},
		Reboot:        facts.RebootFact{Required: true},
		Users:         facts.UsersFact{EmptyPassword: []string{}, SudoNopasswd: []string{"deploy"}},
		Net:           facts.NetFact{Listening: []string{"tcp 0.0.0.0:22"}},
	}
	op.facts = &snap
	op.factsAt = snap.CollectedAt
	counts := checks.Counts{Pass: 3, Fail: 1}
	op.target = "ssh-baseline"
	op.findingsFor = "ssh-baseline"
	op.counts = &counts
	op.findings = []checks.Finding{
		{ID: "ssh.no-root-login", Title: "No root login", Result: checks.Fail, Evidence: `sshd.effective.permitrootlogin = "yes"`},
		{ID: "ssh.config-valid", Title: "Config valid", Result: checks.Pass, Evidence: "sshd -t ok"},
		{ID: "ssh.no-password-auth", Title: "No password auth", Result: checks.Warn, Evidence: "warn"},
		{ID: "ssh.pkg", Title: "Package", Result: checks.Skip, Evidence: "skipped"},
	}
	rb := runbook.Runbook{ID: "rb-en", Title: "Runbook en", Description: "Two steps", Steps: []runbook.Step{
		{Name: "collect", Facts: []string{"os"}},
		{Name: "write", Safe: "ssh_safe_write"},
	}}
	op.rbSel = "rb-en"
	op.rb = &rb
	op.rbPanel = newRunbookPanel()
	op.rbPanel.setReport(runbook.Report{
		Runbook: "rb-en", Host: "prod", Result: runbook.ResultOK, Rollback: runbook.RollbackNone,
		Steps: []runbook.StepReport{
			{Index: 0, Name: "collect", Kind: runbook.KindFacts, State: runbook.StateOK},
			{Index: 1, Name: "write", Kind: runbook.KindSafe, Safe: "ssh_safe_write", State: runbook.StateDryRun, DryRun: true},
		},
	})

	// A safe wrapper with nothing picked yet: every string is the pane's own.
	op.safeSel = ""
	op.rb = nil
	op.rbSel = ""
	// Every task page: nothing of the workbench's own text is Chinese in
	// English. The fixtures above are ASCII, so a Han character here is a
	// label somebody forgot to translate.
	for _, tab := range []string{opsTabOverview, opsTabChecks, opsTabFacts, opsTabFix, opsTabScenes} {
		op.tab = tab
		tt := ui.NewTester(a.opsWindowView, 1200, 760)
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("ops tab %s leaked Chinese: %q", tab, text)
			}
		}
	}

	// The row's 查看详情 button reads Details, not the shared Overview that a
	// bare 详情 key collided with.
	op.tab = opsTabChecks
	ttChecks := ui.NewTester(a.opsWindowView, 1200, 760)
	if !ttChecks.HasText("Details：No root login") {
		t.Fatalf("the checks page 查看详情 is not English: %v", ttChecks.Texts())
	}
	if ttChecks.HasText("Overview：") {
		t.Fatalf("the checks page shows Overview as the detail button: %v", ttChecks.Texts())
	}

	// A pack's check titles come from the pack's JSON (Chinese) and reach the
	// screen through opsFindingTitle; the net-firewall checks carry English
	// here, and a title with no entry is shown as authored rather than lost.
	const netCheckTitle = "SSH 端口已由防火墙放行（sshd 已配置的端口在 nft/iptables/firewalld 规则中被接受）"
	if got := opsFindingTitle(checks.Finding{Title: netCheckTitle}); got == netCheckTitle || got == "" {
		t.Fatalf("a pack check title is not translated in English: %q", got)
	}
	if got := opsFindingTitle(checks.Finding{Title: "自定义检查标题"}); got != "自定义检查标题" {
		t.Fatalf("an unknown check title must be shown as authored, got %q", got)
	}

	// With a runbook picked, the pane's own words are English too; the
	// bundled runbooks' titles are content and stay as authored.
	op.rb = &rb
	op.rbSel = "rb-en"
	op.tab = opsTabFix
	tt := ui.NewTester(a.opsWindowView, 1200, 760)
	for _, want := range []string{
		"dry-run", "Run for real", "Two steps", "collect", "write",
		"Result: ok", "Rollback: none",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English runbook view is missing %q: %v", want, tt.Texts())
		}
	}
}

// With a safe wrapper picked, the pane's own labels are still English: the
// buttons, the plan/result sections and the confirm strip. The wrapper's
// description comes from internal/safeops and stays as authored (Chinese), so
// this test looks for the pane's own words instead of scanning for Han.
func TestOpsSafeViewEnglishLabels(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	opsHome(t)

	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, nil)
	a.openOps()
	// readyApp resets the language to zh, so switch after building it.
	setLanguage("en")
	op := a.ops
	op.tab = opsTabFix
	op.safeSel = "ssh_safe_write"
	op.fields = []opsField{{name: "path", kind: "string", required: true, desc: "remote file"}}
	op.plan = &safeops.Spec{
		Tool: "ssh_safe_write", Plan: []string{"write /etc/motd"},
		Backup: "/var/backups/motd", Rollback: "cp -a /var/backups/motd /etc/motd",
		Guard: "true", Real: "echo hi", Dry: "echo dry",
	}
	op.planOut = "guard ok"
	op.guardDone = true
	// The plan belongs to the arguments in the form (review S1).
	op.planArgs = opsArgsKey(op.fields, "prod", false, true)
	op.safeOut = "wrote /etc/motd"
	op.safeApproval = "approved"

	// Before the confirmation is armed, the pane offers the next step.
	op.awaitConfirm = false
	tt := ui.NewTester(a.opsWindowView, 1200, 1800)
	for _, want := range []string{
		"Plan (Plan)", "Prepare to run", "What changes", "Impact", "How to roll back",
		"Read-only pre-check (guard)", "Read-only pre-check passed: nothing blocks the run",
		"Result", "Approval", "approved", "wrote /etc/motd",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English safe view is missing %q: %v", want, tt.Texts())
		}
	}
	// The raw plan lines, backup/rollback and guard output stay folded.
	if err := tt.Click("Technical details"); err != nil {
		t.Fatalf("open Technical details: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Raw output"); err != nil {
		t.Fatalf("open Raw output: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"Backup", "Rollback", "guard ok"} {
		if !tt.HasText(want) {
			t.Fatalf("English folded details are missing %q: %v", want, tt.Texts())
		}
	}
	// Armed: the confirm strip is English too, and names the host and the
	// action in words.
	op.awaitConfirm = true
	tt.Frame()
	for _, want := range []string{"Run now", "Cancel", "Run \"write /etc/motd\" on prod (10.0.0.5)?"} {
		if !tt.HasText(want) {
			t.Fatalf("English confirm strip is missing %q: %v", want, tt.Texts())
		}
	}
}

// ── the 运维 window (#37) ────────────────────────────────────────────────────

// #37 kept by #43: the scene page lists one card per scene of this machine —
// the packs, profiles and runbooks that ship in the binary, named by their own
// titles (never the raw id), each with one sentence, its category and source,
// its size and a 运行 button that really runs: a check scene runs 体检 at once, a
// runbook scene opens its preview and stops at 试运行.
func TestOpsScenesAreTheBuiltInCatalogue(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	if a.ops.tab != opsTabOverview {
		t.Fatalf("the window opened on %q, want the overview page", a.ops.tab)
	}
	a.ops.tab = opsTabScenes

	// The six scenes of issue #37, the net-firewall pack and the cve-baseline
	// pack. The *-post packs are the runbooks' closing re-checks and are no
	// cards of their own, and the dengbao-l3 profile shares its card with the
	// pack of the same id — so there is one card per scene and no duplicate.
	want := []struct{ id, title, kind, category string }{
		{"cve-baseline", "漏洞基线：已装包版本对照漏洞清单", opsSceneKindPack, checks.CategoryVuln},
		{"dengbao-l3", "等保 2.0 三级 · 主机与 OpenSSH 基线", opsSceneKindPack, checks.CategoryCompliance},
		{"net-firewall", "端口与防火墙放行巡检", opsSceneKindPack, checks.CategoryPatrol},
		{"ssh-baseline", "OpenSSH 与基础主机基线", opsSceneKindPack, checks.CategoryPatrol},
		{"account-rotate", "账户轮换：停用默认/临时账户的口令（单机）", opsSceneKindRunbook, checks.CategoryAccount},
		{"cve-remediate", "CVE 修复：升级 OpenSSL / OpenSSH 并 reload sshd（单机）", opsSceneKindRunbook, checks.CategoryVuln},
		{"openssh-upgrade", "OpenSSH 升级与复检（单机）", opsSceneKindRunbook, checks.CategoryUpgrade},
		{"ssh-hardening", "OpenSSH 加固（单机）", opsSceneKindRunbook, checks.CategoryHardening},
	}
	if len(a.ops.scenes) != len(want) {
		t.Fatalf("%d scenes, want %d: %+v", len(a.ops.scenes), len(want), a.ops.scenes)
	}
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	tt.Frame()

	badges := 0
	for _, txt := range tt.Texts() {
		if txt == tr("内置") {
			badges++
		}
	}
	if badges != len(want) {
		t.Fatalf("%d 内置 badges, want one per scene (%d)", badges, len(want))
	}
	for _, w := range want {
		sc, ok := a.ops.sceneByID(w.id)
		if !ok {
			t.Fatalf("scene %q is not in the catalogue: %+v", w.id, a.ops.scenes)
		}
		if sc.title != w.title || sc.kind != w.kind || sc.category != w.category {
			t.Errorf("scene %q = %+v, want title %q kind %q category %q", w.id, sc, w.title, w.kind, w.category)
		}
		if sc.source != opsSceneSourceBuiltin {
			t.Errorf("scene %q source = %q, want built-in", w.id, sc.source)
		}
		if _, ok := tt.Find(sc.titleText()); !ok {
			t.Fatalf("scene %q is not on the window: %v", w.id, tt.Texts())
		}
		if enCatalog[sc.title] == "" || enCatalog[sc.descText()] == "" {
			t.Errorf("scene %q has no English text for its title or description", w.id)
		}
		// The one sentence and the category pill are shown, not only tooltips.
		if !tt.HasText(sc.descText()) {
			t.Fatalf("scene %q does not show its description: %q", w.id, sc.descText())
		}
		if !tt.HasText(tr(sc.category)) {
			t.Fatalf("scene %q does not show its category %q", w.id, tr(sc.category))
		}
		if !tt.HasText(sc.itemsText()) {
			t.Fatalf("scene %q does not show its size %q", w.id, sc.itemsText())
		}
	}
	// No raw id is a card title anywhere, and neither a *-post pack (the
	// runbooks' closing re-check) nor the duplicate profile is a card.
	for _, id := range []string{"cve-baseline", "dengbao-l3", "ssh-baseline", "ssh-hardening", "openssh-upgrade", "cve-remediate", "account-rotate", "ssh-hardening-post", "ssh-upgrade-post"} {
		if _, ok := tt.Find(id); ok {
			t.Errorf("the raw id %q is shown as a title", id)
		}
	}
	if _, ok := a.ops.sceneByID("ssh-hardening-post"); ok {
		t.Error("a *-post pack is listed as a scene card")
	}
	if len(a.ops.scenes) != len(want) {
		t.Fatalf("the dengbao-l3 pack and profile both became a card: %+v", a.ops.scenes)
	}

	// Each card's 运行 really runs: a check scene switches to 巡检, selects
	// the pack and runs 体检 at once; a runbook scene opens its preview and
	// stops at 试运行 without reaching the host.
	for _, w := range want {
		sc, _ := a.ops.sceneByID(w.id)
		a.ops.tab = opsTabScenes
		a.ops.target = ""
		a.ops.counts = nil
		a.ops.findings = nil
		a.ops.rbSel = ""
		a.ops.rb = nil
		a.ops.rbPanel = nil
		tt.Frame()
		if err := tt.Click(tr("运行") + "：" + sc.titleText()); err != nil {
			t.Fatalf("click the 运行 button of %q: %v", sc.title, err)
		}
		tt.Frame()
		if sc.kind == opsSceneKindRunbook {
			if a.ops.tab != opsTabFix {
				t.Fatalf("runbook scene %q switched to %q, want 整改", sc.id, a.ops.tab)
			}
			if a.ops.rbSel != sc.id || a.ops.rb == nil || a.ops.rb.ID != sc.id {
				t.Fatalf("runbook scene %q preselected %q (loaded %v), want %q", sc.id, a.ops.rbSel, a.ops.rb != nil, sc.id)
			}
			if a.ops.rbPanel != nil {
				t.Fatalf("runbook scene %q ran instead of stopping at the preview", sc.id)
			}
			continue
		}
		if a.ops.tab != opsTabChecks {
			t.Fatalf("check scene %q switched to %q, want 巡检", sc.id, a.ops.tab)
		}
		if a.ops.target != sc.id || a.ops.targetProfile {
			t.Fatalf("check scene %q preselected target %q (profile %v), want %q", sc.id, a.ops.target, a.ops.targetProfile, sc.id)
		}
		if a.ops.counts == nil || len(a.ops.findings) == 0 || a.ops.findingsFor != sc.id {
			t.Fatalf("check scene %q did not run 体检: counts = %v, findings = %d, for %q",
				sc.id, a.ops.counts, len(a.ops.findings), a.ops.findingsFor)
		}
	}
	// One click on 等保 2.0 三级's card really runs that pack through 巡检.
	a.ops.tab = opsTabScenes
	a.ops.target = ""
	a.ops.counts = nil
	a.ops.findings = nil
	tt.Frame()
	if err := tt.Click("运行：等保 2.0 三级 · 主机与 OpenSSH 基线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("dengbao-l3") || a.ops.target != "dengbao-l3" || a.ops.targetProfile {
		t.Fatalf("the checks tab does not show the preselected pack: target=%q profile=%v %v",
			a.ops.target, a.ops.targetProfile, tt.Texts())
	}
	if a.ops.counts == nil || a.ops.findingsFor != "dengbao-l3" {
		t.Fatalf("the scene did not run its pack: counts = %v for %q", a.ops.counts, a.ops.findingsFor)
	}
}

// The English scenes tab says the same thing in English, with no Han left.
func TestOpsScenesEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	stubOpsCall(a, opsAnswerFacts)
	a.openOps()
	setLanguage("en")
	a.ops.tab = opsTabScenes
	tt := ui.NewTester(a.opsWindowView, 1200, 2200)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English scenes tab leaked Chinese: %q", text)
		}
	}
	for _, want := range []string{
		"Scenes", "Scene catalogue", "All", "Built in", "Run",
		"Compliance", "Hardening", "Vulnerability",
		"New custom policy pack", "OpenSSH hardening (single host)",
		"CVE fix: upgrade OpenSSL / OpenSSH and reload sshd (single host)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English scenes tab is missing %q: %v", want, tt.Texts())
		}
	}
}

// Ctrl+Shift+6 opens the 运维 window (issue #37): the key went to the window
// when the pane became one.
func TestOpsWindowShortcutOpensIt(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.showTerminal(tb)
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	press(tt, ui.Ctrl|ui.Shift, ui.Key6)
	if a.ops == nil || !a.ops.open {
		t.Fatal("Ctrl+Shift+6 did not open the 运维 window")
	}
	if a.ops.host != "prod" {
		t.Fatalf("the window opened on %q, want prod", a.ops.host)
	}
	if tb.mode() != modeTerminal {
		t.Fatalf("Ctrl+Shift+6 switched the tab to %v", tb.mode())
	}
}

// The header's host selector: the active session's host by default, otherwise
// the first configured connection; switching hosts drops what belonged to the
// old one and reads the new host's cached snapshot.
func TestOpsWindowHostSelection(t *testing.T) {
	home := opsHome(t)

	// No session in front: the first configured host.
	a := readyApp(demoHosts...)
	a.openOps()
	if a.ops.host != "prod" {
		t.Fatalf("with no tab the window opened on %q, want the first configured host", a.ops.host)
	}
	// The selector shows it.
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("prod") || !tt.HasText("主机") {
		t.Fatalf("the host selector does not show the host: %v", tt.Texts())
	}

	// A session on another host wins over the configured order.
	tb := &terminalTab{id: 1, host: "staging", forwardPane: newForwardPane()}
	a2 := opsApp(tb)
	a2.openOps()
	if a2.ops.host != "staging" {
		t.Fatalf("the window opened on %q, want the active tab's staging", a2.ops.host)
	}

	// Collecting on one host and switching drops that host's snapshot; the
	// cache of the host switched to is read in its place, and switching back
	// reads the first host's cache again.
	seen := stubOpsCall(a, opsAnswerFacts)
	a.collectFacts()
	if a.ops.facts == nil || a.ops.factsFromCache {
		t.Fatalf("collect left facts = %v fromCache = %v", a.ops.facts != nil, a.ops.factsFromCache)
	}
	if len(*seen) != 1 || (*seen)[0].Host != "prod" {
		t.Fatalf("collect requests = %+v, want one for prod", *seen)
	}
	a.opsSetHost("staging")
	if a.ops.host != "staging" || a.ops.facts != nil || a.ops.err != "" {
		t.Fatalf("switching host left host=%q facts=%v err=%q", a.ops.host, a.ops.facts != nil, a.ops.err)
	}
	if len(*seen) != 1 {
		t.Fatalf("switching host reached the host: %+v", *seen)
	}
	// staging has no cache under this home; prod's cache is still on disk, so
	// switching back shows it and marks it as cached.
	a.opsSetHost("prod")
	if a.ops.host != "prod" {
		t.Fatalf("host = %q after switching back", a.ops.host)
	}
	if a.ops.facts == nil || !a.ops.factsFromCache {
		t.Fatal("switching back did not read prod's cached snapshot")
	}
	// The facts cache really lives under the home the test pointed at.
	if _, err := facts.Load("prod"); err != nil {
		t.Fatalf("facts cache missing under %s: %v", home, err)
	}
}

// One host at a time is also the header's drop-down: building the option list
// keeps the chosen host first when it is a temporary connection (no saved
// entry), so the selector never shows a value it does not offer.
func TestOpsWindowHostListKeepsATemporaryHost(t *testing.T) {
	opsHome(t)
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "user@10.9.9.9:22", forwardPane: newForwardPane(), temp: &config.Host{Alias: "user@10.9.9.9:22"}}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	a.openOps()
	if a.ops.host != "user@10.9.9.9:22" {
		t.Fatalf("host = %q, want the temporary connection", a.ops.host)
	}
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("user@10.9.9.9:22") {
		t.Fatalf("the selector does not show the temporary host: %v", tt.Texts())
	}
}

// Nothing to act on: no saved connection and no session is the window's empty
// state, one sentence saying what to do.
func TestOpsWindowEmptyStateWithoutHosts(t *testing.T) {
	opsHome(t)
	a := readyApp()
	a.openOps()
	if a.ops.host != "" {
		t.Fatalf("host = %q with no hosts at all", a.ops.host)
	}
	tt := ui.NewTester(a.opsWindowView, 1200, 900)
	tt.Frame()
	if !tt.HasText("先添加或连接主机") {
		t.Fatalf("the empty state is missing: %v", tt.Texts())
	}
	if tt.HasText("等保 2.0 三级 · 主机与 OpenSSH 基线") || tt.HasText("采集事实") {
		t.Fatalf("the empty state still shows the controls: %v", tt.Texts())
	}
	// Nothing is sent anywhere with no host.
	seen := stubOpsCall(a, opsAnswerFacts)
	a.collectFacts()
	a.runChecks(true)
	if len(*seen) != 0 {
		t.Fatalf("the empty window reached a host: %+v", *seen)
	}
}
