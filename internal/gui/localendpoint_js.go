//go:build js

package gui

import "github.com/nonex-code/hufu-ssh/internal/ipc"

// localDefaultEndpoint in a browser: there is no local IPC endpoint (the
// transport is the WebSocket to the web gateway that served the page, so
// dialLocalMuxSession ignores the endpoint). The placeholder keeps the "local"
// server entry a real connection — an empty Addr would leave the window on the
// always-connected placeholder connection instead of dialing.
func localDefaultEndpoint() (ipc.Endpoint, error) {
	return ipc.Endpoint{Network: "web", Addr: "web"}, nil
}
