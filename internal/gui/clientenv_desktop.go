//go:build !js

package gui

// The desktop implementation of ClientEnv: this machine's dialogs, shells,
// files, its own directory and its own updater. Everything here is what the
// window has always done in-process; the interface exists so the browser build
// (clientenv_js.go) is a separate, explicit answer instead of an os call that
// cannot work there.

import (
	"context"
	"io"

	"github.com/egoist/mygo"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/update"
)

// desktopEnv is ClientEnv on the human's own computer.
type desktopEnv struct{}

// defaultClientEnv is the desktop implementation every window uses unless a
// test hands in its own.
func defaultClientEnv() ClientEnv { return desktopEnv{} }

func (desktopEnv) OpenDialog(o OpenDialogOptions) ([]string, error) {
	return mygo.Dialog.Open(o)
}

func (desktopEnv) SaveDialog(o SaveDialogOptions) (string, error) {
	return mygo.Dialog.Save(o)
}

func (desktopEnv) MessageDialog(o MessageDialogOptions) (MessageDialogResult, error) {
	return mygo.Dialog.Message(o)
}

func (desktopEnv) DetectShells() []ShellInfo { return localshell.Detect() }

func (desktopEnv) DefaultShell() ShellInfo { return localshell.Default() }

// StartLocalShell goes through the package seam (startLocalShell) so the tests
// that stand in for a real pty keep working unchanged.
func (desktopEnv) StartLocalShell(sh ShellInfo) (io.ReadWriteCloser, error) {
	return startLocalShell(sh)
}

func (desktopEnv) Home() string                               { return localHome() }
func (desktopEnv) ListLocal(dir string) ([]localEntry, error) { return localList(dir) }
func (desktopEnv) MkdirLocal(p string) error                  { return localMkdir(p) }
func (desktopEnv) RenameLocal(from, to string) error          { return localRename(from, to) }
func (desktopEnv) RemoveLocal(p string, recursive bool) error {
	return localRemove(p, recursive)
}

func (desktopEnv) AppDir() (string, error) { return appdir.Dir() }

func (desktopEnv) CheckForUpdate(ctx context.Context, current string) (*updateRelease, error) {
	return update.Check(ctx, current)
}

func (desktopEnv) DownloadUpdate(ctx context.Context, rel *updateRelease, dir string) (string, error) {
	return update.Download(ctx, rel, dir)
}

func (desktopEnv) InstallUpdate(archive string) error { return update.Install(archive) }

func (desktopEnv) CleanupOldUpdate() { update.CleanupOld() }
