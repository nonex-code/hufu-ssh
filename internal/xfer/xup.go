package xfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// Xup is the upload command: xup [-f|-n|-b] [本地路径...] [远程目录]
type Xup struct{}

func (Xup) Name() string { return "xup" }

func (Xup) Run(ctx context.Context, inv *termcmd.Invocation) int { return runXup(ctx, inv) }

type xupJob struct {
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

func runXup(ctx context.Context, inv *termcmd.Invocation) int {
	j := &xupJob{ctx: ctx, term: inv.Term}
	say := func(format string, a ...any) {
		inv.Term.Feed([]byte(fmt.Sprintf(format, a...) + "\r\n"))
	}

	opts, err := parseOptions(inv.Args)
	if err != nil {
		say("xup: %v", err)
		say("%s", xupUsage)
		return exitUsage
	}
	if opts.Help {
		say("%s", xupUsage)
		return exitOK
	}
	if inv.Dollar || inv.Brace {
		say("xup: 不支持变量/花括号展开，请用绝对路径")
		return exitUsage
	}
	deps, _ := inv.Env.(Deps)
	if deps == nil {
		say("xup: 这个窗口没有提供传输能力")
		return exitSFTP
	}
	rem, err := deps.Remote()
	if err != nil {
		say("xup: SFTP 不可用：%v", err)
		return exitSFTP
	}
	j.deps, j.rem, j.plan = deps, rem, conflictPlan{mode: opts.Mode}
	defer func() { _ = rem.Close() }()
	j.prog = newProgress(inv.Term)

	start := time.Now()
	code := j.execute(opts.Operands, say)

	el := time.Since(start)
	line := fmt.Sprintf("xup: 已上传 %d 项 (%s, %s)", j.rep.items, humanBytes(j.rep.bytes), humanDuration(el))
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

func (j *xupJob) execute(operands []string, say func(string, ...any)) int {
	// 1. Sources and target.
	var srcArgs []string
	var target string
	switch len(operands) {
	case 0:
		files, err := j.deps.PickLocalFiles()
		if err != nil {
			return j.userErr(err, say)
		}
		if len(files) == 0 {
			j.rep.cancel = true
			return exitCancel
		}
		srcArgs = files
	case 1:
		srcArgs = operands[:1]
	default:
		last := operands[len(operands)-1]
		if j.looksRemoteTarget(last) {
			srcArgs, target = operands[:len(operands)-1], last
		} else {
			// `xup a.txt b.log`: both are local sources, into the remote cwd (§3).
			srcArgs = operands
		}
	}

	// 2. Expand and resolve every source on the local side.
	var sources []string
	for _, a := range srcArgs {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			return exitCancel
		}
		got, err := j.expandLocal(a)
		if err != nil {
			j.fail(a, err, say)
			continue
		}
		sources = append(sources, got...)
	}
	sources, dropped := dedupe(sources)
	if dropped > 0 {
		say("xup: 警告：忽略 %d 个重复的源", dropped)
	}
	if len(sources) == 0 {
		if j.rep.failed > 0 {
			return exitPartial
		}
		return exitUsage
	}

	// 3. A whole root or home upload asks once.
	home, _ := os.UserHomeDir()
	for _, s := range sources {
		if isWholeRoot(s) || (home != "" && s == home) {
			ok, err := j.deps.Confirm(fmt.Sprintf("将上传 %s 下的全部内容，继续吗？", s))
			if err != nil || !ok {
				j.rep.cancel = true
				return exitCancel
			}
			break
		}
	}

	// 4. The remote target: a directory, or the new name for one source.
	dirTarget := ""
	renameTarget := ""
	if target != "" {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			return exitCancel
		}
		lt, err := j.resolveRemote(target)
		if err != nil {
			say("xup: %v", err)
			return exitUsage
		}
		// Whether the target is a directory: a trailing slash says so; else it
		// has to be one on the far side already.
		dirLike := strings.HasSuffix(target, "/")
		if !dirLike {
			if info, err := j.rem.Stat(lt); err == nil && info.IsDir {
				dirLike = true
			}
		}
		if len(srcArgs) > 1 && !dirLike {
			say("xup: %s 不是目录（多源传输需要一个远程目录）", target)
			return exitUsage
		}
		if len(srcArgs) == 1 && !dirLike {
			renameTarget = lt
			if _, err := j.rem.Stat(path.Dir(lt)); err != nil {
				say("xup: %s: 远程上级目录不存在", path.Dir(lt))
				return exitUsage
			}
		} else {
			dirTarget = lt
		}
	} else {
		cwd, err := j.remoteCwd()
		if err != nil {
			say("xup: 无法确定远程当前目录，请用绝对路径")
			return exitPartial
		}
		dirTarget = cwd
	}
	// A directory target that is not there yet is created, parents and all,
	// the way mkdir -p does it.
	if dirTarget != "" {
		if err := remoteMkdirAll(j.rem, dirTarget); err != nil {
			say("xup: %v", err)
			if transportDead(err) {
				return exitSFTP
			}
			return exitPartial
		}
	}

	// 5. Transfer.
	for _, src := range sources {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			break
		}
		if j.rep.aborted {
			break
		}
		info, err := os.Stat(src) // an explicit source that is a link is followed
		if err != nil {
			j.fail(src, err, say)
			continue
		}
		var dest string
		if renameTarget != "" {
			dest = renameTarget
		} else {
			dest = joinPosix(dirTarget, filepath.Base(src))
		}
		switch {
		case info.IsDir():
			j.uploadDir(src, dest, 1, say)
		case fileInfoOf(info).Special:
			j.fail(src, fmt.Errorf("不是普通文件"), say)
		default:
			j.uploadFile(src, dest, info, say)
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

// uploadDir mirrors one local directory on the far side: the directory is
// created even when empty, links and special files inside it are skipped, and
// nothing that is already there is ever removed.
func (j *xupJob) uploadDir(src, dest string, depth int, say func(string, ...any)) {
	if depth > maxDepth {
		j.fail(src, fmt.Errorf("目录层级超过 %d 层", maxDepth), say)
		return
	}
	if err := remoteMkdirAll(j.rem, dest); err != nil {
		if errors.Is(err, os.ErrPermission) {
			j.fail(src, err, say)
			say("xup: 远程不允许写入（只读或权限不足），已停止")
			j.rep.aborted = true
			return
		}
		j.fail(src, err, say)
		if transportDead(err) {
			j.rep.aborted = true
		}
		return
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		j.fail(src, err, say)
		return
	}
	sort.Slice(entries, func(a, b int) bool { return entries[a].Name() < entries[b].Name() })
	for _, e := range entries {
		if j.ctx.Err() != nil {
			j.rep.cancel = true
			return
		}
		if j.rep.aborted {
			return
		}
		p := filepath.Join(src, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			j.fail(p, err, say)
			continue
		}
		info := fileInfoOf(fi)
		switch {
		case info.IsLink:
			j.warn(p, "符号链接，已跳过", say)
			j.rep.skipped++
		case info.Special:
			j.warn(p, "特殊文件，已跳过", say)
			j.rep.skipped++
		case info.IsDir:
			j.uploadDir(p, joinPosix(dest, e.Name()), depth+1, say)
		default:
			j.uploadFile(p, joinPosix(dest, e.Name()), fi, say)
		}
	}
}

// uploadFile moves one file: settle the conflict, stream into a .part on the
// far side, then rename into place. A failure or a cancel removes the part and
// leaves the target as it was.
func (j *xupJob) uploadFile(src, dest string, fi os.FileInfo, say func(string, ...any)) {
	st, statErr := j.rem.Lstat(dest)
	exists := statErr == nil
	act, err := j.plan.decide(exists, func() (Choice, error) {
		return j.deps.AskConflict(dest)
	})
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
		dir, base := path.Split(dest)
		dest = dir + uniqueName(base, func(p string) bool {
			_, err := j.rem.Lstat(dir + p)
			return err == nil
		})
	}

	lf, err := os.Open(src)
	if err != nil {
		j.fail(src, err, say)
		return
	}
	defer lf.Close()

	mode := newFileMode(fi.Mode().Perm())
	if exists {
		mode = st.Mode.Perm() // an overwritten file keeps its own mode
	}
	part := remotePart(dest)
	_ = j.rem.Remove(part)
	wc, err := j.rem.Create(part, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			// A read-only chroot or a directory that refuses writes: nothing
			// after this can work either.
			j.fail(src, err, say)
			say("xup: 远程不允许写入（只读或权限不足），已停止")
			j.rep.aborted = true
			return
		}
		j.fail(src, err, say)
		if transportDead(err) {
			j.rep.aborted = true
		}
		return
	}
	fail := func(cause error) {
		_ = wc.Close()
		_ = j.rem.Remove(part)
		if j.ctx.Err() != nil || errors.Is(cause, context.Canceled) {
			j.rep.cancel = true
			return
		}
		j.fail(src, cause, say)
		if transportDead(cause) {
			j.rep.aborted = true
		}
	}

	j.prog.beginFile(path.Base(dest), fi.Size())
	n, err := io.Copy(wc, ctxReader{j.ctx, lf})
	if err == nil {
		err = wc.Close()
	}
	if err != nil {
		j.prog.endFile()
		fail(err)
		return
	}
	if err := j.rem.Chmod(part, mode); err != nil {
		j.prog.endFile()
		fail(err)
		return
	}
	if !fi.ModTime().IsZero() {
		// Best effort: a server that cannot hold an mtime is a warning, not a failure.
		if err := j.rem.SetMtime(part, fi.ModTime()); err != nil && !j.rep.warned {
			j.rep.warned = true
			j.warn(src, "无法保留修改时间，继续", say)
		}
	}
	if err := j.rem.Rename(part, dest); err != nil {
		j.prog.endFile()
		fail(err)
		return
	}
	j.prog.endFile()
	j.rep.items++
	j.rep.bytes += n
}

// remoteMkdirAll makes p and its parents on the far side, stopping at the
// first directory that already exists. SFTP's own MkdirAll walks all the way
// to "/", which on a Windows far end (the test sshd serves this process's
// filesystem) runs into a drive root like "C:" that cannot be stat'ed or
// created, and reports the whole thing as a dead connection.
func remoteMkdirAll(rem Remote, p string) error {
	var missing []string
	for cur := p; cur != "" && cur != "/" && cur != "."; cur = path.Dir(cur) {
		// A bare drive root ("C:") is the far end of a Windows test filesystem.
		// Asking the server about it kills the channel; treat it as existing.
		if !strings.Contains(cur, "/") {
			break
		}
		if info, err := rem.Stat(cur); err == nil && info.IsDir {
			break
		}
		missing = append(missing, cur)
		if parent := path.Dir(cur); parent == cur {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := rem.Mkdir(missing[i]); err != nil {
			if info, serr := rem.Stat(missing[i]); serr == nil && info.IsDir {
				continue
			}
			return err
		}
	}
	return nil
}

// remotePart is the upload's temporary file, beside the target on the far
// side: "<dir>/.name.part", in POSIX form — the remote side is not this
// process's filesystem, so filepath must not touch it.
func remotePart(target string) string {
	return path.Join(path.Dir(target), "."+path.Base(target)+".part")
}

// looksRemoteTarget says whether the last operand is meant as a remote target
// rather than one more local source: a trailing slash, a home or absolute
// remote path, or a directory that is already there. A bare name that is not
// on this machine (`xup a.txt b.log`) is another source (§3).
func (j *xupJob) looksRemoteTarget(p string) bool {
	if strings.HasSuffix(p, "/") {
		return true
	}
	// A Windows path (C:\...) is a local file of this machine, never a remote
	// target, so only the shell's own POSIX form counts as one here: a local
	// shell's absolute target is /... in both WSL and Git Bash.
	if HasTildePrefix(p) || strings.HasPrefix(p, "/") {
		return true
	}
	if localExists(p) {
		return false // it is here: a source, not a destination
	}
	abs, err := j.resolveRemote(p)
	if err != nil {
		return false
	}
	info, err := j.rem.Stat(abs)
	return err == nil && info.IsDir
}

// isWholeRoot reports whether a local path is a filesystem root: "/" on a
// POSIX system, "C:\" on Windows. filepath.Dir of a root is the root itself.
func isWholeRoot(p string) bool { return filepath.Dir(p) == p }

// expandOne-name mirror for local sources: ~, then wildcards expanded here
// (the shell never sees the line), then absolute paths.
func (j *xupJob) expandLocal(a string) ([]string, error) {
	if a == "~" || strings.HasPrefix(a, "~/") || strings.HasPrefix(a, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("找不到本机主目录")
		}
		if a == "~" {
			a = home
		} else {
			a = filepath.Join(home, a[2:])
		}
	}
	if hasMeta(a) {
		// The pattern is split on slashes the way we typed it; the last segment
		// is the only one that may carry wildcards.
		dir, base := "", a
		if i := strings.LastIndexAny(a, `/\`); i >= 0 {
			dir, base = a[:i+1], a[i+1:]
		}
		if hasMeta(dir) {
			return nil, fmt.Errorf("通配符只支持用在最后一段路径上")
		}
		absDir := dir
		if absDir == "" {
			absDir = "."
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, e := range entries {
			if match(base, e.Name()) {
				out = append(out, filepath.Join(absDir, e.Name()))
			}
		}
		sort.Strings(out)
		if len(out) == 0 {
			return nil, fmt.Errorf("没有匹配的本地文件")
		}
		return out, nil
	}
	abs, err := filepath.Abs(a)
	if err != nil {
		return nil, err
	}
	return []string{abs}, nil
}

func (j *xupJob) resolveRemote(p string) (string, error) {
	if p == "" {
		p = "."
	}
	if IsAbsShellPath(p) {
		return path.Clean(p), nil
	}
	cwd, err := j.remoteCwd()
	if err != nil {
		return "", fmt.Errorf("无法确定远程当前目录，请用绝对路径")
	}
	return path.Clean(joinPosix(cwd, p)), nil
}

func (j *xupJob) remoteCwd() (string, error) {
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

func (j *xupJob) userErr(err error, say func(string, ...any)) int {
	if errors.Is(err, ErrCanceled) {
		j.rep.cancel = true
		return exitCancel
	}
	say("xup: %v", err)
	return exitPartial
}

func (j *xupJob) fail(path string, err error, say func(string, ...any)) {
	j.rep.failed++
	say("xup: put: %s: %v", path, err)
}

func (j *xupJob) warn(path, msg string, say func(string, ...any)) {
	say("xup: %s: %s", path, msg)
}
