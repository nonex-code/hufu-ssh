//go:build !js

package gui

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// fakeClientEnv is a ClientEnv a test hands the window: it answers the way a
// desktop would, but with no dialog, no shell and no disk of its own.
type fakeClientEnv struct {
	desktopEnv
	savePath  string
	openPaths []string
	saveCalls int
	home      string
	listed    []string
}

func (f *fakeClientEnv) SaveDialog(SaveDialogOptions) (string, error) {
	f.saveCalls++
	if f.savePath == "" {
		return "", errors.New("no save dialog in this test")
	}
	return f.savePath, nil
}

func (f *fakeClientEnv) OpenDialog(OpenDialogOptions) ([]string, error) { return f.openPaths, nil }

func (f *fakeClientEnv) Home() string { return f.home }

func (f *fakeClientEnv) ListLocal(dir string) ([]localEntry, error) {
	f.listed = append(f.listed, dir)
	return []localEntry{{Name: "a.txt", Path: filepath.Join(dir, "a.txt"), Size: 1}}, nil
}

func (f *fakeClientEnv) DetectShells() []ShellInfo {
	return []ShellInfo{{Label: "sh", Command: []string{"/bin/sh"}}}
}

// TestClientEnvSeamIsUsed: the window asks its ClientEnv (dialogs, local
// files, shells) instead of the machine directly, so a test — or the browser's
// stubs — can answer for it.
func TestClientEnvSeamIsUsed(t *testing.T) {
	env := &fakeClientEnv{savePath: filepath.Join(t.TempDir(), "out.txt"), home: "/fake/home"}
	a := readyApp()
	a.clientEnv = env

	got, err := a.saveDialog(SaveDialogOptions{Title: "save"})
	if err != nil || got != env.savePath {
		t.Fatalf("saveDialog = %q, %v; want the env's path", got, err)
	}
	if env.saveCalls != 1 {
		t.Fatalf("the env was not asked: calls = %d", env.saveCalls)
	}
	if a.env().Home() != "/fake/home" {
		t.Fatalf("Home = %q", a.env().Home())
	}
	entries, err := a.env().ListLocal("/fake/dir")
	if err != nil || len(entries) != 1 || entries[0].Name != "a.txt" {
		t.Fatalf("ListLocal = %+v, %v", entries, err)
	}
	if shells := a.env().DetectShells(); len(shells) != 1 || len(shells[0].Command) != 1 || shells[0].Command[0] != "/bin/sh" {
		t.Fatalf("DetectShells = %+v", shells)
	}

	// A window that never set one gets the desktop implementation.
	b := readyApp()
	if _, ok := b.env().(desktopEnv); !ok {
		t.Fatalf("default env = %T, want desktopEnv", b.env())
	}
	// The local file panel's entry type is still the one the remote pane draws.
	var _ agent.FileEntry = localEntry{}
}
