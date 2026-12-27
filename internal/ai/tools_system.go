package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// The read-only halves of the 系统 page (服务 / 防火墙 / 定时任务) for the in-app
// AI. This batch is reads only: the changing actions of those tabs stay out
// until the next batch. Every tool builds its command from an exported
// function or constant of internal/systemd, internal/cronjobs or
// internal/firewall and sends it as an ordinary read-only OpExec (through
// runSSHCommandMeta, the same path ssh_read / ssh_disk take), so the daemon's
// policy, audit trail and approval rules still apply and nothing here opens a
// second channel.
func init() { RegisterToolProvider(systemToolProvider) }

func systemToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{
		&sshCrontabCallable{ep: ep},
		&sshTimersCallable{ep: ep},
		&sshFirewallCallable{ep: ep},
		&sshServicesCallable{ep: ep},
		&sshServiceShowCallable{ep: ep},
		&sshServiceJournalCallable{ep: ep},
	}
}

// ── ssh_crontab ────────────────────────────────────────────────────────────

type sshCrontabCallable struct{ ep ipc.Endpoint }

func (c *sshCrontabCallable) Name() string { return "ssh_crontab" }
func (c *sshCrontabCallable) Description() string {
	return "读取远端当前用户的 crontab（crontab -l，只读），用 internal/cronjobs 的解析器拆成条目。" +
		"返回 JSON：ok/host/none（该用户没有 crontab 时为 true）/count/entries[]（line/minute/hour/dom/month/dow/command）/lines[]（原文各行）。" +
		"不修改 crontab。"
}
func (c *sshCrontabCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshCrontabCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
		},
		"required": []any{"host"},
	}
}

// cronEntryOut mirrors cronjobs.Entry with stable lower-case JSON keys.
type cronEntryOut struct {
	Line    int    `json:"line"`
	Minute  string `json:"minute"`
	Hour    string `json:"hour"`
	Dom     string `json:"dom"`
	Month   string `json:"month"`
	Dow     string `json:"dow"`
	Command string `json:"command"`
}

func (c *sshCrontabCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_crontab: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_crontab: host is required")
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_crontab", a.Host, cronjobs.ListCrontabCommand, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	var runErr error
	if run.ExitCode != 0 {
		// The tool's own words (its stdout, then stderr, which
		// runSSHCommandMeta appended) become the error text ParseRead looks at:
		// "no crontab for <user>" is an empty crontab, anything else is a
		// failure the model should see.
		runErr = fmt.Errorf("exit %d: %s", run.ExitCode, strings.TrimSpace(run.Out))
	}
	tab, none, perr := cronjobs.ParseRead(run.Out, runErr)
	if perr != nil {
		return "", fmt.Errorf("ssh_crontab: %w", perr)
	}
	entries := make([]cronEntryOut, 0, len(tab.Entries))
	for _, e := range tab.Entries {
		entries = append(entries, cronEntryOut{
			Line: e.Line, Minute: e.Minute, Hour: e.Hour, Dom: e.Dom,
			Month: e.Month, Dow: e.Dow, Command: e.Command,
		})
	}
	lines := tab.Lines
	if lines == nil {
		lines = []string{}
	}
	out := map[string]any{
		"ok":      true,
		"host":    a.Host,
		"none":    none,
		"count":   len(entries),
		"entries": entries,
		"lines":   lines,
	}
	if none {
		out["note"] = "该用户没有 crontab（cron 回答 no crontab）。"
	}
	return containerJSON(out)
}

// ── ssh_timers ─────────────────────────────────────────────────────────────

type sshTimersCallable struct{ ep ipc.Endpoint }

func (c *sshTimersCallable) Name() string { return "ssh_timers" }
func (c *sshTimersCallable) Description() string {
	return "列出远端所有 systemd timer（systemctl list-timers --all --no-pager，只读）。" +
		"返回 JSON：ok/host/count/timers[]（next/left/last/passed/unit/activates）；主机没有 systemd 时 count 为 0 并带 note。"
}
func (c *sshTimersCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshTimersCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
		},
		"required": []any{"host"},
	}
}

type timerOut struct {
	Next      string `json:"next"`
	Left      string `json:"left"`
	Last      string `json:"last"`
	Passed    string `json:"passed"`
	Unit      string `json:"unit"`
	Activates string `json:"activates"`
}

func (c *sshTimersCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_timers: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_timers: host is required")
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_timers", a.Host, cronjobs.ListTimersCommand, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	if systemd.IsNotSystemd(run.Out) {
		return containerJSON(map[string]any{
			"ok": true, "host": a.Host, "count": 0, "timers": []timerOut{},
			"note": "这台主机没有运行 systemd（容器或非 systemd init），读不到 timer。",
		})
	}
	rows := cronjobs.ParseTimers(run.Out)
	timers := make([]timerOut, 0, len(rows))
	for _, t := range rows {
		timers = append(timers, timerOut{
			Next: t.Next, Left: t.Left, Last: t.Last, Passed: t.Passed,
			Unit: t.Unit, Activates: t.Activates,
		})
	}
	return containerJSON(map[string]any{
		"ok":     true,
		"host":   a.Host,
		"count":  len(timers),
		"timers": timers,
	})
}

// ── ssh_firewall ───────────────────────────────────────────────────────────

type sshFirewallCallable struct{ ep ipc.Endpoint }

func (c *sshFirewallCallable) Name() string { return "ssh_firewall" }
func (c *sshFirewallCallable) Description() string {
	return "探测并读取远端的防火墙规则（只读）：backend 留空或 auto 时先用 firewall.ProbeCommand 探测，按生效后端" +
		"（firewalld/ufw/nftables/iptables）再跑该后端的只读读命令；也可指定 backend 直接读该后端。" +
		"返回 JSON：ok/host/backend/probed/probe（探测结果，指定后端时没有）/command/rules（ParseRules 的结构化结果，认不出时 parsed=false 且保留 raw）/exit_code。" +
		"不修改任何规则。"
}
func (c *sshFirewallCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshFirewallCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": map[string]any{"type": "string", "enum": toAnySlice(append(append([]string{}, firewall.Backends...), "auto")), "description": "防火墙后端；默认 auto（先探测再选生效后端）"},
		},
		"required": []any{"host"},
	}
}

func firewallBackend(name string) bool {
	for _, b := range firewall.Backends {
		if b == name {
			return true
		}
	}
	return false
}

func (c *sshFirewallCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_firewall: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_firewall: host is required")
	}
	sid := runSessionID(env)
	backend := strings.ToLower(strings.TrimSpace(a.Backend))
	if backend == "auto" {
		backend = ""
	}
	if backend != "" && !firewallBackend(backend) {
		return "", fmt.Errorf("ssh_firewall: unknown backend %q (one of: %s)", a.Backend, strings.Join(firewall.Backends, ", "))
	}
	var probe *firewall.Probe
	if backend == "" {
		run, err := runSSHCommandMeta(ctx, c.ep, "ssh_firewall", a.Host, firewall.ProbeCommand, false, sid)
		if err != nil {
			return "", err
		}
		p := firewall.ParseProbe(run.Out)
		probe = &p
		backend = p.Effective
		if backend == "" {
			// No backend is in force: a normal answer, not a failure. The raw
			// probe says which tools exist and why they did not answer.
			return containerJSON(map[string]any{
				"ok":     true,
				"host":   a.Host,
				"probed": true,
				"probe":  p,
				"rules":  firewall.Rules{},
				"note":   "没有发现处于生效状态的防火墙后端（firewalld/ufw/nftables/iptables）；可用 backend 指定一个已安装后端直接读取。",
			})
		}
	}
	cmd := firewall.ReadCommand(backend)
	if cmd == "" {
		return "", fmt.Errorf("ssh_firewall: no read command for backend %q", backend)
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_firewall", a.Host, cmd, false, sid)
	if err != nil {
		return "", err
	}
	rules := firewall.ParseRules(backend, run.Out)
	out := map[string]any{
		"ok":        true,
		"host":      a.Host,
		"backend":   backend,
		"probed":    probe != nil,
		"command":   cmd,
		"rules":     rules,
		"exit_code": run.ExitCode,
	}
	if probe != nil {
		out["probe"] = *probe
	}
	return containerJSON(out)
}

// ── ssh_services ───────────────────────────────────────────────────────────

type sshServicesCallable struct{ ep ipc.Endpoint }

func (c *sshServicesCallable) Name() string { return "ssh_services" }
func (c *sshServicesCallable) Description() string {
	return "列出远端的 systemd 服务单元（systemctl list-units --type=service --all，只读），失败的服务排在前面。" +
		"query 可按单元名或描述过滤（不区分大小写）。返回 JSON：ok/host/query/count/failed/services[]（unit/load/active/sub/description/failed）；" +
		"主机没有 systemd 时 count 为 0 并带 note。只看单个服务详情请用 ssh_service 或 ssh_service_show。"
}
func (c *sshServicesCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshServicesCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":  map[string]any{"type": "string", "description": "主机别名"},
			"query": map[string]any{"type": "string", "description": "按服务名或描述过滤，可选"},
		},
		"required": []any{"host"},
	}
}

type serviceRowOut struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
	Failed      bool   `json:"failed"`
}

func (c *sshServicesCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host  string `json:"host"`
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_services: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_services: host is required")
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_services", a.Host, systemd.ListCommand, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	if systemd.IsNotSystemd(run.Out) {
		return containerJSON(map[string]any{
			"ok": true, "host": a.Host, "query": a.Query, "count": 0, "failed": 0, "services": []serviceRowOut{},
			"note": "这台主机没有运行 systemd（容器或非 systemd init），读不到服务单元。",
		})
	}
	all := systemd.ParseList(run.Out)
	// systemd.SortFailedFirst puts failed units first, then sorts by unit name:
	// the model reads the broken ones first.
	systemd.SortFailedFirst(all)
	services := make([]serviceRowOut, 0, len(all))
	failed := 0
	for _, s := range all {
		if !systemd.Match(s, a.Query) {
			continue
		}
		row := serviceRowOut{
			Unit: s.Unit, Load: s.Load, Active: s.Active, Sub: s.Sub,
			Description: s.Description, Failed: s.Failed(),
		}
		if row.Failed {
			failed++
		}
		services = append(services, row)
	}
	return containerJSON(map[string]any{
		"ok":       true,
		"host":     a.Host,
		"query":    a.Query,
		"count":    len(services),
		"failed":   failed,
		"services": services,
	})
}

// ── ssh_service_show ───────────────────────────────────────────────────────

type sshServiceShowCallable struct{ ep ipc.Endpoint }

func (c *sshServiceShowCallable) Name() string { return "ssh_service_show" }
func (c *sshServiceShowCallable) Description() string {
	return "查看一个 systemd 单元的属性详情（systemctl show，只读）：Id/Description/LoadState/ActiveState/SubState/" +
		"UnitFileState/MainPID/ExecMainStatus/FragmentPath/Triggers/TriggeredBy。unit 按 systemd 命名白名单校验。" +
		"返回 JSON：ok/host/unit/properties。"
}
func (c *sshServiceShowCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshServiceShowCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
			"unit": map[string]any{"type": "string", "description": "systemd 单元名，例如 nginx.service"},
		},
		"required": []any{"host", "unit"},
	}
}
func (c *sshServiceShowCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
		Unit string `json:"unit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_service_show: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return "", fmt.Errorf("ssh_service_show: host and unit are required")
	}
	cmd, err := systemd.ShowCommand(a.Unit)
	if err != nil {
		return "", fmt.Errorf("ssh_service_show: %w", err)
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_service_show", a.Host, cmd, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	if systemd.IsNotSystemd(run.Out) {
		return containerJSON(map[string]any{
			"ok": true, "host": a.Host, "unit": a.Unit, "properties": map[string]string{},
			"note": "这台主机没有运行 systemd（容器或非 systemd init），读不到单元属性。",
		})
	}
	props := systemd.ParseShow(run.Out)
	return containerJSON(map[string]any{
		"ok":         true,
		"host":       a.Host,
		"unit":       a.Unit,
		"properties": props,
		"exit_code":  run.ExitCode,
	})
}

// ── ssh_service_journal ────────────────────────────────────────────────────

type sshServiceJournalCallable struct{ ep ipc.Endpoint }

func (c *sshServiceJournalCallable) Name() string { return "ssh_service_journal" }
func (c *sshServiceJournalCallable) Description() string {
	return "读取一个 systemd 单元最近的 journal 日志（journalctl -u <unit> -n 200 --no-pager，只读，不跟随）。" +
		"unit 按 systemd 命名白名单校验；返回日志文本，截断时标明。"
}
func (c *sshServiceJournalCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshServiceJournalCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
			"unit": map[string]any{"type": "string", "description": "systemd 单元名，例如 nginx.service"},
		},
		"required": []any{"host", "unit"},
	}
}
func (c *sshServiceJournalCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
		Unit string `json:"unit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_service_journal: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return "", fmt.Errorf("ssh_service_journal: host and unit are required")
	}
	cmd, err := systemd.JournalCommand(a.Unit)
	if err != nil {
		return "", fmt.Errorf("ssh_service_journal: %w", err)
	}
	run, err := runSSHCommandMeta(ctx, c.ep, "ssh_service_journal", a.Host, cmd, false, runSessionID(env))
	if err != nil {
		return "", err
	}
	out := run.Out
	if run.Truncated {
		out = strings.TrimRight(out, "\n") + "\n…（输出已达上限并被截断）"
	}
	return out, nil
}
