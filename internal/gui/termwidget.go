package gui

// The terminal widget of one session tab, behind a seam: on the desktop it is
// mygo's terminal (libghostty-vt through purego, the very widget the window has
// always drawn), in the browser it is a view of the session's screen drawn from
// the VT bytes themselves — libghostty-vt has no wasm build, so mygo's terminal
// cannot run there at all.
//
// Everything the window calls on tb.term is on this interface: feeding output
// to the screen, reading it back (termcmd's line tracking, the completer's
// prompt cross-check, the AI context's screen tail), the size, the theme, the
// working directory, closing, and drawing the widget itself. The desktop
// implementation delegates to mygo one-for-one, so its rendering path is
// unchanged; the browser one (termwidget_js.go) says so until the browser view
// exists.

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// TermOptions is what the window builds for one terminal: mygo's
// terminal.Options (Conn, Theme, DarkTheme, Transparent, Font, Padding and the
// OnTitle / OnExit / OnKey callbacks). The browser widget reads the same
// fields, so the callers build it the same way.
type TermOptions = terminal.Options

// TermTheme is one colour theme of the terminal (the light / dark pair comes
// from terminalThemes(), the same on both platforms).
type TermTheme = terminal.Theme

// termWidget is the terminal of one tab.
type termWidget interface {
	// screen is what termcmd, the completer and the AI context read: the
	// output as it reaches the screen, the screen's text and its size.
	screen
	// Dir is the working directory the shell reported (OSC 7), "" when unknown.
	Dir() string
	// SetTheme repaints with another light / dark pair (a theme switch).
	SetTheme(light, dark *TermTheme)
	// Close ends the widget: the pty reader stops and the screen goes.
	Close() error
	// View draws the widget as a child of c under key — grown to fill the
	// pane and holding the keyboard until another element takes it.
	View(c *ui.Context, key string) ui.Element
}

// newTermWidget builds the terminal for one session. It is the one place the
// platforms differ: the desktop returns mygo's widget (which repaints itself, so
// it ignores invalidate), the browser its own over internal/vtscreen (which asks
// for a frame with invalidate when its screen changed).
//
// TODO(webterm): the extra invalidate parameter is the 1b seam change; desktop
// behaviour is unchanged.
var newTermWidget func(opts TermOptions, invalidate func()) (termWidget, error)
