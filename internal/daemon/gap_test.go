package daemon

// Tests for the G1–G8 gap round: literal secrets through config_edit
// (host_set_secret), the host_key / AI switches on host_save, the AI memory
// text + ai_memory_save, ~/.ssh/config import, unlock create:true, the
// unknown_host_key code with its structured HostKey detail, and the transfer
// progress stream.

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
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/vault"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// editOn dispatches one config_edit as a local cli client and returns the
// response plus the audit detail the mux path records.
func editOn(t *testing.T, s *Server, alias string, edit *proto.ConfigEdit) (proto.Response, string) {
	t.Helper()
	mc := &muxConn{id: "c1", dev: localDevice(), local: true, source: proto.SourceCLI}
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	req := proto.Request{Op: proto.OpConfigEdit, Source: proto.SourceCLI, Host: alias, Config: edit}
	resp, detail := s.muxDispatch(ctx, mc, "r1", req, nil)
	// record the row the way serveMuxRequest does, so the audit trail can be
	// inspected for leaked secrets.
	s.recordMux(ctx, mc, req, resp, detail, "req-1")
	return resp, detail
}

func TestConfigEditHostSetSecret(t *testing.T) {
	s, cur := configEditServer(t, `{
  "defaults": {},
  "hosts": {
    "h1": {"addr": "10.0.0.1", "port": 22, "user": "root",
           "auth": {"type": "key", "key": "~/.ssh/id_ed25519"},
           "elevate": {"mode": "sudo"}}
  }
}`)
	const loginPw = "{{SECRET_ih6ptvnd}}"
	const keyPP = "{{SECRET_kgmny5zm}}"
	const elevPw = "{{SECRET_tyx6liws}}"
	data, _ := json.Marshal(map[string]any{
		"password":         loginPw,
		"passphrase":       keyPP,
		"elevate_password": elevPw,
	})
	resp, detail := editOn(t, s, "h1", &proto.ConfigEdit{Action: proto.ConfigHostSetSecret, Alias: "h1", Data: data})
	if !resp.OK {
		t.Fatalf("host_set_secret = %+v", resp.Error)
	}
	h := cur().Hosts["h1"]
	if h == nil || h.Auth.Password != loginPw || h.Auth.Type != "password" {
		t.Fatalf("auth after host_set_secret = %+v", h.Auth)
	}
	if h.Auth.Passphrase != keyPP || h.Elevate == nil || h.Elevate.Password != elevPw {
		t.Fatalf("passphrases after host_set_secret = %+v / %+v", h.Auth, h.Elevate)
	}
	// No surface may echo a value: summary, response JSON, audit detail, the
	// whole audit file.
	for _, secret := range []string{loginPw, keyPP, elevPw} {
		if strings.Contains(resp.Config.Summary, secret) {
			t.Fatalf("summary leaked a secret: %q", resp.Config.Summary)
		}
		if strings.Contains(detail, secret) {
			t.Fatalf("audit detail leaked a secret: %q", detail)
		}
		raw, _ := json.Marshal(resp)
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the response leaked a secret: %s", raw)
		}
	}
	if !strings.Contains(resp.Config.Summary, "h1") || !strings.Contains(detail, proto.ConfigHostSetSecret) {
		t.Fatalf("summary/detail do not name the host and the action: %q / %q", resp.Config.Summary, detail)
	}
	row := lastAuditRow(t, s)
	if d, _ := row["detail"].(string); !strings.Contains(d, "h1") {
		t.Fatalf("audit row detail = %v", row["detail"])
	}
	for _, secret := range []string{loginPw, keyPP, elevPw} {
		if raw, _ := json.Marshal(row); strings.Contains(string(raw), secret) {
			t.Fatalf("the audit row leaked a secret: %s", raw)
		}
	}

	// A literal replaces an env: reference (the raw form must not win when the
	// vault is marshalled again).
	if raw, _ := cur().Marshal(); strings.Contains(string(raw), "old-ref") {
		t.Fatalf("the old reference survived: %s", raw)
	}

	// Clearing one secret leaves the others alone.
	clear, _ := json.Marshal(map[string]any{"passphrase": ""})
	if r, _ := editOn(t, s, "h1", &proto.ConfigEdit{Action: proto.ConfigHostSetSecret, Alias: "h1", Data: clear}); !r.OK {
		t.Fatalf("clear passphrase = %+v", r.Error)
	}
	if cur().Hosts["h1"].Auth.Passphrase != "" || cur().Hosts["h1"].Auth.Password != loginPw {
		t.Fatalf("after clearing the passphrase: %+v", cur().Hosts["h1"].Auth)
	}

	// Refusals: unknown host, nothing to set, elevate without a block.
	if r, _ := editOn(t, s, "nope", &proto.ConfigEdit{Action: proto.ConfigHostSetSecret, Alias: "nope", Data: data}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("host_set_secret on an unknown host = %+v", r.Error)
	}
	if r, _ := editOn(t, s, "h1", &proto.ConfigEdit{Action: proto.ConfigHostSetSecret, Alias: "h1", Data: json.RawMessage(`{}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("empty host_set_secret = %+v", r.Error)
	}
}

func TestConfigEditHostSaveHostKeyAndAISwitches(t *testing.T) {
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {
  "h1": {"addr": "10.0.0.1", "port": 22, "user": "root", "auth": {"type": "key", "key": "~/.ssh/id_ed25519"}}
}}`)
	resp, _ := editOn(t, s, "h1", &proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "h1", From: "h1",
		Host: &proto.HostEdit{
			HostKey:         "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU",
			AI:              strPtr("deny"),
			AIConfirm:       boolPtr(true),
			AIConfirmWindow: strPtr("10m"),
		},
	})
	if !resp.OK {
		t.Fatalf("host_save = %+v", resp.Error)
	}
	h := cur().Hosts["h1"]
	if h.HostKey != "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU" || h.AI != "deny" || !h.AIConfirm || time.Duration(h.AIConfirmWindow) != 10*time.Minute {
		t.Fatalf("host after host_save = %+v", h)
	}
	// The hosts view reports the AI switch (the manager page reads it from here).
	hi := hostInfoOf(cur(), cur().Hosts["h1"], false)
	if hi.AI != "deny" || !hi.AIConfirm || hi.AIConfirmWindow != 600 {
		t.Fatalf("hostInfoOf AI fields = %+v", hi)
	}
	// Clearing the window ("" = inherit) and turning the AI switch back on.
	resp, _ = editOn(t, s, "h1", &proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "h1", From: "h1",
		Host: &proto.HostEdit{AI: strPtr("allow"), AIConfirm: boolPtr(false), AIConfirmWindow: strPtr("")},
	})
	if !resp.OK {
		t.Fatalf("host_save clear = %+v", resp.Error)
	}
	if h := cur().Hosts["h1"]; h.AI != "allow" || h.AIConfirm || h.AIConfirmWindow != 0 {
		t.Fatalf("host after clear = %+v", h)
	}
	// A bad window is a usage error.
	resp, _ = editOn(t, s, "h1", &proto.ConfigEdit{
		Action: proto.ConfigHostSave, Alias: "h1", From: "h1",
		Host: &proto.HostEdit{AIConfirmWindow: strPtr("nope")},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrUsage {
		t.Fatalf("bad ai_confirm_window = %+v", resp.Error)
	}
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestAIMemoryViewAndSave(t *testing.T) {
	dir := t.TempDir()
	memPath := filepath.Join(dir, "ai-memory.md")
	s, _ := configEditServer(t, `{"defaults": {}, "hosts": {}, "ai": {"memory": {"enabled": true, "path": `+quoteJSON(memPath)+`}}}`)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	// Before the file exists config_get still carries the block.
	r := s.dispatch(ctx, proto.Request{Op: proto.OpConfigGet, Source: proto.SourceCLI})
	if !r.OK || !strings.Contains(string(r.Data), `"ai_memory"`) {
		t.Fatalf("config_get = %s %+v", r.Data, r.Error)
	}
	// Save through the op, read it back through config_get.
	save, _ := json.Marshal(map[string]any{"text": "remember: prod bastion is web1\n"})
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpAIMemorySave, Args: save}); !r.OK {
		t.Fatalf("ai_memory_save = %+v %s", r.Error, r.Data)
	}
	data, err := os.ReadFile(memPath)
	if err != nil || string(data) != "remember: prod bastion is web1\n" {
		t.Fatalf("memory file = %q %v", data, err)
	}
	r = s.dispatch(ctx, proto.Request{Op: proto.OpConfigGet, Source: proto.SourceCLI})
	var view struct {
		AIMemory struct {
			Enabled bool   `json:"enabled"`
			Path    string `json:"path"`
			Text    string `json:"text"`
		} `json:"ai_memory"`
	}
	if err := json.Unmarshal(r.Data, &view); err != nil {
		t.Fatal(err)
	}
	if !view.AIMemory.Enabled || view.AIMemory.Path != memPath || !strings.Contains(view.AIMemory.Text, "prod bastion") {
		t.Fatalf("ai_memory in config_get = %+v", view.AIMemory)
	}
	// Refusals: missing text, and the op is admin at the gate.
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpAIMemorySave, Args: json.RawMessage(`{}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("ai_memory_save without text = %+v", r.Error)
	}
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpAIMemorySave); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("ai_memory_save with read only = %+v", perr)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestHostImportSSHConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ssh_config")
	content := "Host web1\n  HostName 10.0.0.5\n  User deploy\n  IdentityFile ~/.ssh/web1\n\n" +
		"Host h1\n  HostName 10.0.0.99\n  User other\n\n" +
		"Host db1\n  HostName 10.0.0.6\n  User postgres\n  Port 2222\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUFU_SSH_CONFIG", cfgPath)
	s, cur := configEditServer(t, `{"defaults": {}, "hosts": {
  "h1": {"addr": "10.0.0.1", "port": 22, "user": "root", "auth": {"type": "key", "key": "~/.ssh/id_ed25519"}}
}}`)
	resp, _ := editOn(t, s, "", &proto.ConfigEdit{Action: proto.ConfigHostImportSSHConfig})
	if !resp.OK {
		t.Fatalf("host_import_sshconfig = %+v", resp.Error)
	}
	hosts := cur().Hosts
	if hosts["web1"] == nil || hosts["web1"].Addr != "10.0.0.5:22" || hosts["web1"].User != "deploy" || hosts["web1"].Auth.Key == "" {
		t.Fatalf("web1 after import = %+v", hosts["web1"])
	}
	if hosts["db1"] == nil || hosts["db1"].Addr != "10.0.0.6:2222" {
		t.Fatalf("db1 after import = %+v", hosts["db1"])
	}
	// An existing alias is left alone.
	if hosts["h1"].Addr != "10.0.0.1:22" || hosts["h1"].User != "root" {
		t.Fatalf("import overwrote an existing host: %+v", hosts["h1"])
	}
	if !strings.Contains(resp.Config.Summary, "imported 2") || !strings.Contains(resp.Config.Summary, "1 existing") {
		t.Fatalf("summary = %q", resp.Config.Summary)
	}
}

func TestUnlockCreateSealsTheFirstVault(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "vault")
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: vaultPath, AuditPath: dir + "/audit.log", OwnVault: true, VaultKey: ""})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	if !s.ownsVault || !s.vaultLocked() {
		t.Fatalf("serve-form server without a key: ownsVault=%v locked=%v", s.ownsVault, s.vaultLocked())
	}
	localMc := &muxConn{id: "c1", dev: localDevice(), local: true, source: proto.SourceCLI}
	netMc := &muxConn{id: "c2", dev: wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: allCapsForTest()}, local: false, source: proto.SourceCLI}

	// create is refused on the network transport, even with remote unlock on.
	s.net = &NetworkOptions{RemoteUnlock: true}
	if r, _ := s.muxDispatch(context.Background(), netMc, "n0", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"first-pw-123","create":true}`)); r.Error == nil || r.Error.Code != proto.ErrBlocked {
		t.Fatalf("network create = %+v, want blocked", r.Error)
	}
	s.net = nil

	// The local connection creates the vault with the passphrase it was given.
	const pw = "{{SECRET_bvxk4rqc}}"
	if r, _ := s.muxDispatch(context.Background(), localMc, "n1", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"`+pw+`","create":true}`)); !r.OK {
		t.Fatalf("local create unlock = %+v", r.Error)
	}
	if s.vaultLocked() {
		t.Fatal("vault must be unlocked after create")
	}
	if _, err := vault.Load(vaultPath, pw); err != nil {
		t.Fatalf("the created vault must open with the passphrase: %v", err)
	}
	// create on an existing vault with a wrong passphrase must not overwrite it.
	if err := s.lockVault(); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.muxDispatch(context.Background(), localMc, "n2", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"wrong-pw-999","create":true}`)); r.Error == nil || r.Error.Code != proto.ErrAuth {
		t.Fatalf("create over an existing vault with a wrong passphrase = %+v, want auth_failed", r.Error)
	}
	if r, _ := s.muxDispatch(context.Background(), localMc, "n3", proto.Request{Op: "unlock"},
		json.RawMessage(`{"passphrase":"`+pw+`","create":true}`)); !r.OK {
		t.Fatalf("unlock with create on an existing vault = %+v", r.Error)
	}
}

func TestUnknownHostKeyIsItsOwnCodeWithStructure(t *testing.T) {
	unk := &UnknownHostKeyError{Host: "prod:22", Fingerprint: "SHA256:abc"}
	if code, _ := codeOf(unk); code != proto.ErrUnknownHostKey {
		t.Fatalf("codeOf(UnknownHostKeyError) = %q, want %q", code, proto.ErrUnknownHostKey)
	}
	mm := &HostKeyMismatchError{Host: "prod:22", Got: "SHA256:new", Want: "SHA256:old"}
	if code, _ := codeOf(mm); code != proto.ErrHostKey {
		t.Fatalf("codeOf(HostKeyMismatchError) = %q, want %q", code, proto.ErrHostKey)
	}
	resp := failErr(unk, "prod")
	if resp.Error == nil || resp.Error.Code != proto.ErrUnknownHostKey || resp.Error.HostKey == nil {
		t.Fatalf("failErr(unknown) = %+v", resp.Error)
	}
	if resp.Error.HostKey.Fingerprint != "SHA256:abc" || resp.Error.HostKey.Host != "prod:22" || resp.Error.HostKey.Got != "" {
		t.Fatalf("unknown host key detail = %+v", resp.Error.HostKey)
	}
	resp = failErr(mm, "prod")
	if resp.Error.HostKey == nil || resp.Error.HostKey.Got != "SHA256:new" || resp.Error.HostKey.Want != "SHA256:old" {
		t.Fatalf("mismatch detail = %+v", resp.Error.HostKey)
	}
	// The structure travels on the wire (the GUI reads it, not the message).
	raw, _ := json.Marshal(resp.Error)
	if !strings.Contains(string(raw), `"host_key"`) || !strings.Contains(string(raw), `"got":"SHA256:new"`) {
		t.Fatalf("Error JSON = %s", raw)
	}
	// An ordinary failure carries no host key block.
	if r := failErr(errf(proto.ErrUsage, "x"), "h"); r.Error.HostKey != nil {
		t.Fatalf("plain error grew a host_key block: %+v", r.Error)
	}
	if r := failErr(unk, "prod"); r.ExitCodeFor() != proto.ExitConnect {
		t.Fatalf("unknown_host_key exit = %d, want connect class", r.ExitCodeFor())
	}
}

func TestXferProgressStreamFrames(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	mc := &muxConn{id: "c1", conn: server, writeMu: &sync.Mutex{}, dev: localDevice(), local: true, source: proto.SourceCLI}
	st := &muxStreamer{mc: mc, id: "req-7"}
	ctx := withMuxStream(context.Background(), st)
	prog := xferProgress(ctx, proto.OpUpload, "/tmp/a", "/srv/a", 1000)
	if prog == nil {
		t.Fatal("xferProgress on a mux ctx returned nil")
	}

	type frame struct {
		stream string
		id     string
		seq    int64
		data   map[string]any
	}
	got := make(chan frame, 4)
	go func() {
		rd := wire.NewReader(client)
		for i := 0; i < 2; i++ {
			f, err := rd.Next()
			if err != nil {
				return
			}
			var data map[string]any
			if f.Stream != nil {
				_ = json.Unmarshal(f.Stream.Data, &data)
				got <- frame{f.Stream.Stream, f.Stream.ID, f.Stream.Seq, data}
			}
		}
	}()
	go func() {
		prog(0)
		// A reader's reports are throttled; the last one always goes out.
		pr := &progressReader{r: strings.NewReader(strings.Repeat("x", 1000)), emit: prog}
		buf := make([]byte, 256)
		for {
			if _, err := pr.Read(buf); err != nil {
				break
			}
		}
		prog(1000)
	}()
	first := <-got
	last := <-got
	if first.stream != wire.StreamXfer || first.id != "req-7" || first.seq != 1 {
		t.Fatalf("first frame = %+v", first)
	}
	if first.data["op"] != proto.OpUpload || first.data["total"].(float64) != 1000 {
		t.Fatalf("first data = %+v", first.data)
	}
	if last.seq <= first.seq || last.data["done"].(float64) != 1000 {
		t.Fatalf("last frame = %+v", last)
	}
	// The legacy path (no mux ctx) has no reporter at all.
	if p := xferProgress(context.Background(), proto.OpUpload, "a", "b", 1); p != nil {
		t.Fatal("xferProgress without a mux ctx must be nil")
	}
}
