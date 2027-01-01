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

// TestCompleterOnKeyCtrlDigitInserts is acceptance §6 #10 rewritten for the
// keys the completion layer owns: with a candidate in the panel, a remote
// tab's Ctrl+1 accepts it, the insert reaches the shell, and the session was
// idle while it happened. Tab, the arrows, Escape and Enter are the shell's
// and the completer takes none of them.
func TestCompleterOnKeyCtrlDigitInserts(t *testing.T) {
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
	// The shell's own keys pass straight through, candidates or not: none is
	// taken, and nothing is written to the shell. A key that goes by closes the
	// panel (the shell echoes it, so the candidates are stale), so the next
	// key is tried over a fresh Refresh.
	for _, k := range []ui.Key{ui.KeyTab, ui.KeyUp, ui.KeyDown, ui.KeyEscape, ui.KeyLeft, ui.KeyRight} {
		tb.completer.Refresh()
		if len(tb.completer.Suggest()) == 0 {
			t.Fatalf("no candidates to try key %v on", k)
		}
		if opts.OnKey(0, k) {
			t.Fatalf("the completer took key %v from the shell", k)
		}
		if got := sh.writtenString(); got != "kub" {
			t.Fatalf("the shell got %q after key %v, want just the typed bytes", got, k)
		}
	}
	// Alt and Shift with the digit are not the completion chord (AltGr is
	// Ctrl+Alt on Windows: typing it must not accept a candidate).
	for _, mods := range []ui.Modifiers{ui.Ctrl | ui.Alt, ui.Ctrl | ui.Shift} {
		tb.completer.Refresh()
		if tb.completer.OnKey(mods, ui.Key1) {
			t.Fatalf("mods %v + 1 was taken as an acceptance", mods)
		}
		if got := sh.writtenString(); got != "kub" {
			t.Fatalf("mods %v + 1 wrote %q to the shell", mods, got)
		}
	}
	tb.completer.Refresh()
	if !opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 did not reach the completer")
	}
	if got := sh.writtenString(); got != "kubectl get pods" {
		t.Fatalf("the shell got %q, want the inserted line", got)
	}
	// The session never ran a handler over it.
	if tb.cmds.Busy() {
		t.Fatal("the session went busy on a completed line")
	}
	// With no candidate left, Ctrl+1 is nothing at all, and so is Tab.
	if opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 was taken with an empty panel")
	}
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab was taken with an empty panel")
	}
}

// TestCompleterAcceptsTheNthCandidate: Ctrl+2 takes the second candidate the
// panel lists, and Accept(i) does the same by index (the click path).
func TestCompleterAcceptsTheNthCandidate(t *testing.T) {
	a, tb, sh, _, opts := wiredCompleterTab(t, &fakeCmdHandler{name: "xup"})
	// Records in the store, not SetShellHistory: wiring a tab starts a
	// goroutine that reads the shell's history file and then sets the shell
	// history of the host (wireCompleter in completer.go), which would wipe
	// whatever a test pinned there whenever it lands. A record is written
	// synchronously, so the candidates are the same on every run.
	seedRecord(t, a, "prod", "kubectl get pods")
	seedRecord(t, a, "prod", "kubectl logs")
	seedRecord(t, a, "prod", "kubectl describe")
	if _, err := opts.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	cands := tb.completer.Suggest()
	if len(cands) != 3 {
		t.Fatalf("candidates = %+v, want 3", cands)
	}
	// Accept(i) out of range takes nothing.
	if tb.completer.Accept(-1) || tb.completer.Accept(3) {
		t.Fatal("Accept took an index out of range")
	}
	if !opts.OnKey(ui.Ctrl, ui.Key2) {
		t.Fatal("Ctrl+2 did not accept the second candidate")
	}
	if got := sh.writtenString(); got != "kub"+cands[1].Insert {
		t.Fatalf("the shell got %q, want %q", got, "kub"+cands[1].Insert)
	}

	// The click path calls Accept(i) with the index in Suggest(): a second tab
	// on the same host, so the line the first one completed is not in the way.
	sh2 := &fakeShell{}
	tb2 := &terminalTab{id: 2, host: "prod", forwardPane: newForwardPane()}
	var opts2 terminal.Options
	a.wireCommands(tb2, sh2, &opts2)
	tb2.cmdHost.w = &fakeScreen{}
	if _, err := opts2.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb2.completer.Refresh()
	cands2 := tb2.completer.Suggest()
	if len(cands2) == 0 {
		t.Fatal("no candidates to accept by index")
	}
	if !tb2.completer.Accept(0) {
		t.Fatal("Accept(0) took nothing with a candidate on offer")
	}
	if got, want := sh2.writtenString(), "kub"+cands2[0].Insert; got != want {
		t.Fatalf("Accept(0) sent %q, want %q", got, want)
	}
	// And with the panel empty nothing is accepted or sent.
	if tb2.completer.Accept(0) {
		t.Fatal("Accept(0) succeeded with an empty panel")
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
	if tb.completer.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("the completer took Ctrl+1 while a handler runs")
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
	if !opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 did not accept the candidate")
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

// completerPanelApp opens the 命令补全 page with one recorded line, one
// abbreviation and a session on prod, so both sections have something to show.
func completerPanelApp(t *testing.T) (*App, *terminalTab, *ui.Tester) {
	t.Helper()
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
	tt.Frame()
	return a, tb, tt
}

// #507 P1-2⑧: the page's feedback said what happened in the fixed header, away
// from the button that did it. Each section now states its own answer where the
// press was: the abbreviation table under its rows, the data block under its
// 清空 row.
func TestCompleterPanelFeedbackStaysInItsSection(t *testing.T) {
	a, _, tt := completerPanelApp(t)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}

	abbrTop := mustFind(t, tt, "缩写")

	// 添加 with an empty form: the reason is stated in the abbreviation table.
	click("添加")
	note := mustFind(t, tt, "缩写键不能为空或含空格，右边也不能为空")
	if note.Y <= abbrTop.Y || note.Y >= mustFind(t, tt, "数据").Y {
		t.Errorf("the abbreviation answer (y=%.0f) is not inside the 缩写 section (y=%.0f..%.0f)",
			note.Y, abbrTop.Y, mustFind(t, tt, "数据").Y)
	}

	// A real add states itself in the same section.
	a.completerUI.abbrK, a.completerUI.abbrV = "ll", "ls -l"
	tt.Frame()
	click("添加")
	added := mustFind(t, tt, "已添加缩写")
	if added.Y <= mustFind(t, tt, "缩写").Y || added.Y >= mustFind(t, tt, "数据").Y {
		t.Errorf("已添加缩写 (y=%.0f) is not inside the 缩写 section (y=%.0f..%.0f)",
			added.Y, mustFind(t, tt, "缩写").Y, mustFind(t, tt, "数据").Y)
	}
	if len(a.complete.Prefs().Abbr) != 2 {
		t.Fatalf("abbreviations = %+v", a.complete.Prefs().Abbr)
	}

	// 清空 asks once more in its own row, and the answer lands in the data
	// block, not in the header.
	click("清空")
	dataTop := mustFind(t, tt, "数据")
	armed := mustFind(t, tt, "确认清空？")
	if armed.Y <= dataTop.Y {
		t.Errorf("the 清空 confirmation (y=%.0f) is not inside the 数据 section (y=%.0f)",
			armed.Y, dataTop.Y)
	}
	if keys := a.complete.TopKeys("prod", 10); len(keys) == 0 {
		t.Fatal("one press already cleared the history")
	}
	click("确认清空")
	cleared := mustFind(t, tt, "已清空 prod")
	if cleared.Y <= mustFind(t, tt, "数据").Y {
		t.Errorf("已清空 (y=%.0f) is not inside the 数据 section (y=%.0f)", cleared.Y, mustFind(t, tt, "数据").Y)
	}
	if keys := a.complete.TopKeys("prod", 10); len(keys) != 0 {
		t.Fatalf("the history was not cleared: %+v", keys)
	}
}

// #510 P2-4: 删除 (an abbreviation) and 清空 (a host's whole history) ask once
// more in the row they act on; 取消 leaves everything as it was.
func TestCompleterPanelDeleteAndClearAskOnceMore(t *testing.T) {
	a, _, tt := completerPanelApp(t)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v (texts: %v)", label, err, tt.Texts())
		}
		tt.Frame()
	}

	// 删除 arms the row; nothing is dropped yet.
	click("删除")
	if _, ok := tt.Find("确认删除？"); !ok {
		t.Fatalf("删除 did not ask once more: %v", tt.Texts())
	}
	if got := a.complete.Prefs().Abbr; len(got) != 1 || got[0].K != "kl" {
		t.Fatalf("删除 dropped the abbreviation without a second press: %+v", got)
	}
	// 取消 drops the arming and keeps the abbreviation.
	click("取消")
	if _, ok := tt.Find("确认删除？"); ok {
		t.Fatalf("取消 left the confirmation open: %v", tt.Texts())
	}
	if got := a.complete.Prefs().Abbr; len(got) != 1 {
		t.Fatalf("取消 dropped the abbreviation: %+v", got)
	}
	// A second 删除 and its 确认删除 remove it.
	click("删除")
	click("确认删除")
	if got := a.complete.Prefs().Abbr; len(got) != 0 {
		t.Fatalf("确认删除 left the abbreviation: %+v", got)
	}
	removed := mustFind(t, tt, "已删除缩写")
	if removed.Y <= mustFind(t, tt, "缩写").Y || removed.Y >= mustFind(t, tt, "数据").Y {
		t.Errorf("已删除缩写 (y=%.0f) is not inside the 缩写 section (y=%.0f..%.0f)",
			removed.Y, mustFind(t, tt, "缩写").Y, mustFind(t, tt, "数据").Y)
	}

	// 清空 history: 取消 keeps the lines, 确认清空 drops them.
	click("清空")
	click("取消")
	if keys := a.complete.TopKeys("prod", 10); len(keys) == 0 {
		t.Fatal("取消 cleared the history anyway")
	}
	click("清空")
	click("确认清空")
	if keys := a.complete.TopKeys("prod", 10); len(keys) != 0 {
		t.Fatalf("确认清空 left the history: %+v", keys)
	}
}
