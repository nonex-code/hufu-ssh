package gui

import (
	"io"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/localshell"
)

// startLocalShell starts the shell of a local tab in a pseudo-terminal of our
// own. It is a variable so a test can stand in for the terminal of this
// machine (the tests never start a real shell).
var startLocalShell = func(sh localshell.Shell) (io.ReadWriteCloser, error) {
	return localshell.Start(localshell.PtyOptions{Command: sh.Command, Cols: 80, Rows: 24})
}

// localPaneOptions wires a local shell tab's client-side command layer over
// shell (the pseudo-terminal the shell runs in) and returns the options the
// terminal widget is attached with.
//
// The widget gets the shell as its Conn, which is the one path a termcmd
// session can be wrapped around: with Options.Command the widget starts the
// process itself and hands the window no stream to see the typed line in, so
// mdview/xup/xdn were never intercepted in a local tab — the shell answered
// "command not found". With a Conn the same shellConn, session, tracker, key
// handling and completion path a remote tab uses serve a local one too; what
// differs is only the Env a handler is handed (xferdeps_local.go).
func (a *App) localPaneOptions(tb *terminalTab, shell io.ReadWriteCloser) terminal.Options {
	opts := terminal.Options{Conn: shell}
	a.wireCommands(tb, shell, &opts)
	return opts
}

// startLocalPane starts the tab's local shell and attaches the terminal
// widget to it as its Conn, so a local tab gets the termcmd session a remote
// one has: mdview/xup/xdn are answered here and drawn in the terminal. It
// reports whether the terminal was created.
func (a *App) startLocalPane(tb *terminalTab) bool {
	if tb == nil || tb.closed || tb.localShell == nil {
		return false
	}
	shell, err := a.env().StartLocalShell(*tb.localShell)
	if err != nil {
		tb.status = tabFailed
		tb.err = tr("无法启动本地终端") + "：" + err.Error()
		a.invalidate()
		return false
	}
	opts := a.localPaneOptions(tb, shell)
	if !a.attachTerminal(tb, opts) {
		_ = shell.Close()
		return false
	}
	a.invalidate()
	return true
}
