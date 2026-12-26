package ai

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

func TestSafeToolNames(t *testing.T) {
	want := []string{
		"ssh_safe_rm", "ssh_safe_write", "ssh_safe_rsync", "ssh_safe_dd",
		"ssh_safe_mkfs", "ssh_safe_mount", "ssh_safe_chmod", "ssh_safe_chown",
		"ssh_safe_kill", "ssh_safe_service", "ssh_safe_firewall", "ssh_safe_system",
		"ssh_safe_account", "ssh_safe_package", "ssh_safe_cron", "ssh_safe_config_set",
	}
	got := map[string]bool{}
	for _, c := range safeToolProvider(ipc.Endpoint{}) {
		got[c.Name()] = true
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing %s", name)
		}
	}
}
