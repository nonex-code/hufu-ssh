package daemon

import (
	"time"
)

// startConnKeepAlive probes a long-lived human connection. The pool has its own
// keepalive; shells, SFTP panes and tunnels dial outside the pool and need the
// same protection against a silently dropped transport.
func (s *Server) startConnKeepAlive(c *conn, host string, d time.Duration) {
	if s == nil || c == nil || d <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for range t.C {
			if _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				if s.log != nil {
					s.log.Printf("keepalive failed for %s: %v; the connection is dead", host, err)
				}
				return
			}
		}
	}()
}
