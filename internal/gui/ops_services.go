package gui

import "github.com/egoist/mygo/ui"

// serviceState is the 服务 tab's own state: the systemd unit list, the unit
// being looked at and the pending action. Reached through
// opsState.serviceState().
type serviceState struct{}

// opsServicesView renders the 服务 tab of the 运维 window.
func (a *App) opsServicesView(c *ui.Context, t *ui.Theme, op *opsState) {}
