// Package ai wraps the gocel agent engine for the hufu-ssh GUI. It owns the
// LLM provider adapter, the SSH tool set, conversation state and the channel
// consumer that pushes streaming events to the UI.
package ai

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"

	gocel "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/mcpclient"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// Engine is the embedded AI Copilot: a gocel Agent wired to hufu-ssh's SSH
// agent over IPC, with an OpenAI-compatible LLM provider.
type Engine struct {
	agent        *gocel.Agent
	model        *chatModel
	cfg          config.AIConfig
	ep           ipc.Endpoint
	logger       *log.Logger
	systemPrompt string
	ctxProvider  ContextProvider

	mu  sync.Mutex
	cur *Session // current conversation, nil when idle
}

// NewEngine creates the AI engine without external MCP servers.
func NewEngine(cfg config.AIConfig, ep ipc.Endpoint) (*Engine, error) {
	return NewEngineWithMCP(cfg, config.MCPConfig{}, nil, ep)
}

// NewEngineWithMCP creates the AI engine and connects the configured MCP
// servers. A broken server is logged, not fatal: the built-in tools remain.
func NewEngineWithMCP(cfg config.AIConfig, mcp config.MCPConfig, perm func(string, string) string, ep ipc.Endpoint, approvers ...mcpclient.Approver) (*Engine, error) {
	if !cfg.Enabled {
		return nil, errors.New("ai: copilot is disabled")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("ai: api_key is empty")
	}

	logger := log.New(os.Stderr, "hufu-ssh ai: ", log.LstdFlags)
	SetMaxConcurrent(cfg.Policy.MaxConcurrent)
	// The global AI participation (ai.policy.participation) is read by the
	// shared ops gate (opstools.AIParticipation): install it here so the AI
	// write tools and runbook_run follow the configured default.
	if err := opstools.SetAIParticipation(cfg.Policy.Participation); err != nil {
		return nil, fmt.Errorf("ai: %w", err)
	}

	modelCfg := cfg.ActiveModelConfig()
	model, err := newChatModel(cfg, modelCfg)
	if err != nil {
		return nil, fmt.Errorf("ai: chat model: %w", err)
	}

	sshExt := newSSHExtension(ep)
	localExt := newLocalExtension()

	systemPrompt := buildSystemPrompt(cfg)
	if memory, merr := LoadMemory(cfg); merr == nil {
		systemPrompt = JoinContext(systemPrompt, MemoryPrompt(memory))
	} else {
		logger.Printf("memory: %v", merr)
	}

	opts := []gocel.Option{
		gocel.WithName("hufu-ssh-copilot"),
		gocel.WithModel(model),
		gocel.WithExtension(sshExt, localExt),
		gocel.WithSystemPrompt(systemPrompt),
		gocel.WithMaxSteps(20),
	}
	if len(mcp.Servers) > 0 {
		// Hand the extension to the agent even when no server advertised a
		// usable tool: installation transfers ownership, so the agent's Close
		// releases the manager's connections either way.
		opts = append(opts, gocel.WithExtension(mcpclient.NewExtension(mcp, perm, logger, approvers...)))
	}
	agent, err := gocel.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("ai: gocel agent: %w", err)
	}

	e := &Engine{
		agent:        agent,
		model:        model,
		cfg:          cfg,
		ep:           ep,
		logger:       logger,
		systemPrompt: systemPrompt,
	}
	return e, nil
}

// NewSession starts a fresh conversation. The previous session, if any, is
// discarded.
func (e *Engine) NewSession() *Session {
	return e.RestoreSession(nil, nil)
}

// RestoreSession starts a conversation seeded with a saved transcript and its
// compaction checkpoint. The next turn sees the old messages as context, so a
// restored chat continues where it left off instead of starting from scratch.
func (e *Engine) RestoreSession(msgs []*model.Message, cp *window.Compaction) *Session {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := newSession(e.agent, e.cfg, e.systemPrompt, e.ctxProvider)
	if len(msgs) > 0 {
		s.conv.Append(model.CloneMessages(msgs)...)
	}
	// The checkpoint is adopted only after the transcript is in place: the
	// window refuses a boundary that names rounds this conversation does not
	// hold, so a saved summary is restored only together with the messages it
	// stands in for.
	if w, ok := s.conv.(interface{ Restore(*window.Compaction) }); ok {
		w.Restore(cp)
	}
	e.cur = s
	return s
}

// Session returns the current conversation, or nil.
func (e *Engine) Session() *Session {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cur
}

// SetContextProvider installs the dynamic context builder for this engine and
// its live session. The window calls it once after NewEngine and after every
// engine restart.
func (e *Engine) SetContextProvider(p ContextProvider) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ctxProvider = p
	if e.cur != nil {
		e.cur.ctxProvider = p
	}
}

// LastExecSummary returns the last ssh_exec outcome, or "".
func (e *Engine) LastExecSummary() string {
	e.mu.Lock()
	s := e.cur
	e.mu.Unlock()
	if s == nil {
		return ""
	}
	return s.LastExecSummary()
}

// ListModels probes the provider's /v1/models endpoint and returns model IDs.
func (e *Engine) ListModels(ctx context.Context) ([]string, error) {
	return e.model.ListModels(ctx)
}

// Close releases the engine's resources. gocel's Agent.Close is the single
// teardown seam: it releases every installed extension in reverse installation
// order — the SSH and local ones are no-ops, the MCP one closes its servers —
// and detaches their hooks.
func (e *Engine) Close() error {
	e.mu.Lock()
	agent := e.agent
	e.cur = nil
	e.mu.Unlock()
	if agent == nil {
		return nil
	}
	return agent.Close()
}

// buildSystemPrompt constructs the system prompt from the AI config.
func buildSystemPrompt(_ config.AIConfig) string {
	return `你是 hufu-ssh 的 AI Copilot，一个嵌入在 SSH 客户端中的智能助手。你只能通过受策略约束的工具访问远端，凭据始终留在本机 agent。

## 你的能力
- 通过 ssh_exec 在远程服务器上执行命令（host 参数是配置的别名）
- 通过 ssh_upload / ssh_download 传输文件
- 通过 ssh_ping 验证连接
- 通过 ssh_hosts 列出 AI 被允许操作的主机（daemon 按每台主机的「允许 AI 操作」过滤；不在列表里的主机对 AI 不可见）
- 通过 find / read / grep 在本机查找、读取和搜索文件（只读，路径可为绝对路径）
- 通过 terminal_fill 把命令填入用户当前终端（只填不回车，用户按回车后才会运行）
- 通过 terminal_exec 在用户当前终端里执行一条命令并等它结束，把新输出拿回来（需要 ai.policy.terminal=execute 且用户确认；退出码拿不到）

## 规则
1. 先解释你将执行什么操作，再调用工具。
2. 执行命令时优先使用只读命令（ls、cat、grep、df、ps、systemctl status 等）。
3. 破坏性操作（rm、systemctl stop/restart、reboot 等）必须明确告知风险并等待用户确认。
4. 工具返回的 stdout/stderr 原样呈现给用户，不要截断或改写。
5. 如果命令执行失败，分析错误原因并给出建议。
6. 用中文回复，代码块和命令保持英文。
7. 一次回复中如果需要调用多个工具，可以并行调用（不同 host 之间）。
8. 当前会话没有活跃主机时，提醒用户先在标签页中选择或连接一台主机。
9. 使用工具时直接发起工具调用；不要在正文里输出 DSML、XML 或 JSON 形式的调用标记。
10. 本机文件工具只能读取；不要尝试写入、修改或删除本机文件。
11. 上传本机文件前，可以先用 find 找到路径、用 read 确认内容，再用 ssh_upload 上传。
12. terminal_fill 只填输入行、不按回车，不要说成「已经执行」；terminal_exec 会真的回车并等结果，返回 JSON（含 finished / timed_out / still_running / exit_code 恒为 null）。需要退出码或强结果的命令优先用 ssh_exec，不要用 terminal_exec。
13. 工具报「AI 不允许操作主机 …」或用户拒绝确认时，把原因原样告诉用户，不要换一个主机或别名重试。

## 输出格式
- 代码和命令用 Markdown 代码块包裹，标注语言
- 表格数据用 Markdown 表格呈现
- 重要警告用 > 引用块
`
}
