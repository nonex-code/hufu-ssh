package daemon

import (
	"time"
)

// keepAliveConfirmWait is the pause before a failed probe is repeated. A single
// lost keepalive can be a busy server or a moment of network loss; two in a row
// mean the transport is gone.
const keepAliveConfirmWait = 3 * time.Second

// startConnKeepAlive probes a long-lived human connection. The pool has its own
// keepalive; shells, SFTP panes and tunnels dial outside the pool and need the
// same protection against a silently dropped transport.
//
// A probe that fails twice closes the connection. Logging it and carrying on
// would leave a half-open shell sitting in the window as "connected" forever:
// reads on a dead TCP socket block instead of erroring, so the probe is the only
// thing that can tell the session it is over.
func (s *Server) startConnKeepAlive(c *conn, host string, d time.Duration) {
	if s == nil || c == nil || d <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for range t.C {
			if _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); err == nil {
				continue
			}
			// Confirm before acting: closing a live session on one dropped
			// packet would be worse than the half-open connection.
			select {
			case <-time.After(keepAliveConfirmWait):
			case <-s.closed:
				return
			}
			if _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); err == nil {
				continue
			}
			if s.log != nil {
				s.log.Printf("keepalive failed for %s: the connection is dead, closing it", host)
			}
			_ = c.Close()
			return
		}
	}()
}
