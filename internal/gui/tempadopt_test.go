package gui

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func TestAdoptTempSpecReachesEveryTabOnTheAlias(t *testing.T) {
	a := readyApp(demoHosts...)
	spec := tempSpecFor("ops", "10.0.0.9:22")
	pinned := *spec
	pinned.HostKey = "SHA256:pinned"
	tb1 := &terminalTab{id: 1, host: "ops@10.0.0.9:22", temp: spec, forwardPane: newForwardPane()}
	tb2 := &terminalTab{id: 2, host: "ops@10.0.0.9:22", temp: spec, forwardPane: newForwardPane()}
	saved := &terminalTab{id: 3, host: "prod", forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb1, tb2, saved}
	a.activeTab = 0

	a.adoptTempSpec("ops@10.0.0.9:22", &pinned)

	if tb1.temp != &pinned || tb2.temp != &pinned {
		t.Fatal("the tabs did not take the record the daemon replaced")
	}
	if saved.temp != nil {
		t.Fatal("a saved tab grew a temporary spec")
	}
	// What the form would prefill is the pinned key, not the original "tofu".
	a.promoteTemp(tb1)
	if a.draft.hostKey != "SHA256:pinned" {
		t.Fatalf("promoted host_key = %q", a.draft.hostKey)
	}
}

func TestSavingUnderALiveTempAliasIsRefused(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()

	alias, err := ag.RegisterTempHost("ops@127.0.0.1:1", tempSpecFor("ops", "127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}

	// Temporary records are resolved before the catalogue, so a saved host with
	// the same name would be shadowed: the human would be dialling the wrong
	// machine. The form refuses instead.
	a.draft = editorDraft{
		alias: alias, addr: "10.1.1.1:22", user: "u",
		auth: "key", key: "/k", hostKey: config.HostKeyTOFU,
	}
	a.saveEditor()

	if a.editErr == "" || !strings.Contains(a.editErr, "临时连接") {
		t.Fatalf("editErr = %q", a.editErr)
	}
	if ag.Config().Hosts[alias] != nil {
		t.Fatal("the shadowing host was saved anyway")
	}
}
