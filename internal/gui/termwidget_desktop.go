//go:build !js

package gui

// The desktop terminal widget: mygo's terminal, wrapped one-for-one. Every
// method is the call the window made before the seam existed, so the rendering
// path and the callbacks (OnTitle, OnExit, OnKey, Conn) are unchanged.

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func init() {
	newTermWidget = func(opts TermOptions, _ func()) (termWidget, error) {
		t, err := terminal.New(opts)
		if err != nil {
			return nil, err
		}
		return &desktopTerm{t}, nil
	}
}

// desktopTerm is mygo's *terminal.Terminal behind the seam.
type desktopTerm struct{ t *terminal.Terminal }

func (w *desktopTerm) Feed(b []byte)            { w.t.Feed(b) }
func (w *desktopTerm) Text() string             { return w.t.Text() }
func (w *desktopTerm) Size() (int, int)         { return w.t.Size() }
func (w *desktopTerm) Dir() string              { return w.t.Dir() }
func (w *desktopTerm) SetTheme(l, d *TermTheme) { w.t.SetTheme(l, d) }
func (w *desktopTerm) Close() error             { return w.t.Close() }

// View is the terminal.View call the window made (grown, full width, holding
// the keyboard); the caller may still move the focus (a split's active pane).
func (w *desktopTerm) View(c *ui.Context, key string) ui.Element {
	return terminal.View(c.Key(key), w.t).Grow(1).FillWidth().AutoFocus()
}
