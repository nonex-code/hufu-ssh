package gui

import (
	"context"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// The window is a mux client of a server now (it used to hold an in-process
// agent). Tests keep hosting a real server in-process — agent.Open + ag.Serve
// on a temp endpoint, see openTestAgent — and drive the window through the
// very path production takes: ipc.DialMux + hello + config_get + hosts +
// subscribe(approvals, config).

// attachTestServer makes the window a mux client of the server listening on ep
// and waits until the first catalogue snapshot and host list are in.
func attachTestServer(t *testing.T, a *App, ep ipc.Endpoint) *serverClient {
	t.Helper()
	a.opts.Endpoint = ep
	rc := a.localClient()
	a.servers = []serverEntry{a.localServerEntry()}
	a.curServer = localServerID
	if err := rc.Connect(context.Background(), a); err != nil {
		t.Fatalf("connect the window to the test server: %v", err)
	}
	t.Cleanup(func() { rc.Close() })
	a.invalidate()
	return rc
}
