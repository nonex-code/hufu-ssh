package daemon

// Tests for the operations the one-protocol round added to the daemon: the
// sanitized config read, the config_edit settings actions, the temporary-host
// family, vault_passwd, host_test, the ops workbench status, the AI-session
// save/read, the command policy ops, the device ledger ops and the shared-op
// bridge (script_* / settings_* / completer_* / ai_session_*), plus the three
// rules of the round — local unlock, source ownership (gui vs cli) and the
// vault_lock replacement for the removed `lock` op.

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/vault"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// isolateAppHome points every per-user path (appdir, gui.json) at a throw-away
// directory so a test never touches the real ~/.hufu-ssh.
func isolateAppHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HUFU_VAULT", filepath.Join(dir, ".hufu-ssh", "vault"))
	return dir
}

func TestConfigGetRedactsSecrets(t *testing.T) {
	t.Setenv("HUFU_TEST_PW", "env-secret-value")
	doc := `{
  "defaults": {"bookmarks": ["h1"], "groups": ["g1"], "audit_log": "audit.log",
               "policy": {"enabled": [], "block": [{"cmd": "nc"}]}},
  "hosts": {
    "h1": {"addr": "10.0.0.1", "port": 22, "user": "root",
           "auth": {"type": "password", "password": "literal-pw-1234"}},
    "h2": {"addr": "10.0.0.2", "port": 22, "user": "root",
           "auth": {"type": "password", "password": "env:HUFU_TEST_PW"}}
  },
  "ai": {"enabled": true, "endpoint": "http://x", "api_key": "sk-literal-key"},
  "notify": {"webhook": {"url": "https://hooks.example/abc?token=literal", "enabled": true}},
  "mcp": {"servers": [{"name": "s1", "enabled": true, "transport": "http",
                       "url": "https://mcp.example", "headers": {"Authorization": "Bearer literal-token"}}]}
}`
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(doc), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	resp := s.dispatch(ctx, proto.Request{Op: proto.OpConfigGet, Source: proto.SourceCLI})
	if !resp.OK {
		t.Fatalf("config_get = %+v", resp.Error)
	}
	if resp.Rev == nil || *resp.Rev != cfg.ConfigRev {
		t.Fatalf("config_get rev = %v, want %d", resp.Rev, cfg.ConfigRev)
	}
	text := string(resp.Data)
	for _, leaked := range []string{"literal-pw-1234", "sk-literal-key", "token=literal", "Bearer literal-token"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("config_get leaked the literal secret %q: %s", leaked, text)
		}
	}
	// References survive as written, with no "_set" marker.
	for _, want := range []string{"env:HUFU_TEST_PW", `"bookmarks"`, `"policy"`, `"audit_log"`, `"monitor"`, `"notify"`, `"mcp"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("config_get is missing %q: %s", want, text)
		}
	}
	var view map[string]any
	if err := json.Unmarshal(resp.Data, &view); err != nil {
		t.Fatal(err)
	}
	hosts := view["hosts"].(map[string]any)
	h1 := hosts["h1"].(map[string]any)["auth"].(map[string]any)
	if h1["password"] != "" || h1["password_set"] != true {
		t.Fatalf("h1 auth after redaction = %v, want \"\" with _set", h1)
	}
	h2 := hosts["h2"].(map[string]any)["auth"].(map[string]any)
	if h2["password"] != "env:HUFU_TEST_PW" {
		t.Fatalf("h2 auth reference was lost: %v", h2)
	}
	ai := view["ai"].(map[string]any)
	if ai["api_key"] != "" || ai["api_key_set"] != true {
		t.Fatalf("ai.api_key after redaction = %v", ai)
	}
	hook := view["notify"].(map[string]any)["webhook"].(map[string]any)
	if hook["url"] != "" || hook["url_set"] != true {
		t.Fatalf("notify.webhook.url after redaction = %v", hook)
	}
}

func TestConfigEditSettingsActions(t *testing.T) {
	t.Setenv("HUFU_TEST_KEY", "sk-from-env")
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {}}`)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	edit := func(action string, data string) proto.Response {
		var raw json.RawMessage
		if data != "" {
			raw = json.RawMessage(data)
		}
		return s.dispatch(ctx, proto.Request{
			Op: proto.OpConfigEdit, Source: proto.SourceCLI,
			Config: &proto.ConfigEdit{Action: action, Data: raw},
		})
	}

	if resp := edit(proto.ConfigAISave, `{"enabled": true, "api_key": "env:HUFU_TEST_KEY", "active_model": "m1"}`); !resp.OK {
		t.Fatalf("ai_save = %+v", resp.Error)
	}
	if ai := cur().AI; ai == nil || !ai.Enabled || ai.ActiveModel != "m1" || ai.APIKey != "sk-from-env" {
		t.Fatalf("ai block after ai_save = %+v", cur().AI)
	}
	if resp := edit(proto.ConfigPolicySave, `{"enabled": [], "block": [{"cmd": "nc"}]}`); !resp.OK {
		t.Fatalf("policy_save = %+v", resp.Error)
	}
	if p := cur().Defaults.Policy; p == nil || p.Enabled == nil || len(p.Block) != 1 || p.Block[0].Cmd != "nc" {
		t.Fatalf("policy after policy_save = %+v", cur().Defaults.Policy)
	}
	if resp := edit(proto.ConfigPolicyDelete, ""); !resp.OK {
		t.Fatalf("policy_delete = %+v", resp.Error)
	}
	if p := cur().Defaults.Policy; p != nil {
		t.Fatalf("policy after policy_delete = %+v", p)
	}
	if resp := edit(proto.ConfigNotifySave, `{"webhook": {"url": "https://hooks.example/x", "enabled": true}}`); !resp.OK {
		t.Fatalf("notify_save = %+v", resp.Error)
	}
	if n := cur().Notify; n == nil || n.Webhook == nil || !n.Webhook.Enabled {
		t.Fatalf("notify after notify_save = %+v", cur().Notify)
	}
	if resp := edit(proto.ConfigMonitorSave, `{"save": true, "mode": "always"}`); !resp.OK {
		t.Fatalf("monitor_save = %+v", resp.Error)
	}
	if m := cur().Defaults.Health.Monitor; m == nil || !m.Save || m.Mode != "always" {
		t.Fatalf("monitor after monitor_save = %+v", cur().Defaults.Health.Monitor)
	}
	if resp := edit(proto.ConfigDefaultsSave, `{"bookmarks": ["h1"], "groups": ["g1"]}`); !resp.OK {
		t.Fatalf("defaults_save = %+v", resp.Error)
	}
	if d := cur().Defaults; len(d.Bookmarks) != 1 || d.Bookmarks[0] != "h1" || len(d.Groups) != 1 {
		t.Fatalf("defaults after defaults_save = %+v", d)
	}
	if resp := edit(proto.ConfigMCPSave, `{"servers": [{"name": "s1", "enabled": true, "transport": "stdio", "command": "echo"}]}`); !resp.OK {
		t.Fatalf("mcp_save = %+v", resp.Error)
	}
	if m := cur().MCP; len(m.Servers) != 1 || m.Servers[0].Name != "s1" {
		t.Fatalf("mcp after mcp_save = %+v", m)
	}
	// An unknown action is still a usage error naming the full list, and the
	// list names the new actions.
	if resp := edit("nope", `{}`); resp.Error == nil || resp.Error.Code != proto.ErrUsage ||
		!strings.Contains(resp.Error.Message, proto.ConfigPolicySave) {
		t.Fatalf("unknown action = %+v", resp.Error)
	}
	// if_rev is honoured on the settings actions too.
	stale := int64(9999)
	resp := s.dispatch(ctx, proto.Request{
		Op: proto.OpConfigEdit, Source: proto.SourceCLI,
		Config: &proto.ConfigEdit{Action: proto.ConfigNotifySave, Data: json.RawMessage(`{}`), IfRev: &stale},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrConfigStale {
		t.Fatalf("stale settings edit = %+v, want config_stale", resp.Error)
	}
}

func TestTempHostOpsRoundTripAndCaps(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")

	// A machine device may never call the temporary-host ops (session,
	// human-only): a model that could register a temporary host could reach a
	// host the catalogue hides from it.
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	for _, op := range []string{proto.OpTempHostSave, proto.OpTempHostGet, proto.OpTempHostTrust,
		proto.OpTempHostSetPassword, proto.OpTempHostForget, proto.OpHostTest, proto.OpVaultPasswd} {
		if perr := s.muxGate(machine, op); perr == nil || perr.Code != proto.ErrBlocked {
			t.Errorf("%s: machine device = %+v, want blocked", op, perr)
		}
	}

	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	args := func(v map[string]any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	secret := "temp-host-secret-9"
	resp := s.dispatch(ctx, proto.Request{Op: proto.OpTempHostSave, Args: args(map[string]any{
		"alias": "quick",
		"host": map[string]any{
			"addr": "10.0.0.9", "port": 22, "user": "root",
			"auth": map[string]any{"type": "password", "password": secret},
		},
	})})
	if !resp.OK {
		t.Fatalf("temp_host_save = %+v", resp.Error)
	}
	if strings.Contains(string(resp.Data), secret) {
		t.Fatalf("temp_host_save echoed the literal passphrase: %s", resp.Data)
	}
	var saved struct {
		Alias string         `json:"alias"`
		Host  map[string]any `json:"host"`
	}
	if err := json.Unmarshal(resp.Data, &saved); err != nil || saved.Alias != "quick" {
		t.Fatalf("temp_host_save data = %s", resp.Data)
	}
	auth := saved.Host["auth"].(map[string]any)
	if auth["password"] != "" || auth["password_set"] != true {
		t.Fatalf("temp_host_save host auth = %v, want redacted", auth)
	}
	if h := s.tempHost("quick"); h == nil || h.Auth.Password != secret {
		t.Fatal("the daemon must keep the temporary host's passphrase in memory")
	}

	// get
	resp = s.dispatch(ctx, proto.Request{Op: proto.OpTempHostGet, Args: args(map[string]any{"alias": "quick"})})
	if !resp.OK || !strings.Contains(string(resp.Data), `"exists":true`) {
		t.Fatalf("temp_host_get = %s %+v", resp.Data, resp.Error)
	}
	if strings.Contains(string(resp.Data), secret) {
		t.Fatalf("temp_host_get leaked the passphrase: %s", resp.Data)
	}
	// trust pins the fingerprint and answers the updated spec
	resp = s.dispatch(ctx, proto.Request{Op: proto.OpTempHostTrust, Args: args(map[string]any{
		"alias": "quick", "fingerprint": "SHA256:abc",
	})})
	if !resp.OK || !strings.Contains(string(resp.Data), "SHA256:abc") {
		t.Fatalf("temp_host_trust = %s %+v", resp.Data, resp.Error)
	}
	// set passphrase replaces what the host authenticates with
	newSecret := "another-temp-secret-1"
	resp = s.dispatch(ctx, proto.Request{Op: proto.OpTempHostSetPassword, Args: args(map[string]any{
		"alias": "quick", "password": newSecret,
	})})
	if !resp.OK {
		t.Fatalf("temp_host_set_password = %+v", resp.Error)
	}
	if strings.Contains(string(resp.Data), newSecret) {
		t.Fatalf("temp_host_set_password leaked the passphrase: %s", resp.Data)
	}
	if h := s.tempHost("quick"); h == nil || h.Auth.Password != newSecret {
		t.Fatal("temp_host_set_password did not replace the password")
	}
	// trust of an unknown alias is an unknown-host refusal
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpTempHostTrust, Args: args(map[string]any{
		"alias": "nope", "fingerprint": "SHA256:abc",
	})}); r.Error == nil || r.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("trust of an unknown temp host = %+v", r.Error)
	}
	// forget, then get says it does not exist — and forgetting again is fine
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpTempHostForget, Args: args(map[string]any{"alias": "quick"})}); !r.OK {
		t.Fatalf("temp_host_forget = %+v", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpTempHostForget, Args: args(map[string]any{"alias": "quick"})}); !r.OK {
		t.Fatalf("second temp_host_forget = %+v", r.Error)
	}
	resp = s.dispatch(ctx, proto.Request{Op: proto.OpTempHostGet, Args: args(map[string]any{"alias": "quick"})})
	if !resp.OK || !strings.Contains(string(resp.Data), `"exists":false`) {
		t.Fatalf("temp_host_get after forget = %s %+v", resp.Data, resp.Error)
	}
}

func allCapsForTest() []string {
	out := make([]string, 0, len(serverauth.AllCaps))
	for _, c := range serverauth.AllCaps {
		out = append(out, string(c))
	}
	return out
}

func TestVaultPasswdChangesTheMasterPassphrase(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	args := func(oldPw, newPw string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"old": oldPw, "new": newPw})
		return b
	}

	// machine device refused at the gate (admin, human-only)
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpVaultPasswd); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("vault_passwd for a machine device = %+v, want blocked", perr)
	}

	if r := s.dispatch(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: args("wrong-old", "new-master-pw")}); r.Error == nil || r.Error.Code != proto.ErrAuth {
		t.Fatalf("wrong old passphrase = %+v, want auth_failed", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: args("correct-horse", "correct-horse")}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("unchanged passphrase = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: args("correct-horse", "short")}); r.Error == nil {
		t.Fatalf("too-short passphrase must be refused: %+v", r)
	}
	const next = "new-master-pw-2027"
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: args("correct-horse", next)}); !r.OK {
		t.Fatalf("vault_passwd = %+v", r.Error)
	}
	if _, err := vault.Load(s.vaultPath, next); err != nil {
		t.Fatalf("the vault must open with the new passphrase: %v", err)
	}
	if _, err := vault.Load(s.vaultPath, "correct-horse"); err == nil {
		t.Fatal("the vault must no longer open with the old passphrase")
	}
	// Neither passphrase may appear in the audit trail.
	data, err := os.ReadFile(s.audit.path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, leaked := range []string{"correct-horse", next} {
		if strings.Contains(string(data), leaked) {
			t.Fatalf("the audit trail contains a master passphrase: %s", data)
		}
	}
	// A daemon that does not hold the vault (the agent's form) refuses.
	noVault, _ := configEditServer(t, `{"hosts": {}}`)
	if r := noVault.dispatch(ctx, proto.Request{Op: proto.OpVaultPasswd, Args: args("correct-horse", next)}); r.Error == nil || r.Error.Code != proto.ErrUnsupported {
		t.Fatalf("vault_passwd without an owned vault = %+v, want unsupported", r.Error)
	}
}

func TestHostTestValidatesTheDraftHost(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	if r := s.dispatch(ctx, proto.Request{Op: proto.OpHostTest}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("host_test without a host = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpHostTest, Args: json.RawMessage(`{"host":{"port":22}}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("host_test without an address = %+v, want usage", r.Error)
	}
	// A draft that names a closed port fails to connect with connect_failed.
	args, _ := json.Marshal(map[string]any{"host": map[string]any{
		"addr": "127.0.0.1", "port": 1, "user": "nobody",
		"auth": map[string]any{"type": "password", "password": "pw"},
	}})
	r := s.dispatch(ctx, proto.Request{Op: proto.OpHostTest, Args: args})
	if r.OK || r.Error == nil {
		t.Fatalf("host_test of a closed port = %+v", r)
	}
	if r.Error.Code != proto.ErrConnect && r.Error.Code != proto.ErrTimeout && r.Error.Code != proto.ErrHostKey {
		t.Fatalf("host_test failure code = %q, want connect/timeout/host_key", r.Error.Code)
	}
}

func TestOpsStatusRoundTrip(t *testing.T) {
	home := isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	resp := s.dispatch(ctx, proto.Request{Op: proto.OpOpsStatusGet})
	if !resp.OK || !strings.Contains(string(resp.Data), `"version":3`) {
		t.Fatalf("ops_status_get (empty) = %s %+v", resp.Data, resp.Error)
	}
	doc := `{"version":3,"hosts":{"h1":{"counts":{"fail":0,"warn":1}}},"scenes":{"h1":{"ssh-baseline":{"verdict":"warn"}}}}`
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpOpsStatusSave, Args: json.RawMessage(doc)}); !r.OK {
		t.Fatalf("ops_status_save = %+v", r.Error)
	}
	path := filepath.Join(home, ".hufu-ssh", "ops-status.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("ops-status.json was not written: %v", err)
	}
	resp = s.dispatch(ctx, proto.Request{Op: proto.OpOpsStatusGet})
	if !resp.OK || !strings.Contains(string(resp.Data), `"warn":1`) {
		t.Fatalf("ops_status_get after save = %s %+v", resp.Data, resp.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpOpsStatusSave, Args: json.RawMessage(`[1,2]`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("ops_status_save of a non-object = %+v, want usage", r.Error)
	}
	// Save is admin: a read-only device is refused at the gate.
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpOpsStatusSave); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("ops_status_save with read only = %+v, want blocked", perr)
	}
	if perr := s.muxGate(reader, proto.OpOpsStatusGet); perr != nil {
		t.Fatalf("ops_status_get with read = %+v", perr)
	}
}

func TestAISessionSaveReadListDelete(t *testing.T) {
	isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	doc := `{"id":"s1","title":"first chat","updated":"2027-01-03T10:00:00Z","messages":[{"role":"user","text":"hi"}],"transcript":[]}`
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpAISessionSave, Args: json.RawMessage(doc)}); !r.OK {
		t.Fatalf("ai_session_save = %+v", r.Error)
	}
	r := s.dispatch(ctx, proto.Request{Op: proto.OpAISessionRead, Args: json.RawMessage(`{"id":"s1"}`)})
	if !r.OK || !strings.Contains(string(r.Data), "first chat") {
		t.Fatalf("ai_session_read = %s %+v", r.Data, r.Error)
	}
	// the shared op lists it (index.json written by the save)
	list := s.dispatch(ctx, proto.Request{Op: "ai_session_list"})
	if !list.OK || !strings.Contains(string(list.Data), `"s1"`) {
		t.Fatalf("ai_session_list = %s %+v", list.Data, list.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpAISessionRead, Args: json.RawMessage(`{"id":"../x"}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("ai_session_read path traversal = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpAISessionRead, Args: json.RawMessage(`{"id":"nope"}`)}); r.Error == nil || r.Error.Code != proto.ErrConfig {
		t.Fatalf("ai_session_read of a missing session = %+v, want config", r.Error)
	}
	// delete through the shared op (human source, confirm=true)
	del, _ := json.Marshal(map[string]any{"ids": []string{"s1"}, "confirm": true, "dry_run": false})
	if r := s.dispatch(ctx, proto.Request{Op: "ai_session_delete", Args: del}); !r.OK {
		t.Fatalf("ai_session_delete = %+v %s", r.Error, r.Data)
	}
	list = s.dispatch(ctx, proto.Request{Op: "ai_session_list"})
	if strings.Contains(string(list.Data), `"s1"`) {
		t.Fatalf("ai_session_list still lists the deleted session: %s", list.Data)
	}
}

func TestSharedOpsOnTheDaemon(t *testing.T) {
	isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceGUI)

	// script_list is a read served by the shared package.
	r := s.dispatch(ctx, proto.Request{Op: "script_list"})
	if !r.OK || !strings.Contains(string(r.Data), `"scripts"`) {
		t.Fatalf("script_list = %s %+v", r.Data, r.Error)
	}
	// settings_get reads gui.json (absent → defaults).
	r = s.dispatch(ctx, proto.Request{Op: "settings_get"})
	if !r.OK {
		t.Fatalf("settings_get = %+v %s", r.Error, r.Data)
	}
	// settings_set: a human front end (source gui) is not held by the AI
	// participation gate, so confirm=true/dry_run=false writes gui.json.
	args, _ := json.Marshal(map[string]any{"language": "zh", "confirm": true, "dry_run": false})
	r = s.dispatch(ctx, proto.Request{Op: "settings_set", Args: args})
	if !r.OK || !strings.Contains(string(r.Data), `"dry_run":false`) {
		t.Fatalf("settings_set = %s %+v", r.Data, r.Error)
	}
	// The same call from an AI source follows the participation gate (ask ->
	// the real write is refused).
	aiCtx := withRequestSource(context.Background(), proto.SourceAI)
	if r := s.dispatch(aiCtx, proto.Request{Op: "settings_set", Args: args, Source: proto.SourceAI}); r.OK || r.Error == nil || r.Error.Code != proto.ErrBlocked {
		t.Fatalf("settings_set from ai under ask = %+v, want blocked", r)
	}
	// completer: add, list, delete.
	add, _ := json.Marshal(map[string]any{"key": "ll", "value": "ls -l", "confirm": true, "dry_run": false})
	if r := s.dispatch(ctx, proto.Request{Op: "completer_abbr_add", Args: add}); !r.OK {
		t.Fatalf("completer_abbr_add = %+v %s", r.Error, r.Data)
	}
	prefs, _ := json.Marshal(map[string]any{"paused": true, "confirm": true, "dry_run": false})
	if r := s.dispatch(ctx, proto.Request{Op: "completer_prefs", Args: prefs}); !r.OK || !strings.Contains(string(r.Data), `"paused":true`) {
		t.Fatalf("completer_prefs = %s %+v", r.Data, r.Error)
	}
	del, _ := json.Marshal(map[string]any{"key": "ll", "confirm": true, "dry_run": false})
	if r := s.dispatch(ctx, proto.Request{Op: "completer_abbr_delete", Args: del}); !r.OK {
		t.Fatalf("completer_abbr_delete = %+v %s", r.Error, r.Data)
	}
	// An AI request may not call the admin shared ops on the legacy path either.
	if r := s.dispatch(aiCtx, proto.Request{Op: "completer_abbr_add", Args: add, Source: proto.SourceAI}); r.Error == nil || r.Error.Code != proto.ErrBlocked {
		t.Fatalf("completer_abbr_add from ai = %+v, want blocked", r.Error)
	}
}

func TestPolicyOps(t *testing.T) {
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {}}`)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	r := s.dispatch(ctx, proto.Request{Op: proto.OpPolicyList})
	if !r.OK || !strings.Contains(string(r.Data), `"builtin"`) || !strings.Contains(string(r.Data), `"rm-rf-root"`) {
		t.Fatalf("policy_list = %s %+v", r.Data, r.Error)
	}
	save, _ := json.Marshal(map[string]any{"policy": map[string]any{
		"enabled": []string{}, "block": []map[string]any{{"cmd": "nc"}},
	}})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpPolicySave, Args: save}); !r.OK {
		t.Fatalf("policy_save = %+v", r.Error)
	}
	if p := cur().Defaults.Policy; p == nil || p.Enabled == nil || len(p.Block) != 1 {
		t.Fatalf("policy after policy_save = %+v", cur().Defaults.Policy)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpPolicyDelete}); !r.OK {
		t.Fatalf("policy_delete = %+v", r.Error)
	}
	if p := cur().Defaults.Policy; p != nil {
		t.Fatalf("policy after policy_delete = %+v", p)
	}
	// an empty policy_save is a usage error
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpPolicySave}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("policy_save without policy = %+v", r.Error)
	}
}

func TestDeviceOps(t *testing.T) {
	dir := t.TempDir()
	srv, err := servconf.NewServer("test")
	if err != nil {
		t.Fatal(err)
	}
	srv.Devices = append(srv.Devices, servconf.Device{
		ID: "dev-1", Name: "laptop", Kind: "desktop", Caps: []string{"read", "exec"},
		Created: time.Now().UTC(),
	})
	if err := servconf.SaveServer(dir, srv); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceList})
	if !r.OK || !strings.Contains(string(r.Data), "dev-1") {
		t.Fatalf("device_list = %s %+v", r.Data, r.Error)
	}
	if strings.Contains(string(r.Data), "pubkey") {
		t.Fatalf("device_list must not carry public keys: %s", r.Data)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceRevoke, Args: json.RawMessage(`{"id":"nope"}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("device_revoke of an unknown id = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceRevoke, Args: json.RawMessage(`{"id":"dev-1"}`)}); !r.OK {
		t.Fatalf("device_revoke = %+v", r.Error)
	}
	load, err := servconf.LoadServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(load.Server.Devices) != 1 || !load.Server.Devices[0].Revoked {
		t.Fatalf("server.json after revoke = %+v", load.Server.Devices)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpDeviceRevoke, Args: json.RawMessage(`{"id":"dev-1"}`)}); !r.OK || !strings.Contains(string(r.Data), `"already":true`) {
		t.Fatalf("second device_revoke = %s %+v", r.Data, r.Error)
	}
	// admin, human-only at the gate
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceAI, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpDeviceList); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("device_list for a machine device = %+v, want blocked", perr)
	}
}

// Rule (a): a local IPC connection may unlock regardless of the remote-unlock
// switch; a network device still needs allow_remote_unlock. Rule (c): after
// vault_lock only server_info / unlock / vault_lock are served, and the
// removed `lock` op names vault_lock as its replacement.
func TestLocalUnlockAndVaultLockRules(t *testing.T) {
	s := newTestServer(t, nil, "") // OwnVault, no key: starts locked
	if !s.vaultLocked() {
		t.Fatal("a serve-form server without a key starts locked")
	}
	localMc := &muxConn{id: "c1", dev: localDevice(), local: true, source: proto.SourceCLI}

	// Ordinary ops while locked are refused with ErrLocked.
	if resp, _ := s.muxDispatch(context.Background(), localMc, "r0", proto.Request{Op: proto.OpHosts}, nil); resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("hosts while locked = %+v, want ErrLocked", resp)
	}
	// server_info answers (unlocked:false) while locked.
	if resp, _ := s.muxDispatch(context.Background(), localMc, "r1", proto.Request{Op: "server_info"}, nil); !resp.OK {
		t.Fatalf("server_info while locked = %+v", resp.Error)
	}
	// A network device (no RemoteUnlock switch) is refused: the switch still
	// guards the TLS listener.
	netMc := &muxConn{id: "c2", dev: wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: allCapsForTest()}, local: false, source: proto.SourceCLI}
	if resp, _ := s.muxDispatch(context.Background(), netMc, "r2", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"correct-horse"}`)); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("network unlock without the switch = %+v, want blocked", resp)
	}
	// The local connection unlocks without any switch.
	resp, _ := s.muxDispatch(context.Background(), localMc, "r3", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"correct-horse"}`))
	if !resp.OK {
		t.Fatalf("local unlock = %+v", resp.Error)
	}
	if s.vaultLocked() {
		t.Fatal("vault must be unlocked after a local unlock")
	}
	// The removed `lock` op is refused naming vault_lock.
	if perr := s.muxGate(localMc.dev, "lock"); perr == nil || perr.Code != proto.ErrUnsupported || !strings.Contains(perr.Message, "vault_lock") {
		t.Fatalf("lock op = %+v, want unsupported naming vault_lock", perr)
	}
	// vault_lock drops the key, the listener stays up, and only the three ops
	// answer: server_info (unlocked:false), unlock and vault_lock itself.
	if r, _ := s.muxDispatch(context.Background(), localMc, "r4", proto.Request{Op: "vault_lock"}, nil); !r.OK {
		t.Fatalf("vault_lock = %+v", r.Error)
	}
	if !s.vaultLocked() {
		t.Fatal("vault must be locked after vault_lock")
	}
	if info := s.serverInfo(localMc.dev); info.Unlocked {
		t.Fatal("server_info must report unlocked:false while locked")
	}
	for _, op := range []string{proto.OpHosts, proto.OpConfigGet, proto.OpDeviceList, "fs_list"} {
		if r, _ := s.muxDispatch(context.Background(), localMc, "r5", proto.Request{Op: op}, nil); r.Error == nil || r.Error.Code != proto.ErrLocked {
			t.Fatalf("%s while locked = %+v, want ErrLocked", op, r)
		}
	}
	if r, _ := s.muxDispatch(context.Background(), localMc, "r6", proto.Request{Op: "vault_lock"}, nil); !r.OK {
		t.Fatalf("vault_lock while already locked = %+v", r.Error)
	}
	if r, _ := s.muxDispatch(context.Background(), localMc, "r7", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"correct-horse"}`)); !r.OK {
		t.Fatalf("second local unlock = %+v", r.Error)
	}
}

// Rule (b): the source of a local mux connection comes from the hello's client
// name — gui for the desktop window, cli for everything else — and never from
// a request field; a network device's kind still decides, whatever its hello
// claims.
func TestLocalSourceFromHelloAndAudit(t *testing.T) {
	// muxHello runs one hello + server_info request through serveMux with the
	// given device identity and transport flag, and returns the audit row the
	// request wrote.
	muxHello := func(t *testing.T, s *Server, local bool, clientName string, dev wire.DeviceIdentity) map[string]any {
		t.Helper()
		hello := &wire.Hello{Op: wire.OpHello, Proto: wire.Proto}
		if clientName != "" {
			hello.Client = wire.ClientInfo{Name: clientName}
		}
		first := &wire.Frame{Kind: wire.KindHello, Hello: hello}
		client, server := net.Pipe()
		defer client.Close()
		go s.serveMux(server, server, first, dev, &sync.Mutex{}, local)
		go func() {
			_, _ = client.Write([]byte(`{"id":"c1","op":"server_info"}` + "\n"))
		}()
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
		rd := wire.NewReader(client)
		for i := 0; i < 2; i++ {
			if _, err := rd.Next(); err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
		}
		_ = client.Close()
		waitFor(t, "the audit row", func() bool { return len(readAuditRows(t, s)) > 0 })
		return lastAuditRow(t, s)
	}

	t.Run("gui declared in hello is audited as gui", func(t *testing.T) {
		s := newTestServer(t, nil, "correct-horse")
		row := muxHello(t, s, true, opcap.LocalClientGUI, localDevice())
		if row["op"] != "server_info" || row["source"] != proto.SourceGUI {
			t.Fatalf("audit row = %v, want source gui", row)
		}
	})
	t.Run("hufu-gui prefix is gui too", func(t *testing.T) {
		s := newTestServer(t, nil, "correct-horse")
		row := muxHello(t, s, true, "hufu-gui/0.4.0", localDevice())
		if row["source"] != proto.SourceGUI {
			t.Fatalf("audit row = %v, want source gui", row)
		}
	})
	t.Run("no declaration stays cli", func(t *testing.T) {
		s := newTestServer(t, nil, "correct-horse")
		row := muxHello(t, s, true, "", localDevice())
		if row["source"] != proto.SourceCLI {
			t.Fatalf("audit row = %v, want source cli", row)
		}
	})
	t.Run("a local client cannot claim a model source", func(t *testing.T) {
		s := newTestServer(t, nil, "correct-horse")
		row := muxHello(t, s, true, "ai", localDevice())
		if row["source"] != proto.SourceCLI {
			t.Fatalf("audit row = %v, a hello naming ai must stay cli", row)
		}
	})
	t.Run("a network device ignores the hello name", func(t *testing.T) {
		s := newTestServer(t, nil, "correct-horse")
		dev := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceMCP, Caps: []string{"read"}}
		row := muxHello(t, s, false, "gui", dev)
		if row["source"] != proto.SourceMCP {
			t.Fatalf("audit row = %v, want source mcp: a TLS device's kind decides", row)
		}
	})
}

func TestFSUploadDownloadDirAndWriteString(t *testing.T) {
	s, root := fsTestServer(t)
	mc := fsConn("conn-1")

	// write_string: the editor's save
	edPath := filepath.Join(root, "notes.txt")
	w, detail := fsOp(t, s, mc, "write_string", map[string]any{
		"session": "s-fs", "path": edPath, "content": "hello editor",
	})
	if !w.OK {
		t.Fatalf("write_string = %+v", w)
	}
	if data, err := os.ReadFile(edPath); err != nil || string(data) != "hello editor" {
		t.Fatalf("write_string did not write the content: %q %v", data, err)
	}
	if !strings.Contains(detail, "write_string") || !strings.Contains(detail, edPath) || !strings.Contains(detail, "dev-conn-1") {
		t.Fatalf("write_string detail = %q", detail)
	}
	if r, _ := fsOp(t, s, mc, "write_string", map[string]any{"session": "s-fs"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("write_string without path = %+v, want usage", r)
	}

	// upload_dir: a local tree into a remote directory (the local remote here)
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("aaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("bb"), 0o644); err != nil {
		t.Fatal(err)
	}
	upRoot := filepath.Join(root, "uploaded")
	up, _ := fsOp(t, s, mc, "upload_dir", map[string]any{"session": "s-fs", "local": src, "path": upRoot})
	if !up.OK {
		t.Fatalf("upload_dir = %+v", up.Error)
	}
	for _, rel := range []string{"a.txt", "sub/b.txt"} {
		if _, err := os.Stat(filepath.Join(upRoot, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("upload_dir did not copy %s: %v", rel, err)
		}
	}

	// download_dir: the remote tree back into a local directory
	dst := filepath.Join(t.TempDir(), "out")
	down, _ := fsOp(t, s, mc, "download_dir", map[string]any{"session": "s-fs", "path": upRoot, "local": dst})
	if !down.OK {
		t.Fatalf("download_dir = %+v", down.Error)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "sub", "b.txt")); err != nil || string(data) != "bb" {
		t.Fatalf("download_dir did not copy sub/b.txt: %q %v", data, err)
	}

	// The three ops are human-only (session capability) at the gate.
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	for _, op := range []string{"upload_dir", "download_dir", "write_string"} {
		if perr := s.muxGate(machine, op); perr == nil || perr.Code != proto.ErrBlocked {
			t.Errorf("%s for a machine device = %+v, want blocked", op, perr)
		}
	}
}
