//go:build !js

package gui

// A test that builds mygo's terminal hands it to a tab through the desktop
// widget, the same wrapper the window uses.

import "github.com/egoist/mygo/plugins/terminal"

// asTermWidget wraps mygo's terminal as the termWidget a tab holds.
func asTermWidget(t *terminal.Terminal) termWidget { return &desktopTerm{t} }
