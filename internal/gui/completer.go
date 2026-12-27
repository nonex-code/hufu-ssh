package gui

import (
	"fmt"
	"log"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// completeStore is the window's one history store: ~/.hufu-ssh/complete,
// shared by every tab (plan §2.7). It is opened on first use and is never
// created until there is a line to record, so a fresh install leaves no file
// behind. A store that cannot be opened leaves completion switched off —
// never the session.
func (a *App) completeStore() *completer.FileStore {
	a.completeOnce.Do(func() {
		if a.complete != nil {
			return // a test pinned its own store in a temp directory
		}
		dir, err := appdir.Dir()
		if err != nil {
			log.Printf("completer: %v", err)
			return
		}
		st, err := completer.Open(filepath.Join(dir, "complete"))
		if err != nil {
			log.Printf("completer: open store: %v", err)
			return
		}
		a.complete = st
	})
	return a.complete
}

// completerScreen is the part of the terminal widget the completer reads: the
// screen text for the prompt cross-check.
type completerScreen struct{ h *termHost }

func (s completerScreen) Text() string {
	if s.h == nil {
		return ""
	}
	return s.h.Text()
}

func (s completerScreen) Size() (int, int) {
	if s.h == nil || s.h.w == nil {
		return 80, 24
	}
	return s.h.w.Size()
}

// wireCompleter builds a tab's completer and hooks it to the termcmd session:
// OnTyped sees the idle bytes that went to the shell, OnOutput says a chunk
// of the shell's output reached the screen. It returns nil when there is no
// store — the tab then behaves exactly as before.
//
// Every session the window routes through termcmd.Session (wireCommands)
// gets here, a remote one and a local shell alike: without a session there is
// no typed-line feed and no key hook, which is why a tab that never reaches
// wireCommands has no completion at all.
//
// The shell's own history file is read once per host, off the main thread,
// and handed to the completer as suggestions: this store starts empty on a
// fresh install, while the user's shell has a record from years before. A
// remote tab reads it over SFTP; a local shell tab (localPaneOptions wires it
// through the same wireCommands) reads this machine's files.
func (a *App) wireCompleter(tb *terminalTab, host *termHost, sess *termcmd.Session) *completer.Completer {
	st := a.completeStore()
	if st == nil {
		return nil
	}
	key := completerHostKey(tb)
	comp := completer.New(completer.Config{
		Host:     key,
		Store:    st,
		Screen:   completerScreen{h: host},
		Send:     host.Send,
		Secrets:  a.completerSecrets,
		Busy:     sess.Busy,
		IsClient: a.isClientCommand,
		Session:  fmt.Sprintf("%s#%d", key, tb.id),
		OnChange: a.invalidate,
	})
	sess.OnTyped = comp.Typed
	sess.OnOutput = comp.OutputArrived
	tb.completer = comp
	if comp.NeedsShellHistory() {
		// Reading the history is a file read (over SFTP on a remote tab, from
		// this machine on a local one): a tab's prompt must not wait for it,
		// and the bar fills in when it lands (LoadShellHistory recomputes the
		// candidates and redraws). An empty answer still counts as read — the
		// host is asked once.
		shell, local := host.sh, tb.isLocal()
		go func() {
			comp.LoadShellHistory(completerHistoryFiles(shell, local))
		}()
	}
	return comp
}

// completerHostKey is the key a tab's remembered commands are kept under (and
// the key its history is stored under): the host alias of a remote tab, and
// "local:<shell key>" for a local shell tab. A local tab's tb.host is its
// label ("本地终端", "Git Bash"), which follows the interface language and
// the shell's display name: history under it would split into a bucket per
// language and per label, while the shell's own key ("bash", "zsh", "gitbash",
// "wsl:Ubuntu", …) stays the same across both.
func completerHostKey(tb *terminalTab) string {
	if tb.isLocal() && tb.localShell != nil && tb.localShell.Key != "" {
		return "local:" + tb.localShell.Key
	}
	return tb.host
}

// completerSecrets is the vault's literal secret list, read fresh on every
// capture: Config.Secrets() only grows when the config is parsed again, so
// caching the slice would keep a password saved a minute ago out of the scrub list
// (plan §3 R2).
func (a *App) completerSecrets() []string {
	ag := a.agentRef()
	if ag == nil {
		return nil
	}
	cfg := ag.Config()
	if cfg == nil {
		return nil
	}
	return cfg.Secrets()
}

// isClientCommand reports whether a word names a client-side command (xup,
// xdn, anything else registered on the engine): such a line never enters the
// history, and no abbreviation is expanded inside one.
func (a *App) isClientCommand(word string) bool {
	if word == "" {
		return false
	}
	return a.cmdEngine().Decide(word).Verdict == termcmd.VerdictRun
}

// completerBarMaxRunes bounds one candidate's label in the strip: a long
// command line must not push the rest of the bar (or its hint) out of the
// window. Only the label is cut — Tab still inserts the whole candidate.
const completerBarMaxRunes = 48

// completerBar is the candidate strip under the terminal. It is plain text:
// no element in it takes the keyboard, so the terminal keeps the focus and
// the keys still arrive through Options.OnKey (Tab accepts, Up/Down move,
// Escape closes — plan §2.4, candidate strip instead of an overlay since the
// widget exposes no cursor position). Each label is one line: a row that does
// not fit ellipsizes instead of wrapping or running past the window.
func (a *App) completerBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	if tb.completer == nil {
		return
	}
	cands := tb.completer.Suggest()
	if len(cands) == 0 {
		return
	}
	sel := tb.completer.Selected()
	ui.Row(c).FillWidth().Height(controlH+4).Padding(10, 0).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		for i, cd := range cands {
			color := t.TextMuted
			if i == sel {
				color = t.Accent
			}
			ui.Text(c, truncateRunes(cd.Text, completerBarMaxRunes)).FontSize(fontMicro).TextColor(color).SingleLine()
		}
		ui.Spacer(c)
		ui.Text(c, tr("Tab 接受 · ↑↓ 选择 · Esc 关闭")).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	})
}
