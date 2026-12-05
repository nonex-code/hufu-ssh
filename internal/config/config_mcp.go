package config

import (
	"fmt"
	"strings"
	"time"
)

// MCPConfig is the external Model Context Protocol client configuration.
type MCPConfig struct {
	Servers     []MCPServer       `json:"servers,omitempty"`
	Permissions map[string]string `json:"permissions,omitempty"`
	// MaxBytes caps one tool result before it reaches the model.
	MaxBytes int `json:"max_bytes,omitempty"`
	// MaxConcurrent caps simultaneous MCP calls.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
}

// MCPServer is one external MCP server.
type MCPServer struct {
	Name      string            `json:"name"`
	Enabled   bool              `json:"enabled"`
	Transport string            `json:"transport"` // stdio | http
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       []string          `json:"env,omitempty"` // KEY=value, env:NAME or file:PATH
	Cwd       string            `json:"cwd,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Timeout   Duration          `json:"timeout,omitempty"`
}

// PrepareMCP fills defaults and validates every server. It deliberately keeps
// env:/file: references unresolved: the client resolves them at connect time,
// so writing the vault back never replaces a reference with a secret.
func (c *Config) prepareMCP() error {
	m := &c.MCP
	if m.MaxBytes <= 0 {
		m.MaxBytes = 1 << 20
	}
	if m.MaxConcurrent <= 0 {
		m.MaxConcurrent = 2
	}
	seen := map[string]bool{}
	for i := range m.Servers {
		s := &m.Servers[i]
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" {
			return fmt.Errorf("mcp.servers[%d].name is required", i)
		}
		if seen[s.Name] {
			return fmt.Errorf("mcp.servers: duplicate name %q", s.Name)
		}
		seen[s.Name] = true
		if s.Transport == "" {
			s.Transport = "stdio"
		}
		if s.Timeout == 0 {
			s.Timeout = Duration(30 * time.Second)
		}
		switch s.Transport {
		case "stdio":
			if strings.TrimSpace(s.Command) == "" {
				return fmt.Errorf("mcp.servers[%d] %q: command is required", i, s.Name)
			}
		case "http":
			if !strings.HasPrefix(s.URL, "http://") && !strings.HasPrefix(s.URL, "https://") {
				return fmt.Errorf("mcp.servers[%d] %q: url must start with http:// or https://", i, s.Name)
			}
		default:
			return fmt.Errorf("mcp.servers[%d] %q: transport must be stdio or http", i, s.Name)
		}
	}
	for key, perm := range m.Permissions {
		switch perm {
		case "allow", "approval", "deny":
		default:
			return fmt.Errorf("mcp.permissions[%q] must be allow, approval or deny", key)
		}
	}
	return nil
}

// MCPPermission returns the effective permission for one namespaced tool.
// Specific server.tool wins over server, then "*", then allow.
func (c *Config) MCPPermission(server, tool string) string {
	if c == nil {
		return "allow"
	}
	p := c.MCP.Permissions
	for _, key := range []string{server + "." + tool, server, "*"} {
		if v, ok := p[key]; ok {
			return v
		}
	}
	return "allow"
}
