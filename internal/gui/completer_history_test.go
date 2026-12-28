package gui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// wiredCompleterTabWithHistory is wiredCompleterTab (completer_test.go) with
// the history source replaced: a remote tab reads its history files over
// SFTP, which no test has. The stub is installed before wireCommands, because
// the completer asks for the shell's history as it is wired.
func wiredCompleterTabWithHistory(t *testing.T, h *fakeCmdHandler, files map[string][]byte, calls *atomic.Int32) (*App, *terminalTab, *fakeShell, *fakeScreen, terminal.Options) {
	t.Helper()
	old := completerHistoryFiles
	completerHistoryFiles = func(sh io.Writer, local bool) map[string][]byte {
		if local {
			t.Errorf("a remote tab asked for this machine's history")
		}
		if calls != nil {
			calls.Add(1)
		}
		return files
	}
	t.Cleanup(func() { completerHistoryFiles = old })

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

// TestCompleterSuggestsFromShellHistoryAtOneCharacter is the user's report
// turned into a check: a fresh install (no record in this window's store, no
// candidate before) still shows candidates after ONE typed character, because
// the remote shell's own history is read once per host; Ctrl+1 accepts one
// and the shell gets the command — Tab stays the shell's own.
func TestCompleterSuggestsFromShellHistoryAtOneCharacter(t *testing.T) {
	_, tb, sh, _, opts := wiredCompleterTabWithHistory(t, &fakeCmdHandler{name: "xup"},
		map[string][]byte{".bash_history": []byte("kubectl get pods --namespace prod\ndocker ps\n")}, nil)
	if _, err := opts.Conn.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	waitTrue(t, "the shell history to reach the completer", func() bool {
		tb.completer.Refresh()
		return len(tb.completer.Suggest()) > 0
	})
	cands := tb.completer.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods --namespace prod" || cands[0].Source != "shell" {
		t.Fatalf("candidates after one character = %+v", cands)
	}
	// Tab is the shell's: the completer does not take it (the panel closes and
	// the key goes through).
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab reached the completer: it belongs to the shell")
	}
	tb.completer.Refresh()
	if !opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 did not accept the shell-history candidate")
	}
	if got := sh.writtenString(); got != "kubectl get pods --namespace prod" {
		t.Fatalf("the shell got %q, want the completed line", got)
	}
}

// TestCompleterReadsShellHistoryOncePerHost: the host is asked once per
// session, not on every tab, and the lines stay on their host's tabs.
func TestCompleterReadsShellHistoryOncePerHost(t *testing.T) {
	var calls atomic.Int32
	a, tb1, _, _, _ := wiredCompleterTabWithHistory(t, &fakeCmdHandler{name: "xup"},
		map[string][]byte{".bash_history": []byte("kubectl get pods\n")}, &calls)
	if tb1.completer == nil {
		t.Fatal("no completer was wired to the tab")
	}
	waitTrue(t, "the first read", func() bool { return a.complete.ShellHistoryLoaded("prod") })
	if n := calls.Load(); n != 1 {
		t.Fatalf("the history source was called %d times for one host, want 1", n)
	}

	// A second tab on the same host reads nothing again and sees the lines.
	tb2 := &terminalTab{id: 2, host: "prod", forwardPane: newForwardPane()}
	var opts2 terminal.Options
	a.wireCommands(tb2, &fakeShell{}, &opts2)
	if tb2.completer == nil {
		t.Fatal("no completer was wired to the second tab")
	}
	if tb2.completer.NeedsShellHistory() {
		t.Fatal("the second tab asks for the host's history again")
	}
	if _, err := opts2.Conn.Write([]byte("kub")); err != nil {
		t.Fatal(err)
	}
	tb2.completer.Refresh()
	if got := tb2.completer.Suggest(); len(got) != 1 || got[0].Text != "kubectl get pods" {
		t.Fatalf("second tab candidates = %+v", got)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("the history source was called %d times, want 1", n)
	}

	// A host the window has not read asks for its own read.
	other := &terminalTab{id: 3, host: "staging", forwardPane: newForwardPane()}
	var opts3 terminal.Options
	a.wireCommands(other, &fakeShell{}, &opts3)
	waitTrue(t, "the read for the second host", func() bool { return a.complete.ShellHistoryLoaded("staging") })
	if n := calls.Load(); n != 2 {
		t.Fatalf("the history source was called %d times, want 2", n)
	}
}

// TestCompleterPanelBoundsLabelsAndStaysInTheWindow: eight long candidates
// keep the panel inside the window and in eight rows: each label is cut to
// completerLabelMaxRunes, nothing wraps, and the hint stays visible.
func TestCompleterPanelBoundsLabelsAndStaysInTheWindow(t *testing.T) {
	a := completerTestApp(t)
	long := "kubectl get pods --namespace production --output wide --selector app=demo"
	lines := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		lines = append(lines, long+string(rune('a'+i)))
	}
	a.complete.SetShellHistory("prod", lines)
	tb := overlayTabDraft(t, a, "user@host:~$ kubectl", 80, 24, "kubectl")
	comp := tb.completer
	if got := len(comp.Suggest()); got != 8 {
		t.Fatalf("candidates = %d, want 8", got)
	}
	tt := overlayTester(a, tb)

	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel: %v", tt.Texts())
	}
	if panel.X < 0 || panel.X+panel.W > overlayWinW+0.5 {
		t.Fatalf("the panel runs out of the window: x=%.1f w=%.1f", panel.X, panel.W)
	}
	if panel.W > completerPanelMaxW+0.5 {
		t.Fatalf("the panel is wider than its widest allowed size: w=%.1f", panel.W)
	}
	hint, ok := tt.Find(tr("Ctrl+1…8 或点击接受 · Tab 归 shell"))
	if !ok {
		t.Fatalf("the hint is missing: %v", tt.Texts())
	}
	if hint.X < panel.X || hint.X+hint.W > panel.X+panel.W+0.5 || hint.Y < panel.Y || hint.Y+hint.H > panel.Y+panel.H+0.5 {
		t.Fatalf("the hint %+v is not inside the panel %+v", hint, panel)
	}
	lastY := float32(-1)
	for _, cd := range comp.Suggest() {
		label := truncateRunes(cd.Text, completerLabelMaxRunes)
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("candidate %q is not on the panel: %v", label, tt.Texts())
		}
		if r.X < panel.X || r.X+r.W > panel.X+panel.W+0.5 {
			t.Fatalf("candidate %q runs out of the panel: x=%.1f w=%.1f", label, r.X, r.W)
		}
		if r.Y < panel.Y || r.Y+r.H > panel.Y+panel.H+0.5 {
			t.Fatalf("candidate %q is outside the panel (y=%.1f h=%.1f, panel y=%.1f h=%.1f)", label, r.Y, r.H, panel.Y, panel.H)
		}
		if r.Y < lastY {
			t.Fatalf("candidate %q goes back up: y=%.1f after %.1f — the rows wrapped", label, r.Y, lastY)
		}
		if r.H > completerPanelRowH+0.5 {
			t.Fatalf("candidate %q is taller than one row: h=%.1f", label, r.H)
		}
		lastY = r.Y
	}
	if tt.HasText(long + "a") {
		t.Fatal("the panel drew a whole command line instead of the bounded label")
	}
}

// TestReadTailDropsTheCutLine: a history file over the byte cap is read from
// its end, and the half line the read started in is not handed to the parser
// as a command the user never typed.
//
// The file is built of FEW LONG lines on purpose: the tail window starts in
// the middle of one of them, and the line count stays well under the
// parser's own cap (2000 lines), so that cap cannot trim the fragment away
// for us — the cut logic is the only thing keeping it out.
func TestReadTailDropsTheCutLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bash_history")
	const n = 500
	pad := strings.Repeat("x", 1150)
	built := make([]string, 0, n)
	var b strings.Builder
	for i := 0; i < n; i++ {
		ln := fmt.Sprintf("echo %d %s", i, pad)
		built = append(built, ln)
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	if b.Len() <= completerHistoryMaxBytes {
		t.Fatalf("the fixture is %d bytes, not over the %d byte cap", b.Len(), completerHistoryMaxBytes)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	data := readLocalTail(p)
	if len(data) == 0 || len(data) > completerHistoryMaxBytes {
		t.Fatalf("tail read %d bytes, want 1..%d", len(data), completerHistoryMaxBytes)
	}
	lines := completer.ParseHistory(data)
	if len(lines) == 0 {
		t.Fatal("the tail held no command")
	}
	if len(lines) >= 2000 {
		t.Fatalf("the fixture produced %d lines: the parser's cap would hide a fragment", len(lines))
	}
	set := make(map[string]bool, len(built))
	for _, ln := range built {
		set[ln] = true
	}
	for _, ln := range lines {
		if !set[ln] {
			t.Fatalf("a cut line leaked into the history (%d bytes): %q", len(ln), truncateRunes(ln, 60))
		}
	}
	if lines[len(lines)-1] != built[len(built)-1] {
		t.Fatalf("the newest line is missing: %q", truncateRunes(lines[len(lines)-1], 60))
	}
}

// TestReadLocalShellHistoryNames: $HISTFILE and the default files of bash and
// zsh are all tried, and a file that is not there is skipped.
func TestReadLocalShellHistoryNames(t *testing.T) {
	home := t.TempDir()
	histfile := filepath.Join(home, "custom_history")
	if err := os.WriteFile(filepath.Join(home, ".bash_history"), []byte("git status\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(histfile, []byte("docker ps\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := readLocalShellHistoryFrom(home, histfile)
	if string(files["custom_history"]) != "docker ps\n" {
		t.Fatalf("$HISTFILE was not read: %q", files)
	}
	if string(files[".bash_history"]) != "git status\n" {
		t.Fatalf(".bash_history was not read: %q", files)
	}
	files = readLocalShellHistoryFrom(home, filepath.Join(home, "missing"))
	if _, ok := files["missing"]; ok {
		t.Fatalf("a missing $HISTFILE was returned: %q", files)
	}
	if _, ok := files[".bash_history"]; !ok {
		t.Fatalf("the default file was skipped: %q", files)
	}
}
