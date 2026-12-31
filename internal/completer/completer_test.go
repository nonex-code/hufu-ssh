package completer

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// fakeScreen is the part of the terminal widget the completer reads.
type fakeScreen struct {
	mu   sync.Mutex
	text string
}

func (f *fakeScreen) Text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}
func (f *fakeScreen) Size() (int, int) { return 80, 24 }
func (f *fakeScreen) set(s string) {
	f.mu.Lock()
	f.text = s
	f.mu.Unlock()
}

// sentBuf records what the completer sent to the shell.
type sentBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *sentBuf) send(p []byte) {
	s.mu.Lock()
	s.buf.Write(p)
	s.mu.Unlock()
}
func (s *sentBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
func (s *sentBuf) reset() {
	s.mu.Lock()
	s.buf.Reset()
	s.mu.Unlock()
}

// compFixture is one completer wired to a real store under a temp dir.
type compFixture struct {
	comp   *Completer
	store  *FileStore
	screen *fakeScreen
	sent   *sentBuf
	dir    string
	now    time.Time

	mu      sync.Mutex
	busy    bool
	secrets []string
	changes int
}

func newCompFixture(t *testing.T, host string, quiet time.Duration) *compFixture {
	t.Helper()
	dir := t.TempDir() + "/complete"
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	f := &compFixture{store: st, screen: &fakeScreen{}, sent: &sentBuf{}, dir: dir, now: now}
	f.comp = New(Config{
		Host:     host,
		Store:    st,
		Screen:   f.screen,
		Send:     f.sent.send,
		Secrets:  f.secretList,
		Busy:     f.isBusy,
		IsClient: isClientForTest,
		Session:  "s1",
		Now:      func() time.Time { return now },
		Debounce: -1, // compute at once: no timing games in the tests
		Quiet:    quiet,
		OnChange: func() { f.changed() },
	})
	t.Cleanup(func() { _ = f.comp.Close(); _ = st.Close() })
	return f
}

func (f *compFixture) secretList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.secrets...)
}
func (f *compFixture) isBusy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy
}
func (f *compFixture) setBusy(b bool) {
	f.mu.Lock()
	f.busy = b
	f.mu.Unlock()
}
func (f *compFixture) changed() {
	f.mu.Lock()
	f.changes++
	f.mu.Unlock()
}
func (f *compFixture) changeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes
}

// typeText feeds bytes the way termcmd's OnTyped hook would.
func (f *compFixture) typeText(s string) { f.comp.Typed([]byte(s)) }

// waitFor polls until cond holds.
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

// records reads this host's history file back as records.
func (f *compFixture) records(t *testing.T, host string) []Record {
	t.Helper()
	path := f.store.historyPath(host)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []Record
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad record line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// TestCompleterZeroPreset is acceptance §6 #1: a fresh install offers nothing,
// Tab passes through, and no file is created.
func TestCompleterZeroPreset(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("fresh completer offered %+v", got)
	}
	if f.comp.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab was taken with no history")
	}
	f.screen.set("user@host:~$ ls")
	f.typeText("ls")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("fresh completer offered %+v after typing", got)
	}
	if _, err := os.Stat(f.dir); !os.IsNotExist(err) {
		t.Fatalf("fresh completer created %s", f.dir)
	}
}

// TestCompleterRecordsOnEnterAndGoesQuiet: a line confirmed by the screen is
// written down once the shell is quiet, scrubbed of secrets.
func TestCompleterRecordsOnEnterAndGoesQuiet(t *testing.T) {
	f := newCompFixture(t, "prod", 20*time.Millisecond)
	f.mu.Lock()
	f.secrets = []string{"hunter2"}
	f.mu.Unlock()

	f.screen.set("user@host:~$ mysql -phunter2 token=abc123")
	f.typeText("mysql -phunter2 token=abc123")
	f.typeText("\r")
	waitFor(t, "the record to be written", func() bool { return len(f.records(t, "prod")) == 1 })

	rec := f.records(t, "prod")[0]
	if rec.Text != "mysql -p*** token=***" {
		t.Fatalf("record text = %q", rec.Text)
	}
	if rec.H != "prod" || rec.S != "s1" || rec.K != "mysql" {
		t.Fatalf("record = %+v", rec)
	}
	if rec.T != f.now.UnixMilli() {
		t.Fatalf("record time = %d, want %d", rec.T, f.now.UnixMilli())
	}
	data, err := os.ReadFile(f.store.historyPath("prod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "abc123") {
		t.Fatalf("the file holds a secret: %s", data)
	}
	if !strings.Contains(string(data), "***") {
		t.Fatalf("the file holds no mask: %s", data)
	}
}

// TestCompleterDropsWhatTheScreenDisagreesWith: when the last screen line does
// not end with the tracked line, nothing is recorded (never guess).
func TestCompleterDropsWhatTheScreenDisagreesWith(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.screen.set("user@host:~$ -else")
	f.typeText("ls -l")
	f.typeText("\r")
	time.Sleep(60 * time.Millisecond)
	if got := f.records(t, "prod"); len(got) != 0 {
		t.Fatalf("recorded a line the screen did not confirm: %+v", got)
	}
}

// TestCompleterEnterIsNeverTaken is acceptance §6 #2.
func TestCompleterEnterIsNeverTaken(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.typeText("kub")
	if len(f.comp.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	if f.comp.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was taken with a bar open")
	}
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("Enter left the bar open: %+v", got)
	}
	if f.comp.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was taken with no bar")
	}
	// Super shortcuts are the app's, not the completer's.
	f.typeText("kub")
	if f.comp.OnKey(ui.Super, ui.KeyTab) {
		t.Fatal("a Super shortcut was taken")
	}
}

// TestCompleterCtrlDigitInserts: Ctrl+1 accepts the first candidate and sends
// the rest of the line to the shell; the bar then closes.
func TestCompleterCtrlDigitInserts(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.typeText("kub")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Insert != "ectl get pods" {
		t.Fatalf("candidates = %+v", cands)
	}
	if !f.comp.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 was not taken with a candidate")
	}
	if got := f.sent.String(); got != "ectl get pods" {
		t.Fatalf("sent %q, want the insert", got)
	}
	// After accepting, the bar is closed: the next Ctrl+1 is the shell's.
	if f.comp.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 was taken again with an empty bar")
	}
	// And the completer's line now reads the accepted command.
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("bar reopened on a complete command: %+v", got)
	}
}

// TestCompleterCtrlDigitPicksTheNth: Ctrl+2 accepts the second candidate of
// the list Suggest() hands out, and Ctrl+digit past the end takes nothing.
func TestCompleterCtrlDigitPicksTheNth(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	addRec(t, f.store, "prod", "kubectl get deploy", f.now)
	f.typeText("kubectl get ")
	cands := f.comp.Suggest()
	if len(cands) != 2 {
		t.Fatalf("candidates = %+v", cands)
	}
	// A number past the list takes nothing; the bar closes and the line goes
	// on to the shell. Typing again brings the bar back.
	if f.comp.OnKey(ui.Ctrl, ui.Key3) {
		t.Fatal("Ctrl+3 was taken with two candidates")
	}
	f.comp.ResetLine()
	f.typeText("kubectl get ")
	cands = f.comp.Suggest()
	if len(cands) != 2 {
		t.Fatalf("candidates after typing again = %+v", cands)
	}
	if !f.comp.OnKey(ui.Ctrl, ui.Key2) {
		t.Fatal("Ctrl+2 was not taken")
	}
	if got := f.sent.String(); got != cands[1].Insert {
		t.Fatalf("sent %q, want the second candidate's %q", got, cands[1].Insert)
	}

	// The same list, taken by its first row.
	g := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, g.store, "prod", "kubectl get pods", g.now)
	addRec(t, g.store, "prod", "kubectl get deploy", g.now)
	g.typeText("kubectl get ")
	first := g.comp.Suggest()
	if len(first) != 2 {
		t.Fatalf("candidates = %+v", first)
	}
	if !g.comp.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 was not taken")
	}
	if got := g.sent.String(); got != first[0].Insert {
		t.Fatalf("sent %q, want the first candidate's %q", got, first[0].Insert)
	}
}

// TestCompleterTakesNoShellKey: Tab, the arrows, Escape and Enter belong to
// the shell (its completion, history, cursor and line). With a bar open the
// candidate bar takes none of them — the key goes through to the shell and
// the bar closes.
func TestCompleterTakesNoShellKey(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	keys := []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Tab", 0, ui.KeyTab},
		{"Up", 0, ui.KeyUp},
		{"Down", 0, ui.KeyDown},
		{"Left", 0, ui.KeyLeft},
		{"Right", 0, ui.KeyRight},
		{"Escape", 0, ui.KeyEscape},
		{"Enter", 0, ui.KeyEnter},
		{"a printable key", 0, ui.KeyA},
	}
	for _, tc := range keys {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh line for each key: the one before it closed the bar.
			f.comp.ResetLine()
			f.typeText("kub")
			if len(f.comp.Suggest()) == 0 {
				t.Fatal("no candidates to test with")
			}
			if f.comp.OnKey(tc.mods, tc.key) {
				t.Fatalf("%s was taken with a bar open", tc.name)
			}
			if got := f.sent.String(); got != "" {
				t.Fatalf("%s sent %q to the shell", tc.name, got)
			}
			if got := f.comp.Suggest(); len(got) != 0 {
				t.Fatalf("%s left the bar open: %+v", tc.name, got)
			}
			// The key is not taken with no bar either.
			if f.comp.OnKey(tc.mods, tc.key) {
				t.Fatalf("%s was taken with no bar", tc.name)
			}
		})
	}
}

// TestCompleterTakesOnlyPlainCtrlDigit: Ctrl plus a digit 1..8 is the accept
// key and nothing else is — Alt (AltGr is Ctrl+Alt on Windows, and Alt+digit
// is readline's digit-argument), Shift (the app's Ctrl+Shift+digit) and Super
// keep the key away from the completer.
func TestCompleterTakesOnlyPlainCtrlDigit(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	addRec(t, f.store, "prod", "kubectl get deploy", f.now)
	cases := []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Ctrl+Alt+1 (AltGr)", ui.Ctrl | ui.Alt, ui.Key1},
		{"Ctrl+Shift+1 (the app's)", ui.Ctrl | ui.Shift, ui.Key1},
		{"Ctrl+Super+1", ui.Ctrl | ui.Super, ui.Key1},
		{"Ctrl+0", ui.Ctrl, ui.Key0},
		{"Ctrl+9", ui.Ctrl, ui.Key9},
		{"Alt+1", ui.Alt, ui.Key1},
		{"Shift+1", ui.Shift, ui.Key1},
		{"1 alone", 0, ui.Key1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh line for each key: the one before it closed the bar.
			f.comp.ResetLine()
			f.typeText("kubectl get ")
			if len(f.comp.Suggest()) == 0 {
				t.Fatal("no candidates to test with")
			}
			if f.comp.OnKey(tc.mods, tc.key) {
				t.Fatalf("%s was taken", tc.name)
			}
			if got := f.sent.String(); got != "" {
				t.Fatalf("%s sent %q", tc.name, got)
			}
		})
	}
}

// TestCompleterAcceptByIndex is the window's click path: Accept(i) takes the
// candidate at index i of Suggest(), and answers false for anything that is
// not there.
func TestCompleterAcceptByIndex(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	addRec(t, f.store, "prod", "kubectl get deploy", f.now)
	f.typeText("kubectl get ")
	cands := f.comp.Suggest()
	if len(cands) != 2 {
		t.Fatalf("candidates = %+v", cands)
	}
	for _, i := range []int{-1, 2, 7} {
		if f.comp.Accept(i) {
			t.Fatalf("Accept(%d) was taken with two candidates", i)
		}
	}
	if got := f.sent.String(); got != "" {
		t.Fatalf("a refused Accept sent %q", got)
	}
	if !f.comp.Accept(1) {
		t.Fatal("Accept(1) was refused")
	}
	if got := f.sent.String(); got != cands[1].Insert {
		t.Fatalf("sent %q, want the second candidate's %q", got, cands[1].Insert)
	}
	// The bar is gone, so there is nothing left to accept.
	if f.comp.Accept(0) {
		t.Fatal("Accept(0) was taken with an empty bar")
	}

	// A client-side command running: there is no bar, so nothing is accepted.
	f.comp.ResetLine()
	f.typeText("kubectl get ")
	if len(f.comp.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	f.setBusy(true)
	if f.comp.Accept(0) {
		t.Fatal("a candidate was accepted while a handler runs")
	}
	f.setBusy(false)

	// Nothing to send the candidate with: it is not accepted.
	quiet := New(Config{Host: "prod", Store: f.store, Screen: f.screen, Debounce: -1})
	t.Cleanup(func() { _ = quiet.Close() })
	quiet.Typed([]byte("kubectl get "))
	if len(quiet.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	if quiet.Accept(0) {
		t.Fatal("a candidate was accepted with no Send")
	}

	// A closed completer accepts nothing.
	f.comp.ResetLine()
	f.typeText("kubectl get ")
	if len(f.comp.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	if err := f.comp.Close(); err != nil {
		t.Fatal(err)
	}
	if f.comp.Accept(0) {
		t.Fatal("a candidate was accepted on a closed completer")
	}
}

// TestCompleterDoesNotTakeKeysWhileBusy: while a client-side command runs the
// terminal's keys are not the completer's.
func TestCompleterDoesNotTakeKeysWhileBusy(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.typeText("kub")
	if len(f.comp.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	f.setBusy(true)
	if f.comp.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 taken while a handler runs")
	}
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("bar stayed open while busy: %+v", got)
	}
	if f.sent.String() != "" {
		t.Fatalf("sent bytes while busy: %q", f.sent.String())
	}
}

// TestCompleterAbbreviationExpandsOnSpace is acceptance §6 #6: `kl` + space
// expands, `klg` does not, and deleting the key stops it.
func TestCompleterAbbreviationExpandsOnSpace(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	if err := f.store.SetAbbr([]Abbr{{K: "kl", V: "kubectl logs"}}); err != nil {
		t.Fatal(err)
	}

	// Typed letter by letter: nothing goes out until the space.
	f.typeText("k")
	f.typeText("l")
	if got := f.sent.String(); got != "" {
		t.Fatalf("expanded before the space: %q", got)
	}
	f.typeText(" ")
	if got := f.sent.String(); got != "\x7f\x7f\x7fkubectl logs " {
		t.Fatalf("expansion sent %q", got)
	}

	// A different key does not expand.
	f.sent.reset()
	f2 := newCompFixture(t, "prod", 10*time.Millisecond)
	f2.store.SetAbbr([]Abbr{{K: "kl", V: "kubectl logs"}})
	f2.typeText("klg ")
	if got := f2.sent.String(); got != "" {
		t.Fatalf("klg expanded: %q", got)
	}

	// Deleted before the space: nothing to expand.
	f3 := newCompFixture(t, "prod", 10*time.Millisecond)
	f3.store.SetAbbr([]Abbr{{K: "kl", V: "kubectl logs"}})
	f3.typeText("kl")
	f3.typeText("\x7f\x7f")
	f3.typeText(" ")
	if got := f3.sent.String(); got != "" {
		t.Fatalf("expanded after the key was deleted: %q", got)
	}

	// A client-side command word is not rewritten.
	f4 := newCompFixture(t, "prod", 10*time.Millisecond)
	f4.store.SetAbbr([]Abbr{{K: "kl", V: "kubectl logs"}})
	f4.typeText("xup kl ")
	if got := f4.sent.String(); got != "" {
		t.Fatalf("an abbreviation expanded inside a client command: %q", got)
	}
}

// TestCompleterSilentInAltScreen: a full-screen program is not a prompt, so
// no bar and no capture while it is on screen.
func TestCompleterSilentInAltScreen(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	addRec(t, f.store, "prod", "kubectl get pods", f.now)
	f.comp.ObserveBytes([]byte("\x1b[?1049h"))
	f.typeText("kub")
	if got := f.comp.Suggest(); len(got) != 0 {
		t.Fatalf("bar opened in the alt screen: %+v", got)
	}
	f.screen.set("user@host:~$ ls")
	f.typeText("\r")
	time.Sleep(40 * time.Millisecond)
	for _, rec := range f.records(t, "prod") {
		if rec.Text == "ls" {
			t.Fatalf("recorded in the alt screen: %+v", rec)
		}
	}
	f.comp.ObserveBytes([]byte("\x1b[?1049l"))
	f.typeText("kub")
	if got := f.comp.Suggest(); len(got) == 0 {
		t.Fatal("the bar did not come back after the alt screen")
	}
}

// TestCompleterRecordsCwdFromOSC7: the cwd the shell reports lands in the
// record's C field (plan §2.7).
func TestCompleterRecordsCwdFromOSC7(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.comp.ObserveBytes([]byte("\x1b]7;file://host/srv/app\x07"))
	f.screen.set("user@host:/srv/app$ ls")
	f.typeText("ls")
	f.typeText("\r")
	waitFor(t, "the record", func() bool { return len(f.records(t, "prod")) == 1 })
	if rec := f.records(t, "prod")[0]; rec.C != "/srv/app" {
		t.Fatalf("record cwd = %q", rec.C)
	}
}

// TestCompleterOutputDelaysTheCapture: an output chunk restarts the quiet
// timer, so a command that is still printing is not written down early.
func TestCompleterOutputDelaysTheCapture(t *testing.T) {
	f := newCompFixture(t, "prod", 60*time.Millisecond)
	f.screen.set("user@host:~$ sleep 1; echo hi")
	f.typeText("sleep 1; echo hi")
	f.typeText("\r")
	for i := 0; i < 4; i++ {
		time.Sleep(25 * time.Millisecond)
		f.comp.ObserveBytes([]byte("hi\r\n"))
		if got := f.records(t, "prod"); len(got) != 0 {
			t.Fatalf("recorded while output kept coming: %+v", got)
		}
	}
	waitFor(t, "the record after the output stopped", func() bool { return len(f.records(t, "prod")) == 1 })
}

// TestCompleterCloseCommitsThePendingLine: closing the tab does not lose the
// last command.
func TestCompleterCloseCommitsThePendingLine(t *testing.T) {
	f := newCompFixture(t, "prod", time.Hour)
	f.screen.set("user@host:~$ ls -l")
	f.typeText("ls -l")
	f.typeText("\r")
	if got := f.records(t, "prod"); len(got) != 0 {
		t.Fatalf("written before the quiet timer: %+v", got)
	}
	if err := f.comp.Close(); err != nil {
		t.Fatal(err)
	}
	if got := f.records(t, "prod"); len(got) != 1 || got[0].Text != "ls -l" {
		t.Fatalf("close lost the pending line: %+v", got)
	}
}

// TestCompleterDoesNotExpandAbbrInsideClientCommandWord: covered above, and
// here the line of a client command is not recorded at all.
func TestCompleterSkipsClientCommands(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.screen.set("user@host:~$ xup a.txt")
	f.typeText("xup a.txt")
	f.typeText("\r")
	time.Sleep(40 * time.Millisecond)
	if got := f.records(t, "prod"); len(got) != 0 {
		t.Fatalf("a client command entered the history: %+v", got)
	}
}

// TestCompleterShellHistoryAppearsWithoutRecords: the remote shell's own
// history fills the bar on a store that has never recorded a line — a fresh
// install, or a host the user has only ever used from a terminal. One typed
// character is enough, and nothing is written to the store because of it.
func TestCompleterShellHistoryAppearsWithoutRecords(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	if !f.comp.NeedsShellHistory() {
		t.Fatal("a fresh completer should ask for the shell's history")
	}
	f.comp.LoadShellHistory(map[string][]byte{
		".bash_history": []byte("kubectl get pods\ndocker ps\n"),
	})
	if f.comp.NeedsShellHistory() {
		t.Fatal("the shell would be asked again after its history was loaded")
	}
	f.typeText("k")
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" || cands[0].Source != "shell" {
		t.Fatalf("Suggest after one character = %+v", cands)
	}
	// It is a suggestion, not a record: nothing was written down.
	if got := f.records(t, "prod"); len(got) != 0 {
		t.Fatalf("the shell history was recorded: %+v", got)
	}
	if _, err := os.Stat(f.dir); !os.IsNotExist(err) {
		t.Fatalf("loading the shell history created %s", f.dir)
	}
}

// TestCompleterLoadShellHistoryRefreshesAnOpenBar: the read lands after the
// user has already typed, so the candidates of the current line are
// recomputed and a redraw is asked for.
func TestCompleterLoadShellHistoryRefreshesAnOpenBar(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.typeText("kub")
	if got := f.comp.Suggest(); len(got) != 0 {
		// The built-in table (builtins.go) may answer one typed word; the
		// shell's history has not been read yet, so nothing may come from it.
		for _, c := range got {
			if c.Source != SourceBuiltin {
				t.Fatalf("candidates before the history was read: %+v", got)
			}
		}
	}
	before := f.changeCount()
	f.comp.LoadShellHistory(map[string][]byte{".bash_history": []byte("kubectl get pods\n")})
	cands := f.comp.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("the bar did not fill in: %+v", cands)
	}
	waitFor(t, "the redraw", func() bool { return f.changeCount() > before })
}

// TestCompleterLoadShellHistoryScrubsSecrets: the vault's literal secrets and
// the credential shapes are masked in what the shell's history offers, the
// same way a recorded line is scrubbed.
func TestCompleterLoadShellHistoryScrubsSecrets(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.mu.Lock()
	f.secrets = []string{"hunter2"}
	f.mu.Unlock()
	f.comp.LoadShellHistory(map[string][]byte{
		".zsh_history": []byte(": 1670000000:0;mysql -phunter2 token=abc123\n: 1670000001:0;export API_KEY=zzz999\n"),
	})
	cands := f.store.Complete("prod", "mysql")
	if len(cands) != 1 || cands[0].Text != "mysql -p*** token=***" {
		t.Fatalf("literal secret or token not masked: %+v", cands)
	}
	if cands := f.store.Complete("prod", "export"); len(cands) != 1 || cands[0].Text != "export API_KEY=***" {
		t.Fatalf("credential shape not masked: %+v", cands)
	}
}

// TestCompleterLoadShellHistorySkipsClientCommands: xup/xdn never reach the
// shell, so a line carrying one is not offered from a stale history file.
func TestCompleterLoadShellHistorySkipsClientCommands(t *testing.T) {
	f := newCompFixture(t, "prod", 10*time.Millisecond)
	f.comp.LoadShellHistory(map[string][]byte{".bash_history": []byte("xup a.txt\nxdn b.txt\nkubectl get pods\n")})
	if got := f.store.Complete("prod", "x"); len(got) != 0 {
		t.Fatalf("a client command came from the shell history: %+v", got)
	}
	if got := f.store.Complete("prod", "kub"); len(got) != 1 {
		t.Fatalf("plain commands missing: %+v", got)
	}
}
