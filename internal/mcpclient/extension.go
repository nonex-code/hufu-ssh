package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/go-gocel/gocel/admission"
	extcontract "github.com/go-gocel/gocel/extension/contract"
	"github.com/go-gocel/gocel/tools"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// Extension exposes discovered MCP tools to gocel. Each server keeps its own
// namespace, so two servers offering the same tool cannot shadow each other.
type Extension struct {
	m         *Manager
	callables []tools.Callable
}

// NewExtension connects the configured servers and builds their callables.
// A connection failure is logged; the extension is still returned so the
// model can use the built-in tools.
func NewExtension(cfg config.MCPConfig, perm func(string, string) string, logger *log.Logger, approvers ...Approver) *Extension {
	m := NewManager(cfg, perm, logger, approvers...)
	m.Start(context.Background())
	e := &Extension{m: m}
	seen := map[string]bool{}
	for _, ti := range m.Tools() {
		name := uniqueName(ExposedName(ti.Server, ti.Tool.Name), seen)
		e.callables = append(e.callables, &mcpCallable{m: m, server: ti.Server, tool: ti.Tool, exposed: name})
	}
	return e
}

func (e *Extension) Name() string { return "mcp" }
func (e *Extension) Callables() []tools.Callable {
	return e.callables
}

// ToolNames lists the exposed names with their origin, for tests and settings.
func (e *Extension) ToolNames() []string {
	out := make([]string, 0, len(e.callables))
	for _, c := range e.callables {
		out = append(out, c.Name())
	}
	return out
}

func (e *Extension) RegisterHooks(extcontract.Registrar) func() { return nil }
func (e *Extension) Release() error {
	if e == nil || e.m == nil {
		return nil
	}
	return e.m.Close()
}

// Manager exposes the connection for settings "test connection".
func (e *Extension) Manager() *Manager { return e.m }

// maxNameLen is the provider limit for a function name; gocel applies the same
// bound to its own tool names.
const maxNameLen = 64

// nameSeparator joins a server to one of its tools inside an exposed name.
// The separator is "__", not ".": a tool name is sent to the model provider,
// whose grammar admits only [a-zA-Z0-9_-] up to 64 characters. A dot makes the
// provider reject the whole request — every turn, naming the tool array — so one
// configured server would take the conversation down.
const nameSeparator = "__"

// ExposedName maps one server's tool onto the name the model calls it by. The
// canonical `server.tool` stays what the configuration, the permission map and
// the audit trail use; this only normalizes the character set.
func ExposedName(server, tool string) string {
	s, t := sanitizeName(server), sanitizeName(tool)
	if len(s)+len(t)+len(nameSeparator) > maxNameLen {
		// The tool identifies the call, so trim the server prefix first.
		room := maxNameLen - len(t) - len(nameSeparator)
		switch {
		case room >= 0:
			s = s[:room]
		default:
			s = ""
			if len(t) > maxNameLen-len(nameSeparator) {
				t = t[:maxNameLen-len(nameSeparator)]
			}
		}
	}
	name := s + nameSeparator + t
	if name == nameSeparator || name == "" {
		return "mcp_tool"
	}
	return name
}

// sanitizeName replaces every rune outside [a-zA-Z0-9_-] with an underscore.
func sanitizeName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// uniqueName keeps a name free of collisions, numbering repeats when two
// different server/tool pairs normalize to the same string. seen is updated.
func uniqueName(name string, seen map[string]bool) string {
	if !seen[name] {
		seen[name] = true
		return name
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("_%d", n)
		base := name
		if len(base)+len(suffix) > maxNameLen {
			base = base[:maxNameLen-len(suffix)]
		}
		candidate := base + suffix
		if !seen[candidate] {
			seen[candidate] = true
			return candidate
		}
	}
}

type mcpCallable struct {
	m       *Manager
	server  string
	tool    Tool
	exposed string
}

func (c *mcpCallable) Name() string { return c.exposed }
func (c *mcpCallable) Description() string {
	origin := "来源：MCP 服务器 " + NamespacedName(c.server, c.tool.Name)
	if strings.TrimSpace(c.tool.Description) != "" {
		return strings.TrimSpace(c.tool.Description) + "（" + origin + "）"
	}
	return "外部 MCP 工具 " + c.tool.Name + "（" + origin + "）"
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

// Meta declares a bridged MCP tool the way gocel's own MCP host declares it: a
// Go adapter presents a remote capability, so the tool is external and its
// source is the MCP server; invoking it may execute on the remote side and
// reaches the network. Provided is the full set because this bridge imposes no
// sandbox — the server can do anything its own policy allows — and a zero value
// would be read as "the host provides nothing", which the admission gate turns
// into a denial of every call. The real gate is the manager's per-server
// permission callback, not this declaration.
func (c *mcpCallable) Meta() tools.ToolMeta {
	return tools.ToolMeta{
		Kind:     tools.ToolKindExternal,
		Source:   tools.HostMCP,
		Effects:  []admission.Effect{admission.EffectExec, admission.EffectNetwork},
		Provided: admission.AllEffects(),
	}
}
func (c *mcpCallable) Run(ctx context.Context, _ tools.Run, argsJSON string) (string, error) {
	return c.m.Call(ctx, c.server, c.tool.Name, json.RawMessage(argsJSON))
}
