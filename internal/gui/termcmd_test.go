package gui

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// fakeScreen is the part of the terminal widget the command layer sees.
type fakeScreen struct {
	mu   sync.Mutex
	text string
	fed  bytes.Buffer
}

func (f *fakeScreen) Feed(b []byte) {
	f.mu.Lock()
	f.fed.Write(b)
	f.mu.Unlock()
}
func (f *fakeScreen) Text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}
func (f *fakeScreen) Size() (int, int) { return 80, 24 }
func (f *fakeScreen) Cols() int        { return 80 } // issue #4: mdview renders to Cols
func (f *fakeScreen) setText(s string) {
	f.mu.Lock()
	f.text = s
	f.mu.Unlock()
}
func (f *fakeScreen) fedString() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fed.String()
}

// fakeShell stands in for the SSH session: it records what the widget and the
// engine wrote to it, and hands out one chunk at a time on Read.
type fakeShell struct {
	mu      sync.Mutex
	written bytes.Buffer
	chunks  [][]byte
}

func (s *fakeShell) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.chunks) == 0 {
		return 0, io.EOF
	}
	c := s.chunks[0]
	s.chunks = s.chunks[1:]
	return copy(p, c), nil
}
func (s *fakeShell) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.written.Write(p)
	s.mu.Unlock()
	return len(p), nil
}
func (s *fakeShell) Close() error { return nil }
func (s *fakeShell) writtenString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written.String()
}
func (s *fakeShell) pushChunk(chunk string) {
	s.mu.Lock()
	s.chunks = append(s.chunks, []byte(chunk))
	s.mu.Unlock()
}

type fakeCmdHandler struct {
	name  string
	block chan struct{}
	done  chan struct{}
	mu    sync.Mutex
	args  []string
	calls int
}

func (h *fakeCmdHandler) Name() string { return h.name }
func (h *fakeCmdHandler) Run(ctx context.Context, inv *termcmd.Invocation) int {
	h.mu.Lock()
	h.calls++
	h.args = append([]string(nil), inv.Args...)
	h.mu.Unlock()
	if h.block != nil {
		select {
		case <-h.block:
		case <-ctx.Done():
			return 130
		}
	}
	if h.done != nil {
		h.done <- struct{}{}
	}
	return 0
}
func (h *fakeCmdHandler) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func wiredTab(t *testing.T, h *fakeCmdHandler) (*terminalTab, *fakeShell, *fakeScreen, terminal.Options) {
	t.Helper()
	a := readyApp(demoHosts...)
	a.cmdHandlers = []termcmd.Handler{h}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &fakeShell{}
	scr := &fakeScreen{}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	tb.cmdHost.w = scr
	return tb, sh, scr, opts
}

func TestWireCommandsInterceptsAndRestoresThePrompt(t *testing.T) {
	h := &fakeCmdHandler{name: "xup", done: make(chan struct{}, 1)}
	_, sh, scr, opts := wiredTab(t, h)

	// The widget writes what was typed; the shell echoes it, and the screen
	// shows prompt + line.
	if _, err := opts.Conn.Write([]byte("xup -f a.txt")); err != nil {
		t.Fatal(err)
	}
	if got := sh.writtenString(); got != "xup -f a.txt" {
		t.Fatalf("shell got %q", got)
	}
	scr.setText("user@host:~$ xup -f a.txt")

	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was not taken for the handler line")
	}
	if got := sh.writtenString(); got != "xup -f a.txt\x15" {
		t.Fatalf("after intercept the shell has %q, want the line and ^U", got)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran before the shell answered ^U")
	}

	// The shell answers ^U with a fresh prompt: the widget reads it...
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	n, err := opts.Conn.Read(buf)
	if err != nil || string(buf[:n]) != "user@host:~$ " {
		t.Fatalf("Read = %q %v", buf[:n], err)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran before the widget had the prompt on screen")
	}

	// ...and reads again, which is the moment the widget has taken the prompt
	// in: wipe the line, run the handler, put a prompt back.
	scr.setText("user@host:~$ ")
	if _, err := opts.Conn.Read(buf); err != io.EOF {
		t.Fatalf("second Read = %v", err)
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("the handler never ran")
	}
	waitFed(t, scr, "\r\x1b[K\r\nuser@host:~$ ")

	h.mu.Lock()
	args := h.args
	h.mu.Unlock()
	if len(args) != 2 || args[0] != "-f" || args[1] != "a.txt" {
		t.Fatalf("args = %q", args)
	}
	if got := sh.writtenString(); got != "xup -f a.txt\x15" {
		t.Fatalf("the engine sent more than ^U: %q", got)
	}
}

func TestWireCommandsHoldsTypeaheadWhileBusy(t *testing.T) {
	h := &fakeCmdHandler{name: "xup", block: make(chan struct{}), done: make(chan struct{}, 1)}
	_, sh, scr, opts := wiredTab(t, h)

	opts.Conn.Write([]byte("xup a.txt"))
	scr.setText("user@host:~$ xup a.txt")
	opts.OnKey(0, ui.KeyEnter)
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	opts.Conn.Read(buf)
	scr.setText("user@host:~$ ")
	opts.Conn.Read(buf) // begins the handler

	// Typed while the handler runs: kept, not sent.
	if _, err := opts.Conn.Write([]byte("ls")); err != nil {
		t.Fatal(err)
	}
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter while busy is swallowed")
	}
	if got := sh.writtenString(); got != "xup a.txt\x15" {
		t.Fatalf("bytes leaked to the shell while busy: %q", got)
	}

	close(h.block)
	<-h.done
	waitFed(t, scr, "\r\x1b[K\r\nuser@host:~$ ")
	if got := sh.writtenString(); got != "xup a.txt\x15ls\r" {
		t.Fatalf("typeahead not replayed: %q", got)
	}
}

func TestWireCommandsLeavesShortcutsAndOtherKeysAlone(t *testing.T) {
	h := &fakeCmdHandler{name: "xup"}
	_, sh, _, opts := wiredTab(t, h)

	if opts.OnKey(ui.Super, ui.KeyEnter) {
		t.Fatal("a Super shortcut is the app's, not the layer's")
	}
	if opts.OnKey(0, ui.KeyEscape) {
		t.Fatal("an idle key that means nothing to the layer must pass")
	}
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter on an empty line is the shell's")
	}
	if sh.writtenString() != "" {
		t.Fatalf("the idle layer wrote to the shell: %q", sh.writtenString())
	}
}

// waitFed waits until the screen has been fed exactly want.
func waitFed(t *testing.T, scr *fakeScreen, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if scr.fedString() == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("screen fed %q, want %q", scr.fedString(), want)
}

// TestWireCommandsPasteThroughShellConn: with nothing running, a bracketed
// paste is the user's bytes and reaches the shell untouched — dropping the
// block is the busy path's business (Session.filterTypeahead). What the paste
// must not do is read as a typed line: Enter is still the shell's.
func TestWireCommandsPasteThroughShellConn(t *testing.T) {
	h := &fakeCmdHandler{name: "xup"}
	_, sh, _, opts := wiredTab(t, h)

	const paste = "\x1b[200~a\rb\x1b[201~"
	if _, err := opts.Conn.Write([]byte(paste)); err != nil {
		t.Fatal(err)
	}
	if got := sh.writtenString(); got != paste {
		t.Fatalf("shell got %q, want the paste untouched", got)
	}
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter after a paste block must pass to the shell")
	}
	if sh.writtenString() != paste {
		t.Fatalf("the layer wrote to the shell: %q", sh.writtenString())
	}
	if h.callCount() != 0 {
		t.Fatal("a pasted command was intercepted")
	}
}

// TestEngineDecideMdview: mdview is registered in the window's engine, shell
// syntax around it still goes to the remote shell, and a longer word is not
// the command (issue #4 plan §6 case 11).
func TestEngineDecideMdview(t *testing.T) {
	eng := readyApp(demoHosts...).cmdEngine()

	dec := eng.Decide("mdview a.md")
	if dec.Verdict != termcmd.VerdictRun || dec.Handler == nil || dec.Handler.Name() != "mdview" {
		t.Fatalf("mdview line = %+v", dec)
	}
	if len(dec.Inv.Args) != 1 || dec.Inv.Args[0] != "a.md" {
		t.Fatalf("args = %q", dec.Inv.Args)
	}
	if d := eng.Decide("mdview a.md; ls"); d.Verdict != termcmd.VerdictNote || d.Handler != nil {
		t.Fatalf("mdview with shell syntax = %+v", d)
	}
	if d := eng.Decide("mdviewer a.md"); d.Verdict != termcmd.VerdictPass {
		t.Fatalf("mdviewer = %+v", d)
	}
}

// The bytes a bash 5.2 login shell on the other end wrote, captured in a real
// PTY: the prompt, the init line read with the PTY's echo off (so readline
// neither echoes nor draws it), the init's own clear of the prompt row, and the
// prompt again. Nothing of the init line is in the stream.
const initTranscriptInvisible = "\x1b[?2004hdev@devbox:~$ \x1b[?2004l\r\r\n\x1b[1A\x1b[2K\x1b[?2004hdev@devbox:~$ "

// The bytes the old init line produced (issue #18): written before the shell
// was reading, so the kernel echoed it in canonical mode, readline echoed it
// again after the prompt, and the single-row clear left the rest on screen.
const initTranscriptResidue = " alias ls >/dev/null 2>&1 || alias ls='ls --color=auto'; printf '\r\033[1A\033[2K'\r\n" +
	"\x1b[?2004hdev@devbox:~$  alias ls >/dev/null 2>&1 || alias ls='ls --color=auto'; printf '\r\033[1A\033[2K'\r\n" +
	"\x1b[?2004l\r\r\x1b[1A\x1b[2K\x1b[?2004hdev@devbox:~$ "

// TestInitLeavesACleanScreenAtAnyWidth is issue #18's third symptom, replayed
// through the real terminal engine: the new init line leaves the screen exactly
// as it was (the prompt alone) at 40, 80 and 200 columns, and the line typed
// afterwards still passes the screen cross-check.
func TestInitLeavesACleanScreenAtAnyWidth(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	for _, cols := range []int{40, 80, 200} {
		term := newTestTerminal(t)
		term.Resize(cols, 24)
		term.Feed([]byte(initTranscriptInvisible))
		if got := strings.TrimSpace(term.Text()); got != "dev@devbox:~$" {
			t.Fatalf("cols=%d: screen after the init line = %q, want just the prompt", cols, got)
		}
		term.Feed([]byte("xdn schema.json"))
		if _, ok := termcmd.ScreenPrompt(term.Text(), "xdn schema.json"); !ok {
			t.Fatalf("cols=%d: the cross-check failed on a clean screen: %q", cols, term.Text())
		}
		term.Close()
	}
}

// The old init line is the residue the issue pasted: the same bytes at 80
// columns leave the echoed line on screen joined to the prompt row.
func TestOldInitLeftResidue(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	term := newTestTerminal(t)
	term.Resize(80, 24)
	term.Feed([]byte(initTranscriptResidue))
	if got := term.Text(); !strings.Contains(got, "alias ls") {
		t.Fatalf("the old transcript no longer reproduces the residue: %q", got)
	}
	term.Close()
}

// TestShellConnTerminalRepliesAreNotTyping: the widget answers the remote's
// terminal queries on the same Conn the user's keys go through — verified with
// the real widget (ghostty-vt, mygo v0.8.3): DA1 -> "\x1b[?62;22c", DA2 ->
// "\x1b[>1;10;0c", DSR -> "\x1b[1;1R", DECRQM -> "\x1b[?2026;2$y", colour
// scheme -> "\x1b[?997;1n", XTVERSION -> "\x1bP>|libghostty\x1b\\", colour
// reports as OSC. Those bytes are the shell's, not the user's: they have to
// reach the shell, and the line tracker must not see them. Seen as typing they
// set the line unknown, and every client-side command typed afterwards was
// handed to the remote shell (issue #18). A key the tracker cannot mirror still
// makes the line unknown.
func TestShellConnTerminalRepliesAreNotTyping(t *testing.T) {
	h := &fakeCmdHandler{name: "xdn"}
	_, sh, scr, opts := wiredTab(t, h)

	reports := []string{
		"\x1b[?62;22c", "\x1b[>1;10;0c", "\x1b[1;1R", "\x1b[?2026;2$y",
		"\x1b[?997;1n", "\x1bP>|libghostty\x1b\\", "\x1b]11;rgb:0000/0000/0000\x07",
	}
	for _, r := range reports {
		if _, err := opts.Conn.Write([]byte(r)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := sh.writtenString(), strings.Join(reports, ""); got != want {
		t.Fatalf("the shell got %q, want every report passed through: %q", got, want)
	}
	if _, err := opts.Conn.Write([]byte("xdn schema.json")); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ xdn schema.json")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("a terminal report made the line unknown: the client command went to the shell")
	}

	// An arrow key is still the user's, and still makes the line unknown.
	h2 := &fakeCmdHandler{name: "xdn"}
	_, _, scr2, opts2 := wiredTab(t, h2)
	opts2.Conn.Write([]byte("xdn "))
	opts2.Conn.Write([]byte("\x1b[A"))
	scr2.setText("user@host:~$ xdn schema.json")
	if opts2.OnKey(0, ui.KeyEnter) {
		t.Fatal("an arrow key must leave the line unknown, not be filtered as a report")
	}
}

// TestCompleterInsertKeepsTheTrackerInStep is the same failure from the other
// writer: a candidate accepted with Tab is put into the shell's line through
// Send (off the write path), so the session's tracker has to be told the same
// bytes or the Enter after it fails the screen cross-check and the line goes to
// the remote shell (issue #18).
func TestCompleterInsertKeepsTheTrackerInStep(t *testing.T) {
	h := &fakeCmdHandler{name: "kubectl", done: make(chan struct{}, 1)}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{h}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &fakeShell{}
	scr := &fakeScreen{}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	tb.cmdHost.w = scr
	seedRecord(t, a, "prod", "kubectl get pods")

	if _, err := opts.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	if cands := tb.completer.Suggest(); len(cands) != 1 || cands[0].Insert != "ectl get pods" {
		t.Fatalf("candidates = %+v", cands)
	}
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab reached the completer: it belongs to the shell")
	}
	tb.completer.Refresh()
	if !opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 did not reach the completer")
	}
	if got := sh.writtenString(); got != "kubectl get pods" {
		t.Fatalf("the shell got %q, want the completed line", got)
	}
	scr.setText("user@host:~$ kubectl get pods")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter after a completer insert was not taken (tracker out of step)")
	}
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	if _, err := opts.Conn.Read(buf); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ ")
	if _, err := opts.Conn.Read(buf); err != io.EOF {
		t.Fatalf("second Read = %v", err)
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("the handler never ran")
	}
	h.mu.Lock()
	args := h.args
	h.mu.Unlock()
	if len(args) != 2 || args[0] != "get" || args[1] != "pods" {
		t.Fatalf("args = %q, want the completed line's operands", args)
	}
}

// resizeShell is a fakeShell that also records what a Conn forwards to the
// remote PTY (issue #19). Its Read blocks while block is open so the widget's
// reader does not see EOF and close the terminal while the test resizes it.
type resizeShell struct {
	fakeShell
	mu    sync.Mutex
	sizes [][2]int
	block chan struct{}
}

func (s *resizeShell) Read(p []byte) (int, error) {
	if s.block != nil {
		<-s.block
	}
	return s.fakeShell.Read(p)
}

func (s *resizeShell) Resize(cols, rows int) error {
	s.mu.Lock()
	s.sizes = append(s.sizes, [2]int{cols, rows})
	s.mu.Unlock()
	return nil
}

func (s *resizeShell) sizesSeen() [][2]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]int(nil), s.sizes...)
}

// TestShellConnForwardsResizeFromTheWidget is issue #19: the widget looks for
// Resize on its Conn by type assertion and calls it on every layout; before
// this the Conn had no such method, so the remote PTY kept the 80x24 it was
// opened with however the window was resized.
func TestShellConnForwardsResizeFromTheWidget(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &resizeShell{block: make(chan struct{})}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)

	term, err := terminal.New(terminal.Options{Conn: opts.Conn})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() {
		close(sh.block)
		term.Close()
	})

	// The widget's own layout resize reaches the shell.
	term.Resize(100, 40)
	waitTrue(t, "the widget's resize to reach the shell", func() bool {
		sz := sh.sizesSeen()
		return len(sz) >= 1 && sz[len(sz)-1] == [2]int{100, 40}
	})
	term.Resize(132, 50)
	waitTrue(t, "the second resize to reach the shell", func() bool {
		sz := sh.sizesSeen()
		return len(sz) >= 1 && sz[len(sz)-1] == [2]int{132, 50}
	})
}

// TestShellConnResizeWithoutAResizableShell: a Conn with nothing behind it that
// knows how to resize (a fake, a local shell, a nil session) still offers
// Resize — the widget only asks a Conn that has the method — and ignores the
// size instead of panicking.
func TestShellConnResizeWithoutAResizableShell(t *testing.T) {
	a := completerTestApp(t)
	type resizable interface {
		Resize(cols, rows int) error
	}
	for _, tc := range []struct {
		name  string
		shell io.ReadWriter
	}{
		{"a shell without Resize", &fakeShell{}},
		{"no shell at all", nil},
	} {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		var opts terminal.Options
		a.wireCommands(tb, tc.shell, &opts)
		r, ok := opts.Conn.(resizable)
		if !ok {
			t.Fatalf("%s: the Conn has no Resize, the widget would never tell it the size", tc.name)
		}
		if err := r.Resize(100, 40); err != nil {
			t.Fatalf("%s: Resize = %v, want nil", tc.name, err)
		}
		// A size that is not a size is ignored, not passed on.
		if err := r.Resize(0, 40); err != nil {
			t.Fatalf("%s: Resize(0, 40) = %v, want nil", tc.name, err)
		}
	}
}
