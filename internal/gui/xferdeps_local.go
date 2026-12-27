package gui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// The local shell tab's side of the client-side commands. A local tab runs a
// shell on this machine, so "the remote side" a handler talks to is that
// shell's own view of this machine's filesystem: mdview reads a file with
// os.Open, and xup/xdn copy between the window's files (the dialogs' paths)
// and the directory the shell is in. Nothing about the rules changes — xfer
// keeps them; only the Remote and the questions asked of the shell do.
//
// A local tab needs no remote at all for this, so it shares xferDeps with the
// remote tabs (the type every handler's Invocation.Env carries, which is also
// what the ai command's assertion reads): the local behaviour lives here.

// localShellState is one command's read of the local shell: its working
// directory and its home directory, asked in one probe and kept only for the
// command that asked (the shell may have cd'd before the next one).
type localShellState struct {
	deps    *xferDeps
	done    bool
	pwd     string
	homeDir string
	err     error
}

// localRemote opens this machine's filesystem as the Remote of a local tab.
// A fresh state is started here so the command's questions about the shell
// (home, working directory) are asked once and answered once.
func (d *xferDeps) localRemote() xfer.Remote {
	st := &localShellState{deps: d}
	d.local = st
	return xfer.NewLocalRemote(xfer.LocalOptions{Home: st.home, Map: st.mapPath})
}

// mapPath turns a path the shell printed (a POSIX path in WSL, /c/... in Git
// Bash, a plain path elsewhere) into a path of this machine's filesystem, as
// the shell itself (localshell.Shell.LocalPath) says it names one.
func (s *localShellState) mapPath(p string) (string, error) {
	if s.deps.tb == nil || s.deps.tb.localShell == nil {
		return "", errors.New(tr("本地终端未就绪"))
	}
	return s.deps.tb.localShell.LocalPath(p)
}

func (s *localShellState) home() (string, error) {
	s.probe()
	if s.err != nil {
		return "", s.err
	}
	if s.homeDir == "" {
		return "", errors.New(tr("无法确定本机主目录"))
	}
	return s.homeDir, nil
}

// localCwd is RemoteCwd for a local shell: the same one-line probe on the
// tab's own shell, which is this machine's.
func (d *xferDeps) localCwd() (string, error) {
	st := d.local
	if st == nil {
		st = &localShellState{deps: d}
		d.local = st
	}
	st.probe()
	if st.err != nil {
		return "", st.err
	}
	if st.pwd == "" {
		return "", errors.New(tr("本地终端当前目录为空"))
	}
	return st.pwd, nil
}

// probe asks the local shell for its working directory and its home
// directory in one line: printf prints the two answers on two lines, each
// with its own sentinel, and takes itself out of bash's history again as
// cwdProbeLine does. A shell that is not POSIX (cmd, PowerShell) is refused
// here rather than sent a line it would only print an error for.
func (s *localShellState) probe() {
	if s.done {
		return
	}
	s.done = true
	tb := s.deps.tb
	if tb == nil || tb.localShell == nil {
		s.err = errors.New(tr("本地终端未就绪"))
		return
	}
	if !tb.localShell.POSIX() {
		s.err = fmt.Errorf(tr("本地 %s 终端无法读取当前目录，请用绝对路径"), tr(tb.localShell.Label))
		return
	}
	mark := "__HUFU_LOCAL_" + cwdToken() + "_"
	line := localProbeLine(mark)
	prompt := ""
	if tb.cmds != nil {
		prompt = tb.cmds.Prompt()
	}
	answer, err := s.deps.runProbe(shellProbe{
		line:  line,
		mark:  mark,
		parse: localProbeAnswer,
		erase: func(answer string) []byte {
			pwd, home, _ := strings.Cut(answer, "\x00")
			return localErase(line, mark, pwd, home, prompt, s.deps.cols())
		},
		errMsg: "取本地当前目录超时",
	})
	if err != nil {
		s.err = err
		return
	}
	s.pwd, s.homeDir, _ = strings.Cut(answer, "\x00")
}

// localProbeLine is the one line the probe types into a local shell. The
// answers are the only thing it prints — "<mark>P<pwd>__" and
// "<mark>H<home>__" — and the rest of the line takes it out of bash's
// history again (as cwdProbeLine does), doing nothing in a shell without
// `history 1` or that did not record the line.
func localProbeLine(mark string) string {
	format := mark + "P%s__\\n" + mark + "H%s__\\n"
	return "printf '" + format + "' \"$PWD\" \"$HOME\"; [ -z \"$BASH_VERSION\" ] || case \"$(history 1)\" in *HUFU_LOCAL*) history -d $HISTCMD 2>/dev/null;; esac"
}

// localProbeAnswer reads the probe's two answers off the screen text and
// returns them joined by NUL, the text that follows the last answer line (for
// the prompt check) and whether both were found. The echoed command line
// carries both sentinels too, with "%s" where the values belong: an answer
// whose value is "%s" or empty is the echo, not an answer, and a line that has
// not finished arriving is not an answer either.
func localProbeAnswer(text, mark string) (string, string, bool) {
	pwd, rest, okP := sentinelAnswer(text, mark+"P")
	if !okP {
		return "", "", false
	}
	home, rest2, okH := sentinelAnswer(rest, mark+"H")
	if !okH {
		return "", "", false
	}
	return pwd + "\x00" + home, rest2, true
}

// sentinelAnswer finds the first whole line that starts with the sentinel
// prefix, ends with "__" and carries a real value, and returns it with the
// text after that line.
func sentinelAnswer(text, sentinel string) (string, string, bool) {
	for {
		i := strings.Index(text, sentinel)
		if i < 0 {
			return "", "", false
		}
		text = text[i+len(sentinel):]
		nl := strings.IndexAny(text, "\r\n")
		if nl < 0 {
			return "", "", false // the answer line has not finished arriving
		}
		line, rest := text[:nl], text[nl:]
		text = rest
		if !strings.HasSuffix(line, "__") {
			continue
		}
		val := strings.TrimSuffix(line, "__")
		if val != "" && val != "%s" {
			return val, rest, true
		}
	}
}

// localErase takes the local probe off the screen again: the rows its echo
// took, the rows of its two answers and the rows of the prompt the shell
// printed after them, each cleared from the bottom up, so the cursor ends at
// column zero of the row the handler left it on. The rows are counted from
// the terminal's own width, the widget being what wraps the text.
func localErase(line, mark, pwd, home, prompt string, cols int) []byte {
	if cols <= 0 {
		cols = 80
	}
	rows := rowsFor(displayWidth(line), cols) +
		rowsFor(displayWidth(mark+"P"+pwd+"__"), cols) +
		rowsFor(displayWidth(mark+"H"+home+"__"), cols)
	promptRows := rowsFor(displayWidth(prompt), cols)
	if promptRows < 1 {
		// The shell always prints a prompt after the command, known or not.
		promptRows = 1
	}
	rows += promptRows
	var b strings.Builder
	b.WriteString("\r\x1b[K")
	for i := 1; i < rows; i++ {
		b.WriteString("\x1b[1A\x1b[K")
	}
	return []byte(b.String())
}
