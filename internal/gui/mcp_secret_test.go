package gui

import (
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// TestMCPSecretSurvivesAnOtherFieldEdit: config_get redacts a literal header to
// "" with a headers_set marker, and mcp_save replaces the whole block. The
// window therefore sends "" for that key, and the server keeps the stored value
// for the same server and key — so editing another field of the server neither
// wipes the token nor blocks the save.
func TestMCPSecretSurvivesAnOtherFieldEdit(t *testing.T) {
	a, ag := settingsAgentApp(t, "mcp", func(cfg *config.Config) error {
		cfg.MCP.Servers = []config.MCPServer{{
			Name: "alpha", Enabled: true, Transport: "http", URL: "https://mcp.example/mcp",
			Headers: map[string]string{"Authorization": "Bearer s3cret"},
			Timeout: config.Duration(30 * time.Second),
		}}
		return nil
	})

	// What the window sees: the header key with an empty value.
	cfg := a.config()
	if cfg == nil || len(cfg.MCP.Servers) != 1 {
		t.Fatalf("snapshot = %+v", cfg)
	}
	srv := cfg.MCP.Servers[0]
	if srv.Headers["Authorization"] != "" {
		t.Fatalf("the snapshot carried the literal secret: %q", srv.Headers["Authorization"])
	}

	// The human edits the command (not the header) and saves the list.
	edited := append([]config.MCPServer(nil), cfg.MCP.Servers...)
	edited[0].Command = "npx2"
	a.saveMCPServers(edited)
	if a.mcpMsg != "" {
		t.Fatalf("the save was refused: %q", a.mcpMsg)
	}

	got := ag.Config().MCP.Servers
	if len(got) != 1 {
		t.Fatalf("servers after save = %+v", got)
	}
	if got[0].Command != "npx2" {
		t.Fatalf("the edited field did not land: %+v", got[0])
	}
	if got[0].Headers["Authorization"] != "Bearer s3cret" {
		t.Fatalf("the stored MCP token was wiped: %+v", got[0].Headers)
	}
}
