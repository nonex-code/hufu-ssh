package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stageTree writes a tiny staging directory whose files carry mtimes of their
// own: packing it twice — with different file times, as two builds minutes
// apart would — has to give the same bytes.
func stageTree(t *testing.T, when time.Time) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]struct {
		body string
		mode os.FileMode
	}{
		"hufu-ssh":  {"binary", 0o755},
		"README.md": {"# readme\n", 0o644},
	}
	for name, f := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(f.body), f.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestArchiveTimeTakesSourceDateEpoch(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	if got := archiveTime(); got.Unix() != 1700000000 {
		t.Fatalf("archiveTime = %v, want unix 1700000000", got)
	}
}

// The acceptance for the reproducible build: the same commit packed twice has
// the same sha256, whatever the files' mtimes are.
func TestTarGzIsReproducible(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	first := stageTree(t, time.Now().Add(-3*time.Hour))
	second := stageTree(t, time.Now())
	a := filepath.Join(t.TempDir(), "a.tar.gz")
	b := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := writeTarGz(first, a); err != nil {
		t.Fatal(err)
	}
	if err := writeTarGz(second, b); err != nil {
		t.Fatal(err)
	}
	ab, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ab, bb) {
		t.Fatalf("two tar.gz archives of the same tree differ (%d vs %d bytes)", len(ab), len(bb))
	}
}

func TestZipIsReproducible(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	first := stageTree(t, time.Now().Add(-3*time.Hour))
	second := stageTree(t, time.Now())
	a := filepath.Join(t.TempDir(), "a.zip")
	b := filepath.Join(t.TempDir(), "b.zip")
	if err := writeZip(first, a); err != nil {
		t.Fatal(err)
	}
	if err := writeZip(second, b); err != nil {
		t.Fatal(err)
	}
	ab, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ab, bb) {
		t.Fatalf("two zip archives of the same tree differ (%d vs %d bytes)", len(ab), len(bb))
	}
}
