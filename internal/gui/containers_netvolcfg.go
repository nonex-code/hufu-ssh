package gui

import "github.com/egoist/mygo/ui"

// netVolState is the state shared by the 网络, 存储卷 and 配置 tabs: one list
// per resource kind plus whatever form is open. Reached through
// containerPane.netVolState().
type netVolState struct{}

// containerNetworkView renders the 网络 tab.
func (a *App) containerNetworkView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// containerVolumeView renders the 存储卷 tab.
func (a *App) containerVolumeView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// containerConfigView renders the 配置 tab.
func (a *App) containerConfigView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// refreshResources re-reads whichever of the three resource tabs is current.
func (a *App) refreshResources(tb *terminalTab) {}
