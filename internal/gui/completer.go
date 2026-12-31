package gui

import (
	"fmt"
	"log"
	"path/filepath"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// completeStore is the window's one history store, shared by every tab
// (plan §2.7). The history itself lives on the server now
// (completer_server.go): the store is the server's, behind a temporary local
// cache that the suggestion engine reads. It is opened on first use, and the
// read from the server runs off the main thread — the terminal is wired
// before the answer lands, and the candidates fill in when it does. A store
// that cannot be opened leaves completion switched off — never the session.
func (a *App) completeStore() completerStore {
	a.completeOnce.Do(func() {
		if a.complete != nil {
			return // a test pinned its own store in a temp directory
		}
		// The pre-mux store on this machine: read once for the one-time
		// import, never written any more.
		local := ""
		if dir, err := appdir.Dir(); err == nil {
			local = filepath.Join(dir, "complete")
		}
		st, err := a.newServerCompleterStore(local)
		if err != nil {
			log.Printf("completer: open store: %v", err)
			return
		}
		a.complete = st
		go st.load()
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
	// This tab's host is the one whose history is needed now: read it (once)
	// from the server, off the main thread; candidates fill in when it lands.
	a.ensureCompleterHost(key)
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
		// and the candidates fill in when it lands (LoadShellHistory
		// recomputes the candidates and redraws). An empty answer still counts
		// as read — the host is asked once.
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
	// TODO(batch 7): config_get is sanitized, so the window no longer knows
	// the vault's literal secrets; the scrub list is empty until the server
	// hands it over (masked).
	cfg := a.config()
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
