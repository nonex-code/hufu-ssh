package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// xferDeps is the window's side of the transfer commands (xup/xdn): the tab's
// own shell (SFTP on its connection, one pwd on it), the terminal for the
// y/N and conflict prompts, and the system dialogs. The rules live in
// internal/xfer; nothing about them is decided here.
type xferDeps struct {
	a  *App
	tb *terminalTab
	// local is the per-command state of a local shell tab's file view: the
	// shell's home and working directory, read once per command (the shell
	// may have cd'd since the last one). Nil on a remote tab. See
	// xferdeps_local.go.
	local *localShellState
}

var _ xfer.Deps = (*xferDeps)(nil)

// Remote opens SFTP on the shell's own connection (issue #2 §8.1). For a
// local shell tab there is no connection: the files the shell sees are this
// machine's own, read with os.Open (see xferdeps_local.go).
func (d *xferDeps) Remote() (xfer.Remote, error) {
	if d.tb != nil && d.tb.isLocal() {
		return d.localRemote(), nil
	}
	if d.tb == nil || d.tb.shell == nil {
		return nil, errors.New(tr("会话尚未就绪"))
	}
	// TODO(batch 5): xup/xdn on a remote tab needs a byte-stream op; the
	// mux has none (the fs_* family works on paths through a session).
	return nil, errPendingBatch5("终端内文件传输")
}

func (d *xferDeps) session() (*termcmd.Session, error) {
	if d.tb == nil || d.tb.cmds == nil {
		return nil, errors.New(tr("会话尚未就绪"))
	}
	return d.tb.cmds, nil
}

// conflictChoiceForKey maps the answer of the §5 prompt to a Choice.
func conflictChoiceForKey(b byte) (xfer.Choice, bool) {
	switch b {
	case 'o':
		return xfer.ChoiceOverwrite, true
	case 's':
		return xfer.ChoiceSkip, true
	case 'r':
		return xfer.ChoiceRename, true
	case 'O':
		return xfer.ChoiceOverwriteAll, true
	case 'S':
		return xfer.ChoiceSkipAll, true
	case 'R':
		return xfer.ChoiceRenameAll, true
	case 'c':
		return xfer.ChoiceCancel, true
	}
	return 0, false
}

// AskConflict is the §5 prompt, asked on the terminal: one key, no Enter.
func (d *xferDeps) AskConflict(target string) (xfer.Choice, error) {
	sess, err := d.session()
	if err != nil {
		return 0, err
	}
	prompt := fmt.Sprintf("%s %s：o 覆盖 / s 跳过 / r 重命名 / O 全部覆盖 / S 全部跳过 / R 全部重命名 / c 取消 ",
		filepath.Base(target), tr("已存在"))
	for {
		b, err := sess.Ask(context.Background(), prompt)
		if err != nil {
			return 0, xfer.ErrCanceled
		}
		if ch, ok := conflictChoiceForKey(b); ok {
			return ch, nil
		}
	}
}

// Confirm is the one y/N question (a whole root or home transfer).
func (d *xferDeps) Confirm(text string) (bool, error) {
	sess, err := d.session()
	if err != nil {
		return false, err
	}
	for {
		b, err := sess.Ask(context.Background(), text+" [y/N] ")
		if err != nil {
			return false, nil // an abandoned question is a no
		}
		switch b {
		case 'y', 'Y':
			return true, nil
		case 'n', 'N':
			return false, nil
		}
	}
}

func (d *xferDeps) PickSave(defaultName string) (string, error) {
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      d.a.window(),
		Title:       tr("保存到"),
		DefaultPath: defaultName,
	})
	if err != nil || path == "" {
		return "", xfer.ErrCanceled
	}
	return path, nil
}

func (d *xferDeps) PickDir() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:    d.a.window(),
		Title:     tr("选择目录"),
		Directory: true,
	})
	if err != nil || len(paths) == 0 {
		return "", xfer.ErrCanceled
	}
	return paths[0], nil
}

// PickRemote is the bare `xdn`: the listing of the remote directory, in the
// app's own window, one row to pick.
func (d *xferDeps) PickRemote(cwd string, entries []xfer.FileInfo) ([]string, error) {
	return d.a.pickRemote(cwd, entries)
}

// PickLocalFiles is the bare `xup`: the system's multi-select open dialog.
func (d *xferDeps) PickLocalFiles() ([]string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   d.a.window(),
		Title:    tr("选择要上传的文件"),
		Multiple: true,
	})
	if err != nil || len(paths) == 0 {
		return nil, xfer.ErrCanceled
	}
	return paths, nil
}

// RemoteCwd is the remote shell's working directory (issue #2 §8.3): one
// printf on the existing shell, wrapped in a sentinel so the answer can be
// read off the screen, and nothing else is ever sent to that shell.
//
// The probe is a command line typed at the prompt like any other, so it is
// built to leave nothing behind (issue #18):
//   - it prints only the sentinel answer, which is read off the screen and
//     then erased together with the command's echo and the prompt that follows
//     it, by the rows they took at the terminal's width;
//   - it removes its own entry from the shell's history, guarded by a check
//     that `history 1` really shows the probe, so a shell whose history is off
//     never loses a command of the user's.
func (d *xferDeps) RemoteCwd() (string, error) {
	if d.tb != nil && d.tb.isLocal() {
		return d.localCwd()
	}
	mark := "__HUFU_CWD_" + cwdToken() + "_"
	line := cwdProbeLine(mark)
	prompt := ""
	if d.tb != nil && d.tb.cmds != nil {
		prompt = d.tb.cmds.Prompt()
	}
	return d.runProbe(shellProbe{
		line:   line,
		mark:   mark,
		parse:  cwdAnswer,
		erase:  func(cwd string) []byte { return cwdErase(line, mark, cwd, prompt, d.cols()) },
		errMsg: "取远程当前目录超时",
	})
}

// shellProbe is one question typed into the tab's shell: parse reads the
// answer off the screen, erase takes the probe's echo, its answer and the
// prompt after it off the screen again by the rows they took.
type shellProbe struct {
	line   string
	mark   string
	parse  func(text, mark string) (answer, rest string, ok bool)
	erase  func(answer string) []byte
	errMsg string
}

// cols is the screen width the probe's rows are counted at.
func (d *xferDeps) cols() int {
	if d.tb != nil && d.tb.cmdHost != nil {
		if cols := d.tb.cmdHost.Cols(); cols > 0 {
			return cols
		}
	}
	return 80
}

// runProbe sends the probe line off the write path (Send, so the line tracker
// never sees it), waits for its answer to reach the screen and erases it.
func (d *xferDeps) runProbe(p shellProbe) (string, error) {
	if d.tb == nil || d.tb.cmdHost == nil {
		return "", errors.New(tr("会话尚未就绪"))
	}
	host := d.tb.cmdHost
	prompt := ""
	if d.tb.cmds != nil {
		prompt = d.tb.cmds.Prompt()
	}
	host.Send([]byte(p.line + "\r"))
	deadline := time.Now().Add(5 * time.Second)
	seen, lastText := time.Time{}, ""
	for time.Now().Before(deadline) {
		text := host.Text()
		if answer, rest, ok := p.parse(text, p.mark); ok {
			// The shell prints its next prompt right after the answer; the
			// rows to erase include it, so wait for it to reach the screen
			// (or, if the prompt is not the one the handler's line was typed
			// at, for a moment of silence on the screen).
			if promptSeen(rest, prompt) {
				host.Feed(p.erase(answer))
				return answer, nil
			}
			if lastText != text || seen.IsZero() {
				lastText, seen = text, time.Now()
			} else if time.Since(seen) > 200*time.Millisecond {
				host.Feed(p.erase(answer))
				return answer, nil
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return "", errors.New(tr(p.errMsg))
}

// cwdProbeLine is the one line RemoteCwd types into the shell. The answer is
// the only thing it prints (`<mark><path>__`); the rest of the line takes the
// probe out of bash's history again (issue #18), and does nothing at all in a
// shell that has no `history 1` or did not record the line.
func cwdProbeLine(mark string) string {
	return "printf '" + mark + "%s__\\n' \"$PWD\"; [ -z \"$BASH_VERSION\" ] || case \"$(history 1)\" in *HUFU_CWD*) history -d $HISTCMD 2>/dev/null;; esac"
}

// cwdToken is the per-probe nonce in the sentinel: a different token every
// time, so an answer from an earlier probe can never be read as this one's.
func cwdToken() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// cwdErase is what takes the probe off the screen again: the rows its echo
// took, the rows its answer took, and the rows of the prompt the shell printed
// after it, each cleared from the bottom up, so the cursor ends at column zero
// of the row the handler left it on.
//
// The rows are counted from the terminal's own width (host.Cols): the widget
// is what wraps the text. That only matches the rows the *remote* shell
// wrapped at while it echoed the command when the widget's width is the PTY's
// width — true at open (OpenShell asks for the widget's size) and kept true
// since issue #19 by shellConn.Resize, which hands the widget's size to the
// remote PTY on every layout. Without that forwarding a dragged window left
// the two widths apart and the erase could take one row too few or too many.
// The echo starts on a fresh row because the session wiped the prompt line with
// `\r\x1b[K` when the handler started and every line a handler prints ends
// with \r\n.
func cwdErase(line, mark, cwd, prompt string, cols int) []byte {
	if cols <= 0 {
		cols = 80
	}
	rows := rowsFor(displayWidth(line), cols) + rowsFor(displayWidth(mark+cwd+"__"), cols)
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

// rowsFor is how many rows width columns take at the terminal's width.
func rowsFor(width, cols int) int {
	if width <= 0 {
		return 0
	}
	if cols <= 0 {
		cols = 80
	}
	return (width + cols - 1) / cols
}

// displayWidth is the number of terminal columns s takes: wide (CJK) runes are
// two, combining marks and zero-width runes none, the rest one. A prompt or a
// path with wide characters wraps earlier than its length in runes says.
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f:
		case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
		case r >= 0x200b && r <= 0x200f, r == 0xfeff, r == 0x2060:
		case isWideRune(r):
			w += 2
		default:
			w++
		}
	}
	return w
}

// isWideRune reports the East Asian Wide and Fullwidth blocks.
func isWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return true
	}
	return false
}

// promptSeen reports whether the text after the answer line ends with the
// prompt the handler's line was typed at. The screen text trims trailing
// spaces of each line, so the comparison trims them too.
func promptSeen(rest, prompt string) bool {
	want := strings.TrimRight(prompt, " \t")
	if want == "" {
		return true
	}
	got := strings.TrimRight(strings.TrimLeft(rest, "\r\n"), " \t")
	return got == want
}

// cwdAnswer reads the sentinel's answer off the screen text and returns it
// with the text that follows its line. The echoed command line carries the
// same marker, so every occurrence is tried and the first real value wins: the
// echo's literal "%s" (or an empty value) is not an answer.
//
// The answer is a whole line: <mark><path>__ — the path itself may contain
// "__", so the terminator only counts at the end of the line, and a line that
// is not on screen in full yet is not an answer either.
func cwdAnswer(text, mark string) (string, string, bool) {
	for {
		i := strings.Index(text, mark)
		if i < 0 {
			return "", "", false
		}
		text = text[i+len(mark):]
		nl := strings.IndexAny(text, "\r\n")
		if nl < 0 {
			return "", "", false // the answer line has not finished arriving
		}
		line := text[:nl]
		rest := text[nl:]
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

// cwdFromScreen reads the sentinel's answer off the screen text.
func cwdFromScreen(text, mark string) (string, bool) {
	cwd, _, ok := cwdAnswer(text, mark)
	return cwd, ok
}
