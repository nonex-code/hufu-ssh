package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func tempTabApp(spec *config.Host) (*App, *terminalTab) {
	a := readyApp(demoHosts...)
	tb := &terminalTab{
		id: 1, host: "ops@10.0.0.9:22", label: "ops@10.0.0.9:22",
		status: tabFailed, err: "boom", errCode: proto.ErrAuth,
		temp: spec, forwardPane: newForwardPane(),
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a, tb
}

func TestPromoteTempPrefillsTheForm(t *testing.T) {
	spec := &config.Host{
		User: "ops", Addr: "10.0.0.9:2222",
		Auth:    config.Auth{Type: "password"},
		HostKey: "SHA256:abc",
	}
	spec.Auth.SetPassword("s3cret")
	a, tb := tempTabApp(spec)

	a.promoteTemp(tb)

	if a.draft.addr != "10.0.0.9:2222" || a.draft.user != "ops" || a.draft.auth != "password" || a.draft.secret != "s3cret" {
		t.Fatalf("draft = %+v", a.draft)
	}
	if a.draft.alias != "10.0.0.9" || a.draft.hostKey != "SHA256:abc" {
		t.Fatalf("alias/host_key = %q %q", a.draft.alias, a.draft.hostKey)
	}
	if a.editAlias != "" || a.connectOnSave {
		t.Fatalf("saving a temporary connection is a new host and must not redial: editAlias=%q connectOnSave=%v", a.editAlias, a.connectOnSave)
	}
	// The form warns that the in-memory password is on its way into the vault.
	note := a.tempPasswordNote()
	if !strings.Contains(note, "ops@10.0.0.9:22") || !strings.Contains(note, "vault") {
		t.Fatalf("promote note = %q", note)
	}

	// A key connection has no such note: there is no secret to write.
	keyA, keyTb := tempTabApp(tempSpecFor("ops", "10.0.0.9:22"))
	keyA.promoteTemp(keyTb)
	if keyA.draft.auth != "key" || keyA.draft.key != "/k" {
		t.Fatalf("key draft = %+v", keyA.draft)
	}
	if keyA.tempPasswordNote() != "" {
		t.Fatalf("a key connection must not warn about a password: %q", keyA.tempPasswordNote())
	}
}

func TestPromoteTempDoesNotTouchTheSession(t *testing.T) {
	spec := tempSpecFor("ops", "10.0.0.9:22")
	a, tb := tempTabApp(spec)
	a.promoteTemp(tb)

	if len(a.tabs) != 1 || a.tabs[0] != tb || a.tabs[0].temp != spec {
		t.Fatalf("promoting changed the session: %+v", a.tabs)
	}
	if tb.closed {
		t.Fatal("promoting closed the tab")
	}
}

func TestTempTabOffersSavingInsteadOfEditing(t *testing.T) {
	a, _ := tempTabApp(tempSpecFor("ops", "10.0.0.9:22"))
	tt := ui.NewTester(a.view, 1000, 700)

	found := false
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "保存为配置 ops@10.0.0.9:22") {
			found = true
		}
		if strings.HasPrefix(text, "编辑连接 ") {
			t.Fatalf("a temporary tab must not offer editing a catalogue entry: %q", text)
		}
	}
	if !found {
		t.Fatalf("the temporary tab has no save-as-configuration button: %v", tt.Texts())
	}
	if !tt.HasText("保存为配置…") {
		t.Fatalf("the failure pane has no save-as-configuration button: %v", tt.Texts())
	}
}

// TestPromoteTempSavesIntoTheCatalogueAndKeepsTheSession is the point of this
// step: with a real agent and vault, saving a temporary connection writes it
// to the catalogue while the running session stays on its temporary record.
func TestPromoteTempSavesIntoTheCatalogueAndKeepsTheSession(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	attachTestServer(t, a, ep)

	spec := &config.Host{User: "ops", Addr: "127.0.0.1:1", Auth: config.Auth{Type: "password"}}
	spec.Auth.SetPassword("s3cret")
	spec.HostKey = config.HostKeyTOFU
	alias, err := ag.RegisterTempHost("ops@127.0.0.1:1", spec)
	if err != nil {
		t.Fatal(err)
	}
	tb := &terminalTab{id: 1, host: alias, status: tabFailed, err: "boom", errCode: proto.ErrConnect, temp: spec, forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	a.promoteTemp(tb)
	if a.draft.alias != "127.0.0.1" {
		t.Fatalf("prefilled alias = %q", a.draft.alias)
	}
	a.saveEditor()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		// The save is two edits (host_save, then host_set_secret for the
		// literal password): wait for the whole thing.
		if h := ag.Config().Hosts["127.0.0.1"]; h != nil && h.Auth.PasswordRef() == "s3cret" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	h := ag.Config().Hosts["127.0.0.1"]
	if h == nil {
		t.Fatal("the promoted connection never reached the catalogue")
	}
	if h.Addr != "127.0.0.1:1" || h.User != "ops" || h.Auth.Type != "password" || h.Auth.PasswordRef() != "s3cret" {
		t.Fatalf("saved host = %+v", h)
	}

	// The session in front of the human is untouched: same tab, still on its
	// temporary record, which the daemon still resolves.
	if len(a.tabs) != 1 || a.tabs[0] != tb || a.tabs[0].temp != spec || tb.closed {
		t.Fatalf("saving changed the running session: %+v", a.tabs)
	}
	if ag.TempHostSpec(alias) == nil {
		t.Fatal("saving dropped the temporary record the session is using")
	}

	// And the vault has it: a second agent opening the same file sees the
	// promoted host.
	ag2 := openTestAgent(t, dir, testEndpoint(t))
	if got := ag2.Config().Hosts["127.0.0.1"]; got == nil || got.Auth.PasswordRef() != "s3cret" {
		t.Fatalf("vault after promote = %+v", got)
	}
}
