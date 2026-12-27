package gui

import "github.com/egoist/mygo/ui"

// serviceState is the 服务 sub view's state: the systemd unit list, the unit
// being looked at and the pending action. Reached through
// systemPane.serviceState().
type serviceState struct{}

// systemServicesView renders the 服务 sub view of the 系统 pane.
func (a *App) systemServicesView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// refreshSystemServices re-reads the 服务 sub view.
func (a *App) refreshSystemServices(tb *terminalTab) {}
