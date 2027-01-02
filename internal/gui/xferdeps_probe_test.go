package gui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// The probe line RemoteCwd types into the remote shell (issue #18): one line,
// nothing that a canonical tty would read as an editing key, the answer is the
// only thing it prints, and it takes itself out of bash's history again.
func TestCwdProbeLine(t *testing.T) {
	mark := "__HUFU_CWD_abc12345_"
	line := cwdProbeLine(mark)

	if n := strings.Count(line, "\n"); n != 0 {
		t.Fatalf("the probe must be a single line, got %d newlines: %q", n, line)
	}
	if i := strings.IndexAny(line, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\r\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1c\x1d\x1e\x1f"); i >= 0 {
		t.Fatalf("the probe carries control character %q: %q", line[i], line)
	}
	// The answer: printf '<mark>%s__\n' "$PWD" — the one thing on screen that
	// is read back.
	if !strings.HasPrefix(line, "printf '"+mark+"%s__\\n' \"$PWD\"") {
		t.Fatalf("the probe does not print the sentinel: %q", line)
	}
	// The history self-delete is guarded on `history 1` really showing the
	// probe, so a shell whose history is off never loses a command of the
	// user's (verified against bash 5.2 in a pty: HISTFILE has only the user's
	// lines, with HISTCONTROL unset, ignorespace and ignoreboth).
	for _, want := range []string{`[ -z "$BASH_VERSION" ] ||`, `case "$(history 1)" in *HUFU_CWD*)`, "history -d $HISTCMD 2>/dev/null"} {
		if !strings.Contains(line, want) {
			t.Fatalf("the probe does not remove itself from history (%q missing): %q", want, line)
		}
	}
	// Two probes never share a token.
	t1, t2 := cwdToken(), cwdToken()
	if t1 == t2 {
		t.Fatalf("two probes got the same token: %q", t1)
	}
}

// rowsOf is how many rows the erase sequence goes up: one cleartext per row.
func rowsOf(seq string) int { return strings.Count(seq, "\x1b[K") }

// The erase takes the probe's echo, its answer and the prompt that follows off
// the screen by the rows they took at the terminal's width (issue #18: the old
// fixed two-row clear erased a real screen row when the probe was short and
// left residue when it wrapped).
func TestCwdEraseCountsRowsAtEachWidth(t *testing.T) {
	mark := "__HUFU_CWD_abc12345_"
	line := cwdProbeLine(mark)
	prompt := "dev@devbox:~$ "
	for _, tc := range []struct {
		cols int
		cwd  string
	}{
		{200, "/srv/app"},
		{80, "/srv/app"},
		{40, "/srv/app"},
		{40, "/home/ops/my dir"},
		{40, "/srv/very/long/path/that/wraps/around/the/screen/for/sure"},
		{20, "/x"},
	} {
		seq := string(cwdErase(line, mark, tc.cwd, prompt, tc.cols))
		wantRows := ceilDiv(displayWidth(line), tc.cols) +
			ceilDiv(displayWidth(mark+tc.cwd+"__"), tc.cols) +
			ceilDiv(displayWidth(prompt), tc.cols)
		if !strings.HasPrefix(seq, "\r\x1b[K") {
			t.Fatalf("cols=%d: the erase must clear from column zero of the prompt row first: %q", tc.cols, seq)
		}
		if got := rowsOf(seq); got != wantRows {
			t.Fatalf("cols=%d cwd=%q: erased %d rows, want %d: %q", tc.cols, tc.cwd, got, wantRows, seq)
		}
		// Every row but the last is cleared after moving up to it.
		if got := strings.Count(seq, "\x1b[1A\x1b[K"); got != wantRows-1 {
			t.Fatalf("cols=%d: %d up-clears for %d rows: %q", tc.cols, got, wantRows, seq)
		}
	}
	// The prompt is always at least one row, known to us or not.
	if got := rowsOf(string(cwdErase(line, mark, "/a", "", 80))); got < 3 {
		t.Fatalf("an unknown prompt still took a row: %d rows", got)
	}
}

func ceilDiv(n, d int) int {
	if n <= 0 {
		return 0
	}
	return (n + d - 1) / d
}

// Wide characters take two columns: a path with CJK characters wraps earlier
// than its rune count says.
func TestDisplayWidth(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want int
	}{
		{"abc", 3},
		{"/srv/app", 8},
		{"中文", 4},
		{"/数据/app", 6 + 4}, // 1 + 4 + 1 + 3? see: / 1, 数据 4, / 1, app 3 = 9
	} {
		if tc.s == "/数据/app" {
			if got := displayWidth(tc.s); got != 9 {
				t.Fatalf("displayWidth(%q) = %d, want 9", tc.s, got)
			}
			continue
		}
		if got := displayWidth(tc.s); got != tc.want {
			t.Fatalf("displayWidth(%q) = %d, want %d", tc.s, got, tc.want)
		}
	}
}

// The probe's transcript, byte for byte what bash 5.2 wrote in a real PTY (WSL,
// 80 columns): the echo of the command line, CRLF, the bracketed-paste mode
// off and CR, the answer line, CRLF, the mode on and the next prompt.
func probeTranscript(line, mark, cwd, prompt string) string {
	return line + "\r\n\x1b[?2004l\r" + mark + cwd + "__\r\n\x1b[?2004h" + prompt
}

// TestRemoteCwdLeavesTheScreenAsItFoundIt replays the probe's screens through
// the real terminal engine (ghostty-vt) at 40, 80 and 200 columns: the answer
// is read, the prompt that follows is recognised, and after the erase the
// screen is exactly what it was before the probe (issue #18: no visible trace,
// no residue on a wrapped probe).
func TestRemoteCwdLeavesTheScreenAsItFoundIt(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	mark := "__HUFU_CWD_abc12345_"
	line := cwdProbeLine(mark)
	prompt := "dev@devbox:~$ "
	for _, cols := range []int{40, 80, 200} {
		for _, cwd := range []string{"/srv/app", "/home/ops/my dir", "/srv/very/long/path/that/wraps/around/the/screen/for/sure"} {
			term := newTestTerminal(t)
			term.Resize(cols, 24)
			term.Feed([]byte(probeTranscript(line, mark, cwd, prompt)))

			got, rest, ok := cwdAnswer(term.Text(), mark)
			if !ok || got != cwd {
				t.Fatalf("cols=%d: answer = %q %v, want %q (screen %q)", cols, got, ok, cwd, term.Text())
			}
			if !promptSeen(rest, prompt) {
				t.Fatalf("cols=%d: the prompt after the answer was not recognised: %q", cols, term.Text())
			}
			term.Feed(cwdErase(line, mark, got, prompt, cols))
			if left := term.Text(); left != "" {
				t.Fatalf("cols=%d cwd=%q: the probe left %q on the screen", cols, cwd, left)
			}
			term.Close()
		}
	}
}

// cwdCmdHandler is a client-side command whose only work is asking the shell
// for its working directory: xdn and mdview do that for a relative path.
type cwdCmdHandler struct {
	got  chan string
	errc chan error
	done chan struct{}
}

func (h *cwdCmdHandler) Name() string { return "xdn" }
func (h *cwdCmdHandler) Run(ctx context.Context, inv *termcmd.Invocation) int {
	d, _ := inv.Env.(*xferDeps)
	var (
		cwd string
		err error
	)
	if d == nil {
		err = context.Canceled
	} else {
		cwd, err = d.RemoteCwd()
	}
	h.got <- cwd
	h.errc <- err
	close(h.done)
	return 0
}

// TestRemoteCwdRunsOffTheWritePath: the probe is written with Send (never
// through the session's Typed), so neither the line tracker nor the completer's
// capture can see it: nothing lands in the completion history on disk
// (issue #18: the probe must not stay in any history), and the screen is erased
// after the answer.
func TestRemoteCwdRunsOffTheWritePath(t *testing.T) {
	h := &cwdCmdHandler{got: make(chan string, 1), errc: make(chan error, 1), done: make(chan struct{})}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{h}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &fakeShell{}
	scr := &fakeScreen{}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	tb.cmdHost.w = scr

	if _, err := opts.Conn.Write([]byte("xdn schema.json")); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ xdn schema.json")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter should be taken for the handler line")
	}
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	if _, err := opts.Conn.Read(buf); err != nil {
		t.Fatal(err)
	}
	scr.setText("user@host:~$ ")
	if _, err := opts.Conn.Read(buf); err != nil && err.Error() != "EOF" {
		t.Fatalf("second Read = %v", err)
	}

	// Wait for the probe to reach the shell, then show its transcript.
	waitTrue(t, "the probe to reach the shell", func() bool {
		return strings.Contains(sh.writtenString(), "printf '__HUFU_CWD_")
	})
	written := sh.writtenString()
	i := strings.Index(written, "__HUFU_CWD_")
	mark := written[i : i+strings.Index(written[i:], "_%s__")+1]
	line := cwdProbeLine(mark)
	if !strings.HasPrefix(written, "xdn schema.json\x15"+line+"\r") {
		t.Fatalf("the probe was not sent as one line after ^U: %q", written)
	}
	scr.setText("user@host:~$ " + probeTranscript(line, mark, "/srv/app", "user@host:~$ "))
	scr.mu.Lock()
	scr.fed.Reset() // only what comes after the transcript is the erase
	scr.mu.Unlock()
	<-h.done
	if err := <-h.errc; err != nil {
		t.Fatalf("RemoteCwd: %v", err)
	}
	if cwd := <-h.got; cwd != "/srv/app" {
		t.Fatalf("cwd = %q, want /srv/app", cwd)
	}
	if fed := scr.fedString(); !strings.HasPrefix(fed, "\r\x1b[K") || !strings.Contains(fed, "\x1b[1A\x1b[K") {
		t.Fatalf("the probe was not erased off the screen: %q", fed)
	}

	// The completion store never saw the probe: nothing was captured at all.
	entries, err := os.ReadDir(filepath.Join(a.complete.Dir(), "history"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a history file was written: %v", entries)
	}
}
