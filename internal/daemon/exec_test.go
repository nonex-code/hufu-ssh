package daemon

import (
	"errors"
	"net"
	"testing"
)

// TestIsConnError pins the classification the reconnect path rides on: an error
// the transport produced when its socket died is a connection error (drop and
// redial), and a remote command's own failure is not (report it, do not run it
// twice). The mux teardown answer — a channel open that was in flight when the
// transport died — is one of them: without it a request that landed on a
// connection dying under it came back as remote_failed instead of reconnecting
// (issue #16).
func TestIsConnError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		// The mux's answer to an open whose channel queue it closed as the
		// transport died: x/crypto/ssh prints the message's type, which is
		// "<nil>" for that closed queue, so both shapes are seen.
		{"mux teardown, closed queue", errors.New("ssh: unexpected packet in response to channel open: <nil>"), true},
		{"mux teardown, typed message", errors.New("ssh: unexpected packet in response to channel open: *ssh.channelOpenConfirmMsg"), true},
		{"mux teardown, other case", errors.New("SSH: Unexpected packet in response to channel open: <nil>"), true},

		// Every connection error the list already knew stays one.
		{"closed socket", errors.New("read tcp 127.0.0.1:51234->127.0.0.1:22: use of closed network connection"), true},
		{"connection reset", errors.New("read tcp 127.0.0.1:51234->127.0.0.1:22: connection reset by peer"), true},
		{"broken pipe", errors.New("write tcp 127.0.0.1:51234->127.0.0.1:22: write: broken pipe"), true},
		{"connection refused", errors.New("dial tcp 127.0.0.1:22: connect: connection refused"), true},
		{"eof", errors.New("EOF"), true},
		{"ssh disconnect", errors.New("ssh: disconnect, reason 11: disconnected by the user"), true},
		{"handshake failed", errors.New("ssh: handshake failed: ssh: unable to authenticate"), true},
		{"transport", errors.New("ssh: transport closed"), true},
		{"no route to host", errors.New("dial tcp 10.0.0.1:22: connect: no route to host"), true},
		{"network unreachable", errors.New("dial tcp 10.0.0.1:22: connect: network is unreachable"), true},
		{"net error", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("i/o timeout")}, true},

		// What must stay a remote failure: a command that ran, or a server
		// that answered on a socket that is still there.
		{"non-zero exit", errors.New("Process exited with status 3"), false},
		{"command not found", errors.New("bash: line 1: nosuch: command not found"), false},
		{"rejected channel", errors.New("ssh: rejected: administratively prohibited (open failed)"), false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		if got := isConnError(tt.err); got != tt.want {
			t.Errorf("%s: isConnError(%v) = %v, want %v", tt.name, tt.err, got, tt.want)
		}
	}
}
