package gui

import (
	"bytes"
	"context"
	"io"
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
