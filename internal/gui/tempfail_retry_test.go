package gui

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// TestRetryOnTempTabKeepsTheRecord guards the ordering the temporary path
// needs: the replacement tab is dialled before the failed one is closed, or
// closing the last tab would forget the record the retry is about to use.
func TestRetryOnTempTabKeepsTheRecord(t *testing.T) {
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
		id: 1, host: alias, status: tabFailed, err: "boom", errCode: proto.ErrConnect,
		temp: spec, forwardPane: newForwardPane(),
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	// retryTab is what the pane's retry button calls. The test calls it
	// directly: rendering the view while the fresh dial is in flight writes
	// the tab from another goroutine, which only the real window serialises.
	a.retryTab(tb)

	if ag.TempHostSpec(alias) == nil {
		t.Fatal("retry forgot the temporary record before its replacement could use it")
	}
	if len(a.tabs) != 1 || a.tabs[0].host != alias || a.tabs[0].temp == nil {
		t.Fatalf("tabs after retry = %+v", a.tabs)
	}
}
