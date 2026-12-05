package mcpclient

import (
	"context"
	"encoding/json"
	"log"

	"github.com/go-gocel/gocel/contract"
	"github.com/go-gocel/gocel/protocol"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// Extension exposes discovered MCP tools to gocel. Each callable is named
// server.tool so two servers cannot shadow each other.
type Extension struct {
	m         *Manager
	callables []contract.Callable
}

// NewExtension connects the configured servers and builds their callables.
// A connection failure is logged; the extension is still returned so the
// model can use the built-in tools.
func NewExtension(cfg config.MCPConfig, perm func(string, string) string, logger *log.Logger, approvers ...Approver) *Extension {
	m := NewManager(cfg, perm, logger, approvers...)
	m.Start(context.Background())
	e := &Extension{m: m}
	for _, ti := range m.Tools() {
		e.callables = append(e.callables, &mcpCallable{m: m, server: ti.Server, tool: ti.Tool})
	}
	return e
}

func (e *Extension) Name() string { return "mcp" }
func (e *Extension) Callables() []contract.Callable {
	return e.callables
}
func (e *Extension) RegisterHooks(contract.Registrar) func() { return nil }
func (e *Extension) Release() error {
	if e == nil || e.m == nil {
		return nil
	}
	return e.m.Close()
}

// Manager exposes the connection for settings "test connection".
func (e *Extension) Manager() *Manager { return e.m }

type mcpCallable struct {
	m      *Manager
	server string
	tool   Tool
}

func (c *mcpCallable) Name() string { return NamespacedName(c.server, c.tool.Name) }
func (c *mcpCallable) Description() string {
	if c.tool.Description != "" {
		return c.tool.Description
	}
	return "External MCP tool " + c.tool.Name + " from " + c.server
}
func (c *mcpCallable) Schema() map[string]any {
	var out map[string]any
	if len(c.tool.InputSchema) > 0 {
		if err := json.Unmarshal(c.tool.InputSchema, &out); err == nil && out != nil {
			return out
		}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (c *mcpCallable) Meta() protocol.ToolMeta {
	return protocol.ToolMeta{
		Kind:    protocol.ToolKindFunction,
		Source:  protocol.HostGo,
		Effects: []protocol.Effect{protocol.EffectExec},
	}
}
func (c *mcpCallable) Run(ctx context.Context, _ contract.RunContext, argsJSON string) (string, error) {
	return c.m.Call(ctx, c.server, c.tool.Name, json.RawMessage(argsJSON))
}
