package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// The changing half of the 防火墙 surface for the in-app AI (issue #44 phase
// 2): open or close one port on firewalld or ufw. The plan is built by
// firewall.BuildPlan — the very function the window's confirmation strip uses —
// so the two front ends can never disagree about the command; nftables and
// iptables writes are refused by that same builder and are never offered here.
// Plan-first: without confirm=true and dry_run=false the tool only probes (when
// the backend is auto), builds the plan and sends nothing; the real run is an
// ordinary OpExec carrying RequireApproval.
func init() { RegisterToolProvider(firewallWriteToolProvider) }

func firewallWriteToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{&sshFirewallWriteCallable{ep: ep}}
}

type sshFirewallWriteCallable struct{ ep ipc.Endpoint }

func (c *sshFirewallWriteCallable) Name() string { return "ssh_firewall_write" }

func (c *sshFirewallWriteCallable) Description() string {
	return "在 firewalld 或 ufw 上开/关一个端口（会修改主机状态）：action=open 放行、close 收回；" +
		"backend 留空或 auto 时先做只读探测（firewall.ProbeCommand）再按生效后端生成命令；" +
		"permanent=true 时 firewalld 用 --permanent 并随后 --reload。命令由 firewall.BuildPlan 生成，与界面确认条完全一致。" +
		"nftables / iptables 不支持写入，会直接被拒绝（不会去改规则）。" +
		"默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，" +
		"届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
}
func (c *sshFirewallWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *sshFirewallWriteCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":      map[string]any{"type": "string", "description": "主机别名"},
			"backend":   map[string]any{"type": "string", "enum": toAnySlice(append(append([]string{}, firewall.Backends...), "auto")), "description": "防火墙后端；默认 auto（先探测再选生效后端）。只有 firewalld 与 ufw 可写"},
			"action":    map[string]any{"type": "string", "enum": []any{"open", "close"}, "description": "open 放行端口 / close 收回端口"},
			"port":      map[string]any{"type": "string", "description": "端口号 1..65535，或范围 a-b（如 8000-8010）"},
			"proto":     map[string]any{"type": "string", "enum": toAnySlice(firewall.Protocols), "description": "协议，默认 tcp"},
			"permanent": map[string]any{"type": "boolean", "description": "是否永久生效（firewalld 加 --permanent 并 --reload），默认 false"},
			"confirm":   confirmProp(),
			"dry_run":   dryRunProp(),
		},
		"required": []any{"host", "action", "port"},
	}
}

func (c *sshFirewallWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host      string `json:"host"`
		Backend   string `json:"backend"`
		Action    string `json:"action"`
		Port      string `json:"port"`
		Proto     string `json:"proto"`
		Permanent bool   `json:"permanent"`
		Confirm   bool   `json:"confirm"`
		DryRun    *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_firewall_write: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_firewall_write: host is required")
	}
	proto := strings.TrimSpace(a.Proto)
	if proto == "" {
		proto = firewall.DefaultProto
	}
	// The whole call — probe included — is refused under deny/before a real
	// run under ask. The plan itself is free of side effects, but the gate is
	// checked here so nothing at all is sent when the AI is told to stay out.
	execute, err := aiWriteExecute(c.Name(), a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	sid := runSessionID(env)
	backend := strings.ToLower(strings.TrimSpace(a.Backend))
	if backend == "auto" {
		backend = ""
	}
	if backend != "" && !firewallBackend(backend) {
		return "", fmt.Errorf("ssh_firewall_write: unknown backend %q (one of: %s)", a.Backend, strings.Join(firewall.Backends, ", "))
	}
	var probe *firewall.Probe
	if backend == "" {
		run, rerr := runSSHCommandMeta(ctx, c.ep, c.Name(), a.Host, firewall.ProbeCommand, false, sid)
		if rerr != nil {
			return "", rerr
		}
		p := firewall.ParseProbe(run.Out)
		probe = &p
		backend = p.Effective
		if backend == "" {
			return "", fmt.Errorf("ssh_firewall_write: 没有发现处于生效状态的防火墙后端（firewalld/ufw/nftables/iptables）；可用 backend 指定一个再试")
		}
	}
	plan, err := firewall.BuildPlan(backend, firewall.Action(a.Action), a.Port, proto, a.Permanent)
	if err != nil {
		return "", fmt.Errorf("ssh_firewall_write: %w", err)
	}
	script := plan.Script()
	planLines := append([]string{}, plan.Commands...)
	planLines = append(planLines, fmt.Sprintf("后端 %s：%s 端口 %s/%s%s", plan.Backend, plan.Action, plan.Target.Port, plan.Target.Proto,
		map[bool]string{true: "（永久，随后 reload）", false: ""}[plan.Permanent]))
	extra := map[string]any{
		"backend":   plan.Backend,
		"action":    string(plan.Action),
		"port":      plan.Target.Port,
		"proto":     plan.Target.Proto,
		"permanent": plan.Permanent,
		"commands":  plan.Commands,
	}
	if probe != nil {
		extra["probed"] = true
		extra["probe"] = *probe
	}
	if !execute {
		return writeResult(c.Name(), a.Host, script, planLines, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, c.ep, c.Name(), a.Host, script, sid)
	if err != nil {
		return "", err
	}
	return writeResult(c.Name(), a.Host, script, planLines, extra, true, run)
}
