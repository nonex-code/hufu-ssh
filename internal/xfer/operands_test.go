package xfer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// `xdn a.txt b.log` is two remote sources, not a source and a rename target
// (issue #2 §3): the local directory is asked for once and names are kept.
func TestXdnTwoSourcesAskForOneDirectory(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	rem.addFile("/home/ops/b.log", "b", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops", dirPath: dir}

	code, out := runXdnFor(t, context.Background(), deps, "a.txt", "b.log")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if deps.dirAsked != 1 {
		t.Errorf("the directory dialog was asked %d times, want 1", deps.dirAsked)
	}
	if deps.saveAsked != 0 {
		t.Errorf("a Save-as dialog was opened for a multi-source download")
	}
	if got := mustRead(t, filepath.Join(dir, "a.txt")); got != "a" {
		t.Errorf("a.txt = %q", got)
	}
	if got := mustRead(t, filepath.Join(dir, "b.log")); got != "b" {
		t.Errorf("b.log = %q", got)
	}
}

// A home-relative local target is still a target, and renames (§3).
func TestXdnHomeRelativeTargetRenames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "hello", 0o644, time.Now())
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "a.txt", "~/notes.txt")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	home, _ := os.UserHomeDir()
	if got := mustRead(t, filepath.Join(home, "notes.txt")); got != "hello" {
		t.Fatalf("renamed download = %q", got)
	}
}

// `xup a.txt b.log` is two local sources into the remote cwd (§3).
func TestXupTwoSourcesGoToTheRemoteCwd(t *testing.T) {
	rem := newFakeRemote()
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	b := writeLocalFile(t, dir, "b.log", "b", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, a, b)
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/home/ops/a.txt"]; !ok || string(n.data) != "a" {
		t.Errorf("a.txt = %+v", n)
	}
	if n, ok := rem.nodes["/home/ops/b.log"]; !ok || string(n.data) != "b" {
		t.Errorf("b.log = %+v", n)
	}
	if deps.localAsked != 0 || deps.dirAsked != 0 {
		t.Errorf("dialogs opened for a fully specified command: %+v", deps)
	}
}

// A remote directory that already exists is a target even without the slash.
func TestXupExistingRemoteDirectoryIsATarget(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv/app")
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, a, "/srv/app")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/app/a.txt"]; !ok {
		t.Fatalf("uploaded to the wrong place: %v", rem.nodes)
	}
}

var _ = strings.Contains
