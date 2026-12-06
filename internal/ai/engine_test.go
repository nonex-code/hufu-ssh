package ai

import (
	"context"
	"sort"
	"testing"

	"github.com/go-gocel/gocel/protocol"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// TestEngineOffersSSHAndReadOnlyLocalTools pins the enabled tool set: the SSH
// tools plus gocel's read-only local find/read/grep, and none of its write,
// edit or terminal tools.
func TestEngineOffersSSHAndReadOnlyLocalTools(t *testing.T) {
	eng, err := NewEngine(config.AIConfig{
		Enabled:     true,
		Endpoint:    "http://127.0.0.1:1/v1",
		APIKey:      "test-key",
		Models:      []config.AIModel{{ID: "test-model"}},
		ActiveModel: "test-model",
	}, ipc.Endpoint{})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	var got []string
	for _, c := range eng.agent.Registry().List(context.Background()) {
		got = append(got, c.Name())
	}
	sort.Strings(got)
	want := []string{
		"find", "grep", "read",
		"ssh_disk", "ssh_download", "ssh_exec",
		"ssh_health", "ssh_hosts", "ssh_ping",
		"ssh_process", "ssh_read", "ssh_safe_account",
		"ssh_safe_chmod", "ssh_safe_chown", "ssh_safe_cron",
		"ssh_safe_dd", "ssh_safe_firewall", "ssh_safe_kill",
		"ssh_safe_mkfs", "ssh_safe_mount", "ssh_safe_package",
		"ssh_safe_rm", "ssh_safe_rsync", "ssh_safe_service",
		"ssh_safe_system", "ssh_safe_write", "ssh_sample",
		"ssh_service", "ssh_tail", "ssh_upload",
	}
	if len(got) != len(want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tools = %v, want %v", got, want)
		}
	}
}

// TestRestoreSessionKeepsTranscript pins that a saved conversation becomes the
// next turn's context, and that Snapshot returns the same history.
func TestRestoreSessionKeepsTranscript(t *testing.T) {
	eng, err := NewEngine(config.AIConfig{
		Enabled:     true,
		Endpoint:    "http://127.0.0.1:1/v1",
		APIKey:      "test-key",
		Models:      []config.AIModel{{ID: "test-model"}},
		ActiveModel: "test-model",
	}, ipc.Endpoint{})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	saved := []*protocol.Message{
		protocol.NewUserMessage("first"),
		{Role: protocol.RoleAssistant, Content: "answer"},
	}
	s := eng.RestoreSession(saved)
	got := s.Snapshot()
	if len(got) != len(saved) {
		t.Fatalf("snapshot = %d messages, want %d", len(got), len(saved))
	}
	if got[0].Content != "first" || got[1].Content != "answer" {
		t.Fatalf("snapshot = %+v", got)
	}
}

func TestEngineWithBrokenMCPKeepsBuiltinTools(t *testing.T) {
	eng, err := NewEngineWithMCP(config.AIConfig{
		Enabled:     true,
		Endpoint:    "http://127.0.0.1:1/v1",
		APIKey:      "test-key",
		Models:      []config.AIModel{{ID: "test-model"}},
		ActiveModel: "test-model",
	}, config.MCPConfig{Servers: []config.MCPServer{{Name: "bad", Enabled: true, Command: "definitely-not-a-real-command"}}}, nil, ipc.Endpoint{})
	if err != nil {
		t.Fatalf("NewEngineWithMCP: %v", err)
	}
	defer eng.Close()
	var names []string
	for _, c := range eng.agent.Registry().List(context.Background()) {
		names = append(names, c.Name())
	}
	found := false
	for _, n := range names {
		if n == "ssh_exec" {
			found = true
		}
	}
	if !found {
		t.Fatalf("built-in tools missing: %v", names)
	}
}
