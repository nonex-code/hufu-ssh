package gui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/ai"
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
func (f *fakeAITerm) Text() string                              { return f.scr.Text() }
func (f *fakeAITerm) Ask(context.Context, string) (byte, error) { return 0, context.Canceled }

// stubTermSession stands in for an ai.Session: the test decides which frames
// arrive, and the stub records what the command did to the session — Send,
// Stop, and whether Snapshot was taken before Close.
type stubTermSession struct {
	mu       sync.Mutex
	sent     []string
	reply    []ai.FrameDelta // queued by Send
	frames   chan ai.FrameDelta
	snapshot []*model.Message
	cp       *window.Compaction
	running  bool
	stopped  bool
	closes   int
	closed   bool
	snapLate bool // a Snapshot came after Close
}

func newStubTermSession() *stubTermSession {
	return &stubTermSession{
		frames:   make(chan ai.FrameDelta, 32),
		snapshot: []*model.Message{model.NewUserMessage("earlier")},
		cp:       &window.Compaction{Summary: "before", FirstKept: 1},
	}
}

func (s *stubTermSession) Send(ctx context.Context, text string) error {
	s.mu.Lock()
	s.sent = append(s.sent, text)
	s.running = true
	reply := append([]ai.FrameDelta(nil), s.reply...)
	s.mu.Unlock()
	if len(reply) > 0 {
		go func() {
			for _, d := range reply {
				s.frames <- d
			}
		}()
	}
	return nil
}

func (s *stubTermSession) Deltas() <-chan ai.FrameDelta { return s.frames }

func (s *stubTermSession) Snapshot() []*model.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.snapLate = true
	}
	return s.snapshot
}

func (s *stubTermSession) Checkpoint() *window.Compaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.snapLate = true
	}
	return s.cp
}

func (s *stubTermSession) Stop() {
	s.mu.Lock()
	s.stopped, s.running = true, false
	s.mu.Unlock()
}

func (s *stubTermSession) Close() {
	s.mu.Lock()
	s.closes++
	if !s.closed {
		s.closed = true
		s.running = false
		close(s.frames)
	}
	s.mu.Unlock()
}

func (s *stubTermSession) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *stubTermSession) state() (sent []string, stops int, closes int, snapLate bool, running bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		stops = 1
	}
	return append([]string(nil), s.sent...), stops, s.closes, s.snapLate, s.running
}

// newAIAskApp is a window with a wired tab, an AI engine stand-in and a stub
// session: everything the terminal's `ai` command touches.
func newAIAskApp(t *testing.T) (*App, *terminalTab, *fakeShell, *fakeScreen, terminal.Options, *stubTermSession) {
	t.Helper()
	a, tb, sh, scr, opts := newAITerminalApp(t)
	a.aiEng = &ai.Engine{}
	a.aiPanel.sessionID = "s1"
	sess := newStubTermSession()
	a.aiTermSess = func([]*model.Message, *window.Compaction) aiTermSession { return sess }
	return a, tb, sh, scr, opts, sess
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

// TestAICmdFeedsAnswerToTerminal: the answer is drawn over the prompt with
// Feed, tool calls are summarised, and the transcript the next turn restores
// is the one this turn produced — read before the session is closed.
func TestAICmdFeedsAnswerToTerminal(t *testing.T) {
	a, _, sh, scr, _, sess := newAIAskApp(t)
	sess.reply = []ai.FrameDelta{
		{AppendText: "磁盘用了 42%\n"},
		{ToolCallStart: &ai.ToolCallStart{ID: "c1", Name: "ssh_exec"}},
		{ToolCallEnd: &ai.ToolCallEnd{ID: "c1", Name: "ssh_exec"}},
		{AppendText: "其余正常。"},
		{Done: true},
	}
	term := &fakeAITerm{scr: scr, sh: sh}

	if code := a.aiTerminalAsk(context.Background(), term, "看看磁盘"); code != 0 {
		t.Fatalf("ai returned %d, want 0", code)
	}
	fed := scr.fedString()
	for _, want := range []string{"磁盘用了 42%\r\n", "· ssh_exec\r\n", "· ssh_exec 完成\r\n", "其余正常。"} {
		if !strings.Contains(fed, want) {
			t.Fatalf("the screen was not fed %q: %q", want, fed)
		}
	}
	if strings.ContainsRune(fed, 0x1b) {
		t.Fatalf("the answer carries escape sequences: %q", fed)
	}
	sent, stops, closes, snapLate, _ := sess.state()
	if len(sent) != 1 || sent[0] != "看看磁盘" {
		t.Fatalf("the session got %q, want the text typed after ai", sent)
	}
	if stops != 0 || closes != 1 || snapLate {
		t.Fatalf("session stops=%d closes=%d snapshotAfterClose=%v, want 0/1/false", stops, closes, snapLate)
	}
	if len(a.aiPanel.transcript) != 1 || a.aiPanel.compaction == nil || a.aiPanel.compaction.Summary != "before" {
		t.Fatalf("the conversation was not written back: %d messages, cp=%+v", len(a.aiPanel.transcript), a.aiPanel.compaction)
	}
	if a.aiPanel.activeSession != nil {
		t.Fatal("activeSession was left set after the turn")
	}
	// The panel's own bubbles stay the panel's: the terminal's question is in
	// the transcript, not in aiPanel.messages (plan-11 §4.3).
	if len(a.aiPanel.messages) != 0 {
		t.Fatalf("the terminal's question was added to the panel's bubbles: %v", a.aiPanel.messages)
	}
}

// TestAICmdFeedDoesNotReachShell: the answer is drawn locally. None of it goes
// to the remote shell.
func TestAICmdFeedDoesNotReachShell(t *testing.T) {
	a, _, sh, scr, _, sess := newAIAskApp(t)
	sess.reply = []ai.FrameDelta{{AppendText: "ANSWER-TEXT"}, {Done: true}}
	term := &fakeAITerm{scr: scr, sh: sh}

	if code := a.aiTerminalAsk(context.Background(), term, "看看磁盘"); code != 0 {
		t.Fatalf("ai returned %d", code)
	}
	if !strings.Contains(scr.fedString(), "ANSWER-TEXT") {
		t.Fatalf("the screen never got the answer: %q", scr.fedString())
	}
	if strings.Contains(sh.writtenString(), "ANSWER-TEXT") {
		t.Fatalf("the answer reached the shell: %q", sh.writtenString())
	}
}

// TestAICmdDecision: `ai 看看磁盘` is a bare client-side command; shell syntax
// around it hands the whole line to the shell; $ does not — the sentence still
// goes to the AI as text.
func TestAICmdDecision(t *testing.T) {
	eng := readyApp(demoHosts...).cmdEngine()

	dec := eng.Decide("ai 看看磁盘")
	if dec.Verdict != termcmd.VerdictRun || dec.Handler == nil || dec.Handler.Name() != "ai" {
		t.Fatalf("ai line = %+v", dec)
	}
	if len(dec.Inv.Args) != 1 || dec.Inv.Args[0] != "看看磁盘" {
		t.Fatalf("args = %q", dec.Inv.Args)
	}
	if d := eng.Decide("ai 看看; ls"); d.Verdict != termcmd.VerdictNote || d.Handler != nil {
		t.Fatalf("ai line with shell syntax = %+v", d)
	}
	if d := eng.Decide("ai 看看 $HOME"); d.Verdict != termcmd.VerdictRun || d.Inv == nil || !d.Inv.Dollar {
		t.Fatalf("ai line with $ = %+v", d)
	}
	if d := eng.Decide("ai"); d.Verdict != termcmd.VerdictRun {
		t.Fatalf("bare ai = %+v", d)
	}
	if d := eng.Decide("echo ai"); d.Verdict != termcmd.VerdictPass {
		t.Fatalf("echo ai = %+v", d)
	}
}

// TestAICmdBusySaysSo: while the panel streams, the terminal says so instead of
// dropping the question. The busy test is the panel's streaming flag and
// nothing else — a freshly replaced engine session says nothing about it.
func TestAICmdBusySaysSo(t *testing.T) {
	a, _, sh, scr, _, sess := newAIAskApp(t)
	term := &fakeAITerm{scr: scr, sh: sh}

	a.aiPanel.streaming = true
	// The engine's current session is gone (a fresh engine, e.cur replaced by
	// RestoreSession in the real window): its Running() cannot be asked and
	// must not be what decides.
	a.aiEng = &ai.Engine{}
	if code := a.aiTerminalAsk(context.Background(), term, "看看磁盘"); code != 1 {
		t.Fatalf("ai returned %d while the panel streamed, want 1", code)
	}
	if !strings.Contains(scr.fedString(), "正在忙") {
		t.Fatalf("no busy message: %q", scr.fedString())
	}
	if sent, _, _, _, _ := sess.state(); len(sent) != 0 {
		t.Fatalf("the session was sent %q while the panel streamed", sent)
	}

	// Once the panel is done the same window accepts the question.
	a.aiPanel.streaming = false
	sess.reply = []ai.FrameDelta{{AppendText: "ok"}, {Done: true}}
	if code := a.aiTerminalAsk(context.Background(), term, "看看磁盘"); code != 0 {
		t.Fatalf("ai returned %d after the panel stopped streaming, want 0", code)
	}
}

// TestAICmdRestoresPrompt: the command layer puts the prompt back after the
// handler returns, so the next `ai` line can be typed right away.
func TestAICmdRestoresPrompt(t *testing.T) {
	_, _, sh, scr, opts, sess := newAIAskApp(t)
	sess.reply = []ai.FrameDelta{{AppendText: "好了"}, {Done: true}}

	runAICmdInTerminal(t, "ai 看看磁盘", sh, scr, opts)
	waitFor(t, "the handler to finish and the prompt to come back", func() bool {
		return strings.HasSuffix(scr.fedString(), "\r\nuser@host:~$ ")
	})
	if fed := scr.fedString(); !strings.Contains(fed, "好了") {
		t.Fatalf("the answer never reached the screen: %q", fed)
	}
	if got := sh.writtenString(); got != "ai 看看磁盘\x15" {
		t.Fatalf("shell got %q, want the typed line and ^U only", got)
	}
}

// TestAICmdEmptyShowsUsage: `ai` with nothing after it prints the usage and
// returns the usage exit code.
func TestAICmdEmptyShowsUsage(t *testing.T) {
	term := &fakeAITerm{scr: &fakeScreen{}, sh: &fakeShell{}}
	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{Term: term})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got := term.scr.fedString(); !strings.Contains(got, "用法") || !strings.Contains(got, "ai ") {
		t.Fatalf("usage = %q", got)
	}
}

// TestAICmdNotEnabledSaysSo: with no AI configured the command says how to turn
// it on instead of failing silently.
func TestAICmdNotEnabledSaysSo(t *testing.T) {
	a, tb, sh, scr, _, _ := newAIAskApp(t)
	a.aiEng = nil
	term := &fakeAITerm{scr: scr, sh: sh}
	code := aiCmd{}.Run(context.Background(), &termcmd.Invocation{
		Args: []string{"看看磁盘"}, Term: term, Env: &xferDeps{a: a, tb: tb},
	})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got := scr.fedString(); !strings.Contains(got, "AI 未启用") {
		t.Fatalf("message = %q", got)
	}
}

// TestAICmdCtrlCCancels: Ctrl+C while the terminal's `ai` runs cancels the
// handler's context, the command returns 130, and the session is stopped for
// real — Running() goes false, which a canceled context alone does not do.
func TestAICmdCtrlCCancels(t *testing.T) {
	a, _, sh, scr, opts, sess := newAIAskApp(t)
	// No reply is queued: the turn is still running.

	runAICmdInTerminal(t, "ai 看看磁盘", sh, scr, opts)
	waitFor(t, "the handler to start the turn", func() bool {
		sent, _, _, _, running := sess.state()
		return len(sent) == 1 && running
	})

	if !opts.OnKey(ui.Ctrl, ui.KeyC) {
		t.Fatal("Ctrl+C was not taken while the command ran")
	}
	waitFor(t, "the command to stop the session", func() bool {
		_, stops, _, _, running := sess.state()
		return stops == 1 && !running
	})
	if running := sess.Running(); running {
		t.Fatal("session.Running() is still true after Ctrl+C")
	}
	waitFor(t, "the cancel message on the screen", func() bool {
		return strings.Contains(scr.fedString(), "已中断")
	})
	if a.aiPanel.activeSession != nil {
		t.Fatal("activeSession was left set after the cancel")
	}
	// The prompt comes back once the handler returns.
	waitFor(t, "the prompt to come back", func() bool {
		return strings.HasSuffix(scr.fedString(), "\r\nuser@host:~$ ")
	})
}

// TestAICmdErrDeltaShown: a failed turn arrives as its own frame — no text,
// no Done — so the terminal must draw it where it arrives and return a failing
// exit code. Otherwise a dead network or a bad key looks like a silent
// success.
func TestAICmdErrDeltaShown(t *testing.T) {
	a, _, sh, scr, _, sess := newAIAskApp(t)
	sess.reply = []ai.FrameDelta{{Err: errors.New("boom: model call failed")}, {Done: true}}
	term := &fakeAITerm{scr: scr, sh: sh}

	if code := a.aiTerminalAsk(context.Background(), term, "看看磁盘"); code != 1 {
		t.Fatalf("exit code = %d, want 1 for a failed turn", code)
	}
	if got := scr.fedString(); !strings.Contains(got, "boom: model call failed") {
		t.Fatalf("the failure was not shown: %q", got)
	}
	if a.aiPanel.termBusy {
		t.Fatal("termBusy was left set after a failed turn")
	}
}

// TestAICmdTerminalTurnHoldsThePanel: while the terminal's `ai` answers, the
// panel may not start a second turn — both would restore the same transcript
// and the later write-back would drop the other.
func TestAICmdTerminalTurnHoldsThePanel(t *testing.T) {
	a, _, sh, scr, opts, sess := newAIAskApp(t)

	runAICmdInTerminal(t, "ai 看看磁盘", sh, scr, opts)
	waitFor(t, "the terminal turn to start", func() bool {
		sent, _, _, _, running := sess.state()
		return len(sent) == 1 && running
	})
	if !a.aiPanel.termBusy {
		t.Fatal("the panel was not told the terminal is answering")
	}

	a.aiPanel.input = "另一个问题"
	a.aiSend()
	if sent, _, _, _, _ := sess.state(); len(sent) != 1 {
		t.Fatalf("the panel started a second turn while the terminal was answering: %q", sent)
	}
	if len(a.aiPanel.messages) != 0 || a.aiPanel.input != "另一个问题" {
		t.Fatalf("the panel took the input: %d messages, input %q", len(a.aiPanel.messages), a.aiPanel.input)
	}

	// When the terminal's turn ends the panel is released. The prompt coming
	// back is the last thing the handler does, so once it is on the screen
	// the panel's state is already settled.
	sess.frames <- ai.FrameDelta{AppendText: "好了"}
	sess.frames <- ai.FrameDelta{Done: true}
	waitFor(t, "the prompt to come back", func() bool {
		return strings.HasSuffix(scr.fedString(), "\r\nuser@host:~$ ")
	})
	if a.aiPanel.termBusy {
		t.Fatal("the panel was not released when the terminal turn ended")
	}
}

// runAICmdInTerminal drives one line through the tab's command layer the way
// the terminal does: the typed bytes, Enter, the shell's redrawn prompt, and
// the handler starting.
func runAICmdInTerminal(t *testing.T, line string, sh *fakeShell, scr *fakeScreen, opts terminal.Options) {
	t.Helper()
	if _, err := opts.Conn.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ " + line)
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was not taken for the ai line")
	}
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	if _, err := opts.Conn.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	scr.setText("user@host:~$ ")
	_, _ = opts.Conn.Read(buf) // the widget has the prompt: the handler begins
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
