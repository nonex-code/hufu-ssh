package gui

import "github.com/egoist/mygo/ui"

// overviewState is the 概览 tab's own state: the counts and the host facts a
// docker or k8s overview shows. Reached through
// containerPane.overviewState().
type overviewState struct{}

// containerOverviewView renders the 概览 tab.
func (a *App) containerOverviewView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// refreshOverview re-reads the overview.
func (a *App) refreshOverview(tb *terminalTab) {}
