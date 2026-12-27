package gui

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/firewall"
)

// ── fixtures ────────────────────────────────────────────────────────────────

// fwTestProbeFirewalld: firewalld is running, ufw is installed but inactive,
// iptables is readable with no rules, nft is not installed.
const fwTestProbeFirewalld = `## hufu-fw:firewalld
installed=1
rc=0
out=running
service=active
## hufu-fw:ufw
installed=1
rc=0
out=Status: inactive
service=active (exited)
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=1
rc=0
out=-P INPUT ACCEPT
rules=0
## hufu-fw:end
`

const fwTestFirewalldRules = `public (active)
  target: default
  icmp-block-inversion: no
  interfaces: eth0
  sources: 
  services: ssh dhcpv6-client
  ports: 8080/tcp
  protocols: 
  masquerade: no
  forward-ports: 
  source-ports: 
  icmp-blocks: 
  rich rules: 
`

const fwTestUfwVerbose = `Status: active
Logging: on (low)
Default: deny (incoming), allow (outgoing), disabled (routed)

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW IN    Anywhere
8080/tcp                   ALLOW IN    Anywhere
`

const fwTestUfwInactive = "Status: inactive\n"

const fwTestNftRules = `table ip filter {
	chain input {
		type filter hook input priority filter; policy accept;
		tcp dport 22 accept
	}
}
`

// fwTestRec records every read and write the sub view sends through the
// container hooks seam.
type fwTestRec struct {
	runCmds   []string
	wrote     []string
	approvals []bool
}

// fwTestStub answers the firewall commands from canned fixtures, the way a
// live host would; every other command answers with empty output so the
// sibling sub views of the pane stay out of the way.
func fwTestStub(tb *terminalTab, probe, firewalld, ufw, nft, iptables string) *fwTestRec {
	rec := &fwTestRec{}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		rec.runCmds = append(rec.runCmds, cmd)
		switch cmd {
		case firewall.ProbeCommand:
			return probe, nil
		case "firewall-cmd --list-all":
			return firewalld, nil
		case "ufw status verbose":
			return ufw, nil
		case "nft list ruleset":
			return nft, nil
		case "iptables -S":
			return iptables, nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		rec.wrote = append(rec.wrote, command)
		rec.approvals = append(rec.approvals, requireApproval)
		return "approved", "success\n", nil
	}
	return rec
}

// fwTestOpen opens the 系统 pane on the 防火墙 sub view with the hooks already
// stubbed, so the probe and the first read run inline (headless).
func fwTestOpen(tb *terminalTab) *App {
	tb.systemPane = &systemPane{tab: systemTabFirewall}
	a := containerTabApp(tb)
	a.showSystem(tb)
	return a
}

func fwTestTab() *terminalTab {
	return &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
}

// ── probe and read ──────────────────────────────────────────────────────────

// The probe is one read-only script: it picks the backend in force, reads its
// rules straight away, and lets the operator switch to any installed backend
// by hand, all without a single write or approval.
func TestSystemFirewallProbePicksEffectiveBackendAndReads(t *testing.T) {
	tb := fwTestTab()
	rec := fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	a := fwTestOpen(tb)
	fw := tb.systemPane.firewallState()

	if len(rec.wrote) != 0 {
		t.Fatalf("reading the firewall wrote to the host: %v", rec.wrote)
	}
	if want := []string{firewall.ProbeCommand, "firewall-cmd --list-all"}; !slices.Equal(rec.runCmds, want) {
		t.Fatalf("run commands = %q, want the probe then the effective backend's read %q", rec.runCmds, want)
	}
	if !fw.probed || fw.probe.Effective != firewall.Firewalld || fw.backend != firewall.Firewalld {
		t.Fatalf("probe = %+v effective = %q backend = %q", fw.probe, fw.probe.Effective, fw.backend)
	}
	if !fw.rules.Parsed || fw.rules.Zone != "public" {
		t.Fatalf("rules = %+v", fw.rules)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{
		"当前生效的：firewalld",
		"firewalld · 在跑",
		"ufw · 未运行",
		"iptables · 未运行",
		"public",
		"eth0",
		"8080/tcp",
		"ssh dhcpv6-client",
		"修改端口规则",
		"生成计划",
	} {
		if !tt.HasText(want) {
			t.Fatalf("firewall view is missing %q: %v", want, tt.Texts())
		}
	}

	// Switching by hand reads the other backend's rules with its own command.
	if err := tt.Click("ufw · 未运行"); err != nil {
		t.Fatalf("click the ufw segment: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if rec.runCmds[len(rec.runCmds)-1] != "ufw status verbose" {
		t.Fatalf("run commands = %q, want the ufw read last", rec.runCmds)
	}
	if fw.backend != firewall.Ufw || fw.rules.Backend != firewall.Ufw {
		t.Fatalf("backend = %q rules backend = %q", fw.backend, fw.rules.Backend)
	}
	if !tt.HasText("ufw 规则") || !tt.HasText("状态：未运行") {
		t.Fatalf("ufw view is missing its rules card: %v", tt.Texts())
	}
	// ufw has no --permanent choice: that is a firewalld flag only.
	if tt.HasText("生效方式") {
		t.Fatalf("the ufw form offers the firewalld permanent choice: %v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("switching backends wrote to the host: %v", rec.wrote)
	}

	// 刷新 re-probes and keeps the backend the operator picked while the host
	// still has it.
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click 刷新: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if fw.backend != firewall.Ufw {
		t.Fatalf("a refresh dropped the chosen backend to %q", fw.backend)
	}
	if rec.runCmds[len(rec.runCmds)-2] != firewall.ProbeCommand || rec.runCmds[len(rec.runCmds)-1] != "ufw status verbose" {
		t.Fatalf("refresh commands = %q, want probe then the ufw read", rec.runCmds)
	}
}

// The clicked segment of the 系统 pane switches the sub view and triggers the
// probe; a backend that disappeared from the host falls back to the one in
// force.
func TestSystemFirewallTabSwitchAndRefreshFallback(t *testing.T) {
	tb := fwTestTab()
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return "", nil
	})
	a := containerTabApp(tb)
	a.showSystem(tb) // opens on 定时任务
	if tb.systemPane.tab != systemTabSchedule {
		t.Fatalf("the pane opened on tab %v, want schedule", tb.systemPane.tab)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("防火墙"); err != nil {
		t.Fatalf("click 防火墙: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if tb.systemPane.tab != systemTabFirewall {
		t.Fatalf("tab = %v, want firewall", tb.systemPane.tab)
	}
	if !tt.HasText("没有发现正在生效的防火墙") {
		t.Fatalf("an empty stubbed host shows no empty state: %v", tt.Texts())
	}

	// Now with a host that answers: picking ufw then seeing it disappear makes
	// the refresh fall back to the backend the probe finds in force.
	tb2 := fwTestTab()
	probeOut := fwTestProbeFirewalld
	rec := &fwTestRec{}
	stubContainerHooks(tb2, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		rec.runCmds = append(rec.runCmds, cmd)
		switch cmd {
		case firewall.ProbeCommand:
			return probeOut, nil
		case "firewall-cmd --list-all":
			return fwTestFirewalldRules, nil
		case "ufw status verbose":
			return fwTestUfwInactive, nil
		}
		return "", nil
	})
	a2 := fwTestOpen(tb2)
	fw := tb2.systemPane.firewallState()
	a2.systemFirewallSelect(tb2, firewall.Ufw)
	if fw.backend != firewall.Ufw {
		t.Fatalf("backend = %q, want ufw after selecting it", fw.backend)
	}
	probeOut = strings.Replace(fwTestProbeFirewalld, "## hufu-fw:ufw\ninstalled=1", "## hufu-fw:ufw\ninstalled=0", 1)
	a2.refreshSystem(tb2)
	if fw.backend != firewall.Firewalld {
		t.Fatalf("backend = %q, want the effective firewalld once ufw is gone", fw.backend)
	}
	if rec.runCmds[len(rec.runCmds)-1] != "firewall-cmd --list-all" {
		t.Fatalf("run commands = %q, want the firewalld read last", rec.runCmds)
	}
}

// ── write: plan-first + RequireApproval ─────────────────────────────────────

// The whole write path: invalid input is refused in the page with a reason; a
// valid one builds the exact command locally; 准备执行 only opens the strip
// showing 将执行：<command>; 确认 sends it through hooks.write(..., true) and
// re-reads the rules.
func TestSystemFirewallWriteIsPlanFirstWithApproval(t *testing.T) {
	tb := fwTestTab()
	rec := fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	a := fwTestOpen(tb)
	fw := tb.systemPane.firewallState()
	tt := ui.NewTester(a.view, 1200, 900)
	rec.runCmds = nil

	// Refusals stay local and say why.
	fw.port = "70000"
	a.systemFirewallPlan(tb)
	if fw.plan != nil || !strings.Contains(fw.formErr, "超出范围") {
		t.Fatalf("port 70000: plan = %v err = %q", fw.plan != nil, fw.formErr)
	}
	tt.Frame()
	if !tt.HasText("超出范围") {
		t.Fatalf("the refusal is not on the page: %v", tt.Texts())
	}
	fw.port = "22; rm -rf /"
	a.systemFirewallPlan(tb)
	if fw.plan != nil || !strings.Contains(fw.formErr, "格式不对") {
		t.Fatalf("injection port: plan = %v err = %q", fw.plan != nil, fw.formErr)
	}
	fw.port = "8080"
	fw.proto = "icmp"
	a.systemFirewallPlan(tb)
	if fw.plan != nil || !strings.Contains(fw.formErr, "协议") {
		t.Fatalf("bad proto: plan = %v err = %q", fw.plan != nil, fw.formErr)
	}
	if len(rec.runCmds) != 0 || len(rec.wrote) != 0 {
		t.Fatalf("planning touched the host: run %q wrote %q", rec.runCmds, rec.wrote)
	}

	// A valid change: planning is local and shows the exact commands.
	fw.proto = "tcp"
	fw.action = string(firewall.Open)
	fw.permanent = true
	a.systemFirewallPlan(tb)
	if fw.formErr != "" || fw.plan == nil {
		t.Fatalf("plan = %v err = %q", fw.plan, fw.formErr)
	}
	wantScript := "firewall-cmd --permanent --add-port='8080/tcp' && firewall-cmd --reload"
	if got := fw.plan.Script(); got != wantScript {
		t.Fatalf("plan script = %q, want %q", got, wantScript)
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("generating the plan wrote to the host: %v", rec.wrote)
	}
	tt.Frame()
	for _, want := range []string{"firewall-cmd --permanent --add-port='8080/tcp'", "firewall-cmd --reload", "准备执行"} {
		if !tt.HasText(want) {
			t.Fatalf("plan view is missing %q: %v", want, tt.Texts())
		}
	}

	// 准备执行 opens the strip showing the exact command; nothing is sent.
	if err := tt.Click("准备执行"); err != nil {
		t.Fatalf("click 准备执行: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if len(rec.wrote) != 0 {
		t.Fatalf("arming the confirmation wrote to the host: %v", rec.wrote)
	}
	if !fw.confirm || !tt.HasText("将执行："+wantScript) {
		t.Fatalf("confirm strip missing: confirm=%v texts=%v", fw.confirm, tt.Texts())
	}
	// 取消 closes it without sending anything.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if fw.confirm || len(rec.wrote) != 0 || tt.HasText("将执行：") {
		t.Fatalf("取消 left confirm=%v wrote=%q", fw.confirm, rec.wrote)
	}
	if err := tt.Click("准备执行"); err != nil {
		t.Fatalf("click 准备执行 again: %v", err)
	}
	tt.Frame()
	tt.Frame()

	// Editing the form after planning must not run the old command.
	fw.port = "9090"
	a.systemFirewallExecute(tb)
	if len(rec.wrote) != 0 {
		t.Fatalf("a changed form ran the old plan: %v", rec.wrote)
	}
	if !strings.Contains(fw.formErr, "重新生成计划") {
		t.Fatalf("err = %q, want a re-plan hint", fw.formErr)
	}
	tt.Frame()
	tt.Frame()
	if fw.plan != nil || tt.HasText("将执行：") || tt.HasText("准备执行") {
		t.Fatalf("the view kept a stale plan: plan=%v texts=%v", fw.plan != nil, tt.Texts())
	}

	// Plan again from the page and confirm through the buttons.
	fw.port = "8080"
	if err := tt.Click("生成计划"); err != nil {
		t.Fatalf("click 生成计划: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if fw.plan == nil {
		t.Fatalf("生成计划 built no plan: err = %q", fw.formErr)
	}
	if err := tt.Click("准备执行"); err != nil {
		t.Fatalf("click 准备执行: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	tt.Frame()

	// The approved write, then the read-only refresh of the rules.
	if len(rec.wrote) != 1 || rec.wrote[0] != wantScript {
		t.Fatalf("wrote = %q, want the planned script verbatim", rec.wrote)
	}
	if !rec.approvals[0] {
		t.Fatal("the changing command must carry RequireApproval")
	}
	if got := rec.runCmds[len(rec.runCmds)-1]; got != "firewall-cmd --list-all" {
		t.Fatalf("run commands = %q, want the rules re-read after the write", rec.runCmds)
	}
	if fw.approval != "approved" || fw.plan != nil || fw.resultAt.IsZero() {
		t.Fatalf("result: approval=%q plan=%v at=%v", fw.approval, fw.plan != nil, fw.resultAt)
	}
	for _, want := range []string{"执行结果", "审批", "approved", "success", "执行命令", wantScript} {
		if !tt.HasText(want) {
			t.Fatalf("result view is missing %q: %v", want, tt.Texts())
		}
	}
}

// The pane's sp.busy is shared by the three sub views and is only the header's
// 读取中… marker: a read still in flight in another sub view must not turn a
// switch to 防火墙 into a silent no-op that leaves the page on its empty state.
func TestSystemFirewallIsNotBlockedByAnotherSubViewsInFlightRead(t *testing.T) {
	tb := fwTestTab()
	rec := fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	// As if 定时任务 had a read in flight when the pane switched to 防火墙.
	tb.systemPane = &systemPane{open: true, busy: true, tab: systemTabFirewall}
	a := containerTabApp(tb)
	a.refreshSystem(tb)
	fw := tb.systemPane.firewallState()
	if !fw.probed || fw.backend != firewall.Firewalld {
		t.Fatalf("the firewall sub view was skipped while another sub view was busy: probed=%v backend=%q", fw.probed, fw.backend)
	}
	if want := []string{firewall.ProbeCommand, "firewall-cmd --list-all"}; !slices.Equal(rec.runCmds, want) {
		t.Fatalf("run commands = %q, want %q", rec.runCmds, want)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	if tt.HasText("还没有探测这台主机的防火墙") || !tt.HasText("当前生效的：firewalld") {
		t.Fatalf("the firewall view is stuck on the empty state: %v", tt.Texts())
	}
	if fw.busy || tb.systemPane.busy {
		t.Fatalf("the refresh left a busy flag set: fw=%v pane=%v", fw.busy, tb.systemPane.busy)
	}
}

// A failed write keeps the host's exit code and message on the page (the pane
// banner) and does not pretend the rules changed by re-reading them.
func TestSystemFirewallWriteFailureStaysOnThePage(t *testing.T) {
	tb := fwTestTab()
	rec := fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	var wrote []string
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		if !requireApproval {
			t.Fatalf("a changing command was sent without RequireApproval: %q", command)
		}
		return "approved", "", fmt.Errorf("exit 1: Error: INVALID_ZONE: public")
	}
	a := fwTestOpen(tb)
	fw := tb.systemPane.firewallState()
	rec.runCmds = nil
	fw.port = "8080"
	a.systemFirewallPlan(tb)
	a.systemFirewallExecute(tb)
	if len(wrote) != 1 {
		t.Fatalf("wrote = %q, want one attempt", wrote)
	}
	if tb.systemPane.err != "exit 1: Error: INVALID_ZONE: public" {
		t.Fatalf("pane error = %q, want the exit code and message verbatim", tb.systemPane.err)
	}
	if len(rec.runCmds) != 0 {
		t.Fatalf("a failed write must not re-read the rules: %q", rec.runCmds)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{"exit 1: Error: INVALID_ZONE: public", "执行结果", "approved"} {
		if !tt.HasText(want) {
			t.Fatalf("the failure view is missing %q: %v", want, tt.Texts())
		}
	}
}

// ── ufw plan and the read-only backends ─────────────────────────────────────

// ufw plans by rule match (not by row number, which shifts) and writes a port
// range with ufw's own colon syntax; nftables has no write form and says why.
func TestSystemFirewallUfwPlanAndNftablesReadOnly(t *testing.T) {
	tb := fwTestTab()
	const probe = `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=1
rc=0
out=Status: active
service=active
## hufu-fw:nftables
installed=1
rc=0
out=table ip filter {
lines=5
service=inactive
## hufu-fw:iptables
installed=0
## hufu-fw:end
`
	rec := fwTestStub(tb, probe, "", fwTestUfwVerbose, fwTestNftRules, "")
	a := fwTestOpen(tb)
	fw := tb.systemPane.firewallState()
	if fw.probe.Effective != firewall.Ufw || fw.backend != firewall.Ufw {
		t.Fatalf("effective = %q backend = %q, want ufw", fw.probe.Effective, fw.backend)
	}
	if want := []string{firewall.ProbeCommand, "ufw status verbose"}; !slices.Equal(rec.runCmds, want) {
		t.Fatalf("run commands = %q, want %q", rec.runCmds, want)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{"当前生效的：ufw", "状态：在跑", "22/tcp", "8080/tcp", "打开端口", "生成计划"} {
		if !tt.HasText(want) {
			t.Fatalf("ufw view is missing %q: %v", want, tt.Texts())
		}
	}
	rec.runCmds = nil

	// A range: validated as a-b, written as a:b.
	fw.port = "8000-8010"
	fw.proto = "udp"
	fw.action = string(firewall.Open)
	a.systemFirewallPlan(tb)
	if fw.formErr != "" || fw.plan == nil {
		t.Fatalf("plan = %v err = %q", fw.plan, fw.formErr)
	}
	if got := fw.plan.Script(); got != "ufw allow '8000:8010/udp'" {
		t.Fatalf("ufw open range = %q", got)
	}
	fw.action = string(firewall.Close)
	a.systemFirewallPlan(tb)
	if got := fw.plan.Script(); got != "ufw delete allow '8000:8010/udp'" {
		t.Fatalf("ufw close range = %q", got)
	}
	if len(rec.runCmds) != 0 || len(rec.wrote) != 0 {
		t.Fatalf("planning touched the host: run %q wrote %q", rec.runCmds, rec.wrote)
	}

	// Switch to nftables by hand: its rules are shown, the page says it is
	// read-only, and there is no write form.
	if err := tt.Click("nftables · 在跑"); err != nil {
		t.Fatalf("click the nftables segment: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if fw.backend != firewall.Nftables || len(rec.runCmds) != 1 || rec.runCmds[0] != "nft list ruleset" {
		t.Fatalf("nftables read: backend = %q run = %q", fw.backend, rec.runCmds)
	}
	for _, want := range []string{"table ip filter", "chain input", "tcp dport 22 accept", "本版本不提供 nftables 的直接写入"} {
		if !tt.HasText(want) {
			t.Fatalf("nftables view is missing %q: %v", want, tt.Texts())
		}
	}
	for _, forbidden := range []string{"生成计划", "打开端口", "关闭端口", "准备执行"} {
		if tt.HasText(forbidden) {
			t.Fatalf("the read-only nftables view offers %q: %v", forbidden, tt.Texts())
		}
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("switching to a read-only backend wrote: %v", rec.wrote)
	}

	// The handler refuses a write for a read-only backend too.
	fw.action = string(firewall.Open)
	fw.port = "8080"
	fw.proto = "tcp"
	a.systemFirewallPlan(tb)
	if fw.plan != nil || fw.formErr == "" {
		t.Fatalf("nftables plan: plan=%v err=%q", fw.plan != nil, fw.formErr)
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("planning for nftables wrote to the host: %v", rec.wrote)
	}
}

// ── empty states, permission and unparseable answers ────────────────────────

// Nothing installed, nothing readable without root, a failed read and an
// answer the parser cannot read: each stays on the page verbatim and none of
// them turns into a page-wide error.
func TestSystemFirewallEmptyPermissionAndUnparseable(t *testing.T) {
	// (a) no firewall tools at all.
	tb := fwTestTab()
	rec := fwTestStub(tb, `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=0
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=0
## hufu-fw:end
`, "", "", "", "")
	a := fwTestOpen(tb)
	if !slices.Equal(rec.runCmds, []string{firewall.ProbeCommand}) {
		t.Fatalf("with no backend there is nothing to read: %q", rec.runCmds)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{
		"当前生效的：未发现",
		"本机没有 firewalld / ufw / nftables / iptables 中的任何一个。",
		"没有发现正在生效的防火墙",
	} {
		if !tt.HasText(want) {
			t.Fatalf("no-tools view is missing %q: %v", want, tt.Texts())
		}
	}

	// (b) installed but every read is refused for lack of permission.
	tb = fwTestTab()
	fwTestStub(tb, `## hufu-fw:firewalld
installed=1
rc=0
out=not running
service=inactive
## hufu-fw:ufw
installed=1
rc=1
out=ERROR: You need to be root to run this script
service=inactive
## hufu-fw:nftables
installed=1
rc=1
out=Error: Could not process rule: Operation not permitted
lines=0
service=inactive
## hufu-fw:iptables
installed=1
rc=1
out=iptables v1.8.7 (nf_tables): Permission denied (you must be root)
rules=0
## hufu-fw:end
`, "", "", "", "")
	a = fwTestOpen(tb)
	tt = ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{
		"当前生效的：未发现",
		"firewalld · 未运行",
		"ufw · 无权限",
		"nftables · 无权限",
		"iptables · 无权限",
		"ERROR: You need to be root to run this script",
		"没有发现正在生效的防火墙",
	} {
		if !tt.HasText(want) {
			t.Fatalf("permission view is missing %q: %v", want, tt.Texts())
		}
	}

	// (c) the read exits non-zero: the exit code and message are the banner.
	tb = fwTestTab()
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		if cmd == firewall.ProbeCommand {
			return fwTestProbeFirewalld, nil
		}
		return "", fmt.Errorf("exit 1: Failed to connect to bus")
	})
	a = fwTestOpen(tb)
	fw := tb.systemPane.firewallState()
	if tb.systemPane.err != "exit 1: Failed to connect to bus" {
		t.Fatalf("pane error = %q", tb.systemPane.err)
	}
	if fw.rules.Parsed {
		t.Fatalf("a failed read parsed as rules: %+v", fw.rules)
	}
	tt = ui.NewTester(a.view, 1200, 900)
	if !tt.HasText("exit 1: Failed to connect to bus") {
		t.Fatalf("the read failure is not on the page: %v", tt.Texts())
	}

	// (d) exit 0 with an answer the parser does not know: raw text + note.
	tb = fwTestTab()
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch cmd {
		case firewall.ProbeCommand:
			return fwTestProbeFirewalld, nil
		case "firewall-cmd --list-all":
			return "WARNING: backend switched to nftables mid-run\n", nil
		}
		return "", nil
	})
	a = fwTestOpen(tb)
	fw = tb.systemPane.firewallState()
	if fw.rules.Parsed || tb.systemPane.err != "" {
		t.Fatalf("unparseable answer: parsed=%v err=%q", fw.rules.Parsed, tb.systemPane.err)
	}
	tt = ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{"未按结构解析，以下为命令原始输出：", "WARNING: backend switched to nftables mid-run"} {
		if !tt.HasText(want) {
			t.Fatalf("unparseable view is missing %q: %v", want, tt.Texts())
		}
	}

	// (e) the probe request itself fails: the banner has the error and the
	// empty state stays.
	tb = fwTestTab()
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return "", fmt.Errorf("approval denied")
	})
	a = fwTestOpen(tb)
	fw = tb.systemPane.firewallState()
	if fw.probed || tb.systemPane.err != "approval denied" {
		t.Fatalf("probe failure: probed=%v err=%q", fw.probed, tb.systemPane.err)
	}
	tt = ui.NewTester(a.view, 1200, 900)
	for _, want := range []string{"approval denied", "还没有探测这台主机的防火墙"} {
		if !tt.HasText(want) {
			t.Fatalf("probe failure view is missing %q: %v", want, tt.Texts())
		}
	}
}

// ── language ────────────────────────────────────────────────────────────────

// Every tr("…") literal of system_firewall.go has an English entry, and the
// file's own language entries never duplicate a key that already exists.
func TestSystemFirewallLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	src, err := os.ReadFile("system_firewall.go")
	if err != nil {
		t.Fatalf("read system_firewall.go: %v", err)
	}
	keys := re.FindAllStringSubmatch(string(src), -1)
	if len(keys) == 0 {
		t.Fatal("no tr() literal found; the scan is broken")
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("missing English text for tr(%q)", m[1])
		}
	}
	// The shared keys the view uses through variables must exist too.
	for _, zh := range []string{"防火墙", "系统 · ", "刷新", "确认", "取消", "计划", "准备执行", "执行结果", "审批", "执行命令", "未运行", "没有输出", "没有", "目标", "端口", "服务"} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for the shared key %q", zh)
		}
	}
	langSrc, err := os.ReadFile("lang_system_firewall.go")
	if err != nil {
		t.Fatalf("read lang_system_firewall.go: %v", err)
	}
	for _, existing := range []string{`"防火墙":`, `"刷新":`, `"确认":`, `"取消":`, `"计划":`, `"准备执行":`} {
		if strings.Contains(string(langSrc), existing) {
			t.Errorf("lang_system_firewall.go repeats %s, which enCatalog already has", existing)
		}
	}
}

// The English firewall sub view shows no Chinese of its own: probe card, rules
// card, write form, plan, confirm strip and result.
func TestSystemFirewallEnglishHasNoChinese(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	tb := fwTestTab()
	fwTestStub(tb, fwTestProbeFirewalld, fwTestFirewalldRules, fwTestUfwInactive, fwTestNftRules, "")
	tb.systemPane = &systemPane{tab: systemTabFirewall}
	a := containerTabApp(tb)
	// readyApp resets the language to zh, so switch after building it.
	setLanguage("en")
	a.showSystem(tb)
	fw := tb.systemPane.firewallState()

	scan := func(step string, tt *ui.Tester) {
		t.Helper()
		for _, text := range tt.Texts() {
			if containsHan(text) {
				t.Fatalf("%s leaked Chinese: %q", step, text)
			}
		}
	}

	tt := ui.NewTester(a.view, 1200, 900)
	scan("probe", tt)
	for _, want := range []string{"In force: firewalld", "firewalld · in force", "ufw · not running", "Generate plan", "Open port"} {
		if !tt.HasText(want) {
			t.Fatalf("English firewall view is missing %q: %v", want, tt.Texts())
		}
	}

	// A refusal, written in English too.
	fw.port = "70000"
	a.systemFirewallPlan(tb)
	tt.Frame()
	scan("refusal", tt)
	if !tt.HasText("Port out of range") {
		t.Fatalf("English refusal missing: %v", tt.Texts())
	}

	// The plan, the confirmation strip and the result.
	fw.port = "8080"
	a.systemFirewallPlan(tb)
	tt.Frame()
	scan("plan", tt)
	if err := tt.Click("Prepare to run"); err != nil {
		t.Fatalf("click Prepare to run: %v", err)
	}
	tt.Frame()
	tt.Frame()
	scan("confirm", tt)
	for _, want := range []string{"Will run:", "Confirm", "Cancel"} {
		if !tt.HasText(want) {
			t.Fatalf("English confirm strip is missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Confirm"); err != nil {
		t.Fatalf("click Confirm: %v", err)
	}
	tt.Frame()
	tt.Frame()
	scan("result", tt)
	for _, want := range []string{"Result", "Approval", "approved"} {
		if !tt.HasText(want) {
			t.Fatalf("English result is missing %q: %v", want, tt.Texts())
		}
	}

	// The ufw view: its status words are translated as well.
	if err := tt.Click("ufw · not running"); err != nil {
		t.Fatalf("click the ufw segment: %v", err)
	}
	tt.Frame()
	tt.Frame()
	scan("ufw view", tt)
	if !tt.HasText("Status: not running") || !tt.HasText("No rules") {
		t.Fatalf("English ufw view is missing its rows: %v", tt.Texts())
	}
}
