package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// completerTestApp is the ready window with its history store pinned to a
// temp directory: tests never touch the user's own ~/.hufu-ssh/complete.
func completerTestApp(t *testing.T) *App {
	t.Helper()
	a := readyApp(demoHosts...)
	st, err := completer.Open(filepath.Join(t.TempDir(), "complete"))
	if err != nil {
		t.Fatal(err)
	}
	a.complete = st
	t.Cleanup(func() { _ = st.Close() })
	return a
}

// wiredCompleterTab is wiredTab (termcmd_test.go) over a temp store.
func wiredCompleterTab(t *testing.T, h *fakeCmdHandler) (*App, *terminalTab, *fakeShell, *fakeScreen, terminal.Options) {
	t.Helper()
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{h}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &fakeShell{}
	scr := &fakeScreen{}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	tb.cmdHost.w = scr
	return a, tb, sh, scr, opts
}

// seedRecord writes one history line the way the completer would, with the
// aggregation key the completer's own NormKey gives it.
func seedRecord(t *testing.T, a *App, host, text string) {
	t.Helper()
	rec := completer.Record{
		Text: text,
		K:    completer.NormKey(text, func(w string) bool { return w == "xup" || w == "xdn" }),
		T:    time.Now().UnixMilli(),
		H:    host,
	}
	if err := a.complete.Append(rec); err != nil {
		t.Fatal(err)
	}
}

// TestCompleterOnKeyTabInserts is acceptance §6 #10: with a candidate in the
// bar, a remote tab's Tab goes through the completer, the insert reaches the
// shell, and the session was idle while it happened.
func TestCompleterOnKeyTabInserts(t *testing.T) {
	a, tb, sh, _, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	if tb.completer == nil {
		t.Fatal("no completer was wired to the tab")
	}
	seedRecord(t, a, "prod", "kubectl get pods")

	if _, err := opts.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	cands := tb.completer.Suggest()
	if len(cands) != 1 || cands[0].Insert != "ectl get pods" {
		t.Fatalf("candidates = %+v", cands)
	}
	if tb.cmds.Busy() {
		t.Fatal("the session should be idle before accepting")
	}
	if !opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab did not reach the completer")
	}
	if got := sh.writtenString(); got != "kubectl get pods" {
		t.Fatalf("the shell got %q, want the inserted line", got)
	}
	// The session never ran a handler over it.
	if tb.cmds.Busy() {
		t.Fatal("the session went busy on a completed line")
	}
	// With no bar left, Tab is the shell's again.
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab was taken with an empty bar")
	}
}

// TestCompleterDoesNotEatEnter: Enter is never the completer's key;
// on a plain line it reaches the shell as typed.
func TestCompleterDoesNotEatEnter(t *testing.T) {
	a, tb, _, scr, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	seedRecord(t, a, "prod", "kubectl get pods")
	opts.Conn.Write([]byte("kub"))
	tb.completer.Refresh()
	if len(tb.completer.Suggest()) == 0 {
		t.Fatal("no candidates to test with")
	}
	scr.setText("user@host:~$ kub")
	if tb.completer.OnKey(0, ui.KeyEnter) {
		t.Fatal("the completer took Enter")
	}
	// termcmd passes a plain line to the shell, so the shell gets its Enter.
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("termcmd took Enter for a plain line")
	}
}

// TestCompleterDoesNotEatEnterWhenBusy: while a client-side command runs,
// neither Tab nor Enter is the completer's, and nothing is inserted.
func TestCompleterDoesNotEatEnterWhenBusy(t *testing.T) {
	h := &fakeCmdHandler{name: "xup", block: make(chan struct{}), done: make(chan struct{}, 1)}
	a, tb, sh, scr, opts := wiredCompleterTab(t, h)
	seedRecord(t, a, "prod", "kubectl get pods")

	// Run a client-side command: the session becomes busy.
	opts.Conn.Write([]byte("xup a.txt"))
	scr.setText("user@host:~$ xup a.txt")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter should be taken for the handler line")
	}
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	opts.Conn.Read(buf)
	scr.setText("user@host:~$ ")
	opts.Conn.Read(buf) // begins the handler
	if !tb.cmds.Busy() {
		t.Fatal("the handler should be running")
	}
	if tb.completer.OnKey(0, ui.KeyEnter) {
		t.Fatal("the completer took Enter while a handler runs")
	}
	if tb.completer.OnKey(0, ui.KeyTab) {
		t.Fatal("the completer took Tab while a handler runs")
	}
	if got := sh.writtenString(); got != "xup a.txt\x15" {
		t.Fatalf("bytes leaked to the shell while busy: %q", got)
	}
	close(h.block)
	<-h.done
}

// TestCompleterSilentOnEmptyHistory is acceptance §6 #1 at the window level:
// no history means no candidate, no key taken and no file written.
func TestCompleterSilentOnEmptyHistory(t *testing.T) {
	a, tb, sh, _, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	opts.Conn.Write([]byte("ls"))
	tb.completer.Refresh()
	if got := tb.completer.Suggest(); len(got) != 0 {
		t.Fatalf("an empty history offered %+v", got)
	}
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab was taken with no history")
	}
	if got := sh.writtenString(); got != "ls" {
		t.Fatalf("the shell got %q, want just the typed bytes", got)
	}
	entries, err := os.ReadDir(filepath.Join(a.complete.Dir(), "history"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("an empty history wrote files: %v", entries)
	}
}

// TestCompleterBarShowsCandidates renders the strip drawn under the terminal.
func TestCompleterBarShowsCandidates(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	comp := completer.New(completer.Config{Host: "prod", Store: a.complete, Debounce: -1})
	defer comp.Close()
	comp.Typed([]byte("kub"))
	tb := &terminalTab{id: 1, host: "prod", completer: comp}
	tt := ui.NewTester(func(c *ui.Context) { a.completerBar(c, a.applyTheme(c), tb) }, 900, 60)
	if !tt.HasText("kubectl get pods") {
		t.Fatalf("the bar is missing the candidate: %v", tt.Texts())
	}
	if !tt.HasText("Tab 接受 · ↑↓ 选择 · Esc 关闭") {
		t.Fatalf("the bar is missing its hint: %v", tt.Texts())
	}
}

// TestCompleterPanelShowsTopKeysAndAbbreviations renders the management window
// headless: the host's top keys, the abbreviation table and the data switches
// all have to be there.
func TestCompleterPanelShowsTopKeysAndAbbreviations(t *testing.T) {
	a := completerTestApp(t)
	if err := a.complete.Append(completer.Record{
		Text: "kubectl get pods", K: "kubectl get", T: time.Now().UnixMilli(), H: "prod",
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.complete.SetAbbr([]completer.Abbr{{K: "kl", V: "kubectl logs"}}); err != nil {
		t.Fatal(err)
	}
	tb := &terminalTab{id: 1, host: "prod"}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	tt := ui.NewTester(a.completerPanelView, 760, 800)
	for _, want := range []string{
		"最常用命令", "kubectl get", "1 次",
		"缩写", "kl → kubectl logs",
		"暂停记录（新命令不再写入磁盘）", "落盘前脱敏",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the panel is missing %q: %v", want, tt.Texts())
		}
	}
}

// waitTrue polls until cond holds (the quiet timer in the completer is a real
// timer).
func waitTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestCompleterRecordsALineThroughTheWiring drives one plain line through the
// real wiring: typed bytes on the Conn, the widget's Enter, the screen text the
// prompt cross-check reads — and expects the record on disk (S2).
func TestCompleterRecordsALineThroughTheWiring(t *testing.T) {
	a, tb, _, scr, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	if _, err := opts.Conn.Write([]byte("ls -l")); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ ls -l")
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter on a plain line belongs to the shell")
	}
	// What the widget does when OnKey passes: the Enter goes down the write
	// path, which is how the completer hears that the line was submitted.
	if _, err := opts.Conn.Write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	waitTrue(t, "the record in the store", func() bool {
		cands := a.complete.Complete("prod", "ls")
		return len(cands) == 1 && cands[0].Text == "ls -l"
	})
	if keys := a.complete.TopKeys("prod", 5); len(keys) != 1 || keys[0].Key != "ls" || keys[0].Uses != 1 {
		t.Fatalf("TopKeys = %+v", keys)
	}
	if tb.completer == nil {
		t.Fatal("no completer on the tab")
	}
}

// TestCompleterRecoversAfterAClientCommand is C1: when termcmd takes Enter for
// a client-side command, the completer's draft line must be forgotten, or the
// next line typed would read "xup a.txtkub" and offer nothing.
func TestCompleterRecoversAfterAClientCommand(t *testing.T) {
	h := &fakeCmdHandler{name: "xup", done: make(chan struct{}, 1)}
	a, tb, fsh, scr, opts := wiredCompleterTab(t, h)
	seedRecord(t, a, "prod", "kubectl get pods")

	// A client-side command: termcmd takes the Enter and runs the handler.
	if _, err := opts.Conn.Write([]byte("xup a.txt")); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ xup a.txt")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter should be taken for the handler line")
	}
	fsh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	opts.Conn.Read(buf)
	scr.setText("user@host:~$ ")
	opts.Conn.Read(buf) // begins the handler
	<-h.done
	waitTrue(t, "the session to go idle", func() bool { return !tb.cmds.Busy() })

	// The line after it completes again.
	if _, err := opts.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	cands := tb.completer.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" || cands[0].Insert != "ectl get pods" {
		t.Fatalf("no candidates after a client-side command (draft line stale): %+v", cands)
	}
}

// TestCompleterSuggestsAfterAnArrowKeyThroughTheWiring: ↑ makes termcmd's
// tracker lose the line (unknown until Enter); typing on the recalled line
// still completes, read off the screen, and Tab replaces the shell's line
// whole (^A ^K then the command) because the cursor's place is unknown.
func TestCompleterSuggestsAfterAnArrowKeyThroughTheWiring(t *testing.T) {
	a, tb, sh, scr, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	seedRecord(t, a, "prod", "kubectl get pods")
	scr.setText("user@host:~$ ")
	if _, err := opts.Conn.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	scr.setText("user@host:~$ k")
	// ↑: the shell recalls a command; the tracker loses the line.
	if _, err := opts.Conn.Write([]byte("\x1b[A")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	if got := tb.completer.Suggest(); len(got) != 0 {
		t.Fatalf("the bar opened on an arrow key alone: %+v", got)
	}
	scr.setText("user@host:~$ kubectl get po")
	if _, err := opts.Conn.Write([]byte("o")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	cands := tb.completer.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" {
		t.Fatalf("candidates after typing on a recalled line = %+v", cands)
	}
	if !opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab did not accept the candidate")
	}
	if got := sh.writtenString(); !strings.HasSuffix(got, "\x01\x0bkubectl get pods") {
		t.Fatalf("the shell got %q, want the line replaced whole", got)
	}
}

// TestCompleterPanelPauseToggle: the pause checkbox writes the preference.
func TestCompleterPanelPauseToggle(t *testing.T) {
	a := completerTestApp(t)
	tb := &terminalTab{id: 1, host: "prod"}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	tt := ui.NewTester(a.completerPanelView, 760, 800)
	if err := tt.Click("暂停记录（新命令不再写入磁盘）"); err != nil {
		t.Fatalf("click pause: %v", err)
	}
	tt.Frame()
	if !a.complete.Prefs().Paused {
		t.Fatal("the pause switch did not reach the store")
	}
	if !tt.HasText("已保存") {
		t.Fatalf("no confirmation shown: %v", tt.Texts())
	}
}
