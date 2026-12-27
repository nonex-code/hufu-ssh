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
	if got := st.Complete("staging", "kub"); len(got) != 0 {
		t.Fatalf("another host saw this host's shell history: %+v", got)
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

// TestCompleteSubstringMatchesSingleWord: a typed word (3+ runes) that sits
// inside a command finds it, and accepting replaces the typed word (the
// insert backs over it) instead of appending to it.
func TestCompleteSubstringMatchesSingleWord(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get pods", now)

	got := st.Complete("prod", "pods")
	if len(got) != 1 || got[0].Text != "kubectl get pods" {
		t.Fatalf("Complete(pods) = %+v", got)
	}
	if want := strings.Repeat("\x7f", len("pods")) + "kubectl get pods"; got[0].Insert != want {
		t.Fatalf("Insert = %q, want %q", got[0].Insert, want)
	}
	// Two runes are too short to guess a command from.
	if got := st.Complete("prod", "po"); len(got) != 0 {
		t.Fatalf("a 2-rune substring matched: %+v", got)
	}
	// A line with arguments is only completed by prefix: no guessing a whole
	// command from a word inside a half-typed argument list.
	if got := st.Complete("prod", "kubectl pods"); len(got) != 0 {
		t.Fatalf("a multi-word line matched by substring: %+v", got)
	}
}

// TestMatchQualityOrdersTheHits: what the user is typing (a prefix) sorts
// ahead of a word inside a command, which sorts ahead of a hit inside a word.
func TestMatchQualityOrdersTheHits(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl pods list", now)
	st.SetShellHistory("prod", []string{"xpods-tool"})

	got := st.Complete("prod", "pods")
	if len(got) != 2 {
		t.Fatalf("Complete = %+v", got)
	}
	if got[0].Text != "kubectl pods list" || got[1].Text != "xpods-tool" {
		t.Fatalf("order = %+v", got)
	}

	st2, now2 := openTestStore(t)
	addRec(t, st2, "prod", "checker", now2)           // prefix
	addRec(t, st2, "prod", "git checkout main", now2) // a word starts with it
	got = st2.Complete("prod", "check")
	if len(got) != 2 || got[0].Text != "checker" || got[1].Text != "git checkout main" {
		t.Fatalf("prefix did not beat a word-start hit: %+v", got)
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
	if got := st2.Complete("prod", "kub"); len(got) != 0 {
		t.Fatalf("shell history was persisted: %+v", got)
	}
	// Hidden hides a shell line and a record alike.
	st2.SetShellHistory("prod", []string{"kubectl get pods"})
	_ = st2.SetPrefs(Prefs{Sanitize: true, RetentionDays: 90, MaxRowsPerHost: 100,
		Abbr: []Abbr{}, Pinned: []string{}, Hidden: []string{"kubectl"}})
	if got := st2.Complete("prod", "kub"); len(got) != 0 {
		t.Fatalf("a hidden command came from the shell history: %+v", got)
	}
}
