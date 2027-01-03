//go:build js

package ipc

import (
	"context"
	"net"
)

// defaultNetwork is the name this build reports for an address that does not
// say otherwise. A browser never dials a local endpoint (there is none), so
// the value only keeps FromAddr and Endpoint.String() well-formed.
const defaultNetwork = "unix"

// defaultEndpoint refuses: a browser (GOOS=js) has no local IPC endpoint. It
// must not ask the runtime for one either — os.Getuid and os.TempDir are not
// available in a browser, and the unix implementation's os.Getuid() panics
// there before a single request is made.
func defaultEndpoint() (Endpoint, error) {
	return Endpoint{}, ErrNoLocalEndpoint
}

// listen refuses for the same reason: nothing in a browser can bind a local
// unix socket or named pipe.
func listen(Endpoint) (net.Listener, error) {
	return nil, ErrNoLocalEndpoint
}

// dial refuses instead of handing the call to net.Dial, which has no sockets
// in a browser: the browser's mux connection goes through the web gateway
// (internal/webgate), not a local endpoint.
func dial(context.Context, Endpoint) (net.Conn, error) {
	return nil, ErrNoLocalEndpoint
}
