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

	// expanded is the rule row whose panel is open under the table ("" while
	// every row is folded): one row at a time, folded by a backend switch or a
	// fresh read.
	expanded string

	// The delete flow of a rule row: the plan built for the open row, whether
	// 准备执行 armed it and its refusal text. A plan belongs to the row it was
	// built from, so folding the row or switching backend drops it.
	delPlan    *firewall.Plan
	delConfirm bool
	delErr     string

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

	// The last change and what the host answered. resultFrom says which card
	// ran it: "form" (the port form's result sits under the plan, where it
	// always did) or "delete" (a rule delete's result sits right under the
	// rules table, where the click was).
	executed   string
	out        string
	approval   string
	resultAt   time.Time
	resultFrom string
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
		fw.expanded = ""
		fw.delPlan = nil
		fw.delConfirm = false
		fw.delErr = ""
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
	fw.expanded = ""
	fw.delPlan = nil
	fw.delConfirm = false
	fw.delErr = ""
	// The last change belonged to the backend shown before: its result goes
	// with it, so the new backend's page never shows another tool's answer.
	fw.resultFrom = ""
	fw.executed = ""
	fw.out = ""
	fw.approval = ""
	fw.resultAt = time.Time{}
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
			// A row that is no longer there cannot stay open (a delete's
			// re-read): its plan goes with it.
			if fw.expanded != "" && !fwHasRow(fwRuleRows(fw.rules), fw.expanded) {
				fw.expanded = ""
				fw.delPlan = nil
				fw.delConfirm = false
			}
		}
		a.invalidate()
	}
	fwAsync(a, work, apply)
}

// systemFirewallPlan validates the form and builds the exact commands locally:
// nothing is sent to the host, so planning is free to fail and try again.
// One armed change at a time: a rule delete that was still planned goes.
func (a *App) systemFirewallPlan(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	fw.plan = nil
	fw.planKey = ""
	fw.confirm = false
	fw.formErr = ""
	fw.delPlan = nil
	fw.delConfirm = false
	fw.delErr = ""
	fw.expanded = ""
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
	fw.resultFrom = "form"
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

// ── deleting one rule (firewalld / ufw only) ──────────────────────────────

// fwRow is one row of the rules table: the key a row is opened by and the
// rule the panel under it acts on.
type fwRow struct {
	key  string
	rule firewall.Rule
}

// fwRowKey names one rule row: the kind and its identity, with the row's
// index only where two rows of one table could really be identical. A ufw row
// is named by the number `ufw status` printed, or by its three columns when
// the host printed no numbers. Two rows of one table never share a key.
func fwRowKey(r firewall.Rule, i int) string {
	switch r.Kind {
	case firewall.KindPort:
		return "port:" + r.Target
	case firewall.KindService:
		return "service:" + r.Target
	case firewall.KindInterface:
		return "iface:" + r.Target
	case firewall.KindRich:
		return fmt.Sprintf("rich:%d", i)
	case firewall.KindUfw:
		if r.Note != "" {
			return "ufw:" + r.Note
		}
		return "ufw:" + r.Target + "|" + r.Action + "|" + r.Source
	}
	return fmt.Sprintf("row:%d", i)
}

// fwRuleRows is the table's rows for the ruleset shown.
func fwRuleRows(r firewall.Rules) []fwRow {
	rules := r.Rows()
	rows := make([]fwRow, 0, len(rules))
	for i, rule := range rules {
		rows = append(rows, fwRow{key: fwRowKey(rule, i), rule: rule})
	}
	return rows
}

// fwHasRow reports whether rows still holds key: a re-read folds a row that
// the host no longer has.
func fwHasRow(rows []fwRow, key string) bool {
	for _, row := range rows {
		if row.key == key {
			return true
		}
	}
	return false
}

// fwRuleWhyText words why a rule row is read-only (a firewall.Why code).
func fwRuleWhyText(why string) string {
	switch why {
	case firewall.WhyReadOnlyBackend:
		return tr("这个防火墙后端只读，本版本不改它的规则")
	case firewall.WhyForwardRule:
		return tr("ufw 的转发（FWD）规则不在这里删除")
	case firewall.WhyUnparsedRule:
		return tr("这条规则对不上可安全重建的字段，只展示原文")
	}
	return tr("这条规则只读")
}

// fwDeleteErrorText words a refused delete plan (a firewall.DeleteError).
func fwDeleteErrorText(err error) string {
	var de *firewall.DeleteError
	if errors.As(err, &de) {
		switch de.Reason {
		case firewall.DeleteReasonBackend:
			return fmt.Sprintf(tr("%s 不能在这里删除：本版本不改这个后端的规则"), de.Detail)
		case firewall.DeleteReasonRule:
			return fmt.Sprintf(tr("这条规则不能安全删除：%q 对不上可重建的字段"), de.Detail)
		}
	}
	return tr("无法生成删除计划：") + err.Error()
}

// systemFirewallToggleRule opens or folds one rule row's panel: one row at a
// time, a second click folds it. A pending delete plan belongs to the row it
// was built for, so folding or switching rows drops it (its confirmation
// strip on the pane goes with it).
func (a *App) systemFirewallToggleRule(tb *terminalTab, key string) {
	fw := tb.systemPane.firewallState()
	if fw.expanded == key {
		fw.expanded = ""
	} else {
		fw.expanded = key
	}
	fw.delPlan = nil
	fw.delConfirm = false
	fw.delErr = ""
	a.invalidate()
}

// systemFirewallAskDelete builds the delete plan for one rule row locally:
// nothing is sent to the host, and 准备执行 → 确认 is the only path to it.
//
// A rule delete is permanent for firewalld: the rule is removed from the
// saved configuration and the --reload that follows applies it (a runtime-only
// leftover is cleared by that same reload). ufw has no such split.
func (a *App) systemFirewallAskDelete(tb *terminalTab, rule firewall.Rule, key string) {
	fw := tb.systemPane.firewallState()
	fw.delPlan = nil
	fw.delConfirm = false
	fw.delErr = ""
	plan, err := firewall.DeletePlan(fw.backend, rule, true)
	if err != nil {
		fw.delErr = fwDeleteErrorText(err)
		a.invalidate()
		return
	}
	// One armed change at a time: a form plan left on screen would describe
	// something else than the delete the operator just asked for.
	fw.plan = nil
	fw.planKey = ""
	fw.confirm = false
	fw.formErr = ""
	fw.expanded = key
	fw.delPlan = &plan
	a.invalidate()
}

// systemFirewallCancelDelete drops the armed rule delete: nothing was sent.
func (a *App) systemFirewallCancelDelete(tb *terminalTab) {
	fw := tb.systemPane.firewallState()
	fw.delPlan = nil
	fw.delConfirm = false
	a.invalidate()
}

// systemFirewallExecuteDelete sends the armed rule delete through
// hooks.write(..., true) — RequireApproval, so the daemon asks the human and
// the audit trail records it — and then re-reads the rules, so the table shows
// what the host now has. The result lands right under the rules table.
func (a *App) systemFirewallExecuteDelete(tb *terminalTab) {
	sp := tb.systemPane
	fw := sp.firewallState()
	fw.delConfirm = false
	if fw.delPlan == nil {
		fw.delErr = tr("删除计划已失效，请重新生成")
		a.invalidate()
		return
	}
	script := fw.delPlan.Script()
	fw.gen++
	gen := fw.gen
	sp.busy = true
	fw.busy = true
	sp.err = ""
	fw.delErr = ""
	fw.executed = script
	fw.out = ""
	fw.approval = ""
	fw.resultAt = time.Time{}
	fw.resultFrom = "delete"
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
			// The plan is spent either way: the rule may or may not have
			// changed, so a retry starts from a fresh plan.
			sp.err = err.Error()
			a.invalidate()
			return
		}
		fw.delPlan = nil
		fw.expanded = ""
		sp.err = ""
		a.invalidate()
		a.systemFirewallRead(tb)
	}
	fwAsync(a, work, apply)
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
	var bars []systemConfirmBar
	if fw.plan != nil && fw.confirm {
		bars = append(bars, systemConfirmBar{
			title:  tr("修改防火墙规则") + " · " + fw.backend,
			cmd:    fw.plan.Script(),
			danger: true,
			busy:   fw.busy,
			onYes:  func() { a.systemFirewallExecute(tb) },
			onNo: func() {
				fw.confirm = false
				a.invalidate()
			},
		})
	}
	if fw.delPlan != nil && fw.delConfirm {
		bars = append(bars, systemConfirmBar{
			title:  tr("删除防火墙规则") + " · " + fw.backend,
			cmd:    fw.delPlan.Script(),
			danger: true,
			busy:   fw.busy,
			onYes:  func() { a.systemFirewallExecuteDelete(tb) },
			onNo:   func() { a.systemFirewallCancelDelete(tb) },
		})
	}
	return bars
}

// ── view ───────────────────────────────────────────────────────────────────

// Column widths of the write form and of the rules table.
//
// The rules table closes with the fold marker column (panelsChevronW, 22 DIP,
// the same column every other expandable table in the window ends in), with an
// empty header cell of that width so the columns above the rows line up.
const (
	fwLabelW      = 96  // the form's label column
	fwRuleActionW = 96  // 动作: "accept" / "ALLOW IN" …
	fwRuleTargetW = 150 // 端口或目标
	fwRuleNoteW   = 96  // 备注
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
	// The rules come first: they are where a rule is opened and deleted, and
	// the result of such a delete is drawn right under them.
	a.systemFirewallRulesCard(c, t, tb, fw)
	if fw.resultFrom == "delete" {
		a.systemFirewallResultView(c, t, fw)
	}
	if !firewall.Writable(fw.backend) {
		ctCard(c, t, 0).Children(func() {
			ui.Text(c, fmt.Sprintf(tr("本版本不提供 %s 的直接写入（规则复杂，误写会断连）；启停防火墙服务请到『服务』页。"), fw.backend)).
				FontSize(fontSmall).TextColor(t.TextMuted)
		})
		return
	}
	a.systemFirewallFormCard(c, t, tb, fw)
	a.systemFirewallPlanView(c, t, tb, fw)
	if fw.resultFrom == "form" {
		a.systemFirewallResultView(c, t, fw)
	}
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

// systemFirewallRulesCard shows the selected backend's rules. firewalld and
// ufw come back as rows of one table (动作 / 端口或目标 / 来源 / 备注, with the
// fold marker at the end of every row): a click on a row opens that rule's
// panel under it — the rule's own text, and the delete button for a backend
// this version may change. nftables and iptables are read-only here: their
// ruleset is a whole language, so it is shown verbatim under a 只读 caption
// and never gets a button. An answer the parser did not recognise is shown as
// the command's own text.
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
			fwFirewalldZoneLine(c, t, r)
		case firewall.Ufw:
			fwUfwStatusLine(c, t, r)
		default:
			// nftables and iptables: read-only, the ruleset verbatim.
			ui.Text(c, tr("原始规则（只读）")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			if fw.backend == firewall.Nftables {
				fwNftRows(c, t, r)
			} else {
				fwIptablesRows(c, t, r)
			}
			return
		}
		rows := fwRuleRows(r)
		if len(rows) == 0 {
			ui.Text(c, tr("没有规则")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("动作"), fwRuleActionW, false)
			ctColHeader(c, t, tr("端口或目标"), fwRuleTargetW, false)
			ctColHeader(c, t, tr("来源"), 0, true)
			ctColHeader(c, t, tr("备注"), fwRuleNoteW, false)
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		for i := range rows {
			a.fwRuleRow(c, t, tb, fw, rows[i])
			if i < len(rows)-1 {
				ui.Divider(c)
			}
		}
	})
}

// fwFirewalldZoneLine is the zone a firewalld rules table belongs to.
func fwFirewalldZoneLine(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	state := tr("未生效")
	if r.ZoneActive {
		state = tr("生效")
	}
	ui.Text(c, fmt.Sprintf(tr("区域 %s（%s）"), r.Zone, state)).FontSize(fontBody).Bold().SingleLine()
	if r.Target != "" {
		ui.Text(c, fmt.Sprintf(tr("目标：%s"), r.Target)).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
	}
}

// fwUfwStatusLine is the status and default policy above the ufw rules table.
func fwUfwStatusLine(c *ui.Context, t *ui.Theme, r firewall.Rules) {
	status := tr("未运行")
	if r.Status == "active" {
		status = tr("在跑")
	}
	ui.Text(c, fmt.Sprintf(tr("状态：%s"), status)).FontSize(fontBody).Bold().SingleLine()
	if r.DefaultIn != "" || r.DefaultOut != "" {
		ui.Text(c, fmt.Sprintf(tr("默认策略：入 %s / 出 %s"), r.DefaultIn, r.DefaultOut)).
			FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
	}
}

// fwRuleRow is one rule row: a list entry only — 动作, 端口或目标, 来源 and 备注
// — with the fold marker at its end. A click opens the rule's panel right
// under it and a second click folds it; one row is open at a time. A rule
// this version cannot delete says why in its tooltip.
func (a *App) fwRuleRow(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState, row fwRow) {
	r := row.rule
	open := fw.expanded == row.key
	clicked := panelsRow(c, t, "sys:fw:row:"+row.key, open, func() {
		ui.Text(c, r.Action).Width(fwRuleActionW).FontSize(fontMicro).TextColor(t.Text).SingleLine().
			Tooltip(r.Action)
		target := r.Target
		if target == "" {
			target = tr("（见原文）")
		}
		tip := target + tr(" · 点击展开规则原文")
		if firewall.Writable(fw.backend) && !r.Deletable {
			tip = target + tr(" · 只读：") + fwRuleWhyText(r.Why)
		}
		ui.Text(c, target).Width(fwRuleTargetW).FontSize(fontSmall).TextColor(t.Text).SingleLine().Tooltip(tip)
		source := r.Source
		if source == "" {
			source = tr("任意")
		}
		ui.Text(c, source).Grow(1).Shrink(1).FontSize(fontSmall).TextColor(t.Text).
			SingleLine().Tooltip(source)
		ui.Text(c, r.Note).Width(fwRuleNoteW).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().
			Tooltip(r.Note)
	})
	if clicked {
		a.systemFirewallToggleRule(tb, row.key)
		open = fw.expanded == row.key
	}
	if !open {
		return
	}
	a.fwRulePanel(c, t, tb, fw, row)
}

// fwRulePanel is the panel under an open rule row: the rule's own text (the
// 原文 block, read-only) and, for a backend this version may change, the
// delete button — or why the rule cannot be deleted. 删除这条规则 builds the
// plan locally, 准备执行 arms the pane's confirmation strip and 确认 sends the
// command with RequireApproval (systemFirewallExecuteDelete).
func (a *App) fwRulePanel(c *ui.Context, t *ui.Theme, tb *terminalTab, fw *firewallState, row fwRow) {
	r := row.rule
	panelsExpand(c, t, func() {
		text := r.Text
		if strings.TrimSpace(text) == "" {
			text = r.Target
		}
		panelsDetail(c, t, tr("规则原文"), text)
		if !firewall.Writable(fw.backend) {
			ui.Text(c, fwRuleWhyText(firewall.WhyReadOnlyBackend)).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		if !r.Deletable {
			ui.Text(c, fwRuleWhyText(r.Why)).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		if fw.delErr != "" && fw.expanded == row.key {
			ui.Text(c, fw.delErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		panelsActions(c, func() {
			ctButton(c, t, "sys:fw:del:"+row.key, tr("删除这条规则"), ctButtonRowDanger,
				tr("先生成删除这条规则的计划，确认后才会改主机"), func() {
					a.systemFirewallAskDelete(tb, r, row.key)
				})
		})
		if fw.delPlan != nil && fw.expanded == row.key {
			for _, cmd := range fw.delPlan.Commands {
				ui.Text(c, cmd).Font(mono).FontSize(fontSmall).Tooltip(cmd)
			}
			if !fw.delConfirm {
				ctButton(c, t, "sys:fw:del:ask", tr("准备执行"), ctButtonPlain, tr("准备执行"), func() {
					fw.delConfirm = true
					a.invalidate()
				})
			} else {
				// The command and 确认 are on the pane's strip below the page.
				ui.Text(c, tr("确认条在页面底部：点「确认」才会改主机。")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
		}
	})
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
