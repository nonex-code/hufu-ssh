package termcmd

import "testing"

// TestMarkExternalTypingMakesLineUnknown: bytes the cockpit writes through
// termHost.Send never reach the tracker, so the line on screen is not the line
// the tracker holds. Marking it unknown makes the next Enter pass the line to
// the shell, and it is the unknown bit that says so — the same line would have
// been intercepted without it.
func TestMarkExternalTypingMakesLineUnknown(t *testing.T) {
	h := newFakeHandler("xup")
	eng := NewEngine(h)
	term := &fakeTerm{cols: 80}
	s := NewSession(eng, term)

	if dec := eng.Decide("xup a b"); dec.Verdict != VerdictRun {
		t.Fatalf("the line was not one the engine would intercept: %+v", dec)
	}
	typeLine(s, term, prompt0, "xup a b")

	s.MarkExternalTyping()
	if !s.tr.Unknown() {
		t.Fatal("MarkExternalTyping left the line known")
	}
	if s.OnKey(KeyEnter) {
		t.Fatal("Enter on a line the tracker cannot mirror was taken")
	}
	if h.callCount() != 0 {
		t.Fatalf("the handler ran %d times on an unknown line", h.callCount())
	}
	if s.Busy() {
		t.Fatal("a passed line started a handler")
	}
	// The pass resets the tracker: the next line is trusted again.
	if s.tr.Unknown() {
		t.Fatal("the unknown bit survived the pass")
	}
}
