package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPDefaultsAndPermission(t *testing.T) {
	cfg, err := Parse([]byte(`{
	  "defaults": {},
	  "hosts": {},
	  "mcp": {
	    "servers": [{"name":"jira","enabled":true,"transport":"stdio","command":"npx","args":["-y","server"]}],
	    "permissions": {"jira.search":"deny","jira":"allow","*":"approval"}
	  }
	}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MCP.MaxBytes == 0 || cfg.MCP.MaxConcurrent == 0 {
		t.Fatalf("defaults = %+v", cfg.MCP)
	}
	if got := cfg.MCPPermission("jira", "search"); got != "deny" {
		t.Fatalf("specific = %q", got)
	}
	if got := cfg.MCPPermission("jira", "create"); got != "allow" {
		t.Fatalf("server = %q", got)
	}
	if got := cfg.MCPPermission("other", "x"); got != "approval" {
		t.Fatalf("wildcard = %q", got)
	}
}

func TestMCPValidation(t *testing.T) {
	bad := []string{
		`{"defaults":{},"hosts":{},"mcp":{"servers":[{"name":"","command":"x"}]}}`,
		`{"defaults":{},"hosts":{},"mcp":{"servers":[{"name":"a","command":"x"},{"name":"a","command":"y"}]}}`,
		`{"defaults":{},"hosts":{},"mcp":{"servers":[{"name":"a","transport":"http","url":"ftp://x"}]}}`,
		`{"defaults":{},"hosts":{},"mcp":{"servers":[{"name":"a","transport":"bogus","command":"x"}]}}`,
		`{"defaults":{},"hosts":{},"mcp":{"servers":[],"permissions":{"*":"sometimes"}}}`,
	}
	for _, in := range bad {
		if _, err := Parse([]byte(in), ""); err == nil {
			t.Fatalf("accepted %s", in)
		}
	}
}

func TestMCPSecretRefsSurviveMarshal(t *testing.T) {
	cfg, err := Parse([]byte(`{
	  "defaults": {},
	  "hosts": {},
	  "mcp": {"servers":[{"name":"s","enabled":true,"command":"x","env":["TOKEN=env:MY_TOKEN"],"headers":{"Authorization":"file:/tmp/token"}}]}
	}`), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		MCP struct {
			Servers []MCPServer `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "env:MY_TOKEN") || !strings.Contains(string(b), "file:/tmp/token") {
		t.Fatalf("refs were resolved: %s", b)
	}
}
