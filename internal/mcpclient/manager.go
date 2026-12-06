package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// Approver decides an "approval" permission. It runs on the AI tool goroutine;
// the GUI implementation shows a modal question there.
type Approver func(server, tool string, args json.RawMessage) bool

// Manager owns the live external MCP servers and their namespaced tools.
type Manager struct {
	cfg     config.MCPConfig
	perm    func(server, tool string) string
	approve Approver
	log     *log.Logger

	mu      sync.Mutex
	clients map[string]Client
	tools   map[string][]Tool
	order   []string

	auditPath string
	sem       chan struct{}
}

// NewManager builds a manager. perm may be nil, which means allow.
func NewManager(cfg config.MCPConfig, perm func(string, string) string, logger *log.Logger, approvers ...Approver) *Manager {
	if logger == nil {
		logger = log.New(os.Stderr, "hufu-ssh mcp: ", log.LstdFlags)
	}
	var approve Approver
	if len(approvers) > 0 {
		approve = approvers[0]
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 2
	}
	return &Manager{cfg: cfg, perm: perm, approve: approve, log: logger, clients: map[string]Client{}, tools: map[string][]Tool{}, sem: make(chan struct{}, cfg.MaxConcurrent)}
}

// Start connects every enabled server. A broken server is logged and skipped;
// the built-in SSH tools stay available regardless.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.cfg.Servers {
		if !s.Enabled {
			continue
		}
		if _, ok := m.clients[s.Name]; ok {
			continue
		}
		timeout := time.Duration(s.Timeout)
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		client, err := m.newClient(cctx, s)
		if err == nil {
			err = client.Initialize(cctx)
		}
		var tools []Tool
		if err == nil {
			tools, err = client.ListTools(cctx)
		}
		cancel()
		if err != nil {
			if client != nil {
				_ = client.Close()
			}
			m.log.Printf("%s: %v", s.Name, err)
			continue
		}
		m.clients[s.Name] = client
		m.tools[s.Name] = tools
		m.order = append(m.order, s.Name)
	}
}

func (m *Manager) newClient(ctx context.Context, s config.MCPServer) (Client, error) {
	switch s.Transport {
	case "stdio":
		return newStdio(ctx, s)
	case "http":
		return newHTTP(s)
	default:
		return nil, fmt.Errorf("unsupported transport %q", s.Transport)
	}
}

// ToolInstance is one discovered tool with its server name.
type ToolInstance struct {
	Server string
	Tool   Tool
}

// Tools returns the discovered tools in server order.
func (m *Manager) Tools() []ToolInstance {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ToolInstance
	for _, server := range m.order {
		for _, t := range m.tools[server] {
			out = append(out, ToolInstance{Server: server, Tool: t})
		}
	}
	return out
}

// Call invokes server.tool. It checks permission first, applies a timeout and
// the result-size limit, and writes one audit line whether the call succeeds
// or fails.
func (m *Manager) Call(ctx context.Context, server, tool string, args json.RawMessage) (string, error) {
	m.mu.Lock()
	client := m.clients[server]
	known := false
	for _, t := range m.tools[server] {
		if t.Name == tool {
			known = true
			break
		}
	}
	m.mu.Unlock()
	if client == nil {
		return "", fmt.Errorf("mcp server %q is not connected", server)
	}
	if !known {
		return "", fmt.Errorf("mcp server %q has no tool %q", server, tool)
	}
	perm := "allow"
	if m.perm != nil {
		perm = m.perm(server, tool)
	}
	if perm == "deny" {
		err := fmt.Errorf("mcp permission denied for %s.%s", server, tool)
		m.auditRefused(server, tool, args, "denied by mcp.permissions", err)
		return "", err
	}
	if perm == "approval" {
		if m.approve == nil {
			err := fmt.Errorf("mcp tool %s.%s requires approval; no approval UI is available", server, tool)
			m.auditRefused(server, tool, args, "approval unavailable", err)
			return "", err
		}
		if !m.approve(server, tool, args) {
			err := fmt.Errorf("mcp tool %s.%s was denied by the user", server, tool)
			m.auditRefused(server, tool, args, "denied by the user", err)
			return "", err
		}
	}

	timeout := 30 * time.Second
	for _, s := range m.cfg.Servers {
		if s.Name == server && s.Timeout > 0 {
			timeout = time.Duration(s.Timeout)
			break
		}
	}
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	out, err := client.Call(cctx, tool, args)
	dur := time.Since(start)
	if max := m.cfg.MaxBytes; max > 0 && len(out) > max {
		out = clipRunes(out, max) + "\n…（结果已截断）"
	}
	m.audit(server, tool, args, out, err, dur)
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *Manager) audit(server, tool string, args json.RawMessage, result string, callErr error, dur time.Duration) {
	fields := map[string]any{
		"result":      clip(result, 2000),
		"duration_ms": dur.Milliseconds(),
		"ok":          callErr == nil,
	}
	if callErr != nil {
		fields["error"] = callErr.Error()
	}
	m.writeAudit(server, tool, args, fields)
}

// auditRefused records a call that never reached the server. F5.1.2 says a
// refused action still belongs in the trail: "why did the agent's MCP call do
// nothing" is the first thing an operator asks.
func (m *Manager) auditRefused(server, tool string, args json.RawMessage, why string, callErr error) {
	m.writeAudit(server, tool, args, map[string]any{
		"result":      "",
		"duration_ms": 0,
		"ok":          false,
		"refused":     why,
		"error":       callErr.Error(),
	})
}

func (m *Manager) writeAudit(server, tool string, args json.RawMessage, fields map[string]any) {
	path := m.auditPath
	if path == "" {
		dir, err := appdir.Dir()
		if err != nil {
			return
		}
		path = filepath.Join(dir, "mcp-audit.jsonl")
	}
	entry := map[string]any{
		"ts":     time.Now().UTC().Format(time.RFC3339Nano),
		"server": server,
		"tool":   tool,
		"args":   clip(string(args), 2000),
	}
	for k, v := range fields {
		entry[k] = v
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// clip cuts a string to n bytes without splitting a UTF-8 rune, so a truncated
// result or argument summary never writes invalid bytes into the audit file.
func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return clipRunes(s, n) + "…"
}

// clipRunes is clip without the marker, for callers that append their own.
func clipRunes(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Close stops every child/HTTP client.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var first error
	for name, c := range m.clients {
		if err := c.Close(); err != nil && first == nil {
			first = fmt.Errorf("%s: %w", name, err)
		}
	}
	m.clients = map[string]Client{}
	m.tools = map[string][]Tool{}
	m.order = nil
	return first
}

// SetAuditPath overrides the audit file, for tests.
func (m *Manager) SetAuditPath(path string) { m.auditPath = path }

// PermissionKeys lists the effective permission keys for diagnostics.
func (m *Manager) PermissionKeys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, server := range m.order {
		for _, t := range m.tools[server] {
			out = append(out, server+"."+t.Name)
		}
	}
	return out
}

// NamespacedName is the expression the model sees.
func NamespacedName(server, tool string) string { return server + "." + tool }

// SplitName splits a namespaced tool name. Server names may not contain dots.
func SplitName(name string) (server, tool string, ok bool) {
	i := strings.IndexByte(name, '.')
	if i <= 0 || i == len(name)-1 {
		return "", "", false
	}
	return name[:i], name[i+1:], true
}
