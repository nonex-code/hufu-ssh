package gui

// The remote file browser and the tunnel handles of one tab, as mux ops of the
// server: the fs_* family (carried by the tab's session — the SFTP channel
// rides the shell's own connection, so there is no second login), the host-keyed
// upload/download with their xfer progress stream, and forward_start/stop.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// fsClient is the remote file browser of one tab. Its method set is the one
// the file panel and the transfer queue call, so nothing in the views moved.
type fsClient struct {
	rc   *serverClient
	host string
	sid  string
}

// newFsClient binds one file browser to a server session.
func newFsClient(rc *serverClient, host, sid string) *fsClient {
	return &fsClient{rc: rc, host: host, sid: sid}
}

// Home is the directory the pane opens at: the server's fs_home, which is the
// host's workdir when the catalogue names one, else the SFTP channel's working
// directory (the login home), else "/".
//
// Without a session (or when the op fails) it falls back to the catalogue's
// workdir and then "/", so the pane still opens somewhere sensible.
func (f *fsClient) Home() string {
	if f != nil && f.rc != nil && f.sid != "" {
		if h := f.fsHome(); h != "" {
			return h
		}
	}
	if f != nil && f.rc != nil {
		if cfg := f.rc.Config(); cfg != nil {
			if h := cfg.Hosts[f.host]; h != nil && strings.TrimSpace(h.Workdir) != "" {
				return strings.TrimSpace(h.Workdir)
			}
		}
	}
	return "/"
}

// fsHome asks the server for the directory the panel opens at (fs_home).
func (f *fsClient) fsHome() string {
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := f.fsCall(ctx, "fs_home", nil)
	if err != nil {
		return ""
	}
	var doc struct {
		Home string `json:"home"`
	}
	if len(resp.Data) == 0 {
		return ""
	}
	if err := json.Unmarshal(resp.Data, &doc); err != nil {
		return ""
	}
	return strings.TrimSpace(doc.Home)
}

// fsCall sends one fs_* op with its JSON arguments (proto.Request.Args). The
// session is filled in here: every fs_* op keys on the session.
func (f *fsClient) fsCall(ctx context.Context, op string, args map[string]any) (proto.Response, error) {
	if f == nil || f.rc == nil {
		return proto.Response{}, errRemoteNotConnected
	}
	if args == nil {
		args = map[string]any{}
	}
	args["session"] = f.sid
	raw, err := json.Marshal(args)
	if err != nil {
		return proto.Response{}, err
	}
	resp, err := f.rc.Do(ctx, proto.Request{Op: op, Args: raw})
	if err != nil {
		return proto.Response{}, err
	}
	if resp.Error != nil {
		return proto.Response{}, errors.New(resp.Error.Message)
	}
	return resp, nil
}

// fileEntryOf turns the protocol's FSFile into the entry the pane draws.
func fileEntryOf(f proto.FSFile) agent.FileEntry {
	e := agent.FileEntry{
		Name: f.Name, Path: f.Path, Dir: f.IsDir, Size: f.Size, Mode: f.Mode, Link: f.IsLink,
	}
	if f.ModTime != "" {
		if t, err := time.Parse(time.RFC3339, f.ModTime); err == nil {
			e.ModTime = t
		}
	}
	return e
}

// List is one directory of the session's SFTP channel (fs_list).
func (f *fsClient) List(dir string) ([]agent.FileEntry, error) {
	resp, err := f.fsCall(context.Background(), "fs_list", map[string]any{"path": dir})
	if err != nil {
		return nil, err
	}
	out := make([]agent.FileEntry, 0, len(resp.Files))
	for _, fe := range resp.Files {
		out = append(out, fileEntryOf(fe))
	}
	return out, nil
}

// Mkdir makes one directory (fs_mkdir).
func (f *fsClient) Mkdir(p string) error {
	_, err := f.fsCall(context.Background(), "fs_mkdir", map[string]any{"path": p})
	return err
}

// Rename renames one entry (fs_rename).
func (f *fsClient) Rename(from, to string) error {
	_, err := f.fsCall(context.Background(), "fs_rename", map[string]any{"from": from, "to": to})
	return err
}

// Remove removes one entry, or a whole tree when recursive (fs_rm).
func (f *fsClient) Remove(p string, recursive bool) error {
	_, err := f.fsCall(context.Background(), "fs_rm", map[string]any{"path": p, "recursive": recursive})
	return err
}

// Close ends the browser. Nothing is held on this side: the SFTP channel is
// opened per request on the server and rides the tab's session, which closes
// with the tab.
func (f *fsClient) Close() error { return nil }

// Upload copies one local file to the remote path. The op is the host-keyed
// upload (exec capability, its own approval gate on the server); progress
// arrives on the request's xfer stream.
func (f *fsClient) Upload(ctx context.Context, local, remote string, opts agent.Transfer) (int64, error) {
	resp, err := f.transfer(ctx, proto.Request{Op: proto.OpUpload, Host: f.host, Local: local, Remote: remote}, opts)
	if err != nil {
		return 0, err
	}
	return resp.Bytes, nil
}

// Download copies one remote file to the local path (the host-keyed download
// op, with the same xfer progress stream).
func (f *fsClient) Download(ctx context.Context, remote, local string, opts agent.Transfer) (int64, error) {
	resp, err := f.transfer(ctx, proto.Request{Op: proto.OpDownload, Host: f.host, Local: local, Remote: remote}, opts)
	if err != nil {
		return 0, err
	}
	return resp.Bytes, nil
}

// UploadDir copies a local directory tree into the session's remote directory
// (upload_dir). The op answers the file and byte counts at once; the progress
// callback is told the final size so the bar lands at 100%.
func (f *fsClient) UploadDir(ctx context.Context, localDir, remoteDir string, opts agent.Transfer) (int64, int64, error) {
	resp, err := f.fsCall(ctx, "upload_dir", map[string]any{"local": localDir, "path": remoteDir})
	if err != nil {
		return 0, 0, err
	}
	files, bytes := dirCounts(resp)
	if opts.Progress != nil && bytes > 0 {
		opts.Progress(bytes, bytes)
	}
	return files, bytes, nil
}

// DownloadDir copies a remote directory tree to a local directory (download_dir).
func (f *fsClient) DownloadDir(ctx context.Context, remoteDir, localDir string, opts agent.Transfer) (int64, int64, error) {
	resp, err := f.fsCall(ctx, "download_dir", map[string]any{"local": localDir, "path": remoteDir})
	if err != nil {
		return 0, 0, err
	}
	files, bytes := dirCounts(resp)
	if opts.Progress != nil && bytes > 0 {
		opts.Progress(bytes, bytes)
	}
	return files, bytes, nil
}

// dirCounts reads the {"files":N,"bytes":M} document upload_dir / download_dir
// answer with.
func dirCounts(resp proto.Response) (files, bytes int64) {
	if len(resp.Data) == 0 {
		return 0, resp.Bytes
	}
	var doc struct {
		Files int64 `json:"files"`
		Bytes int64 `json:"bytes"`
	}
	if err := json.Unmarshal(resp.Data, &doc); err != nil {
		return 0, resp.Bytes
	}
	return doc.Files, doc.Bytes
}

// remoteDoID is the DoID seam: a transfer's progress frames carry the request
// id, so the id has to be picked before the request goes out.
var remoteDoID = func(ctx context.Context, sess *ipc.MuxSession, id string, req proto.Request) (proto.Response, error) {
	return sess.DoID(ctx, id, req)
}

// transfer runs one host-keyed transfer with its xfer progress stream
// (wire.StreamXfer, {"op","done","total","local","remote"}).
func (f *fsClient) transfer(ctx context.Context, req proto.Request, opts agent.Transfer) (proto.Response, error) {
	if f == nil || f.rc == nil {
		return proto.Response{}, errRemoteNotConnected
	}
	sess := f.rc.session()
	if sess == nil {
		return proto.Response{}, errRemoteNotConnected
	}
	id := sess.NextID()
	ch, off := sess.OpenStream(id)
	defer off()
	stop := make(chan struct{})
	defer close(stop)
	if opts.Progress != nil {
		go func() {
			for {
				select {
				case <-stop:
					return
				case chunk, ok := <-ch:
					if !ok {
						return
					}
					if chunk.Stream != wire.StreamXfer {
						continue
					}
					var p struct {
						Done  int64 `json:"done"`
						Total int64 `json:"total"`
					}
					if json.Unmarshal(chunk.Data, &p) == nil {
						opts.Progress(p.Done, p.Total)
					}
				}
			}
		}()
	}
	resp, err := remoteDoID(ctx, sess, id, req)
	if err != nil {
		return proto.Response{}, err
	}
	if resp.Error != nil {
		if hk := hostKeyErrorFrom(resp.Error); hk != nil {
			return proto.Response{}, hk
		}
		return proto.Response{}, errors.New(resp.Error.Message)
	}
	return resp, nil
}

// openFiles is the remote file browser of one tab: the fs_* ops ride the tab's
// session (its SFTP channel), so the pane needs the shell to be up.
func (a *App) openFiles(ctx context.Context, tb *terminalTab) (*fsClient, error) {
	rc := a.client()
	if rc == nil {
		return nil, errNotReady()
	}
	if tb == nil || tb.shell == nil {
		return nil, errors.New(tr("会话尚未就绪"))
	}
	return newFsClient(rc, tb.host, tb.shell.SessionID()), nil
}

// --- tunnels ------------------------------------------------------------------------------------------------------

// forwardHandle is one live tunnel on the server (forward_start), with the
// methods the tunnel pane calls. The listener lives on the server machine and
// its credentials stay there.
type forwardHandle struct {
	rc     *serverClient
	id     string
	host   string
	kind   string
	listen string
	target string

	once sync.Once
	err  error
}

func (f *forwardHandle) Kind() string   { return f.kind }
func (f *forwardHandle) Listen() string { return f.listen }
func (f *forwardHandle) Target() string { return f.target }
func (f *forwardHandle) ID() string     { return f.id }

// Close stops the tunnel on the server (forward_stop). Stopping is idempotent
// there, so a tunnel that already went away is not an error.
func (f *forwardHandle) Close() error {
	f.once.Do(func() {
		if f.rc == nil || f.id == "" {
			return
		}
		raw, err := json.Marshal(map[string]any{"forward_id": f.id})
		if err != nil {
			f.err = err
			return
		}
		resp, derr := f.rc.DoTimeout(proto.Request{Op: "forward_stop", Args: raw})
		if derr != nil {
			f.err = derr
			return
		}
		if resp.Error != nil {
			f.err = errors.New(resp.Error.Message)
		}
	})
	return f.err
}

// openForward starts one tunnel on the server (forward_start) and answers the
// handle the pane keeps.
func (a *App) openForward(ctx context.Context, host, kind, listen, target string) (*forwardHandle, error) {
	rc := a.client()
	if rc == nil {
		return nil, errNotReady()
	}
	raw, err := json.Marshal(map[string]any{
		"host": host, "kind": kind, "listen": listen, "target": target,
	})
	if err != nil {
		return nil, err
	}
	resp, err := rc.Do(ctx, proto.Request{Op: "forward_start", Args: raw})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		if hk := hostKeyErrorFrom(resp.Error); hk != nil {
			return nil, hk
		}
		return nil, &remoteOpError{resp: resp}
	}
	info := proto.ForwardInfo{Host: host, Kind: kind, Listen: listen, Target: target, ID: resp.ForwardID}
	if len(resp.Forwards) > 0 {
		info = resp.Forwards[0]
		if info.ID == "" {
			info.ID = resp.ForwardID
		}
	}
	return &forwardHandle{
		rc: rc, id: info.ID, host: info.Host, kind: info.Kind, listen: info.Listen, target: info.Target,
	}, nil
}
