//go:build js

package gui

// The browser implementation of ClientEnv: a page has no desktop. Every
// machine-side capability is refused with an explicit error (never a panic, and
// never a silent no-op that would pretend it worked).

import (
	"context"
	"errors"
	"io"

	"github.com/nonex-code/hufu-ssh/internal/update"
)

// errClientEnvUnsupported is what a browser answers for anything that belongs
// to a desktop.
var errClientEnvUnsupported = errors.New("hufu-ssh: not available in a browser")

// jsEnv is ClientEnv in the browser.
type jsEnv struct{}

// defaultClientEnv is the browser implementation.
func defaultClientEnv() ClientEnv { return jsEnv{} }

func (jsEnv) OpenDialog(OpenDialogOptions) ([]string, error) {
	return nil, errClientEnvUnsupported
}

func (jsEnv) SaveDialog(SaveDialogOptions) (string, error) {
	return "", errClientEnvUnsupported
}

func (jsEnv) MessageDialog(MessageDialogOptions) (MessageDialogResult, error) {
	return MessageDialogResult{}, errClientEnvUnsupported
}

func (jsEnv) DetectShells() []ShellInfo { return nil }

func (jsEnv) DefaultShell() ShellInfo { return ShellInfo{} }

func (jsEnv) StartLocalShell(ShellInfo) (io.ReadWriteCloser, error) {
	return nil, errClientEnvUnsupported
}

func (jsEnv) Home() string { return "/" }

func (jsEnv) ListLocal(string) ([]localEntry, error) {
	return nil, errClientEnvUnsupported
}

func (jsEnv) MkdirLocal(string) error { return errClientEnvUnsupported }

func (jsEnv) RenameLocal(string, string) error { return errClientEnvUnsupported }

func (jsEnv) RemoveLocal(string, bool) error { return errClientEnvUnsupported }

func (jsEnv) AppDir() (string, error) { return "", errClientEnvUnsupported }

func (jsEnv) CheckForUpdate(context.Context, string) (*updateRelease, error) {
	return nil, update.ErrUnsupported
}

func (jsEnv) DownloadUpdate(context.Context, *updateRelease, string) (string, error) {
	return "", update.ErrUnsupported
}

func (jsEnv) InstallUpdate(string) error { return update.ErrUnsupported }

func (jsEnv) CleanupOldUpdate() {}
