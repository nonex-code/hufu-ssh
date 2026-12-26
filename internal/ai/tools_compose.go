package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// docker-compose tools (#264 item 2). One callable type covers the six
// actions: ls/ps/logs are read-only; up/down/restart are plan-first — without
// confirm=true and dry_run=false they return the plan after one read-only
// `compose ls` guard, and the real run is an ordinary OpExec carrying
// RequireApproval, so the daemon's approval gate and audit trail stay the
// single path.

type composeCallable struct {
	ep     ipc.Endpoint
	name   string // ssh_compose_ls ...
	action string // ls | ps | logs | up | down | restart
}

func composeWhat(action string) string {
	switch action {
	case "ls":
		return "列出主机上的 compose 项目（docker compose ls，兼容 docker-compose ls；只读）"
	case "ps":
		return "列出一个 compose 项目的容器（compose ps -a；只读）"
	case "logs":
		return "读取一个 compose 项目最近 N 行日志（compose logs --tail N；只读，不跟随）"
	case "up":
		return "在项目目录里后台启动 compose 项目（compose up -d）"
	case "down":
		return "停止并移除一个 compose 项目的容器与网络（compose down；不带 -v，数据卷不删）"
	case "restart":
		return "重启一个 compose 项目的容器（compose restart）"
	}
	return action
}

func composeIsWrite(action string) bool {
	for _, a := range container.ComposeWriteActions {
		if a == action {
			return true
		}
	}
	return false
}

func (c *composeCallable) Name() string { return c.name }
func (c *composeCallable) Description() string {
	base := composeWhat(c.action) + "。"
	if !composeIsWrite(c.action) {
		return base + "只读；backend 默认先探测 docker，再 podman；返回原始文本输出。"
	}
	return base + "（会修改主机状态）。默认 plan-first：不带 confirm 只返回计划并在远端做一次只读的 compose ls 检查，不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。"
}
func (c *composeCallable) Meta() extension.ToolMeta {
	effects := []admission.Effect{admission.EffectRead}
	if composeIsWrite(c.action) {
		effects = []admission.Effect{admission.EffectExec, admission.EffectWrite}
	}
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo, Effects: effects}
}
func (c *composeCallable) Schema() map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"backend": map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto"},
	}
	switch c.action {
	case "ls":
		props["dir"] = map[string]any{"type": "string", "description": "可选：在此目录里执行（compose 按 cwd 解析项目）"}
	case "ps", "logs":
		props["project"] = map[string]any{"type": "string", "description": "compose 项目名（compose ls 的 NAME 列），只接受小写字母/数字/-/_"}
		props["dir"] = map[string]any{"type": "string", "description": "可选：在此目录里执行"}
		if c.action == "logs" {
			props["tail"] = map[string]any{"type": "integer", "description": "最近多少行，默认 200，最多 5000"}
		}
	case "up", "down", "restart":
		props["project"] = map[string]any{"type": "string", "description": "compose 项目名（compose ls 的 NAME 列），只接受小写字母/数字/-/_"}
		props["dir"] = map[string]any{"type": "string", "description": "项目目录（含 compose 文件）；up 必填，其余可选"}
		props["confirm"] = map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划"}
		props["dry_run"] = map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才执行"}
	}
	required := []any{"host"}
	if c.action != "ls" {
		required = append(required, "project")
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func (c *composeCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		Project string `json:"project"`
		Dir     string `json:"dir"`
		Tail    int    `json:"tail"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("%s: host is required", c.name)
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, c.name, a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("%s: no docker or podman on %s", c.name, a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.ComposeCommand(b, c.action, a.Project, a.Dir, a.Tail)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if !composeIsWrite(c.action) {
		opts := containerRunOpts{MaxBytes: containerOutputMaxBytes}
		if c.action == "logs" {
			// Keep the newest lines when the byte cap is hit.
			opts = containerRunOpts{Tail: true, MaxBytes: containerLogMaxBytes}
		}
		run, rerr := runContainerCommand(ctx, c.ep, c.name, a.Host, cmd, sid, opts)
		if rerr != nil {
			return "", rerr
		}
		out := run.Out
		if run.Truncated {
			out = strings.TrimRight(out, "\n") + "\n…（输出已达上限并被截断）"
		}
		return out, nil
	}
	dryRun := a.DryRun == nil || *a.DryRun
	if !(a.Confirm && !dryRun) {
		guardCmd, gerr := container.ComposeLSCommand(b)
		if gerr != nil {
			return "", fmt.Errorf("%s: %w", c.name, gerr)
		}
		guard, gerr := runContainerCommand(ctx, c.ep, c.name, a.Host, guardCmd, sid,
			containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return "", gerr
		}
		found := container.ComposeProjectListed(guard.Out, a.Project)
		return containerJSON(map[string]any{
			"ok":                true,
			"tool":              c.name,
			"host":              a.Host,
			"backend":           string(b),
			"project":           a.Project,
			"dir":               a.Dir,
			"dry_run":           true,
			"plan":              container.ComposePlan(c.action, cmd, true, found),
			"command":           cmd,
			"found":             found,
			"guard_output":      guard.Out,
			"approval_required": true,
			"note":              "未执行：真正执行需要 confirm=true 且 dry_run=false，届时会先弹出人工审批。",
		})
	}
	run, err := runContainerCommand(ctx, c.ep, c.name, a.Host, cmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes, RequireApproval: true})
	if err != nil {
		return "", err
	}
	return containerJSON(map[string]any{
		"ok":                true,
		"tool":              c.name,
		"host":              a.Host,
		"backend":           string(b),
		"project":           a.Project,
		"dir":               a.Dir,
		"dry_run":           false,
		"plan":              container.ComposePlan(c.action, cmd, false, false),
		"command":           cmd,
		"approval":          run.Approval,
		"approval_required": true,
		"exit_code":         run.ExitCode,
		"output":            run.Out,
		"truncated":         run.Truncated,
		"duration_ms":       run.DurationMs,
	})
}
