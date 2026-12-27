package xfer

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A local shell tab's "remote" is this machine: mdview and xdn/xup read and
// write it through the same Remote interface, with the shell's own paths
// mapped by Map.
func TestLocalRemoteReadsAndWritesThisMachine(t *testing.T) {
	dir := t.TempDir()
	// The shell calls this machine's directory /srv/test; the mapper says so.
	rem := NewLocalRemote(LocalOptions{
		Home: func() (string, error) { return "/home/ops", nil },
		Map: func(p string) (string, error) {
			if p == "/srv/test" || strings.HasPrefix(p, "/srv/test/") {
				return filepath.Join(dir, strings.TrimPrefix(p, "/srv/test")), nil
			}
			return p, nil
		},
	})
	defer func() { _ = rem.Close() }()

	if home, err := rem.Home(); err != nil || home != "/home/ops" {
		t.Fatalf("Home = %q %v", home, err)
	}
	if err := rem.MkdirAll("/srv/test/sub"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	w, err := rem.Create("/srv/test/sub/a.txt", 0o600)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := io.WriteString(w, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := rem.Stat("/srv/test/sub/a.txt")
	if err != nil || st.Size != 5 || st.IsDir {
		t.Fatalf("Stat = %+v %v", st, err)
	}
	rc, err := rem.Open("/srv/test/sub/a.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != "hello" {
		t.Fatalf("read %q", b)
	}
	entries, err := rem.ReadDir("/srv/test/sub")
	if err != nil || len(entries) != 1 || entries[0].Name != "a.txt" {
		t.Fatalf("ReadDir = %+v %v", entries, err)
	}
	mtime := time.Unix(1600000000, 0)
	if err := rem.Chmod("/srv/test/sub/a.txt", 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if err := rem.SetMtime("/srv/test/sub/a.txt", mtime); err != nil {
		t.Fatalf("SetMtime: %v", err)
	}
	if err := rem.Rename("/srv/test/sub/a.txt", "/srv/test/sub/b.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "b.txt")); err != nil {
		t.Fatalf("rename did not land in this machine's directory: %v", err)
	}
	if err := rem.Remove("/srv/test/sub/b.txt"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

// Operands name paths the shell writes: /... on a POSIX shell and the remote,
// C:\... on a local Windows shell; both are taken as they stand.
func TestIsAbsShellPath(t *testing.T) {
	for _, p := range []string{"/srv/app", "C:\\Users\\me\\a.txt", "c:/tmp/x", `\\server\share\f`} {
		if !IsAbsShellPath(p) {
			t.Errorf("IsAbsShellPath(%q) = false", p)
		}
	}
	for _, p := range []string{"a.txt", "./a.txt", "../a.txt", "C:", "C:rel", "~", "/"} {
		want := p == "/"
		if got := IsAbsShellPath(p); got != want {
			t.Errorf("IsAbsShellPath(%q) = %v, want %v", p, got, want)
		}
	}
	if !HasTildePrefix("~") || !HasTildePrefix("~/a") || !HasTildePrefix(`~\a`) {
		t.Error("HasTildePrefix missed a ~ path")
	}
	if HasTildePrefix("~user/a") || HasTildePrefix("a~") {
		t.Error("HasTildePrefix matched what is not the home shorthand")
	}
}
