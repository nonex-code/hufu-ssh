package gui

import (
	"context"
	"errors"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/onagent"
	"github.com/nonex-code/hufu-ssh/internal/version"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// This file is the local half of the connection layer: the window as a mux
// client of this machine's server (the local IPC endpoint). The other two ways
// the window reaches a server — a paired one over TLS (serverclient.go) and one
// started on demand when nothing answers locally (onagent.Ensure, below) —
// speak the very same frames and the same op table.

// dialLocalMuxSession opens the mux session on the local IPC endpoint. It is
// the one place a local session is opened, and a package variable so a test
// can hand in a session without a socket.
//
// The hello names this window: the daemon reads hello.client.name on the local
// transport to record the window's requests as source=gui
// (opcap.SourceForLocal; "hufu-gui" and "hufu-gui/…" are accepted).
var dialLocalMuxSession = func(ctx context.Context, ep ipc.Endpoint) (*ipc.MuxSession, error) {
	return ipc.DialMuxAs(ctx, ep, wire.ClientInfo{Name: "hufu-gui", Version: version.Value})
}

// dialMuxTLS opens a mux session to a paired server: TLS 1.3, the pinned SPKI,
// the device certificate and the hello all happen inside ipc.DialMux.
var dialMuxTLS = func(ctx context.Context, addr string) (*ipc.MuxSession, error) {
	return ipc.DialMux(ctx, ipc.FromAddr(ipc.NetworkTLS+"://"+addr))
}

// dialLocalMux dials this machine's server on ep, starting one when nothing is
// listening there. That is the third of the three ways the window reaches a
// server (user constraint 1): a local server already running, a local server
// started on demand with the same binary (`hufu-ssh agent --auto`, through
// onagent.Ensure), or a paired remote one — all of them one mux protocol.
func dialLocalMux(ctx context.Context, ep ipc.Endpoint, a *App) (*ipc.MuxSession, error) {
	if ep.Addr == "" {
		return nil, errors.New("no local endpoint configured")
	}
	sess, err := dialLocalMuxSession(ctx, ep)
	if err == nil {
		return sess, nil
	}
	if !errors.Is(err, ipc.ErrNoDaemon) {
		// The server answered and refused us (or the endpoint is unusable on
		// this platform): starting another one cannot help.
		return nil, err
	}
	vaultPath := ""
	if a != nil {
		vaultPath = a.opts.VaultPath
	}
	if err := ensureLocalServer(ctx, ep, vaultPath); err != nil {
		return nil, err
	}
	return dialLocalMuxSession(ctx, ep)
}

// ensureLocalServer starts the server when the endpoint has no listener. The
// lock file onagent takes keeps two windows from opening two unlock prompts.
//
// TODO(G6): the spawned `agent --auto` still opens its own unlock window on
// this tree; with `server embedded --no-unlock` and `unlock create:true` (the
// server-side follow-up) the window's own unlock screen is the only one.
func ensureLocalServer(ctx context.Context, ep ipc.Endpoint, vaultPath string) error {
	if onagent.Listening(ctx, ep) {
		return nil
	}
	return onagent.Ensure(ctx, onagent.Options{VaultPath: vaultPath, Endpoint: ep})
}

// localClient is the window's connection to this machine's server. It exists
// whether or not that server is listed in the picker: the unlock screen always
// talks to it, and the local registry entry (when the window has one) is this
// very connection.
func (a *App) localClient() *serverClient {
	if a.local == nil {
		a.local = newLocalConn(a.opts.Endpoint)
	}
	return a.local
}

// connectLocal dials this machine's server off the main thread (the unlock
// screen, a retry on the band, startup). It mirrors connectRemote: the dial and
// the hello are internal/ipc's, and what comes back lands in the connection the
// picker, the band and the capability gates read.
func (a *App) connectLocal(rc *serverClient) {
	if st := rc.State(); st == ConnConnected || st == ConnLocked || st == ConnReconnecting {
		return
	}
	rc.set(ConnReconnecting, "", nil, "", false)
	a.invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteDialTimeout)
		defer cancel()
		err := rc.Connect(ctx, a)
		a.onMain(func() {
			if err == nil {
				// A locked vault stays locked: the band offers the
				// passphrase row, the same as for a paired server.
				a.invalidate()
			}
			a.invalidate()
		})
	}()
}
