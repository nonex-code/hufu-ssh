package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// fakeAITerm is the Terminal a client-side handler sees, backed by the test's
// screen and shell: Feed draws on the screen, Send writes to the shell — so a
// test can tell which of the two the answer went to.
type fakeAITerm struct {
	scr *fakeScreen
	sh  *fakeShell
}

func (f *fakeAITerm) Cols() int                                 { return 80 }
func (f *fakeAITerm) Feed(b []byte)                             { f.scr.Feed(b) }
func (f *fakeAITerm) Send(b []byte)                             { _, _ = f.sh.Write(b) }
func (f *fakeAITerm) Text() string                              { return f.scr.fed.String() }
func (f *fakeAITerm) Ask(context.Context, string) (byte, error) { return 0, context.Canceled }

// aiAskApp is a window with a wired tab whose Copilot answers through a fake
// mux server (copilot_send): everything the terminal's `ai` command touches.
func aiAskApp(t *testing.T, reply string) (*App, *terminalTab, *fakeShell, *fakeScreen, *fakeSessionMux) {
	t.Helper()
	a, tb, sh, scr, _ := newAITerminalApp(t)
	f := startFakeSessionMux(t)
	f.copilotReply = reply
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)
	a.copilotOn = true
	a.aiPanel.sessionID = "s1"
	return a, tb, sh, scr, f
}

// TestAICmdInterceptedNotSentToShell: `ai <text>` is a client-side command.
// The line the human typed reaches the shell as typing and ^U takes it back;
// no carriage return ever follows it, so the remote shell never runs `ai`.
func TestAICmdInterceptedNotSentToShell(t *testing.T) {
	h := &fakeCmdHandler{name: "xup", done: make(chan struct{}, 1)}
	_, sh, scr, opts := wiredTab(t, h)

	if _, err := opts.Conn.Write([]byte("ai 看看磁盘")); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ ai 看看磁盘")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("the ai line was not taken by the layer")
	}
	if got := sh.writtenString(); got != "ai 看看磁盘\x15" {
		t.Fatalf("shell got %q, want the typed line then ^U, and no Enter", got)
	}
	if h.callCount() != 0 {
		t.Fatal("a handler ran for the ai line")
	}
}

// TestAICmdFeedsAnswerToTerminal: the answer comes back from the server's
// Copilot (copilot_send) and is drawn over the prompt with Feed — the shell
// never sees it.
func TestAICmdFeedsAnswerToTerminal(t *testing.T) {
	a, tb, sh, scr, f := aiAskApp(t, "磁盘还有 42% 空闲。")
	term := &fakeAITerm{scr: scr, sh: sh}

	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 0 {
		t.Fatalf("ai returned %d, want 0 (screen: %q)", code, scr.fed.String())
	}
	if c, ok := f.callFor("copilot_send"); !ok || c.Args["text"] != "看看磁盘" {
		t.Fatalf("copilot_send args = %v", c.Args)
	}
	if !strings.Contains(scr.fed.String(), "磁盘还有 42% 空闲。") {
		t.Fatalf("the answer never reached the screen: %q", scr.fed.String())
	}
	if strings.Contains(sh.writtenString(), "磁盘还有") {
		t.Fatalf("the answer was written to the shell: %q", sh.writtenString())
	}
	if a.aiConversationID != "conv-1" {
		t.Fatalf("the terminal turn did not adopt the server conversation: %q", a.aiConversationID)
	}
}

// TestAICmdNotEnabledSaysSo: with no Copilot configured the command says how
// to turn it on instead of failing silently.
func TestAICmdNotEnabledSaysSo(t *testing.T) {
	a, tb, sh, scr, _ := newAITerminalApp(t)
	a.copilotOn = false
	term := &fakeAITerm{scr: scr, sh: sh}
	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 1 {
		t.Fatalf("ai returned %d, want 1", code)
	}
	if !strings.Contains(scr.fed.String(), "AI 未启用") {
		t.Fatalf("the screen does not say the AI is off: %q", scr.fed.String())
	}
}

// TestAICmdBusySaysSo: while the panel's own turn runs, the command says so.
func TestAICmdBusySaysSo(t *testing.T) {
	a, tb, sh, scr, _ := aiAskApp(t, "ok")
	a.aiPanel.streaming = true
	term := &fakeAITerm{scr: scr, sh: sh}
	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 1 {
		t.Fatalf("ai returned %d, want 1", code)
	}
	if !strings.Contains(scr.fed.String(), "AI 正在忙") {
		t.Fatalf("the screen does not say the AI is busy: %q", scr.fed.String())
	}
	a.aiPanel.streaming = false
	// Once the panel stopped streaming the command runs again.
	code = aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"再来"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 0 {
		t.Fatalf("ai returned %d after the panel stopped streaming, want 0", code)
	}
}

// TestAICmdErrShown: a refused turn is shown as the failure it is.
func TestAICmdErrShown(t *testing.T) {
	a, tb, sh, scr, f := aiAskApp(t, "")
	f.copilotErr = "the model refused the request"
	term := &fakeAITerm{scr: scr, sh: sh}
	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 1 {
		t.Fatalf("ai returned %d, want 1", code)
	}
	if !strings.Contains(scr.fed.String(), "the model refused the request") {
		t.Fatalf("the failure was not shown: %q", scr.fed.String())
	}
}

// TestAICmdCtrlCCancels: Ctrl+C reaches the handler as a canceled ctx; the
// terminal says it was interrupted and the command exits 130.
func TestAICmdCtrlCCancels(t *testing.T) {
	a, tb, sh, scr, f := aiAskApp(t, "should not appear")
	f.copilotDelay = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	term := &fakeAITerm{scr: scr, sh: sh}
	done := make(chan int, 1)
	go func() {
		done <- aiCmd{}.Run(ctx, &termcmd.Invocation{
			Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
		})
	}()
	// Wait until the turn is in flight (termBusy is set on the main thread).
	waitGone(t, "the turn to start", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.aiPanel.termBusy
	})
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Fatalf("ai returned %d after Ctrl+C, want 130", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled turn never returned")
	}
	if !strings.Contains(scr.fed.String(), "（已中断）") {
		t.Fatalf("the screen does not say the turn was interrupted: %q", scr.fed.String())
	}
	if a.aiPanel.termBusy {
		t.Fatal("termBusy was left set after the cancelled turn")
	}
}

// TestAICmdTerminalTurnHoldsThePanel: a terminal turn keeps the panel's send
// button (termBusy) for as long as it runs — both turns share the server's
// conversation.
func TestAICmdTerminalTurnHoldsThePanel(t *testing.T) {
	a, tb, sh, scr, f := aiAskApp(t, "等一会儿")
	f.copilotDelay = 150 * time.Millisecond
	term := &fakeAITerm{scr: scr, sh: sh}
	done := make(chan int, 1)
	go func() {
		done <- aiCmd{}.Run(context.Background(), &termcmd.Invocation{
			Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
		})
	}()
	waitGone(t, "the terminal turn to start", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.aiPanel.termBusy
	})
	if code := <-done; code != 0 {
		t.Fatalf("ai returned %d, want 0", code)
	}
	a.mu.Lock()
	busy := a.aiPanel.termBusy
	a.mu.Unlock()
	if busy {
		t.Fatal("termBusy was left set after the turn")
	}
}
