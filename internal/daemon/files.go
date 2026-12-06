package daemon

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// FileEntry is one row of the remote directory listing.
type FileEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Dir     bool      `json:"dir"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
	Link    bool      `json:"link"`
}

// Files is a remote file browser: an SFTP session owned by the window.
//
// Like Shell it is deliberately not reachable through the request protocol. An
// AI gets upload/download with the path policy; a human browses freely, because
// they are the owner and the paths come from a file picker.
type Files struct {
	srv  *Server
	host string
	// source says who drives this pane: gui for the window, cli for a
	// scripted session. It is audited so the trail can tell them apart.
	source string
	// jump is the ProxyJump chain this session was dialled through, audited
	// with every transfer so "who reached that host by what route" is answerable.
	// Guarded by mu: reconnect replaces it along with the client.
	jump []string

	// mu guards the session triple below. Every operation that touches the
	// SFTP client holds mu for reading for its whole duration; reconnect and
	// Close take it for writing before swapping or closing a client. Without
	// that, a retry replacing the client could close it under an in-flight
	// List or transfer (the GUI shares one *Files between the file pane and
	// the transfer queue).
	mu     sync.RWMutex
	client *conn
	sc     *sftp.Client
	closed bool
}

// session returns the live SFTP client with the read lock held. Call release
// when the operation finishes; it must not be called while another lock-taking
// helper is running on the same goroutine (sync.RWMutex does not allow nesting
// once a writer is waiting).
func (f *Files) session() (*sftp.Client, func(), error) {
	f.mu.RLock()
	if f.closed || f.sc == nil {
		f.mu.RUnlock()
		return nil, nil, errf(proto.ErrTransfer, "sftp session is closed")
	}
	return f.sc, f.mu.RUnlock, nil
}

// OpenFiles dials a dedicated SFTP session for one window tab.
func (s *Server) OpenFiles(ctx context.Context, alias string) (*Files, error) {
	h, err := s.config().Host(alias)
	if err != nil {
		return nil, errf(proto.ErrUnknownHost, "%v", err)
	}
	client, jump, err := s.dialChain(ctx, h, true) // the SFTP pane has a human behind it
	if err != nil {
		return nil, err
	}
	s.startConnKeepAlive(client, h.Alias, s.config().KeepAlive(h))
	sc, err := sftp.NewClient(client.Client)
	if err != nil {
		_ = client.Close()
		return nil, errf(proto.ErrTransfer, "start sftp: %v", err)
	}
	return &Files{srv: s, host: h.Alias, client: client, sc: sc,
		source: proto.SourceGUI, jump: append([]string(nil), jump...)}, nil
}

// Home is the directory the pane opens at: the host's workdir, else the login
// directory.
func (f *Files) Home() string {
	if h, err := f.srv.config().Host(f.host); err == nil && h.Workdir != "" {
		return h.Workdir
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.sc != nil {
		if wd, err := f.sc.Getwd(); err == nil && wd != "" {
			return wd
		}
	}
	return "/"
}

// sourceName is the audited origin, defaulting to the window.
func (f *Files) sourceName() string {
	if f.source == "" {
		return proto.SourceGUI
	}
	return f.source
}

// auditTransfer records one transfer, success or failure. A failed attempt is
// as important as a successful one: the operator needs to see what did not
// move, not only what did.
func (f *Files) auditTransfer(op, remote, local string, n int64, started time.Time, detail string, err error) {
	if f.srv == nil {
		return
	}
	e := auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano),
		Op:   op, Host: f.host, Remote: remote, Local: local,
		Actor: "human", Source: f.sourceName(), OK: err == nil, Bytes: n,
		DurationMs: time.Since(started).Milliseconds(),
		Detail:     detail,
		JumpPath:   f.jumpPath(),
	}
	if err != nil {
		e.ErrorCode = proto.ErrTransfer
		if detail != "" {
			e.Detail = detail + ": " + err.Error()
		} else {
			e.Detail = err.Error()
		}
	}
	f.srv.audit.write(e)
}

// jumpPath copies the route this pane is dialled through. The lock is only held
// long enough to copy the slice, so reconnect cannot race the audit line.
func (f *Files) jumpPath() string {
	if f == nil {
		return ""
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return strings.Join(f.jump, ",")
}

// reconnect replaces a dead SFTP session with a fresh one. Retrying on the same
// broken channel cannot recover from the drop that caused the failure, so the
// retry loop calls this before every attempt after the first.
func (f *Files) reconnect(ctx context.Context) error {
	if f.srv == nil {
		return nil
	}
	h, err := f.srv.config().Host(f.host)
	if err != nil {
		return err
	}

	// The write lock spans the dial and the swap so no operation can use the
	// old client after it is closed, Close cannot interleave with the swap and
	// leave a resurrected session behind, and two concurrent retries cannot
	// leak a freshly dialed session.
	f.mu.Lock()
	defer f.mu.Unlock()

	client, jump, err := f.srv.dialChain(ctx, h, true)
	if err != nil {
		return err
	}
	sc, err := sftp.NewClient(client.Client)
	if err != nil {
		_ = client.Close()
		return err
	}
	oldSc, oldClient := f.sc, f.client
	f.sc, f.client, f.closed = sc, client, false
	f.jump = append([]string(nil), jump...)
	if oldSc != nil {
		_ = oldSc.Close()
	}
	if oldClient != nil {
		_ = oldClient.Close()
	}
	return nil
}

// Close ends the SFTP session. Safe to call twice.
func (f *Files) Close() error {
	// Closing under the write lock waits for in-flight calls, so no operation
	// is left holding a client that is being torn down.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	if f.sc != nil {
		_ = f.sc.Close()
	}
	if f.client != nil {
		return f.client.Close()
	}
	return nil
}

// List returns a directory's entries, directories first.
func (f *Files) List(dir string) ([]FileEntry, error) {
	dir = cleanRemotePath(dir)
	sc, release, err := f.session()
	if err != nil {
		return nil, err
	}
	defer release()
	infos, err := sc.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, FileEntry{
			Name:    fi.Name(),
			Path:    path.Join(dir, fi.Name()),
			Dir:     fi.IsDir(),
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			ModTime: fi.ModTime(),
			Link:    fi.Mode()&os.ModeSymlink != 0,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (f *Files) Mkdir(p string) error {
	p = cleanRemotePath(p)
	sc, release, err := f.session()
	if err != nil {
		return err
	}
	defer release()
	if err := sc.MkdirAll(p); err != nil {
		return err
	}
	f.srv.audit.write(humanAudit(auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano),
		Op:   "mkdir", Host: f.host, Remote: p, OK: true,
	}))
	return nil
}

func (f *Files) Rename(from, to string) error {
	from, to = cleanRemotePath(from), cleanRemotePath(to)
	sc, release, err := f.session()
	if err != nil {
		return err
	}
	defer release()
	if err := sc.Rename(from, to); err != nil {
		return err
	}
	f.srv.audit.write(humanAudit(auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano),
		Op:   "rename", Host: f.host, Remote: from + " → " + to, OK: true,
	}))
	return nil
}

// Remove deletes a file, or a directory and everything under it.
func (f *Files) Remove(p string, recursive bool) error {
	p = cleanRemotePath(p)
	sc, release, err := f.session()
	if err != nil {
		return err
	}
	defer release()
	fi, err := sc.Stat(p)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if !recursive {
			if err := sc.RemoveDirectory(p); err != nil {
				return err
			}
		} else {
			// Walk collects paths first, then removes deepest-first, because
			// Walk itself descends while removing.
			var paths []string
			w := sc.Walk(p)
			for w.Step() {
				if err := w.Err(); err != nil {
					return err
				}
				paths = append(paths, w.Path())
			}
			for i := len(paths) - 1; i >= 0; i-- {
				if paths[i] == p {
					if err := sc.RemoveDirectory(paths[i]); err != nil {
						return err
					}
					continue
				}
				if err := sc.Remove(paths[i]); err != nil {
					return err
				}
			}
		}
	} else if err := sc.Remove(p); err != nil {
		return err
	}

	f.srv.audit.write(humanAudit(auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano),
		Op:   "remove", Host: f.host, Remote: p, OK: true,
	}))
	return nil
}

// Progress reports bytes moved so far.
type Progress func(done, total int64)

// Transfer tunes one upload or download. Resume continues a partial file
// instead of starting over; Retries re-attempts a failed transfer and resumes
// from the bytes already on disk, which is what makes a large file survivable
// on a flaky link. Filter applies to directory transfers.
type Transfer struct {
	Progress Progress
	Resume   bool
	// Retries is the number of *extra* attempts (0 = no retry).
	Retries int
	// RetryDelay is the pause between attempts; 0 uses a small default.
	RetryDelay time.Duration
	// Filter includes or excludes files by suffix in UploadDir/DownloadDir.
	Filter FileFilter
}

// Upload copies a local file to the remote path. A failed attempt is retried
// when Transfer.Retries says so, resuming from the remote size.
func (f *Files) Upload(ctx context.Context, local, remote string, opts Transfer) (int64, error) {
	start := time.Now()
	n, err := f.upload(ctx, local, remote, opts)
	f.auditTransfer("upload", remote, local, n, start, "", err)
	return n, err
}

// upload is the audited-by-the-caller core. Directory transfers use it so one
// tree produces one summary record instead of one record per file plus a
// summary.
func (f *Files) upload(ctx context.Context, local, remote string, opts Transfer) (int64, error) {
	return f.transferWithRetry(ctx, opts, func(resume bool) (int64, error) {
		return f.uploadOnce(ctx, local, remote, opts, resume)
	})
}

func (f *Files) uploadOnce(ctx context.Context, local, remote string, opts Transfer, resume bool) (int64, error) {
	sc, release, err := f.session()
	if err != nil {
		return 0, err
	}
	defer release()

	src, err := os.Open(local)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	fi, err := src.Stat()
	if err != nil {
		return 0, err
	}
	if fi.IsDir() {
		return 0, fmt.Errorf("%s is a directory", local)
	}

	remote = cleanRemotePath(remote)
	if dir := path.Dir(remote); dir != "." && dir != "/" {
		if err := sc.MkdirAll(dir); err != nil {
			return 0, err
		}
	}

	// O_APPEND is not reliable through the SFTP protocol, so a resumed upload
	// opens without O_TRUNC and seeks the remote handle instead.
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	var offset int64
	if resume {
		if rfi, err := sc.Stat(remote); err == nil && rfi.Size() > 0 && rfi.Size() < fi.Size() {
			// Continue only a destination that is a verified prefix of the
			// source. Appending to anything else would silently splice two
			// different files together.
			if resumable(sc, remote, local, rfi.Size()) {
				offset = rfi.Size()
				flags = os.O_WRONLY | os.O_CREATE
			}
		}
	}
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
	}

	dst, err := sc.OpenFile(remote, flags)
	if err != nil {
		return 0, err
	}
	if offset > 0 {
		if _, err := dst.Seek(offset, io.SeekStart); err != nil {
			_ = dst.Close()
			return 0, err
		}
	}

	n, err := copyWithProgress(ctx, dst, src, fi.Size(), offset, opts.Progress)
	cerr := dst.Close()
	if err != nil {
		return n, err
	}
	if cerr != nil {
		return n, cerr
	}
	if n != fi.Size() {
		return n, fmt.Errorf("short upload of %s: wrote %d of %d bytes", remote, n, fi.Size())
	}
	_ = sc.Chmod(remote, fi.Mode().Perm())
	return n, nil
}

// Download copies a remote file to the local path. Retries resume from the
// local size, so a dropped connection does not restart a large file.
func (f *Files) Download(ctx context.Context, remote, local string, opts Transfer) (int64, error) {
	start := time.Now()
	n, err := f.download(ctx, remote, local, opts)
	f.auditTransfer("download", remote, local, n, start, "", err)
	return n, err
}

// download is the audited-by-the-caller core; see upload.
func (f *Files) download(ctx context.Context, remote, local string, opts Transfer) (int64, error) {
	return f.transferWithRetry(ctx, opts, func(resume bool) (int64, error) {
		return f.downloadOnce(ctx, remote, local, opts, resume)
	})
}

func (f *Files) downloadOnce(ctx context.Context, remote, local string, opts Transfer, resume bool) (int64, error) {
	remote = cleanRemotePath(remote)
	sc, release, err := f.session()
	if err != nil {
		return 0, err
	}
	defer release()
	src, err := sc.Open(remote)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	fi, err := src.Stat()
	if err != nil {
		return 0, err
	}
	if fi.IsDir() {
		return 0, fmt.Errorf("%s is a directory", remote)
	}

	if err := os.MkdirAll(localDir(local), 0o755); err != nil {
		return 0, err
	}

	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	var offset int64
	if resume {
		if lfi, err := os.Stat(local); err == nil && lfi.Size() > 0 && lfi.Size() < fi.Size() {
			if resumable(sc, remote, local, lfi.Size()) {
				offset = lfi.Size()
				flags = os.O_WRONLY | os.O_APPEND
			}
		}
	}
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
	}
	dst, err := os.OpenFile(local, flags, fi.Mode().Perm())
	if err != nil {
		return 0, err
	}

	n, err := copyWithProgress(ctx, dst, src, fi.Size(), offset, opts.Progress)
	cerr := dst.Close()
	if err != nil {
		return n, err
	}
	if cerr != nil {
		return n, cerr
	}
	if n != fi.Size() {
		return n, fmt.Errorf("short download of %s: wrote %d of %d bytes", remote, n, fi.Size())
	}
	return n, nil
}

// copyWithProgress is io.Copy with a callback and cancellation.
func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, total, done int64, progress Progress) (int64, error) {
	buf := make([]byte, 128<<10)
	if progress != nil {
		progress(done, total)
	}
	for {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return done, werr
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			return done, nil
		}
		if rerr != nil {
			return done, rerr
		}
	}
}

// localDir is filepath.Dir that copes with both separators.
func localDir(p string) string {
	if i := strings.LastIndexAny(p, `\/`); i > 0 {
		return p[:i]
	}
	return "."
}

func cleanRemotePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") && !isWindowsAbsPath(p) {
		p = "/" + p
	}
	return path.Clean(p)
}

// UploadDir copies a whole local directory tree into remoteDir, creating it.
func (f *Files) UploadDir(ctx context.Context, localDir, remoteDir string, opts Transfer) (files int64, bytes int64, err error) {
	start := time.Now()
	defer func() {
		f.auditTransfer("upload", remoteDir, localDir, bytes, start,
			fmt.Sprintf("%d files", files), err)
	}()
	type item struct {
		local, remote string
		dir           bool
		size          int64
	}
	var items []item
	var total int64

	root, err := filepath.Abs(localDir)
	if err != nil {
		return 0, 0, err
	}
	err = filepath.Walk(root, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		target := cleanRemotePath(path.Join(remoteDir, filepath.ToSlash(rel)))
		if info.IsDir() {
			items = append(items, item{local: p, remote: target, dir: true})
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil // sockets, devices and links are not copied
		}
		if !opts.Filter.Allow(info.Name()) {
			return nil
		}
		total += info.Size()
		items = append(items, item{local: p, remote: target, size: info.Size()})
		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	var done int64
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return files, done, err
		}
		if it.dir {
			sc, release, serr := f.session()
			if serr != nil {
				return files, done, serr
			}
			err := sc.MkdirAll(it.remote)
			release()
			if err != nil {
				return files, done, err
			}
			continue
		}
		base := done
		n, uerr := f.upload(ctx, it.local, it.remote, Transfer{
			Resume:     opts.Resume,
			Retries:    opts.Retries,
			RetryDelay: opts.RetryDelay,
			Progress: func(d, _ int64) {
				if opts.Progress != nil {
					opts.Progress(base+d, total)
				}
			},
		})
		if uerr != nil {
			return files, done + n, uerr
		}
		done += n
		files++
	}
	if opts.Progress != nil {
		opts.Progress(done, total) // already at 100%
	}
	return files, done, nil
}

// DownloadDir copies a remote directory tree into localDir, creating it.
func (f *Files) DownloadDir(ctx context.Context, remoteDir, localDir string, opts Transfer) (files int64, bytes int64, err error) {
	start := time.Now()
	defer func() {
		f.auditTransfer("download", remoteDir, localDir, bytes, start,
			fmt.Sprintf("%d files", files), err)
	}()
	type item struct {
		local, remote string
		dir           bool
		size          int64
	}
	remoteDir = cleanRemotePath(remoteDir)

	var items []item
	var total int64
	// The walk holds the read lock for its duration, then releases it before
	// the per-file transfers so those can take the lock themselves.
	sc, release, err := f.session()
	if err != nil {
		return 0, 0, err
	}
	walker := sc.Walk(remoteDir)
	for walker.Step() {
		if err := walker.Err(); err != nil {
			release()
			return 0, 0, err
		}
		p := walker.Path()
		info := walker.Stat()
		if info == nil {
			continue
		}
		rel, rerr := filepath.Rel(filepath.FromSlash(remoteDir), filepath.FromSlash(p))
		if rerr != nil {
			release()
			return 0, 0, rerr
		}
		target := filepath.Join(localDir, rel)
		if info.IsDir() {
			items = append(items, item{local: target, remote: p, dir: true})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if !opts.Filter.Allow(info.Name()) {
			continue
		}
		total += info.Size()
		items = append(items, item{local: target, remote: p, size: info.Size()})
	}
	release()

	var done int64
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return files, done, err
		}
		if it.dir {
			if err := os.MkdirAll(it.local, 0o755); err != nil {
				return files, done, err
			}
			continue
		}
		base := done
		n, derr := f.download(ctx, it.remote, it.local, Transfer{
			Resume:     opts.Resume,
			Retries:    opts.Retries,
			RetryDelay: opts.RetryDelay,
			Progress: func(d, _ int64) {
				if opts.Progress != nil {
					opts.Progress(base+d, total)
				}
			},
		})
		if derr != nil {
			return files, done + n, derr
		}
		done += n
		files++
	}
	if opts.Progress != nil {
		opts.Progress(done, total)
	}
	return files, done, nil
}
