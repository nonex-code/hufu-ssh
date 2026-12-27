package gui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/firewall"
)

// The firewall sub view of the 系统 pane. It is backend-compatible because a
// host rarely runs just one firewall: one read-only probe script says which
// tools are installed and which is in force, the operator may look at any
// installed backend's rules, and only firewalld and ufw get a write form.
// nftables and iptables are read-only here: a wrong table rewrite cuts the
// operator off the host. Starting and stopping the services is the 服务 sub
// view's job, not this one.
//
// Every write is plan-first: 生成计划 builds the exact command from validated
// input locally, 准备执行 opens the confirmation strip that shows the command,
// and 确认 sends it through hooks.write(..., true) — RequireApproval, so the
// daemon asks the human and the audit trail records it. Reads go through
// hooks.run and never ask for approval.

// firewallState is the 防火墙 sub view's state: what the probe found, which
// backend is being viewed, its parsed rules and the pending change. Reached
// through systemPane.firewallState().
type firewallState struct {
	// gen drops a late answer: a new probe or read bumps it and an old job
	// cannot overwrite the newer state.
	gen int32
	// busy is this sub view's own in-flight guard: the pane's sp.busy is
	// shared with the other two sub views (a 定时任务 read in flight must not
	// turn a switch to 防火墙 into a silent no-op) and is only the header's
	// 读取中… marker.
	busy bool

	probed bool
	probe  firewall.Probe

	// backend is the one whose rules are shown: the one in force after a
	// probe, or what the operator picked by hand from the installed list.
	backend string
	rules   firewall.Rules
	rulesAt time.Time

	// The write form (firewalld / ufw only).
	action    string // firewall.Open | firewall.Close
	port      string
	proto     string
	permanent bool
	formErr   string

	// plan is what 生成计划 built; planKey fingerprints the form it was built
	// from, so an edit afterwards cannot run a command the form no longer
	// describes.
	plan    *firewall.Plan
	planKey string
	confirm bool

	// The last change and what the host answered.
	executed string
	out      string
	approval string
	resultAt time.Time
}

// currentAction is the form's action, 打开端口 by default.
func (f *firewallState) currentAction() string {
	if f.action == "" {
		return string(firewall.Open)
	}
	return f.action
}

// currentProto is the form's protocol, tcp by default.
func (f *firewallState) currentProto() string {
	if f.proto == "" {
		return firewall.DefaultProto
	}
	return f.proto
}

// fwAsync runs the remote call off the main thread and applies the answer on
// it; headless (tests) it runs inline, the way the container pane does, so a
// test finds the view filled when the call returns.
func fwAsync(a *App, work func() error, apply func(err error)) {
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		err := work()
		a.onMain(func() { apply(err) })
	}()
}

// refreshSystemFirewall reads the firewall sub view: one read-only probe says
// which tools the host has and which is in force, then the selected backend's
// rules are read. A backend the operator picked by hand stays selected while
// the host still has it.
func (a *App) refreshSystemFirewall(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	if fw.busy {
		return
	}
	sp.busy = true
	fw.busy = true
	sp.err = ""
	fw.gen++
	gen := fw.gen
	host := tb.host
	hooks := a.systemHooks(tb)
	a.invalidate()

	var out string
	work := func() error {
		var err error
		out, err = hooks.run(context.Background(), host, firewall.ProbeCommand, false, containerExecMaxBytes)
		return err
	}
	apply := func(err error) {
		if fw.gen != gen {
			return
		}
		sp.busy = false
		fw.busy = false
		if err != nil {
			sp.err = err.Error()
			fw.probed = false
			a.invalidate()
			return
		}
		fw.probed = true
		fw.probe = firewall.ParseProbe(out)
		backend := fw.backend
		if tool, ok := fw.probe.Tool(backend); !ok || !tool.Installed {
			backend = fw.probe.Effective
		}
		fw.backend = backend
		fw.rules = firewall.Rules{}
		fw.rulesAt = time.Time{}
		fw.plan = nil
		fw.planKey = ""
		fw.confirm = false
		fw.formErr = ""
		a.invalidate()
		if fw.backend != "" {
			a.systemFirewallRead(tb)
		}
	}
	fwAsync(a, work, apply)
}

// systemFirewallSelect switches which backend's rules are shown. The rules and
// any armed plan belonged to the backend shown before, so they are dropped.
func (a *App) systemFirewallSelect(tb *terminalTab, backend string) {
	sp := tb.systemPane
	fw := sp.firewallState()
	if fw.busy {
		return
	}
	sp.err = ""
	fw.backend = backend
	fw.rules = firewall.Rules{}
	fw.rulesAt = time.Time{}
	fw.plan = nil
	fw.planKey = ""
	fw.confirm = false
	fw.formErr = ""
	a.invalidate()
	a.systemFirewallRead(tb)
}

// systemFirewallRead reads the selected backend's rules with its own read-only
// command and parses them; an answer the parser cannot read is still kept,
// verbatim, for the view to show.
func (a *App) systemFirewallRead(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	if fw.busy || fw.backend == "" {
		return
	}
	sp.busy = true
	fw.busy = true
	fw.gen++
	gen := fw.gen
	host := tb.host
	backend := fw.backend
	cmd := firewall.ReadCommand(backend)
	hooks := a.systemHooks(tb)
	a.invalidate()

	var out string
	work := func() error {
		var err error
		out, err = hooks.run(context.Background(), host, cmd, false, containerExecMaxBytes)
		return err
	}
	apply := func(err error) {
		if fw.gen != gen {
			return
		}
		sp.busy = false
		fw.busy = false
		fw.rulesAt = time.Now()
		if err != nil {
			// The tool's own refusal and exit code are the banner's; the card
			// stays empty instead of showing an empty ruleset.
			sp.err = err.Error()
			fw.rules = firewall.Rules{Backend: backend}
		} else {
			sp.err = ""
			fw.rules = firewall.ParseRules(backend, out)
		}
		a.invalidate()
	}
	fwAsync(a, work, apply)
}

// systemFirewallPlan validates the form and builds the exact commands locally:
// nothing is sent to the host, so planning is free to fail and try again.
func (a *App) systemFirewallPlan(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	fw.plan = nil
	fw.planKey = ""
	fw.confirm = false
	fw.formErr = ""
	plan, err := firewall.BuildPlan(fw.backend, firewall.Action(fw.currentAction()), fw.port, fw.currentProto(), fw.permanent)
	if err != nil {
		fw.formErr = fwPlanErrorText(err)
		a.invalidate()
		return
	}
	fw.plan = &plan
	fw.planKey = fwPlanKey(fw)
	a.invalidate()
}

// systemFirewallExecute sends the planned command with RequireApproval, so the
// daemon asks the human once more and the audit trail records it. After a
// successful change the rules are read again so the view shows the new state.
func (a *App) systemFirewallExecute(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	fw.confirm = false
	if fw.plan == nil || fw.planKey != fwPlanKey(fw) {
		fw.formErr = tr("参数已改，请重新生成计划")
		a.invalidate()
		return
	}
	script := fw.plan.Script()
	fw.gen++
	gen := fw.gen
	sp.busy = true
	fw.busy = true
	sp.err = ""
	fw.formErr = ""
	fw.executed = script
	fw.out = ""
	fw.approval = ""
	fw.resultAt = time.Time{}
	host := tb.host
	hooks := a.systemHooks(tb)
	a.invalidate()

	var approval, out string
	work := func() error {
		var err error
		approval, out, err = hooks.write(context.Background(), host, script, true)
		return err
	}
	apply := func(err error) {
		if fw.gen != gen {
			return
		}
		sp.busy = false
		fw.busy = false
		fw.approval = approval
		fw.out = strings.TrimSpace(out)
		fw.resultAt = time.Now()
		if err != nil {
			// A failed change keeps the plan: the operator can look at the
			// host's own words and retry through 准备执行 → 确认 without
			// rebuilding the form.
			sp.err = err.Error()
			a.invalidate()
			return
		}
		// A plan that ran is spent: another change must be planned again.
		fw.plan = nil
		fw.planKey = ""
		sp.err = ""
		a.invalidate()
		a.systemFirewallRead(tb)
	}
	fwAsync(a, work, apply)
}

// fwPlanKey fingerprints the form a plan was built from.
func fwPlanKey(fw *firewallState) string {
	return strings.Join([]string{
		fw.backend, fw.currentAction(), fw.currentProto(),
		strings.TrimSpace(fw.port), strconv.FormatBool(fw.permanent),
	}, "|")
}

// fwDropStalePlan forgets a plan the form no longer matches: the commands on
// screen would describe input that is no longer there.
func fwDropStalePlan(fw *firewallState) {
	if fw.plan == nil || fw.planKey == fwPlanKey(fw) {
		return
	}
	fw.plan = nil
	fw.planKey = ""
	fw.confirm = false
}

// fwPlanErrorText says why a port or protocol was refused. The pure package
// reports a reason code so its words are translated here.
func fwPlanErrorText(err error) string {
	var te *firewall.TargetError
	if errors.As(err, &te) {
		switch te.Reason {
		case firewall.ReasonPortSyntax:
			return fmt.Sprintf(tr("端口格式不对：%q"), te.Detail)
		case firewall.ReasonPortRange:
			return fmt.Sprintf(tr("端口超出范围（1-65535，或 a-b 且 a≤b）：%q"), te.Detail)
		case firewall.ReasonProto:
			return fmt.Sprintf(tr("协议只能是 tcp/udp/sctp/dccp：%q"), te.Detail)
		}
	}
	return tr("无法生成计划：") + err.Error()
}

// ── confirmation & view ────────────────────────────────────────────────────

// firewallConfirms hands the pane the armed firewall change: the plan that was
// generated and 准备执行 asked about. The pane's confirmation strip shows the
// exact script and the 确认 button; this file draws no strip of its own.
func (a *App) firewallConfirms(tb *terminalTab) []systemConfirmBar {
	sp := tb.systemPane
	if sp == nil || sp.fw == nil {
		return nil
	}
	fw := sp.fw
	if fw.plan == nil || !fw.confirm {
		return nil
	}
	return []systemConfirmBar{{
		title:  tr("修改防火墙规则") + " · " + fw.backend,
		cmd:    fw.plan.Script(),
		danger: true,
		busy:   fw.busy,
		onYes:  func() { a.systemFirewallExecute(tb) },
		onNo: func() {
			fw.confirm = false
			a.invalidate()
		},
	}}
}

// ── view ───────────────────────────────────────────────────────────────────

// Column widths of the form and of the ufw rule table.
const (
	fwLabelW  = 96
	fwNumW    = 40
	fwToW     = 220
	fwActionW = 96
)

// fwSegment is one segment of a single-choice row: the click runs on only when
// the segment was not the chosen one.
func fwSegment(c *ui.Context, t *ui.Theme, key, label string, active bool, on func()) {
	el := ctSegment(c, t, key, label, active)
	if el.Clicked() && !active {
		on()
	}
}

// systemFirewallView renders the 防火墙 sub view of the 系统 pane.
func (a *App) systemFirewallView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	fwDropStalePlan(fw)
	if !fw.probed {
		ctCard(c, t, 1).Children(func() {
			ctEmptyState(c, t, "server", tr("还没有探测这台主机的防火墙"),
				tr("点右上『刷新』跑一次只读探测：看本机装了哪些防火墙工具、哪个在生效。"))
		})
		return
	}
	a.systemFirewallProbeCard(c, t, tb, fw)
	if fw.backend == "" {
		ctCard(c, t, 1).Children(func() {
			ctEmptyState(c, t, "server", tr("没有发现正在生效的防火墙"),
				tr("工具已安装但未运行、无权限读取，或本机没有可识别的防火墙工具；可点上面已安装的后端查看它的规则。"))
		})
		return
	}
	a.systemFirewallRulesCard(c, t, tb, fw)
	if !firewall.Writable(fw.backend) {
		ctCard(c, t, 0).Children(func() {
			ui.Text(c, fmt.Sprintf(tr("本版本不提供 %s 的直接写入（规则复杂，误写会断连）；启停防火墙服务请到『服务』页。"), fw.backend)).
				FontSize(fontSmall).TextColor(t.TextMuted)
		})
		return
	}
	a.systemFirewallFormCard(c, t, tb, fw)
	a.systemFirewallPlanView(c, t, tb, fw)
	a.systemFirewallResultView(c, t, fw)
}

// systemFirewallProbeCard is the top of the sub view: the installed backends
// as segments to switch which one is viewed, and each tool's own refusal or
// unit state. Which backend is in force is the pane header's summary line, so
// it is said once.
func (a *App) systemFirewallProbeCard(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState) {
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("防火墙工具")).FontSize(fontBody).Bold().SingleLine()
		installed := fw.probe.Installed()
		if len(installed) == 0 {
			ui.Text(c, tr("本机没有 firewalld / ufw / nftables / iptables 中的任何一个。")).
				FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		ctSegmented(c, t, func() {
			for _, tool := range installed {
				tool := tool
				fwSegment(c, t, "sys:fw:sel:"+tool.Name, tool.Name+" · "+fwToolState(tool), fw.backend == tool.Name, func() {
					a.systemFirewallSelect(tb, tool.Name)
				})
			}
		})
		for _, tool := range installed {
			if detail := fwToolDetail(tool); detail != "" {
				ui.Text(c, tool.Name+" · "+detail).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Tooltip(detail)
			}
		}
	})
}

// fwToolState is one backend's state in the operator's words.
func fwToolState(tool firewall.Tool) string {
	switch tool.State {
	case firewall.StatePermission:
		return tr("无权限")
	case firewall.StateError:
		return tr("读取失败")
	}
	if tool.Active {
		return tr("在跑")
	}
	return tr("未运行")
}

// fwToolDetail is the tool's own first line and its unit state, when there is
// one: a refusal is shown as the host wrote it.
func fwToolDetail(tool firewall.Tool) string {
	var parts []string
	if tool.State != "" && tool.Note != "" {
		parts = append(parts, tool.Note)
	}
	if tool.Service != "" {
		parts = append(parts, "systemctl: "+tool.Service)
	}
	return strings.Join(parts, " · ")
}

// systemFirewallRulesCard shows the selected backend's rules: parsed when the
// answer is a shape the parser knows, the command's own text when it is not.
func (a *App) systemFirewallRulesCard(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState) {
	sp := tb.systemPane
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(tr("%s 规则"), fw.backend)).FontSize(fontBody).Bold().SingleLine()
			if !fw.rulesAt.IsZero() {
				ui.Text(c, fmt.Sprintf(tr("读取于 %s"), fw.rulesAt.Format("15:04:05"))).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
		})
		r := fw.rules
		if r.Backend != fw.backend || !r.Parsed {
			switch {
			case strings.TrimSpace(r.Raw) != "":
				ui.Text(c, tr("未按结构解析，以下为命令原始输出：")).FontSize(fontSmall).TextColor(t.TextMuted)
				for _, line := range containerTextLines(r.Raw, 200) {
					ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(line)
				}
			case r.Backend == fw.backend && sp.err == "" && !fw.busy:
				ui.Text(c, tr("没有输出")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			return
		}
		switch fw.backend {
		case firewall.Firewalld:
			fwFirewalldRows(c, t, r)
		case firewall.Ufw:
			fwUfwRows(c, t, r)
		case firewall.Nftables:
			fwNftRows(c, t, r)
		default:
			fwIptablesRows(c, t, r)
		}
	})
}

func fwFirewalldRows(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	state := tr("未生效")
	if r.ZoneActive {
		state = tr("生效")
	}
	ui.Text(c, fmt.Sprintf(tr("区域 %s（%s）"), r.Zone, state)).FontSize(fontBody).Bold().SingleLine()
	if r.Target != "" {
		ui.Text(c, fmt.Sprintf(tr("目标：%s"), r.Target)).FontSize(fontSmall).SingleLine()
	}
	listRow := func(label, val string) {
		if val == "" {
			val = tr("没有")
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).Width(fwLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, val).Grow(1).FontSize(fontSmall).SingleLine()
		})
	}
	listRow(tr("接口"), strings.Join(r.Interfaces, " "))
	listRow(tr("服务"), strings.Join(r.Services, " "))
	listRow(tr("端口"), strings.Join(r.Ports, " "))
	if len(r.RichRules) > 0 {
		ui.Text(c, tr("富规则")).FontSize(fontMicro).TextColor(t.TextMuted)
		for _, line := range r.RichRules {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine()
		}
	}
}

func fwUfwRows(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	status := tr("未运行")
	if r.Status == "active" {
		status = tr("在跑")
	}
	ui.Text(c, fmt.Sprintf(tr("状态：%s"), status)).FontSize(fontBody).Bold().SingleLine()
	if r.DefaultIn != "" || r.DefaultOut != "" {
		ui.Text(c, fmt.Sprintf(tr("默认策略：入 %s / 出 %s"), r.DefaultIn, r.DefaultOut)).FontSize(fontSmall).SingleLine()
	}
	if len(r.UfwRules) == 0 {
		ui.Text(c, tr("没有规则")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctColHeader(c, t, tr("编号"), fwNumW, false)
		ctColHeader(c, t, tr("目标"), fwToW, false)
		ctColHeader(c, t, tr("动作"), fwActionW, false)
		ctColHeader(c, t, tr("来源"), 0, true)
	})
	ui.Divider(c)
	for _, rule := range r.UfwRules {
		rule := rule
		num := ""
		if rule.Number > 0 {
			num = strconv.Itoa(rule.Number)
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, num).Width(fwNumW).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, rule.To).Width(fwToW).FontSize(fontSmall).SingleLine().Tooltip(rule.To)
			ui.Text(c, rule.Action).Width(fwActionW).FontSize(fontSmall).SingleLine().Tooltip(rule.Action)
			ui.Text(c, rule.From).Grow(1).Shrink(1).FontSize(fontSmall).SingleLine().Tooltip(rule.From)
		})
	}
}

func fwNftRows(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	for _, table := range r.Tables {
		ui.Text(c, "table "+table.Name).Font(mono).FontSize(fontSmall).SingleLine().Tooltip("table " + table.Name)
		for _, chain := range table.Chains {
			ui.Text(c, "  chain "+chain.Name).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
				SingleLine().Tooltip(chain.Name)
			for _, rule := range chain.Rules {
				ui.Text(c, "    "+rule).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(rule)
			}
		}
	}
}

func fwIptablesRows(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	if len(r.Policies) > 0 {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).Children(func() {
			for _, p := range r.Policies {
				ui.Text(c, p.Chain+" → "+p.Target).FontSize(fontSmall).SingleLine()
			}
		})
	}
	for _, line := range r.Chains {
		ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(line)
	}
}

// systemFirewallFormCard is the write form, only for the two backends this
// version may change.
func (a *App) systemFirewallFormCard(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState) {
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("修改端口规则")).FontSize(fontBody).Bold().SingleLine()
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("动作")).Width(fwLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ctSegmented(c, t, func() {
				fwSegment(c, t, "sys:fw:act:open", tr("打开端口"), fw.currentAction() == string(firewall.Open), func() {
					fw.action = string(firewall.Open)
				})
				fwSegment(c, t, "sys:fw:act:close", tr("关闭端口"), fw.currentAction() == string(firewall.Close), func() {
					fw.action = string(firewall.Close)
				})
			})
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("端口或范围")).Width(fwLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ui.TextInput(c.Key("sys:fw:port"), &fw.port).Label(tr("防火墙端口或范围")).
				Placeholder(tr("例如 8080 或 8000-8010")).Grow(1).
				OnSubmit(func() { a.systemFirewallPlan(tb) })
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("协议")).Width(fwLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			ctSegmented(c, t, func() {
				for _, p := range firewall.Protocols {
					p := p
					fwSegment(c, t, "sys:fw:proto:"+p, p, fw.currentProto() == p, func() { fw.proto = p })
				}
			})
		})
		if fw.backend == firewall.Firewalld {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("生效方式")).Width(fwLabelW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				ctSegmented(c, t, func() {
					fwSegment(c, t, "sys:fw:perm:yes", tr("永久（--permanent + --reload）"), fw.permanent, func() { fw.permanent = true })
					fwSegment(c, t, "sys:fw:perm:no", tr("临时（立即生效，重启丢失）"), !fw.permanent, func() { fw.permanent = false })
				})
			})
		}
		if fw.formErr != "" {
			ui.Text(c, fw.formErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctButton(c, t, "sys:fw:plan", tr("生成计划"), ctButtonPrimary, tr("先生成计划、看准确命令，确认后才会改主机。"), func() {
				a.systemFirewallPlan(tb)
			})
			ui.Text(c, tr("先生成计划、看准确命令，确认后才会改主机。")).FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
}

// systemFirewallPlanView is the plan-first half of a write: the exact commands
// the change will run. 准备执行 asks the pane's confirmation strip (at the
// bottom of the page) to show the same script with 确认, and nothing is sent
// before 确认.
func (a *App) systemFirewallPlanView(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState) {
	if fw.plan == nil {
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("计划")).FontSize(fontBody).Bold().SingleLine()
			ui.Spacer(c)
			if !fw.confirm {
				ctButton(c, t, "sys:fw:ask", tr("准备执行"), ctButtonPlain, tr("准备执行"), func() {
					fw.confirm = true
					a.invalidate()
				})
			} else {
				// The command and 确认 are on the pane's strip below the page.
				ui.Text(c, tr("确认条在页面底部：点「确认」才会改主机。")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
		})
		for _, cmd := range fw.plan.Commands {
			ui.Text(c, cmd).Font(mono).FontSize(fontSmall).Tooltip(cmd)
		}
	})
}

// systemFirewallResultView is what the host answered to the last change: the
// command that ran, the approval verdict and the output in the mono face.
func (a *App) systemFirewallResultView(c *ui.Context, t *ui.Theme, fw *firewallState) {
	if fw.resultAt.IsZero() {
		return
	}
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("执行结果")).FontSize(fontBody).Bold().SingleLine()
		ui.Text(c, tr("执行命令")+": "+fw.executed).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
			SingleLine().Tooltip(fw.executed)
		if fw.approval != "" {
			ui.Text(c, tr("审批")+": "+fw.approval).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		for _, line := range containerTextLines(fw.out, 20) {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).SingleLine().Tooltip(line)
		}
	})
}
