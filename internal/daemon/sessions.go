package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// sessionRingCap is how many bytes of output a session keeps for replay: an
// attaching client that asks for a since_seq older than what is retained is
// told truncated and starts from the oldest byte still kept (design #134/#368).
const sessionRingCap = 256 << 10

// sessionIdleTimeout is how long a session with nobody attached survives.
const sessionIdleTimeout = 10 * time.Minute

// ptySession is the part of *Shell the registry uses; a test can hand in a
// fake instead of opening a real SSH channel.
type ptySession interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
}

// sessionOut is one attached reader of a session: the connection plus the sub
// id its stream frames are addressed by (the session id).
type sessionOut struct {
	mc *muxConn
}

// session is one interactive shell the server holds (design #113/#368). The
// PTY lives here; the client only receives bytes. Output is buffered in a
// ring so a reconnect can catch up by sequence number (bytes seen so far).
type session struct {
	id    string
	host  string
	pty   ptySession
	srv   *Server
	mu    sync.Mutex
	ring  []byte
	base  int64 // byte offset of ring[0]
	total int64 // bytes produced so far (the stream seq)
	// writer is the connection id that holds the write lease. Empty means the
	// lease is still with the opener (set at open).
	writer   string
	outs     map[string]*sessionOut // conn id -> reader
	closed   bool
	lastSeen time.Time
	reason   string
}

type sessionStore struct {
	mu    sync.Mutex
	items map[string]*session
}

func newSessionStore() *sessionStore { return &sessionStore{items: map[string]*session{}} }

func (st *sessionStore) add(s *session) {
	st.mu.Lock()
	st.items[s.id] = s
	st.mu.Unlock()
}

func (st *sessionStore) get(id string) *session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.items[id]
}

func (st *sessionStore) remove(id string) {
	st.mu.Lock()
	delete(st.items, id)
	st.mu.Unlock()
}

// appendOut records output in the ring and fan-outs a session.out frame with
// the new byte offset as seq. Bytes never go to the audit trail.
func (se *session) appendOut(p []byte) {
	if len(p) == 0 {
		return
	}
	se.mu.Lock()
	if se.closed {
		se.mu.Unlock()
		return
	}
	if len(p) >= sessionRingCap {
		se.base += int64(len(se.ring) + len(p) - sessionRingCap)
		se.ring = append([]byte(nil), p[len(p)-sessionRingCap:]...)
		se.base = se.total + int64(len(p)) - int64(len(se.ring))
	} else {
		se.ring = append(se.ring, p...)
		if len(se.ring) > sessionRingCap {
			drop := len(se.ring) - sessionRingCap
			se.base += int64(drop)
			se.ring = append([]byte(nil), se.ring[drop:]...)
		}
	}
	se.total += int64(len(p))
	seq := se.total
	outs := make([]*sessionOut, 0, len(se.outs))
	for _, o := range se.outs {
		outs = append(outs, o)
	}
	se.mu.Unlock()

	data, _ := json.Marshal(base64.StdEncoding.EncodeToString(p))
	frame := &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: se.id, Stream: wire.StreamSessionOut, Seq: seq, Data: data,
	}}
	for _, o := range outs {
		if !o.mc.sink(frame) {
			se.detach(o.mc.id)
		}
	}
}

// pump reads the PTY until it ends, then closes the session with a reason.
func (se *session) pump() {
	buf := make([]byte, 32<<10)
	for {
		n, err := se.pty.Read(buf)
		if n > 0 {
			se.appendOut(append([]byte(nil), buf[:n]...))
		}
		if err != nil {
			reason := "exited"
			if err != io.EOF {
				reason = "exited"
			}
			se.finish(reason)
			return
		}
	}
}

// finish closes the session once: a session.closed stream frame goes to every
// attached reader, the sessions topic gets the state, and the id is dropped.
func (se *session) finish(reason string) {
	se.mu.Lock()
	if se.closed {
		se.mu.Unlock()
		return
	}
	se.closed = true
	se.reason = reason
	outs := make([]*sessionOut, 0, len(se.outs))
	for _, o := range se.outs {
		outs = append(outs, o)
	}
	se.outs = map[string]*sessionOut{}
	se.mu.Unlock()

	frame := &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: se.id, Stream: wire.StreamSessionClosed, Seq: se.total, Reason: reason,
	}}
	for _, o := range outs {
		o.mc.sink(frame)
	}
	if se.srv != nil {
		se.srv.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.state", "session": se.id, "host": se.host, "state": "closed", "reason": reason,
		})
		se.srv.sessions.remove(se.id)
	}
	_ = se.pty.Close()
}

func (se *session) attach(mc *muxConn, since int64) {
	se.mu.Lock()
	se.outs[mc.id] = &sessionOut{mc: mc}
	se.lastSeen = time.Now()
	truncated := since < se.base && since > 0
	from := since
	if from < se.base {
		from = se.base
	}
	var replay []byte
	if from < se.total {
		start := int(from - se.base)
		if start < 0 {
			start = 0
		}
		if start < len(se.ring) {
			replay = append([]byte(nil), se.ring[start:]...)
		}
	}
	seq := se.total
	se.mu.Unlock()

	if len(replay) > 0 {
		data, _ := json.Marshal(base64.StdEncoding.EncodeToString(replay))
		frame := &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
			Sub: se.id, Stream: wire.StreamSessionOut, Seq: seq, Data: data,
		}}
		mc.sink(frame)
	}
	_ = truncated
}

func (se *session) detach(connID string) {
	se.mu.Lock()
	delete(se.outs, connID)
	se.lastSeen = time.Now()
	se.mu.Unlock()
}

// detachOwner drops every attachment a connection holds (the client is gone).
func (st *sessionStore) detachOwner(connID string) {
	st.mu.Lock()
	all := make([]*session, 0, len(st.items))
	for _, s := range st.items {
		all = append(all, s)
	}
	st.mu.Unlock()
	for _, s := range all {
		s.detach(connID)
	}
}

// reap closes the sessions that have had nobody attached for the idle timeout.
func (st *sessionStore) reap(now time.Time) {
	st.mu.Lock()
	all := make([]*session, 0, len(st.items))
	for _, s := range st.items {
		all = append(all, s)
	}
	st.mu.Unlock()
	for _, s := range all {
		s.mu.Lock()
		idle := len(s.outs) == 0 && now.Sub(s.lastSeen) > sessionIdleTimeout
		s.mu.Unlock()
		if idle {
			s.finish("idle")
		}
	}
}

// handleSessionOp dispatches the session_* ops (mux path).
func (s *Server) handleSessionOp(ctx context.Context, mc *muxConn, req proto.Request, raw json.RawMessage) proto.Response {
	switch req.Op {
	case "session_open":
		var a struct {
			Host string `json:"host"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.Host == "" {
			return fail(proto.ErrUsage, "session_open needs host (and optionally cols, rows)", req.Host)
		}
		sh, err := s.OpenShell(ctx, a.Host, a.Cols, a.Rows)
		if err != nil {
			return fail(proto.ErrConnect, err.Error(), a.Host)
		}
		se := &session{id: "s-" + newID()[:8], host: a.Host, pty: sh, srv: s, writer: mc.id,
			outs: map[string]*sessionOut{}, lastSeen: time.Now()}
		s.sessions.add(se)
		s.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.state", "session": se.id, "host": a.Host, "state": "live", "writer": mc.id,
		})
		go se.pump()
		return proto.Response{OK: true, Host: se.host, Remote: se.id}
	case "attach_session":
		var a struct {
			Session  string `json:"session"`
			SinceSeq int64  `json:"since_seq"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(proto.ErrUsage, "session_gone", req.Host)
		}
		se.attach(mc, a.SinceSeq)
		return proto.Response{OK: true, Host: se.host, Remote: se.id}
	case "session_input":
		var a struct {
			Session string `json:"session"`
			Data    string `json:"data"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(proto.ErrUsage, "session_gone", req.Host)
		}
		if se.writerOf() != mc.id {
			return fail(proto.ErrUsage, "not_writer", req.Host)
		}
		if _, err := se.pty.Write([]byte(a.Data)); err != nil {
			return fail(proto.ErrRemote, err.Error(), se.host)
		}
		return proto.Response{OK: true}
	case "session_resize":
		var a struct {
			Session string `json:"session"`
			Cols    int    `json:"cols"`
			Rows    int    `json:"rows"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(proto.ErrUsage, "session_gone", req.Host)
		}
		if err := se.pty.Resize(a.Cols, a.Rows); err != nil {
			return fail(proto.ErrRemote, err.Error(), se.host)
		}
		return proto.Response{OK: true}
	case "session_lease":
		var a struct {
			Session string `json:"session"`
			Take    bool   `json:"take"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(proto.ErrUsage, "session_gone", req.Host)
		}
		if !a.Take {
			return fail(proto.ErrUsage, "session_lease needs take:true", req.Host)
		}
		old := se.takeLease(mc.id)
		s.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.lease", "session": se.id, "writer": mc.id, "previous": old,
		})
		return proto.Response{OK: true, Host: se.host, Remote: mc.id}
	case "session_close":
		var a struct {
			Session string `json:"session"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(proto.ErrUsage, "session_gone", req.Host)
		}
		se.finish("killed")
		return proto.Response{OK: true}
	}
	return fail(proto.ErrUnsupported, fmt.Sprintf("unknown session op %q", req.Op), req.Host)
}

func (se *session) writerOf() string {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.writer
}

func (se *session) takeLease(connID string) string {
	se.mu.Lock()
	defer se.mu.Unlock()
	old := se.writer
	se.writer = connID
	return old
}
