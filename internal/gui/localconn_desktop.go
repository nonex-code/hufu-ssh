//go:build !js

package gui

// The desktop dials: the local IPC endpoint (unix socket / named pipe) and a
// paired server over TLS. Both run the hello with this window's name, so the
// daemon records its requests as source=gui on the local transport
// (opcap.SourceForLocal accepts "hufu-gui").

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/version"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// dialLocalMuxSession opens the mux session on the local IPC endpoint.
var dialLocalMuxSession = func(ctx context.Context, ep ipc.Endpoint) (*ipc.MuxSession, error) {
	return ipc.DialMuxAs(ctx, ep, wire.ClientInfo{Name: "hufu-gui", Version: version.Value})
}

// dialMuxTLS opens a mux session to a paired server: TLS 1.3, the pinned SPKI,
// the device certificate and the hello all happen inside ipc.DialMux.
var dialMuxTLS = func(ctx context.Context, addr string) (*ipc.MuxSession, error) {
	return ipc.DialMux(ctx, ipc.FromAddr(ipc.NetworkTLS+"://"+addr))
}
