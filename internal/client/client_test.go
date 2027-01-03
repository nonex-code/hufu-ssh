package client

import (
	"fmt"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A server that answered and refused our protocol version is "unsupported"
// (exit 1), not "the daemon is unavailable" (exit 6). A refusal to
// authenticate stays auth_failed (exit 2). W8-K1.
func TestTransportErrorCodeMapping(t *testing.T) {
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
		if got := transportErrorCode(tc.err); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
		resp := proto.Response{Error: &proto.Error{Code: transportErrorCode(tc.err)}}
		if got := resp.ExitCodeFor(); got != tc.exit {
			t.Errorf("%s: exit = %d, want %d", tc.name, got, tc.exit)
		}
	}
}
