package gui

import "github.com/egoist/mygo/ui"

// firewallState is the 防火墙 tab's own state: which firewall backend the host
// runs, its rules and the pending change. Reached through
// opsState.firewallState().
type firewallState struct{}

// opsFirewallView renders the 防火墙 tab of the 运维 window.
func (a *App) opsFirewallView(c *ui.Context, t *ui.Theme, op *opsState) {}
