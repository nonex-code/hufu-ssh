package gui

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// TestOpsCatalogueKeepsServerRunbooksAcrossReload pins R1/R2 from the review:
//
//   - the server's user runbooks (the cached script_list) survive
//     opsReloadScenes, which every save / delete / import ends with;
//   - a later cache refresh lands in the catalogue without it being rebuilt.
func TestOpsCatalogueKeepsServerRunbooksAcrossReload(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)

	a.mu.Lock()
	a.userRunbooks = []runbook.Entry{
		{ID: "srv-rb", Title: "服务端流程", Desc: "d", Source: "user", Steps: 2},
	}
	a.mu.Unlock()

	a.ensureOps()
	a.ops.load()
	if _, ok := a.ops.opsRunbookEntry("srv-rb"); !ok {
		t.Fatalf("the server runbook is not in the catalogue: %+v", a.ops.runbooks)
	}

	// R1: a save / delete / import rebuilds the catalogue; the server's list
	// must be put back into it, not dropped.
	a.opsReloadScenes()
	if _, ok := a.ops.opsRunbookEntry("srv-rb"); !ok {
		t.Fatalf("the server runbook vanished after opsReloadScenes: %+v", a.ops.runbooks)
	}

	// R2: a background refresh of the cache (a new runbook appeared on the
	// server) lands on the next load, without zeroing the catalogue.
	a.mu.Lock()
	a.userRunbooks = append(a.userRunbooks, runbook.Entry{ID: "srv-rb2", Title: "新流程", Source: "user", Steps: 1})
	a.mu.Unlock()
	a.ensureOps()
	a.ops.load()
	if _, ok := a.ops.opsRunbookEntry("srv-rb2"); !ok {
		t.Fatalf("a refreshed server runbook list did not reach the catalogue: %+v", a.ops.runbooks)
	}
	if _, ok := a.ops.opsRunbookEntry("srv-rb"); !ok {
		t.Fatalf("the earlier server runbook was lost on refresh: %+v", a.ops.runbooks)
	}
	// The scene list (what the lists draw) follows the runbook list.
	found := false
	for _, sc := range a.ops.scripts {
		if sc.id == "srv-rb2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the refreshed runbook is not in the scene list: %+v", a.ops.scripts)
	}
}
