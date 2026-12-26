package termcmd

import (
	"sync"
	"testing"
	"time"
)

// hookRec records what the read-only observer callbacks were given.
type hookRec struct {
	mu      sync.Mutex
	typed   []string
	outputs int
}

func (h *hookRec) onTyped(p []byte) {
	h.mu.Lock()
	h.typed = append(h.typed, string(p))
	h.mu.Unlock()
}

func (h *hookRec) onOutput() {
	h.mu.Lock()
	h.outputs++
	h.mu.Unlock()
}

func (h *hookRec) typedText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := ""
	for _, s := range h.typed {
		out += s
	}
	return out
}

func (h *hookRec) outputCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.outputs
}

// TestSessionObserversSeeIdleTypingAndOutput: the completer side channel is
// told the idle bytes (and only those) and every output arrival.
func TestSessionObserversSeeIdleTypingAndOutput(t *testing.T) {
	h := newFakeHandler("xup")
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	rec := &hookRec{}
	s.OnTyped = rec.onTyped
	s.OnOutput = rec.onOutput

	if got := s.Typed([]byte("ls -l")); string(got) != "ls -l" {
		t.Fatalf("Typed returned %q, want the bytes passed through", got)
	}
	if got := rec.typedText(); got != "ls -l" {
		t.Fatalf("OnTyped saw %q, want %q", got, "ls -l")
	}

	s.Output(nil)
	if n := rec.outputCount(); n != 1 {
		t.Fatalf("OnOutput called %d times, want 1", n)
	}
}

// TestSessionObserversStaySilentWhileBusy: bytes typed while a handler runs go
// to typeahead, so neither the tracker nor the observer sees them.
func TestSessionObserversStaySilentWhileBusy(t *testing.T) {
	h := newFakeHandler("xup")
	h.block = make(chan struct{})
	term := &fakeTerm{cols: 80}
	s := NewSession(NewEngine(h), term)
	s.RedrawWait = time.Millisecond
	rec := &hookRec{}
	s.OnTyped = rec.onTyped

	typeLine(s, term, prompt0, "xup -f a")
	if !s.OnKey(KeyEnter) {
		t.Fatal("Enter should be taken for a handler line")
	}
	// The shell answers ^U with a fresh prompt; that starts the handler.
	term.mu.Lock()
	term.screen = prompt0
	term.mu.Unlock()
	s.Output([]byte(prompt0))
	<-h.got
	if !s.Busy() {
		t.Fatal("the handler should be running")
	}

	before := rec.typedText()
	if fwd := s.Typed([]byte("ls")); fwd != nil {
		t.Fatalf("bytes forwarded while busy: %q", fwd)
	}
	if got := rec.typedText(); got != before {
		t.Fatalf("OnTyped saw typeahead bytes: %q", got)
	}

	close(h.block)
	waitIdle(t, s)
}

// TestScreenPromptExport: the observer's cross-check is the engine's own.
func TestScreenPromptExport(t *testing.T) {
	prompt, ok := ScreenPrompt("banner\r\nuser@host:~$ ls -l\r\n", "ls -l")
	if !ok || prompt != "user@host:~$ " {
		t.Fatalf("ScreenPrompt = %q %v", prompt, ok)
	}
	if _, ok := ScreenPrompt("user@host:~$ ls", "rm -rf"); ok {
		t.Fatal("a line the screen does not end with must not confirm")
	}
}

// TestWrapperCommandMatchesTheEnginesList: the exported wrapper test is the
// same list Decide uses.
func TestWrapperCommandMatchesTheEnginesList(t *testing.T) {
	for _, w := range []string{"sudo", "env", "nohup", "watch"} {
		if !WrapperCommand(w) {
			t.Errorf("WrapperCommand(%q) = false, want true", w)
		}
	}
	for _, w := range []string{"ls", "kubectl", "xup", ""} {
		if WrapperCommand(w) {
			t.Errorf("WrapperCommand(%q) = true, want false", w)
		}
	}
}
