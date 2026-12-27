// Package mdview renders a remote Markdown file in the terminal: mdview is
// the second client-side command of the termcmd layer (xup/xdn are the
// first). It reads the file over the session's own SFTP channel, draws the
// frozen Markdown subset as ANSI text with its own width table and parser
// (no Markdown library, no new dependency), and prints it in one go — no
// paging, no stdin pipe, no JSON contract, because its output is for a human
// and goes through Invocation.Term.Feed like xup/xdn's lines.
package mdview

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// Exit codes, the same meaning as the transfer commands' (issue #2 §9).
const (
	exitOK      = 0
	exitPartial = 1 // several files, some failed
	exitUsage   = 2
	exitSFTP    = 3
	exitCancel  = 130 // the context was cancelled between files
)

const mdviewUsage = `用法：mdview [文件...]
  -h  打印这段用法`

// Mdview is the handler: mdview [文件...]
type Mdview struct{}

func (Mdview) Name() string { return "mdview" }

func (Mdview) Run(ctx context.Context, inv *termcmd.Invocation) int { return runMdview(ctx, inv) }

type options struct {
	Help     bool
	Operands []string
}

// parseOptions reads the command line the way the transfer commands do:
// options only in the leading position, exact match, no bundling, and
// everything after the first operand is a path even if it starts with a dash.
// The only option is -h.
func parseOptions(args []string) (options, error) {
	var o options
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			break
		}
		switch a {
		case "-h":
			o.Help = true
		default:
			return o, fmt.Errorf("未知选项 %s", a)
		}
	}
	o.Operands = append(o.Operands, args[i:]...)
	return o, nil
}

type mdJob struct {
	ctx  context.Context
	term termcmd.Terminal
	deps xfer.Deps
	rem  xfer.Remote
	say  func(string, ...any)

	cols int

	wantHome bool
	home     string
	wantCwd  bool
	cwd      string
}

func runMdview(ctx context.Context, inv *termcmd.Invocation) int {
	say := func(format string, a ...any) {
		if inv.Term != nil {
			inv.Term.Feed([]byte(fmt.Sprintf(format, a...) + "\r\n"))
		}
	}

	opts, err := parseOptions(inv.Args)
	if err != nil {
		say("mdview: %v", err)
		say("%s", mdviewUsage)
		return exitUsage
	}
	if opts.Help {
		say("%s", mdviewUsage)
		return exitOK
	}
	if len(opts.Operands) == 0 {
		say("%s", mdviewUsage)
		return exitUsage
	}
	// The engine records $... and {a,b} but does not refuse them: nothing on
	// this side expands them, so a path containing one is a mistake.
	if inv.Dollar || inv.Brace {
		say("mdview: 不支持变量/花括号展开，请用绝对路径或 ~ 开头的路径")
		return exitUsage
	}
	deps, _ := inv.Env.(xfer.Deps)
	if deps == nil {
		say("mdview: 这个窗口没有提供远端文件能力")
		return exitSFTP
	}
	rem, err := deps.Remote()
	if err != nil {
		say("mdview: SFTP 不可用：%v", err)
		return exitSFTP
	}
	defer func() { _ = rem.Close() }()

	cols := 80
	if inv.Term != nil {
		cols = inv.Term.Cols()
	}
	j := &mdJob{ctx: ctx, term: inv.Term, deps: deps, rem: rem, say: say, cols: cols}
	return j.run(opts.Operands)
}

// maxDocBytes caps what mdview will read from the remote: a .md that is
// bigger than this is a mistake or a binary, not a document to draw.
const maxDocBytes = 8 << 20

// run renders each operand in turn, separated by a blank line, and returns
// ok when every file was drawn, partial when some were not, and the SFTP
// code when none was. A cancelled context stops before the next file.
func (j *mdJob) run(operands []string) int {
	failed := 0
	for i, op := range operands {
		if j.ctx != nil && j.ctx.Err() != nil {
			return exitCancel
		}
		if i > 0 {
			j.feed("")
		}
		if !j.renderOne(op) {
			failed++
		}
	}
	switch {
	case failed == 0:
		return exitOK
	case failed == len(operands):
		return exitSFTP
	default:
		return exitPartial
	}
}

// renderOne resolves, reads and draws one file. A directory, a read error or
// an unreadable path is one error line and a false return.
func (j *mdJob) renderOne(op string) bool {
	p, err := j.resolve(op)
	if err != nil {
		j.say("mdview: %s: %v", op, err)
		return false
	}
	if st, err := j.rem.Stat(p); err == nil && st.IsDir {
		j.say("mdview: %s: 是个目录", op)
		return false
	}
	rc, err := j.rem.Open(p)
	if err != nil {
		j.say("mdview: %s: %v", op, err)
		return false
	}
	b, err := io.ReadAll(io.LimitReader(rc, maxDocBytes+1))
	_ = rc.Close()
	if err != nil {
		j.say("mdview: %s: %v", op, err)
		return false
	}
	if len(b) > maxDocBytes {
		j.say("mdview: %s: 文件过大（超过 %d MB），不渲染", op, maxDocBytes>>20)
		return false
	}
	for _, line := range Render(string(b), j.cols) {
		j.feed(line)
	}
	return true
}

func (j *mdJob) feed(line string) {
	if j.term != nil {
		j.term.Feed([]byte(line + "\r\n"))
	}
}

// resolve makes a remote path absolute the way xdn does: ~ and ~/ are the
// SFTP home, a relative path is against the remote shell's cwd. ~user is not
// expanded (xdn does not either), so it is looked up as a relative name.
// Remote paths are POSIX paths: path, never filepath.
func (j *mdJob) resolve(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := j.remoteHome()
		if err != nil {
			return "", err
		}
		if p == "~" {
			p = home
		} else {
			p = joinPosix(home, p[2:])
		}
	}
	// An absolute path in the shell's own notation — /... on a POSIX shell
	// and the remote, C:\... on a local Windows shell — names the file as it
	// stands; nothing on this side expands or rewrites it.
	if xfer.IsAbsShellPath(p) {
		return path.Clean(p), nil
	}
	cwd, err := j.remoteCwd()
	if err != nil {
		return "", fmt.Errorf("无法确定远程当前目录，请用绝对路径：%v", err)
	}
	return path.Clean(joinPosix(cwd, p)), nil
}

func (j *mdJob) remoteHome() (string, error) {
	if !j.wantHome {
		j.wantHome = true
		h, err := j.rem.Home()
		if err != nil {
			return "", err
		}
		j.home = h
	}
	if j.home == "" {
		return "", fmt.Errorf("无法确定远端家目录")
	}
	return j.home, nil
}

func (j *mdJob) remoteCwd() (string, error) {
	if !j.wantCwd {
		j.wantCwd = true
		c, err := j.deps.RemoteCwd()
		if err != nil {
			return "", err
		}
		j.cwd = c
	}
	if j.cwd == "" {
		return "", fmt.Errorf("远端当前目录为空")
	}
	return j.cwd, nil
}

// joinPosix joins a directory and a name the way the remote side writes paths.
func joinPosix(dir, name string) string {
	switch {
	case dir == "" || dir == ".":
		return name
	case strings.HasSuffix(dir, "/"):
		return dir + name
	default:
		return dir + "/" + name
	}
}
