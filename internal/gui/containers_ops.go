package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// containerOpsState is the 容器 tab's own state for the per container
// operations (create, import, upgrade, edit, commit, backup). Reached through
// containerPane.opsState().
type containerOpsState struct{}

// containerOpsBar is drawn on the 容器 tab above the list: the entry points
// that are not about one existing row (create a container, import one).
func (a *App) containerOpsBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// containerRowExtra is the per row cell for the operations that act on one
// container (edit, upgrade, commit, backup, export).
func (a *App) containerRowExtra(c *ui.Context, t *ui.Theme, tb *terminalTab, ct container.Container) {
}
