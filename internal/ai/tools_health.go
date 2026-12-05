package ai

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// init registers the health tools with the engine's provider registry. The
// engine merges them next to ssh_exec and the read-only local tools.
func init() { RegisterToolProvider(healthToolProvider) }

// healthToolProvider is the A3 domain's contribution to the AI tool set.
func healthToolProvider(ep ipc.Endpoint) []contract.Callable {
	return []contract.Callable{
		&sshHealthCallable{ep: ep},
		&sshSampleCallable{ep: ep},
	}
}

// healthJSON renders a snapshot for the model, bounded and compact so the
// reply is parseable and cannot flood the context.
func healthJSON(s *proto.HealthSnapshot) (string, error) {
	if s == nil {
		return "", fmt.Errorf("no health snapshot")
	}
	b, err := health.EncodeSnapshot(*s, health.MaxToolBytes)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ── ssh_health ──────────────────────────────────────────────────────────────

type sshHealthCallable struct{ ep ipc.Endpoint }

func (c *sshHealthCallable) Name() string { return "ssh_health" }
func (c *sshHealthCallable) Description() string {
	return "读取一台主机的健康快照：当前值、最近采样、Δ、阈值与连接状态。" +
		"session_id 可选，默认最近活跃会话；没有会话时返回明确状态与原因。"
}
func (c *sshHealthCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{
		Kind:    protocol.ToolKindFunction,
		Source:  protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead},
	}
}
func (c *sshHealthCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名，用 ssh_list_hosts 查看"},
			"session_id": map[string]any{"type": "string", "description": "会话 ID（可选），默认该主机最近活跃的会话"},
		},
		"required": []any{"host"},
	}
}
func (c *sshHealthCallable) Run(ctx context.Context, _ contract.RunContext, argsJSON string) (string, error) {
	var args struct {
		Host      string `json:"host"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_health: %w", err)
	}
	resp := client.Call(ctx, c.ep, proto.Request{
		Op:        proto.OpHealth,
		Source:    proto.SourceAI,
		Tool:      "ssh_health",
		Host:      args.Host,
		SessionID: args.SessionID,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_health %s: %s", args.Host, resp.Error.Message)
	}
	return healthJSON(resp.Health)
}

// ── ssh_sample ──────────────────────────────────────────────────────────────

type sshSampleCallable struct{ ep ipc.Endpoint }

func (c *sshSampleCallable) Name() string { return "ssh_sample" }
func (c *sshSampleCallable) Description() string {
	return "没有窗口会话时按需采样：默认 3 次、间隔 10 秒，返回采样与变化。" +
		"受超时、审批与审计约束。"
}
func (c *sshSampleCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{
		Kind:    protocol.ToolKindFunction,
		Source:  protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectRead, protocol.EffectExec},
	}
}
func (c *sshSampleCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":       map[string]any{"type": "string", "description": "主机别名"},
			"samples":    map[string]any{"type": "integer", "description": "采样次数，默认 3，最多 10"},
			"interval_s": map[string]any{"type": "integer", "description": "采样间隔秒数，默认 10"},
			"timeout_s":  map[string]any{"type": "integer", "description": "整体超时秒数（可选）"},
		},
		"required": []any{"host"},
	}
}
func (c *sshSampleCallable) Run(ctx context.Context, _ contract.RunContext, argsJSON string) (string, error) {
	var args struct {
		Host     string `json:"host"`
		Samples  int    `json:"samples"`
		Interval int    `json:"interval_s"`
		Timeout  int    `json:"timeout_s"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_sample: %w", err)
	}
	resp := client.Call(ctx, c.ep, proto.Request{
		Op:       proto.OpSample,
		Source:   proto.SourceAI,
		Tool:     "ssh_sample",
		Host:     args.Host,
		Samples:  args.Samples,
		Interval: args.Interval,
		Timeout:  args.Timeout,
	})
	if resp.Error != nil {
		if resp.Health != nil {
			if body, err := healthJSON(resp.Health); err == nil {
				return "", fmt.Errorf("ssh_sample %s: %s; partial data: %s", args.Host, resp.Error.Message, body)
			}
		}
		return "", fmt.Errorf("ssh_sample %s: %s", args.Host, resp.Error.Message)
	}
	return healthJSON(resp.Health)
}
