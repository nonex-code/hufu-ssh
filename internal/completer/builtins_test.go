package completer

import (
	"strings"
	"testing"
)

// TestBuiltinTableIsPlainCommandNames: the table holds what it says it does —
// bare lower-case command words, no duplicates, and no entry that is the
// beginning of another one (typing "ls" in full must not drag "lsof" along, and
// a shorter name must not answer for a longer one).
func TestBuiltinTableIsPlainCommandNames(t *testing.T) {
	seen := map[string]bool{}
	for _, name := range builtinCommands {
		if name == "" || name != strings.ToLower(name) || strings.ContainsAny(name, " \t") {
			t.Fatalf("builtin %q is not a plain command word", name)
		}
		if seen[name] {
			t.Fatalf("builtin %q is listed twice", name)
		}
		seen[name] = true
	}
	for _, a := range builtinCommands {
		for _, b := range builtinCommands {
			if a != b && strings.HasPrefix(b, a) {
				t.Fatalf("builtin %q begins with builtin %q", b, a)
			}
		}
	}
}

// TestBuiltinPrefixAnswersOnlyACommandWord: two typed runes are enough for the
// table; one is not (the bar only holds eight rows), and a line that already
// carries a space is an argument list, not a command word.
func TestBuiltinPrefixAnswersOnlyACommandWord(t *testing.T) {
	if got := builtinPrefix("k"); len(got) != 0 {
		t.Fatalf("one rune answered with %v", got)
	}
	if got := builtinPrefix("kub"); len(got) != 1 || got[0] != "kubectl" {
		t.Fatalf("builtinPrefix(kub) = %v", got)
	}
	if got := builtinPrefix("git"); len(got) != 0 {
		t.Fatalf("a fully typed command answered with %v", got)
	}
	if got := builtinPrefix("cd "); len(got) != 0 {
		t.Fatalf("an argument context answered with %v", got)
	}
}

// TestCompleteBuiltinsOnAFreshHost is the user's ask (「常用命令内置补全」): a
// host with no history at all still completes the common commands, marked
// "builtin", and accepting one writes the rest of the command name only.
func TestCompleteBuiltinsOnAFreshHost(t *testing.T) {
	st, _ := openTestStore(t)
	got := st.Complete("brand-new", "kub")
	if len(got) != 1 || got[0].Text != "kubectl" || got[0].Insert != "ectl" || got[0].Source != SourceBuiltin {
		t.Fatalf("Complete(kub) on a fresh host = %+v", got)
	}
	got = st.Complete("brand-new", "system")
	if len(got) != 1 || got[0].Text != "systemctl" || got[0].Insert != "ctl" {
		t.Fatalf("Complete(system) = %+v", got)
	}
	// The table is a hint, never a record: nothing lands in TopKeys or on disk.
	if keys := st.TopKeys("brand-new", 10); len(keys) != 0 {
		t.Fatalf("a builtin became a record: %+v", keys)
	}
	// Two runes are enough for the table; one is the history's turn.
	for _, one := range []string{"c", "d", "s", "k", "g"} {
		for _, c := range st.Complete("brand-new", one) {
			if c.Source == SourceBuiltin {
				t.Fatalf("one typed rune %q reached the builtin table: %+v", one, c)
			}
		}
	}
}

// TestCompleteBuiltinsSortBehindTheUsersOwn: a record of the user's own (and
// the shell's history) always stands in front of the built-in table, and a
// command word the history already answers for is not offered twice as a bare
// name beside its own lines.
func TestCompleteBuiltinsSortBehindTheUsersOwn(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get pods", now)
	got := st.Complete("prod", "kub")
	if len(got) != 1 || got[0].Source != "host" || got[0].Text != "kubectl get pods" {
		t.Fatalf("the builtin was offered beside its own line: %+v", got)
	}
	st2, now2 := openTestStore(t)
	addRec(t, st2, "prod", "tail -f /var/log/syslog", now2)
	got = st2.Complete("prod", "ta")
	if len(got) != 2 {
		t.Fatalf("Complete(ta) = %+v, want the record and the builtin left over", got)
	}
	if got[0].Text != "tail -f /var/log/syslog" || got[0].Source != "host" {
		t.Fatalf("the record did not stand in front of the builtin: %+v", got)
	}
	if got[1].Text != "tar" || got[1].Source != SourceBuiltin || got[1].Insert != "r" {
		t.Fatalf("the builtin behind it = %+v", got[1])
	}
	// One rune: the record answers, the table does not.
	addRec(t, st2, "prod", "kdump status", now2)
	if got := st2.Complete("prod", "k"); len(got) != 1 || got[0].Source != "host" {
		t.Fatalf("Complete(k) = %+v", got)
	}
}

// TestCompleteBuiltinsInAnArgumentContext: once a space is typed the line is an
// argument list, so the built-in table has nothing to say — it completes a
// command word, not an argument.
func TestCompleteBuiltinsInAnArgumentContext(t *testing.T) {
	st, _ := openTestStore(t)
	for _, prefix := range []string{"cd x", "cd ", "cp -r", "ssh prod"} {
		for _, c := range st.Complete("brand-new", prefix) {
			if c.Source == SourceBuiltin {
				t.Fatalf("Complete(%q) offered builtin %q in an argument context", prefix, c.Text)
			}
		}
	}
}

// TestCompleteBuiltinsRespectHidden: hiding a command hides its builtin too, the
// same way it hides a record or a shell history line of that command.
func TestCompleteBuiltinsRespectHidden(t *testing.T) {
	st, _ := openTestStore(t)
	if got := st.Complete("prod", "kub"); len(got) != 1 {
		t.Fatalf("Complete(kub) = %+v", got)
	}
	p := st.Prefs()
	p.Hidden = []string{"kubectl"}
	if err := st.SetPrefs(p); err != nil {
		t.Fatal(err)
	}
	if got := st.Complete("prod", "kub"); len(got) != 0 {
		t.Fatalf("a hidden command still came from the builtin table: %+v", got)
	}
}

// TestCompleteBuiltinsAreBounded: the bar holds maxCandidates rows whatever the
// table would offer for a two-rune prefix.
func TestCompleteBuiltinsAreBounded(t *testing.T) {
	st, _ := openTestStore(t)
	if got := st.Complete("prod", "sy"); len(got) > maxCandidates {
		t.Fatalf("Complete(sy) = %d candidates, want at most %d", len(got), maxCandidates)
	}
}

// TestMatchQualityGuessesTheCommandWordOnly is the user's second ask
// (「补全只能单命令补全，比如 cd xxxx 只能补全 cd」): every guess is about the
// command word — the first word of the line — and a line that already carries a
// space is answered by a prefix continuation only, never replaced.
func TestMatchQualityGuessesTheCommandWordOnly(t *testing.T) {
	// A prefix continues the line, so nothing typed is lost.
	if q, ok := matchQuality("cd xx", "cd xxxx"); !ok || q != matchPrefix {
		t.Fatalf("matchQuality(cd xx) = %v %v", q, ok)
	}
	// A word of the argument list is not a command: "xxxx" answers nothing.
	if _, ok := matchQuality("xxxx", "cd xxxx"); ok {
		t.Fatal("a word inside the argument list matched")
	}
	if _, ok := matchQuality("pods", "kubectl get pods"); ok {
		t.Fatal("a word inside the argument list matched")
	}
	// The command word itself still answers, all three ways.
	if q, ok := matchQuality("kube", "kubectl get pods"); !ok || q != matchPrefix {
		t.Fatalf("matchQuality(kube) = %v %v", q, ok)
	}
	if q, ok := matchQuality("ectl", "kubectl get pods"); !ok || q != matchSubstring {
		t.Fatalf("matchQuality(ectl) = %v %v", q, ok)
	}
	if q, ok := matchQuality("kubctl", "kubectl get pods"); !ok || q != matchTypo {
		t.Fatalf("matchQuality(kubctl) = %v %v", q, ok)
	}
	// A command word beginning with what was typed answers even when the line
	// itself does not begin with it (leading space, quoting, a wrapper word).
	if q, ok := matchQuality("kube", " kubectl get pods"); !ok || q != matchWordStart {
		t.Fatalf("matchQuality(kube, leading space) = %v %v", q, ok)
	}
	// A guess writes the command name alone: never a whole remembered line.
	if got := completeInsert("kubctl", "kubectl get pods", matchTypo, strings.Repeat("\x7f", 6)); got != strings.Repeat("\x7f", 6)+"kubectl" {
		t.Fatalf("guessed insert = %q", got)
	}
	if got := completeInsert("kube", "kubectl get pods", matchPrefix, strings.Repeat("\x7f", 4)); got != "ctl get pods" {
		t.Fatalf("prefix insert = %q", got)
	}
}

// TestCompleteInAnArgumentContextDoesNotReplaceTheLine: with a space typed, the
// only candidates are lines that really begin with what was typed, and accepting
// one appends the rest — the line the user is writing is never swapped for a
// remembered command.
func TestCompleteInAnArgumentContextDoesNotReplaceTheLine(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "cd /var/log/nginx", now)
	addRec(t, st, "prod", "cd /var/log/mysql", now)

	got := st.Complete("prod", "cd /var/lo")
	if len(got) != 2 {
		t.Fatalf("Complete(cd /var/lo) = %+v", got)
	}
	for _, c := range got {
		if strings.HasPrefix(c.Insert, "\x7f") || !strings.HasPrefix(c.Text, "cd /var/lo") {
			t.Fatalf("a candidate would replace the typed line: %+v", c)
		}
	}
	if got := st.Complete("prod", "cd xxxx"); len(got) != 0 {
		t.Fatalf("an argument context answered with %+v", got)
	}
	// What is typed is never lost: in an argument context a candidate only
	// appends the rest of a line that really starts with what was typed.
	if got := st.Complete("prod", "cd "); len(got) != 2 {
		t.Fatalf("Complete(cd ) = %+v", got)
	}
	for _, c := range st.Complete("prod", "cd ") {
		if strings.HasPrefix(c.Insert, "\x7f") {
			t.Fatalf("a candidate would back over the typed line: %+v", c)
		}
	}
}
