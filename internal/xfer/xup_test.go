package xfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

func runXupFor(t *testing.T, ctx context.Context, deps Deps, args ...string) (int, string) {
	t.Helper()
	term := &fakeTerm{}
	inv := &termcmd.Invocation{Args: args, Term: term, Env: deps}
	code := Xup{}.Run(ctx, inv)
	return code, term.text()
}

// writeLocalFile puts a file on the local side and returns its path.
func writeLocalFile(t *testing.T, dir, name, data string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestXupUploadsFileIntoRemoteDir(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv/app")
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "hello", 0o640)
	mt := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(src, mt, mt); err != nil {
		t.Fatal(err)
	}
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, src, "/srv/app/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	n, ok := rem.nodes["/srv/app/a.txt"]
	if !ok {
		t.Fatalf("nothing uploaded: %v", rem.nodes)
	}
	if string(n.data) != "hello" {
		t.Errorf("data = %q", n.data)
	}
	st, _ := os.Stat(src)
	if want := newFileMode(st.Mode().Perm()); n.mode != want {
		t.Errorf("mode = %v, want %v", n.mode, want)
	}
	if n.mtime.IsZero() {
		t.Error("mtime not set on the remote file")
	}
	// Nothing of the .part may be left behind.
	if _, ok := rem.nodes["/srv/app/.a.txt.part"]; ok {
		t.Error("the .part file was left behind")
	}
	if deps.cwdAsked != 0 {
		t.Errorf("an absolute target must not probe the cwd: %d", deps.cwdAsked)
	}
	if !strings.Contains(out, "xup: 已上传 1 项") {
		t.Errorf("summary: %q", out)
	}
}

func TestXupDefaultsToRemoteCwd(t *testing.T) {
	rem := newFakeRemote()
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "x", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, src)
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/home/ops/a.txt"]; !ok || string(n.data) != "x" {
		t.Fatalf("uploaded to the wrong place: %v", rem.nodes)
	}

	// Without a cwd, the item fails with the hint to use an absolute path.
	rem2 := newFakeRemote()
	deps2 := &fakeDeps{rem: rem2, cwdErr: errors.New("pwd failed")}
	code, out = runXupFor(t, context.Background(), deps2, src)
	if code != exitPartial || !strings.Contains(out, "请用绝对路径") {
		t.Fatalf("without cwd = %d %q", code, out)
	}
}

func TestXupRenameToExplicitTarget(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/tmp")
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "hello", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, src, "/tmp/x.txt")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/tmp/x.txt"]; !ok || string(n.data) != "hello" {
		t.Fatalf("rename upload failed: %v", rem.nodes)
	}
}

func TestXupMultiSourceNeedsADirectoryTarget(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/tmp")
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	b := writeLocalFile(t, dir, "b.log", "b", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	// Into a directory: fine.
	code, out := runXupFor(t, context.Background(), deps, a, b, "/tmp/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/tmp/a.txt"]; !ok {
		t.Errorf("a.txt missing: %v", rem.nodes)
	}
	if _, ok := rem.nodes["/tmp/b.log"]; !ok {
		t.Errorf("b.log missing")
	}

	// Into something that is not a directory: refused.
	code, out = runXupFor(t, context.Background(), deps, a, b, "/tmp/nope.txt")
	if code != exitUsage || !strings.Contains(out, "不是目录") {
		t.Fatalf("multi-source to a file = %d %q", code, out)
	}
}

func TestXupDirectoryIsRecursiveAndMerges(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/opt/dst/keep.txt", "stays", 0o644, time.Now()) // must survive the merge
	dir := t.TempDir()
	writeLocalFile(t, dir, "src/a.txt", "a", 0o644)
	writeLocalFile(t, dir, "src/sub/b.txt", "b", 0o644)
	if err := os.MkdirAll(filepath.Join(dir, "src", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, filepath.Join(dir, "src"), "/opt/dst/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/opt/dst/src/a.txt"]; !ok || string(n.data) != "a" {
		t.Errorf("a.txt = %+v", n)
	}
	if n, ok := rem.nodes["/opt/dst/src/sub/b.txt"]; !ok || string(n.data) != "b" {
		t.Errorf("sub/b.txt = %+v", n)
	}
	if n, ok := rem.nodes["/opt/dst/src/empty"]; !ok || !n.isDir {
		t.Error("the empty directory was not kept")
	}
	if n, ok := rem.nodes["/opt/dst/keep.txt"]; !ok || string(n.data) != "stays" {
		t.Error("merging deleted an existing remote file")
	}
}

func TestXupSymlinksInsideATreeAreSkippedAndAnExplicitOneIsFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "tree/a.txt", "a", 0o644)
	if err := os.Symlink(a, filepath.Join(dir, "tree", "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	// Inside a tree: skipped with a warning.
	code, out := runXupFor(t, context.Background(), deps, filepath.Join(dir, "tree"), "/srv/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/tree/link"]; ok {
		t.Error("a symlink inside the tree was uploaded")
	}
	if !strings.Contains(out, "符号链接，已跳过") || !strings.Contains(out, "跳过 1") {
		t.Errorf("warning missing: %q", out)
	}

	// As an explicit source: followed, content uploaded.
	code, out = runXupFor(t, context.Background(), deps, filepath.Join(dir, "tree", "link"), "/srv/")
	if code != exitOK {
		t.Fatalf("explicit link code = %d\n%s", code, out)
	}
	if n, ok := rem.nodes["/srv/link"]; !ok || string(n.data) != "a" {
		t.Errorf("explicit link content = %+v", n)
	}
}

func TestXupConflictFlags(t *testing.T) {
	newRemote := func() *fakeRemote {
		rem := newFakeRemote()
		rem.addFile("/srv/a.txt", "old", 0o644, time.Now())
		return rem
	}
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "new", 0o600)

	// -f overwrites and keeps the remote file's own mode.
	rem := newRemote()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	code, out := runXupFor(t, context.Background(), deps, "-f", src, "/srv/")
	if code != exitOK {
		t.Fatalf("-f code = %d\n%s", code, out)
	}
	if n := rem.nodes["/srv/a.txt"]; string(n.data) != "new" {
		t.Errorf("-f content = %q", n.data)
	}
	if n := rem.nodes["/srv/a.txt"]; n.mode != 0o644 {
		t.Errorf("-f clobbered the remote mode: %v", n.mode)
	}
	if len(deps.asked) != 0 {
		t.Errorf("-f asked: %v", deps.asked)
	}

	// -n skips.
	rem = newRemote()
	deps = &fakeDeps{rem: rem, cwd: "/home/ops"}
	code, out = runXupFor(t, context.Background(), deps, "-n", src, "/srv/")
	if code != exitOK || !strings.Contains(out, "跳过 1") {
		t.Fatalf("-n = %d %q", code, out)
	}
	if n := rem.nodes["/srv/a.txt"]; string(n.data) != "old" {
		t.Errorf("-n overwrote: %q", n.data)
	}

	// -b renames out of the way.
	rem = newRemote()
	deps = &fakeDeps{rem: rem, cwd: "/home/ops"}
	code, out = runXupFor(t, context.Background(), deps, "-b", src, "/srv/")
	if code != exitOK {
		t.Fatalf("-b code = %d\n%s", code, out)
	}
	if n := rem.nodes["/srv/a.txt"]; string(n.data) != "old" {
		t.Errorf("-b touched the existing file: %q", n.data)
	}
	if n := rem.nodes["/srv/a.1.txt"]; string(n.data) != "new" {
		t.Errorf("-b renamed upload = %q", n.data)
	}

	// No flag: asked once per target, here answered with overwrite.
	rem = newRemote()
	deps = &fakeDeps{rem: rem, cwd: "/home/ops", conflictChoice: func(string) (Choice, error) {
		return ChoiceOverwrite, nil
	}}
	code, out = runXupFor(t, context.Background(), deps, src, "/srv/")
	if code != exitOK || len(deps.asked) != 1 {
		t.Fatalf("ask = %d asked %v\n%s", code, deps.asked, out)
	}
	if n := rem.nodes["/srv/a.txt"]; string(n.data) != "new" {
		t.Errorf("ask overwrite = %q", n.data)
	}
}

func TestXupWildcardExpandsLocally(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	writeLocalFile(t, dir, "logs/a.log", "a", 0o644)
	writeLocalFile(t, dir, "logs/b.log", "b", 0o644)
	writeLocalFile(t, dir, "logs/c.txt", "c", 0o644)
	writeLocalFile(t, dir, "logs/.hidden.log", "h", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, filepath.Join(dir, "logs", "*.log"), "/srv/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/a.log"]; !ok {
		t.Error("a.log missing")
	}
	if _, ok := rem.nodes["/srv/b.log"]; !ok {
		t.Error("b.log missing")
	}
	if _, ok := rem.nodes["/srv/c.txt"]; ok {
		t.Error("c.txt should not match *.log")
	}
	if _, ok := rem.nodes["/srv/.hidden.log"]; ok {
		t.Error("a hidden file must not match *.log")
	}

	// No match is an error.
	code, out = runXupFor(t, context.Background(), deps, filepath.Join(dir, "logs", "*.none"), "/srv/")
	if code != exitPartial || !strings.Contains(out, "没有匹配的本地文件") {
		t.Fatalf("no match = %d %q", code, out)
	}
}

func TestXupCancelRemovesTheRemotePart(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "big.bin", strings.Repeat("x", 1<<16), 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	rem.onWrite = cancel
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, ctx, deps, src, "/srv/")
	if code != exitCancel {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/big.bin"]; ok {
		t.Error("the target exists after a cancel")
	}
	if _, ok := rem.nodes["/srv/.big.bin.part"]; ok {
		t.Error("the .part was left behind after a cancel")
	}
}

func TestXupTransportErrorAbortsTheRest(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv")
	rem.createErr["/srv/.b.txt.part"] = io.ErrUnexpectedEOF
	dir := t.TempDir()
	a := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	b := writeLocalFile(t, dir, "b.txt", "b", 0o644)
	c := writeLocalFile(t, dir, "c.txt", "c", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, a, b, c, "/srv/")
	if code != exitSFTP {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/c.txt"]; ok {
		t.Error("c.txt was attempted after the transport died")
	}
	if !strings.Contains(out, "连接已中断") {
		t.Errorf("summary: %q", out)
	}
}

func TestXupDedupesAndRefusesVariables(t *testing.T) {
	rem := newFakeRemote()
	rem.addDir("/srv")
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "a.txt", "a", 0o644)
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXupFor(t, context.Background(), deps, src, src, "/srv/")
	if code != exitOK || !strings.Contains(out, "重复") || !strings.Contains(out, "已上传 1 项") {
		t.Fatalf("dedupe = %d %q", code, out)
	}

	term := &fakeTerm{}
	inv := &termcmd.Invocation{Args: []string{"$HOME/a.txt", "/srv/"}, Term: term, Env: deps, Dollar: true}
	if code := (Xup{}).Run(context.Background(), inv); code != exitUsage {
		t.Fatalf("dollar code = %d", code)
	}
	if !strings.Contains(term.text(), "不支持变量/花括号展开") {
		t.Errorf("dollar message: %q", term.text())
	}

	if code, out := runXupFor(t, context.Background(), deps, "-h"); code != exitOK || !strings.Contains(out, "用法：xup") {
		t.Errorf("-h = %d %q", code, out)
	}
	if code, _ := runXupFor(t, context.Background(), deps, "-z"); code != exitUsage {
		t.Errorf("-z code = %d", code)
	}
}

func TestXupNoArgsUsesTheLocalPicker(t *testing.T) {
	rem := newFakeRemote()
	dir := t.TempDir()
	src := writeLocalFile(t, dir, "picked.txt", "p", 0o644)

	deps := &fakeDeps{rem: rem, cwd: "/home/ops", localChoice: []string{src}}
	code, out := runXupFor(t, context.Background(), deps)
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if deps.localAsked != 1 {
		t.Errorf("picker asked %d times", deps.localAsked)
	}
	if n, ok := rem.nodes["/home/ops/picked.txt"]; !ok || string(n.data) != "p" {
		t.Fatalf("picked file not uploaded: %v", rem.nodes)
	}

	// A dismissed picker uploads nothing.
	deps = &fakeDeps{rem: rem, cwd: "/home/ops", localChoice: nil}
	code, _ = runXupFor(t, context.Background(), deps)
	if code != exitCancel {
		t.Fatalf("dismissed picker code = %d", code)
	}
}

func TestXupWholeHomeAsksFirst(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, home, "a.txt", "a", 0o644)
	rem := newFakeRemote()
	rem.addDir("/srv")

	deps := &fakeDeps{rem: rem, cwd: "/home/ops", confirm: false}
	code, out := runXupFor(t, context.Background(), deps, home, "/srv/")
	if code != exitCancel {
		t.Fatalf("declined code = %d\n%s", code, out)
	}
	if len(deps.confirmAsked) != 1 {
		t.Fatalf("confirm asked %d times", len(deps.confirmAsked))
	}
	if _, ok := rem.nodes["/srv/"+filepath.Base(home)+"/a.txt"]; ok {
		t.Error("declined but uploaded anyway")
	}

	deps = &fakeDeps{rem: rem, cwd: "/home/ops", confirm: true}
	code, out = runXupFor(t, context.Background(), deps, home, "/srv/")
	if code != exitOK {
		t.Fatalf("accepted code = %d\n%s", code, out)
	}
	if _, ok := rem.nodes["/srv/"+filepath.Base(home)+"/a.txt"]; !ok {
		t.Errorf("accepted but missing: %v", rem.nodes)
	}
}
