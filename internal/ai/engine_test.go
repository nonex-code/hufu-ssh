package ai

import (
	"context"
	"sort"
	"testing"

	"github.com/go-gocel/gocel/extension"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// TestSSHExtensionDescribesEveryProviderTool pins that the extension describes
// the callables it actually holds: the domain providers' tools must appear
// alongside the five base SSH tools, not a hand-maintained subset.
func TestSSHExtensionDescribesEveryProviderTool(t *testing.T) {
	ext := newSSHExtension(ipc.Endpoint{})
	info := extension.Describe(ext)
	if info.Name != "ssh" || info.Kind != extension.ExtensionKindNative {
		t.Fatalf("info = %+v", info)
	}
	described := make(map[string]bool, len(info.Callables))
	for _, name := range info.Callables {
		described[name] = true
	}
	for _, c := range ext.Callables() {
		if !described[c.Name()] {
			t.Fatalf("%s missing from Info().Callables = %v", c.Name(), info.Callables)
		}
	}
	if len(info.Callables) != len(ext.Callables()) {
		t.Fatalf("described %d callables, holds %d", len(info.Callables), len(ext.Callables()))
	}
}

// TestEngineCloseIsIdempotent pins that teardown goes through the agent, the
// single seam that releases installed extensions: the extension set is emptied
// on release, so a second Close must stay harmless.
func TestEngineCloseIsIdempotent(t *testing.T) {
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
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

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
		"ai_session_delete", "ai_session_list",
		"batch_upload",
		"check_run",
		"cluster_delete", "cluster_diff", "cluster_list", "cluster_monitor", "cluster_run", "cluster_save",
		"completer_abbr_add", "completer_abbr_delete", "completer_clear_host", "completer_prefs",
		"facts_get", "file_mkdir", "file_rename", "find", "forward_delete", "forward_save", "grep",
		"group_delete", "group_save", "host_delete", "host_move_group", "host_save", "monitor_purge", "read",
		"runbook_list", "runbook_run", "runbook_show",
		"script_delete", "script_export", "script_import", "script_list", "script_save",
		"settings_get", "settings_set",
		"ssh_compose_create", "ssh_compose_down", "ssh_compose_logs", "ssh_compose_ls",
		"ssh_compose_ps", "ssh_compose_restart", "ssh_compose_up",
		"ssh_container_commit", "ssh_container_config_create", "ssh_container_config_rm",
		"ssh_container_configs", "ssh_container_create", "ssh_container_edit",
		"ssh_container_export", "ssh_container_image_search", "ssh_container_images",
		"ssh_container_import", "ssh_container_info", "ssh_container_list",
		"ssh_container_logs", "ssh_container_network_create", "ssh_container_network_rm",
		"ssh_container_networks", "ssh_container_restart", "ssh_container_rm",
		"ssh_container_start", "ssh_container_stop", "ssh_container_upgrade",
		"ssh_container_volume_create", "ssh_container_volume_prune", "ssh_container_volume_rm",
		"ssh_container_volumes", "ssh_crontab", "ssh_crontab_write", "ssh_disk",
		"ssh_download", "ssh_exec", "ssh_firewall", "ssh_firewall_write",
		"ssh_health", "ssh_hosts", "ssh_image_build", "ssh_image_builder_prune",
		"ssh_image_prune", "ssh_image_pull", "ssh_image_push", "ssh_image_rm",
		"ssh_image_save", "ssh_image_tag", "ssh_k8s_cluster", "ssh_k8s_delete",
		"ssh_k8s_describe", "ssh_k8s_get",
		"ssh_k8s_logs", "ssh_k8s_rollout_restart", "ssh_k8s_scale", "ssh_ping",
		"ssh_process", "ssh_read", "ssh_safe_account",
		"ssh_safe_chmod", "ssh_safe_chown", "ssh_safe_config_set",
		"ssh_safe_cron",
		"ssh_safe_dd", "ssh_safe_firewall", "ssh_safe_kill",
		"ssh_safe_mkfs", "ssh_safe_mount", "ssh_safe_package",
		"ssh_safe_rm", "ssh_safe_rsync", "ssh_safe_service",
		"ssh_safe_system", "ssh_safe_write", "ssh_sample",
		"ssh_service", "ssh_service_disable", "ssh_service_enable", "ssh_service_journal",
		"ssh_service_reload", "ssh_service_restart", "ssh_service_show", "ssh_service_start",
		"ssh_service_stop", "ssh_services",
		"ssh_tail", "ssh_timer_disable", "ssh_timer_enable", "ssh_timer_start",
		"ssh_timer_stop", "ssh_timer_trigger", "ssh_timers", "ssh_upload",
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
	saved := []*model.Message{
		model.NewUserMessage("first"),
		{Role: model.RoleAssistant, Content: "answer"},
	}
	s := eng.RestoreSession(saved, nil)
	got := s.Snapshot()
	if len(got) != len(saved) {
		t.Fatalf("snapshot = %d messages, want %d", len(got), len(saved))
	}
	if got[0].Content != "first" || got[1].Content != "answer" {
		t.Fatalf("snapshot = %+v", got)
	}
}

// TestRestoreSessionKeepsCompactionCheckpoint pins that a saved conversation is
// reopened with the checkpoint that explains its trimmed context: the summary
// and the boundary are session state, so losing them would resend every elided
// round and forget what those rounds said.
func TestRestoreSessionKeepsCompactionCheckpoint(t *testing.T) {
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
	saved := []*model.Message{
		model.NewUserMessage("first"),
		{Role: model.RoleAssistant, Content: "answer"},
		model.NewUserMessage("second"),
		{Role: model.RoleAssistant, Content: "answer two"},
	}
	cp := &window.Compaction{Summary: "they talked about the first thing", FirstKept: 2}

	s := eng.RestoreSession(saved, cp)
	got := s.Checkpoint()
	if got == nil || got.Summary != cp.Summary || got.FirstKept != cp.FirstKept {
		t.Fatalf("checkpoint = %+v, want %+v", got, cp)
	}
	if got := len(s.Snapshot()); got != len(saved) {
		t.Fatalf("snapshot = %d messages, want %d", got, len(saved))
	}

	// The boundary is not bookkeeping: it decides what the next model call
	// sees. The summary stands in for the elided rounds, and only the rounds
	// from FirstKept on are sent again.
	modelCtx := s.conv.Context(context.Background())
	if len(modelCtx) != 3 || modelCtx[0].Content != cp.Summary {
		t.Fatalf("model context = %d messages (first %q), want the summary plus 2 kept rounds",
			len(modelCtx), modelCtx[0].Content)
	}

	// A checkpoint naming rounds this conversation does not hold is refused as
	// a whole, so the restore never half-applies a summary.
	bad := eng.RestoreSession(saved, &window.Compaction{Summary: "elsewhere", FirstKept: len(saved) + 1})
	if got := bad.Checkpoint(); got != nil {
		t.Fatalf("checkpoint = %+v, want it refused", got)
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
