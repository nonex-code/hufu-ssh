package xfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAccs covers the remaining rows of issue #2 §10: the ones a scenario
// test would otherwise have spelled out one by one.

// #23 — SFTP not available: exit 3, and no fallback of any kind.
func TestAccSftpUnavailableIsExit3(t *testing.T) {
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	deps := &fakeDeps{remErr: errors.New("start sftp: subsystem request failed")}

	code, out := runXupFor(t, context.Background(), deps, src, "/srv/")
	if code != exitSFTP || !strings.Contains(out, "SFTP 不可用") {
		t.Fatalf("xup = %d %q", code, out)
	}
	code, out = runXdnFor(t, context.Background(), deps, "a.txt", dir+"/")
	if code != exitSFTP || !strings.Contains(out, "SFTP 不可用") {
		t.Fatalf("xdn = %d %q", code, out)
	}
	if strings.Contains(out, "rz") || strings.Contains(out, "sz") {
		t.Errorf("no fallback may even be mentioned: %q", out)
	}
}

// #24 — a read-only chroot (or a directory that refuses writes) stops the run
// with exit 3 instead of failing file after file.
func TestAccReadOnlyRemoteIsExit3(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/ro")
	rem.createErr["/ro/.a.txt.part"] = os.ErrPermission
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	b := writeLocalFile(t, dir, "b.txt", "b", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, a, b, "/ro/")
	if code != exitSFTP {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if !strings.Contains(out, "只读") {
		t.Errorf("no read-only message: %q", out)
	}
	if _, ok := rem.nodes["/ro/.b.txt.part"]; ok {
		t.Error("the second file was attempted after a read-only refusal")
	}
}

// #27 — the first of three files is missing: the rest still go, the summary
// counts the failure, exit 1.
func TestAccMissingSourceDoesNotStopTheRest(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	good := writeLocalFile(t, dir, "good.txt", "g", 0o644)
	missing := filepath.Join(dir, "missing.txt")
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, missing, good, "/srv/")
	if code != exitPartial {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/srv/good.txt"]; !ok || string(n.data) != "g" {
		t.Errorf("the good file did not go: %v", rem.nodes)
	}
	if !strings.Contains(out, "失败 1") || !strings.Contains(out, "已上传 1 项") {
		t.Errorf("summary: %q", out)
	}

	// The same on the download side: a missing remote source fails that item.
	rem2 := newFakeRemote()
	rem2.addFile("/home/ops/here.txt", "h", 0o644, time.Now())
	dl := t.TempDir()
	deps2 := &fakeDeps{rem: rem2, cwd: "/home/ops"}
	code, out = runXdnFor(t, context.Background(), deps2, "gone.txt", "here.txt", dl+"/")
	if code != exitPartial {
		t.Fatalf("xdn code = %d\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dl, "here.txt")); got != "h" {
		t.Errorf("here.txt = %q", got)
	}
}

// #19 — a name starting with a dash is written ./-weird.txt: the leading
// operand position is where options live, so the ./ is what makes it a path.
func TestAccDashFileNameNeedsDotSlash(t *testing.T) {
	if _, err := parseOptions([]string{"-weird.txt"}); err == nil {
		t.Fatal("-weird.txt in the option position must be refused as an unknown option")
	}
	o, err := parseOptions([]string{"./-weird.txt", "/srv/"})
	if err != nil || len(o.Operands) != 2 || o.Operands[0] != "./-weird.txt" {
		t.Fatalf("parsed %+v %v", o, err)
	}

	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "-weird.txt", "w", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	code, out := runXupFor(t, context.Background(), deps, src, "/srv/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/srv/-weird.txt"]; !ok || string(n.data) != "w" {
		t.Errorf("dash file = %+v", n)
	}
}

var _ = fmt.Sprintf // keep fmt available for future rows
