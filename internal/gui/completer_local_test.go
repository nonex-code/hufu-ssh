package gui

import (
	"io"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/localshell"
)

// A local shell tab is wired the way a remote one is — localPaneOptions →
// wireCommands → wireCompleter (termcmd_local.go) — so it gets a completer
// too. What differs is where its history comes from: this machine's
// ~/.bash_history and ~/.zsh_history, not SFTP, and its key in the store is
// the shell's own key rather than its (translated) label.

// stubCompleterHistory replaces the history source for one test: files is
// what the read answers, calls records whether each read was a local one.
func stubCompleterHistory(t *testing.T, files map[string][]byte, calls *[]bool) {
	t.Helper()
	old := completerHistoryFiles
	completerHistoryFiles = func(sh io.Writer, local bool) map[string][]byte {
		if calls != nil {
			*calls = append(*calls, local)
		}
		return files
	}
	t.Cleanup(func() { completerHistoryFiles = old })
}

// wireLocalCompleterTab wires one local shell tab over a fake shell and a fake
// screen: no shell process is started and no terminal widget is built.
func wireLocalCompleterTab(a *App, id int, label string, shell *fakeShell, scr *fakeScreen) (*terminalTab, terminal.Options) {
	tb := &terminalTab{id: id, host: label, label: label, forwardPane: newForwardPane()}
	sh := localshell.Shell{Key: "bash", Label: "Bash"}
	tb.localShell = &sh
	opts := a.localPaneOptions(tb, shell)
	tb.cmdHost.w = scr
	return tb, opts
}

// TestLocalTabCompletesFromItsOwnHistory: a local shell tab shows candidates
// from its history after ONE typed character, Ctrl+1 accepts one and the local
// shell receives the completed line (Tab is the shell's own); the history read
// is this machine's (local=true), not a remote SFTP read.
func TestLocalTabCompletesFromItsOwnHistory(t *testing.T) {
	var calls []bool
	stubCompleterHistory(t, map[string][]byte{".bash_history": []byte("kubectl get pods\ndocker ps\n")}, &calls)
	a := completerTestApp(t)
	a.cmdHandlers = nil // the built-ins: mdview, xup, xdn, ai
	shell, scr := &fakeShell{}, &fakeScreen{}
	tb, opts := wireLocalCompleterTab(a, 1, "本地终端", shell, scr)
	if tb.completer == nil {
		t.Fatal("a local shell tab got no completer: typing there would never show candidates")
	}
	waitTrue(t, "the local history to reach the completer", func() bool {
		return a.complete.ShellHistoryLoaded("local:bash")
	})
	if len(calls) != 1 || !calls[0] {
		t.Fatalf("history source calls = %v, want one local read (this machine's files)", calls)
	}

	scr.setText("dev@devbox:~/workspace$ ")
	if _, err := opts.Conn.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	tb.completer.Refresh()
	cands := tb.completer.Suggest()
	if len(cands) != 1 || cands[0].Text != "kubectl get pods" || cands[0].Source != "shell" {
		t.Fatalf("local tab candidates after one character = %+v", cands)
	}
	// Tab is the shell's: the completer does not take it (the panel closes and
	// the key goes through).
	if opts.OnKey(0, ui.KeyTab) {
		t.Fatal("Tab reached the completer in a local tab: it belongs to the shell")
	}
	tb.completer.Refresh()
	if !opts.OnKey(ui.Ctrl, ui.Key1) {
		t.Fatal("Ctrl+1 did not reach the completer in a local tab")
	}
	if got := shell.writtenString(); got != "kubectl get pods" {
		t.Fatalf("the local shell got %q, want the completed line", got)
	}
	if tb.cmds.Busy() {
		t.Fatal("the local session went busy on a completed line")
	}
}

// TestLocalTabHistoryKeyIsTheShellNotItsLabel: a local tab's tb.host is its
// label ("本地终端", "Local terminal"), which follows the interface language.
// The history is kept under the shell's own key, so the same shell in another
// tab finds the record it already has and does not read the files again.
func TestLocalTabHistoryKeyIsTheShellNotItsLabel(t *testing.T) {
	var calls []bool
	stubCompleterHistory(t, map[string][]byte{".zsh_history": []byte("git status\n")}, &calls)
	a := completerTestApp(t)
	a.cmdHandlers = nil

	tb1, _ := wireLocalCompleterTab(a, 1, "本地终端", &fakeShell{}, &fakeScreen{})
	if tb1.completer == nil {
		t.Fatal("no completer on the first local tab")
	}
	waitTrue(t, "the first read", func() bool { return a.complete.ShellHistoryLoaded("local:bash") })

	tb2, opts2 := wireLocalCompleterTab(a, 2, "Local terminal", &fakeShell{}, &fakeScreen{})
	if tb2.completer == nil {
		t.Fatal("no completer on the second local tab")
	}
	if tb2.completer.NeedsShellHistory() {
		t.Fatal("the same shell asked for its history again under another label")
	}
	if len(calls) != 1 {
		t.Fatalf("history source calls = %d, want 1", len(calls))
	}
	if _, err := opts2.Conn.Write([]byte("g")); err != nil {
		t.Fatal(err)
	}
	tb2.completer.Refresh()
	if got := tb2.completer.Suggest(); len(got) != 1 || got[0].Text != "git status" {
		t.Fatalf("second local tab candidates = %+v", got)
	}
}
