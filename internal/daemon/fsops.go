package daemon

// fs_* are the file operations a session offers over its own SFTP channel
// (design #117): the same connection the shell already has, so there is no
// second login and no second credential.
//
// Every op names a session id, and a session that is gone (closed, reaped or
// never there) answers session_gone like the other session ops. The capability
// gate is the shared opcap table (the session capability, human only), which
// muxGate applies before anything here runs. The reading ops leave the ordinary
// request audit row; the three that change the remote filesystem also say what
// they did, and to which device, in that row's Detail. The SFTP channel is
// opened per request and closed with it.
//
// # session, not host
//
// The file panel's ops all key on the session (the session or its id): the
// SFTP channel rides the session's already-authenticated connection, so there
// is no second login, no second credential, and the lease/ownership of the
// session carries over to the files. The ops the panel gained with the
// one-protocol round keep the same key: upload_dir / download_dir copy a whole
// directory tree (between Local and the session's Path), write_string is the
// editor's save of one text file and fs_home answers the directory the panel
// opens at ({"session"} -> Data {"session","home"}). upload/download
// (host-keyed, exec capability) stay the way a model moves a single file.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// fsArgs are the arguments of the fs_* ops (Request.Args). The three ops the
// file panel gained with the one-protocol round — upload_dir, download_dir,
// write_string — take the same session argument and two more fields: Local is
// the local path of a directory copy, Content the text of write_string.
type fsArgs struct {
	Session   string `json:"session"`
	Path      string `json:"path"`
	From      string `json:"from"`
	To        string `json:"to"`
	Local     string `json:"local"`
	Content   string `json:"content"`
	All       bool   `json:"all"`       // fs_mkdir: make the parents too
	Recursive bool   `json:"recursive"` // fs_rm: remove a whole tree
}

// writeStringMax bounds one write_string payload. A mux frame line is at most
// 8 MiB (wire.MaxLineBytes) and the content travels inside it as a JSON
// string, so the cap sits below that with room for the escaping.
const writeStringMax = 6 << 20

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

	case "fs_home":
		// The directory the file panel opens at, the way *Files.Home answered
		// it in the window process: the host's workdir when it has one, else
		// the SFTP channel's working directory, else "/". It never fails for a
		// missing workdir or a channel that cannot report a cwd.
		home := ""
		if h, herr := s.hostFor(se.host); herr == nil && h.Workdir != "" {
			home = h.Workdir
		}
		if home == "" {
			if h, herr := fs.Home(); herr == nil && h != "" {
				home = h
			}
		}
		if home == "" {
			home = "/"
		}
		data, _ := json.Marshal(map[string]any{"session": se.id, "home": home})
		return proto.Response{OK: true, Host: se.host, Data: data}, ""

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

	case "upload_dir":
		local, remote := strings.TrimSpace(a.Local), strings.TrimSpace(a.Path)
		if local == "" || remote == "" {
			return fail(proto.ErrUsage, "upload_dir needs local (a local directory) and path (the remote directory)", req.Host), ""
		}
		local, err := s.checkLocalPath(local, s.config().Defaults.UploadRoots, false)
		if err != nil {
			code, msg := codeOf(err)
			return fail(code, msg, se.host), ""
		}
		info, serr := os.Stat(local)
		if serr != nil {
			return fail(proto.ErrPathDenied, "local directory "+local+": "+serr.Error(), se.host), ""
		}
		if !info.IsDir() {
			return fail(proto.ErrUsage, "upload_dir needs a local directory (use upload for one file)", se.host), ""
		}
		remote = cleanRemotePath(remote)
		n, bytes, uerr := uploadTree(ctx, fs, local, remote)
		if uerr != nil {
			code, msg := codeOf(uerr)
			if code == "" || code == proto.ErrInternal {
				code, msg = proto.ErrTransfer, uerr.Error()
			}
			return fail(code, msg, se.host), ""
		}
		data, _ := json.Marshal(map[string]any{"files": n, "bytes": bytes, "local": local, "remote": remote})
		return proto.Response{OK: true, Host: se.host, Bytes: bytes, Data: data},
			fmt.Sprintf("session %s upload_dir %s -> %s (%d files, %d bytes); %s", se.id, local, remote, n, bytes, dev)

	case "download_dir":
		remote, local := strings.TrimSpace(a.Path), strings.TrimSpace(a.Local)
		if remote == "" || local == "" {
			return fail(proto.ErrUsage, "download_dir needs path (the remote directory) and local (the local directory)", req.Host), ""
		}
		local, err := s.checkLocalPath(local, s.config().Defaults.DownloadRoots, false)
		if err != nil {
			code, msg := codeOf(err)
			return fail(code, msg, se.host), ""
		}
		remote = cleanRemotePath(remote)
		n, bytes, derr := downloadTree(ctx, fs, remote, local)
		if derr != nil {
			code, msg := codeOf(derr)
			if code == "" || code == proto.ErrInternal {
				code, msg = proto.ErrTransfer, derr.Error()
			}
			return fail(code, msg, se.host), ""
		}
		data, _ := json.Marshal(map[string]any{"files": n, "bytes": bytes, "local": local, "remote": remote})
		return proto.Response{OK: true, Host: se.host, Bytes: bytes, Data: data},
			fmt.Sprintf("session %s download_dir %s -> %s (%d files, %d bytes); %s", se.id, remote, local, n, bytes, dev)

	case "write_string":
		p := strings.TrimSpace(a.Path)
		if p == "" {
			return fail(proto.ErrUsage, "write_string needs path", req.Host), ""
		}
		if len(a.Content) > writeStringMax {
			return fail(proto.ErrUsage, fmt.Sprintf("write_string: content is %d bytes, the most one op carries is %d (a mux frame is at most 8 MiB); upload the file instead", len(a.Content), writeStringMax), req.Host), ""
		}
		w, cerr := fs.Create(p, 0o644)
		if cerr != nil {
			return fsFail(cerr, se.host), ""
		}
		_, werr := io.WriteString(w, a.Content)
		closeErr := w.Close()
		if werr == nil {
			werr = closeErr
		}
		if werr != nil {
			return fsFail(werr, se.host), ""
		}
		data, _ := json.Marshal(map[string]any{"path": p, "bytes": len(a.Content)})
		return proto.Response{OK: true, Host: se.host, Bytes: int64(len(a.Content)), Data: data},
			fmt.Sprintf("session %s write_string %s (%d bytes); %s", se.id, p, len(a.Content), dev)
	}
	return fail(proto.ErrUnsupported, "unknown fs op", req.Host), ""
}

// uploadTree copies one local directory tree into remoteDir over the session's
// SFTP channel, creating the remote directories as it goes. Only regular files
// are copied: sockets, devices and symlinks are skipped (the same rule the
// window's own UploadDir applies).
func uploadTree(ctx context.Context, fs xfer.Remote, localDir, remoteDir string) (files, bytes int64, err error) {
	root, err := filepath.Abs(localDir)
	if err != nil {
		return 0, 0, err
	}
	err = filepath.Walk(root, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		target := path.Join(remoteDir, filepath.ToSlash(rel))
		if info.IsDir() {
			return fs.MkdirAll(target)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		src, oerr := os.Open(p)
		if oerr != nil {
			return oerr
		}
		defer src.Close()
		dst, cerr := fs.Create(target, info.Mode().Perm())
		if cerr != nil {
			return cerr
		}
		n, cpyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		if cpyErr != nil {
			return cpyErr
		}
		if closeErr != nil {
			return closeErr
		}
		files++
		bytes += n
		return nil
	})
	return files, bytes, err
}

// downloadTree copies one remote directory tree into localDir, creating the
// local directories as it goes. Only regular files are copied.
func downloadTree(ctx context.Context, fs xfer.Remote, remoteDir, localDir string) (files, bytes int64, err error) {
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return 0, 0, err
	}
	var walk func(rel string) error
	walk = func(rel string) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		dir := remoteDir
		if rel != "" {
			dir = path.Join(remoteDir, rel)
		}
		entries, rerr := fs.ReadDir(dir)
		if rerr != nil {
			return rerr
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		for _, e := range entries {
			childRel := path.Join(rel, e.Name)
			localPath := filepath.Join(localDir, filepath.FromSlash(childRel))
			if e.IsDir && !e.IsLink {
				if merr := os.MkdirAll(localPath, 0o755); merr != nil {
					return merr
				}
				if werr := walk(childRel); werr != nil {
					return werr
				}
				continue
			}
			if !e.Mode.IsRegular() {
				continue
			}
			src, oerr := fs.Open(path.Join(remoteDir, childRel))
			if oerr != nil {
				return oerr
			}
			if merr := os.MkdirAll(filepath.Dir(localPath), 0o755); merr != nil {
				_ = src.Close()
				return merr
			}
			dst, cerr := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, e.Mode.Perm())
			if cerr != nil {
				_ = src.Close()
				return cerr
			}
			n, cpyErr := io.Copy(dst, src)
			closeErr := dst.Close()
			_ = src.Close()
			if cpyErr != nil {
				return cpyErr
			}
			if closeErr != nil {
				return closeErr
			}
			files++
			bytes += n
		}
		return nil
	}
	if err := walk(""); err != nil {
		return files, bytes, err
	}
	return files, bytes, nil
}
