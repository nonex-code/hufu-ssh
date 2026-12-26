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

// M2 (issue #12): the four changing container actions are plan-first — a call
// without confirm=true and dry_run=false returns the plan and touches nothing —
// and the real run is an ordinary OpExec carrying RequireApproval, so the
// daemon's approval gate, policy and audit trail stay the single path. No new
// proto Op, no change to approval.go or the gate. The tool names are
// ssh_container_* on purpose: ssh_safe_* belongs to internal/safeops (#3).

// containerWriteArgs is what the four write tools accept.
type containerWriteArgs struct {
	Host    string `json:"host"`
	Name    string `json:"name"`
	Backend string `json:"backend"`
	Confirm bool   `json:"confirm"`
	DryRun  *bool  `json:"dry_run"`
}

// containerWriteAction is the one line of prose that differs per action.
func containerWriteAction(action string) string {
	switch action {
	case "start":
		return "启动一个已停止的容器"
	case "stop":
		return "停止一个运行中的容器"
	case "restart":
		return "重启一个容器"
	case "rm":
		return "删除一个已停止的容器（不带 -f：运行中的容器会被运行时拒绝）"
	}
	return action
}

type containerWriteCallable struct {
	ep     ipc.Endpoint
	name   string // ssh_container_start ...
	action string // start | stop | restart | rm
}

func (c *containerWriteCallable) Name() string { return c.name }
func (c *containerWriteCallable) Description() string {
	return containerWriteAction(c.action) + "（会修改主机状态）。" +
		"默认 plan-first：不带 confirm 只返回计划并在远端做一次只读检查（容器是否存在、当前状态），不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。"
}
func (c *containerWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *containerWriteCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"name":    map[string]any{"type": "string", "description": "容器名或 ID（只接受字母、数字、_ . -，不能以 - 开头）"},
			"backend": map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto（docker 优先，其次 podman）"},
			"confirm": map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划"},
			"dry_run": map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才执行"},
		},
		"required": []any{"host", "name"},
	}
}

func (c *containerWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerWriteArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Name) == "" {
		return "", fmt.Errorf("%s: host and name are required", c.name)
	}
	// The reference is validated before any command is built: a quote, a
	// space, a semicolon or a leading dash never reaches a changing command.
	if err := container.ValidateRef(a.Name); err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, c.name, a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("%s: no docker or podman on %s", c.name, a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.WriteCommand(b, c.action, a.Name)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	dryRun := a.DryRun == nil || *a.DryRun
	execute := a.Confirm && !dryRun

	if !execute {
		// Read-only guard: list once and look the target up, so the plan says
		// whether the container exists and what state it is in. It never asks
		// for an approval and never changes the host.
		guardCmd, gerr := container.ListCommand(b, true)
		if gerr != nil {
			return "", fmt.Errorf("%s: %w", c.name, gerr)
		}
		guard, gerr := runContainerCommand(ctx, c.ep, c.name, a.Host, guardCmd, sid, containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return "", gerr
		}
		list, perr := container.ParseList(b, guard.Out)
		if perr != nil {
			return "", fmt.Errorf("%s: %w", c.name, perr)
		}
		target, found := container.Find(list, a.Name)
		plan := container.WritePlan(c.action, cmd, true, found, target)
		return containerJSON(map[string]any{
			"ok":                true,
			"tool":              c.name,
			"host":              a.Host,
			"backend":           string(b),
			"name":              a.Name,
			"dry_run":           true,
			"plan":              plan,
			"command":           cmd,
			"found":             found,
			"state":             target.State,
			"status":            target.Status,
			"guard_output":      guard.Out,
			"approval_required": true,
			"note":              "未执行：真正执行需要 confirm=true 且 dry_run=false，届时会先弹出人工审批。",
		})
	}

	run, err := runContainerCommand(ctx, c.ep, c.name, a.Host, cmd, sid, containerRunOpts{MaxBytes: containerOutputMaxBytes, RequireApproval: true})
	if err != nil {
		return "", err
	}
	plan := container.WritePlan(c.action, cmd, false, false, container.Container{})
	return containerJSON(map[string]any{
		"ok":                true,
		"tool":              c.name,
		"host":              a.Host,
		"backend":           string(b),
		"name":              a.Name,
		"dry_run":           false,
		"plan":              plan,
		"command":           cmd,
		"approval":          run.Approval,
		"approval_required": true,
		"exit_code":         run.ExitCode,
		"output":            run.Out,
		"truncated":         run.Truncated,
		"duration_ms":       run.DurationMs,
	})
}

// ── ssh_k8s_get ────────────────────────────────────────────────────────────

type sshK8sGetCallable struct{ ep ipc.Endpoint }

func (c *sshK8sGetCallable) Name() string { return "ssh_k8s_get" }
func (c *sshK8sGetCallable) Description() string {
	return "只读读取集群资源：kubectl get <resource>（默认所有命名空间 -A）。" +
		"resource 只接受只读种类（pods / services / nodes / deployments / statefulsets / daemonsets / jobs / cronjobs / namespaces / events / replicasets），" +
		"不接受 secrets 与 configmaps。kubeconfig 只接受一个路径字符串（内容永不读取、不落盘、不上传）：远端 kubectl 自己打开它；" +
		"留空则由远端环境（~/.kube/config 或 $KUBECONFIG）决定。返回 kubectl 的原始输出文本。"
}
func (c *sshK8sGetCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshK8sGetCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名"},
			"resource":   map[string]any{"type": "string", "enum": toAnySlice(container.K8sResources), "description": "只读资源种类，例如 pods、services、nodes"},
			"namespace":  map[string]any{"type": "string", "description": "命名空间；留空或 all 表示所有命名空间（-A）"},
			"name":       map[string]any{"type": "string", "description": "只看一个对象名，可选"},
			"kubeconfig": map[string]any{"type": "string", "description": "远端 kubeconfig 的路径（只传路径，不传内容），可选"},
		},
		"required": []any{"host", "resource"},
	}
}

func toAnySlice(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func (c *sshK8sGetCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Namespace  string `json:"namespace"`
		Name       string `json:"name"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_k8s_get: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_k8s_get: host is required")
	}
	cmd, err := container.K8sGetCommand(a.Resource, a.Namespace, a.Name, a.Kubeconfig)
	if err != nil {
		return "", fmt.Errorf("ssh_k8s_get: %w", err)
	}
	sid := runSessionID(env)
	run, err := runContainerCommand(ctx, c.ep, "ssh_k8s_get", a.Host, cmd, sid, containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	return run.Out, nil
}
