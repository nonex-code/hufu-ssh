package gui

import "github.com/egoist/mygo/ui"

// composeCreateState is the Compose tab's own state for creating a project
// (the compose file editor and the up that follows it). Reached through
// containerPane.composeCreateState().
type composeCreateState struct{}

// composeCreateBar is drawn on the Compose tab above the project list: the
// entry point to create a new compose project.
func (a *App) composeCreateBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {}
