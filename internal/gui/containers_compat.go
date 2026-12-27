package gui

import "github.com/egoist/mygo/ui"

// compatState is the state behind the backend picker in the page header (which
// container runtime this host's pane is looking at). Reached through
// containerPane.compatState().
type compatState struct{}

// containerBackendPicker is drawn in the page header: the switch between the
// runtimes the probe found on this host.
func (a *App) containerBackendPicker(c *ui.Context, t *ui.Theme, tb *terminalTab) {}
