package main

import (
	"time"

	"github.com/nonex-code/hufu-ssh/internal/pairing"
)

// The client side of the pairing flow lives in internal/pairing (client.go),
// so that the window's 服务端 page redeems a pairing URL through the same code
// as "hufu-ssh connect". What stays here is the CLI's own JSON shape and the
// coded error the exit-code table reads.

// pairError is the pairing client's coded error, under the name the CLI has
// always used for it (paircli.go's pairErrCode, paircmd.go's refusals).
type pairError = pairing.Error

// pairFragment returns the secret fragment of a pairing URL (the part after
// '#').
func pairFragment(raw string) string { return pairing.PairFragment(raw) }

// connectOut is the JSON answer of "hufu-ssh connect".
type connectOut struct {
	OK     bool `json:"ok"`
	Server struct {
		Addr string `json:"addr"`
		Pin  string `json:"pin"`
		ID   string `json:"id,omitempty"`
	} `json:"server"`
	Device struct {
		ID   string `json:"id"`
		Name string `json:"name,omitempty"`
	} `json:"device"`
	Saved struct {
		DeviceKey string `json:"device_key"`
		Servers   string `json:"servers_file"`
	} `json:"saved"`
}

// runConnect redeems a pairing URL: it pins the server by the fingerprint in
// the URL, sends the pair request with a freshly generated device key, and on
// success writes device.key (0600) and servers.json (0600) into dir. It is the
// thin CLI wrapper over pairing.PairClient: the pairing itself and its files
// are the pairing package's, only the JSON answer is the CLI's.
func runConnect(dir, rawURL, deviceName string, now time.Time) (connectOut, error) {
	var out connectOut
	srv, err := pairing.PairClient(dir, rawURL, deviceName, now)
	if err != nil {
		return out, err
	}
	out.OK = true
	out.Server.Addr = srv.Addr
	out.Server.Pin = srv.Pin
	out.Server.ID = srv.ServerID
	out.Device.ID = srv.DeviceID
	out.Device.Name = srv.DeviceName
	out.Saved.DeviceKey = pairing.DeviceKeyPath(dir)
	out.Saved.Servers = pairing.ServersPath(dir)
	return out, nil
}
