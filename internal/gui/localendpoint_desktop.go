//go:build !js

package gui

import "github.com/nonex-code/hufu-ssh/internal/ipc"

// localDefaultEndpoint is the endpoint the window uses when none was given:
// this machine's local IPC endpoint.
func localDefaultEndpoint() (ipc.Endpoint, error) { return ipc.Default() }
