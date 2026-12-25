package gui

import "testing"

// The echoed command line carries the sentinel too: the reader must skip it and
// take the real answer, or a relative-path transfer would end up with "%s" as
// the remote working directory.
func TestCwdFromScreenSkipsTheEcho(t *testing.T) {
	mark := "__HUFU_CWD_123_"

	// Only the echo so far: no answer yet.
	echoOnly := "user@host:~$ printf '" + mark + "%s__\\n' \"$PWD\"\n"
	if got, ok := cwdFromScreen(echoOnly, mark); ok {
		t.Fatalf("the echo was read as an answer: %q", got)
	}

	// Echo and the shell's output.
	both := echoOnly + mark + "/srv/app__\nuser@host:~$ "
	if got, ok := cwdFromScreen(both, mark); !ok || got != "/srv/app" {
		t.Fatalf("answer = %q %v, want /srv/app", got, ok)
	}

	// A path with a space survives the trim.
	spaced := echoOnly + mark + "/home/ops/my dir__\n"
	if got, ok := cwdFromScreen(spaced, mark); !ok || got != "/home/ops/my dir" {
		t.Fatalf("spaced answer = %q %v", got, ok)
	}

	// Every probe carries its own token, so an answer from an earlier one
	// cannot be mistaken for this one.
	other := mark + "/old__\n"
	if got, ok := cwdFromScreen(other+both, "__HUFU_CWD_999_"); ok {
		t.Fatalf("a different token must not answer: %q", got)
	}

	if _, ok := cwdFromScreen("nothing here", mark); ok {
		t.Fatal("plain text must not answer")
	}
}
