package xfer

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// The conflict rename works on the file name: a directory whose own name
// carries a dot must not have the ".1" inserted into it.
func TestXdnConflictRenameInADottedDirectory(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/noext", "new", 0o644, time.Now())
	dir := filepath.Join(t.TempDir(), "dir.with.dot")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noext"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "-b", "noext", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "noext.1")); got != "new" {
		t.Fatalf("renamed file = %q (the directory name has been corrupted?)", got)
	}
	if got := mustRead(t, filepath.Join(dir, "noext")); got != "old" {
		t.Errorf("the existing file was touched: %q", got)
	}
	// Nothing may have been created beside the directory.
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 1 || entries[0].Name() != "dir.with.dot" {
		t.Errorf("a stray entry appeared: %v", entries)
	}
}

func TestIsWholeRoot(t *testing.T) {
	if !isWholeRoot(string(os.PathSeparator)) {
		t.Errorf("%q must count as a whole root", string(os.PathSeparator))
	}
	if runtime.GOOS == "windows" {
		if !isWholeRoot(`C:\`) {
			t.Error(`C:\ must count as a whole root`)
		}
		if isWholeRoot(`C:\Users`) {
			t.Error(`C:\Users is not a root`)
		}
	}
	if isWholeRoot(t.TempDir()) {
		t.Error("a temp directory is not a root")
	}
}
