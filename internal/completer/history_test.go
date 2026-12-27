package completer

import (
	"fmt"
	"strings"
	"testing"
)

// TestParseHistoryBash: one command per line, blank lines and the CR of a
// CRLF file are not commands.
func TestParseHistoryBash(t *testing.T) {
	data := "ls -la\n\n  git status  \r\nkubectl get pods\r\n"
	got := ParseHistory([]byte(data))
	want := []string{"ls -la", "git status", "kubectl get pods"}
	if len(got) != len(want) {
		t.Fatalf("ParseHistory = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseHistory = %q, want %q", got, want)
		}
	}
	if ParseHistory(nil) != nil || ParseHistory([]byte("")) != nil {
		t.Fatal("an empty file offered lines")
	}
}

// TestParseHistoryZshExtended: the EXTENDED_HISTORY prefix is not part of the
// command, and a zsh multi-line entry (every line but the last ending in a
// backslash) is dropped whole rather than offered as its pieces.
func TestParseHistoryZshExtended(t *testing.T) {
	data := ": 1670000000:0;kubectl get pods\n" +
		": 1670000012:3;git status\n" +
		": 1670000020:0;for i in 1 2; do\\\n" +
		"echo $i\\\n" +
		"done\n" +
		": 1670000030:1;docker ps\n"
	got := ParseHistory([]byte(data))
	want := []string{"kubectl get pods", "git status", "docker ps"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ParseHistory = %q, want %q", got, want)
	}
}

// TestParseHistoryBashContinuation: bash saves a continued line with a
// trailing backslash; both halves belong to one multi-line entry, so neither
// is offered.
func TestParseHistoryBashContinuation(t *testing.T) {
	data := "echo one \\\ntwo\nkubectl get pods\n"
	got := ParseHistory([]byte(data))
	if len(got) != 1 || got[0] != "kubectl get pods" {
		t.Fatalf("ParseHistory = %q, want only the single-line command", got)
	}
	// A doubled backslash is a literal one, not a continuation.
	got = ParseHistory([]byte("printf a\\\\\n"))
	if len(got) != 1 || got[0] != "printf a\\\\" {
		t.Fatalf("ParseHistory = %q, want the line kept whole", got)
	}
	// A continuation with no line after it (end of file) is not a command.
	if got := ParseHistory([]byte("echo tail \\")); len(got) != 0 {
		t.Fatalf("a dangling continuation was offered: %q", got)
	}
}

// TestParseHistoryDropsControl: a line a terminal would act on rather than
// show is not offered.
func TestParseHistoryDropsControl(t *testing.T) {
	data := "ok 1\nbad\ttab\nbad\x1besc\nok 2\n"
	got := ParseHistory([]byte(data))
	if strings.Join(got, "|") != "ok 1|ok 2" {
		t.Fatalf("ParseHistory = %q", got)
	}
}

// TestParseHistorySkipsBashTimestamps: HISTTIMEFORMAT makes bash write a
// `#<epoch>` stamp between commands; it is not a command. A `#` that is not
// followed by digits is left alone.
func TestParseHistorySkipsBashTimestamps(t *testing.T) {
	data := "#1670000000\nls -la\n#1670000012\ngit status\n#not a stamp\n"
	got := ParseHistory([]byte(data))
	if strings.Join(got, "|") != "ls -la|git status|#not a stamp" {
		t.Fatalf("ParseHistory = %q", got)
	}
}

// TestParseHistoryDropsInvalidUTF8: a history file may hold bytes that are
// not UTF-8 (a latin-1 file name, say); they are left out instead of being
// typed into the terminal on accept.
func TestParseHistoryDropsInvalidUTF8(t *testing.T) {
	data := "echo ok\necho \xff\xfe\n"
	got := ParseHistory([]byte(data))
	if strings.Join(got, "|") != "echo ok" {
		t.Fatalf("ParseHistory = %q", got)
	}
}

// TestParseHistoryCap: a huge history file contributes only its newest
// entries.
func TestParseHistoryCap(t *testing.T) {
	var b strings.Builder
	for i := 0; i < maxShellHistoryLines+50; i++ {
		fmt.Fprintf(&b, "cmd-%d\n", i)
	}
	got := ParseHistory([]byte(b.String()))
	if len(got) != maxShellHistoryLines {
		t.Fatalf("got %d lines, want %d", len(got), maxShellHistoryLines)
	}
	if got[len(got)-1] != fmt.Sprintf("cmd-%d", maxShellHistoryLines+49) {
		t.Fatalf("the newest line is missing: %q", got[len(got)-1])
	}
	if got[0] != "cmd-50" {
		t.Fatalf("the oldest kept line = %q, want cmd-50", got[0])
	}
}
