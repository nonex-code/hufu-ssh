package gui

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// openTestAgent runs a real agent over the vault in dir.
func openTestAgent(t *testing.T, dir string, ep ipc.Endpoint) *agent.Agent {
	t.Helper()
	ag, err := agent.Open(agent.Options{
		VaultPath: filepath.Join(dir, "vault"),
		Endpoint:  ep,
		Prompt:    func(string) (string, error) { return "correct-horse", nil },
		Logger:    log.New(io.Discard, "", 0),
		AuditPath: filepath.Join(dir, "audit.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = ag.Serve(ctx) }()
	select {
	case <-ag.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("agent never started")
	}
	t.Cleanup(func() {
		cancel()
		ag.Lock()
		// A request that was in flight (the window's own last config_get, say)
		// finishes its audit row after Shutdown returns; give it a moment so
		// the TempDir cleanup below never races a file that is still open.
		time.Sleep(20 * time.Millisecond)
	})
	return ag
}

// TestChangePasswordWritesBackAndPersists walks the whole path with a real
// agent: a failed session offers the password box, saving it puts the new
// password in the catalogue and in the vault on disk.
func TestChangePasswordWritesBackAndPersists(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["pw"] = &config.Host{
			Addr: "127.0.0.1:1", User: "deploy",
			Auth: config.Auth{Type: "password", Password: "old"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	a := readyApp()
	attachTestServer(t, a, ep)
	tb := &terminalTab{id: 1, host: "pw", status: tabFailed, err: "boom", errCode: proto.ErrAuth, forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("改密码并重连") {
		t.Fatalf("a password host has no way to re-type its password: %v", tt.Texts())
	}

	// promptAuth needs a real window, so open the prompt the way it would.
	a.authReq = &authRequest{tb: tb, host: "pw", pw: "fresh"}
	pt := ui.NewTester(a.authView, 460, 300)
	if err := pt.Click("保存并重连"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h := ag.Config().Hosts["pw"]; h != nil && h.Auth.PasswordRef() == "fresh" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h := ag.Config().Hosts["pw"]; h == nil || h.Auth.PasswordRef() != "fresh" {
		t.Fatalf("catalogue after save = %v", h)
	}

	// A second agent opening the same vault reads the new password: it reached
	// the vault, not just the running config.
	ag2 := openTestAgent(t, dir, testEndpoint(t))
	if got := ag2.Config().Hosts["pw"].Auth.PasswordRef(); got != "fresh" {
		t.Fatalf("vault holds %q, want fresh", got)
	}
}
