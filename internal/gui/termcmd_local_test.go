package gui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// localShellForTest is a local shell whose paths are this machine's: POSIX on
// Unix, Git Bash's /c/... on Windows. It is the shell the path mapping is
// tested with (WSL's own mapping is tested in internal/localshell).
func localShellForTest() localshell.Shell {
	if runtime.GOOS != "windows" {
		return localshell.Shell{Key: "bash", Label: "Bash", Command: []string{"/bin/bash"}}
	}
	return localshell.Shell{Key: "gitbash", Label: "Git Bash", Command: []string{`C:\Program Files\Git\bin\bash.exe`}}
}

// shellViewOf is the path that shell prints for a file of this machine.
func shellViewOf(p string) string {
	p = filepath.ToSlash(p)
	if runtime.GOOS != "windows" {
		return p
	}
	vol := filepath.VolumeName(filepath.FromSlash(p))
	return "/" + strings.ToLower(vol[:1]) + strings.TrimPrefix(p, vol)
}

// wiredLocalTab is wiredTab (termcmd_test.go) for a local shell tab: the tab's
// session is wired the way the window wires a local pane (localPaneOptions),
// over a fake shell and a fake screen, so no shell process is started.
func wiredLocalTab(t *testing.T) (*App, *terminalTab, *fakeShell, *fakeScreen, terminal.Options) {
	t.Helper()
	a := readyApp(demoHosts...)
	a.cmdHandlers = nil // the built-ins: mdview, xup, xdn
	tb := &terminalTab{id: 1, host: "本地终端", label: "本地终端", forwardPane: newForwardPane()}
	sh := localShellForTest()
	tb.localShell = &sh
	shell := &fakeShell{}
	scr := &fakeScreen{}
	opts := a.localPaneOptions(tb, shell)
	if tb.cmds == nil || tb.cmdHost == nil {
		t.Fatal("a local shell tab got no termcmd session: its commands would reach the shell")
	}
	tb.cmdHost.w = scr
	return a, tb, shell, scr, opts
}

// startHandlerLine drives one line the way the widget does: the bytes on the
// Conn (Checked that the shell's line never reaches the shell itself), the
// screen showing prompt and line, Enter taken for the handler, then the
// shell's fresh prompt after ^U, which is what starts the handler.
func startHandlerLine(t *testing.T, sh *fakeShell, scr *fakeScreen, opts terminal.Options, prompt, line string) {
	t.Helper()
	if _, err := opts.Conn.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if got := sh.writtenString(); got != line {
		t.Fatalf("shell got %q, want the typed line so far", got)
	}
	scr.setText(prompt + line)
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatalf("Enter was not taken for %q: the line was not intercepted", line)
	}
	if got := sh.writtenString(); got != line+"\x15" {
		t.Fatalf("shell got %q, want the line and ^U only", got)
	}
	sh.pushChunk(prompt)
	buf := make([]byte, 64)
	if _, err := opts.Conn.Read(buf); err != nil {
		t.Fatal(err)
	}
	scr.setText(prompt)
	if _, err := opts.Conn.Read(buf); err != nil && err != io.EOF {
		t.Fatalf("second Read = %v", err)
	}
}

// TestLocalTabInterceptsMdview is the user's report: typing `mdview AGENTS.md`
// in a local shell tab reached the shell and came back "-bash: mdview: command
// not found". A local tab now has the termcmd session a remote tab has, so the
// line is answered here and drawn in the terminal.
func TestLocalTabInterceptsMdview(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(doc, []byte("# Title\n\nhello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, sh, scr, opts := wiredLocalTab(t)

	line := "mdview '" + doc + "'"
	startHandlerLine(t, sh, scr, opts, "dev@devbox:~/workspace$ ", line)

	waitTrue(t, "mdview's rendering on the terminal", func() bool {
		return strings.Contains(scr.fedString(), "hello world")
	})
	// The handler's work was drawn inside the terminal, and the prompt is
	// back after it.
	waitTrue(t, "the prompt to come back", func() bool {
		return strings.HasSuffix(scr.fedString(), "\r\n"+"dev@devbox:~/workspace$ ")
	})
	// Nothing of mdview ever reached the shell: only the ^U that took the
	// line off its own line buffer.
	if got := sh.writtenString(); got != line+"\x15" {
		t.Fatalf("the shell got more than ^U: %q", got)
	}
	if strings.Contains(scr.fedString(), "command not found") {
		t.Fatal("the shell answered the line: it was not intercepted")
	}
}

// TestLocalTabMdviewRelativePathAsksTheShellForItsCwd: a relative operand is
// resolved against the directory the local shell is in, asked with the same
// probe a remote tab uses — the shell's own notation (/c/... in Git Bash,
// /home/... in WSL, /... on Unix) mapped to this machine's files.
func TestLocalTabMdviewRelativePathAsksTheShellForItsCwd(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Title\n\nhello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, sh, scr, opts := wiredLocalTab(t)
	prompt := "dev@devbox:~/workspace$ "
	startHandlerLine(t, sh, scr, opts, prompt, "mdview AGENTS.md")

	// Answer the probe the shell's way: the echoed line, the two answers,
	// then the prompt.
	answerLocalProbe(t, sh, scr, prompt, shellViewOf(dir), shellViewOf(t.TempDir()))

	waitTrue(t, "mdview's rendering of the relative path", func() bool {
		return strings.Contains(scr.fedString(), "hello world")
	})
	// The probe took itself off the screen again.
	if fed := scr.fedString(); !strings.Contains(fed, "\x1b[1A\x1b[K") {
		t.Fatalf("the probe was not erased: %q", fed)
	}
}

// answerLocalProbe answers the local shell probe the way the shell would: the
// echoed line, the two answers (its working directory and its home), then the
// prompt.
func answerLocalProbe(t *testing.T, sh *fakeShell, scr *fakeScreen, prompt, pwd, home string) {
	t.Helper()
	mark := waitLocalProbeMark(t, sh)
	line := localProbeLine(mark)
	scr.setText(prompt + line + "\r\n" +
		mark + "P" + pwd + "__\r\n" +
		mark + "H" + home + "__\r\n" + prompt)
}

// waitLocalProbeMark waits for the local probe to reach the shell and returns
// its token.
func waitLocalProbeMark(t *testing.T, sh *fakeShell) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		written := sh.writtenString()
		if i := strings.Index(written, "__HUFU_LOCAL_"); i >= 0 {
			if j := strings.Index(written[i:], "P%s__"); j > 0 {
				return written[i : i+j]
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the local probe never reached the shell")
	return ""
}

// TestLocalTabXupCopiesIntoTheShellDirectory: xup in a local shell tab copies
// from this machine (the window's files, the dialogs' paths) into the
// directory the shell is in — the "remote" of a local tab is the shell's own
// filesystem, so the rules and the prompts are the same as over SSH and
// nothing fails silently.
func TestLocalTabXupCopiesIntoTheShellDirectory(t *testing.T) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	src := filepath.Join(srcDir, "a.txt")
	if err := os.WriteFile(src, []byte("hello up"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, sh, scr, opts := wiredLocalTab(t)

	line := "xup '" + src + "' '" + shellViewOf(dstDir) + "/'"
	startHandlerLine(t, sh, scr, opts, "dev@devbox:~$ ", line)

	want := filepath.Join(dstDir, "a.txt")
	waitTrue(t, "the file in the shell's directory", func() bool {
		b, err := os.ReadFile(want)
		return err == nil && string(b) == "hello up"
	})
	waitTrue(t, "xup's summary on the terminal", func() bool {
		fed := scr.fedString()
		return strings.Contains(fed, "xup: 已上传 1 项") && strings.HasSuffix(fed, "\r\ndev@devbox:~$ ")
	})
	if got := sh.writtenString(); got != line+"\x15" {
		t.Fatalf("the shell got more than ^U: %q", got)
	}
}

// TestLocalTabXdnCopiesOutOfTheShellDirectory is xup's other direction: the
// source is a path of the shell's own filesystem, the target this machine's
// directory (the dialog's path).
func TestLocalTabXdnCopiesOutOfTheShellDirectory(t *testing.T) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "b.log"), []byte("hello down"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, sh, scr, opts := wiredLocalTab(t)

	line := "xdn '" + shellViewOf(filepath.Join(srcDir, "b.log")) + "' '" + dstDir + "'"
	startHandlerLine(t, sh, scr, opts, "dev@devbox:~$ ", line)
	// xdn asks the shell for its home (the whole-home guard), so the probe is
	// answered as the shell would.
	answerLocalProbe(t, sh, scr, "dev@devbox:~$ ", shellViewOf(srcDir), shellViewOf(t.TempDir()))

	waitTrue(t, "the file in this machine's directory", func() bool {
		b, err := os.ReadFile(filepath.Join(dstDir, "b.log"))
		return err == nil && string(b) == "hello down"
	})
	waitTrue(t, "xdn's summary on the terminal", func() bool {
		fed := scr.fedString()
		return strings.Contains(fed, "xdn: 已下载 1 项") && strings.HasSuffix(fed, "\r\ndev@devbox:~$ ")
	})
}

// TestLocalTabKeepsPlainLinesAndShortcuts: a local tab's session does not take
// what is the shell's. A plain line's Enter goes to the shell, and the
// app's own shortcuts stay the app's.
func TestLocalTabKeepsPlainLinesAndShortcuts(t *testing.T) {
	_, _, sh, scr, opts := wiredLocalTab(t)
	if _, err := opts.Conn.Write([]byte("ls -l")); err != nil {
		t.Fatal(err)
	}
	scr.setText("dev@devbox:~$ ls -l")
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter on a plain line must stay the shell's")
	}
	if got := sh.writtenString(); got != "ls -l" {
		t.Fatalf("the plain line reached the shell as %q", got)
	}
	if opts.OnKey(ui.Super, ui.KeyEnter) {
		t.Fatal("a Super shortcut is the app's, not the layer's")
	}
}

// TestLocalTabEnvIsTheLocalDeps: the handlers' Invocation.Env is the local
// side of the window, whose Remote is this machine's filesystem.
func TestLocalTabEnvIsTheLocalDeps(t *testing.T) {
	_, tb, _, _, _ := wiredLocalTab(t)
	deps, ok := tb.cmds.Env.(*xferDeps)
	if !ok || deps.tb != tb {
		t.Fatalf("Env = %T, want the tab's *xferDeps", tb.cmds.Env)
	}
	rem, err := deps.Remote()
	if err != nil {
		t.Fatalf("Remote: %v", err)
	}
	defer func() { _ = rem.Close() }()
	// It reads this machine's files: the window's own working directory is
	// something Remote can stat.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rem.Stat(shellViewOf(wd)); err != nil {
		t.Fatalf("a local tab's Remote cannot stat %s: %v", shellViewOf(wd), err)
	}
}

// TestStartLocalPaneWiresTheSession: the pane's own attach path (the one
// local.go, splitPaneAt and redialPane call) builds a termcmd session over
// the shell it starts, and a shell that cannot start is a failed pane with a
// reason instead of a silent empty one.
func TestStartLocalPaneWiresTheSession(t *testing.T) {
	a := readyApp(demoHosts...)
	a.cmdHandlers = []termcmd.Handler{}
	sh := localShellForTest()
	tb := &terminalTab{id: 1, host: "本地终端", label: "本地终端", status: tabConnecting, forwardPane: newForwardPane(), localShell: &sh}

	orig := startLocalShell
	t.Cleanup(func() { startLocalShell = orig })

	pty := newFakeLocalPty()
	startLocalShell = func(localshell.Shell) (io.ReadWriteCloser, error) { return pty, nil }
	t.Cleanup(func() { _ = pty.Close() })
	a.startLocalPane(tb)
	if tb.cmds == nil || tb.cmdHost == nil {
		t.Fatal("startLocalPane attached a local shell without a termcmd session")
	}
	if tb.term != nil && pty.closed.Load() {
		t.Fatal("the shell was closed although the terminal is live")
	}

	// A shell that cannot start: the pane says so, and gets no session.
	startLocalShell = func(localshell.Shell) (io.ReadWriteCloser, error) {
		return nil, os.ErrNotExist
	}
	tb2 := &terminalTab{id: 2, host: "本地终端", label: "本地终端", status: tabConnecting, forwardPane: newForwardPane(), localShell: &sh}
	if a.startLocalPane(tb2) {
		t.Fatal("a shell that cannot start was attached anyway")
	}
	if tb2.status != tabFailed || tb2.err == "" {
		t.Fatalf("failed pane: status=%v err=%q", tb2.status, tb2.err)
	}
	if tb2.cmds != nil {
		t.Fatal("a failed pane got a session")
	}
}

// TestOpenLocalTerminalWiresTheSession is the entry point the user reported:
// the local shell a tab opens from the start page has the termcmd session, so
// `mdview AGENTS.md` typed there is answered here and not by the shell.
func TestOpenLocalTerminalWiresTheSession(t *testing.T) {
	a := readyApp(demoHosts...)
	orig := startLocalShell
	t.Cleanup(func() { startLocalShell = orig })
	pty := newFakeLocalPty()
	t.Cleanup(func() { _ = pty.Close() })
	startLocalShell = func(localshell.Shell) (io.ReadWriteCloser, error) { return pty, nil }

	a.openLocalTerminal(localShellForTest())
	if len(a.tabs) != 1 {
		t.Fatalf("tabs = %d, want the one opened local shell", len(a.tabs))
	}
	tb := a.tabs[0]
	if !tb.isLocal() {
		t.Fatal("the tab is not a local shell")
	}
	if tb.cmds == nil || tb.cmdHost == nil {
		t.Fatal("a local tab opened from the start page got no termcmd session")
	}
	if _, ok := tb.cmds.Env.(*xferDeps); !ok {
		t.Fatalf("Env = %T, want the tab's *xferDeps", tb.cmds.Env)
	}
}

// fakeLocalPty stands in for the pseudo-terminal of a local shell: output is
// what the test pushes, input what the window wrote, and Read blocks until
// Close so the widget's reader never sees an end while the test runs.
type fakeLocalPty struct {
	mu     sync.Mutex
	in     bytes.Buffer
	closed atomic.Bool
	done   chan struct{}
	once   sync.Once
}

func newFakeLocalPty() *fakeLocalPty {
	return &fakeLocalPty{done: make(chan struct{})}
}

func (p *fakeLocalPty) Read(b []byte) (int, error) {
	<-p.done
	return 0, io.EOF
}

func (p *fakeLocalPty) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.in.Write(b)
}

func (p *fakeLocalPty) Close() error {
	p.closed.Store(true)
	p.once.Do(func() { close(p.done) })
	return nil
}

func (p *fakeLocalPty) Resize(cols, rows int) error { return nil }
