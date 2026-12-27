package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/localshell"
)

// The local probe's two answers are read off the screen like the remote
// one's: the echoed command line carries the sentinels too (with "%s" where
// the values belong) and must never be taken for an answer, a line that has
// not finished arriving is not an answer, and a path may contain "__".
func TestLocalProbeAnswerSkipsTheEcho(t *testing.T) {
	mark := "__HUFU_LOCAL_1234abcd_"
	line := localProbeLine(mark)

	echoOnly := "dev@devbox:~$ " + line + "\r\n"
	if got, _, ok := localProbeAnswer(echoOnly, mark); ok {
		t.Fatalf("the echo was read as an answer: %q", got)
	}

	both := echoOnly + mark + "P/home/dev/workspace__\r\n" + mark + "H/home/dev__\r\ndev@devbox:~/workspace$ "
	got, rest, ok := localProbeAnswer(both, mark)
	if !ok {
		t.Fatalf("no answer in %q", both)
	}
	pwd, home, _ := strings.Cut(got, "\x00")
	if pwd != "/home/dev/workspace" || home != "/home/dev" {
		t.Fatalf("answer = %q %q", pwd, home)
	}
	if !strings.HasPrefix(rest, "\r\ndev@devbox") {
		t.Fatalf("the text after the answer = %q", rest)
	}

	// Only one of the two answers so far: not an answer yet.
	half := echoOnly + mark + "P/home/dev__\r\n"
	if got, _, ok := localProbeAnswer(half, mark); ok {
		t.Fatalf("a half answer was read: %q", got)
	}
	// A path with spaces and double underscores survives whole.
	odd := echoOnly + mark + "P/home/my dir/my__dir__\r\n" + mark + "H/home/my dir__\r\nprompt"
	got, _, ok = localProbeAnswer(odd, mark)
	if !ok {
		t.Fatalf("no answer in %q", odd)
	}
	pwd, home, _ = strings.Cut(got, "\x00")
	if pwd != "/home/my dir/my__dir" || home != "/home/my dir" {
		t.Fatalf("odd answer = %q %q", pwd, home)
	}
	// An echo that wrapped at the screen's edge leaves pieces that read as
	// whole answer lines: the "%s" the shell echoed is a placeholder, not a
	// value, so the real answers below it are the ones read.
	wrapped := "dev@devbox:~$ printf '" + mark + "P%s__\r\n" +
		mark + "H%s__\r\n" +
		`\n' "$PWD" "$HOME"; [ -z "$BASH_VERSION" ]` + "\r\n" +
		mark + "P/home/dev/workspace__\r\n" +
		mark + "H/home/dev__\r\n" +
		"dev@devbox:~/workspace$ "
	got, _, ok = localProbeAnswer(wrapped, mark)
	if !ok {
		t.Fatalf("no answer in the wrapped echo %q", wrapped)
	}
	pwd, home, _ = strings.Cut(got, "\x00")
	if pwd != "/home/dev/workspace" || home != "/home/dev" {
		t.Fatalf("wrapped-echo answer = %q %q, want the real values", pwd, home)
	}
	// A probe from another run cannot answer this one.
	if _, _, ok := localProbeAnswer(both, "__HUFU_LOCAL_9999ffff_"); ok {
		t.Fatal("a different token answered")
	}
}

// The local probe takes itself off the screen by the rows it took at the
// terminal's width: its echo, its two answers, and the prompt after them.
func TestLocalEraseCountsRowsAtEachWidth(t *testing.T) {
	mark := "__HUFU_LOCAL_1234abcd_"
	line := localProbeLine(mark)
	prompt := "dev@devbox:~$ "
	for _, cols := range []int{200, 80, 40, 20} {
		seq := string(localErase(line, mark, "/home/dev/workspace", "/home/dev", prompt, cols))
		// The two answers' rows are counted as the line each shows.
		want := ceilDiv(displayWidth(line), cols) +
			ceilDiv(displayWidth(mark+"P/home/dev/workspace__"), cols) +
			ceilDiv(displayWidth(mark+"H/home/dev__"), cols) +
			ceilDiv(displayWidth(prompt), cols)
		if got := rowsOf(seq); got != want {
			t.Fatalf("cols=%d: erased %d rows, want %d", cols, got, want)
		}
		if !strings.HasPrefix(seq, "\r\x1b[K") {
			t.Fatalf("cols=%d: the erase must clear from column zero of the prompt row first: %q", cols, seq)
		}
	}
}

// A local shell that is not POSIX is told apart before a probe line is typed
// into it: the command still says in the terminal why a relative path cannot
// be resolved, instead of sending the shell a line it would only answer with a
// syntax error. cmd and PowerShell are the Windows pair; fish, nu, elvish,
// xonsh and tcsh are offered by the Unix detector and are no more POSIX.
func TestLocalTabNonPOSIXShellRefusesWithoutProbing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# T\n\nhello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "AGENTS.md")
	for _, sh := range []localshell.Shell{
		{Key: "cmd", Label: "cmd", Command: []string{"cmd.exe"}},
		{Key: "powershell", Label: "PowerShell", Command: []string{"powershell.exe"}},
		{Key: "fish", Label: "Fish", Command: []string{"/usr/bin/fish"}},
		{Key: "tcsh", Label: "tcsh", Command: []string{"/bin/tcsh"}},
		{Key: "nu", Label: "Nushell", Command: []string{"/usr/bin/nu"}},
		{Key: "elvish", Label: "Elvish", Command: []string{"/usr/bin/elvish"}},
		{Key: "xonsh", Label: "Xonsh", Command: []string{"/usr/bin/xonsh"}},
	} {
		t.Run(sh.Key, func(t *testing.T) {
			a := readyApp(demoHosts...)
			tb := &terminalTab{id: 1, host: sh.Label, label: sh.Label, forwardPane: newForwardPane()}
			shellDef := sh
			tb.localShell = &shellDef
			shell := &fakeShell{}
			scr := &fakeScreen{}
			opts := a.localPaneOptions(tb, shell)
			tb.cmdHost.w = scr

			prompt := "C:\\Users\\me> "
			startHandlerLine(t, shell, scr, opts, prompt, "mdview AGENTS.md")
			waitTrue(t, "the refusal in the terminal", func() bool {
				return strings.Contains(scr.fedString(), "无法读取当前目录") &&
					strings.Contains(scr.fedString(), "请用绝对路径")
			})
			if got := shell.writtenString(); got != "mdview AGENTS.md\x15" {
				t.Fatalf("a probe was typed into a shell that cannot answer it: %q", got)
			}

			// An absolute path needs no probe and is read as it stands.
			if !filepath.IsAbs(doc) {
				return // a platform whose temp dir is not absolute cannot test this
			}
			src := filepath.ToSlash(doc)
			if _, err := opts.Conn.Write([]byte("mdview '" + src + "'")); err != nil {
				t.Fatal(err)
			}
			scr.setText(prompt + "mdview '" + src + "'")
			if !opts.OnKey(0, ui.KeyEnter) {
				t.Fatal("the absolute-path line was not intercepted")
			}
			shell.pushChunk(prompt)
			buf := make([]byte, 64)
			if _, err := opts.Conn.Read(buf); err != nil {
				t.Fatal(err)
			}
			scr.setText(prompt)
			if _, err := opts.Conn.Read(buf); err != nil && err.Error() != "EOF" {
				t.Fatalf("second Read = %v", err)
			}
			waitTrue(t, "mdview's rendering of the absolute path", func() bool {
				return strings.Contains(scr.fedString(), "hello world")
			})
		})
	}
}
