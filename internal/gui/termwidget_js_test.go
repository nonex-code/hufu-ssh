//go:build js

package gui

// asTermWidget exists on js only so the desktop tests that build a real mygo
// terminal still typecheck under GOOS=js (they never run there: mygo's terminal
// cannot run in a browser). The browser widget itself is termwidget_js.go.

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func asTermWidget(*terminal.Terminal) termWidget { return jsTestTerm{} }

type jsTestTerm struct{}

func (jsTestTerm) Feed([]byte)                               {}
func (jsTestTerm) Text() string                              { return "" }
func (jsTestTerm) Size() (int, int)                          { return 80, 24 }
func (jsTestTerm) Dir() string                               { return "" }
func (jsTestTerm) SetTheme(l, d *TermTheme)                  {}
func (jsTestTerm) Close() error                              { return nil }
func (jsTestTerm) View(c *ui.Context, key string) ui.Element { return ui.Row(c.Key(key)) }
