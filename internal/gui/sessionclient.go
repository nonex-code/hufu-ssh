package gui

// The interactive shell of one tab, as a mux client of the server: the window
// no longer opens a PTY in its own process (agent.OpenSession) but asks the
// server with session_open, reads the output off the session.out stream and
// sends keystrokes with session_input. The PTY lives with the server, so a
// session can be re-attached (attach_session), its lease taken over
// (session_lease) and closing the window does not kill it.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// doLine sends one request line whose fields are not proto.Request fields:
// session_open carries cols/rows, session_input carries session/data,
// attach_session carries session/since_seq, and so on (the server reads them
// from the request line's top level, internal/daemon/sessions.go).
//
// It is the one seam onto internal/ipc's raw-line entry point and a package
// variable so a test can answer without a server.
var doLine = func(ctx context.Context, sess *ipc.MuxSession, line map[string]any) (proto.Response, error) {
	// TODO(#54): internal/ipc's DoLine (wire 7f6b9dc) is not merged into this
	// tree yet; until it is, session ops cannot carry their top-level fields.
	return proto.Response{}, errors.New("session ops need internal/ipc.DoLine (pending merge)")
}

// sessionShell is mygo's terminal.Options.Conn for one server session: it
// implements io.ReadWriteCloser plus the two optional capabilities the widget
// asks for (Resize and UseTheme).
type sessionShell struct {
	rc  *serverClient
	id  string
	ch  <-chan ipc.StreamChunk
	off func()

	mu     sync.Mutex
	buf    []byte
	closed bool
	reason string

	// inq is the ordered keystroke queue: Write queues and returns (the
	// terminal must never wait a round trip per key), one goroutine sends the
	// session_input requests in order.
	inq chan string
	// stopOnce ends the input goroutine exactly once.
	stopOnce sync.Once
	stop     chan struct{}
	done     atomic.Bool
}

// openSession starts a shell on host and attaches this connection to it:
//
//  1. session_open {host, cols, rows} — the PTY starts, this connection holds
//     the write lease;
//  2. OpenStream(session) — the stream key is the session id;
//  3. attach_session {session, since_seq: 0} — registers this reader and
//     replays the ring buffer, without which the shell's first screen (the
//     MOTD) would be lost.
func (a *App) openSession(ctx context.Context, rc *serverClient, host string, cols, rows int) (*sessionShell, error) {
	sess := rc.session()
	if sess == nil {
		return nil, errRemoteNotConnected
	}
	resp, err := doLine(ctx, sess, map[string]any{
		"op": "session_open", "host": host, "cols": cols, "rows": rows,
	})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, sessionOpError(resp.Error)
	}
	id := resp.Session
	if id == "" {
		return nil, errors.New("session_open answered no session id")
	}
	ch, off := sess.OpenStream(id)
	att, err := doLine(ctx, sess, map[string]any{"op": "attach_session", "session": id, "since_seq": 0})
	if err != nil {
		off()
		a.closeSessionOnServer(sess, id)
		return nil, err
	}
	if att.Error != nil {
		off()
		a.closeSessionOnServer(sess, id)
		return nil, sessionOpError(att.Error)
	}
	sh := &sessionShell{
		rc:   rc,
		id:   id,
		ch:   ch,
		off:  off,
		inq:  make(chan string, 256),
		stop: make(chan struct{}),
	}
	go sh.pumpInput()
	return sh, nil
}

// closeSessionOnServer drops a session this window opened but could not attach
// to, so the PTY is not left running for nobody.
func (a *App) closeSessionOnServer(sess *ipc.MuxSession, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	_, _ = doLine(ctx, sess, map[string]any{"op": "session_close", "session": id})
}

// sessionOpError turns one failed session op into a Go error: the host-key
// failures are rebuilt into the two types the fingerprint dialogs take (G7
// gives them a structured payload; on this tree the code and the server's
// fixed wording carry them), and the rest keep the server's message.
func sessionOpError(e *proto.Error) error {
	if e == nil {
		return nil
	}
	if err := hostKeyErrorFrom(e); err != nil {
		return err
	}
	return &remoteOpError{resp: proto.Response{Error: e}}
}

// pumpInput sends the queued keystrokes in order. One request per Write; a
// failed request only ends the loop (the session is gone anyway).
func (s *sessionShell) pumpInput() {
	for {
		select {
		case <-s.stop:
			return
		case data := <-s.inq:
			sess := s.rc.session()
			if sess == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
			_, _ = doLine(ctx, sess, map[string]any{"op": "session_input", "session": s.id, "data": data})
			cancel()
		}
	}
}

// Read hands the session's output to the terminal: the stream carries base64
// in a JSON string (session.out) and ends with session.closed.
func (s *sessionShell) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.buf) > 0 {
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			s.mu.Unlock()
			return n, nil
		}
		s.mu.Unlock()

		chunk, ok := <-s.ch
		if !ok {
			return 0, io.EOF
		}
		switch chunk.Stream {
		case wire.StreamSessionOut:
			data, err := decodeSessionOut(chunk.Data)
			if err != nil || len(data) == 0 {
				continue
			}
			// chunk.Gap > 0 means the stream dropped chunks while the reader
			// was behind: the screen has a hole (the plan's note on Gap).
			// Reattaching with attach_session{since_seq} would replay it; the
			// window tolerates the hole for now, as the terminal already did.
			s.mu.Lock()
			s.buf = data
			s.mu.Unlock()
		case wire.StreamSessionClosed:
			s.mu.Lock()
			s.reason = chunk.Reason
			s.mu.Unlock()
			if s.off != nil {
				s.off()
			}
			return 0, io.EOF
		}
	}
}

// decodeSessionOut unpacks one session.out chunk: the payload is base64 in a
// JSON string (internal/daemon/sessions.go: outFrame).
func decodeSessionOut(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var b64 string
	if err := json.Unmarshal(raw, &b64); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(b64)
}

// Write queues keystrokes for the session and returns at once: a terminal must
// never block the human's typing on a round trip per key.
//
// The text travels as a JSON string, so binary pastes (bytes that are not
// UTF-8) do not survive — the same limitation the op's contract has.
func (s *sessionShell) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.done.Load() {
		return 0, io.EOF
	}
	select {
	case s.inq <- string(p):
		return len(p), nil
	case <-s.stop:
		return 0, io.EOF
	}
}

// Resize tells the server the terminal's new size (session_resize), awaiting
// the answer.
func (s *sessionShell) Resize(cols, rows int) error {
	sess := s.rc.session()
	if sess == nil {
		return errRemoteNotConnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := doLine(ctx, sess, map[string]any{
		"op": "session_resize", "session": s.id, "cols": cols, "rows": rows,
	})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Message)
	}
	return nil
}

// UseTheme is the terminal's colour theme: the colours are the window's own
// (client-side), nothing travels to the server.
func (s *sessionShell) UseTheme(*terminal.Theme) error { return nil }

// Close ends the session on the server (session_close kills the PTY and writes
// the audit row) and stops the local pumps.
func (s *sessionShell) Close() error {
	s.stopOnce.Do(func() {
		s.done.Store(true)
		close(s.stop)
	})
	if s.off != nil {
		s.off()
	}
	sess := s.rc.session()
	if sess == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := doLine(ctx, sess, map[string]any{"op": "session_close", "session": s.id})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return fmt.Errorf("%s", resp.Error.Message)
	}
	return nil
}

// SessionID is the server-side id of this shell (audit rows and re-attaching
// name it).
func (s *sessionShell) SessionID() string { return s.id }

// ExitReason is why the session ended ("exited" or "killed"), known once Read
// returned io.EOF.
func (s *sessionShell) ExitReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}
