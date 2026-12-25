package xfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// ── fakes ───────────────────────────────────────────────────────────────────

type fnode struct {
	isDir   bool
	data    []byte
	mode    os.FileMode
	mtime   time.Time
	linkTo  string
	special bool
}

type fakeRemote struct {
	nodes     map[string]fnode
	home      string
	openErr   map[string]error
	openCount int
	onRead    func()

	// the write side (xup)
	createErr   map[string]error
	setMtimeErr error
	creates     int
	onWrite     func()
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{
		nodes:     map[string]fnode{"/": {isDir: true, mode: 0o755}},
		openErr:   map[string]error{},
		createErr: map[string]error{},
		home:      "/home/ops",
	}
}

func (r *fakeRemote) addFile(p string, data string, mode os.FileMode, mtime time.Time) {
	r.nodes[p] = fnode{data: []byte(data), mode: mode, mtime: mtime}
	// Make sure every parent directory exists.
	for d := path.Dir(p); d != "/" && d != "."; d = path.Dir(d) {
		if _, ok := r.nodes[d]; !ok {
			r.nodes[d] = fnode{isDir: true, mode: 0o755}
		}
	}
	if _, ok := r.nodes["/"]; !ok {
		r.nodes["/"] = fnode{isDir: true, mode: 0o755}
	}
}

func (r *fakeRemote) addDir(p string) {
	r.nodes[p] = fnode{isDir: true, mode: 0o755}
	for d := path.Dir(p); d != "/" && d != "."; d = path.Dir(d) {
		if _, ok := r.nodes[d]; !ok {
			r.nodes[d] = fnode{isDir: true, mode: 0o755}
		}
	}
}

func (r *fakeRemote) addLink(p, to string) {
	r.nodes[p] = fnode{linkTo: to}
}

func (r *fakeRemote) addSpecial(p string) {
	r.nodes[p] = fnode{special: true}
}

func (r *fakeRemote) Home() (string, error) { return r.home, nil }

func (r *fakeRemote) info(p string, name string) FileInfo {
	n := r.nodes[p]
	return FileInfo{
		Name: name, Size: int64(len(n.data)), Mode: n.mode, Mtime: n.mtime,
		IsDir: n.isDir, IsLink: n.linkTo != "", Special: n.special,
	}
}

func (r *fakeRemote) Lstat(p string) (FileInfo, error) {
	if _, ok := r.nodes[p]; !ok {
		return FileInfo{}, os.ErrNotExist
	}
	return r.info(p, path.Base(p)), nil
}

func (r *fakeRemote) Stat(p string) (FileInfo, error) {
	n, ok := r.nodes[p]
	if !ok {
		return FileInfo{}, os.ErrNotExist
	}
	if n.linkTo != "" {
		return r.Stat(n.linkTo)
	}
	return r.info(p, path.Base(p)), nil
}

func (r *fakeRemote) ReadDir(p string) ([]FileInfo, error) {
	if _, ok := r.nodes[p]; !ok {
		return nil, os.ErrNotExist
	}
	var out []FileInfo
	for k := range r.nodes {
		if k == p || path.Dir(k) != p {
			continue
		}
		out = append(out, r.info(k, path.Base(k)))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

func (r *fakeRemote) Open(p string) (io.ReadCloser, error) {
	r.openCount++
	if n, ok := r.nodes[p]; ok && n.linkTo != "" {
		return r.Open(n.linkTo)
	}
	if err, ok := r.openErr[p]; ok {
		return nil, err
	}
	n, ok := r.nodes[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &fakeReader{r: bytes.NewReader(n.data), onRead: r.onRead}, nil
}

func (r *fakeRemote) Close() error { return nil }

func (r *fakeRemote) Mkdir(p string) error {
	if _, ok := r.nodes[path.Dir(p)]; !ok {
		return os.ErrNotExist
	}
	r.nodes[p] = fnode{isDir: true, mode: 0o755}
	return nil
}

func (r *fakeRemote) MkdirAll(p string) error {
	for cur := p; cur != "/" && cur != "." && cur != ""; cur = path.Dir(cur) {
		if _, ok := r.nodes[cur]; !ok {
			r.nodes[cur] = fnode{isDir: true, mode: 0o755}
		}
	}
	if _, ok := r.nodes["/"]; !ok {
		r.nodes["/"] = fnode{isDir: true, mode: 0o755}
	}
	return nil
}

func (r *fakeRemote) Create(p string, mode os.FileMode) (io.WriteCloser, error) {
	r.creates++
	if err, ok := r.createErr[p]; ok {
		return nil, err
	}
	if _, ok := r.nodes[path.Dir(p)]; !ok {
		return nil, os.ErrNotExist
	}
	r.nodes[p] = fnode{mode: mode}
	return &fakeWriter{r: r, p: p}, nil
}

func (r *fakeRemote) Chmod(p string, mode os.FileMode) error {
	n, ok := r.nodes[p]
	if !ok {
		return os.ErrNotExist
	}
	n.mode = mode
	r.nodes[p] = n
	return nil
}

func (r *fakeRemote) Rename(oldPath, newPath string) error {
	n, ok := r.nodes[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	delete(r.nodes, oldPath)
	r.nodes[newPath] = n
	return nil
}

func (r *fakeRemote) Remove(p string) error {
	delete(r.nodes, p)
	return nil
}

func (r *fakeRemote) SetMtime(p string, mtime time.Time) error {
	if r.setMtimeErr != nil {
		return r.setMtimeErr
	}
	n, ok := r.nodes[p]
	if !ok {
		return os.ErrNotExist
	}
	n.mtime = mtime
	r.nodes[p] = n
	return nil
}

type fakeWriter struct {
	r  *fakeRemote
	p  string
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *fakeWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.r.onWrite != nil {
		w.r.onWrite()
	}
	return w.b.Write(p)
}

func (w *fakeWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.r.nodes[w.p]
	n.data = append([]byte(nil), w.b.Bytes()...)
	w.r.nodes[w.p] = n
	return nil
}
func (r *fakeRemote) RealPath(p string) (string, error) { return p, nil }

type fakeReader struct {
	r      *bytes.Reader
	onRead func()
}

func (f *fakeReader) Read(p []byte) (int, error) {
	if f.onRead != nil {
		f.onRead()
	}
	return f.r.Read(p)
}
func (f *fakeReader) Close() error { return nil }

type fakeDeps struct {
	rem      *fakeRemote
	remErr   error
	cwd      string
	cwdErr   error
	cwdAsked int

	conflictChoice func(dest string) (Choice, error)
	asked          []string

	confirm      bool
	confirmAsked []string

	savePath     string
	dirPath      string
	remoteChoice []string
	localChoice  []string
	dialogErr    error
	saveAsked    int
	dirAsked     int
	localAsked   int
}

func (d *fakeDeps) Remote() (Remote, error) {
	if d.remErr != nil {
		return nil, d.remErr
	}
	return d.rem, nil
}
func (d *fakeDeps) RemoteCwd() (string, error) {
	d.cwdAsked++
	if d.cwdErr != nil {
		return "", d.cwdErr
	}
	return d.cwd, nil
}
func (d *fakeDeps) AskConflict(target string) (Choice, error) {
	d.asked = append(d.asked, target)
	if d.conflictChoice != nil {
		return d.conflictChoice(target)
	}
	return ChoiceSkip, nil
}
func (d *fakeDeps) Confirm(text string) (bool, error) {
	d.confirmAsked = append(d.confirmAsked, text)
	return d.confirm, nil
}
func (d *fakeDeps) PickSave(defaultName string) (string, error) {
	d.saveAsked++
	if d.dialogErr != nil {
		return "", d.dialogErr
	}
	if d.savePath == "" {
		return "", ErrCanceled
	}
	return d.savePath, nil
}
func (d *fakeDeps) PickDir() (string, error) {
	d.dirAsked++
	if d.dialogErr != nil {
		return "", d.dialogErr
	}
	if d.dirPath == "" {
		return "", ErrCanceled
	}
	return d.dirPath, nil
}
func (d *fakeDeps) PickRemote(cwd string, entries []FileInfo) ([]string, error) {
	if d.dialogErr != nil {
		return nil, d.dialogErr
	}
	return d.remoteChoice, nil
}
func (d *fakeDeps) PickLocalFiles() ([]string, error) {
	d.localAsked++
	if d.dialogErr != nil {
		return nil, d.dialogErr
	}
	return d.localChoice, nil
}

type fakeTerm struct {
	mu  sync.Mutex
	out strings.Builder
}

func (t *fakeTerm) Cols() int { return 80 }
func (t *fakeTerm) Ask(context.Context, string) (byte, error) {
	return 0, errors.New("no ask in these tests")
}
func (t *fakeTerm) Feed(b []byte) { t.mu.Lock(); t.out.Write(b); t.mu.Unlock() }
func (t *fakeTerm) Send(b []byte) {}
func (t *fakeTerm) Text() string  { return "" }
func (t *fakeTerm) text() string  { t.mu.Lock(); defer t.mu.Unlock(); return t.out.String() }

// runXdnFor drives the handler the way the session does.
func runXdnFor(t *testing.T, ctx context.Context, deps Deps, args ...string) (int, string) {
	t.Helper()
	term := &fakeTerm{}
	inv := &termcmd.Invocation{Args: args, Term: term, Env: deps}
	code := Xdn{}.Run(ctx, inv)
	return code, term.text()
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

// ── tests ──────────────────────────────────────────────────────────────────

func TestXdnDownloadsFileIntoDirectoryWithNoDialogs(t *testing.T) {
	mt := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "hello", 0o640, mt)
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "~/a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	got := mustRead(t, filepath.Join(dir, "a.txt"))
	if got != "hello" {
		t.Fatalf("content = %q", got)
	}
	st, err := os.Stat(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if d := st.ModTime().Sub(mt); d < -time.Second || d > time.Second {
		t.Errorf("mtime not preserved: %v vs %v", st.ModTime(), mt)
	}
	if deps.saveAsked != 0 || deps.dirAsked != 0 || len(deps.asked) != 0 {
		t.Errorf("dialogs were opened: save=%d dir=%d asked=%v", deps.saveAsked, deps.dirAsked, deps.asked)
	}
	if deps.cwdAsked != 0 {
		t.Errorf("an absolute (home-expanded) path must not need the cwd: asked %d", deps.cwdAsked)
	}
	if !strings.Contains(out, "xdn: 已下载 1 项") {
		t.Errorf("no summary: %q", out)
	}
}

func TestXdnRenameToExplicitTarget(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "hello", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	target := filepath.Join(dir, "notes.txt")
	code, out := runXdnFor(t, context.Background(), deps, "a.txt", target)
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	if got := mustRead(t, target); got != "hello" {
		t.Fatalf("content = %q", got)
	}
}

func TestXdnRelativePathUsesRemoteCwd(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/logs/x.txt", "x", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "logs/x.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "x.txt")); got != "x" {
		t.Fatalf("content = %q", got)
	}
	if deps.cwdAsked != 1 {
		t.Errorf("cwd asked %d times, want 1", deps.cwdAsked)
	}

	// Without a cwd a relative path fails with exit 1 and says what to do.
	rem2 := newFakeRemote()
	rem2.addFile("/home/ops/x.txt", "x", 0o644, time.Now())
	deps2 := &fakeDeps{rem: rem2, cwdErr: errors.New("pwd failed")}
	code, out = runXdnFor(t, context.Background(), deps2, "x.txt", dir+"/")
	if code != exitPartial {
		t.Fatalf("without cwd code = %d, out:\n%s", code, out)
	}
	if !strings.Contains(out, "请用绝对路径") {
		t.Errorf("no hint: %q", out)
	}
}

func TestXdnAbsolutePathSkipsCwdProbe(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/srv/a.txt", "a", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwdErr: errors.New("must not be asked")}

	code, out := runXdnFor(t, context.Background(), deps, "/srv/a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	if deps.cwdAsked != 0 {
		t.Fatalf("cwd asked %d times for an absolute path", deps.cwdAsked)
	}
}

func TestXdnDirectoryIsRecursiveAndKeepsEmptyDirs(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/logs/a.txt", "a", 0o644, time.Now())
	rem.addFile("/home/ops/logs/sub/b.txt", "b", 0o644, time.Now())
	rem.addDir("/home/ops/logs/empty")
	rem.addLink("/home/ops/logs/link", "/home/ops/logs/a.txt")
	rem.addSpecial("/home/ops/logs/fifo")
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "logs", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "logs", "a.txt")); got != "a" {
		t.Errorf("a.txt = %q", got)
	}
	if got := mustRead(t, filepath.Join(dir, "logs", "sub", "b.txt")); got != "b" {
		t.Errorf("sub/b.txt = %q", got)
	}
	if st, err := os.Stat(filepath.Join(dir, "logs", "empty")); err != nil || !st.IsDir() {
		t.Errorf("empty dir not kept: %v %v", st, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "logs", "link")); err == nil {
		t.Error("a symlink inside the tree must not be transferred")
	}
	if !strings.Contains(out, "符号链接，已跳过") || !strings.Contains(out, "特殊文件，已跳过") {
		t.Errorf("warnings missing:\n%s", out)
	}
	if !strings.Contains(out, "跳过 2") {
		t.Errorf("skipped count missing: %q", out)
	}
}

func TestXdnExplicitSymlinkSourceIsFollowed(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "content", 0o644, time.Now())
	rem.addLink("/home/ops/cur", "/home/ops/a.txt")
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "cur", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d, out:\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "cur")); got != "content" {
		t.Fatalf("content = %q", got)
	}
}

func TestXdnConflictFlags(t *testing.T) {
	newRemote := func() *fakeRemote {
		rem := newFakeRemote()
		rem.addFile("/home/ops/a.txt", "new", 0o600, time.Now())
		return rem
	}
	setup := func(t *testing.T) (string, string) {
		dir := t.TempDir()
		existing := filepath.Join(dir, "a.txt")
		if err := os.WriteFile(existing, []byte("old"), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(existing, 0o640); err != nil {
			t.Fatal(err)
		}
		return dir, existing
	}

	// -f overwrites, and the overwritten file keeps its own mode.
	dir, existing := setup(t)
	deps := &fakeDeps{rem: newRemote(), cwd: "/home/ops"}
	code, out := runXdnFor(t, context.Background(), deps, "-f", "a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("-f code = %d\n%s", code, out)
	}
	if got := mustRead(t, existing); got != "new" {
		t.Errorf("-f content = %q", got)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(existing); st.Mode().Perm() != 0o640 {
			t.Errorf("-f clobbered the mode: %v", st.Mode().Perm())
		}
	}
	if len(deps.asked) != 0 {
		t.Errorf("-f asked: %v", deps.asked)
	}

	// -n skips and does not count as a failure.
	dir, existing = setup(t)
	deps = &fakeDeps{rem: newRemote(), cwd: "/home/ops"}
	code, out = runXdnFor(t, context.Background(), deps, "-n", "a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("-n code = %d\n%s", code, out)
	}
	if got := mustRead(t, existing); got != "old" {
		t.Errorf("-n content = %q", got)
	}
	if !strings.Contains(out, "跳过 1") {
		t.Errorf("-n summary: %q", out)
	}

	// -b renames out of the way.
	dir, existing = setup(t)
	deps = &fakeDeps{rem: newRemote(), cwd: "/home/ops"}
	code, out = runXdnFor(t, context.Background(), deps, "-b", "a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("-b code = %d\n%s", code, out)
	}
	if got := mustRead(t, existing); got != "old" {
		t.Errorf("-b touched the existing file: %q", got)
	}
	if got := mustRead(t, filepath.Join(dir, "a.1.txt")); got != "new" {
		t.Errorf("-b renamed content = %q", got)
	}

	// No flag: the human is asked, once per target.
	dir, existing = setup(t)
	deps = &fakeDeps{rem: newRemote(), cwd: "/home/ops", conflictChoice: func(string) (Choice, error) {
		return ChoiceOverwrite, nil
	}}
	code, out = runXdnFor(t, context.Background(), deps, "a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("ask code = %d\n%s", code, out)
	}
	if len(deps.asked) != 1 || deps.asked[0] != existing {
		t.Errorf("asked about %v, want [%s]", deps.asked, existing)
	}
	if got := mustRead(t, existing); got != "new" {
		t.Errorf("ask overwrite content = %q", got)
	}

	// Answering c cancels the whole thing.
	dir, existing = setup(t)
	deps = &fakeDeps{rem: newRemote(), cwd: "/home/ops", conflictChoice: func(string) (Choice, error) {
		return ChoiceCancel, nil
	}}
	code, out = runXdnFor(t, context.Background(), deps, "a.txt", dir+"/")
	if code != exitCancel {
		t.Fatalf("cancel code = %d\n%s", code, out)
	}
	if got := mustRead(t, existing); got != "old" {
		t.Errorf("cancel touched the file: %q", got)
	}
}

func TestXdnWildcardExpandsRemotely(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.log", "a", 0o644, time.Now())
	rem.addFile("/home/ops/b.log", "b", 0o644, time.Now())
	rem.addFile("/home/ops/c.txt", "c", 0o644, time.Now())
	rem.addFile("/home/ops/.hidden.log", "h", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, context.Background(), deps, "*.log", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if len(names) != 2 || names[0] != "a.log" || names[1] != "b.log" {
		t.Fatalf("downloaded %v, want a.log b.log", names)
	}

	// No match is an error (exit 1), not a silent nothing.
	code, out = runXdnFor(t, context.Background(), deps, "*.none", dir+"/")
	if code != exitPartial {
		t.Fatalf("no match code = %d\n%s", code, out)
	}
	if !strings.Contains(out, "没有匹配的远程文件") {
		t.Errorf("message: %q", out)
	}
}

func TestXdnRefusesVariablesAndBraces(t *testing.T) {
	rem := newFakeRemote()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	dir := t.TempDir()

	term := &fakeTerm{}
	inv := &termcmd.Invocation{Args: []string{"$HOME/a.txt", dir + "/"}, Term: term, Env: deps, Dollar: true}
	if code := (Xdn{}).Run(context.Background(), inv); code != exitUsage {
		t.Fatalf("dollar code = %d", code)
	}
	if !strings.Contains(term.text(), "不支持变量/花括号展开") {
		t.Errorf("dollar message: %q", term.text())
	}

	term = &fakeTerm{}
	inv = &termcmd.Invocation{Args: []string{"{a,b}", dir + "/"}, Term: term, Env: deps, Brace: true}
	if code := (Xdn{}).Run(context.Background(), inv); code != exitUsage {
		t.Fatalf("brace code = %d", code)
	}

	// A $ in an operand is refused even when it was quoted (§10 case 17).
	term = &fakeTerm{}
	inv = &termcmd.Invocation{Args: []string{"$HOME/a.txt", dir + "/"}, Term: term, Env: deps, Dollar: true}
	if code := (Xdn{}).Run(context.Background(), inv); code != exitUsage || !strings.Contains(term.text(), "不支持变量/花括号展开") {
		t.Fatalf("quoted dollar = %d %q", code, term.text())
	}
	_ = deps
}

func TestXdnUsageErrors(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	rem.addFile("/home/ops/b.txt", "b", 0o644, time.Now())
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	dir := t.TempDir()

	// -h prints usage, exit 0.
	if code, out := runXdnFor(t, context.Background(), deps, "-h"); code != exitOK || !strings.Contains(out, "用法：xdn") {
		t.Errorf("-h = %d %q", code, out)
	}
	// Unknown option.
	if code, _ := runXdnFor(t, context.Background(), deps, "-x"); code != exitUsage {
		t.Errorf("-x code = %d", code)
	}
	// Multiple sources need a directory target.
	if code, out := runXdnFor(t, context.Background(), deps, "a.txt", "b.txt", filepath.Join(dir, "nope")); code != exitUsage {
		t.Errorf("multi-source code = %d\n%s", code, out)
	} else if !strings.Contains(out, "不是目录") {
		t.Errorf("message: %q", out)
	}
}

func TestXdnDedupesRepeatedSources(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	dir := t.TempDir()

	code, out := runXdnFor(t, context.Background(), deps, "a.txt", "a.txt", dir+"/")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if !strings.Contains(out, "重复") {
		t.Errorf("no dedupe warning: %q", out)
	}
	if !strings.Contains(out, "已下载 1 项") {
		t.Errorf("downloaded twice: %q", out)
	}
}

func TestXdnWholeHomeAsksFirst(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	dir := t.TempDir()

	// Declined: nothing moves, exit 130.
	deps := &fakeDeps{rem: rem, cwd: "/home/ops", confirm: false}
	code, out := runXdnFor(t, context.Background(), deps, "~", dir+"/")
	if code != exitCancel {
		t.Fatalf("declined code = %d\n%s", code, out)
	}
	if len(deps.confirmAsked) != 1 {
		t.Fatalf("confirm asked %d times", len(deps.confirmAsked))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("declined but wrote %v", entries)
	}

	// Accepted: it goes through.
	deps = &fakeDeps{rem: rem, cwd: "/home/ops", confirm: true}
	code, out = runXdnFor(t, context.Background(), deps, "~", dir+"/")
	if code != exitOK {
		t.Fatalf("accepted code = %d\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "ops", "a.txt")); got != "a" {
		t.Fatalf("content = %q", got)
	}
}

func TestXdnTransportErrorAbortsTheRest(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	rem.addFile("/home/ops/b.txt", "b", 0o644, time.Now())
	rem.addFile("/home/ops/c.txt", "c", 0o644, time.Now())
	rem.openErr["/home/ops/b.txt"] = io.ErrUnexpectedEOF
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}
	dir := t.TempDir()

	code, out := runXdnFor(t, context.Background(), deps, "a.txt", "b.txt", "c.txt", dir+"/")
	if code != exitSFTP {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "c.txt")); err == nil {
		t.Error("c.txt was attempted after the transport died")
	}
	if got := mustRead(t, filepath.Join(dir, "a.txt")); got != "a" {
		t.Errorf("a.txt = %q", got)
	}
	if !strings.Contains(out, "连接已中断") {
		t.Errorf("summary: %q", out)
	}
}

func TestXdnCancelRemovesThePartFile(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/big.bin", strings.Repeat("x", 1<<16), 0o644, time.Now())
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	rem.onRead = cancel // cancel as soon as the first chunk is read
	deps := &fakeDeps{rem: rem, cwd: "/home/ops"}

	code, out := runXdnFor(t, ctx, deps, "big.bin", dir+"/")
	if code != exitCancel {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("target or part left behind: %v", entries)
	}
}

func TestXdnBareCommandUsesDialogs(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	dir := t.TempDir()

	deps := &fakeDeps{rem: rem, cwd: "/home/ops", remoteChoice: []string{"a.txt"}, dirPath: dir}
	code, out := runXdnFor(t, context.Background(), deps)
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if got := mustRead(t, filepath.Join(dir, "a.txt")); got != "a" {
		t.Fatalf("content = %q", got)
	}
	if deps.dirAsked != 1 {
		t.Errorf("dir dialog asked %d times", deps.dirAsked)
	}

	// A dismissed dialog transfers nothing and exits 130.
	deps = &fakeDeps{rem: rem, cwd: "/home/ops", remoteChoice: nil}
	code, out = runXdnFor(t, context.Background(), deps)
	if code != exitCancel {
		t.Fatalf("dismissed code = %d\n%s", code, out)
	}
}

func TestXdnSingleFileWithoutTargetAsksToSave(t *testing.T) {
	rem := newFakeRemote()
	rem.addFile("/home/ops/a.txt", "a", 0o644, time.Now())
	dir := t.TempDir()
	deps := &fakeDeps{rem: rem, cwd: "/home/ops", savePath: filepath.Join(dir, "picked.txt")}

	code, out := runXdnFor(t, context.Background(), deps, "a.txt")
	if code != exitOK {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if deps.saveAsked != 1 {
		t.Errorf("save dialog asked %d times", deps.saveAsked)
	}
	if got := mustRead(t, filepath.Join(dir, "picked.txt")); got != "a" {
		t.Fatalf("content = %q", got)
	}
}
