package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeRelease writes a directory holding the named archives plus a
// SHA256SUMS.txt over them. verifyRelease only reads names and hashes, so the
// content of an archive only has to be distinct per name.
func makeRelease(t *testing.T, names []string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSumsOver(t, dir, names)
	return dir
}

// writeSumsOver (re)writes SHA256SUMS.txt for the archives that exist in dir.
func writeSumsOver(t *testing.T, dir string, names []string) {
	t.Helper()
	var b strings.Builder
	for _, n := range names {
		sum, err := fileSHA256(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(sum + "  " + n + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, sumsFile), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The happy path: the six platforms of releasePlatforms plus SHA256SUMS.txt.
func TestVerifyReleaseAcceptsAFullMatrix(t *testing.T) {
	names := expectedArchives("0.4.0")
	if len(names) != len(releasePlatforms) {
		t.Fatalf("expectedArchives returned %d names for %d platforms", len(names), len(releasePlatforms))
	}
	dir := makeRelease(t, names)
	if err := verifyRelease(dir, "0.4.0"); err != nil {
		t.Fatalf("verifyRelease on a complete release: %v", err)
	}
}

// The release that got away: v0.3.1 shipped four archives while the workflow
// declared six. The gate has to fail on exactly that directory.
func TestVerifyReleaseRejectsTheFourArchiveRelease(t *testing.T) {
	four := []string{
		archiveName("0.3.1", "darwin", "arm64"),
		archiveName("0.3.1", "linux", "amd64"),
		archiveName("0.3.1", "linux", "arm64"),
		archiveName("0.3.1", "windows", "amd64"),
	}
	dir := makeRelease(t, four)
	err := verifyRelease(dir, "0.3.1")
	if err == nil {
		t.Fatal("verifyRelease accepted a release with four of six archives")
	}
	for _, want := range []string{
		"missing 2 of 6 archives",
		archiveName("0.3.1", "darwin", "amd64"),
		archiveName("0.3.1", "windows", "arm64"),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q:\n%v", want, err)
		}
	}
}

// The version in the tag decides the names: a directory built for another
// version must not pass.
func TestVerifyReleaseRejectsAnotherVersion(t *testing.T) {
	dir := makeRelease(t, expectedArchives("0.4.0"))
	if err := verifyRelease(dir, "0.4.1"); err == nil {
		t.Fatal("verifyRelease accepted archives of 0.4.0 as 0.4.1")
	}
}

func TestVerifyReleaseRejectsStrayFiles(t *testing.T) {
	dir := makeRelease(t, expectedArchives("0.4.0"))
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := verifyRelease(dir, "0.4.0")
	if err == nil || !strings.Contains(err.Error(), "unexpected file(s)") {
		t.Fatalf("a stray file must fail the gate, got: %v", err)
	}
}

func TestVerifyReleaseRejectsMissingSumsFile(t *testing.T) {
	dir := makeRelease(t, expectedArchives("0.4.0"))
	if err := os.Remove(filepath.Join(dir, sumsFile)); err != nil {
		t.Fatal(err)
	}
	err := verifyRelease(dir, "0.4.0")
	if err == nil || !strings.Contains(err.Error(), sumsFile+" is missing") {
		t.Fatalf("a missing manifest must fail the gate, got: %v", err)
	}
}

func TestVerifyReleaseRejectsSumsMissingALine(t *testing.T) {
	names := expectedArchives("0.4.0")
	dir := makeRelease(t, names)
	// Every archive exists but the manifest says nothing about the last one.
	writeSumsOver(t, dir, names[:len(names)-1])
	err := verifyRelease(dir, "0.4.0")
	if err == nil || !strings.Contains(err.Error(), "has no line for "+names[len(names)-1]) {
		t.Fatalf("a manifest without a line must fail the gate, got: %v", err)
	}
}

func TestVerifyReleaseRejectsAWrongHash(t *testing.T) {
	names := expectedArchives("0.4.0")
	dir := makeRelease(t, names)
	// Rewrite one archive after the manifest was taken: the hash no longer
	// matches what is on disk.
	if err := os.WriteFile(filepath.Join(dir, names[0]), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := verifyRelease(dir, "0.4.0")
	if err == nil || !strings.Contains(err.Error(), "the file hashes to") {
		t.Fatalf("a stale manifest must fail the gate, got: %v", err)
	}
}

// A manifest nobody can parse is a failure, not a skip.
func TestVerifyReleaseRejectsAMalformedSumsLine(t *testing.T) {
	dir := makeRelease(t, expectedArchives("0.4.0"))
	f, err := os.OpenFile(filepath.Join(dir, sumsFile), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("this is not a checksum line\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	err = verifyRelease(dir, "0.4.0")
	if err == nil || !strings.Contains(err.Error(), "want a sha256 and a name") {
		t.Fatalf("a malformed manifest line must fail the gate, got: %v", err)
	}
}

// A leading v is what a tag looks like; verify accepts either form.
func TestExpectedArchivesStripsTheTagPrefix(t *testing.T) {
	withV := expectedArchives("v0.4.0")
	without := expectedArchives("0.4.0")
	if len(withV) != len(without) {
		t.Fatalf("v-prefix changed the count: %d vs %d", len(withV), len(without))
	}
	for i := range withV {
		if withV[i] != without[i] {
			t.Fatalf("v-prefix changed a name: %q vs %q", withV[i], without[i])
		}
	}
}
