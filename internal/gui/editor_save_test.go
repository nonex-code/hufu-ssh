package gui

import (
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// TestEditorSavesElevateAndPassphraseRef: the form's 提权 section and a key
// passphrase reference travel in host_save (HostEdit.Elevate / PassphraseRef),
// and a literal elevate password goes through host_set_secret instead — never
// through a host_save.
func TestEditorSavesElevateAndPassphraseRef(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	a := readyApp()
	attachTestServer(t, a, ep)
	// The server resolves a reference when the vault is written: give both
	// variables a value in this process.
	t.Setenv("KEY_PASS", "pp")
	t.Setenv("SUDO_PW", "x")

	a.draft = editorDraft{
		alias:   "prod",
		addr:    "10.0.0.5:22",
		user:    "deploy",
		auth:    "key",
		key:     "/k",
		pass:    "env:KEY_PASS",
		hostKey: config.HostKeyTOFU,
		elev:    "sudo",
		elevUsr: "root",
		elevPwd: "env:SUDO_PW",
	}
	a.saveEditor()

	deadline := time.Now().Add(5 * time.Second)
	var h *config.Host
	for time.Now().Before(deadline) {
		if h = ag.Config().Hosts["prod"]; h != nil && h.Elevate != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h == nil {
		t.Fatal("the host never reached the catalogue")
	}
	if h.Elevate == nil || h.Elevate.Mode != "sudo" || h.Elevate.User != "root" {
		t.Fatalf("elevate = %+v, want sudo / root", h.Elevate)
	}
	if got := h.Elevate.PasswordRef(); got != "env:SUDO_PW" {
		t.Fatalf("elevate password ref = %q, want env:SUDO_PW", got)
	}
	if got := h.Auth.PassphraseRef(); got != "env:KEY_PASS" {
		t.Fatalf("key passphrase ref = %q", got)
	}

	// A literal elevate password rides host_set_secret, not the host_save.
	// saveEditor ignores a form that is still saving, so the second save is
	// retried until the first one finished.
	a.draft.elevPwd = "hunter2"
	a.draft.alias = "prod2"
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.saveEditor()
		got := ag.Config().Hosts["prod2"]
		if got != nil && got.Elevate != nil && got.Elevate.PasswordRef() == "hunter2" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the literal elevate password did not reach the vault: %+v", ag.Config().Hosts["prod2"])
}
