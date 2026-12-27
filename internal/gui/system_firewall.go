package gui

import "github.com/egoist/mygo/ui"

// firewallState is the 防火墙 sub view's state: which firewall backend the
// server runs, its rules and the pending change. Reached through
// systemPane.firewallState().
type firewallState struct{}

// systemFirewallView renders the 防火墙 sub view of the 系统 pane.
func (a *App) systemFirewallView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// refreshSystemFirewall re-reads the 防火墙 sub view.
func (a *App) refreshSystemFirewall(tb *terminalTab) {}
