package completer

import (
	"strings"
	"testing"
	"time"
)

// TestNextTokensOffersTheNextArgument is acceptance §6 #5: history holding
// `kubectl logs -f deploy/api` offers "api" after `kubectl logs -f deploy `.
func TestNextTokensOffersTheNextArgument(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl logs -f deploy/api", now)
	addRec(t, st, "prod", "kubectl logs -f deploy/web", now)

	ctx := []string{"kubectl", "logs", "-f", "deploy"}
	got := st.NextTokens("prod", ctx)
	if len(got) != 2 {
		t.Fatalf("NextTokens = %+v", got)
	}
	texts := map[string]Candidate{}
	for _, c := range got {
		texts[c.Text] = c
	}
	if _, ok := texts["api"]; !ok {
		t.Fatalf("no api in %+v", got)
	}
	// Accepting it has to replace the space that was typed, so the insert
	// starts with a backspace: `deploy ` + "\x7f/api" is `deploy/api`.
	if ins := texts["api"].Insert; ins != "\x7f/api" {
		t.Fatalf("api insert = %q", ins)
	}
}

// TestNextTokensWholeWord: when the typed space separates whole words, the
// next word is offered as it stands.
func TestNextTokensWholeWord(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "git checkout main", now)
	addRec(t, st, "prod", "git checkout main", now)
	addRec(t, st, "prod", "git checkout dev", now)

	got := st.NextTokens("prod", []string{"git", "checkout"})
	if len(got) != 2 || got[0].Text != "main" || got[0].Insert != "main" || got[0].Uses != 2 {
		t.Fatalf("NextTokens = %+v", got)
	}
	if len(st.NextTokens("prod", nil)) != 0 {
		t.Fatal("an empty context offered tokens")
	}
	// Lines that do not aggregate (shell syntax) are not an argument context.
	addRec(t, st, "prod", "ls && rm -rf x", now)
	if got := st.NextTokens("prod", []string{"ls"}); len(got) != 0 {
		t.Fatalf("a Meta line offered tokens: %+v", got)
	}
}

// TestCompleteSpellingNearMiss: a one-edit misspelling of a command word
// still finds the command, and accepting writes that command name alone — the
// bar may hint at the whole line the command came from, but what lands on the
// prompt is one command.
func TestCompleteSpellingNearMiss(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "kubectl get pods", now)

	got := st.Complete("prod", "kubctl")
	if len(got) != 1 || got[0].Text != "kubectl get pods" {
		t.Fatalf("Complete = %+v", got)
	}
	if want := strings.Repeat("\x7f", len("kubctl")) + "kubectl"; got[0].Insert != want {
		t.Fatalf("Insert = %q, want %q", got[0].Insert, want)
	}
	// Too short to guess from, and a different first letter is not a miss.
	if got := st.Complete("prod", "kub"); len(got) != 1 {
		t.Fatalf("prefix should still match: %+v", got)
	}
	if got := st.Complete("prod", "xubctl"); len(got) != 0 {
		t.Fatalf("a different first letter matched: %+v", got)
	}
	if got := st.Complete("prod", "ku"); len(got) != 1 {
		t.Fatalf("short prefix: %+v", got)
	}
	if got := st.Complete("prod", "zzz"); len(got) != 0 {
		t.Fatalf("unrelated word matched: %+v", got)
	}
}

// TestCompleteGlobalFromOtherHosts: a host with no history of its own can use
// what another open host knows, marked "global".
func TestCompleteGlobalFromOtherHosts(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "systemctl restart nginx", now)
	// "staging" has nothing; loading prod is what makes it visible.
	_ = st.Complete("prod", "systemctl")
	got := st.Complete("staging", "system")
	if len(got) != 1 || got[0].Source != "global" || got[0].Text != "systemctl restart nginx" {
		t.Fatalf("global complete = %+v", got)
	}
	// Host candidates are marked "host" and win over global ones.
	addRec(t, st, "staging", "systemctl status nginx", now)
	got = st.Complete("staging", "system")
	sawHost := false
	for _, c := range got {
		if c.Text == "systemctl status nginx" && c.Source == "host" {
			sawHost = true
		}
	}
	if !sawHost {
		t.Fatalf("host candidate missing: %+v", got)
	}
}

// TestCompleteNeedsANonEmptyPrefix: nothing is offered for an empty line.
func TestCompleteNeedsANonEmptyPrefix(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "ls -l", now)
	for _, prefix := range []string{"", " ", "\t"} {
		if got := st.Complete("prod", prefix); len(got) != 0 {
			t.Fatalf("Complete(%q) = %+v", prefix, got)
		}
	}
}

// TestMaxCandidates: the bar is bounded.
func TestMaxCandidates(t *testing.T) {
	st, now := openTestStore(t)
	for i := 0; i < 30; i++ {
		addRec(t, st, "prod", "cmd"+string(rune('a'+i))+" --x", now)
	}
	if got := st.Complete("prod", "cmd"); len(got) != maxCandidates {
		t.Fatalf("got %d candidates, want %d", len(got), maxCandidates)
	}
}

// TestFrecencyFormula pins the decay: a use today weighs 1, a use 14 days ago
// e^-1.
func TestFrecencyFormula(t *testing.T) {
	now := time.Now()
	if got := frecency(now.UnixMilli(), now); got < 0.999 || got > 1.0001 {
		t.Fatalf("today = %v, want 1", got)
	}
	old := now.Add(-14 * 24 * time.Hour)
	if got := frecency(old.UnixMilli(), now); got < 0.367 || got > 0.369 {
		t.Fatalf("14 days ago = %v, want ~1/e", got)
	}
	if got := frecency(0, now); got != 0 {
		t.Fatalf("no timestamp = %v, want 0", got)
	}
	if got := frecency(now.Add(24*time.Hour).UnixMilli(), now); got != 1 {
		t.Fatalf("future timestamp = %v, want 1", got)
	}
}
