package mdview

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// ── fakes ──────────────────────────────────────────────────────────────────

// fakeRemote is the remote side the handler reads: an in-memory file tree
// and the paths it was asked to open.
type fakeRemote struct {
	files  map[string]string
	dirs   map[string]bool
	home   string
	opened []string
	closed int
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{
		files: map[string]string{},
		dirs:  map[string]bool{"/": true},
		home:  "/home/ops",
	}
}

func (r *fakeRemote) addFile(p, data string) {
	r.files[p] = data
	for d := path.Dir(p); d != "/" && d != "."; d = path.Dir(d) {
		r.dirs[d] = true
	}
}

func (r *fakeRemote) addDir(p string) {
	r.dirs[p] = true
	for d := path.Dir(p); d != "/" && d != "."; d = path.Dir(d) {
		r.dirs[d] = true
	}
}

func (r *fakeRemote) Home() (string, error) { return r.home, nil }

func (r *fakeRemote) Stat(p string) (xfer.FileInfo, error) {
	if r.dirs[p] {
		return xfer.FileInfo{Name: path.Base(p), IsDir: true}, nil
	}
	if data, ok := r.files[p]; ok {
		return xfer.FileInfo{Name: path.Base(p), Size: int64(len(data))}, nil
	}
	return xfer.FileInfo{}, &os.PathError{Op: "stat", Path: p, Err: os.ErrNotExist}
}

func (r *fakeRemote) Lstat(p string) (xfer.FileInfo, error) { return r.Stat(p) }

func (r *fakeRemote) ReadDir(p string) ([]xfer.FileInfo, error) { return nil, nil }

func (r *fakeRemote) Open(p string) (io.ReadCloser, error) {
	data, ok := r.files[p]
	if !ok {
		return nil, &os.PathError{Op: "open", Path: p, Err: os.ErrNotExist}
	}
	r.opened = append(r.opened, p)
	return io.NopCloser(strings.NewReader(data)), nil
}

func (r *fakeRemote) Create(string, os.FileMode) (io.WriteCloser, error) {
	return nil, errors.New("mdview never writes")
}
func (r *fakeRemote) Mkdir(string) error              { return errors.New("mdview never writes") }
func (r *fakeRemote) MkdirAll(string) error           { return errors.New("mdview never writes") }
func (r *fakeRemote) Chmod(string, os.FileMode) error { return errors.New("mdview never writes") }
func (r *fakeRemote) Rename(string, string) error     { return errors.New("mdview never writes") }
func (r *fakeRemote) Remove(string) error             { return errors.New("mdview never writes") }
func (r *fakeRemote) SetMtime(string, time.Time) error {
	return errors.New("mdview never writes")
}
func (r *fakeRemote) RealPath(p string) (string, error) { return p, nil }
func (r *fakeRemote) Close() error                      { r.closed++; return nil }

type fakeDeps struct {
	rem         *fakeRemote
	remErr      error
	cwd         string
	cwdErr      error
	remoteAsked int
	cwdAsked    int
}

func (d *fakeDeps) Remote() (xfer.Remote, error) {
	d.remoteAsked++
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

func (d *fakeDeps) AskConflict(string) (xfer.Choice, error) { return 0, errors.New("no dialog") }
func (d *fakeDeps) Confirm(string) (bool, error)            { return false, errors.New("no dialog") }
func (d *fakeDeps) PickSave(string) (string, error)         { return "", errors.New("no dialog") }
func (d *fakeDeps) PickDir() (string, error)                { return "", errors.New("no dialog") }
func (d *fakeDeps) PickRemote(string, []xfer.FileInfo) ([]string, error) {
	return nil, errors.New("no dialog")
}
func (d *fakeDeps) PickLocalFiles() ([]string, error) { return nil, errors.New("no dialog") }

type fakeTerm struct {
	mu    sync.Mutex
	out   strings.Builder
	cols  int
	sends int
}

func (t *fakeTerm) Cols() int {
	if t.cols <= 0 {
		return 80
	}
	return t.cols
}
func (t *fakeTerm) Feed(b []byte) { t.mu.Lock(); t.out.Write(b); t.mu.Unlock() }
func (t *fakeTerm) Send(b []byte) { t.mu.Lock(); t.sends++; t.mu.Unlock() }
func (t *fakeTerm) Text() string  { return "" }
func (t *fakeTerm) Ask(context.Context, string) (byte, error) {
	return 0, errors.New("no ask in mdview")
}
func (t *fakeTerm) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.out.String()
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// plain is a rendered line without its ANSI codes.
func plain(s string) string { return ansiRE.ReplaceAllString(s, "") }

// runMdviewFor drives the handler the way the session does.
func runMdviewFor(t *testing.T, deps xfer.Deps, args ...string) (int, string) {
	t.Helper()
	term := &fakeTerm{cols: 80}
	inv := &termcmd.Invocation{Args: args, Term: term, Env: deps}
	code := Mdview{}.Run(context.Background(), inv)
	return code, term.text()
}

func newDeps() (*fakeDeps, *fakeRemote) {
	rem := newFakeRemote()
	return &fakeDeps{rem: rem, cwd: "/home/ops"}, rem
}

// ── parser ─────────────────────────────────────────────────────────────────

// TestParseBlocks (plan §6 case 1).
func TestParseBlocks(t *testing.T) {
	bs := Parse("# h1")
	if len(bs) != 1 {
		t.Fatalf("heading: %d blocks", len(bs))
	}
	if h, ok := bs[0].(heading); !ok || h.level != 1 || h.text != "h1" {
		t.Fatalf("heading = %#v", bs[0])
	}

	bs = Parse("- a\n- b")
	l, ok := bs[0].(list)
	if !ok || len(l.items) != 2 || l.items[0].text != "a" || l.items[1].text != "b" {
		t.Fatalf("list = %#v", bs[0])
	}

	bs = Parse("```go\nx := 1\n```")
	c, ok := bs[0].(code)
	if !ok || c.lang != "go" || len(c.lines) != 1 || c.lines[0] != "x := 1" {
		t.Fatalf("code = %#v", bs[0])
	}

	bs = Parse("> q")
	q, ok := bs[0].(quote)
	if !ok || len(q.lines) != 1 || q.lines[0] != "q" {
		t.Fatalf("quote = %#v", bs[0])
	}

	bs = Parse("| a | b |\n|---|---|\n| 1 | 2 |")
	tbl, ok := bs[0].(table)
	if !ok || !reflect.DeepEqual(tbl.head, []string{"a", "b"}) || len(tbl.rows) != 1 || !reflect.DeepEqual(tbl.rows[0], []string{"1", "2"}) {
		t.Fatalf("table = %#v", bs[0])
	}

	bs = Parse("---")
	if _, ok := bs[0].(hr); !ok {
		t.Fatalf("--- = %#v", bs[0])
	}

	bs = Parse("![alt](u)")
	img, ok := bs[0].(mdImage)
	if !ok || img.alt != "alt" || img.url != "u" {
		t.Fatalf("image = %#v", bs[0])
	}
}

func TestParseNestedListAndInlineCodeBody(t *testing.T) {
	bs := Parse("- a\n  - b\n1. c")
	l, ok := bs[0].(list)
	if !ok || len(l.items) != 3 {
		t.Fatalf("list = %#v", bs[0])
	}
	if l.items[0].depth != 0 || l.items[1].depth != 1 || !l.items[2].ordered || l.items[2].num != 1 {
		t.Fatalf("items = %#v", l.items)
	}
	// A fence hides anything that would otherwise be a block.
	bs = Parse("```\n# not a heading\n- not a list\n```")
	c, ok := bs[0].(code)
	if !ok || len(c.lines) != 2 || len(bs) != 1 {
		t.Fatalf("fenced = %#v (%d blocks)", bs, len(bs))
	}
}

// ── rendering ──────────────────────────────────────────────────────────────

// TestRenderHeadings (plan §6 case 2).
func TestRenderHeadings(t *testing.T) {
	lines := Render("# T", 40)
	if len(lines) != 1 {
		t.Fatalf("H1 lines = %d", len(lines))
	}
	if !strings.Contains(lines[0], "\x1b[1m") || !strings.Contains(lines[0], "\x1b[4m") {
		t.Fatalf("H1 = %q", lines[0])
	}
	if !strings.HasSuffix(lines[0], "\x1b[0m") {
		t.Fatalf("H1 does not end in a reset: %q", lines[0])
	}
	if h2 := Render("## T", 40)[0]; !strings.Contains(h2, "\x1b[1m") || strings.Contains(h2, "\x1b[4m") {
		t.Fatalf("H2 = %q", h2)
	}
	h3 := Render("### T", 40)[0]
	if !strings.Contains(h3, "\x1b[1m") || !strings.Contains(h3, "\x1b[36m") {
		t.Fatalf("H3 = %q", h3)
	}
}

// TestWrapUTF8Width (plan §6 case 3): usable width is cols-1.
func TestWrapUTF8Width(t *testing.T) {
	lines := Render("中文中文中文", 10)
	if len(lines) < 2 {
		t.Fatalf("expected a wrap, got %d lines", len(lines))
	}
	for _, ln := range lines {
		if w := strWidth(ln); w < 1 || w > 9 {
			t.Fatalf("line width %d (cols-1 = 9): %q", w, plain(ln))
		}
	}
	if got := plain(strings.Join(lines, "")); got != "中文中文中文" {
		t.Fatalf("text changed while wrapping: %q", got)
	}

	// A wide rune is never split across two lines.
	lines = Render("abcd好ef", 6)
	if len(lines) != 2 {
		t.Fatalf("lines = %d (%q)", len(lines), plain(strings.Join(lines, "|")))
	}
	for _, ln := range lines {
		if w := strWidth(ln); w < 1 || w > 5 {
			t.Fatalf("line width %d (cols-1 = 5): %q", w, plain(ln))
		}
	}
	if plain(lines[0]) != "abcd" || plain(lines[1]) != "好ef" {
		t.Fatalf("wrap = %q / %q", plain(lines[0]), plain(lines[1]))
	}
}

// TestTableAlignment (plan §6 case 4).
func TestTableAlignment(t *testing.T) {
	doc := "| 名称 | note |\n|---|---|\n| a | bbbb |\n| 中文 | c |"
	lines := Render(doc, 40)
	if len(lines) != 4 {
		t.Fatalf("table rendered to %d lines: %q", len(lines), plain(strings.Join(lines, "|")))
	}
	w := strWidth(lines[0])
	for _, ln := range lines {
		if got := strWidth(ln); got != w {
			t.Fatalf("row width %d, want %d: %q", got, w, plain(ln))
		}
	}
	if !strings.Contains(plain(lines[1]), "┼") {
		t.Fatalf("no header rule: %q", plain(lines[1]))
	}
	if !strings.Contains(plain(strings.Join(lines, "|")), "中文") {
		t.Fatalf("CJK cell missing: %q", plain(lines[3]))
	}
}

func TestTableShrinksToTerminal(t *testing.T) {
	doc := "| first column | second column |\n|---|---|\n| aaaaaaaaaaaaaaaaaaaaaa | bbbbbbbbbbbbbbbbbbbbbb |"
	lines := Render(doc, 30) // usable 29
	for _, ln := range lines {
		if got := strWidth(ln); got > 29 {
			t.Fatalf("table line %d wide: %q", got, plain(ln))
		}
	}
	if !strings.Contains(plain(strings.Join(lines, "")), "…") {
		t.Fatal("a cut cell must end in …")
	}
}

// TestImageIsPlainText (plan §6 case 5).
func TestImageIsPlainText(t *testing.T) {
	lines := Render("![a](u)", 40)
	if got := plain(lines[0]); got != "[图片: a] (u)" {
		t.Fatalf("image = %q", got)
	}
	if strings.Contains(lines[0], "\x1b[1m") || strings.Contains(lines[0], "\x1b[36m") {
		t.Fatalf("image must be plain text: %q", lines[0])
	}
	lines = Render("<div>x</div>", 40)
	if got := plain(lines[0]); got != "<div>x</div>" {
		t.Fatalf("html = %q", got)
	}
}

func TestRenderInlineStyles(t *testing.T) {
	out := Render("**b** *i* `c` [t](u)", 80)[0]
	if got, want := plain(out), "b i c t (u)"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	for _, code := range []string{"\x1b[1m", "\x1b[3m", "\x1b[2m", "\x1b[4m"} {
		if !strings.Contains(out, code) {
			t.Errorf("missing %q in %q", code, out)
		}
	}
	if !strings.HasSuffix(out, "\x1b[0m") {
		t.Fatalf("no reset at line end: %q", out)
	}
}

func TestInlineEmphasisNeedsWordBoundary(t *testing.T) {
	if got := plain(Render("a_b_c", 40)[0]); got != "a_b_c" {
		t.Fatalf("a_b_c = %q", got)
	}
	if strings.Contains(Render("a_b_c", 40)[0], "\x1b[3m") {
		t.Fatal("a_b_c must not become emphasis")
	}
	if out := Render("_em_", 40)[0]; !strings.Contains(out, "\x1b[3m") {
		t.Fatalf("_em_ = %q", out)
	}
	if out := Render("__strong__", 40)[0]; !strings.Contains(out, "\x1b[1m") {
		t.Fatalf("__strong__ = %q", out)
	}
}

func TestRenderCodeBlock(t *testing.T) {
	lines := Render("```go\nx := 1 // *not* _em_\n```", 40)
	if len(lines) != 1 {
		t.Fatalf("code lines = %d", len(lines))
	}
	if got, want := plain(lines[0]), "│ x := 1 // *not* _em_"; got != want {
		t.Fatalf("code = %q, want %q", got, want)
	}
	if !strings.Contains(lines[0], "\x1b[2m") || !strings.HasSuffix(lines[0], "\x1b[0m") {
		t.Fatalf("code style = %q", lines[0])
	}
}

func TestRenderCodeWrapsHard(t *testing.T) {
	long := strings.Repeat("x", 25)
	lines := Render("```\n"+long+"\n```", 20) // usable 19, code width 17
	if len(lines) < 2 {
		t.Fatalf("expected a hard wrap, got %d lines", len(lines))
	}
	for _, ln := range lines {
		if w := strWidth(ln); w > 19 {
			t.Fatalf("code line %d wide: %q", w, plain(ln))
		}
		if !strings.HasPrefix(plain(ln), "│ ") {
			t.Fatalf("code line without prefix: %q", plain(ln))
		}
	}
}

func TestRenderListsAndQuoteAndRule(t *testing.T) {
	lines := Render("- a\n  - b\n1. c", 40)
	want := []string{"• a", "  • b", "1. c"}
	if len(lines) != len(want) {
		t.Fatalf("list lines = %q", plain(strings.Join(lines, "|")))
	}
	for i, w := range want {
		if got := plain(lines[i]); got != w {
			t.Errorf("list line %d = %q, want %q", i, got, w)
		}
	}

	q := Render("> q", 40)[0]
	if got, want := plain(q), "│ q"; got != want {
		t.Fatalf("quote = %q, want %q", got, want)
	}
	if !strings.Contains(q, "\x1b[2m") {
		t.Fatalf("quote is not dim: %q", q)
	}

	hrLine := Render("---", 40)[0]
	if got, want := plain(hrLine), strings.Repeat("─", 39); got != want {
		t.Fatalf("rule = %q, want 39 ─", got)
	}
}

// TestEveryRenderedLineEndsInReset checks the one invariant a line must keep
// so no style leaks into the shell prompt.
func TestEveryRenderedLineEndsInReset(t *testing.T) {
	doc := strings.Join([]string{
		"# 标题 one",
		"",
		"段落 **粗** 和 *斜* 和 `代码` 以及 [链接](https://x)",
		"",
		"- 一",
		"  - 二",
		"",
		"```go",
		"func main() { println(\"hi\") }",
		"```",
		"",
		"> 引用一行",
		"",
		"| 列 | 二 |",
		"|---|---|",
		"| a | b |",
		"",
		"![图](u)",
		"",
		"---",
	}, "\n")
	lines := Render(doc, 30)
	if len(lines) == 0 {
		t.Fatal("no lines rendered")
	}
	for i, ln := range lines {
		if !strings.HasSuffix(ln, "\x1b[0m") {
			t.Errorf("line %d does not end in reset: %q", i, ln)
		}
		if w := strWidth(ln); w > 29 {
			t.Errorf("line %d is %d wide, usable is 29: %q", i, w, plain(ln))
		}
	}

	// RenderString joins with CRLF and ends with one.
	s := RenderString("# T", 40)
	if !strings.HasSuffix(s, "\r\n") || strings.Contains(strings.TrimSuffix(s, "\r\n"), "\n") {
		t.Fatalf("RenderString = %q", s)
	}
}

// TestMdviewRenderIsPure (plan §6 case 12).
func TestMdviewRenderIsPure(t *testing.T) {
	doc := "# T\n\n- a\n- b\n\n```go\nx := 1\n```\n\n> q\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n中文段落 **粗** `code`"
	a := Render(doc, 30)
	b := Render(doc, 30)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("Render is not deterministic:\n%q\n%q", a, b)
	}
	r1, r2 := RenderString(doc, 30), RenderString(doc, 30)
	if r1 != r2 {
		t.Fatalf("RenderString is not deterministic:\n%q\n%q", r1, r2)
	}
}

func TestWidths(t *testing.T) {
	cases := []struct {
		r    rune
		want int
	}{
		{'a', 1}, {'│', 1}, {'─', 1}, {'•', 1}, {'…', 1},
		{'中', 2}, {'あ', 2}, {'한', 2}, {'😀', 2},
		{'\u0301', 0}, {'\u200b', 0},
	}
	for _, c := range cases {
		if got := runeWidth(c.r); got != c.want {
			t.Errorf("runeWidth(%q) = %d, want %d", c.r, got, c.want)
		}
	}
	if got := strWidth("中文ab"); got != 6 {
		t.Errorf("strWidth(中文ab) = %d, want 6", got)
	}
	if got := strWidth("\x1b[1m中文\x1b[0m"); got != 4 {
		t.Errorf("strWidth ignores ANSI: got %d, want 4", got)
	}
}

// ── handler ────────────────────────────────────────────────────────────────

// TestMdviewRejectsDollarBrace (plan §6 case 6).
func TestMdviewRejectsDollarBrace(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/a.md", "# T")
	term := &fakeTerm{cols: 80}
	inv := &termcmd.Invocation{Args: []string{"$HOME/a.md"}, Dollar: true, Term: term, Env: deps}
	if code := (Mdview{}).Run(context.Background(), inv); code != exitUsage {
		t.Fatalf("code = %d, want %d", code, exitUsage)
	}
	if term.text() == "" {
		t.Fatal("no refusal line")
	}
	if deps.remoteAsked != 0 {
		t.Fatalf("Remote() was asked %d times", deps.remoteAsked)
	}

	term2 := &fakeTerm{cols: 80}
	inv2 := &termcmd.Invocation{Args: []string{"{a,b}.md"}, Brace: true, Term: term2, Env: deps}
	if code := (Mdview{}).Run(context.Background(), inv2); code != exitUsage {
		t.Fatalf("brace code = %d, want %d", code, exitUsage)
	}
	if deps.remoteAsked != 0 {
		t.Fatal("Remote() was asked for a brace path")
	}
}

// TestMdviewNoDeps (plan §6 case 7).
func TestMdviewNoDeps(t *testing.T) {
	term := &fakeTerm{cols: 80}
	inv := &termcmd.Invocation{Args: []string{"a.md"}, Term: term, Env: nil}
	if code := (Mdview{}).Run(context.Background(), inv); code != exitSFTP {
		t.Fatalf("code = %d, want %d", code, exitSFTP)
	}
	if term.text() == "" {
		t.Fatal("no error line")
	}
}

func TestMdviewNoRemote(t *testing.T) {
	deps := &fakeDeps{remErr: errors.New("channel closed")}
	code, out := runMdviewFor(t, deps, "a.md")
	if code != exitSFTP || !strings.Contains(out, "SFTP 不可用") {
		t.Fatalf("code = %d out = %q", code, out)
	}
}

// TestMdviewReadsFileAndFeeds (plan §6 case 8).
func TestMdviewReadsFileAndFeeds(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/a.md", "# T\n")
	term := &fakeTerm{cols: 80}
	inv := &termcmd.Invocation{Args: []string{"a.md"}, Term: term, Env: deps}
	if code := (Mdview{}).Run(context.Background(), inv); code != exitOK {
		t.Fatalf("code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(term.text(), "\x1b[1m") {
		t.Fatalf("fed %q, want the H1 style", term.text())
	}
	if len(rem.opened) != 1 || rem.opened[0] != "/home/ops/a.md" {
		t.Fatalf("opened = %q", rem.opened)
	}
	if rem.closed != 1 {
		t.Fatalf("remote closed %d times, want 1", rem.closed)
	}
	if term.sends != 0 {
		t.Fatalf("mdview wrote %d times to the shell", term.sends)
	}
}

// TestMdviewHelp and TestMdviewZeroArgs (plan §6 case 9).
func TestMdviewHelp(t *testing.T) {
	deps, _ := newDeps()
	if code, out := runMdviewFor(t, deps, "-h"); code != exitOK || !strings.Contains(out, "用法：mdview") {
		t.Fatalf("-h: code %d out %q", code, out)
	}
	if code, out := runMdviewFor(t, deps, "-x"); code != exitUsage || !strings.Contains(out, "未知选项") {
		t.Fatalf("-x: code %d out %q", code, out)
	}
}

func TestMdviewZeroArgs(t *testing.T) {
	deps, _ := newDeps()
	if code, out := runMdviewFor(t, deps); code != exitUsage || !strings.Contains(out, "用法：mdview") {
		t.Fatalf("no args: code %d out %q", code, out)
	}
	if deps.remoteAsked != 0 {
		t.Fatalf("Remote() was asked %d times with no operands", deps.remoteAsked)
	}
}

func TestParseOptionsStopsAtFirstOperand(t *testing.T) {
	o, err := parseOptions([]string{"a.md", "-h", "-x"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if o.Help || !reflect.DeepEqual(o.Operands, []string{"a.md", "-h", "-x"}) {
		t.Fatalf("options = %+v", o)
	}
	o, err = parseOptions([]string{"-h", "a.md"})
	if err != nil || !o.Help || !reflect.DeepEqual(o.Operands, []string{"a.md"}) {
		t.Fatalf("-h options = %+v err = %v", o, err)
	}
}

// TestMdviewDirIsAnError (plan §6 case 10).
func TestMdviewDirIsAnError(t *testing.T) {
	deps, rem := newDeps()
	rem.addDir("/home/ops/docs")
	code, out := runMdviewFor(t, deps, "docs")
	if code != exitSFTP {
		t.Fatalf("code = %d, want %d", code, exitSFTP)
	}
	if !strings.Contains(out, "是个目录") || !strings.Contains(out, "docs") {
		t.Fatalf("out = %q", out)
	}
	if len(rem.opened) != 0 {
		t.Fatalf("a directory was opened: %q", rem.opened)
	}
}

func TestMdviewOpenErrorIsOneLine(t *testing.T) {
	deps, _ := newDeps()
	code, out := runMdviewFor(t, deps, "missing.md")
	if code != exitSFTP {
		t.Fatalf("code = %d, want %d", code, exitSFTP)
	}
	if !strings.Contains(out, "mdview: missing.md:") {
		t.Fatalf("out = %q", out)
	}
}

// TestMdviewPartialFailureIsExitPartial (plan §6 case 13).
func TestMdviewPartialFailureIsExitPartial(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/ok.md", "# T\n")
	code, out := runMdviewFor(t, deps, "ok.md", "missing.md")
	if code != exitPartial {
		t.Fatalf("code = %d, want %d (exitPartial)", code, exitPartial)
	}
	if !strings.Contains(out, "\x1b[1m") {
		t.Fatalf("the good file was not rendered: %q", out)
	}
	if !strings.Contains(out, "missing.md") {
		t.Fatalf("the missing file has no error line: %q", out)
	}
}

func TestMdviewSeveralFilesSeparatedByBlankLine(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/a.md", "# A\n")
	rem.addFile("/home/ops/b.md", "# B\n")
	code, out := runMdviewFor(t, deps, "a.md", "b.md")
	if code != exitOK {
		t.Fatalf("code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(out, "\r\n\r\n") {
		t.Fatalf("no blank line between files: %q", out)
	}
	if strings.Index(out, "A") > strings.Index(out, "B") {
		t.Fatalf("files out of order: %q", out)
	}
}

func TestMdviewTildeExpandsButTildeUserDoesNot(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/notes.md", "# N\n")
	rem.addFile("/home/ops/sub/deep.md", "# D\n")

	if code, out := runMdviewFor(t, deps, "~/notes.md"); code != exitOK {
		t.Fatalf("~/notes.md: code %d out %q", code, out)
	}
	if got := rem.opened[len(rem.opened)-1]; got != "/home/ops/notes.md" {
		t.Fatalf("~/notes.md opened %q", got)
	}
	if code, out := runMdviewFor(t, deps, "sub/deep.md"); code != exitOK {
		t.Fatalf("sub/deep.md: code %d out %q", code, out)
	}
	if got := rem.opened[len(rem.opened)-1]; got != "/home/ops/sub/deep.md" {
		t.Fatalf("relative opened %q", got)
	}

	// ~user is not expanded (xdn does not either): it is a relative name.
	rem.addFile("/home/ops/~root/a.md", "# R\n")
	if code, out := runMdviewFor(t, deps, "~root/a.md"); code != exitOK {
		t.Fatalf("~root/a.md: code %d out %q", code, out)
	}
	if got := rem.opened[len(rem.opened)-1]; got != "/home/ops/~root/a.md" {
		t.Fatalf("~root/a.md opened %q", got)
	}

	// An absolute path never asks for the cwd.
	before := deps.cwdAsked
	if code, _ := runMdviewFor(t, deps, "/home/ops/notes.md"); code != exitOK {
		t.Fatalf("absolute: code %d", code)
	}
	if deps.cwdAsked != before {
		t.Fatal("an absolute path asked for the remote cwd")
	}
}

// TestMdviewAbsolutePathOnAdversarialWidths renders one long CJK paragraph at
// several widths; cols <= 0 falls back to 80 and there is no floor above 1:
// usable = max(1, cols-1) (plan §6 case 3, not §2.5's cols<20 rule).
func TestMdviewAbsolutePathOnAdversarialWidths(t *testing.T) {
	// cols <= 0 uses 80 (usable 79).
	deps, rem := newDeps()
	rem.addFile("/home/ops/a.md", strings.Repeat("中", 20)+"\n")
	for _, cols := range []int{0, 5, 20, 80} {
		term := &fakeTerm{cols: cols}
		inv := &termcmd.Invocation{Args: []string{"a.md"}, Term: term, Env: deps}
		if code := (Mdview{}).Run(context.Background(), inv); code != exitOK {
			t.Fatalf("cols %d: code = %d", cols, code)
		}
		want := 79
		if cols == 5 {
			want = 4
		}
		if cols == 20 {
			want = 19
		}
		for _, ln := range strings.Split(term.text(), "\r\n") {
			if ln == "" {
				continue
			}
			if w := strWidth(ln); w > want {
				t.Fatalf("cols %d: line %d wide (want ≤ %d): %q", cols, w, want, plain(ln))
			}
		}
	}
}

// TestRawWrapsToUsableWidth (review B1): a raw block is verbatim text, but its
// lines still never exceed the usable width.
func TestRawWrapsToUsableWidth(t *testing.T) {
	long := "<div>" + strings.Repeat("x", 60) + "</div>"
	lines := Render(long, 40) // usable 39
	if len(lines) < 2 {
		t.Fatalf("a 71 cell raw line did not wrap: %d line(s)", len(lines))
	}
	for _, ln := range lines {
		if w := strWidth(ln); w > 39 {
			t.Fatalf("raw line %d wide (usable 39): %q", w, plain(ln))
		}
		if !strings.HasSuffix(ln, "\x1b[0m") {
			t.Fatalf("raw line does not end in reset: %q", ln)
		}
	}
	if got := plain(strings.Join(lines, "")); got != long {
		t.Fatalf("raw text changed while wrapping: %q", got)
	}
	// A short raw line stays exactly as written (§6 case 5).
	if got := plain(Render("<div>x</div>", 40)[0]); got != "<div>x</div>" {
		t.Fatalf("short raw = %q", got)
	}
}

// TestControlBytesAreStripped (review B2): a document cannot smuggle escape
// sequences to the terminal — the renderer's own six codes are the only ones
// that may appear, so no screen clear, no OSC, no title change.
func TestControlBytesAreStripped(t *testing.T) {
	allowed := strings.NewReplacer(
		"\x1b[0m", "", "\x1b[1m", "", "\x1b[2m", "",
		"\x1b[3m", "", "\x1b[4m", "", "\x1b[36m", "",
	)
	docs := []string{
		"\x1b[2Jhi " + strings.Repeat("a", 40),
		"\x1b]0;title\x07hello",
		"a\x00b\x08c\x7fd",
		"- list \x1b[31mred\x1b[0m item",
		"```\ncode \x1b[2J here\n```",
	}
	for _, doc := range docs {
		lines := Render(doc, 20) // usable 19
		if len(lines) == 0 {
			t.Fatalf("no lines for %q", doc)
		}
		for _, ln := range lines {
			if !strings.HasSuffix(ln, "\x1b[0m") {
				t.Fatalf("no reset: %q", ln)
			}
			if w := strWidth(ln); w > 19 {
				t.Fatalf("line %d wide (usable 19): %q", w, plain(ln))
			}
			rest := allowed.Replace(ln)
			if strings.ContainsRune(rest, 0x1b) {
				t.Fatalf("an escape leaked from %q: %q", doc, ln)
			}
			if strings.ContainsAny(rest, "\x00\x07\x08\x7f") {
				t.Fatalf("a control byte leaked from %q: %q", doc, ln)
			}
		}
	}
	// The ESC byte is dropped, the visible remainder of the sequence is not.
	if got := plain(Render("\x1b[2Jhi", 20)[0]); got != "[2Jhi" {
		t.Fatalf("screen clear = %q, want the escape byte gone", got)
	}
	// A truncated CSI followed by a real one must not mis-count a cell.
	if got := strWidth("\x1b[\x1b[0m"); got != 0 {
		t.Fatalf("strWidth over two escapes = %d, want 0", got)
	}
}

// TestMdviewTooLargeIsAnError (review S5): a remote file over the cap is one
// error line, not a read into memory.
func TestMdviewTooLargeIsAnError(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/big.md", strings.Repeat("x", maxDocBytes+1))
	code, out := runMdviewFor(t, deps, "big.md")
	if code != exitSFTP {
		t.Fatalf("code = %d, want %d", code, exitSFTP)
	}
	if !strings.Contains(out, "文件过大") {
		t.Fatalf("out = %q", out)
	}
}

// TestMdviewCanceledContext (review S3): a cancelled run draws nothing and
// returns 130.
func TestMdviewCanceledContext(t *testing.T) {
	deps, rem := newDeps()
	rem.addFile("/home/ops/a.md", "# A\n")
	term := &fakeTerm{cols: 80}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inv := &termcmd.Invocation{Args: []string{"a.md"}, Term: term, Env: deps}
	if code := (Mdview{}).Run(ctx, inv); code != exitCancel {
		t.Fatalf("code = %d, want %d", code, exitCancel)
	}
	if term.text() != "" {
		t.Fatalf("fed %q after cancel", term.text())
	}
	if len(rem.opened) != 0 {
		t.Fatalf("opened %q after cancel", rem.opened)
	}
}
