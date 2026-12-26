package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// The rest of the cluster surface (#264 item 4): read-only logs and describe,
// and the three changing verbs. The changing ones follow the same plan-first
// rule as the container writes: without confirm=true and dry_run=false they
// run one read-only kubectl get as the guard and return the plan; the real run
// is an ordinary OpExec carrying RequireApproval, so the daemon's approval gate
// and audit trail stay the single path. The kubeconfig is a path only, and the
// resource allowlists in internal/container keep secrets and configmaps out.

// ── ssh_k8s_logs ───────────────────────────────────────────────────────────

type sshK8sLogsCallable struct{ ep ipc.Endpoint }

func (c *sshK8sLogsCallable) Name() string { return "ssh_k8s_logs" }
func (c *sshK8sLogsCallable) Description() string {
	return "读取一个 Pod 的日志尾部（kubectl logs --tail N，只读，不跟随）。" +
		"pod 名、namespace、container 名按 Kubernetes 命名规则校验；kubeconfig 只接受路径（内容永不读取）。" +
		"返回日志文本，截断时保留最新的一段。"
}
func (c *sshK8sLogsCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshK8sLogsCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名"},
			"pod":        map[string]any{"type": "string", "description": "Pod 名，例如 web-1"},
			"namespace":  map[string]any{"type": "string", "description": "命名空间；留空用 kubectl 当前上下文的默认命名空间"},
			"container":  map[string]any{"type": "string", "description": "Pod 内多容器时的容器名，可选"},
			"tail":       map[string]any{"type": "integer", "description": "最近多少行，默认 200，最多 5000"},
			"kubeconfig": map[string]any{"type": "string", "description": "远端 kubeconfig 的路径（只传路径，不传内容），可选"},
		},
		"required": []any{"host", "pod"},
	}
}
func (c *sshK8sLogsCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host       string `json:"host"`
		Pod        string `json:"pod"`
		Namespace  string `json:"namespace"`
		Container  string `json:"container"`
		Tail       int    `json:"tail"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_k8s_logs: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_k8s_logs: host is required")
	}
	cmd, err := container.K8sLogsCommand(a.Pod, a.Namespace, a.Container, a.Tail, a.Kubeconfig)
	if err != nil {
		return "", fmt.Errorf("ssh_k8s_logs: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_k8s_logs", a.Host, cmd, runSessionID(env),
		containerRunOpts{Tail: true, MaxBytes: containerLogMaxBytes})
	if err != nil {
		return "", err
	}
	out := run.Out
	if run.Truncated {
		out = strings.TrimRight(out, "\n") + "\n…（输出已达上限并被截断）"
	}
	return out, nil
}

// ── ssh_k8s_describe ───────────────────────────────────────────────────────

type sshK8sDescribeCallable struct{ ep ipc.Endpoint }

func (c *sshK8sDescribeCallable) Name() string { return "ssh_k8s_describe" }
func (c *sshK8sDescribeCallable) Description() string {
	return "查看一个集群对象的详情（kubectl describe <resource> <name>，只读）。" +
		"resource 只接受只读种类（pods/services/nodes/deployments/…；不含 secrets 与 configmaps）。" +
		"kubeconfig 只接受路径。返回 kubectl describe 的文本。"
}
func (c *sshK8sDescribeCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshK8sDescribeCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名"},
			"resource":   map[string]any{"type": "string", "enum": toAnySlice(container.K8sResources), "description": "只读资源种类，例如 pods、deployments"},
			"name":       map[string]any{"type": "string", "description": "对象名"},
			"namespace":  map[string]any{"type": "string", "description": "命名空间；留空用当前上下文的默认命名空间"},
			"kubeconfig": map[string]any{"type": "string", "description": "远端 kubeconfig 的路径（只传路径），可选"},
		},
		"required": []any{"host", "resource", "name"},
	}
}
func (c *sshK8sDescribeCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_k8s_describe: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_k8s_describe: host is required")
	}
	cmd, err := container.K8sDescribeCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	if err != nil {
		return "", fmt.Errorf("ssh_k8s_describe: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_k8s_describe", a.Host, cmd, runSessionID(env),
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	return run.Out, nil
}

// ── ssh_k8s_scale / ssh_k8s_rollout_restart / ssh_k8s_delete ───────────────

type k8sWriteCallable struct {
	ep     ipc.Endpoint
	name   string // ssh_k8s_scale ...
	action string // scale | rollout_restart | delete
}

func (c *k8sWriteCallable) Name() string { return c.name }

func k8sWriteWhat(action string) string {
	switch action {
	case "scale":
		return "调整一个 Deployment/StatefulSet/ReplicaSet 的副本数（kubectl scale）"
	case "rollout_restart":
		return "滚动重启一个 Deployment/StatefulSet/DaemonSet（kubectl rollout restart）"
	case "delete":
		return "删除一个集群对象（kubectl delete，一次一个、按名字、不带 --force/--all/选择器）"
	}
	return action
}

func (c *k8sWriteCallable) Description() string {
	return k8sWriteWhat(c.action) + "（会修改集群状态）。" +
		"默认 plan-first：不带 confirm 只返回计划并在远端做一次只读检查（kubectl get 看对象是否存在），不改动集群；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。"
}
func (c *k8sWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *k8sWriteCallable) Schema() map[string]any {
	props := map[string]any{
		"host":       map[string]any{"type": "string", "description": "主机别名"},
		"resource":   map[string]any{"type": "string", "description": "资源种类，例如 deployments、statefulsets、pods"},
		"name":       map[string]any{"type": "string", "description": "对象名（只针对这一个对象）"},
		"namespace":  map[string]any{"type": "string", "description": "命名空间；留空用当前上下文的默认命名空间"},
		"kubeconfig": map[string]any{"type": "string", "description": "远端 kubeconfig 的路径（只传路径，不传内容），可选"},
		"confirm":    map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划"},
		"dry_run":    map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才执行"},
	}
	switch c.action {
	case "scale":
		props["replicas"] = map[string]any{"type": "integer", "description": "目标副本数（0..1000）"}
	case "delete":
		props["resource"] = map[string]any{"type": "string", "enum": toAnySlice(container.K8sDeletable), "description": "可删的资源种类（不含 namespaces 与 nodes）"}
	case "rollout_restart":
		props["resource"] = map[string]any{"type": "string", "enum": toAnySlice(container.K8sRolloutable), "description": "可滚动重启的资源种类"}
	}
	required := []any{"host", "resource", "name"}
	if c.action == "scale" {
		required = append(required, "replicas")
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func (c *k8sWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host       string `json:"host"`
		Resource   string `json:"resource"`
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Kubeconfig string `json:"kubeconfig"`
		Replicas   int    `json:"replicas"`
		Confirm    bool   `json:"confirm"`
		DryRun     *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("%s: host is required", c.name)
	}
	var (
		cmd      string
		err      error
		guardCmd string
	)
	switch c.action {
	case "scale":
		cmd, err = container.K8sScaleCommand(a.Resource, a.Name, a.Namespace, a.Replicas, a.Kubeconfig)
	case "rollout_restart":
		cmd, err = container.K8sRolloutRestartCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	default:
		cmd, err = container.K8sDeleteCommand(a.Resource, a.Name, a.Namespace, a.Kubeconfig)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	guardCmd, err = container.K8sGetCommand(a.Resource, a.Namespace, a.Name, a.Kubeconfig)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	sid := runSessionID(env)
	dryRun := a.DryRun == nil || *a.DryRun
	if !(a.Confirm && !dryRun) {
		// Read-only guard: does the object exist? A non-zero kubectl get is an
		// answer ("not found" / "cannot read"), not a tool failure.
		guard, gerr := runContainerCommand(ctx, c.ep, c.name, a.Host, guardCmd, sid,
			containerRunOpts{MaxBytes: containerOutputMaxBytes, AllowNonZero: true})
		if gerr != nil {
			return "", gerr
		}
		found := guard.ExitCode == 0
		return containerJSON(map[string]any{
			"ok":                true,
			"tool":              c.name,
			"host":              a.Host,
			"resource":          a.Resource,
			"name":              a.Name,
			"namespace":         a.Namespace,
			"dry_run":           true,
			"plan":              container.K8sWritePlan(c.action, cmd, true, found),
			"command":           cmd,
			"guard_command":     guardCmd,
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
		"resource":          a.Resource,
		"name":              a.Name,
		"namespace":         a.Namespace,
		"dry_run":           false,
		"plan":              container.K8sWritePlan(c.action, cmd, false, false),
		"command":           cmd,
		"approval":          run.Approval,
		"approval_required": true,
		"exit_code":         run.ExitCode,
		"output":            run.Out,
		"truncated":         run.Truncated,
		"duration_ms":       run.DurationMs,
	})
}
