package gui

// ClientEnv is everything the window needs from the machine it runs on: the
// things only a human's own computer can do, and that never touch credentials.
// It is the seam between the window and its desktop (a browser has none of
// this): the desktop implementation wraps os / mygo / internal/localshell /
// internal/update, and the wasm one says "not available here".
//
// Everything that belongs to a server (the vault, the catalogue, the sessions,
// the files of a host) is NOT here: those are mux ops of the server.

import (
	"context"
	"io"

	"github.com/egoist/mygo"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/update"
)

// The types that cross the seam, aliased so a caller never has to care which
// side implements them.
type (
	OpenDialogOptions    = mygo.OpenDialogOptions
	SaveDialogOptions    = mygo.SaveDialogOptions
	MessageDialogOptions = mygo.MessageOptions
	MessageDialogResult  = mygo.MessageResult
	ShellInfo            = localshell.Shell
	localEntry           = agent.FileEntry
	updateRelease        = update.Release
)

// ClientEnv is the machine-side half of the window.
type ClientEnv interface {
	// --- dialogs (the human's own file system) ---
	OpenDialog(o OpenDialogOptions) ([]string, error)
	SaveDialog(o SaveDialogOptions) (string, error)
	MessageDialog(o MessageDialogOptions) (MessageDialogResult, error)

	// --- local shell (the "local" tab: a shell on this machine) ---
	DetectShells() []ShellInfo
	DefaultShell() ShellInfo
	StartLocalShell(sh ShellInfo) (io.ReadWriteCloser, error)

	// --- local files (the file panel's left pane, local tabs) ---
	Home() string
	ListLocal(dir string) ([]localEntry, error)
	MkdirLocal(p string) error
	RenameLocal(from, to string) error
	RemoveLocal(p string, recursive bool) error

	// --- the process itself ---
	AppDir() (string, error)
	CheckForUpdate(ctx context.Context, current string) (*updateRelease, error)
	DownloadUpdate(ctx context.Context, rel *updateRelease, dir string) (string, error)
	InstallUpdate(archive string) error
	CleanupOldUpdate()
}

// env is the window's ClientEnv: nil means "this machine" (the desktop), which
// is what every test window and the real desktop app use.
func (a *App) env() ClientEnv {
	if a.clientEnv != nil {
		return a.clientEnv
	}
	return defaultClientEnv()
}

// The three dialogs the pages ask for, through the env.
func (a *App) openDialog(o OpenDialogOptions) ([]string, error) { return a.env().OpenDialog(o) }
func (a *App) saveDialog(o SaveDialogOptions) (string, error)   { return a.env().SaveDialog(o) }
func (a *App) messageDialog(o MessageDialogOptions) (MessageDialogResult, error) {
	return a.env().MessageDialog(o)
}
