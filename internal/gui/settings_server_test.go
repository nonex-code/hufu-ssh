package gui

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// The tests of the editable 本服务端 half of the settings page. The window is a
// mux client of a server, so a test drives the very path production takes:
// either a real in-process agent (for the end-to-end behaviour: what the vault
// holds afterwards, secrets kept, a refusal shown in its card) or a minimal
// fake mux server that records every config edit, so the exact action and
// payload the window sent can be checked.

// fakeSettingsServer is a minimal mux server: hello, config_get, hosts,
// subscribe, approval_list and the config edit op. Every config edit it is
// asked to apply is recorded (edit, untouched) and answered OK with a bumped
// rev; fail makes it refuse instead.
type fakeSettingsServer struct {
	ep   ipc.Endpoint
	caps []string

	mu    sync.Mutex
	doc   map[string]any
	rev   int64
	edits []proto.ConfigEdit
	fail  bool
}

func startFakeSettingsServer(t *testing.T, doc map[string]any, caps []string) *fakeSettingsServer {
	t.Helper()
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen on the test endpoint: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeSettingsServer{ep: ep, caps: caps, doc: doc, rev: 1}
	go f.serve(ln)
	return f
}

func (f *fakeSettingsServer) serve(ln net.Listener) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	rd := wire.NewReader(conn)
	var mu sync.Mutex
	write := func(fr *wire.Frame) {
		mu.Lock()
		defer mu.Unlock()
		_ = wire.Encode(conn, fr)
	}
	for {
		fr, err := rd.Next()
		if err != nil {
			return
		}
		switch fr.Kind {
		case wire.KindHello:
			write(&wire.Frame{Kind: wire.KindHelloAck, HelloAck: &wire.HelloAck{
				Op: wire.OpHello, OK: true,
				ServerInfo: &wire.ServerInfo{
					Proto: wire.Proto, MinProto: wire.MinProto, Unlocked: true,
					Server: wire.ServerIdentity{Version: "test"},
					Device: wire.DeviceIdentity{ID: "local", Kind: wire.DeviceLocal, Caps: f.caps},
				},
			}})
		case wire.KindRequest:
			req := fr.Request
			resp := f.answer(req)
			write(&wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{ID: req.ID, Done: true, Resp: resp}})
		}
	}
}

func (f *fakeSettingsServer) answer(req *wire.Request) proto.Response {
	switch req.Op {
	case proto.OpConfigGet:
		f.mu.Lock()
		defer f.mu.Unlock()
		data, err := json.Marshal(f.doc)
		if err != nil {
			return proto.Response{Error: &proto.Error{Code: proto.ErrInternal, Message: err.Error()}}
		}
		rev := f.rev
		return proto.Response{OK: true, Rev: &rev, Data: data}
	case proto.OpConfigEdit:
		f.mu.Lock()
		defer f.mu.Unlock()
		if req.Config != nil {
			f.edits = append(f.edits, *req.Config)
		}
		if f.fail {
			return proto.Response{Error: &proto.Error{Code: proto.ErrConfig, Message: "fake refusal"}}
		}
		f.rev++
		rev := f.rev
		action := ""
		if req.Config != nil {
			action = req.Config.Action
		}
		return proto.Response{OK: true, Rev: &rev, Config: &proto.ConfigEditResult{Action: action, Summary: "ok"}}
	}
	return proto.Response{OK: true}
}

func (f *fakeSettingsServer) lastEdit() proto.ConfigEdit {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.edits) == 0 {
		return proto.ConfigEdit{}
	}
	return f.edits[len(f.edits)-1]
}

func (f *fakeSettingsServer) editCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.edits)
}

// attachFakeSettingsServer makes the window a mux client of f.
func attachFakeSettingsServer(t *testing.T, a *App, f *fakeSettingsServer) *serverClient {
	t.Helper()
	a.opts.Endpoint = f.ep
	rc := a.localClient()
	a.servers = []serverEntry{a.localServerEntry()}
	a.curServer = localServerID
	if err := rc.Connect(context.Background(), a); err != nil {
		t.Fatalf("connect the window to the fake server: %v", err)
	}
	t.Cleanup(func() { rc.Close() })
	a.settingsScope = scopeServer
	a.invalidate()
	return rc
}

// settingsServerTestConfig is the vault the settings tests start from: a
// literal AI key, a literal webhook URL and a literal MCP header — the three
// secrets config_get redacts and a save must never wipe.
func settingsServerTestConfig(t *testing.T) *config.Config {
	t.Helper()
	doc := `{
		"hosts": {},
		"defaults": {"health": {"warn": 80, "crit": 90}},
		"ai": {"enabled": true, "endpoint": "https://llm.example/v1", "api_key": "sk-live-secret"},
		"notify": {"webhook": {"enabled": true, "url": "https://hooks.example/x?token=t0p", "min_severity": "warning"}},
		"mcp": {
			"servers": [{"name": "fs", "enabled": true, "transport": "stdio", "command": "npx",
				"args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
				"cwd": "/srv/app",
				"env": ["API_KEY=env-secret", "TOKEN=env:HUFU_TOKEN", "PLAIN=value"],
				"headers": {"Authorization": "Bearer s3cr3t", "X-Ref": "env:HDR_REF"},
				"timeout": "45s"}],
			"permissions": {"fs.read": "allow"}
		}
	}`
	cfg, err := config.Parse([]byte(doc), t.TempDir())
	if err != nil {
		t.Fatalf("parse the test config: %v", err)
	}
	return cfg
}

// settingsConfigGetDoc turns a config into the document config_get answers
// with: the catalogue as JSON, with every literal secret redacted exactly the
// way daemon/configget.go redacts it ("" plus a sibling "<key>_set": true).
func settingsConfigGetDoc(t *testing.T, cfg *config.Config) map[string]any {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if ai, ok := doc["ai"].(map[string]any); ok {
		redactTestString(ai, "api_key")
	}
	if n, ok := doc["notify"].(map[string]any); ok {
		if hook, ok := n["webhook"].(map[string]any); ok {
			redactTestString(hook, "url")
		}
	}
	if mcp, ok := doc["mcp"].(map[string]any); ok {
		if servers, ok := mcp["servers"].([]any); ok {
			for _, s := range servers {
				srv, ok := s.(map[string]any)
				if !ok {
					continue
				}
				if headers, ok := srv["headers"].(map[string]any); ok {
					set := map[string]any{}
					for k, v := range headers {
						if str, _ := v.(string); str != "" && !config.IsSecretRef(str) {
							headers[k] = ""
							set[k] = true
						}
					}
					if len(set) > 0 {
						srv["headers_set"] = set
					}
				}
				if env, ok := srv["env"].([]any); ok {
					anySet := false
					for i, raw := range env {
						str, _ := raw.(string)
						k, v, found := testCutEnvEntry(str)
						if !found || v == "" || config.IsSecretRef(v) {
							continue
						}
						env[i] = k + "="
						anySet = true
					}
					if anySet {
						srv["env_set"] = true
					}
				}
			}
		}
	}
	return doc
}

// testCutEnvEntry splits "KEY=value" the way an MCP env entry is written.
func testCutEnvEntry(s string) (key, value string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func redactTestString(m map[string]any, key string) {
	s, _ := m[key].(string)
	if s == "" || config.IsSecretRef(s) {
		return
	}
	m[key] = ""
	m[key+"_set"] = true
}

// findTextContaining finds the first text node of the last frame that contains
// sub and answers its box, so a test can look at where a line landed.
func findTextContaining(t *testing.T, tt *ui.Tester, sub string) (ui.Rect, string) {
	t.Helper()
	for _, text := range tt.Texts() {
		if strings.Contains(text, sub) {
			if r, ok := tt.Find(text); ok {
				return r, text
			}
		}
	}
	t.Fatalf("no text contains %q: %v", sub, tt.Texts())
	return ui.Rect{}, ""
}

// clickServerRowInput clicks the text box of a labelled row: the row's label
// sits in a 150-wide column on the left and the box starts right after it, at
// the same height (the box also carries the label as its accessible name).
func clickServerRowInput(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r := mustFind(t, tt, label)
	tt.ClickAt(r.X+150+60, r.Y+r.H/2)
}

// editData decodes one recorded edit's Data.
func editData(t *testing.T, e proto.ConfigEdit) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(e.Data, &m); err != nil {
		t.Fatalf("decode the edit payload %s: %v", e.Data, err)
	}
	return m
}

// TestServerSettingsSaveSendsConfigEditWithChangedKeysOnly: clicking a card's
// save button sends OpConfigEdit with that card's action and a payload naming
// ONLY the changed keys; a redacted secret ("" with <key>_set) is never echoed
// back; and a save with nothing changed sends nothing.
func TestServerSettingsSaveSendsConfigEditWithChangedKeysOnly(t *testing.T) {
	cfg := settingsServerTestConfig(t)
	srv := startFakeSettingsServer(t, settingsConfigGetDoc(t, cfg), allCaps)
	a := readyApp()
	attachFakeSettingsServer(t, a, srv)
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()

	// The form is drawn for a connected device with admin: the cards and their
	// own save buttons are there, and the old read-only line is gone.
	for _, want := range []string{"保存 AI 设置", "保存 MCP 设置", "保存通知设置", "保存监控设置", "保存健康采样", "保存默认值"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the editable server settings are missing the %q button: %v", want, tt.Texts())
		}
	}
	if tt.HasText("尚未接入") {
		t.Fatalf("the read-only line is still on the page: %v", tt.Texts())
	}

	// 1. AI: clear the endpoint draft, click the input, type a new value, save.
	a.srvSet.aiEndpoint = ""
	tt.Frame()
	clickServerRowInput(t, tt, "API Endpoint")
	tt.Type("https://llm2.example/v1")
	tt.Frame()
	if a.srvSet.aiEndpoint != "https://llm2.example/v1" {
		t.Fatalf("the AI endpoint box holds %q, want the typed value", a.srvSet.aiEndpoint)
	}
	if err := tt.Click("保存 AI 设置"); err != nil {
		t.Fatalf("click 保存 AI 设置: %v", err)
	}
	tt.Frame()
	if srv.editCount() != 1 {
		t.Fatalf("保存 AI 设置 sent %d config edits, want 1", srv.editCount())
	}
	aiEdit := srv.lastEdit()
	if aiEdit.Action != proto.ConfigAISave {
		t.Fatalf("AI save action = %q, want %q", aiEdit.Action, proto.ConfigAISave)
	}
	if aiEdit.IfRev == nil {
		t.Fatalf("the config edit carries no if_rev: %+v", aiEdit)
	}
	aiData := editData(t, aiEdit)
	if len(aiData) != 1 || aiData["endpoint"] != "https://llm2.example/v1" {
		t.Fatalf("the ai_save payload is %v, want only the changed endpoint", aiData)
	}
	for _, secret := range []string{"api_key", "api_key_set"} {
		if _, ok := aiData[secret]; ok {
			t.Fatalf("the ai_save payload carries %q: %v", secret, aiData)
		}
	}
	if !tt.HasText("已保存 AI 设置") {
		t.Fatalf("the AI card does not say it saved: %v", tt.Texts())
	}

	// 2. Nothing changed: the button sends nothing and the card says so.
	before := srv.editCount()
	if err := tt.Click("保存 AI 设置"); err != nil {
		t.Fatalf("click 保存 AI 设置 with no change: %v", err)
	}
	tt.Frame()
	if srv.editCount() != before {
		t.Fatalf("a save with nothing changed still sent an edit: %+v", srv.lastEdit())
	}
	if !tt.HasText("没有改动") {
		t.Fatalf("the card does not say 没有改动: %v", tt.Texts())
	}

	// 3. Notify: flip the severity only. The redacted webhook URL ("" with
	// url_set) must not travel.
	a.srvSet.notifySev = 1
	tt.Frame()
	if err := tt.Click("保存通知设置"); err != nil {
		t.Fatalf("click 保存通知设置: %v", err)
	}
	tt.Frame()
	notifyEdit := srv.lastEdit()
	if notifyEdit.Action != proto.ConfigNotifySave {
		t.Fatalf("notify save action = %q, want %q", notifyEdit.Action, proto.ConfigNotifySave)
	}
	notifyData := editData(t, notifyEdit)
	hook, _ := notifyData["webhook"].(map[string]any)
	if len(notifyData) != 1 || len(hook) != 1 || hook["min_severity"] != "critical" {
		t.Fatalf("the notify_save payload is %v, want only webhook.min_severity", notifyData)
	}
	if _, ok := hook["url"]; ok {
		t.Fatalf("the notify_save payload echoed the redacted url: %v", hook)
	}

	// 4. MCP: the action replaces the whole block, so the payload is the whole
	// block: the changed permissions plus the servers as config_get sent them,
	// with the redacted header as "" (the sentinel the server keeps the stored
	// value for — proven end to end in the real-server test).
	a.srvSet.mcpPermissions = "fs.read=deny"
	tt.Frame()
	if err := tt.Click("保存 MCP 设置"); err != nil {
		t.Fatalf("click 保存 MCP 设置: %v", err)
	}
	tt.Frame()
	mcpEdit := srv.lastEdit()
	if mcpEdit.Action != proto.ConfigMCPSave {
		t.Fatalf("MCP save action = %q, want %q", mcpEdit.Action, proto.ConfigMCPSave)
	}
	mcpData := editData(t, mcpEdit)
	perms, _ := mcpData["permissions"].(map[string]any)
	if len(perms) != 1 || perms["fs.read"] != "deny" {
		t.Fatalf("the mcp_save permissions are %v, want fs.read=deny", mcpData["permissions"])
	}
	servers, _ := mcpData["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("the mcp_save payload dropped the servers: %v", mcpData)
	}
	fs, _ := servers[0].(map[string]any)
	headers, _ := fs["headers"].(map[string]any)
	if got, _ := headers["Authorization"].(string); got != "" {
		t.Fatalf("the mcp_save payload sent the header as %q, want the redacted \"\" the server keeps", got)
	}

	// 5. Health sampling: only the changed threshold travels, under health.
	a.srvSet.hWarn = "82"
	tt.Frame()
	if err := tt.Click("保存健康采样"); err != nil {
		t.Fatalf("click 保存健康采样: %v", err)
	}
	tt.Frame()
	healthEdit := srv.lastEdit()
	if healthEdit.Action != proto.ConfigDefaultsSave {
		t.Fatalf("health save action = %q, want %q", healthEdit.Action, proto.ConfigDefaultsSave)
	}
	healthData := editData(t, healthEdit)
	health, _ := healthData["health"].(map[string]any)
	if len(healthData) != 1 || len(health) != 1 || health["warn"] != float64(82) {
		t.Fatalf("the health defaults_save payload is %v, want only health.warn", healthData)
	}

	// 6. Monitor: only the changed mode travels.
	a.srvSet.monMode = 1
	tt.Frame()
	if err := tt.Click("保存监控设置"); err != nil {
		t.Fatalf("click 保存监控设置: %v", err)
	}
	tt.Frame()
	monEdit := srv.lastEdit()
	if monEdit.Action != proto.ConfigMonitorSave {
		t.Fatalf("monitor save action = %q, want %q", monEdit.Action, proto.ConfigMonitorSave)
	}
	monData := editData(t, monEdit)
	if len(monData) != 1 || monData["mode"] != config.MonitorModeAlways {
		t.Fatalf("the monitor_save payload is %v, want only mode=always", monData)
	}

	// 7. Defaults: only the changed timeout travels.
	a.srvSet.dTimeout = "90"
	tt.Frame()
	if err := tt.Click("保存默认值"); err != nil {
		t.Fatalf("click 保存默认值: %v", err)
	}
	tt.Frame()
	defEdit := srv.lastEdit()
	if defEdit.Action != proto.ConfigDefaultsSave {
		t.Fatalf("defaults save action = %q, want %q", defEdit.Action, proto.ConfigDefaultsSave)
	}
	defData := editData(t, defEdit)
	if len(defData) != 1 || defData["timeout"] != "1m30s" {
		t.Fatalf("the defaults_save payload is %v, want only timeout=1m30s", defData)
	}
}

// TestServerSettingsWithoutAdminIsReadOnly: without the admin capability, and
// while the server is not connected, the half stays read-only and says why —
// no save button, no form.
func TestServerSettingsWithoutAdminIsReadOnly(t *testing.T) {
	cfg := settingsServerTestConfig(t)
	doc := settingsConfigGetDoc(t, cfg)

	// Connected, but the device carries read and exec only.
	srv := startFakeSettingsServer(t, doc, []string{string(capRead), string(capExec)})
	a := readyApp()
	a.settingsTab = "appearance"
	attachFakeSettingsServer(t, a, srv)
	tt := ui.NewTester(a.settingsView, 1200, 900)
	tt.Frame()
	if !tt.HasText("本设备未授予 admin 权能：服务端设置只读") {
		t.Fatalf("the page does not say admin is missing: %v", tt.Texts())
	}
	for _, gone := range []string{"保存 AI 设置", "保存 MCP 设置"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("a device without admin got the %q button: %v", gone, tt.Texts())
		}
	}

	// No connection at all: a window whose local endpoint is set but never
	// dialed (nothing is listening on the test endpoint).
	b := readyApp()
	b.opts.Endpoint = testEndpoint(t)
	b.servers = []serverEntry{b.localServerEntry()}
	b.curServer = localServerID
	b.settingsScope = scopeServer
	tb := ui.NewTester(b.settingsView, 1200, 900)
	tb.Frame()
	if tb.HasText("保存 AI 设置") {
		t.Fatalf("a window with no connection got the editable form: %v", tb.Texts())
	}
	if !tb.HasText("服务端未连接：服务端设置只读") {
		t.Fatalf("the page does not say the server is disconnected: %v", tb.Texts())
	}
}

// TestServerSettingsRealServerKeepsSecretsAndSaves: against a real in-process
// server, saving each card writes the vault and never wipes a secret the
// redacted snapshot could not show back: the literal AI key, the literal
// webhook URL and the literal MCP header all survive their neighbour's save.
// The page never writes into the snapshot object either.
func TestServerSettingsRealServerKeepsSecretsAndSaves(t *testing.T) {
	a, ag := serverSettingsAgentApp(t, func(cfg *config.Config) error {
		cfg.AI.Endpoint = "https://llm.example/v1"
		cfg.AI.APIKey = "sk-live-secret"
		cfg.Notify = &config.NotifyConfig{Webhook: &config.WebhookConfig{
			Enabled: true, URL: "https://hooks.example/x?token=t0p", MinSeverity: "warning",
		}}
		cfg.MCP.Servers = []config.MCPServer{{
			Name: "fs", Enabled: true, Transport: "stdio", Command: "npx",
			Headers: map[string]string{"Authorization": "Bearer s3cr3t"},
		}}
		cfg.MCP.Permissions = map[string]string{"fs.read": "allow"}
		return nil
	})
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()

	// The snapshot every page draws from is the live object: a draft change
	// must not write into it.
	snapshot := a.config()
	if snapshot == nil || snapshot.AI == nil {
		t.Fatal("the window has no catalogue snapshot")
	}
	origEndpoint := snapshot.AI.Endpoint
	a.srvSet.aiEndpoint = "https://draft.example/v1"
	tt.Frame()
	if snapshot.AI.Endpoint != origEndpoint {
		t.Fatalf("the page wrote into the snapshot: %q", snapshot.AI.Endpoint)
	}

	// AI: a new endpoint is saved; the literal key survives.
	if err := tt.Click("保存 AI 设置"); err != nil {
		t.Fatalf("click 保存 AI 设置: %v", err)
	}
	tt.Frame()
	if got := ag.Config().AI.Endpoint; got != "https://draft.example/v1" {
		t.Fatalf("AI endpoint after save = %q, want the edited one", got)
	}
	if got := ag.Config().AI.APIKey; got != "sk-live-secret" {
		t.Fatalf("the save wiped the stored AI key: %q", got)
	}
	if !tt.HasText("已保存 AI 设置") {
		t.Fatalf("the AI card does not say it saved: %v", tt.Texts())
	}

	// Notify: a new severity is saved; the literal URL survives.
	a.srvSet.notifySev = 1
	tt.Frame()
	if err := tt.Click("保存通知设置"); err != nil {
		t.Fatalf("click 保存通知设置: %v", err)
	}
	tt.Frame()
	if w := ag.Config().Notify; w == nil || w.Webhook == nil {
		t.Fatalf("notify block after save = %+v", w)
	}
	if got := ag.Config().Notify.Webhook.URL; got != "https://hooks.example/x?token=t0p" {
		t.Fatalf("the save wiped the stored webhook URL: %q", got)
	}
	if got := ag.Config().Notify.Webhook.MinSeverity; got != "critical" {
		t.Fatalf("webhook min_severity after save = %q, want critical", got)
	}

	// MCP: the whole block is replaced; the permissions change and the literal
	// header survives (the redacted "" is the carry-over sentinel).
	a.srvSet.mcpPermissions = "fs.read=deny"
	tt.Frame()
	if err := tt.Click("保存 MCP 设置"); err != nil {
		t.Fatalf("click 保存 MCP 设置: %v", err)
	}
	tt.Frame()
	mcp := ag.Config().MCP
	if len(mcp.Servers) != 1 || mcp.Servers[0].Name != "fs" {
		t.Fatalf("MCP servers after save = %+v", mcp.Servers)
	}
	if got := mcp.Servers[0].Headers["Authorization"]; got != "Bearer s3cr3t" {
		t.Fatalf("the MCP save wiped the header secret: %q", got)
	}
	if got := mcp.Permissions["fs.read"]; got != "deny" {
		t.Fatalf("MCP permissions after save = %v, want fs.read=deny", mcp.Permissions)
	}

	// Health sampling, monitor defaults and the top-level defaults.
	a.srvSet.hWarn = "82"
	tt.Frame()
	if err := tt.Click("保存健康采样"); err != nil {
		t.Fatalf("click 保存健康采样: %v", err)
	}
	tt.Frame()
	if got := ag.Config().Defaults.Health.HealthSettings.Warn; got != 82 {
		t.Fatalf("defaults.health.warn after save = %v, want 82", got)
	}

	a.srvSet.monMode = 1
	tt.Frame()
	if err := tt.Click("保存监控设置"); err != nil {
		t.Fatalf("click 保存监控设置: %v", err)
	}
	tt.Frame()
	if mon := ag.Config().Defaults.Health.Monitor; mon == nil || mon.Mode != config.MonitorModeAlways {
		t.Fatalf("defaults.health.monitor after save = %+v, want mode=always", mon)
	}

	a.srvSet.dTimeout = "90"
	tt.Frame()
	if err := tt.Click("保存默认值"); err != nil {
		t.Fatalf("click 保存默认值: %v", err)
	}
	tt.Frame()
	if got := time.Duration(ag.Config().Defaults.Timeout); got != 90*time.Second {
		t.Fatalf("defaults.timeout after save = %s, want 1m30s", got)
	}
	if got := ag.Config().AI.APIKey; got != "sk-live-secret" {
		t.Fatalf("a later save wiped the AI key: %q", got)
	}
}

// serverSettingsAgentApp opens the settings page's server half on a real
// (temp) vault, so what the forms save is what the server really stores.
func serverSettingsAgentApp(t *testing.T, edit func(cfg *config.Config) error) (*App, *agent.Agent) {
	t.Helper()
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if edit != nil {
		if err := ag.UpdateConfig(edit); err != nil {
			t.Fatal(err)
		}
	}
	a := readyApp()
	attachTestServer(t, a, ep)
	a.settingsScope = scopeServer
	return a, ag
}

// TestServerSettingsSaveFailureShowsInItsCard: a save the server refuses
// (enabling the webhook with no URL) leaves the draft alone and writes the
// reason inside that card — not at the top of the page.
func TestServerSettingsSaveFailureShowsInItsCard(t *testing.T) {
	a, ag := serverSettingsAgentApp(t, nil)
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()

	a.srvSet.notifyEnabled = true
	a.srvSet.notifyURL = ""
	tt.Frame()
	if err := tt.Click("保存通知设置"); err != nil {
		t.Fatalf("click 保存通知设置: %v", err)
	}
	tt.Frame()
	if ag.Config().Notify != nil {
		t.Fatalf("a refused save still stored notify: %+v", ag.Config().Notify)
	}
	r, text := findTextContaining(t, tt, "保存失败：")
	if !strings.Contains(text, "notify.webhook.url") {
		t.Fatalf("the failure does not carry the server's reason: %q", text)
	}
	notifyBtn := mustFind(t, tt, "保存通知设置")
	monitorBtn := mustFind(t, tt, "保存监控设置")
	if r.Y <= notifyBtn.Y || r.Y >= monitorBtn.Y {
		t.Errorf("the failure (y=%.0f) is not inside the 通知 card (y=%.0f..%.0f)", r.Y, notifyBtn.Y, monitorBtn.Y)
	}
	// The draft is still there so it can be fixed, not silently dropped.
	if !a.srvSet.notifyEnabled {
		t.Fatalf("the refused save reset the draft: %+v", a.srvSet)
	}
}

// TestServerSettingsLangCoversEveryTrInSource: every Chinese literal the new
// server-settings form translates has an English entry, and the whole editable
// half renders without a Chinese character in English.
func TestServerSettingsLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	src, err := os.ReadFile("settings_server.go")
	if err != nil {
		t.Fatalf("read settings_server.go: %v", err)
	}
	keys := re.FindAllStringSubmatch(string(src), -1)
	if len(keys) < 40 {
		t.Fatalf("only %d tr() literals scanned in settings_server.go; the scan is broken", len(keys))
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("settings_server.go: missing English text for tr(%q)", m[1])
		}
	}
	for _, zh := range []string{
		"这些设置存在服务端。",
		"下面这些设置保存在服务端 vault；保存走服务端的配置编辑（admin 权能，过审批门并记审计）。留空的密钥字段保持原值不动。",
		"本设备未授予 admin 权能：服务端设置只读",
		"服务端未连接：服务端设置只读（连上后、本设备有 admin 权能时可在这里修改）",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("settings_scope.go: missing English text for %q", zh)
		}
	}

	// Render the whole editable half in English: no Chinese may leak. The
	// language is set before the server entry is built, so its name (本机内嵌)
	// is the English one too.
	cfg := settingsServerTestConfig(t)
	srv := startFakeSettingsServer(t, settingsConfigGetDoc(t, cfg), allCaps)
	a := readyApp()
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	attachFakeSettingsServer(t, a, srv)
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("the English server settings leaked Chinese: %q", text)
		}
	}
}

// TestServerSettingsPatchesNameOnlyChangedKeys: the payload builders take the
// seeded drafts (nothing touched) and answer nothing; one changed field travels
// alone, a nested block carries only its changed sub-keys, and the redacted
// secrets never appear unless the human typed a new value.
func TestServerSettingsPatchesNameOnlyChangedKeys(t *testing.T) {
	cfg := settingsServerTestConfig(t)
	st := &serverSettingsUI{}
	fillServerSettings(st, cfg)

	if patch, err := aiSettingsPatch(aiBase(cfg), st); err != nil || len(patch) != 0 {
		t.Fatalf("untouched AI drafts sent %v (err %v), want nothing", patch, err)
	}
	if data, err := mcpSettingsBlock(cfg.MCP, st); err != nil || data != nil {
		t.Fatalf("untouched MCP drafts sent %s (err %v), want nothing", data, err)
	}
	if patch, err := notifySettingsPatch(cfg.Notify, st); err != nil || len(patch) != 0 {
		t.Fatalf("untouched notify drafts sent %v (err %v), want nothing", patch, err)
	}
	if patch, err := monitorSettingsPatch(cfg.Defaults.Health.Monitor, st); err != nil || len(patch) != 0 {
		t.Fatalf("untouched monitor drafts sent %v (err %v), want nothing", patch, err)
	}
	if patch, err := healthSettingsPatch(cfg.Defaults.Health, st); err != nil || len(patch) != 0 {
		t.Fatalf("untouched health drafts sent %v (err %v), want nothing", patch, err)
	}
	if patch, err := defaultsSettingsPatch(cfg.Defaults, st); err != nil || len(patch) != 0 {
		t.Fatalf("untouched defaults drafts sent %v (err %v), want nothing", patch, err)
	}

	// A change inside the policy block travels as that sub-key only, and the
	// stored api_key (redacted to "" in the snapshot) is not in the payload.
	st.aiApproval = indexOf(srvApprovalModes, config.ApprovalAlways)
	st.aiEnabled = false
	patch, err := aiSettingsPatch(aiBase(cfg), st)
	if err != nil {
		t.Fatalf("aiSettingsPatch: %v", err)
	}
	if len(patch) != 2 || patch["enabled"] != false {
		t.Fatalf("the AI patch = %v, want only enabled and policy.approval", patch)
	}
	pol, _ := patch["policy"].(map[string]any)
	if len(pol) != 1 || pol["approval"] != config.ApprovalAlways {
		t.Fatalf("the AI patch policy = %v, want only approval", pol)
	}
	if _, ok := patch["api_key"]; ok {
		t.Fatalf("the AI patch carries api_key: %v", patch)
	}

	// Typing a new key is the one way api_key travels.
	st.aiAPIKey = "env:HUFU_KEY"
	patch, err = aiSettingsPatch(aiBase(cfg), st)
	if err != nil || patch["api_key"] != "env:HUFU_KEY" {
		t.Fatalf("a typed API key did not travel: %v (err %v)", patch, err)
	}

	// One changed health field travels alone, as the duration the config
	// stores ("30s").
	st2 := &serverSettingsUI{}
	fillServerSettings(st2, cfg)
	st2.hInterval = "30"
	hp, err := healthSettingsPatch(cfg.Defaults.Health, st2)
	if err != nil {
		t.Fatalf("healthSettingsPatch: %v", err)
	}
	health, _ := hp["health"].(map[string]any)
	if len(hp) != 1 || len(health) != 1 || health["interval"] != "30s" {
		t.Fatalf("the health patch = %v, want only health.interval=30s", hp)
	}
}

// TestServerSettingsMCPSaveSendsTheWholeBlockFromTheSnapshot: mcp_save replaces
// the whole block, so the payload carries every field of every server exactly
// as config_get sent it (command, args, cwd, env, headers, timeout, enabled,
// transport, url) with the redacted secrets as "" / "KEY=" — never a literal
// secret, and never an omitted field.
func TestServerSettingsMCPSaveSendsTheWholeBlockFromTheSnapshot(t *testing.T) {
	cfg := settingsServerTestConfig(t)
	doc := settingsConfigGetDoc(t, cfg)
	srv := startFakeSettingsServer(t, doc, allCaps)
	a := readyApp()
	attachFakeSettingsServer(t, a, srv)
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()

	a.srvSet.mcpPermissions = "fs.read=deny"
	tt.Frame()
	if err := tt.Click("保存 MCP 设置"); err != nil {
		t.Fatalf("click 保存 MCP 设置: %v", err)
	}
	tt.Frame()
	edit := srv.lastEdit()
	if edit.Action != proto.ConfigMCPSave {
		t.Fatalf("action = %q, want %q", edit.Action, proto.ConfigMCPSave)
	}
	// No literal secret may ride the wire, redacted or not.
	for _, secret := range []string{"env-secret", "Bearer s3cr3t"} {
		if strings.Contains(string(edit.Data), secret) {
			t.Fatalf("the mcp_save payload carries the literal secret %q: %s", secret, edit.Data)
		}
	}
	data := editData(t, edit)
	servers, _ := data["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("the mcp_save payload has %d servers: %v", len(servers), data)
	}
	fs, _ := servers[0].(map[string]any)
	wantStr := map[string]string{
		"name": "fs", "transport": "stdio", "command": "npx", "cwd": "/srv/app", "timeout": "45s",
	}
	for k, want := range wantStr {
		if got, _ := fs[k].(string); got != want {
			t.Errorf("the mcp_save payload lost %s: got %q, want %q", k, got, want)
		}
	}
	if en, _ := fs["enabled"].(bool); !en {
		t.Errorf("the mcp_save payload lost enabled: %v", fs["enabled"])
	}
	args, _ := fs["args"].([]any)
	if len(args) != 3 {
		t.Errorf("the mcp_save payload lost the args: %v", fs["args"])
	}
	env, _ := fs["env"].([]any)
	wantEnv := []string{"API_KEY=", "TOKEN=env:HUFU_TOKEN", "PLAIN="}
	if len(env) != len(wantEnv) {
		t.Fatalf("the mcp_save payload env = %v, want %v", env, wantEnv)
	}
	for i, want := range wantEnv {
		if got, _ := env[i].(string); got != want {
			t.Errorf("env[%d] = %q, want %q", i, got, want)
		}
	}
	headers, _ := fs["headers"].(map[string]any)
	if got, _ := headers["Authorization"].(string); got != "" {
		t.Errorf("the redacted header travelled as %q, want the \"\" sentinel", got)
	}
	if got, _ := headers["X-Ref"].(string); got != "env:HDR_REF" {
		t.Errorf("a reference header was rewritten: %q", got)
	}
	// The config_get markers are not part of the vault shape and do not travel.
	for _, marker := range []string{"headers_set", "env_set"} {
		if _, ok := fs[marker]; ok {
			t.Errorf("the mcp_save payload carries the config_get marker %s: %v", marker, fs)
		}
	}
}

// TestServerSettingsMCPSaveKeepsEveryFieldOfTheBlock: against a real server, a
// permissions change saved through the MCP card leaves every field of every
// server as it was: command, args, cwd, timeout, enabled, transport, url, the
// env entries and the headers — the literal secrets restored by the server,
// the env:/file: references as written.
func TestServerSettingsMCPSaveKeepsEveryFieldOfTheBlock(t *testing.T) {
	a, ag := serverSettingsAgentApp(t, func(cfg *config.Config) error {
		cfg.MCP.Servers = []config.MCPServer{
			{
				Name: "fs", Enabled: true, Transport: "stdio", Command: "npx",
				Args:    []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"},
				Cwd:     "/srv/app",
				Env:     []string{"API_KEY=env-secret", "TOKEN=env:HUFU_TOKEN", "PLAIN=value"},
				Headers: map[string]string{"Authorization": "Bearer s3cr3t", "X-Ref": "env:HDR_REF"},
				Timeout: config.Duration(45 * time.Second),
			},
			{
				Name: "web", Enabled: false, Transport: "http",
				URL:     "https://mcp.example/rpc",
				Headers: map[string]string{"X-Api-Key": "k3y"},
				Timeout: config.Duration(20 * time.Second),
			},
		}
		cfg.MCP.Permissions = map[string]string{"fs.read": "allow"}
		return nil
	})
	tt := ui.NewTester(a.settingsView, 1200, 2600)
	tt.Frame()

	a.srvSet.mcpPermissions = "fs.read=deny"
	tt.Frame()
	if err := tt.Click("保存 MCP 设置"); err != nil {
		t.Fatalf("click 保存 MCP 设置: %v", err)
	}
	tt.Frame()
	mcp := ag.Config().MCP
	if got := mcp.Permissions["fs.read"]; got != "deny" {
		t.Fatalf("permissions after save = %v, want fs.read=deny", mcp.Permissions)
	}
	if len(mcp.Servers) != 2 {
		t.Fatalf("servers after save = %+v", mcp.Servers)
	}
	fs := mcp.Servers[0]
	if fs.Name != "fs" || !fs.Enabled || fs.Transport != "stdio" || fs.Command != "npx" || fs.Cwd != "/srv/app" {
		t.Fatalf("the stdio server lost a field: %+v", fs)
	}
	if got := strings.Join(fs.Args, " "); got != "-y @modelcontextprotocol/server-filesystem /tmp" {
		t.Fatalf("args after save = %q", got)
	}
	if fs.Timeout != config.Duration(45*time.Second) {
		t.Fatalf("timeout after save = %s, want 45s", time.Duration(fs.Timeout))
	}
	if got := strings.Join(fs.Env, "|"); got != "API_KEY=env-secret|TOKEN=env:HUFU_TOKEN|PLAIN=value" {
		t.Fatalf("env after save = %q", got)
	}
	if fs.Headers["Authorization"] != "Bearer s3cr3t" || fs.Headers["X-Ref"] != "env:HDR_REF" {
		t.Fatalf("headers after save = %v", fs.Headers)
	}
	web := mcp.Servers[1]
	if web.Name != "web" || web.Enabled || web.Transport != "http" || web.URL != "https://mcp.example/rpc" {
		t.Fatalf("the http server lost a field: %+v", web)
	}
	if web.Timeout != config.Duration(20*time.Second) || web.Headers["X-Api-Key"] != "k3y" {
		t.Fatalf("the http server lost its timeout or header: %+v", web)
	}
}
