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
	"github.com/nonex-code/hufu-ssh/internal/facts"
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
func stubOpsCall(tb *terminalTab, answer func(proto.Request) opsResult) *[]proto.Request {
	if tb.opsPane == nil {
		tb.opsPane = newOpsPane()
	}
	seen := &[]proto.Request{}
	tb.opsPane.hooks = &opsHooks{call: func(_ context.Context, req proto.Request) opsResult {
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

// A6: the ops pane is one more mode of the tab, and every pane switch closes
// the others. The container pane cannot close ops yet (containers.go belongs to
// another issue), so container wins by priority in mode().
func TestOpsPaneMutualExclusion(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	a.showOps(tb)
	if !tb.opsOpen() || tb.mode() != modeOps {
		t.Fatalf("showOps left mode = %v open = %v", tb.mode(), tb.opsOpen())
	}
	if tb.monitorPane.open || tb.forwardPane.open || tb.filesPane.open || tb.containerPane.open {
		t.Fatal("showOps left another pane open")
	}

	tt := ui.NewTester(a.view, 1100, 700)
	if !tt.HasText("运维 · prod") {
		t.Fatalf("ops pane title missing: %v", tt.Texts())
	}
	for _, other := range []string{"文件传输", "主机概览", "容器 · prod"} {
		if tt.HasText(other) {
			t.Fatalf("another pane leaked into the ops view (%q)", other)
		}
	}

	// Every other pane's switch closes ops.
	for name, show := range map[string]func(*terminalTab){
		"monitor":  a.showMonitor,
		"forward":  a.showForward,
		"files":    a.showFiles,
		"terminal": a.showTerminal,
	} {
		tb.opsPane.open = true
		show(tb)
		if tb.opsOpen() {
			t.Fatalf("show%s left the ops pane open", name)
		}
		if tb.mode() == modeOps {
			t.Fatalf("mode is still ops after show%s", name)
		}
	}

	// The toolbar's 6th mode button opens it, from the terminal.
	a.showTerminal(tb)
	tt.Frame()
	if err := tt.Click("运维"); err != nil {
		t.Fatalf("click 运维: %v", err)
	}
	tt.Frame()
	if !tb.opsOpen() || tb.mode() != modeOps {
		t.Fatalf("clicking 运维 did not open the pane (mode %v)", tb.mode())
	}

	// container wins over a stale ops flag: clicking 容器 from the ops pane
	// must not be shadowed by it, and 终端 then really reaches the terminal.
	tb.containerPane.open = true
	tb.opsPane.open = true
	if tb.mode() != modeContainer {
		t.Fatalf("mode = %v, want container to win over ops", tb.mode())
	}
	a.showTerminal(tb)
	if tb.mode() != modeTerminal || tb.opsOpen() {
		t.Fatalf("showTerminal left mode = %v opsOpen = %v", tb.mode(), tb.opsOpen())
	}
}

// The 事实 tab: the empty state first, then the collected snapshot's key rows,
// and the same snapshot read back from the cache without touching the host.
func TestOpsFactsTabCollectsAndReadsTheCache(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(tb, opsAnswerFacts)
	a.showOps(tb)
	tb.opsPane.tab = opsTabFacts

	tt := ui.NewTester(a.view, 1100, 700)
	if !tt.HasText("还没有这台主机的事实快照") {
		t.Fatalf("facts empty state missing: %v", tt.Texts())
	}

	a.collectFacts(tb)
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
	op := tb.opsPane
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
	seen2 := stubOpsCall(tb2, nil)
	a2.showOps(tb2)
	if tb2.opsPane.facts == nil || !tb2.opsPane.factsFromCache {
		t.Fatal("showOps did not load the cached snapshot")
	}
	if len(*seen2) != 0 {
		t.Fatalf("opening the pane touched the host: %+v", *seen2)
	}
	tb2.opsPane.tab = opsTabFacts
	tt2 := ui.NewTester(a2.view, 1100, 700)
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
	seen := stubOpsCall(tb, opsAnswerFacts)
	a.showOps(tb)

	// Nothing picked yet: the pane says so and sends nothing.
	a.runChecks(tb, true)
	if len(*seen) != 0 || tb.opsPane.err == "" {
		t.Fatalf("runChecks without a target sent %d requests, err = %q", len(*seen), tb.opsPane.err)
	}

	a.opsSelectTarget(tb, "ssh-baseline", false)
	a.runChecks(tb, true)
	if len(*seen) != 1 {
		t.Fatalf("collect-and-check sent %d requests, want 1", len(*seen))
	}
	op := tb.opsPane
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

	tt := ui.NewTester(a.view, 1100, 700)
	for _, want := range []string{"FAIL", "ssh.no-root-login", opsCountsText(*op.counts), "策略：ssh-baseline"} {
		if !tt.HasText(want) {
			t.Fatalf("findings view is missing %q: %v", want, tt.Texts())
		}
	}

	// The offline rerun: a fresh tab, the facts file on disk, no request.
	tb2 := opsTab()
	a2 := opsApp(tb2)
	seen2 := stubOpsCall(tb2, nil)
	a2.showOps(tb2)
	a2.opsSelectTarget(tb2, "ssh-baseline", false)
	a2.runChecks(tb2, false)
	if len(*seen2) != 0 {
		t.Fatalf("the cached rerun touched the host: %+v", *seen2)
	}
	if !tb2.opsPane.findingsCache || tb2.opsPane.findingsFor != "ssh-baseline" {
		t.Fatalf("cached rerun = cache %v for %q", tb2.opsPane.findingsCache, tb2.opsPane.findingsFor)
	}
	if tb2.opsPane.counts == nil || tb2.opsPane.counts.Fail == 0 {
		t.Fatalf("cached rerun counts = %v", tb2.opsPane.counts)
	}
	tb2.opsPane.tab = opsTabChecks
	tt2 := ui.NewTester(a2.view, 1100, 700)
	if !tt2.HasText("基于缓存事实") {
		t.Fatalf("cached rerun is not marked: %v", tt2.Texts())
	}

	// A profile runs more than one pack.
	a2.opsSelectTarget(tb2, "dengbao-l3", true)
	a2.runChecks(tb2, false)
	if tb2.opsPane.findingsFor != "dengbao-l3" || len(tb2.opsPane.findings) == 0 {
		t.Fatalf("profile run = %q, %d findings", tb2.opsPane.findingsFor, len(tb2.opsPane.findings))
	}
	packOnly := tb.opsPane.counts
	if got := tb2.opsPane.counts; got.Pass+got.Fail+got.Warn+got.Skip <= packOnly.Pass+packOnly.Fail+packOnly.Warn+packOnly.Skip {
		t.Fatalf("profile counts %v are not bigger than the single pack %v", *got, *packOnly)
	}

	// No snapshot and no cache: an instruction, not a silent no-op.
	tb3 := opsTab()
	a3 := opsApp(tb3)
	stubOpsCall(tb3, nil)
	// Point the cache lookup at an empty home so tb3 really has no cache.
	empty := t.TempDir()
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	a3.showOps(tb3)
	a3.opsSelectTarget(tb3, "ssh-baseline", false)
	a3.runChecks(tb3, false)
	if !strings.Contains(tb3.opsPane.err, "事实缓存") {
		t.Fatalf("err = %q, want a hint about the missing cache", tb3.opsPane.err)
	}
}

// The safe flow: pick a wrapper, its schema becomes the form, Plan builds the
// plan and runs only the read-only guard, 确认 sends the real script with
// RequireApproval and the approval verdict is shown.
func TestOpsSafePlanThenConfirm(t *testing.T) {
	opsHome(t)
	tb := opsTab()
	a := opsApp(tb)
	seen := stubOpsCall(tb, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote /etc/motd\n", approval: "approved"}
	})
	a.showOps(tb)
	tb.opsPane.tab = opsTabSafe
	a.opsSelectSafe(tb, "ssh_safe_write")
	op := tb.opsPane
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
	a.opsSafePlan(tb)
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
	a.opsSafePlan(tb)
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

	tt := ui.NewTester(a.view, 1100, 700)
	for _, want := range []string{"计划", "备份", "回滚", "只读 guard", "guard ok"} {
		if !tt.HasText(want) {
			t.Fatalf("plan view is missing %q: %v", want, tt.Texts())
		}
	}

	// Nothing is sent until 确认, and 确认 carries RequireApproval.
	a.opsSafeAskReal(tb)
	if len(*seen) != 1 {
		t.Fatal("arming the confirmation sent a request")
	}
	if !op.awaitConfirm {
		t.Fatal("awaitConfirm is not set")
	}
	tt.Frame()
	if !tt.HasText("确认执行：") {
		t.Fatalf("confirm strip missing: %v", tt.Texts())
	}
	a.opsSafeExecute(tb)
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
	stubOpsCall(tb, nil)
	a.showOps(tb)
	a.opsSelectSafe(tb, "ssh_safe_write")
	op := tb.opsPane
	op.busy = true
	a.opsSelectSafe(tb, "ssh_safe_rm")
	if op.safeSel != "ssh_safe_write" {
		t.Fatalf("a click while busy switched the tool to %q", op.safeSel)
	}
	op.busy = false
	a.opsSelectSafe(tb, "ssh_safe_rm")
	if op.safeSel != "ssh_safe_rm" || len(op.fields) == 0 {
		t.Fatalf("after busy: safeSel = %q, %d fields", op.safeSel, len(op.fields))
	}
}

// opsSetField is the form edit a human makes: the TextInput binds &f.value, so
// a test writes the same field the view renders.
func opsSetField(tb *terminalTab, name, value string) bool {
	for i := range tb.opsPane.fields {
		if tb.opsPane.fields[i].name == name {
			tb.opsPane.fields[i].value = value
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
	seen := stubOpsCall(tb, func(req proto.Request) opsResult {
		if !req.RequireApproval {
			return opsResult{stdout: "guard ok\n"}
		}
		return opsResult{stdout: "wrote\n", approval: "approved"}
	})
	a.showOps(tb)
	tb.opsPane.tab = opsTabSafe
	a.opsSelectSafe(tb, "ssh_safe_write")
	op := tb.opsPane
	if !opsSetField(tb, "path", "/etc/motd") || !opsSetField(tb, "content", "first") {
		t.Fatalf("fields = %+v", op.fields)
	}
	a.opsSafePlan(tb)
	if op.plan == nil || op.planArgs == "" {
		t.Fatalf("plan = %v, args = %q", op.plan != nil, op.planArgs)
	}
	if len(*seen) != 1 {
		t.Fatalf("plan sent %d requests, want 1", len(*seen))
	}
	a.opsSafeAskReal(tb)

	// Edit the form: the old plan is no longer a plan for these arguments.
	opsSetField(tb, "content", "second")
	a.opsSafeExecute(tb)
	if len(*seen) != 1 {
		t.Fatalf("a changed form ran the old plan: %+v", *seen)
	}
	if !strings.Contains(op.err, "重新 Plan") {
		t.Fatalf("err = %q, want a re-plan hint", op.err)
	}

	// Rendering the pane drops the stale plan and the armed confirmation.
	opsSetField(tb, "content", "third")
	tt := ui.NewTester(a.view, 1100, 700)
	if op.plan != nil {
		t.Fatal("the view kept a plan the form no longer matches")
	}
	if op.awaitConfirm || tt.HasText("确认执行：") {
		t.Fatal("the view kept the armed confirmation")
	}

	// Planning again makes it executable, and the request carries the new
	// arguments.
	*seen = nil
	a.opsSafePlan(tb)
	if op.plan == nil || op.err != "" {
		t.Fatalf("re-plan: plan = %v err = %q", op.plan != nil, op.err)
	}
	if len(*seen) == 1 {
		if !strings.Contains((*seen)[0].Command[0], "/etc/motd") {
			t.Fatalf("the guard did not carry the plan's path: %q", (*seen)[0].Command[0])
		}
	}
	a.opsSafeExecute(tb)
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
	seen := stubOpsCall(tb, func(req proto.Request) opsResult {
		if len(req.Command) > 0 && req.Command[0] == facts.CollectCommand {
			return opsResult{stdout: opsFactsGolden}
		}
		return opsResult{stdout: "backup: /var/backups/hufu-ssh/motd.20260101-000000\n"}
	})
	a.showOps(tb)
	tb.opsPane.tab = opsTabRunbook

	tt := ui.NewTester(a.view, 1100, 700)
	if !tt.HasText("选一个 runbook 预览它的步骤") {
		t.Fatalf("runbook empty state missing: %v", tt.Texts())
	}
	if !tt.HasText("ops-test") {
		t.Fatalf("the user runbook is not listed: %v", tt.Texts())
	}

	a.opsSelectRunbook(tb, "ops-test")
	op := tb.opsPane
	if op.rb == nil || len(op.rb.Steps) != 2 {
		t.Fatalf("preview = %+v", op.rb)
	}
	tt.Frame()
	for _, want := range []string{"collect facts", "write motd", "dry-run", "真实运行", "还没有 runbook 运行记录"} {
		if !tt.HasText(want) {
			t.Fatalf("preview is missing %q: %v", want, tt.Texts())
		}
	}

	// Dry-run: one facts collect and one guard, no approval asked.
	a.opsRunbookStart(tb, true)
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
	a.opsRunbookAskReal(tb)
	if len(*seen) != 0 || !op.rbConfirm {
		t.Fatalf("arming the confirmation sent %d requests, confirm = %v", len(*seen), op.rbConfirm)
	}
	tt.Frame()
	if !tt.HasText("确认真实运行：") {
		t.Fatalf("runbook confirm strip missing: %v", tt.Texts())
	}
	a.opsRunbookStart(tb, false)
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
	a.opsRunbookAskReal(tb)
	a.opsRunbookCancel(tb)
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
	for _, file := range []string{"ops.go", "runbook.go"} {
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
	// The keys the view passes through tr() as a variable (the tab labels) and
	// the confirm strips cannot be found by the scan.
	for _, zh := range []string{
		"运维", "巡检", "事实", "安全动作", "Runbook", "确认执行：", "确认真实运行：",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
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
	stubOpsCall(tb, opsAnswerFacts)
	a.showOps(tb)
	// readyApp resets the language to zh, so switch after building it.
	setLanguage("en")
	op := tb.opsPane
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
	// The runbook tab lists the bundled runbooks, whose titles are content, so
	// it is checked by its own English labels below instead of this sweep.
	for _, tab := range []string{opsTabChecks, opsTabFacts, opsTabSafe} {
		op.tab = tab
		tt := ui.NewTester(a.view, 1200, 760)
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("ops tab %s leaked Chinese: %q", tab, text)
			}
		}
	}

	// With a runbook picked, the pane's own words are English too; the
	// bundled runbooks' titles are content and stay as authored.
	op.rb = &rb
	op.rbSel = "rb-en"
	op.tab = opsTabRunbook
	tt := ui.NewTester(a.view, 1200, 760)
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
	stubOpsCall(tb, nil)
	a.showOps(tb)
	// readyApp resets the language to zh, so switch after building it.
	setLanguage("en")
	op := tb.opsPane
	op.tab = opsTabSafe
	op.safeSel = "ssh_safe_write"
	op.fields = []opsField{{name: "path", kind: "string", required: true, desc: "remote file"}}
	op.plan = &safeops.Spec{
		Tool: "ssh_safe_write", Plan: []string{"write /etc/motd"},
		Backup: "/var/backups/motd", Rollback: "cp -a /var/backups/motd /etc/motd",
		Guard: "true", Real: "echo hi", Dry: "echo dry",
	}
	op.planOut = "guard ok"
	// The plan belongs to the arguments in the form (review S1).
	op.planArgs = opsArgsKey(op.fields, "prod", false, true)
	op.safeOut = "wrote /etc/motd"
	op.safeApproval = "approved"

	// Before the confirmation is armed, the pane offers the next step.
	op.awaitConfirm = false
	tt := ui.NewTester(a.view, 1200, 760)
	for _, want := range []string{
		"Plan (read-only guards)", "Prepare to run", "Plan", "Backup", "Rollback",
		"Read-only guards", "guard ok", "Result", "Approval", "approved", "wrote /etc/motd",
	} {
		if !tt.HasText(want) {
			t.Fatalf("English safe view is missing %q: %v", want, tt.Texts())
		}
	}
	// Armed: the confirm strip is English too.
	op.awaitConfirm = true
	tt.Frame()
	for _, want := range []string{"Run now: ssh_safe_write", "Confirm", "Cancel"} {
		if !tt.HasText(want) {
			t.Fatalf("English confirm strip is missing %q: %v", want, tt.Texts())
		}
	}
}
