package termcmd

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTerm struct {
	cols int
	// sess is the session that owns this terminal: Ask is a question to the
	// human, so it goes through the session that knows one is being waited on.
	sess *Session

	mu     sync.Mutex
	fed    []string
	sent   []string
	screen string
}

func (f *fakeTerm) Cols() int { return f.cols }
func (f *fakeTerm) Ask(ctx context.Context, prompt string) (byte, error) {
	if f.sess == nil {
		return 0, errors.New("no session")
	}
	return f.sess.Ask(ctx, prompt)
}
func (f *fakeTerm) Feed(b []byte) {
	f.mu.Lock()
	f.fed = append(f.fed, string(b))
	f.mu.Unlock()
}
func (f *fakeTerm) Send(b []byte) {
	f.mu.Lock()
	f.sent = append(f.sent, string(b))
	f.mu.Unlock()
}
func (f *fakeTerm) Text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen
}
func (f *fakeTerm) fedText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.fed, "")
}
func (f *fakeTerm) sentText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sent, "")
}

type fakeHandler struct {
	name   string
	code   int
	got    chan *Invocation
	block  chan struct{}
	finish chan struct{}
	mu     sync.Mutex
	calls  int
}

func newFakeHandler(name string) *fakeHandler {
	return &fakeHandler{name: name, got: make(chan *Invocation, 4), finish: make(chan struct{}, 4)}
}

func (h *fakeHandler) Name() string { return h.name }
func (h *fakeHandler) Run(ctx context.Context, inv *Invocation) int {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	h.got <- inv
	defer func() { h.finish <- struct{}{} }()
	if h.block != nil {
		select {
		case <-h.block:
		case <-ctx.Done():
			return 130
		}
	}
	return h.code
}
func (h *fakeHandler) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// typeLine feeds what the user typed to the session and the fake screen, the
// way the terminal and the shell's echo would.
func typeLine(s *Session, term *fakeTerm, prompt, line string) {
	s.Typed([]byte(line))
	term.mu.Lock()
	term.screen = prompt + line
	term.mu.Unlock()
}

const prompt0 = "user@host:~$ "

func waitIdle(t *testing.T, s *Session) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !s.Busy() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("session never went idle")
}

func TestSessionInterceptsAndRestoresPrompt(t *testing.T) {
	h := newFakeHandler("xup")
	eng := NewEngine(h)
	term := &fakeTerm{cols: 80}
	s := NewSession(eng, term)
	s.Env = "capabilities"

	typeLine(s, term, prompt0, "xup -f ./src")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken for a handler line")
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("after intercept sent = %q, want ^U", got)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler should wait for the shell's redraw")
	}

	// The shell answers ^U with a fresh prompt; the window shows it first.
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))

	inv := <-h.got
	if len(inv.Args) != 2 || inv.Args[0] != "-f" || inv.Args[1] != "./src" {
		t.Fatalf("args = %q", inv.Args)
	}
	if inv.Term == nil || inv.Env != "capabilities" {
		t.Fatalf("invocation = %+v", inv)
	}
	<-h.finish
	waitIdle(t, s)

	// Wipe the redrawn prompt line, then put a prompt back for the next command.
	if got := term.fedText(); got != "\r\x1b[K\r\n"+prompt0 {
		t.Fatalf("fed = %q", got)
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("nothing else may be sent, got %q", got)
	}
}

func TestSessionPassesUnknownLines(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	// A key the tracker cannot mirror (Tab) makes the line unknown.
	typeLine(s, term, prompt0, "xup a.txt")
	s.Typed([]byte{0x09})
	if s.OnKey(KeyEnter) {
		t.Fatal("an unknown line must be passed to the remote shell")
	}
	if term.sentText() != "" {
		t.Fatalf("sent = %q", term.sentText())
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran on an unknown line")
	}
}

func TestSessionPassesWhenTheScreenDisagrees(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	// The tracker believes one thing, the screen shows another: neither wins.
	s.Typed([]byte("xup a.txt"))
	term.screen = prompt0 + "ls -la"
	if s.OnKey(KeyEnter) {
		t.Fatal("a line the screen does not show must be passed")
	}
	if h.callCount() != 0 || term.sentText() != "" {
		t.Fatalf("intercepted anyway: calls=%d sent=%q", h.callCount(), term.sentText())
	}
}

func TestSessionPassesIncompleteAndSyntaxLines(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	// Unclosed quote: the shell is still reading.
	typeLine(s, term, prompt0, `xup 'a.txt`)
	if s.OnKey(KeyEnter) {
		t.Fatal("an incomplete line must be passed")
	}

	// Shell syntax: passed, with a line of explanation.
	term2 := &fakeTerm{cols: 80}
	s2 := NewSession(NewEngine(h), term2)
	typeLine(s2, term2, prompt0, "xup a; ls")
	if s2.OnKey(KeyEnter) {
		t.Fatal("a line with shell syntax must be passed")
	}
	if fed := term2.fedText(); !strings.Contains(fed, "xup") || !strings.Contains(fed, "未作为 xup 处理") {
		t.Fatalf("no note printed: %q", fed)
	}
	if term2.sentText() != "" {
		t.Fatalf("sent = %q", term2.sentText())
	}

	// A prefix command is the shell's business too.
	term3 := &fakeTerm{cols: 80}
	s3 := NewSession(NewEngine(h), term3)
	typeLine(s3, term3, prompt0, "sudo xup a.txt")
	if s3.OnKey(KeyEnter) {
		t.Fatal("a prefixed line must be passed")
	}
	if fed := term3.fedText(); !strings.Contains(fed, "未作为 xup 处理") {
		t.Fatalf("no note printed: %q", fed)
	}

	// `echo xup` mentions the name but is not a call of it.
	term4 := &fakeTerm{cols: 80}
	s4 := NewSession(NewEngine(h), term4)
	typeLine(s4, term4, prompt0, "echo xup")
	if s4.OnKey(KeyEnter) {
		t.Fatal("echo xup must be passed")
	}
	if term4.fedText() != "" {
		t.Fatalf("echo xup should get no note: %q", term4.fedText())
	}
}

func TestSessionTypeaheadWhileRunning(t *testing.T) {
	h := newFakeHandler("xup")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	typeLine(s, term, prompt0, "xup a.txt")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken")
	}
	s.Output([]byte(prompt0))
	<-h.got
	<-time.After(5 * time.Millisecond)

	// Typed while the handler runs: kept, nothing reaches the shell.
	if fwd := s.Typed([]byte("ls -la")); fwd != nil {
		t.Fatalf("bytes forwarded while busy: %q", fwd)
	}
	if s.OnKey(KeyEnter) != true {
		t.Fatal("Enter while busy is swallowed into the typeahead")
	}
	if term.sentText() != "\x15" {
		t.Fatalf("sent while busy = %q", term.sentText())
	}

	close(h.block)
	<-h.finish
	waitIdle(t, s)
	if got := term.sentText(); got != "\x15ls -la\r" {
		t.Fatalf("typeahead not replayed: %q", got)
	}
}

// TestSessionRefusesASecondCommandWhileBusy: only one client-side command runs
// at a time (issue #2 §4), so a second one typed while the first is running is
// answered here — not replayed to the shell to come back as command not found.
func TestSessionRefusesASecondCommandWhileBusy(t *testing.T) {
	h := newFakeHandler("xup")
	second := newFakeHandler("xdn")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h, second), term)

	typeLine(s, term, prompt0, "xup a.txt")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken")
	}
	s.Output([]byte(prompt0))
	<-h.got
	<-time.After(5 * time.Millisecond)

	// A second command, typed while the first runs.
	s.Typed([]byte("xdn b.txt"))
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter while busy is swallowed into the typeahead")
	}

	close(h.block)
	<-h.finish
	waitIdle(t, s)

	if second.callCount() != 0 {
		t.Fatal("the second command ran while the first was busy")
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the refused line reached the shell: %q", got)
	}
	if !strings.Contains(term.fedText(), "xdn: 另一个命令正在运行，该行未执行") {
		t.Fatalf("no refusal note: %q", term.fedText())
	}
}

// TestSessionEnterAtQuestionEndsIt: Enter is not a line for the shell later,
// it ends the question (as a cancel).
func TestSessionEnterAtQuestionEndsIt(t *testing.T) {
	h := &askHandler{name: "xdn", got: make(chan byte, 1), err: make(chan error, 1), done: make(chan struct{}, 1)}
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	term.sess = s

	typeLine(s, term, prompt0, "xdn a.txt")
	s.OnKey(KeyEnter)
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))
	<-time.After(5 * time.Millisecond)

	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter at a question belongs to the question")
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("the handler never returned")
	}
	if err := <-h.err; !errors.Is(err, context.Canceled) {
		t.Fatalf("ask error = %v, want context.Canceled", err)
	}
	<-h.got
	waitIdle(t, s)
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the Enter leaked to the shell as typeahead: %q", got)
	}
}

// TestSessionReplaysAPlainLineTypedWhileBusy is the other half: a line that is
// not ours is replayed to the shell when the handler ends.
func TestSessionReplaysAPlainLineTypedWhileBusy(t *testing.T) {
	h := newFakeHandler("xup")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	typeLine(s, term, prompt0, "xup a.txt")
	s.OnKey(KeyEnter)
	s.Output([]byte(prompt0))
	<-h.got

	s.Typed([]byte("ls -la"))
	s.OnKey(KeyEnter)

	close(h.block)
	<-h.finish
	waitIdle(t, s)
	if got := term.sentText(); got != "\x15ls -la\r" {
		t.Fatalf("a plain line was not replayed: %q", got)
	}
}

// TestSessionRefusesACommandPastedWhileBusy: a paste with a newline in it is a
// line too, not just Enter's \r.
func TestSessionRefusesACommandPastedWhileBusy(t *testing.T) {
	h := newFakeHandler("xup")
	second := newFakeHandler("xdn")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h, second), term)

	typeLine(s, term, prompt0, "xup a.txt")
	s.OnKey(KeyEnter)
	s.Output([]byte(prompt0))
	<-h.got
	<-time.After(5 * time.Millisecond)

	s.Typed([]byte("xdn b\n")) // a paste: no OnKey involved

	close(h.block)
	<-h.finish
	waitIdle(t, s)
	if second.callCount() != 0 {
		t.Fatal("the pasted command ran while the first was busy")
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the pasted line reached the shell: %q", got)
	}
	if !strings.Contains(term.fedText(), "xdn: 另一个命令正在运行，该行未执行") {
		t.Fatalf("no refusal note: %q", term.fedText())
	}
}

func TestSessionCtrlCCancelsTheHandler(t *testing.T) {
	h := newFakeHandler("xup")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	typeLine(s, term, prompt0, "xup a.txt")
	s.OnKey(KeyEnter)
	s.Output([]byte(prompt0))
	<-h.got

	if !s.OnKey(KeyCtrlC) {
		t.Fatal("Ctrl-C while busy belongs to the handler")
	}
	<-h.finish
	waitIdle(t, s)
	if strings.Contains(term.sentText(), "\x03") {
		t.Fatalf("^C was replayed to the shell: %q", term.sentText())
	}

	// With nothing running, Ctrl-C is the shell's.
	if s.OnKey(KeyCtrlC) {
		t.Fatal("an idle Ctrl-C must go to the remote shell")
	}
}

func TestSessionRedrawTimeout(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.RedrawWait = 10 * time.Millisecond

	typeLine(s, term, prompt0, "xup a.txt")
	s.OnKey(KeyEnter)
	// No Output: the shell said nothing. The handler still has to run.
	select {
	case <-h.got:
	case <-time.After(time.Second):
		t.Fatal("the handler never started after the redraw wait")
	}
	<-h.finish
	waitIdle(t, s)
	if got := term.fedText(); got != "\r\x1b[K\r\n"+prompt0 {
		t.Fatalf("fed = %q", got)
	}
}

func TestDecide(t *testing.T) {
	eng := NewEngine(newFakeHandler("xup"), newFakeHandler("xdn"))
	cases := []struct {
		line    string
		verdict Verdict
	}{
		{"xup a.txt", VerdictRun},
		{"xdn '*.log' ~/dl/", VerdictRun},
		{"xup", VerdictRun},
		{"ls -la", VerdictPass},
		{"echo xup", VerdictPass},
		{"grep xup file", VerdictPass},
		{"xup a; ls", VerdictNote},
		{"xup a && ls", VerdictNote},
		{"xup a | grep", VerdictNote},
		{"sudo xup a.txt", VerdictNote},
		{"nohup xup a.txt", VerdictNote},
		{"'xup' a.txt", VerdictNote},
		{`xup 'a.txt`, VerdictPass},
		{"", VerdictPass},
	}
	for _, c := range cases {
		if got := eng.Decide(c.line); got.Verdict != c.verdict {
			t.Errorf("%q: verdict = %v, want %v", c.line, got.Verdict, c.verdict)
		}
	}

	// Flags reach the handler: it decides what it cannot expand.
	d := eng.Decide("xup $HOME/a.txt")
	if d.Verdict != VerdictRun || !d.Inv.Dollar {
		t.Fatalf("dollar line = %+v", d)
	}
	d = eng.Decide("xup {a,b}")
	if d.Verdict != VerdictRun || !d.Inv.Brace {
		t.Fatalf("brace line = %+v", d)
	}
	// Quoted or not, a $ that made it into an operand is refused (§10 case 17).
	d = eng.Decide("xup '$HOME/a.txt'")
	if d.Verdict != VerdictRun || !d.Inv.Dollar {
		t.Fatalf("single-quoted dollar line = %+v", d)
	}
	if d = eng.Decide("xup '{a,b}'"); d.Verdict != VerdictRun || !d.Inv.Brace {
		t.Fatalf("quoted brace line = %+v", d)
	}
}

func TestScreenPrompt(t *testing.T) {
	if p, ok := screenPrompt("out\n"+prompt0+"xup a.txt\n", "xup a.txt"); !ok || p != prompt0 {
		t.Fatalf("prompt = %q %v", p, ok)
	}
	// A wrapped command line arrives joined, so the suffix still matches.
	if p, ok := screenPrompt(prompt0+"xup a-very-long-arg", "xup a-very-long-arg"); !ok || p != prompt0 {
		t.Fatalf("wrapped prompt = %q %v", p, ok)
	}
	if _, ok := screenPrompt(prompt0+"xup b.txt", "xup a.txt"); ok {
		t.Fatal("a different line must not validate")
	}
	if _, ok := screenPrompt("", "xup a.txt"); ok {
		t.Fatal("an empty screen must not validate")
	}
}

// askHandler asks the human one question while it runs.
type askHandler struct {
	name string
	got  chan byte
	err  chan error
	done chan struct{}
}

func (h *askHandler) Name() string { return h.name }
func (h *askHandler) Run(ctx context.Context, inv *Invocation) int {
	b, err := inv.Term.Ask(ctx, "a.txt 已存在? ")
	h.got <- b
	h.err <- err
	h.done <- struct{}{}
	return 0
}

func TestSessionAskKeepsTheAnswerOffTheShell(t *testing.T) {
	h := &askHandler{name: "xdn", got: make(chan byte, 1), err: make(chan error, 1), done: make(chan struct{}, 1)}
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	term.sess = s

	typeLine(s, term, prompt0, "xdn a.txt")
	s.OnKey(KeyEnter)
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))
	<-time.After(5 * time.Millisecond)

	// Wait for the question to be on screen.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !strings.Contains(term.fedText(), "a.txt 已存在?") {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(term.fedText(), "a.txt 已存在?") {
		t.Fatalf("the question was never shown: %q", term.fedText())
	}

	// One key answers it; nothing reaches the shell.
	if fwd := s.Typed([]byte("o")); fwd != nil {
		t.Fatalf("the answer went to the shell: %q", fwd)
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("the handler never got an answer")
	}
	if b := <-h.got; b != 'o' {
		t.Fatalf("answer = %q", b)
	}
	if err := <-h.err; err != nil {
		t.Fatalf("ask error = %v", err)
	}
	waitIdle(t, s)
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("sent to the shell: %q", got)
	}
}

func TestSessionAskCtrlCCancelsTheQuestion(t *testing.T) {
	h := &askHandler{name: "xdn", got: make(chan byte, 1), err: make(chan error, 1), done: make(chan struct{}, 1)}
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	term.sess = s

	typeLine(s, term, prompt0, "xdn a.txt")
	s.OnKey(KeyEnter)
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))
	<-time.After(5 * time.Millisecond)

	if !s.OnKey(KeyCtrlC) {
		t.Fatal("Ctrl-C at a question belongs to the question")
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("the handler never returned")
	}
	if err := <-h.err; !errors.Is(err, context.Canceled) {
		t.Fatalf("ask error = %v, want context.Canceled", err)
	}
	<-h.got
	waitIdle(t, s)
}

// TestSessionEmptyLineInTypeahead: a run of newlines typed (or pasted) while a
// handler runs replays as one line break, not a blank command per newline.
// "a\n\nb" and "a\n\n\nb" both replay "a\rb"; newlines at the end add nothing,
// so "a\n\n" replays "a\r" exactly as "a\n" does. The \r\n pairs a Windows
// clipboard carries count as one line break too.
func TestSessionEmptyLineInTypeahead(t *testing.T) {
	cases := []struct {
		typed string
		want  string
	}{
		{"a\n\nb", "\x15a\rb"},
		{"a\n\n\nb", "\x15a\rb"},
		{"a\r\nb", "\x15a\rb"},
		{"a\r\n\r\nb", "\x15a\rb"},
		{"a\n", "\x15a\r"},
		{"a\n\n", "\x15a\r"},
	}
	for _, c := range cases {
		h := newFakeHandler("xup")
		h.block = make(chan struct{})
		term := &fakeTerm{cols: 80}
		s := NewSession(NewEngine(h), term)

		typeLine(s, term, prompt0, "xup a.txt")
		if !s.OnKey(KeyEnter) {
			t.Fatalf("%q: Enter should be taken for a handler line", c.typed)
		}
		s.Output([]byte(prompt0))
		<-h.got
		<-time.After(5 * time.Millisecond)

		s.Typed([]byte(c.typed))

		close(h.block)
		<-h.finish
		waitIdle(t, s)
		if got := term.sentText(); got != c.want {
			t.Errorf("typed %q: sent = %q, want %q", c.typed, got, c.want)
		}
	}
}

// TestSessionPasteBlockRefusedWhileBusy: a bracketed paste typed while a
// handler runs is neither a command to run nor input for the shell. The block
// is dropped whole with one line of explanation, and its ESC[200~ / ESC[201~
// never reach the shell: replaying them would put control sequences in the
// shell's line buffer.
func TestSessionPasteBlockRefusedWhileBusy(t *testing.T) {
	h := newFakeHandler("xup")
	second := newFakeHandler("xdn")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h, second), term)

	typeLine(s, term, prompt0, "xup a.txt")
	s.OnKey(KeyEnter)
	s.Output([]byte(prompt0))
	<-h.got
	<-time.After(5 * time.Millisecond)

	s.Typed([]byte("\x1b[200~xdn b\x1b[201~")) // a paste: no OnKey involved

	close(h.block)
	<-h.finish
	waitIdle(t, s)
	if second.callCount() != 0 {
		t.Fatal("a command inside a paste block ran while the first was busy")
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the paste block reached the shell: %q", got)
	}
	if fed := term.fedText(); !strings.Contains(fed, "粘贴的输入未执行") {
		t.Fatalf("no paste refusal note: %q", fed)
	}

	// A line typed after the block is replayed as usual: only the block goes.
	h2 := newFakeHandler("xup")
	second2 := newFakeHandler("xdn")
	h2.block = make(chan struct{})
	term2 := &fakeTerm{cols: 80}
	s2 := NewSession(NewEngine(h2, second2), term2)

	typeLine(s2, term2, prompt0, "xup a.txt")
	s2.OnKey(KeyEnter)
	s2.Output([]byte(prompt0))
	<-h2.got
	<-time.After(5 * time.Millisecond)

	s2.Typed([]byte("\x1b[200~xdn b\x1b[201~ls\r"))

	close(h2.block)
	<-h2.finish
	waitIdle(t, s2)
	if second2.callCount() != 0 {
		t.Fatal("the pasted command ran")
	}
	if got := term2.sentText(); got != "\x15ls\r" {
		t.Fatalf("sent = %q, want the typed line only", got)
	}
}
