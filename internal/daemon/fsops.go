package daemon

// fs_* are the five file operations a session offers over its own SFTP
// channel (design #117): the same connection the shell already has, so there
// is no second login and no second credential.
//
// Every op names a session id, and a session that is gone (closed, reaped or
// never there) answers session_gone like the other session ops. The
// capability gate is the shared opcap table (the session capability, human
// only), which muxGate applies before anything here runs. The reading ops
// leave the ordinary request audit row; the three that change the remote
// filesystem also say what they did, and to which device, in that row's
// Detail. The SFTP channel is opened per request and closed with it.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// fsArgs are the arguments of the fs_* ops (Request.Args).
type fsArgs struct {
	Session   string `json:"session"`
	Path      string `json:"path"`
	From      string `json:"from"`
	To        string `json:"to"`
	All       bool   `json:"all"`       // fs_mkdir: make the parents too
	Recursive bool   `json:"recursive"` // fs_rm: remove a whole tree
}

// openSessionFS opens the SFTP channel of one session. It is a field on the
// server so a test can hand in an os-backed remote instead of an SSH host.
func (s *Server) openSessionFS(se *session) (xfer.Remote, error) {
	if s.fsOpen != nil {
		return s.fsOpen(se)
	}
	sh, ok := se.pty.(*Shell)
	if !ok {
		return nil, errf(proto.ErrUnsupported, "this session has no SFTP channel")
	}
	sc, err := sh.SFTP()
	if err != nil {
		return nil, err
	}
	return xfer.NewSFTPRemote(sc), nil
}

// fsFileOf is the protocol entry of one remote file. The mode is printed the
// way ls prints it; the mtime is RFC 3339.
func fsFileOf(p string, fi xfer.FileInfo) proto.FSFile {
	return proto.FSFile{
		Name: fi.Name, Path: p, Size: fi.Size, Mode: fi.Mode.String(),
		IsDir: fi.IsDir, IsLink: fi.IsLink, ModTime: jobTime(fi.Mtime),
	}
}

// fsFail maps a remote filesystem error: a refusal to touch the path says so
// (path_denied), anything else is a transfer error. A missing path keeps the
// library's message so the operator sees why.
func fsFail(err error, host string) proto.Response {
	if os.IsPermission(err) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		return fail(proto.ErrPathDenied, err.Error(), host)
	}
	return fail(proto.ErrTransfer, err.Error(), host)
}

// removeTree removes a path and everything under it, one level at a time. A
// symlink is removed, never followed: Lstat says what the entry itself is.
func removeTree(fs xfer.Remote, p string) error {
	fi, err := fs.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir || fi.IsLink {
		return fs.Remove(p)
	}
	entries, err := fs.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := removeTree(fs, path.Join(p, e.Name)); err != nil {
			return err
		}
	}
	return fs.Remove(p)
}

// handleFSOp answers fs_list, fs_stat, fs_rename, fs_mkdir and fs_rm. The
// second result is the audit Detail of the row written for this request (the
// three ops that change the remote filesystem fill it).
func (s *Server) handleFSOp(ctx context.Context, mc *muxConn, req proto.Request, raw json.RawMessage) (proto.Response, string) {
	_ = ctx
	var a fsArgs
	if err := json.Unmarshal(opArgs(raw), &a); err != nil {
		return fail(proto.ErrUsage, req.Op+": the arguments are not a JSON object", req.Host), ""
	}
	a.Session = strings.TrimSpace(a.Session)
	if a.Session == "" {
		return fail(proto.ErrUsage, req.Op+" needs session", req.Host), ""
	}
	se := s.sessions.get(a.Session)
	if se == nil {
		return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
	}
	fs, err := s.openSessionFS(se)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, se.host), ""
	}
	defer func() { _ = fs.Close() }()

	dev := ""
	if mc != nil {
		dev = deviceLabel(mc.dev)
	}

	switch req.Op {
	case "fs_list":
		dir := strings.TrimSpace(a.Path)
		if dir == "" {
			dir = "."
		}
		entries, err := fs.ReadDir(dir)
		if err != nil {
			return fsFail(err, se.host), ""
		}
		files := make([]proto.FSFile, 0, len(entries))
		for _, e := range entries {
			files = append(files, fsFileOf(path.Join(dir, e.Name), e))
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		return proto.Response{OK: true, Host: se.host, Files: files}, ""

	case "fs_stat":
		p := strings.TrimSpace(a.Path)
		if p == "" {
			return fail(proto.ErrUsage, "fs_stat needs path", req.Host), ""
		}
		fi, err := fs.Lstat(p)
		if err != nil {
			return fsFail(err, se.host), ""
		}
		return proto.Response{OK: true, Host: se.host, Files: []proto.FSFile{fsFileOf(p, fi)}}, ""

	case "fs_rename":
		from, to := strings.TrimSpace(a.From), strings.TrimSpace(a.To)
		if from == "" || to == "" {
			return fail(proto.ErrUsage, "fs_rename needs from and to", req.Host), ""
		}
		if err := fs.Rename(from, to); err != nil {
			return fsFail(err, se.host), ""
		}
		return proto.Response{OK: true, Host: se.host},
			fmt.Sprintf("session %s fs_rename %s -> %s; %s", se.id, from, to, dev)

	case "fs_mkdir":
		p := strings.TrimSpace(a.Path)
		if p == "" {
			return fail(proto.ErrUsage, "fs_mkdir needs path", req.Host), ""
		}
		var err error
		if a.All {
			err = fs.MkdirAll(p)
		} else {
			err = fs.Mkdir(p)
		}
		if err != nil {
			return fsFail(err, se.host), ""
		}
		return proto.Response{OK: true, Host: se.host},
			fmt.Sprintf("session %s fs_mkdir %s; %s", se.id, p, dev)

	case "fs_rm":
		p := strings.TrimSpace(a.Path)
		if p == "" {
			return fail(proto.ErrUsage, "fs_rm needs path", req.Host), ""
		}
		var err error
		if a.Recursive {
			err = removeTree(fs, p)
		} else {
			err = fs.Remove(p)
		}
		if err != nil {
			return fsFail(err, se.host), ""
		}
		what := "file"
		if a.Recursive {
			what = "tree"
		}
		return proto.Response{OK: true, Host: se.host},
			fmt.Sprintf("session %s fs_rm (%s) %s; %s", se.id, what, p, dev)
	}
	return fail(proto.ErrUnsupported, "unknown fs op", req.Host), ""
}
