package gui

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// The terminal takes text from an input method, not only keys: mygo's widget
// hands Options.Conn the UTF-8 bytes whatever produced them (plugins/terminal
// view.go: `typed`, the InputText branch of `input`). Nothing between the
// widget and the shell may narrow them: shellConn.Write hands them to
// termcmd's tracker and on to the shell as they came (internal/gui/termcmd.go).
// These tests pin that end of the contract at the widget: what an input method
// commits reaches the shell as UTF-8, never '?' and never nothing, and the
// screen shows it.
//
// A bug here is silent on an ASCII keyboard: every key is one byte of ASCII,
// so a `byte`-for-`rune` shortcut (a `c < 0x80` guard, a rune cast, a
// re-encoding) reads as working until somebody types Chinese.

// echoShell stands in for the shell at the other end of a terminal: it keeps
// every byte the widget sent and echoes it back, as a shell with the PTY's
// echo on does, so the screen shows what was typed.
type echoShell struct {
	mu     sync.Mutex
	got    bytes.Buffer
	chunks chan []byte
	done   chan struct{}
	once   sync.Once
}

func newEchoShell() *echoShell {
	return &echoShell{chunks: make(chan []byte, 64), done: make(chan struct{})}
}

func (s *echoShell) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.got.Write(p)
	s.mu.Unlock()
	s.push(append([]byte(nil), p...))
	return len(p), nil
}

// push hands one chunk of the shell's output to the widget's reader.
func (s *echoShell) push(b []byte) {
	select {
	case s.chunks <- b:
	case <-s.done:
	}
}

func (s *echoShell) Read(p []byte) (int, error) {
	select {
	case c := <-s.chunks:
		return copy(p, c), nil
	case <-s.done:
		return 0, io.EOF
	}
}

func (s *echoShell) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}

func (s *echoShell) writtenString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got.String()
}

// cjkTab builds one live tab the way the window does: wireCommands and
// attachTerminal (so the widget has the app's theme, its own Conn and the
// OnKey hook), over sh, with the keyboard on the terminal. The handler is a
// fake xdn.
func cjkTab(t *testing.T, sh *echoShell) (*App, *terminalTab, *ui.Tester, *fakeCmdHandler) {
	t.Helper()
	h := &fakeCmdHandler{name: "xdn", done: make(chan struct{}, 1)}
	a, tb, tt := cjkTabWith(t, sh, h)
	return a, tb, tt, h
}

// cjkTabWith is cjkTab with the handler the test drives (a blocking one, to
// type while it runs).
func cjkTabWith(t *testing.T, sh *echoShell, h termcmd.Handler) (*App, *terminalTab, *ui.Tester) {
	t.Helper()
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{h}
	tb := &terminalTab{id: 1, host: "prod", label: "prod", status: tabConnecting, forwardPane: newForwardPane()}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	if !a.attachTerminal(tb, opts) {
		t.Fatal("attachTerminal failed")
	}
	cleanupTerminalTab(t, tb, sh)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatalf("the terminal did not take the keyboard: %v", tt.Texts())
	}
	return a, tb, tt
}

// cleanupTerminalTab closes what a tab was wired with, the completer first: it
// commits the pending capture and flushes the history file, so a test's temp
// directory can be removed on Windows.
func cleanupTerminalTab(t *testing.T, tb *terminalTab, sh *echoShell) {
	t.Helper()
	t.Cleanup(func() {
		if tb.completer != nil {
			_ = tb.completer.Close()
		}
		if tb.cmds != nil {
			tb.cmds.Close()
		}
		if tb.term != nil {
			_ = tb.term.Close()
		}
		_ = sh.Close()
	})
}

// waitShellGot waits until the shell has received want, and reports what it
// got: the widget writes the input queue on its own goroutine, so the bytes
// arrive a moment after the frame that typed them.
func waitShellGot(t *testing.T, sh *echoShell, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := sh.writtenString()
		if got == want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the shell got %q, want %q", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitScreen waits until the terminal's screen ends with want (trailing blank
// cells trimmed): the shell's echo has to come back down Read and into the VT
// before it is there.
func waitScreen(t *testing.T, term *terminal.Terminal, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := strings.TrimRight(term.Text(), " \t\r\n")
		if strings.HasSuffix(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen shows %q, want it to end with %q", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// assertUTF8 checks that what the shell got is exactly want, byte for byte: no
// '?' substitution, no empty write, and valid UTF-8.
func assertUTF8(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: the shell got %q (bytes % x), want %q (% x)", what, got, []byte(got), want, []byte(want))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("%s: the shell got invalid UTF-8 %q (bytes % x)", what, got, []byte(got))
	}
	if strings.ContainsRune(got, '?') {
		t.Fatalf("%s: a rune arrived as '?': %q", what, got)
	}
}

const cjkPrompt = "user@host:~$ "

// TestTerminalInputMethodCommitOfAWholeWord is the input method's commit: the
// IME hands the widget one string of several characters (view.go `typed`,
// sendText), which is the path a Chinese, Japanese or Korean word takes when
// the candidate is chosen.
func TestTerminalInputMethodCommitOfAWholeWord(t *testing.T) {
	sh := newEchoShell()
	_, tb, tt, _ := cjkTab(t, sh)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	const word = "中文命令"
	tt.Type(word) // one InputText event, as an input method commits
	tt.Frame()

	got := waitShellGot(t, sh, word)
	assertUTF8(t, "whole-word commit", got, word)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != utf8.RuneCountInString(word) {
		t.Fatalf("the shell got %d runes of %q, want %d", utf8.RuneCountInString(got), got, utf8.RuneCountInString(word))
	}
	// The shell's echo of the line is on the screen, uncut and unmangled.
	screen := waitScreen(t, tb.term, cjkPrompt+word)
	if !strings.Contains(screen, cjkPrompt+word) {
		t.Fatalf("the screen shows %q, want the prompt and %q", screen, word)
	}
}

// TestTerminalTakesCJKOneRuneAtATime is the other half: an input method that
// commits one character per key stroke, with full-width punctuation and an
// emoji (four UTF-8 bytes, a surrogate pair to Windows). Each commit is a
// single rune, which mygo encodes as a key event carrying the text
// (keys.go keyOfRune: no US key types it).
func TestTerminalTakesCJKOneRuneAtATime(t *testing.T) {
	sh := newEchoShell()
	_, tb, tt, _ := cjkTab(t, sh)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	runes := []string{"中", "文", "，", "Ａ", "😀"}
	for _, r := range runes {
		tt.Type(r)
		tt.Frame()
	}
	const line = "中文，Ａ😀"
	got := waitShellGot(t, sh, line)
	assertUTF8(t, "rune at a time", got, line)
	for _, r := range runes {
		if !strings.Contains(got, r) {
			t.Fatalf("the shell is missing %q: %q (bytes % x)", r, got, []byte(got))
		}
	}
	screen := waitScreen(t, tb.term, cjkPrompt+line)
	if !strings.Contains(screen, cjkPrompt+line) {
		t.Fatalf("the screen shows %q, want the prompt and %q", screen, line)
	}
}

// TestTerminalCJKLineReachesTheShellAndIsNotIntercepted: a line with CJK in it
// is not a client-side command, so Enter passes to the shell with the bytes
// intact — the termcmd line layer (tracker over the same bytes) must not cut
// or block a line it cannot name.
func TestTerminalCJKLineReachesTheShellAndIsNotIntercepted(t *testing.T) {
	sh := newEchoShell()
	_, tb, tt, _ := cjkTab(t, sh)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	const line = "echo 你好"
	tt.Type(line)
	tt.Frame()
	waitShellGot(t, sh, line)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	got := waitShellGot(t, sh, line+"\r")
	assertUTF8(t, "CJK line and Enter", got, line+"\r")
	if tb.cmds.Busy() {
		t.Fatal("a line with CJK in it was taken for a client-side command")
	}
	waitScreen(t, tb.term, cjkPrompt+line)
}

// TestTerminalCJKClientCommandIsIntercepted: a client-side command whose
// argument is CJK is read off the same typed bytes (shellConn → termcmd's
// tracker, byte-wise but UTF-8-safe) and off the same screen cross-check
// (termcmd.screenPrompt), so the line is still taken from the shell and handed
// to the handler with its argument intact. A tracker that mirrored only ASCII
// would call the line unknown and let it go to the shell.
func TestTerminalCJKClientCommandIsIntercepted(t *testing.T) {
	sh := newEchoShell()
	_, tb, tt, h := cjkTab(t, sh)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	const line = "xdn 中文.txt"
	tt.Type(line)
	tt.Frame()
	waitShellGot(t, sh, line)
	// The shell's echo of the line is on the screen: the cross-check has an
	// echo to agree with, as it does when a human waits for it.
	waitScreen(t, tb.term, cjkPrompt+line)

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	// The line never goes to the shell: only the ^U that takes the shell's
	// own copy off its line buffer.
	got := waitShellGot(t, sh, line+"\x15")
	assertUTF8(t, "the intercepted CJK line", got, line+"\x15")

	// The shell redraws its prompt after the ^U, which is what starts the
	// handler.
	sh.push([]byte(cjkPrompt))
	tt.Frame()
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the CJK client-side command never ran")
	}
	h.mu.Lock()
	args := append([]string(nil), h.args...)
	h.mu.Unlock()
	if len(args) != 1 || args[0] != "中文.txt" {
		t.Fatalf("the handler's args = %q, want [中文.txt]", args)
	}
	if got := sh.writtenString(); got != line+"\x15" {
		t.Fatalf("the shell got more than the line and ^U: %q", got)
	}
}

// TestTerminalBusyKeepsTypedKeysAsTypeahead: while a client-side command runs,
// what the human types is held as typeahead and replayed once the handler ends
// (termcmd.Session.Typed). A key is only held if the widget types it: a key
// Options.OnKey takes sends neither its text nor its release (mygo
// plugins/terminal/view.go keyDown), so its bytes never reach the Conn and the
// session has nothing to hold. ASCII keys took that path and were lost, while
// an input method's text — which OnKey is never asked about — was held: the
// same typing, two results. Enter and Ctrl-C stay the session's own keys.
func TestTerminalBusyKeepsTypedKeysAsTypeahead(t *testing.T) {
	sh := newEchoShell()
	h := &fakeCmdHandler{name: "xdn", block: make(chan struct{}), done: make(chan struct{}, 1)}
	_, tb, tt := cjkTabWith(t, sh, h)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	// A client-side command runs and blocks: the keyboard is its typeahead's.
	tt.Type("xdn a.txt")
	tt.Frame()
	waitShellGot(t, sh, "xdn a.txt")
	waitScreen(t, tb.term, cjkPrompt+"xdn a.txt")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	waitShellGot(t, sh, "xdn a.txt\x15")
	sh.push([]byte(cjkPrompt)) // the prompt the shell redrew after ^U
	tt.Frame()
	start := time.Now()
	for h.callCount() == 0 && time.Since(start) < 3*time.Second {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	if h.callCount() == 0 || !tb.cmds.Busy() {
		t.Fatalf("the handler never started: calls=%d busy=%v", h.callCount(), tb.cmds.Busy())
	}

	// Typed while it runs: keys (ASCII) and an input method's text alike.
	const before = "xdn a.txt\x15"
	tt.TypeKey(0, ui.KeyL, "l")
	tt.TypeKey(0, ui.KeyS, "s")
	tt.Type("中文")
	tt.Frame()
	for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); {
		tt.Frame()
		if got := sh.writtenString(); got != before {
			t.Fatalf("typed bytes leaked to the shell while a handler ran: %q", got)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The handler ends: what was typed comes down the shell's line, in order,
	// the keys and the input method's text together.
	close(h.block)
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler never finished")
	}
	got := waitShellGot(t, sh, before+"ls中文")
	assertUTF8(t, "typeahead while a handler runs", got, before+"ls中文")
}

// askCmdHandler is a client-side command that asks the human one question, as
// xup does when a file exists already (termcmd's Terminal.Ask takes one key).
type askCmdHandler struct{ got chan byte }

func (h *askCmdHandler) Name() string { return "xdn" }

func (h *askCmdHandler) Run(ctx context.Context, inv *termcmd.Invocation) int {
	b, err := inv.Term.Ask(ctx, "覆盖? (y/n) ")
	if err != nil {
		return 1
	}
	h.got <- b
	return 0
}

// TestTerminalAskTakesTheAnswerKey: the one key a running handler asks for
// (termcmd.Session.Ask) has to come through the widget like any other key —
// Session.Typed hands it to the question (term.go Typed's askCh branch). An
// OnKey that took the key itself left Ask waiting for an answer the human had
// already given.
func TestTerminalAskTakesTheAnswerKey(t *testing.T) {
	sh := newEchoShell()
	h := &askCmdHandler{got: make(chan byte, 1)}
	_, tb, tt := cjkTabWith(t, sh, h)
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	tt.Type("xdn a.txt")
	tt.Frame()
	waitShellGot(t, sh, "xdn a.txt")
	waitScreen(t, tb.term, cjkPrompt+"xdn a.txt")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	waitShellGot(t, sh, "xdn a.txt\x15")
	sh.push([]byte(cjkPrompt)) // the prompt the shell redrew after ^U
	tt.Frame()
	start := time.Now()
	for !tb.cmds.Busy() && time.Since(start) < 3*time.Second {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	if !tb.cmds.Busy() {
		t.Fatal("the asking handler never started")
	}

	tt.TypeKey(0, ui.KeyY, "y")
	tt.Frame()
	select {
	case b := <-h.got:
		if b != 'y' {
			t.Fatalf("Ask got %q, want 'y'", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the answer key never reached Ask through the widget")
	}
}

// TestLocalTerminalTakesCJK: a local shell tab runs the same widget, the same
// shellConn and the same termcmd session over its own PTY (localPaneOptions,
// internal/gui/termcmd_local.go), so it takes the same text the same way.
func TestLocalTerminalTakesCJK(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	sh := newEchoShell()
	t.Cleanup(func() { _ = sh.Close() })
	loc := localShellForTest()
	tb := &terminalTab{id: 1, host: loc.Label, label: loc.Label, status: tabConnecting, forwardPane: newForwardPane()}
	tb.localShell = &loc
	opts := a.localPaneOptions(tb, sh)
	if tb.cmds == nil || tb.cmdHost == nil {
		t.Fatal("a local shell tab got no termcmd session")
	}
	if !a.attachTerminal(tb, opts) {
		t.Fatal("attachTerminal failed")
	}
	cleanupTerminalTab(t, tb, sh)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatalf("the local terminal did not take the keyboard: %v", tt.Texts())
	}
	sh.push([]byte(cjkPrompt))
	tt.Frame()

	tt.Type("本地终端") // a committed word
	tt.Frame()
	tt.Type("中") // and single runes
	tt.Frame()
	tt.Type("文")
	tt.Frame()

	const line = "本地终端中文"
	got := waitShellGot(t, sh, line)
	assertUTF8(t, "local terminal", got, line)
	waitScreen(t, tb.term, cjkPrompt+line)
}
