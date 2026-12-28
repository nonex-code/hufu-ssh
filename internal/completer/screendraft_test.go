package completer

import (
	"strings"
	"testing"
	"time"
)

// These tests cover the line the tracker loses: an arrow key, Home/End, Tab or
// Ctrl-A/E/K/R makes termcmd's tracker call the line unknown until Enter
// (internal/termcmd/tracker.go), and the bar must not stay blank for the rest
// of that line once the user types on it. The draft is then read off the
// screen — the last non-empty screen row with the remembered prompt taken off
// its front — and a candidate accepted from it replaces the whole shell line
// (^A ^K then the command), because where the cursor stands in that line is
// unknown.

// TestCompleterReadsTheLineOffTheScreenAfterAnArrow: ↑ recalls a command, the
// tracker loses the line, the user types on it — candidates come from the
// screen draft, Tab replaces the line whole, and the accepted command is
// recorded as any other.
func TestCompleterReadsTheLineOffTheScreenAfterAnArrow(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get deploy", f.now)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)

	// The prompt is learned from the screen as the line starts. The screen
	// text drops a row's trailing spaces, so this prompt has none.
	f.screen.set("user@host:~$")
	f.typeText("k")
	// ↑: the shell recalls a command and the tracker loses the line.
	f.typeText("\x1b[A")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("the bar opened right after an arrow key: %+v", got)
	}
	// The user types on the recalled line: the screen shows the line it is on.
	f.screen.set("user@host:~$ kubectl get po")
	f.typeText("o")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("candidates after typing on a recalled line = %+v", cands)
	}
	if want := replaceLineSeq + "kubectl get pods"; cands[0].Insert != want {
		t.Fatalf("Insert = %q, want the whole-line replace %q", cands[0].Insert, want)
	}
	// Accepted (a click on the row, the window's path): ^A ^K clears the
	// shell's line wherever the cursor is and the candidate is written whole —
	// never appended to a line only partly seen.
	if !f.comp.Accept(0) {
		t.Fatal("the candidate was not accepted")
	}
	if got := f.sent.String(); got != replaceLineSeq+"kubectl get pods" {
		t.Fatalf("sent %q, want %q", got, replaceLineSeq+"kubectl get pods")
	}
	// The shadow line is the accepted command again: Enter records it (a
	// second copy — the seeded record is the first).
	f.screen.set("user@host:~$ kubectl get pods")
	f.typeText("\r")
	countPods := func() int {
		n := 0
		for _, rec := range f.records(t, "prod") {
			if rec.Text == "kubectl get pods" {
				n++
			}
		}
		return n
	}
	waitFor(t, "the accepted line to be recorded", func() bool { return countPods() == 2 })
}

// TestCompleterPasteDoesNotOpenTheScreenDraft: a paste block leaves the line
// unknown (the tracker never saw its text), but pasted text is not typing at
// a prompt: no screen draft, no candidates — pasting behaves as before.
func TestCompleterPasteDoesNotOpenTheScreenDraft(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("\x1b[200~pods\x1b[201~")
	// "pods" read off the screen would match the command by substring: the
	// paste is the only thing keeping the bar closed.
	f.screen.set("user@host:~$ pods")
	f.comp.Refresh()
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("a paste block opened the bar: %+v", got)
	}
	// Typing on the same line after a paste still does not read the screen.
	f.typeText("x")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("typing after a paste opened the screen draft: %+v", got)
	}
}

// TestCompleterScreenDraftUsesThePromptLearnedAtEnter: a prompt confirmed by
// Enter (termcmd.ScreenPrompt, trailing space and all) is the anchor for a
// line lost later, as well as one learned off an empty line.
func TestCompleterScreenDraftUsesThePromptLearnedAtEnter(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)

	f.screen.set("user@host:~$ ls -l")
	f.typeText("ls -l")
	f.typeText("\r")
	waitFor(t, "the first record", func() bool { return len(f.records(t, "prod")) >= 2 })

	// ← (another key the tracker cannot mirror), then typing.
	f.typeText("\x1b[D")
	f.screen.set("user@host:~$ kubectl get po")
	f.typeText("o")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("candidates after ← = %+v", cands)
	}
}

// TestCompleterNoScreenDraftWithoutAPrompt: with no prompt learned there is
// no anchor, so the screen is not read and nothing is offered.
func TestCompleterNoScreenDraftWithoutAPrompt(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.typeText("k") // screen is empty: no prompt to learn
	f.typeText("\x1b[A")
	f.screen.set("user@host:~$ kubectl get po")
	f.typeText("o")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("a draft without a known prompt offered %+v", got)
	}
}

// TestCompleterScreenDraftNeedsThePromptOnScreen: the remembered prompt must
// really stand at the front of the screen's last row, or the screen is not
// this line's prompt and nothing is read off it. ("pods" alone is on purpose:
// read as a draft it would match the command by substring — the prompt is the
// only thing that keeps it out.)
func TestCompleterScreenDraftNeedsThePromptOnScreen(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("k")
	f.typeText("\x1b[A")
	// Output (or another prompt entirely) is what the last row reads now.
	f.screen.set("pods")
	f.typeText("o")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("a row without the prompt at its front offered %+v", got)
	}
}

// TestCompleterScreenDraftRejectsAWrappedLine: a long line takes rows, so the
// last row is only its tail — read as the draft it would complete a command
// the user never typed.
func TestCompleterScreenDraftRejectsAWrappedLine(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("k")
	f.typeText("\x1b[A")
	// fakeScreen is 80 columns wide: the row above reaches the edge, so the
	// last row is the tail of a line that wrapped ("pods" alone would match
	// the command by substring).
	f.screen.set(strings.Repeat("x", 80) + "\nuser@host:~$ pods")
	f.typeText("s")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("the tail of a wrapped line offered %+v", got)
	}
}

// TestCompleterScreenDraftNeedsTypingAfterTheArrow: moving about (or pressing
// Tab) on a line does not open the bar by itself; typing text on the line
// does.
func TestCompleterScreenDraftNeedsTypingAfterTheArrow(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("k")
	f.typeText("\x1b[A")
	f.screen.set("user@host:~$ kubectl get p")
	f.comp.Refresh() // nothing typed since the line was lost
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("an arrow key alone opened the bar: %+v", got)
	}
	f.typeText("o")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("typing on the lost line did not resume the bar: %+v", cands)
	}
}

// TestCompleterScreenDraftOffersWholeCommandsOnly: with the cursor's place in
// the line unknown, no token is offered to append — every candidate replaces
// the line (so a half-seen line can never be appended to twice).
func TestCompleterScreenDraftOffersWholeCommandsOnly(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "git checkout main", f.now)
	addRec(t, f.store, "prod", "git checkout dev", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("g")
	f.typeText("\x1b[A")
	f.screen.set("user@host:~$ git checkout ")
	f.typeText(" ")
	cands := f.comp.Suggest()
	if len(cands) != 2 {
		t.Fatalf("candidates = %+v", cands)
	}
	for _, c := range cands {
		if c.Insert != replaceLineSeq+c.Text {
			t.Fatalf("candidate %+v is not a whole-line replace", c)
		}
	}
}

// TestCompleterScreenDraftLearnsANewPrompt: when the prompt no longer stands
// on screen the anchor is marked stale and learned again from the next line
// the tracker knows (a `cd` changing PS1, say).
func TestCompleterScreenDraftLearnsANewPrompt(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.screen.set("user@host:~$ ")
	f.typeText("k")
	f.typeText("\x1b[A")
	f.screen.set("output that is not a prompt: kubectl get po")
	f.typeText("o")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("a row without the prompt at its front offered %+v", got)
	}

	// Enter starts a fresh line; typing on it confirms the new prompt against
	// the screen (termcmd.ScreenPrompt).
	f.typeText("\r")
	f.screen.set("/srv/app$ ku")
	f.typeText("ku")
	// Now an arrow loses the line again, and the new prompt is the anchor.
	f.typeText("\x1b[A")
	f.screen.set("/srv/app$ kubectl get po")
	f.typeText("o")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("candidates after the prompt changed = %+v", cands)
	}
}
