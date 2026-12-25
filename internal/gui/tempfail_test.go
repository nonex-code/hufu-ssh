package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// tempFailedTabApp is an app with one failed temporary connection.
func tempFailedTabApp(code string, spec *config.Host) *App {
	a := readyApp(demoHosts...)
	tb := &terminalTab{
		id: 1, host: "ops@10.0.0.9:22", status: tabFailed,
		err: "boom", errCode: code, temp: spec, forwardPane: newForwardPane(),
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

func tempSpecFor(user, addr string) *config.Host {
	return &config.Host{User: user, Addr: addr, Auth: config.Auth{Type: "key", Key: "/k"}, HostKey: config.HostKeyTOFU}
}

// tempAuthPromptApp is the password prompt for a temporary connection, for the
// render and language sweeps.
func tempAuthPromptApp() *App {
	a := readyApp(demoHosts...)
	a.authReq = &authRequest{host: "ops@10.0.0.9:22", temp: true}
	return a
}

func TestTempFailurePaneAsksForAPassword(t *testing.T) {

	// A key that was refused on a temporary connection cannot be "edited" —
	// there is nothing saved. The way forward is a password, held in memory.
	a := tempFailedTabApp(proto.ErrAuth, tempSpecFor("ops", "10.0.0.9:22"))
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("输入密码并重连") {
		t.Fatalf("temporary auth failure has no way forward: %v", tt.Texts())
	}
	if tt.HasText("打开编辑连接") {
		t.Fatal("a temporary connection must not offer to edit a catalogue entry it does not have")
	}
	if !tt.HasText("认证失败：ops@10.0.0.9:22") {
		t.Fatalf("the pane should name the temporary alias: %v", tt.Texts())
	}

	// The wording comes from the tab's own spec, not from a catalogue entry.
	_, hint, warn := a.connectFailureText(a.tabs[0])
	if !strings.Contains(hint, "密钥被服务器拒绝") || warn == "" {
		t.Errorf("key hint = %q, warn = %q", hint, warn)
	}

	b := tempFailedTabApp(proto.ErrAuth, &config.Host{
		User: "ops", Addr: "10.0.0.9:22",
		Auth: config.Auth{Type: "password", Password: "old"}, HostKey: config.HostKeyTOFU,
	})
	if _, hint, _ := b.connectFailureText(b.tabs[0]); !strings.Contains(hint, "密码被服务器拒绝") {
		t.Errorf("password hint = %q", hint)
	}
	// Still the same single action: there is no vault entry to rewrite.
	if ttb := ui.NewTester(b.view, 1000, 700); !ttb.HasText("输入密码并重连") {
		t.Fatalf("temporary password failure lost its action: %v", ttb.Texts())
	}
}

func TestTempAuthPromptSaysItIsMemoryOnly(t *testing.T) {
	a := readyApp(demoHosts...)
	a.authReq = &authRequest{host: "ops@10.0.0.9:22", temp: true}
	tt := ui.NewTester(a.authView, 460, 300)
	if !tt.HasText("不写进 vault") {
		t.Fatalf("the temporary prompt must say the password is not saved: %v", tt.Texts())
	}
	if !tt.HasText("用这个密码重连") {
		t.Fatalf("the temporary prompt should not say \"save\": %v", tt.Texts())
	}

	// The saved-host prompt still talks about the vault, as before.
	a.authReq = &authRequest{host: "prod"}
	tt.Frame()
	if !tt.HasText("保存并重连") || !tt.HasText("保存到 vault 并重连") {
		t.Fatalf("the saved prompt changed: %v", tt.Texts())
	}
}

// TestTempPasswordStaysInMemory is the whole point for the password path: with a
// real agent and a real vault, the password reaches the daemon's in-memory
// record and nothing is written to the catalogue.
func TestTempPasswordStaysInMemory(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()

	spec := tempSpecFor("ops", "127.0.0.1:1")
	alias, err := ag.RegisterTempHost("ops@127.0.0.1:1", spec)
	if err != nil {
		t.Fatal(err)
	}
	tb := &terminalTab{
		id: 1, host: alias, status: tabFailed, err: "boom", errCode: proto.ErrAuth,
		temp: spec, forwardPane: newForwardPane(),
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	// submitAuth is what the prompt's button calls; calling it without a
	// tester keeps the save goroutine from racing a re-render.
	a.authReq = &authRequest{tb: tb, host: alias, temp: true, pw: "s3cret"}
	a.submitAuth()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h := ag.TempHostSpec(alias); h != nil && h.Auth.Type == "password" && h.Auth.PasswordRef() == "s3cret" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	h := ag.TempHostSpec(alias)
	if h == nil || h.Auth.Type != "password" || h.Auth.PasswordRef() != "s3cret" {
		t.Fatalf("daemon record after the prompt = %+v", h)
	}

	// Nothing about it reached the catalogue, and a second agent opening the
	// same vault finds no host at all.
	if len(ag.Config().Hosts) != 0 {
		t.Fatalf("catalogue grew: %v", ag.Config().Aliases())
	}
	ag2 := openTestAgent(t, dir, testEndpoint(t))
	if len(ag2.Config().Hosts) != 0 {
		t.Fatalf("the vault kept the temporary password: %v", ag2.Config().Aliases())
	}
}
