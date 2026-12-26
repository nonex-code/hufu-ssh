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

// TestSessionPassesWhenTheScreenDisagrees: the tracker believes one thing, the
// screen another. The Enter is held while the echo could still be on its way,
// and when the screen never agrees the line is the shell's: the session sends
// the Enter the widget did not send (issue #18).
func TestSessionPassesWhenTheScreenDisagrees(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = 20 * time.Millisecond

	s.Typed([]byte("xup a.txt"))
	term.screen = prompt0 + "ls -la"
	if !s.OnKey(KeyEnter) {
		t.Fatal("the Enter must be held while the echo may still arrive")
	}
	if got := term.sentText(); got != "" {
		t.Fatalf("nothing reached the shell before the wait ran out: %q", got)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && term.sentText() != "\r" {
		time.Sleep(2 * time.Millisecond)
	}
	if got := term.sentText(); got != "\r" {
		t.Fatalf("the held Enter was not given to the shell: %q", got)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran on a line the screen did not show")
	}
	waitIdle(t, s)
}

// TestSessionHoldsEnterUntilTheEchoArrives is issue #18's first symptom: on a
// real connection the shell's echo of the last keys is still on its way when
// Enter is pressed, so the screen's last line ends with only a prefix of the
// typed line. The line is `xdn schema.json`; the screen shows `xdn sc` when
// Enter arrives. The Enter is held, the echo lands (Output), and the line is
// intercepted instead of being sent to the shell as `command not found`.
func TestSessionHoldsEnterUntilTheEchoArrives(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = time.Second // the echo is what decides, not the timer

	// Typed keys reach the tracker at once; the screen's echo lags behind.
	s.Typed([]byte("xdn schema.json"))
	term.mu.Lock()
	term.screen = prompt0 + "xdn sc"
	term.mu.Unlock()

	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter must be held, not given to the shell")
	}
	if got := term.sentText(); got != "" {
		t.Fatalf("the held Enter reached the shell: %q", got)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran before the echo arrived")
	}

	// The rest of the echo reaches the screen: the next output ends the wait.
	term.mu.Lock()
	term.screen = prompt0 + "xdn schema.json"
	term.mu.Unlock()
	s.Output([]byte("n"))

	if got := term.sentText(); got != "\x15" {
		t.Fatalf("after the echo the shell should get ^U, got %q", got)
	}
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))

	select {
	case inv := <-h.got:
		if len(inv.Args) != 1 || inv.Args[0] != "schema.json" {
			t.Fatalf("args = %q", inv.Args)
		}
	case <-time.After(time.Second):
		t.Fatal("the handler never ran")
	}
	<-h.finish
	waitIdle(t, s)
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the line reached the shell: %q", got)
	}
}

// TestSessionVerifyReleasesTypeahead: keys typed while the Enter is held are
// replayed after it if the screen never agrees, and lost to the shell only
// when the handler takes over.
func TestSessionVerifyReleasesTypeahead(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = 20 * time.Millisecond

	s.Typed([]byte("xdn schema.json"))
	term.screen = prompt0 + "ls"
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter must be held")
	}
	s.Typed([]byte("ls\r"))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && term.sentText() != "\rls\r" {
		time.Sleep(2 * time.Millisecond)
	}
	if got := term.sentText(); got != "\rls\r" {
		t.Fatalf("the held Enter and the keys after it = %q", got)
	}
	waitIdle(t, s)
}

// TestSessionCtrlCDropsAHeldEnter: while the Enter is held the line is still
// the shell's, so ^C goes to the shell and the held Enter is dropped.
func TestSessionCtrlCDropsAHeldEnter(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = time.Second

	s.Typed([]byte("xdn schema.json"))
	term.screen = prompt0 + "xdn sc"
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter must be held")
	}
	// Keys typed while the Enter is held belong to the line the ^C is about to
	// cancel: they are dropped with it, not replayed after a later handler.
	s.Typed([]byte("ls\r"))
	if !s.OnKey(KeyCtrlC) {
		t.Fatal("^C must be taken while the Enter is held")
	}
	if got := term.sentText(); got != "\x03" {
		t.Fatalf("sent = %q, want the ^C", got)
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran on a cancelled line")
	}
	// Nothing more arrives after the wait: the held Enter was dropped.
	time.Sleep(40 * time.Millisecond)
	if got := term.sentText(); got != "\x03" {
		t.Fatalf("the dropped Enter was sent later: %q", got)
	}
	waitIdle(t, s)

	// The next command is a clean one: nothing of the cancelled line is
	// replayed after it.
	s.VerifyWait = time.Second
	typeLine(s, term, prompt0, "xdn a.txt")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken for the next handler line")
	}
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))
	<-h.got
	<-h.finish
	waitIdle(t, s)
	if got := term.sentText(); got != "\x03\x15" {
		t.Fatalf("the cancelled line leaked into the next command: %q", got)
	}
}

// TestSessionVerifyCoalescesScreenReads: a remote that prints a lot delivers a
// chunk per line; the held Enter reads the screen a few times in the wait, not
// once per chunk, and the deadline still looks once more so the chunk that
// carried the echo is not lost.
func TestSessionVerifyCoalescesScreenReads(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &countingTerm{fakeTerm: fakeTerm{cols: 80}}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = 80 * time.Millisecond

	s.Typed([]byte("xdn schema.json"))
	term.setScreen(prompt0 + "xdn sc")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter must be held")
	}
	// A burst of output chunks: only the first look reads the screen.
	for i := 0; i < 20; i++ {
		s.Output([]byte("x"))
	}
	if reads := term.reads(); reads > 2 {
		t.Fatalf("the screen was read %d times during one burst", reads)
	}
	// The echo arrives right after, folded into the gap; the deadline's last
	// look still decides the line instead of giving it to the shell.
	term.setScreen(prompt0 + "xdn schema.json")
	s.Output([]byte("n"))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if term.sentText() == "\x15" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the echo folded into the gap was lost: sent = %q, want the ^U", got)
	}
	term.setScreen(prompt0)
	s.Output([]byte(prompt0))
	select {
	case inv := <-h.got:
		if len(inv.Args) != 1 || inv.Args[0] != "schema.json" {
			t.Fatalf("args = %q", inv.Args)
		}
	case <-time.After(time.Second):
		t.Fatal("the handler never ran")
	}
	<-h.finish
	waitIdle(t, s)
}

// TestSessionVerifyReadsAtTheGapEnd: an echo that arrives in two chunks inside
// one coalescing gap is read as soon as the gap is over, not at the deadline:
// the handler starts within a gap of the echo, however long VerifyWait is.
func TestSessionVerifyReadsAtTheGapEnd(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &countingTerm{fakeTerm: fakeTerm{cols: 80}}
	s := NewSession(NewEngine(h), term)
	s.VerifyWait = 500 * time.Millisecond // a generous deadline, not what decides

	s.Typed([]byte("xdn schema.json"))
	term.setScreen(prompt0 + "xdn sc")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter must be held")
	}
	s.Output([]byte("c")) // chunk 1: the screen is read, still short
	term.setScreen(prompt0 + "xdn schema.json")
	s.Output([]byte("n")) // chunk 2: inside the gap, coalesced

	start := time.Now()
	for time.Since(start) < 150*time.Millisecond {
		if term.sentText() == "\x15" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("the echo was read at the deadline, not at the gap's end: sent = %q after %v", got, time.Since(start))
	}
	if d := time.Since(start); d > 120*time.Millisecond {
		t.Fatalf("interception took %v, want about one gap", d)
	}
	term.setScreen(prompt0)
	s.Output([]byte(prompt0))
	select {
	case inv := <-h.got:
		if len(inv.Args) != 1 || inv.Args[0] != "schema.json" {
			t.Fatalf("args = %q", inv.Args)
		}
	case <-time.After(time.Second):
		t.Fatal("the handler never ran")
	}
	<-h.finish
	waitIdle(t, s)
}

// countingTerm counts the screen reads a session made.
type countingTerm struct {
	fakeTerm
	n   int
	mu2 sync.Mutex
}

func (c *countingTerm) Text() string {
	c.mu2.Lock()
	c.n++
	c.mu2.Unlock()
	return c.fakeTerm.Text()
}

func (c *countingTerm) reads() int {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	return c.n
}

func (c *countingTerm) setScreen(s string) {
	c.fakeTerm.mu.Lock()
	c.fakeTerm.screen = s
	c.fakeTerm.mu.Unlock()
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

// TestSessionInsertKeepsTheTrackerInStep: a client-side observer (the
// completer's Tab, an abbreviation) inserts bytes into the shell's line
// through Send, off the write path. Without telling the tracker, its line is
// the line before the insertion, and the next Enter's screen cross-check fails
// — the line then goes to the remote shell (issue #18).
func TestSessionInsertKeepsTheTrackerInStep(t *testing.T) {
	h := newFakeHandler("xdn")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)

	// Typed "xdn " then a completion inserted "schema.json" (as the completer
	// does: Send, never Typed).
	s.Typed([]byte("xdn "))
	s.Insert([]byte("schema.json"))
	term.mu.Lock()
	term.screen = prompt0 + "xdn schema.json"
	term.mu.Unlock()

	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter after an insertion must be taken, not passed to the shell")
	}
	if h.callCount() != 0 {
		t.Fatal("the handler ran before ^U was answered")
	}
	if got := term.sentText(); got != "\x15" {
		t.Fatalf("sent = %q, want the ^U", got)
	}
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))

	inv := <-h.got
	if len(inv.Args) != 1 || inv.Args[0] != "schema.json" {
		t.Fatalf("args = %q, want the inserted operand", inv.Args)
	}
	<-h.finish
	waitIdle(t, s)
}

// TestSessionPromptIsTheOneTheLineWasTypedAt: the transfer commands read it to
// erase their own probes off the screen (issue #18). Empty while idle.
func TestSessionPrompt(t *testing.T) {
	h := newFakeHandler("xdn")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	if got := s.Prompt(); got != "" {
		t.Fatalf("Prompt() while idle = %q", got)
	}
	typeLine(s, term, "dev@devbox:~$ ", "xdn schema.json")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken")
	}
	term.mu.Lock()
	term.screen = "dev@devbox:~$ "
	term.mu.Unlock()
	s.Output([]byte("dev@devbox:~$ "))
	<-h.got
	if got := s.Prompt(); got != "dev@devbox:~$ " {
		t.Fatalf("Prompt() inside the handler = %q", got)
	}
	close(h.block)
	<-h.finish
	waitIdle(t, s)
}
