//go:build js

package gui

// The browser terminal widget: mygo's terminal cannot run here (libghostty-vt
// has no wasm build, its FFI is purego) — the browser view draws the session's
// screen from the VT bytes themselves (internal/vtscreen) with mygo's own ui
// painting. Until that view lands the factory says so, the same way the tab's
// failure pane words any other reason a session could not be opened: no panic,
// no blank terminal, and the desktop path untouched.

import "errors"

func init() {
	newTermWidget = func(TermOptions) (termWidget, error) {
		return nil, errors.New(tr("浏览器里的终端视图尚未实现（正在接入 internal/vtscreen）"))
	}
}
