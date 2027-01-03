package main

import (
	"fmt"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A server that answered and refused our protocol version is "unsupported"
// (exit 1), not daemon_unavailable (exit 6); a refusal to authenticate stays
// auth_failed (exit 2); a dial that reached nobody stays daemon_unavailable.
// W8-K1.
func TestDaemonUnreachableMapsVersionAndAuth(t *testing.T) {
	ep := ipc.FromAddr("unix:/tmp/hufu-test-never-exists.sock")
	cases := []struct {
		name string
		err  error
		want string
		exit int
	}{
		{"version mismatch", fmt.Errorf("unsupported: server needs proto >= 2 (%w)", ipc.ErrVersionMismatch), proto.ErrUnsupported, proto.ExitUsage},
		{"auth failed", fmt.Errorf("%w: device certificate is not in the ledger", ipc.ErrAuthFailed), proto.ErrAuth, proto.ExitConnect},
		{"no daemon", fmt.Errorf("%w: dial unix: no such file", ipc.ErrNoDaemon), proto.ErrDaemonDown, proto.ExitDaemon},
	}
	for _, tc := range cases {
		resp := daemonUnreachable(ep, proto.Request{Op: proto.OpHosts, Host: "web1"}, tc.err)
		if resp.OK || resp.Error == nil || resp.Error.Code != tc.want {
			t.Errorf("%s: resp = %+v, want code %s", tc.name, resp, tc.want)
			continue
		}
		if got := resp.ExitCodeFor(); got != tc.exit {
			t.Errorf("%s: exit = %d, want %d", tc.name, got, tc.exit)
		}
		if resp.Action != proto.OpHosts || resp.Host != "web1" {
			t.Errorf("%s: action/host = %q/%q, want hosts/web1", tc.name, resp.Action, resp.Host)
		}
	}
}
