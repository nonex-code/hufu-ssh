package gui

import "testing"

// TestOpsStatusGoesThroughTheServer: the ops workbench's per-host memory is
// ops_status_get / ops_status_save on the current server when the window has a
// connection (the local file is only the headless-window fallback), and saving
// sends the whole document as the op's arguments.
func TestOpsStatusGoesThroughTheServer(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)

	doc := a.loadOpsStatus()
	if len(doc.Hosts) != 1 {
		t.Fatalf("loaded status = %+v, want the server's one host", doc)
	}
	if c, ok := f.callFor("ops_status_get"); !ok {
		t.Fatalf("ops_status_get was not sent: %+v", c)
	}

	doc.Hosts["web2"] = doc.Hosts["web1"]
	a.saveOpsStatus(doc)
	c, ok := f.callFor("ops_status_save")
	if !ok {
		t.Fatal("ops_status_save was not sent")
	}
	hosts, _ := c.Args["hosts"].(map[string]any)
	if len(hosts) != 2 {
		t.Fatalf("ops_status_save hosts = %v", c.Args["hosts"])
	}
	if c.Args["version"] != float64(opsStatusVersion) {
		t.Fatalf("ops_status_save version = %v", c.Args["version"])
	}
}
