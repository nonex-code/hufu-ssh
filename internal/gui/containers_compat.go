package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The runtime compatibility of the container pane: podman, docker and nerdctl
// are all first class (internal/container builds the same ps / images / logs /
// write commands for each), and the page header lets the human pick which one
// this pane looks at when a host runs more than one.

// compatState is the pane's runtime-picker state. It is empty on purpose: the
// pick itself is containerPane.backend — the field guiPendingCommand and every
// refresh already read, so the choice survives a tab switch and any refresh
// that does not probe — and the list to pick from is
// containerPane.backendList, the probe's answer. Nothing else about a pick has
// to be remembered, and an unused field here would be state the next reader
// has to check for a use. It stays the home for compat state that does turn
// out to be needed (a pick remembered across 重新探测, say), reached through
// containerPane.compatState() so adding it later cannot grow containerPane
// (perf_test.go).
type compatState struct{}

// compatRuntimes is what the header offers as a switch target: the runtimes
// the probe found that this build can actually run commands for, in probe
// order. kubectl is in the probe answer (the header's 已发现 line shows it) but
// it is not a container runtime: container.ListCommand refuses it, and the
// cluster has its own tab, so offering it here would be a segment that sets a
// backend every read then fails on.
func compatRuntimes(probed []container.Backend) []container.Backend {
	out := make([]container.Backend, 0, len(probed))
	for _, b := range probed {
		if container.Runnable(b) {
			out = append(out, b)
		}
	}
	return out
}

// containerBackendPicker is the runtime switch in the page header. It draws
// nothing when there is nothing to choose: a host with one runtime already
// names it in the header's backend badge, and a one segment control is a
// button that can only be pressed when it is already on.
func (a *App) containerBackendPicker(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	list := compatRuntimes(cp.backendList)
	if len(list) < 2 {
		return
	}
	ui.Text(c, tr("运行时")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	ctSegmented(c, t, func() {
		for _, b := range list {
			active := b == cp.backend
			el := ctSegment(c, t, "ct:backend:"+string(b), string(b), active)
			if el.Clicked() && !active {
				a.switchContainerBackend(tb, b)
			}
		}
	})
}

// switchContainerBackend points the pane at another runtime and re-reads the
// page it is on, so what the table shows matches the pick immediately instead
// of on the next 刷新.
//
// The pick is containerPane.backend, not a copy of it: the next refresh reads
// it (a refresh that does not probe keeps it), the row actions and the confirm
// strip build their command from it, and only 重新探测 resets it to the probe's
// preference order.
func (a *App) switchContainerBackend(tb *terminalTab, b container.Backend) {
	cp := &tb.containerPane
	if !container.Runnable(b) || b == cp.backend {
		// The picker never offers either of these; a caller that gets here
		// anyway is not allowed to point the pane at a backend with no
		// commands behind it.
		return
	}
	// An armed confirmation was built against the old runtime's namespace
	// (guiPendingCommand resolves the command from cp.backend at confirm
	// time), so switching with one armed would run the same action on the
	// other runtime's container of the same name. Drop it, the way a tab
	// switch does.
	cp.setPendingWrite(nil)
	// The log card is not part of a refresh: it holds one read output of one
	// container of the old runtime, and would stay on screen looking like the
	// new one's.
	cp.logs = ""
	cp.logsName = ""
	cp.backend = b
	a.containerRefresh(tb)
}
