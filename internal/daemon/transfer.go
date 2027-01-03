package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// transferRetryDelay is the pause between protocol transfer attempts.
const transferRetryDelay = 200 * time.Millisecond

// defaultTransferRetries is the number of *extra* attempts for a protocol
// transfer (0 would mean no retry). Retry and resume are daemon behaviour, not
// request fields: proto.Request is a shared contract and a client can neither
// promise nor forbid what the daemon does with a dropped SFTP channel. Resuming
// is only ever done from a verified prefix, so it cannot corrupt a file.
const defaultTransferRetries = 2

func (s *Server) handleUpload(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	remote, err := cleanRemote(req.Remote)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}
	local, err := s.checkLocalPath(req.Local, s.config().Defaults.UploadRoots, true)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, req.Host)
	}

	// Ask for approval once, before the first attempt: retrying a transfer must
	// not pop a second dialog (and approval=always would otherwise re-ask on
	// every retry).
	approval, denied := s.gate(ctx, h, proto.Approval{
		Op: proto.OpUpload, Local: local, Remote: remote, Source: sourceFor(ctx, req),
	}, gateForce(req, false), sourceFor(ctx, req))
	if denied != nil {
		return *denied
	}

	return s.retryTransfer(ctx, func(resume bool) proto.Response {
		return s.handleUploadOnce(ctx, req, h, local, remote, resume, approval)
	})
}

// retryTransfer re-runs one transfer attempt after a transient failure. A
// denied path or a bad mode is not retried: it would fail identically every
// time. Every attempt is allowed to resume, and the resume itself verifies that
// the existing destination bytes are a prefix of the source, which is what makes
// a large file survivable on a flaky link without ever splicing a corrupt one.
func (s *Server) retryTransfer(ctx context.Context, once func(resume bool) proto.Response) proto.Response {
	attempts := defaultTransferRetries + 1
	var resp proto.Response
	for i := 0; i < attempts; i++ {
		resp = once(true)
		if resp.Error == nil || resp.Error.Code != proto.ErrTransfer {
			return resp
		}
		if ctx.Err() != nil || i+1 >= attempts {
			return resp
		}
		select {
		case <-ctx.Done():
			return resp
		case <-time.After(transferRetryDelay):
		}
	}
	return resp
}

func (s *Server) handleUploadOnce(ctx context.Context, req proto.Request, h *config.Host, local, remote string, resume bool, approval string) proto.Response {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()

	client, jumpPath, entry, err := s.acquire(ctx, h, false)
	if err != nil {
		return failErr(err, req.Host)
	}
	defer s.release(entry)

	sc, err := sftp.NewClient(client.Client)
	if err != nil {
		s.drop(entry)
		return fail(proto.ErrTransfer, "start sftp: "+err.Error(), req.Host)
	}
	defer sc.Close()

	srcInfo, err := os.Stat(local)
	if err != nil {
		return fail(proto.ErrTransfer, "stat local: "+err.Error(), req.Host)
	}
	if srcInfo.IsDir() {
		return fail(proto.ErrUnsupported, "uploading directories is not supported (tar it first)", req.Host)
	}
	src, err := os.Open(local)
	if err != nil {
		return fail(proto.ErrTransfer, "open local: "+err.Error(), req.Host)
	}
	defer src.Close()

	if req.Mkdir {
		if dir := path.Dir(remote); dir != "." && dir != "/" {
			if err := sc.MkdirAll(dir); err != nil {
				return fail(proto.ErrTransfer, "mkdir "+dir+": "+err.Error(), req.Host)
			}
		}
	}

	mode, err := parseMode(req.Mode, 0o644)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}

	var offset int64
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if resume {
		if rfi, statErr := sc.Stat(remote); statErr == nil && rfi.Size() > 0 && rfi.Size() < srcInfo.Size() {
			// Only continue a destination whose bytes provably match the
			// source prefix; anything else would splice two files together
			// and still report success.
			if resumable(sc, remote, local, rfi.Size()) {
				offset = rfi.Size()
				flags = os.O_WRONLY | os.O_CREATE
			}
		}
	}
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			return fail(proto.ErrTransfer, "seek local: "+err.Error(), req.Host)
		}
	}
	dst, err := sc.OpenFile(remote, flags)
	if err != nil {
		return fail(proto.ErrTransfer, "open remote: "+err.Error(), req.Host)
	}
	if offset > 0 {
		if _, err := dst.Seek(offset, io.SeekStart); err != nil {
			_ = dst.Close()
			return fail(proto.ErrTransfer, "seek remote: "+err.Error(), req.Host)
		}
	}

	sum := sha256.New()
	// Progress frames go out on the mux connection that asked (nil on the
	// legacy path: prog is nil and nothing is emitted).
	prog := xferProgress(ctx, proto.OpUpload, local, remote, srcInfo.Size())
	var reader io.Reader = src
	if prog != nil {
		prog(offset)
		reader = &progressReader{r: src, done: offset, emit: prog}
	}
	written, copyErr := io.Copy(io.MultiWriter(dst, sum), reader)
	written += offset
	closeErr := dst.Close()
	if prog != nil {
		prog(written)
	}
	if copyErr != nil {
		return fail(proto.ErrTransfer, "write remote: "+copyErr.Error(), req.Host)
	}
	if closeErr != nil {
		return fail(proto.ErrTransfer, "close remote: "+closeErr.Error(), req.Host)
	}
	if written != srcInfo.Size() {
		return fail(proto.ErrTransfer,
			fmt.Sprintf("short upload: wrote %d of %d bytes", written, srcInfo.Size()), req.Host)
	}
	if err := sc.Chmod(remote, mode); err != nil {
		return fail(proto.ErrTransfer, "chmod remote: "+err.Error(), req.Host)
	}

	want := hex.EncodeToString(sum.Sum(nil))
	if offset > 0 {
		// A resumed stream only hashed the remaining bytes; the response must
		// describe the whole file, which is also what Verify compares.
		full, herr := localSHA256(local)
		if herr != nil {
			return fail(proto.ErrTransfer, "hash local: "+herr.Error(), req.Host)
		}
		want = full
	}
	if req.Verify {
		got, err := remoteSHA256(sc, remote)
		if err != nil {
			return fail(proto.ErrTransfer, "verify remote: "+err.Error(), req.Host)
		}
		if got != want {
			return fail(proto.ErrTransfer,
				fmt.Sprintf("checksum mismatch: local %s remote %s", want, got), req.Host)
		}
	}

	resp := ok(proto.OpUpload, req.Host)
	resp.JumpPath = jumpPath
	resp.Local = local
	resp.Remote = remote
	resp.Bytes = written
	resp.Sha256 = want
	resp.Approval = approval
	return resp
}

// handleDownload is the download half of handleUpload's retry and resume
// behaviour.
func (s *Server) handleDownload(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	remote, err := cleanRemote(req.Remote)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}
	local, err := s.checkLocalPath(req.Local, s.config().Defaults.DownloadRoots, false)
	if err != nil {
		code, msg := codeOf(err)
		return fail(code, msg, req.Host)
	}
	if err := os.MkdirAll(parentDir(local), 0o755); err != nil {
		return fail(proto.ErrTransfer, "create local dir: "+err.Error(), req.Host)
	}

	approval, denied := s.gate(ctx, h, proto.Approval{
		Op: proto.OpDownload, Local: local, Remote: remote, Source: sourceFor(ctx, req),
	}, gateForce(req, false), sourceFor(ctx, req))
	if denied != nil {
		return *denied
	}

	return s.retryTransfer(ctx, func(resume bool) proto.Response {
		return s.handleDownloadOnce(ctx, req, h, local, remote, resume, approval)
	})
}

func (s *Server) handleDownloadOnce(ctx context.Context, req proto.Request, h *config.Host, local, remote string, resume bool, approval string) proto.Response {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()

	client, jumpPath, entry, err := s.acquire(ctx, h, false)
	if err != nil {
		return failErr(err, req.Host)
	}
	defer s.release(entry)

	sc, err := sftp.NewClient(client.Client)
	if err != nil {
		s.drop(entry)
		return fail(proto.ErrTransfer, "start sftp: "+err.Error(), req.Host)
	}
	defer sc.Close()

	remoteInfo, err := sc.Stat(remote)
	if err != nil {
		return fail(proto.ErrTransfer, "stat remote: "+err.Error(), req.Host)
	}
	if remoteInfo.IsDir() {
		return fail(proto.ErrUnsupported, "downloading directories is not supported (tar it first)", req.Host)
	}
	src, err := sc.Open(remote)
	if err != nil {
		return fail(proto.ErrTransfer, "open remote: "+err.Error(), req.Host)
	}
	defer src.Close()

	mode, err := parseMode(req.Mode, 0o644)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}

	var offset int64
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if resume {
		if lfi, statErr := os.Stat(local); statErr == nil && lfi.Size() > 0 && lfi.Size() < remoteInfo.Size() {
			if resumable(sc, remote, local, lfi.Size()) {
				offset = lfi.Size()
				flags = os.O_WRONLY | os.O_APPEND
			}
		}
	}
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			return fail(proto.ErrTransfer, "seek remote: "+err.Error(), req.Host)
		}
	}
	dst, err := os.OpenFile(local, flags, mode)
	if err != nil {
		return fail(proto.ErrTransfer, "open local: "+err.Error(), req.Host)
	}

	sum := sha256.New()
	prog := xferProgress(ctx, proto.OpDownload, local, remote, remoteInfo.Size())
	var reader io.Reader = src
	if prog != nil {
		prog(offset)
		reader = &progressReader{r: src, done: offset, emit: prog}
	}
	written, copyErr := io.Copy(io.MultiWriter(dst, sum), reader)
	written += offset
	closeErr := dst.Close()
	if prog != nil {
		prog(written)
	}
	if copyErr != nil {
		return fail(proto.ErrTransfer, "write local: "+copyErr.Error(), req.Host)
	}
	if closeErr != nil {
		return fail(proto.ErrTransfer, "close local: "+closeErr.Error(), req.Host)
	}
	if written != remoteInfo.Size() {
		return fail(proto.ErrTransfer,
			fmt.Sprintf("short download: wrote %d of %d bytes", written, remoteInfo.Size()), req.Host)
	}

	want := hex.EncodeToString(sum.Sum(nil))
	if offset > 0 {
		full, herr := localSHA256(local)
		if herr != nil {
			return fail(proto.ErrTransfer, "hash local: "+herr.Error(), req.Host)
		}
		want = full
	}
	if req.Verify {
		got, err := localSHA256(local)
		if err != nil {
			return fail(proto.ErrTransfer, "verify local: "+err.Error(), req.Host)
		}
		if got != want {
			return fail(proto.ErrTransfer,
				fmt.Sprintf("checksum mismatch: stream %s local %s", want, got), req.Host)
		}
	}

	resp := ok(proto.OpDownload, req.Host)
	resp.JumpPath = jumpPath
	resp.Local = local
	resp.Remote = remote
	resp.Bytes = written
	resp.Sha256 = want
	resp.Approval = approval
	return resp
}

func cleanRemote(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("remote path is required")
	}
	// Always absolute so the SFTP server's cwd cannot surprise us. Windows
	// style drive paths are left alone (only relevant for tests, real remotes
	// are POSIX).
	if !strings.HasPrefix(p, "/") && !isWindowsAbsPath(p) {
		p = "/" + p
	}
	return path.Clean(p), nil
}

func isWindowsAbsPath(p string) bool {
	if len(p) < 3 || p[1] != ':' {
		return false
	}
	c := p[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	return p[2] == '/' || p[2] == '\\'
}

func parseMode(s string, def os.FileMode) (os.FileMode, error) {
	if s == "" {
		return def, nil
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(s, "0o"), 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid mode %q (want octal like 0644)", s)
	}
	return os.FileMode(v), nil
}

func parentDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 {
		return "."
	}
	return p[:i]
}

// resumable reports whether the first size bytes of remote and local are
// identical, i.e. whether appending the rest of one to the other reproduces the
// file exactly. Both ends are hashed before a transfer continues, so a stale or
// foreign partial file restarts from zero instead of producing a corrupt
// result. Any error means "not resumable": a full re-send is always correct.
func resumable(sc *sftp.Client, remote, local string, size int64) bool {
	localSum, err := prefixSHA256File(local, size)
	if err != nil {
		return false
	}
	remoteSum, err := prefixSHA256Remote(sc, remote, size)
	if err != nil {
		return false
	}
	return localSum == remoteSum
}

// prefixSHA256File hashes the first size bytes of a local file.
func prefixSHA256File(p string, size int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, size); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// prefixSHA256Remote hashes the first size bytes of a remote file.
func prefixSHA256Remote(sc *sftp.Client, p string, size int64) (string, error) {
	f, err := sc.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, size); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func remoteSHA256(sc *sftp.Client, p string) (string, error) {
	f, err := sc.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func localSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
