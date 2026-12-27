package gui

import "github.com/egoist/mygo/ui"

// imagesState is the 镜像 tab's own state. It is allocated on first use and
// reached through containerPane.imagesState().
type imagesState struct{}

// containerImagesView renders the 镜像 tab. The skeleton hands it straight to
// the existing read-only table; the images work fills in the toolbar (pull,
// search, import, build, prune) and the per image actions.
func (a *App) containerImagesView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	a.containerImagesTable(c, t, tb)
}
