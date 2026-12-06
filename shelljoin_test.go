package main

import "testing"

// F2.1: the CLI receives an argv but the daemon runs one shell string. Joining
// with plain spaces silently dropped quoted segments: `exec h -- sh -c
// "echo A; echo B"` reached the remote shell as `sh -c echo A; echo B`, so
// every multi-statement command, pipe and shell variable lost its meaning.
func TestShellJoinKeepsQuotedSegments(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"plain words", []string{"uname", "-a"}, "uname -a"},
		{"shell -c with a script", []string{"sh", "-c", "echo A; echo B"}, `sh -c 'echo A; echo B'`},
		{"pipe inside a script", []string{"sh", "-c", "seq 1 5 | wc -l"}, `sh -c 'seq 1 5 | wc -l'`},
		{"shell variable", []string{"sh", "-c", `echo "x=$x"`}, `sh -c 'echo "x=$x"'`},
		{"single quote inside", []string{"sh", "-c", "echo 'hi'"}, `sh -c 'echo '\''hi'\'''`},
		{"empty argument", []string{"printf", "", "x"}, "printf '' x"},
		{"paths and flags stay bare", []string{"ls", "-la", "/var/log/app.log"}, "ls -la /var/log/app.log"},
		{"env assignment", []string{"FOO=1", "env"}, "'FOO=1' env"},
	}
	for _, c := range cases {
		if got := shellJoin(c.argv); got != c.want {
			t.Errorf("%s: shellJoin(%q) = %q, want %q", c.name, c.argv, got, c.want)
		}
	}
}

// A round trip through the daemon's own join must reproduce the command the
// user typed: the daemon does strings.Join(req.Command, " "), so the CLI has to
// hand it exactly one element.
func TestShellJoinSurvivesDaemonJoin(t *testing.T) {
	typed := "echo A; echo B"
	joined := shellJoin([]string{"sh", "-c", typed})
	// What the remote shell will see, after the daemon joins the single element.
	remote := joined
	if remote != `sh -c 'echo A; echo B'` {
		t.Fatalf("remote command = %q", remote)
	}
}
