package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The operations tools the MCP server already had: facts_get, check_run and
// the runbook list/show/run trio. The behaviour lives in internal/opstools —
// the same code the MCP server calls — so the two faces share one result
// shape, one set of error codes and one execution path. Every remote step is
// an ordinary OpExec tagged Source=ai; a changing runbook step carries
// RequireApproval, so the daemon's policy, approval gate and audit trail still
// decide.
func init() { RegisterToolProvider(opsToolProvider) }

func opsToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{
		&aiFactsGetCallable{ep: ep},
		&aiCheckRunCallable{ep: ep},
		&aiRunbookListCallable{ep: ep},
		&aiRunbookShowCallable{ep: ep},
		&aiRunbookRunCallable{ep: ep},
	}
}

// aiOpsDeps is this engine's side of the shared operations tools: the gated AI
// transport, the ai traffic label and this invocation's session id.
func aiOpsDeps(ep ipc.Endpoint, sid string) opstools.Deps {
	return opstools.Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			return callAI(ctx, ep, req)
		},
		Source:    proto.SourceAI,
		SessionID: sid,
		RunPrefix: "ai",
	}
}

// aiOpsReply renders a shared result as the JSON body the MCP face prints:
// success is the payload itself, a failure becomes a Go error carrying the
// same message the MCP error object says.
func aiOpsReply(tool string, r opstools.Result) (string, error) {
	b, err := json.Marshal(r.Value)
	if err != nil {
		return "", fmt.Errorf("%s: %w", tool, err)
	}
	if r.IsError {
		msg := r.Message()
		if msg == "" {
			msg = string(b)
		}
		return "", fmt.Errorf("%s: %s", tool, msg)
	}
	return string(b), nil
}

// ── facts_get ──────────────────────────────────────────────────────────────

type aiFactsGetCallable struct{ ep ipc.Endpoint }

func (c *aiFactsGetCallable) Name() string { return "facts_get" }
func (c *aiFactsGetCallable) Description() string {
	return "采集（或读取本机缓存）一台主机的运维事实快照：OS、sshd 版本与生效配置、sshd_config 权限与 `sshd -t` 结果、" +
		"软件包版本、重启状态、基线风险（空密码、sudoers NOPASSWD）、authorized_keys、审计服务、监听端口与防火墙规则。" +
		"快照按主机缓存在运行 agent 的机器上；refresh=true 才通过普通 exec 重新采集。只读（除非涉及已有缓存的本地读取）。"
}
func (c *aiFactsGetCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *aiFactsGetCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"refresh": map[string]any{"type": "boolean", "description": "是否忽略缓存重新采集，默认 false"},
		},
		"required": []any{"host"},
	}
}
func (c *aiFactsGetCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Refresh bool   `json:"refresh"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("facts_get: %w", err)
	}
	r := opstools.FactsGet(ctx, aiOpsDeps(c.ep, runSessionID(env)), a.Host, a.Refresh)
	return aiOpsReply("facts_get", r)
}

// ── check_run ──────────────────────────────────────────────────────────────

type aiCheckRunCallable struct{ ep ipc.Endpoint }

func (c *aiCheckRunCallable) Name() string { return "check_run" }
func (c *aiCheckRunCallable) Description() string {
	return "用策略包（pack）或策略包组合（profile）评估一台主机的运维事实，逐条返回 PASS/FAIL/WARN/SKIP、计数与结论。" +
		"pack 与 profile 二选一。策略包放在 ./.hufu/policies、~/.hufu-ssh/policies 或内置于二进制，新增检查是加文件而不是重新编译。" +
		"缺少的事实判 SKIP 而不是 PASS。默认用缓存事实；refresh=true 先重新采集。只读。"
}
func (c *aiCheckRunCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *aiCheckRunCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"pack":    map[string]any{"type": "string", "description": "策略包名，例如 ssh-baseline；与 profile 二选一"},
			"profile": map[string]any{"type": "string", "description": "策略包组合名，例如 dengbao-l3；与 pack 二选一"},
			"refresh": map[string]any{"type": "boolean", "description": "评估前是否重新采集事实，默认 false"},
		},
		"required": []any{"host"},
	}
}
func (c *aiCheckRunCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Pack    string `json:"pack"`
		Profile string `json:"profile"`
		Refresh bool   `json:"refresh"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("check_run: %w", err)
	}
	r := opstools.CheckRun(ctx, aiOpsDeps(c.ep, runSessionID(env)), opstools.CheckArgs{
		Host: a.Host, Pack: a.Pack, Profile: a.Profile, Refresh: a.Refresh,
	})
	return aiOpsReply("check_run", r)
}

// ── runbook_list ───────────────────────────────────────────────────────────

type aiRunbookListCallable struct{ ep ipc.Endpoint }

func (c *aiRunbookListCallable) Name() string { return "runbook_list" }
func (c *aiRunbookListCallable) Description() string {
	return "列出本机可用的 runbook：./.hufu/runbooks、~/.hufu-ssh/runbooks 与内置的，带步骤数。只读。"
}
func (c *aiRunbookListCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *aiRunbookListCallable) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (c *aiRunbookListCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	return aiOpsReply("runbook_list", opstools.RunbookList())
}

// ── runbook_show ───────────────────────────────────────────────────────────

type aiRunbookShowCallable struct{ ep ipc.Endpoint }

func (c *aiRunbookShowCallable) Name() string { return "runbook_show" }
func (c *aiRunbookShowCallable) Description() string {
	return "查看一个 runbook（id 或文件路径）及其步骤：每一步是哪个安全动作、哪个检查包或哪次 facts 采集。只读。"
}
func (c *aiRunbookShowCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *aiRunbookShowCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "runbook id 或文件路径，来自 runbook_list"},
		},
		"required": []any{"id"},
	}
}
func (c *aiRunbookShowCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("runbook_show: %w", err)
	}
	return aiOpsReply("runbook_show", opstools.RunbookShow(a.ID))
}

// ── runbook_run ────────────────────────────────────────────────────────────

type aiRunbookRunCallable struct{ ep ipc.Endpoint }

func (c *aiRunbookRunCallable) Name() string { return "runbook_run" }
func (c *aiRunbookRunCallable) Description() string {
	return "对一台主机执行一个 runbook。dry_run 默认 true：只跑只读守卫，不改动主机。" +
		"真正执行必须 confirm=true 且 dry_run=false，届时每个改动步骤都是带 RequireApproval 的普通 exec，逐一弹出人工审批并写入审计。" +
		"受 AI 参与程度限制（该 runbook 及其步骤的 ai 声明，否则 ai.policy.participation；默认 ask）：ask 下只允许 dry-run，confirm=true 且 dry_run=false 会被拒；deny 连 dry-run 也拒绝。" +
		"步骤失败会停止；带 rollback 时只回滚能读到运行时备份路径的已执行步骤，其余标为 manual，绝不自动执行。"
}
func (c *aiRunbookRunCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead, admission.EffectExec, admission.EffectWrite}}
}
func (c *aiRunbookRunCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"runbook": map[string]any{"type": "string", "description": "runbook id 或文件路径，来自 runbook_list"},
			"dry_run": map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才真正执行改动步骤（受 AI 参与程度限制：默认 ask 下真跑会被拒）"},
			"confirm": map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只做 dry run（只读守卫）"},
		},
		"required": []any{"host", "runbook"},
	}
}
func (c *aiRunbookRunCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Runbook string `json:"runbook"`
		DryRun  *bool  `json:"dry_run"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("runbook_run: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Runbook) == "" {
		return "", fmt.Errorf("runbook_run: host and runbook are required")
	}
	// dry_run defaults to true: a model has to say explicitly (confirm=true
	// and dry_run=false) that it wants changes, and even then every changing
	// step still waits for a human approval.
	dryRun := true
	if a.Confirm && a.DryRun != nil && !*a.DryRun {
		dryRun = false
	}
	r := opstools.RunbookRun(ctx, aiOpsDeps(c.ep, runSessionID(env)), a.Host, a.Runbook, dryRun)
	return aiOpsReply("runbook_run", r)
}
