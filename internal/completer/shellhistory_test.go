package completer

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestCompleteFromShellHistory: the shell's own history suggests whole
// commands on a store that has no records of its own — one typed character is
// enough, and the candidate stays on its host (no "global" leak).
func TestCompleteFromShellHistory(t *testing.T) {
	st, _ := openTestStore(t)
	st.SetShellHistory("prod", []string{"kubectl get pods", "docker ps"})
	if !st.ShellHistoryLoaded("prod") || st.ShellHistoryLoaded("staging") {
		t.Fatalf("ShellHistoryLoaded = prod:%v staging:%v",
			st.ShellHistoryLoaded("prod"), st.ShellHistoryLoaded("staging"))
	}
	got := st.Complete("prod", "kub")
	if len(got) != 1 || got[0].Text != "kubectl get pods" || got[0].Insert != "ectl get pods" || got[0].Source != "shell" {
		t.Fatalf("Complete(kub) = %+v", got)
	}
	// One character is enough: that is what the user asked for (敲一个关键词出现候选).
	if got := st.Complete("prod", "d"); len(got) != 1 || got[0].Text != "docker ps" {
		t.Fatalf("Complete(d) = %+v", got)
	}
	// Another host sees nothing of this host's shell history: the built-in
	// table answers its own command names (builtins.go), never a line of the
	// shell history that belongs to prod.
	for _, c := range st.Complete("staging", "kub") {
		if c.Source != SourceBuiltin {
			t.Fatalf("another host saw this host's shell history: %+v", c)
		}
	}
}

// TestOwnRecordOutranksShellHistory: the user's own record (what ran through
// hufu-ssh) sorts ahead of the shell's history, even when the shell's file
// carries its line more than once.
func TestOwnRecordOutranksShellHistory(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get deploy", now)
	st.SetShellHistory("prod", []string{"kubectl get pods", "kubectl get pods", "kubectl get pods"})
	got := st.Complete("prod", "kub")
	if len(got) != 2 {
		t.Fatalf("Complete = %+v", got)
	}
	if got[0].Text != "kubectl get deploy" || got[0].Source != "host" {
		t.Fatalf("own record is not first: %+v", got)
	}
	if got[1].Text != "kubectl get pods" || got[1].Source != "shell" {
		t.Fatalf("shell history is not second: %+v", got)
	}
}

// TestCompleteSubstringMatchesTheCommandWord: a typed word (3+ runes) that sits
// inside a command's command word finds it, and accepting completes the command
// name alone — backing over what was typed, never pulling a whole remembered
// command line (arguments and all) onto the prompt.
func TestCompleteSubstringMatchesTheCommandWord(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get pods", now)

	got := st.Complete("prod", "ectl")
	if len(got) != 1 || got[0].Text != "kubectl get pods" {
		t.Fatalf("Complete(ectl) = %+v", got)
	}
	// "ectl" + four backspaces + "kubectl" leaves the command name on the line.
	if want := strings.Repeat("\x7f", len("ectl")) + "kubectl"; got[0].Insert != want {
		t.Fatalf("Insert = %q, want %q", got[0].Insert, want)
	}
	// A word inside the argument list is not a command: it completes nothing,
	// rather than guessing a whole line from a half-typed argument.
	if got := st.Complete("prod", "pods"); len(got) != 0 {
		t.Fatalf("a word in the argument list completed a whole line: %+v", got)
	}
	// Two runes are too short to guess a command from (and no builtin starts
	// with "bc").
	if got := st.Complete("prod", "bc"); len(got) != 0 {
		t.Fatalf("a 2-rune substring matched: %+v", got)
	}
	// A line with arguments is only completed by prefix: no guessing a whole
	// command from a word inside a half-typed argument list.
	if got := st.Complete("prod", "kubectl pods"); len(got) != 0 {
		t.Fatalf("a multi-word line matched by substring: %+v", got)
	}
}

// TestMatchQualityOrdersTheHits: what the user is typing (a prefix) sorts ahead
// of the typed word sitting inside the command word, which sorts ahead of a
// one-letter miss of the command word.
func TestMatchQualityOrdersTheHits(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get pods", now) // the prefix
	addRec(t, st, "prod", "mykubectl run", now)    // inside the command word
	addRec(t, st, "prod", "kubctl run", now)       // one edit away

	got := st.Complete("prod", "kubectl")
	if len(got) != 3 {
		t.Fatalf("Complete = %+v", got)
	}
	if got[0].Text != "kubectl get pods" || got[1].Text != "mykubectl run" || got[2].Text != "kubctl run" {
		t.Fatalf("order = %+v", got)
	}
	// The prefix hit appends; the two guesses write the command name alone.
	if got[0].Insert != " get pods" {
		t.Fatalf("prefix insert = %q", got[0].Insert)
	}
	if want := strings.Repeat("\x7f", 7) + "mykubectl"; got[1].Insert != want {
		t.Fatalf("substring insert = %q, want %q", got[1].Insert, want)
	}
	if want := strings.Repeat("\x7f", 7) + "kubctl"; got[2].Insert != want {
		t.Fatalf("typo insert = %q, want %q", got[2].Insert, want)
	}
}

// TestNextTokensFromShellHistory: argument completion reads the shell's
// history too, and keeps the shell-syntax filter.
func TestNextTokensFromShellHistory(t *testing.T) {
	st, _ := openTestStore(t)
	st.SetShellHistory("prod", []string{"kubectl logs -f deploy/api", "ls && cd /tmp"})
	got := st.NextTokens("prod", []string{"kubectl", "logs", "-f", "deploy"})
	if len(got) != 1 || got[0].Text != "api" || got[0].Insert != "\x7f/api" || got[0].Source != "shell" {
		t.Fatalf("NextTokens = %+v", got)
	}
	if got := st.NextTokens("prod", []string{"ls"}); len(got) != 0 {
		t.Fatalf("a shell-syntax line offered tokens: %+v", got)
	}
}

// TestShellHistorySuggestsOnly: the shell's history is never a record of this
// store — it is not counted in TopKeys, not written to disk, and the hidden
// preference hides it like any other candidate.
func TestShellHistorySuggestsOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.SetShellHistory("prod", []string{"kubectl get pods", "docker ps"})
	if got := st.TopKeys("prod", 5); len(got) != 0 {
		t.Fatalf("shell history counted as a record: %+v", got)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// A second store over the same directory knows nothing of it: memory only.
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	// The built-in table is asked again after the restart (builtins.go); no
	// line of the shell's history may come back from disk.
	for _, c := range st2.Complete("prod", "kub") {
		if c.Source != SourceBuiltin {
			t.Fatalf("shell history was persisted: %+v", c)
		}
	}
	// Hidden hides a shell line and a record alike.
	st2.SetShellHistory("prod", []string{"kubectl get pods"})
	_ = st2.SetPrefs(Prefs{Sanitize: true, RetentionDays: 90, MaxRowsPerHost: 100,
		Abbr: []Abbr{}, Pinned: []string{}, Hidden: []string{"kubectl"}})
	if got := st2.Complete("prod", "kub"); len(got) != 0 {
		t.Fatalf("a hidden command came from the shell history: %+v", got)
	}
}
