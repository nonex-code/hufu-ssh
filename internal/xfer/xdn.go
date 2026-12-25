package xfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// Exit codes, issue #2 §9.
const (
	exitOK      = 0
	exitPartial = 1
	exitUsage   = 2
	exitSFTP    = 3
	exitCancel  = 130
)

// maxDepth is the recursion limit a directory transfer stops at.
const maxDepth = 64

// ErrCanceled is a dialog dismissed, or a conflict answered with c: nothing
// is transferred and the exit code is 130.
var ErrCanceled = errors.New("已取消")

// Xdn is the download command: xdn [-f|-n|-b] [远程路径...] [本地目录]
type Xdn struct{}

func (Xdn) Name() string { return "xdn" }

func (Xdn) Run(ctx context.Context, inv *termcmd.Invocation) int { return runXdn(ctx, inv) }

type conflictAction int

const (
	actOverwrite conflictAction = iota
	actSkip
	actRename
)

type xdnJob struct {
	ctx  context.Context
	term termcmd.Terminal
	deps Deps
	rem  Remote

	plan conflictPlan

	prog *progress
	rep  report

	wantCwd  bool
	cwd      string
	wantHome bool
	home     string
}

type report struct {
	items   int
	bytes   int64
	skipped int
	failed  int
	aborted bool // the transport died: stop everything, do not cascade
	cancel  bool
	// warned remembers that the one-off "mtime not kept" warning was said.
	warned bool
}

func runXdn(ctx context.Context, inv *termcmd.Invocation) int {
	j := &xdnJob{ctx: ctx, term: inv.Term}
	say := func(format string, a ...any) {
		inv.Term.Feed([]byte(fmt.Sprintf(format, a...) + "\r\n"))
	}

	opts, err := parseOptions(inv.Args)
	if err != nil {
		say("xdn: %v", err)
		say("%s", xdnUsage)
		return exitUsage
	}
	if opts.Help {
		say("%s", xdnUsage)
		return exitOK
	}
	if inv.Dollar || inv.Brace {
		say("xdn: 不支持变量/花括号展开，请用绝对路径")
		return exitUsage
	}
	deps, _ := inv.Env.(Deps)
	if deps == nil {
		say("xdn: 这个窗口没有提供传输能力")
		return exitSFTP
	}
	rem, err := deps.Remote()
	if err != nil {
		say("xdn: SFTP 不可用：%v", err)
		return exitSFTP
	}
	j.deps, j.rem, j.plan = deps, rem, conflictPlan{mode: opts.Mode}
	defer func() { _ = rem.Close() }()
	j.prog = newProgress(inv.Term)

	start := time.Now()
	code := j.execute(opts.Operands, say)

	// A summary is always printed, whatever happened (issue #2 §9).
	el := time.Since(start)
	line := fmt.Sprintf("xdn: 已下载 %d 项 (%s, %s)", j.rep.items, humanBytes(j.rep.bytes), humanDuration(el))
	if j.rep.skipped > 0 {
		line += fmt.Sprintf("，跳过 %d", j.rep.skipped)
	}
	if j.rep.failed > 0 {
		line += fmt.Sprintf("，失败 %d", j.rep.failed)
	}
	switch {
	case j.rep.aborted:
		line += "，连接已中断"
	case j.rep.cancel:
		line += "，已取消"
	}
	say("%s", line)
	return code
}

func (j *xdnJob) execute(operands []string, say func(string, ...any)) int {
	// 1. Sources and target, from the operands (issue #2 §3).
	var srcArgs []string
	var target string
	renameTo := false
	switch len(operands) {
	case 0:
		srcs, err := j.pickRemoteSources()
		if err != nil {
			return j.userErr(err, say)
		}
		dir, err := j.deps.PickDir()
		if err != nil {
			return j.userErr(err, say)
		}
		srcArgs, target = srcs, dir
	case 1:
		srcArgs = operands[:1]
	default:
		last := operands[len(operands)-1]
		if looksLocalTarget(last) {
			srcArgs, target = operands[:len(operands)-1], last
			dirTarget := j.isLocalDirTarget(target)
			if len(srcArgs) > 1 && !dirTarget {
				say("xdn: %s 不是目录（多源传输需要一个本地目录）", target)
				return exitUsage
			}
			renameTo = len(srcArgs) == 1 && !dirTarget
		} else {
			// `xdn a.txt b.log`: both are remote sources, and the local
			// directory is asked for once (§3).
			srcArgs = operands
		}
	}

	// 2. Expand and resolve every source against the remote side.
	var sources []string
	for _, a := range srcArgs {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			return exitCancel
		}
		got, err := j.expandOne(a)
		if err != nil {
			j.fail(a, err, say)
			continue
		}
		sources = append(sources, got...)
	}
	sources, dropped := dedupe(sources)
	if dropped > 0 {
		say("xdn: 警告：忽略 %d 个重复的源", dropped)
	}
	if len(sources) == 0 {
		if j.rep.failed > 0 {
			return exitPartial
		}
		return exitUsage
	}

	// 3. A whole root or home transfer asks once.
	home, _ := j.remoteHome()
	for _, s := range sources {
		if s == "/" || (home != "" && s == home) {
			ok, err := j.deps.Confirm(fmt.Sprintf("将下载 %s 下的全部内容，继续吗？", s))
			if err != nil || !ok {
				j.rep.cancel = true
				return exitCancel
			}
			break
		}
	}

	// 4. The local target: a directory (created, as cp would not but mkdir -p
	// does) or, for one source, the new name.
	dirTarget := ""
	renameTarget := ""
	if target != "" {
		lt, err := localTarget(target)
		if err != nil {
			say("xdn: %v", err)
			return exitUsage
		}
		if renameTo {
			renameTarget = lt
			if _, err := os.Stat(filepath.Dir(lt)); err != nil {
				say("xdn: %s: 上级目录不存在", lt)
				return exitUsage
			}
		} else {
			dirTarget = lt
			// A directory target that is not there yet is created, parents and
			// all, the way mkdir -p does it.
			if err := os.MkdirAll(dirTarget, 0o777); err != nil {
				say("xdn: %v", err)
				return exitPartial
			}
		}
	}

	// 5. Transfer.
	noTargetDir := ""
	for _, src := range sources {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			break
		}
		if j.rep.aborted {
			break
		}
		info, err := j.rem.Stat(src) // an explicit source that is a link is followed
		if err != nil {
			j.fail(src, err, say)
			if transportDead(err) {
				j.rep.aborted = true
				break
			}
			continue
		}
		var dest string
		switch {
		case renameTarget != "":
			dest = renameTarget
		case target == "":
			// Nothing was given: several sources ask for one directory and keep
			// their names; a single one follows its type (Save as, or a directory).
			if len(sources) > 1 || info.IsDir {
				if noTargetDir == "" {
					dir, err := j.deps.PickDir()
					if err != nil {
						return j.userErr(err, say)
					}
					noTargetDir = dir
				}
				dest = filepath.Join(noTargetDir, path.Base(src))
			} else {
				file, err := j.deps.PickSave(path.Base(src))
				if err != nil {
					return j.userErr(err, say)
				}
				dest = file
			}
		default:
			dest = filepath.Join(dirTarget, path.Base(src))
		}
		switch {
		case info.IsDir:
			j.downloadDir(src, dest, 1, say)
		case info.Special:
			j.fail(src, fmt.Errorf("不是普通文件"), say)
		default:
			j.downloadFile(src, dest, info, say)
		}
	}

	switch {
	case j.rep.aborted:
		return exitSFTP
	case j.rep.cancel:
		return exitCancel
	case j.rep.failed > 0:
		return exitPartial
	}
	return exitOK
}

// downloadDir mirrors one remote directory: the directory is created even when
// empty, links and special files inside the tree are skipped with a warning,
// and nothing already on the local side is ever removed.
func (j *xdnJob) downloadDir(src, dest string, depth int, say func(string, ...any)) {
	if depth > maxDepth {
		j.fail(src, fmt.Errorf("目录层级超过 %d 层", maxDepth), say)
		return
	}
	if err := os.MkdirAll(dest, 0o777); err != nil {
		j.fail(dest, err, say)
		return
	}
	entries, err := j.rem.ReadDir(src)
	if err != nil {
		j.fail(src, err, say)
		if transportDead(err) {
			j.rep.aborted = true
		}
		return
	}
	sort.Slice(entries, func(a, b int) bool { return entries[a].Name < entries[b].Name })
	for _, e := range entries {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			return
		}
		if j.rep.aborted {
			return
		}
		p := joinPosix(src, e.Name)
		switch {
		case e.IsLink:
			j.warn(p, "符号链接，已跳过", say)
			j.rep.skipped++
		case e.Special:
			j.warn(p, "特殊文件，已跳过", say)
			j.rep.skipped++
		case e.IsDir:
			j.downloadDir(p, filepath.Join(dest, e.Name), depth+1, say)
		default:
			j.downloadFile(p, filepath.Join(dest, e.Name), e, say)
		}
	}
}

// downloadFile moves one file: settle the conflict, stream into a .part next
// to the target, then rename. A cancellation or a failure removes the part and
// leaves the target as it was.
func (j *xdnJob) downloadFile(src, dest string, info FileInfo, say func(string, ...any)) {
	act, err := j.resolveConflict(dest, say)
	if err != nil {
		if errors.Is(err, ErrCanceled) {
			j.rep.cancel = true
			return
		}
		j.fail(dest, err, say)
		return
	}
	switch act {
	case actSkip:
		j.rep.skipped++
		return
	case actRename:
		dir, base := filepath.Split(dest)
		dest = dir + uniqueName(base, func(p string) bool { return localExists(dir + p) })
	}

	rc, err := j.rem.Open(src)
	if err != nil {
		j.fail(src, err, say)
		if transportDead(err) {
			j.rep.aborted = true
		}
		return
	}
	defer rc.Close()

	j.prog.beginFile(filepath.Base(dest), info.Size)
	n, werr := writeLocal(dest, ctxReader{j.ctx, rc}, info.Mode, info.Mtime, j.prog.add)
	j.prog.endFile()
	if werr != nil {
		if j.ctx.Err() != nil || errors.Is(werr, context.Canceled) {
			j.rep.cancel = true
			return
		}
		j.fail(src, werr, say)
		if transportDead(werr) {
			j.rep.aborted = true
		}
		return
	}
	j.rep.items++
	j.rep.bytes += n
}

// resolveConflict turns "the target is already there" into one of the three
// actions, from the flag, an earlier "all" answer, or the human.
func (j *xdnJob) resolveConflict(dest string, say func(string, ...any)) (conflictAction, error) {
	return j.plan.decide(localExists(dest), func() (Choice, error) {
		return j.deps.AskConflict(dest)
	})
}

// expandOne resolves one source operand: ~, wildcards (client-side: the shell
// never sees the line), and relative paths against the remote shell's cwd.
func (j *xdnJob) expandOne(a string) ([]string, error) {
	if a == "~" || strings.HasPrefix(a, "~/") {
		home, err := j.remoteHome()
		if err != nil {
			return nil, err
		}
		if a == "~" {
			a = home
		} else {
			a = joinPosix(home, a[2:])
		}
	}
	if hasMeta(a) {
		dir, base, ok := splitPattern(a)
		if !ok {
			return nil, fmt.Errorf("通配符只支持用在最后一段路径上")
		}
		absDir, err := j.resolveRemote(dir)
		if err != nil {
			return nil, err
		}
		entries, err := j.rem.ReadDir(absDir)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, e := range entries {
			if match(base, e.Name) {
				out = append(out, joinPosix(absDir, e.Name))
			}
		}
		sort.Strings(out)
		if len(out) == 0 {
			return nil, fmt.Errorf("没有匹配的远程文件")
		}
		return out, nil
	}
	abs, err := j.resolveRemote(a)
	if err != nil {
		return nil, err
	}
	return []string{abs}, nil
}

// resolveRemote makes a remote path absolute: ~ is the SFTP home, a relative
// path is against the remote shell's cwd (asked for only when needed).
func (j *xdnJob) resolveRemote(p string) (string, error) {
	if p == "" {
		p = "."
	}
	if strings.HasPrefix(p, "/") {
		return path.Clean(p), nil
	}
	cwd, err := j.remoteCwd()
	if err != nil {
		return "", fmt.Errorf("无法确定远程当前目录，请用绝对路径")
	}
	return path.Clean(joinPosix(cwd, p)), nil
}

func (j *xdnJob) remoteCwd() (string, error) {
	if !j.wantCwd {
		j.wantCwd = true
		c, err := j.deps.RemoteCwd()
		if err != nil {
			return "", err
		}
		j.cwd = c
	}
	if j.cwd == "" {
		return "", errors.New("no cwd")
	}
	return j.cwd, nil
}

func (j *xdnJob) remoteHome() (string, error) {
	if !j.wantHome {
		j.wantHome = true
		h, err := j.rem.Home()
		if err != nil {
			return "", err
		}
		j.home = h
	}
	if j.home == "" {
		return "", errors.New("no home")
	}
	return j.home, nil
}

// pickRemoteSources is the bare `xdn`: list the remote cwd and let the human
// choose; the dialog returns names inside it.
func (j *xdnJob) pickRemoteSources() ([]string, error) {
	cwd, err := j.remoteCwd()
	if err != nil {
		return nil, err
	}
	entries, err := j.rem.ReadDir(cwd)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(a, b int) bool { return entries[a].Name < entries[b].Name })
	chosen, err := j.deps.PickRemote(cwd, entries)
	if err != nil {
		return nil, err
	}
	if len(chosen) == 0 {
		return nil, ErrCanceled
	}
	out := make([]string, 0, len(chosen))
	for _, c := range chosen {
		if strings.HasPrefix(c, "/") {
			out = append(out, path.Clean(c))
		} else {
			out = append(out, path.Clean(joinPosix(cwd, c)))
		}
	}
	return out, nil
}

// userErr turns a dialog error into the exit code it deserves.
func (j *xdnJob) userErr(err error, say func(string, ...any)) int {
	if errors.Is(err, ErrCanceled) {
		j.rep.cancel = true
		return exitCancel
	}
	say("xdn: %v", err)
	return exitPartial
}

func (j *xdnJob) fail(path string, err error, say func(string, ...any)) {
	j.rep.failed++
	say("xdn: get: %s: %v", path, err)
}

func (j *xdnJob) warn(path, msg string, say func(string, ...any)) {
	say("xdn: %s: %s", path, msg)
}

// looksLocalTarget says whether the last operand is meant as a local target
// rather than one more remote source: it ends in a separator, it is a home or
// absolute or explicitly relative path, or something is already there. A bare
// name that is not on disk (`xdn a.txt b.log`) is another source (§3).
func looksLocalTarget(p string) bool {
	if strings.HasSuffix(p, "/") || strings.HasSuffix(p, string(os.PathSeparator)) {
		return true
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return true
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") ||
		strings.HasPrefix(p, `.\`) || strings.HasPrefix(p, `..\`) {
		return true
	}
	return localExists(p)
}

// localExists reports whether something is at p.
func localExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// localTarget expands ~ and makes a local path absolute: relative paths are
// the client process's.
func localTarget(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("找不到本机主目录")
		}
		if p == "~" {
			return home, nil
		}
		p = filepath.Join(home, p[2:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return abs, nil
}

// isLocalDirTarget is the "is the last operand a directory" rule: it ends in a
// separator, or it is one on disk.
func (j *xdnJob) isLocalDirTarget(p string) bool {
	if strings.HasSuffix(p, "/") || strings.HasSuffix(p, string(os.PathSeparator)) {
		return true
	}
	lt, err := localTarget(p)
	if err != nil {
		return false
	}
	st, err := os.Stat(lt)
	return err == nil && st.IsDir()
}

// ctxReader stops a copy when the handler is cancelled (Ctrl-C).
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, context.Canceled
	}
	return c.r.Read(p)
}

// transportDead reports whether an error means the SFTP channel or the SSH
// connection itself is gone: then the rest of the transfer is pointless.
func transportDead(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"connection lost", "broken pipe", "connection reset", "use of closed", "eof"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
