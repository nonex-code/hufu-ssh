package daemon

// Tests for the settings-block save actions: a sent list must REPLACE the old
// list — no element at the same index may inherit a field the payload omitted
// (the bug policy_save had when it unmarshalled the patch straight onto the
// live struct) — while an omitted key keeps its current value; and for the
// host_save additions (elevate block, passphrase reference).

import (
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestPolicySaveDoesNotLeakOldRuleFields(t *testing.T) {
	s, cur := configEditServer(t, `{
  "defaults": {"policy": {"enabled": [], "block": [{"cmd": "rm", "arg": "-rf", "path": "=/"}],
                          "review": [{"cmd": "systemctl", "arg": "reboot"}]}},
  "hosts": {}
}`)
	resp, _ := editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigPolicySave,
		Data:   []byte(`{"enabled": [], "block": [{"cmd": "nc"}], "review": [{"cmd": "chmod"}]}`),
	})
	if !resp.OK {
		t.Fatalf("policy_save = %+v", resp.Error)
	}
	p := cur().Defaults.Policy
	if p == nil || p.Enabled == nil || len(p.Block) != 1 || len(p.Review) != 1 {
		t.Fatalf("policy after save = %+v", p)
	}
	if p.Block[0] != (config.PolicyRule{Cmd: "nc"}) {
		t.Fatalf("block[0] inherited fields from the rule it replaced: %+v", p.Block[0])
	}
	if p.Review[0] != (config.PolicyRule{Cmd: "chmod"}) {
		t.Fatalf("review[0] inherited fields: %+v", p.Review[0])
	}
	// A second save that only changes the rule's argument must clear what the
	// previous rule carried too.
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigPolicySave,
		Data:   []byte(`{"enabled": [], "block": [{"cmd": "nc", "arg": "-l"}], "review": []}`),
	})
	if !resp.OK {
		t.Fatalf("second policy_save = %+v", resp.Error)
	}
	p = cur().Defaults.Policy
	if len(p.Block) != 1 || p.Block[0] != (config.PolicyRule{Cmd: "nc", Arg: "-l"}) || len(p.Review) != 0 {
		t.Fatalf("policy after second save = %+v", p)
	}
	// An omitted key keeps its value: the rules stay, only enabled changes.
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigPolicySave,
		Data:   []byte(`{"enabled": ["mkfs"]}`),
	})
	if !resp.OK {
		t.Fatalf("third policy_save = %+v", resp.Error)
	}
	p = cur().Defaults.Policy
	if len(p.Enabled) != 1 || p.Enabled[0] != "mkfs" || len(p.Block) != 1 || p.Block[0].Arg != "-l" {
		t.Fatalf("partial policy_save must keep the rules: %+v", p)
	}
}

func TestMCPSaveIsAWholeBlockReplace(t *testing.T) {
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {}}`)
	resp, _ := editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigMCPSave,
		Data: []byte(`{"servers": [{"name": "s1", "enabled": true, "transport": "http",
		          "url": "https://mcp.example", "headers": {"Authorization": "Bearer x"}},
		         {"name": "alpha", "enabled": true, "transport": "stdio", "command": "a"}],
		         "permissions": {"ssh_exec": "allow", "ssh_safe_rm": "deny"}, "max_bytes": 4096, "max_concurrent": 2}`),
	})
	if !resp.OK {
		t.Fatalf("mcp_save 1 = %+v", resp.Error)
	}
	if m := cur().MCP; len(m.Servers) != 2 || m.Servers[0].URL != "https://mcp.example" || len(m.Permissions) != 2 {
		t.Fatalf("mcp after save 1 = %+v", m)
	}
	// A new server at the same index must not inherit url/headers/command from
	// the old one, and a permission the payload leaves out must be gone.
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigMCPSave,
		Data:   []byte(`{"servers": [{"name": "s2", "enabled": true, "transport": "stdio", "command": "echo"}], "permissions": {"ssh_exec": "deny"}}`),
	})
	if !resp.OK {
		t.Fatalf("mcp_save 2 = %+v", resp.Error)
	}
	m := cur().MCP
	if len(m.Servers) != 1 || m.Servers[0].Name != "s2" || m.Servers[0].Command != "echo" {
		t.Fatalf("mcp after save 2 = %+v", m.Servers)
	}
	if m.Servers[0].URL != "" || len(m.Servers[0].Headers) != 0 {
		t.Fatalf("server[0] inherited the old server's fields: %+v", m.Servers[0])
	}
	if len(m.Permissions) != 1 || m.Permissions["ssh_exec"] != "deny" {
		t.Fatalf("permissions must be replaced, not merged: %v", m.Permissions)
	}
	if m.MaxBytes == 0 {
		t.Fatalf("the parser's default limits must apply: %+v", m)
	}
	// "{}" clears the block: deleting the last server works without sending an
	// explicit empty servers list.
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{Action: proto.ConfigMCPSave, Data: []byte(`{}`)})
	if !resp.OK {
		t.Fatalf("mcp_save {} = %+v", resp.Error)
	}
	if m := cur().MCP; len(m.Servers) != 0 || len(m.Permissions) != 0 {
		t.Fatalf("mcp after {} = %+v", m)
	}
	// An explicit empty list works as well.
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigMCPSave,
		Data:   []byte(`{"servers": [{"name": "s3", "enabled": true, "transport": "stdio", "command": "x"}]}`),
	})
	if !resp.OK {
		t.Fatalf("mcp_save 3 = %+v", resp.Error)
	}
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{Action: proto.ConfigMCPSave, Data: []byte(`{"servers": []}`)})
	if !resp.OK {
		t.Fatalf("mcp_save [] = %+v", resp.Error)
	}
	if m := cur().MCP; len(m.Servers) != 0 {
		t.Fatalf("mcp after servers:[] = %+v", m)
	}
}

// A `mcp_save` snapshot round trip must not wipe the secrets `config_get`
// redacted: a header/env value sent as "" keeps the live value for the same
// server and key, a missing key is deleted, a non-empty value replaces, and a
// cleared block has nothing to carry over.
func TestMCPSaveKeepsMaskedSecrets(t *testing.T) {
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {}}`)
	save := func(data string) {
		t.Helper()
		resp, _ := editOn(t, s, "", &proto.ConfigEdit{Action: proto.ConfigMCPSave, Data: []byte(data)})
		if !resp.OK {
			t.Fatalf("mcp_save = %+v", resp.Error)
		}
	}

	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": "Bearer literal-token-xyz", "X-Plain": "v"}},
	  {"name": "stdio1", "enabled": true, "transport": "stdio", "command": "srv",
	   "env": ["TOKEN=env-secret-value", "MODE=prod"]}]}`)

	// ① echoing the snapshot back: the masked values arrive as "".
	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": "", "X-Plain": "v"}},
	  {"name": "stdio1", "enabled": true, "transport": "stdio", "command": "srv",
	   "env": ["TOKEN=", "MODE=prod"]}]}`)
	m := cur().MCP
	if got := m.Servers[0].Headers["Authorization"]; got != "Bearer literal-token-xyz" {
		t.Fatalf("the masked header secret was wiped: %q", got)
	}
	if got := m.Servers[0].Headers["X-Plain"]; got != "v" {
		t.Fatalf("a non-secret header changed: %q", got)
	}
	if env := strings.Join(m.Servers[1].Env, ","); !strings.Contains(env, "TOKEN=env-secret-value") || !strings.Contains(env, "MODE=prod") {
		t.Fatalf("the masked env secret was wiped: %v", m.Servers[1].Env)
	}

	// ② deleting the row (the key is absent from the payload) really deletes it.
	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"X-Plain": "v"}},
	  {"name": "stdio1", "enabled": true, "transport": "stdio", "command": "srv",
	   "env": ["MODE=prod"]}]}`)
	m = cur().MCP
	if _, ok := m.Servers[0].Headers["Authorization"]; ok {
		t.Fatalf("a deleted header row came back: %v", m.Servers[0].Headers)
	}
	if env := strings.Join(m.Servers[1].Env, ","); strings.Contains(env, "TOKEN") {
		t.Fatalf("a deleted env row came back: %v", m.Servers[1].Env)
	}

	// ③ a non-empty value replaces the old secret.
	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": "Bearer new-token"}},
	  {"name": "stdio1", "enabled": true, "transport": "stdio", "command": "srv",
	   "env": ["TOKEN=new-env-value"]}]}`)
	m = cur().MCP
	if got := m.Servers[0].Headers["Authorization"]; got != "Bearer new-token" {
		t.Fatalf("a new header value did not replace the old one: %q", got)
	}
	if env := strings.Join(m.Servers[1].Env, ","); env != "TOKEN=new-env-value" {
		t.Fatalf("a new env value did not replace the old one: %v", m.Servers[1].Env)
	}

	// A server with another name never inherits the old one's secrets.
	save(`{"servers": [
	  {"name": "http2", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": ""}}]}`)
	if got := cur().MCP.Servers[0].Headers["Authorization"]; got != "" {
		t.Fatalf("a renamed server inherited a secret: %q", got)
	}

	// ④ "{}" clears the block — and nothing is carried over into a later
	// server of the old name.
	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": "Bearer will-be-cleared"}}]}`)
	save(`{}`)
	if m := cur().MCP; len(m.Servers) != 0 {
		t.Fatalf("mcp after {} = %+v", m)
	}
	save(`{"servers": [
	  {"name": "http1", "enabled": true, "transport": "http", "url": "https://mcp.example",
	   "headers": {"Authorization": ""}}]}`)
	if got := cur().MCP.Servers[0].Headers["Authorization"]; got != "" {
		t.Fatalf("a cleared block resurrected a secret: %q", got)
	}
}

func TestDefaultsSaveMergesNestedObjects(t *testing.T) {
	s, cur := configEditServer(t, `{
  "defaults": {"bookmarks": ["a"], "reconnect": {"enabled": true, "attempts": 3},
               "health": {"interval": "15s", "monitor": {"save": true}},
               "policy": {"enabled": [], "block": [{"cmd": "nc"}]}},
  "hosts": {}
}`)
	resp, _ := editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigDefaultsSave,
		Data:   []byte(`{"bookmarks": ["b"], "reconnect": {"attempts": 5}}`),
	})
	if !resp.OK {
		t.Fatalf("defaults_save = %+v", resp.Error)
	}
	d := cur().Defaults
	if len(d.Bookmarks) != 1 || d.Bookmarks[0] != "b" {
		t.Fatalf("bookmarks = %v", d.Bookmarks)
	}
	if d.Reconnect.Attempts != 5 || !d.Reconnect.IsEnabled() {
		t.Fatalf("reconnect must merge, not reset: %+v", d.Reconnect)
	}
	if d.Health.Monitor == nil || !d.Health.Monitor.Save || time.Duration(d.Health.Interval) != 15*time.Second {
		t.Fatalf("untouched health block = %+v", d.Health)
	}
	if d.Policy == nil || len(d.Policy.Block) != 1 || d.Policy.Block[0].Cmd != "nc" {
		t.Fatalf("untouched policy = %+v", d.Policy)
	}
}

func TestNotifyAndMonitorSaveMerge(t *testing.T) {
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {}}`)
	resp, _ := editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigNotifySave,
		Data:   []byte(`{"webhook": {"url": "https://hooks.example/x", "enabled": true}}`),
	})
	if !resp.OK {
		t.Fatalf("notify_save 1 = %+v", resp.Error)
	}
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigNotifySave,
		Data:   []byte(`{"webhook": {"min_severity": "critical"}}`),
	})
	if !resp.OK {
		t.Fatalf("notify_save 2 = %+v", resp.Error)
	}
	n := cur().Notify
	if n == nil || n.Webhook == nil || !n.Webhook.Enabled || n.Webhook.URL != "https://hooks.example/x" || n.Webhook.MinSeverity != "critical" {
		t.Fatalf("notify after merge = %+v", n)
	}

	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigMonitorSave,
		Data:   []byte(`{"save": true, "mode": "always"}`),
	})
	if !resp.OK {
		t.Fatalf("monitor_save 1 = %+v", resp.Error)
	}
	resp, _ = editOn(t, s, "", &proto.ConfigEdit{
		Action: proto.ConfigMonitorSave,
		Data:   []byte(`{"interval": "30s"}`),
	})
	if !resp.OK {
		t.Fatalf("monitor_save 2 = %+v", resp.Error)
	}
	m := cur().Defaults.Health.Monitor
	if m == nil || !m.Save || m.Mode != "always" || time.Duration(m.Interval) != 30*time.Second {
		t.Fatalf("monitor after merge = %+v", m)
	}
}

func TestHostSaveElevateAndPassphraseRef(t *testing.T) {
	t.Setenv("HUFU_TEST_PP", "pp-secret-value")
	t.Setenv("HUFU_TEST_SUDO", "sudo-secret-value")
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {
  "h1": {"addr": "10.0.0.1", "port": 22, "user": "root", "auth": {"type": "key", "key": "~/.ssh/id_ed25519"}}
}}`)
	resp, _ := editOn(t, s, "h1", &proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "h1", From: "h1",
		Host: &proto.HostEdit{
			PassphraseRef: "env:HUFU_TEST_PP",
			Elevate: &proto.ElevateEdit{
				Mode: "sudo", User: "root", PasswordRef: "env:HUFU_TEST_SUDO", PTY: "auto",
			},
		},
	})
	if !resp.OK {
		t.Fatalf("host_save elevate = %+v", resp.Error)
	}
	h := cur().Hosts["h1"]
	if h.Auth.Passphrase != "pp-secret-value" || h.Auth.PassphraseRef() != "env:HUFU_TEST_PP" {
		t.Fatalf("passphrase ref = %+v (ref %q)", h.Auth, h.Auth.PassphraseRef())
	}
	if h.Elevate == nil || h.Elevate.Mode != "sudo" || h.Elevate.User != "root" || h.Elevate.Password != "sudo-secret-value" {
		t.Fatalf("elevate = %+v", h.Elevate)
	}
	// The vault keeps the references, never the resolved secrets.
	raw, _ := cur().Marshal()
	if strings.Contains(string(raw), "sudo-secret-value") || strings.Contains(string(raw), "pp-secret-value") {
		t.Fatalf("the vault baked a resolved secret: %s", raw)
	}
	if !strings.Contains(string(raw), "env:HUFU_TEST_SUDO") || !strings.Contains(string(raw), "env:HUFU_TEST_PP") {
		t.Fatalf("the references were lost: %s", raw)
	}
	// mode none clears the block.
	resp, _ = editOn(t, s, "h1", &proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "h1", From: "h1",
		Host: &proto.HostEdit{Elevate: &proto.ElevateEdit{Mode: "none"}},
	})
	if !resp.OK {
		t.Fatalf("host_save clear elevate = %+v", resp.Error)
	}
	if h := cur().Hosts["h1"]; h.Elevate != nil {
		t.Fatalf("elevate after none = %+v", h.Elevate)
	}
	// A literal in a *_ref field is refused (literals go through host_set_secret).
	for _, ed := range []*proto.HostEdit{
		{PassphraseRef: "literal-passphrase"},
		{Elevate: &proto.ElevateEdit{Mode: "sudo", PasswordRef: "literal-sudo"}},
	} {
		resp, _ = editOn(t, s, "h1", &proto.ConfigEdit{
			Action: proto.ConfigHostSave, Alias: "h1", From: "h1", Host: ed,
		})
		if resp.Error == nil || resp.Error.Code != proto.ErrUsage {
			t.Fatalf("literal in a ref field = %+v, want usage", resp.Error)
		}
	}
}
