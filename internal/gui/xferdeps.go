package gui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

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
}

var _ xfer.Deps = (*xferDeps)(nil)

// Remote opens SFTP on the shell's own connection (issue #2 §8.1).
func (d *xferDeps) Remote() (xfer.Remote, error) {
	if d.tb == nil || d.tb.shell == nil {
		return nil, errors.New(tr("会话尚未就绪"))
	}
	sc, err := d.tb.shell.SFTP()
	if err != nil {
		return nil, err
	}
	return xfer.NewSFTPRemote(sc), nil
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
// pwd -P on the existing shell, wrapped in a sentinel so the answer can be
// read off the screen, and nothing else is ever sent to that shell.
func (d *xferDeps) RemoteCwd() (string, error) {
	host := d.tb.cmdHost
	if host == nil {
		return "", errors.New(tr("会话尚未就绪"))
	}
	token := fmt.Sprintf("%d", time.Now().UnixNano())
	mark := "__HUFU_CWD_" + token + "_"
	host.Send([]byte("printf '" + mark + "%s__\\n' \"$PWD\"\r"))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cwd, ok := cwdFromScreen(host.Text(), mark); ok {
			// Take the probe's echo and output off the screen: the progress line
			// is redrawn by the transfer that asked for this.
			host.Feed([]byte("\x1b[K\x1b[1A\x1b[K\x1b[1A\x1b[K\r"))
			return cwd, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return "", errors.New(tr("取远程当前目录超时"))
}

// cwdFromScreen reads the sentinel's answer off the screen text. The echoed
// command line carries the same marker, so every occurrence is tried and the
// first real value wins: the echo's literal "%s" (or an empty value) is not an
// answer.
//
// The answer is a whole line: <mark><path>__ — the path itself may contain
// "__", so the terminator only counts at the end of the line, and a line that
// is not on screen in full yet is not an answer either.
func cwdFromScreen(text, mark string) (string, bool) {
	rest := text
	for {
		i := strings.Index(rest, mark)
		if i < 0 {
			return "", false
		}
		rest = rest[i+len(mark):]
		nl := strings.IndexAny(rest, "\r\n")
		if nl < 0 {
			return "", false // the answer line has not finished arriving
		}
		line := rest[:nl]
		rest = rest[nl:]
		if !strings.HasSuffix(line, "__") {
			continue
		}
		val := strings.TrimSuffix(line, "__")
		if val != "" && val != "%s" {
			return val, true
		}
	}
}
