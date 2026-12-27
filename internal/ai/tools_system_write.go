package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// The changing halves of the 服务 / 定时任务 surfaces for the in-app AI (issue
// #44 phase 2). Every command comes from an exported builder of
// internal/systemd or internal/cronjobs — nothing here writes a command of its
// own — and every tool is plan-first: without confirm=true and dry_run=false it
// returns the plan and sends nothing; the real run is an ordinary OpExec with
// RequireApproval=true, so policy, approval and audit stay the daemon's.
//
// Two rules are hard-coded here and cannot be lifted by any declaration:
//   - a critical system service (systemd.IsCritical: sshd, the network stack,
//     logind, journald, the host firewall, auditd …) is refused for every
//     service and timer verb;
//   - the global AI participation (ask by default) refuses the real run unless
//     it is allow; deny refuses the tool outright.
//
// The provider is separate from systemToolProvider so the read-only
// registration test keeps its exact tool count.
func init() { RegisterToolProvider(systemWriteToolProvider) }

func systemWriteToolProvider(ep ipc.Endpoint) []extension.Callable {
	cs := []extension.Callable{
		&sshCrontabWriteCallable{ep: ep},
	}
	for _, v := range systemd.Verbs {
		cs = append(cs, &serviceWriteCallable{ep: ep, verb: v})
	}
	for _, t := range []struct {
		name, action string
	}{
		{"ssh_timer_start", "start"},
		{"ssh_timer_stop", "stop"},
		{"ssh_timer_enable", "enable"},
		{"ssh_timer_disable", "disable"},
		{"ssh_timer_trigger", "start"},
	} {
		cs = append(cs, &timerWriteCallable{ep: ep, name: t.name, action: t.action})
	}
	return cs
}

// ── ssh_service_start | stop | restart | reload | enable | disable ─────────

type serviceWriteCallable struct {
	ep   ipc.Endpoint
	verb systemd.Verb
}

func (c *serviceWriteCallable) Name() string { return "ssh_service_" + string(c.verb) }

// serviceWriteWhat is the one line of prose that differs per verb.
func serviceWriteWhat(v systemd.Verb) string {
	switch v {
	case systemd.Start:
		return "启动一个 systemd 服务（systemctl start）"
	case systemd.Stop:
		return "停止一个 systemd 服务（systemctl stop）"
	case systemd.Restart:
		return "重启一个 systemd 服务（systemctl restart）"
	case systemd.Reload:
		return "重载一个 systemd 服务（systemctl reload，不中断进程）"
	case systemd.Enable:
		return "把服务设为开机自启（systemctl enable）"
	case systemd.Disable:
		return "取消服务的开机自启（systemctl disable）"
	}
	return string(v)
}

func (c *serviceWriteCallable) Description() string {
	base := serviceWriteWhat(c.verb) + "（会修改主机状态，属于写操作）。"
	if c.verb.TakesNow() {
		base += "now=true 时加 --now：enable 顺带启动、disable 顺带停止（--now 只对 enable/disable 有效）。"
	}
	return base + "默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，" +
		"届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"只接受 .service 单元；关键系统服务（sshd、网络栈、logind、journald、防火墙、auditd 等）一律拒绝，任何声明都无法放开。" +
		writeParticipationNote
}
func (c *serviceWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *serviceWriteCallable) Schema() map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"unit":    map[string]any{"type": "string", "description": "systemd 服务单元名，例如 nginx.service"},
		"confirm": confirmProp(),
		"dry_run": dryRunProp(),
	}
	if c.verb.TakesNow() {
		props["now"] = map[string]any{"type": "boolean", "description": "是否同时启动/停止（--now），默认 false"}
	}
	return map[string]any{"type": "object", "properties": props, "required": []any{"host", "unit"}}
}

func (c *serviceWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Unit    string `json:"unit"`
		Now     bool   `json:"now"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return "", fmt.Errorf("%s: host and unit are required", c.Name())
	}
	unit := strings.TrimSpace(a.Unit)
	// Hard-coded deny: a critical system service is refused before anything
	// else, whatever the declaration or the global setting says.
	if systemd.IsCritical(unit) {
		return "", fmt.Errorf("%s: 拒绝改动关键系统服务 %q（sshd、网络栈、logind/journald、防火墙、auditd 等受保护，任何声明都无法放开）", c.Name(), unit)
	}
	cmd, err := systemd.WriteCommand(c.verb, unit, a.Now)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	execute, err := aiWriteExecute(c.Name(), a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	plan := []string{cmd, "会修改主机状态：" + string(c.verb) + " " + unit}
	if c.verb.TakesNow() && a.Now {
		plan = append(plan, "--now：同一条命令里顺带启动/停止该服务")
	}
	extra := map[string]any{"unit": unit, "verb": string(c.verb), "now": a.Now}
	if !execute {
		return writeResult(c.Name(), a.Host, cmd, plan, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, c.ep, c.Name(), a.Host, cmd, runSessionID(env))
	if err != nil {
		return "", err
	}
	return writeResult(c.Name(), a.Host, cmd, plan, extra, true, run)
}

// ── ssh_timer_start | stop | enable | disable | trigger ────────────────────

type timerWriteCallable struct {
	ep     ipc.Endpoint
	name   string
	action string // start | stop | enable | disable
}

func (c *timerWriteCallable) Name() string { return c.name }

func timerWriteWhat(name string) string {
	switch name {
	case "ssh_timer_start":
		return "启动一个 systemd timer（systemctl start <timer>）"
	case "ssh_timer_stop":
		return "停止一个 systemd timer（systemctl stop <timer>）"
	case "ssh_timer_enable":
		return "启用一个 systemd timer 的开机自启（systemctl enable <timer>）"
	case "ssh_timer_disable":
		return "禁用一个 systemd timer 的开机自启（systemctl disable <timer>）"
	case "ssh_timer_trigger":
		return "立即触发一个 timer：现在启动它对应的 service（systemctl start <service>，即 ssh_timers 的 ACTIVATES 列）"
	}
	return name
}

func (c *timerWriteCallable) Description() string {
	return timerWriteWhat(c.name) + "（会修改主机状态）。默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"unit 按 systemd 命名白名单校验；关键系统服务一律拒绝。" + writeParticipationNote
}
func (c *timerWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *timerWriteCallable) Schema() map[string]any {
	unitDesc := "systemd 单元名，例如 logrotate.timer"
	if c.name == "ssh_timer_trigger" {
		unitDesc = "timer 触发的 service 单元名，例如 logrotate.service（ssh_timers 的 ACTIVATES 列）"
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"unit":    map[string]any{"type": "string", "description": unitDesc},
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		},
		"required": []any{"host", "unit"},
	}
}

func (c *timerWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Unit    string `json:"unit"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return "", fmt.Errorf("%s: host and unit are required", c.name)
	}
	unit := strings.TrimSpace(a.Unit)
	if systemd.IsCritical(unit) {
		return "", fmt.Errorf("%s: 拒绝改动关键系统服务 %q（关键服务受保护，任何声明都无法放开）", c.name, unit)
	}
	cmd, err := cronjobs.TimerCommand(c.action, unit)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	execute, err := aiWriteExecute(c.name, a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	plan := []string{cmd, timerWriteWhat(c.name)}
	extra := map[string]any{"unit": unit, "action": c.action}
	if !execute {
		return writeResult(c.name, a.Host, cmd, plan, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, c.ep, c.name, a.Host, cmd, runSessionID(env))
	if err != nil {
		return "", err
	}
	return writeResult(c.name, a.Host, cmd, plan, extra, true, run)
}

// ── ssh_crontab_write ──────────────────────────────────────────────────────

// crontabWriteMaxBytes bounds the whole crontab this tool will write back.
const crontabWriteMaxBytes = 256 << 10

type sshCrontabWriteCallable struct{ ep ipc.Endpoint }

func (c *sshCrontabWriteCallable) Name() string { return "ssh_crontab_write" }

func (c *sshCrontabWriteCallable) Description() string {
	return "把一个用户的整个 crontab 覆盖写回（cronjobs.WriteCommand：base64 编码经 crontab - 写入，不经远端 shell 解析）。" +
		"会修改主机状态。默认 dry-run：只返回将写入的全文、摘要（行数/条目数）和将执行的脚本，不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"content 是完整的新 crontab 文本（必填；空字符串表示清空 crontab）；想改一条请先用 ssh_crontab 读全文，改好再整份写回。" + writeParticipationNote
}
func (c *sshCrontabWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *sshCrontabWriteCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"content": map[string]any{"type": "string", "description": "完整的新 crontab 全文（每行一条；空字符串 = 清空）"},
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		},
		"required": []any{"host", "content"},
	}
}

func (c *sshCrontabWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string  `json:"host"`
		Content *string `json:"content"`
		Confirm bool    `json:"confirm"`
		DryRun  *bool   `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_crontab_write: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_crontab_write: host is required")
	}
	if a.Content == nil {
		return "", fmt.Errorf("ssh_crontab_write: content is required（整份写回：传完整的新 crontab 文本）")
	}
	text := *a.Content
	if strings.IndexByte(text, 0) >= 0 {
		return "", fmt.Errorf("ssh_crontab_write: crontab 不能包含 NUL 字符")
	}
	if len(text) > crontabWriteMaxBytes {
		return "", fmt.Errorf("ssh_crontab_write: crontab 共 %d 字节，超过上限 %d 字节", len(text), crontabWriteMaxBytes)
	}
	execute, err := aiWriteExecute(c.Name(), a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	tab := cronjobs.ParseCrontab(text)
	lines := tab.Entries
	empty := strings.TrimSpace(text) == ""
	cmd := cronjobs.WriteCommand(text)
	plan := []string{"整份写回当前用户的 crontab（crontab - 替换全文）"}
	if empty {
		plan = append(plan, "将清空 crontab（内容为空）")
	} else {
		plan = append(plan, fmt.Sprintf("将写入 %d 行，其中 %d 条定时任务；全文见 content 字段", len(tab.Lines), len(lines)))
	}
	extra := map[string]any{
		"content": text,
		"summary": map[string]any{
			"bytes":   len(text),
			"lines":   len(tab.Lines),
			"entries": len(lines),
			"empty":   empty,
		},
	}
	if !execute {
		return writeResult(c.Name(), a.Host, cmd, plan, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, c.ep, c.Name(), a.Host, cmd, runSessionID(env))
	if err != nil {
		return "", err
	}
	return writeResult(c.Name(), a.Host, cmd, plan, extra, true, run)
}
