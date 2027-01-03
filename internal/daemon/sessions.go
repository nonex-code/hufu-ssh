package daemon

// The session registry: the server holds the PTY and the SSH channel, the
// client holds the terminal emulator (design #113/#134/#368). Output is kept
// in a ring so a reconnecting client can catch up by byte offset; the bytes
// themselves never reach the audit log or the daemon log.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

const (
	// sessionRingCap is how many bytes of output a session keeps for replay: an
	// attaching client that asks for a since_seq older than what is retained is
	// told truncated and starts from the oldest byte still kept (#134/#368).
	sessionRingCap = 256 << 10
	// sessionIdleTimeout is how long a session with nobody attached survives.
	sessionIdleTimeout = 10 * time.Minute
	// sessionReapInterval is how often the reaper looks for idle sessions; it
	// only bounds how late a reaped session is noticed, not when it is due.
	sessionReapInterval = time.Minute
)

// Session error codes the client switches on (#142/#150): the code itself
// carries the meaning, so ExitCodeFor falls to its default and the CLI exits 1.
// proto.Error.Code is a free string, so no constant is needed in proto.
const (
	codeSessionGone = "session_gone"
	codeNotWriter   = "not_writer"
)

// ptySession is the part of *Shell the registry uses; a test can hand in a
// fake instead of opening a real SSH channel.
type ptySession interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
}

// sessionOut is one attached reader of a session: the connection its stream
// frames are written to (the frames are addressed by the session id).
type sessionOut struct {
	mc *muxConn
}

// send writes one frame to this reader; false means the connection is gone.
func (o *sessionOut) send(f *wire.Frame) bool {
	if o == nil || o.mc == nil || o.mc.sink == nil {
		return false
	}
	return o.mc.sink(f)
}

// session is one interactive shell the server holds. The PTY lives here; the
// client only receives bytes. seq is the number of bytes produced so far, so a
// replay can be addressed by the offset the client last saw (#392 ruling C).
type session struct {
	id    string
	host  string
	pty   ptySession
	srv   *Server
	store *sessionStore
	// now is the store's clock: a test moves it instead of sleeping.
	now func() time.Time

	mu          sync.Mutex
	ring        []byte
	base        int64 // byte offset of ring[0]; always total - len(ring)
	total       int64 // bytes produced so far (the stream seq)
	inBytes     int64 // bytes accepted from the lease holder
	writer      string
	writerLabel string // the lease holder as the audit trail names it
	outs        map[string]*sessionOut
	closed      bool
	lastSeen    time.Time
	reason      string
}

type sessionStore struct {
	mu           sync.Mutex
	items        map[string]*session
	now          func() time.Time
	reapInterval time.Duration
}

func newSessionStore() *sessionStore {
	return &sessionStore{
		items:        map[string]*session{},
		now:          time.Now,
		reapInterval: sessionReapInterval,
	}
}

// nowTime reads the store clock. The field is written before any goroutine
// starts (a test sets it up front), so no lock is needed here.
func (st *sessionStore) nowTime() time.Time {
	if st.now != nil {
		return st.now()
	}
	return time.Now()
}

func (st *sessionStore) add(s *session) {
	st.mu.Lock()
	s.store = st
	s.now = st.nowTime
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

// snapshot lists the live sessions so a caller can work on them without
// holding the store lock.
func (st *sessionStore) snapshot() []*session {
	st.mu.Lock()
	defer st.mu.Unlock()
	all := make([]*session, 0, len(st.items))
	for _, s := range st.items {
		all = append(all, s)
	}
	return all
}

// appendOut records output in the ring and fans out a session.out frame whose
// seq is the byte offset after the data. base is derived from the invariant
// base = total - len(ring) instead of being adjusted on both branches.
func (se *session) appendOut(p []byte) {
	if len(p) == 0 {
		return
	}
	se.mu.Lock()
	if se.closed {
		se.mu.Unlock()
		return
	}
	se.ring = append(se.ring, p...)
	if len(se.ring) > sessionRingCap {
		drop := len(se.ring) - sessionRingCap
		se.ring = append([]byte(nil), se.ring[drop:]...)
	}
	se.total += int64(len(p))
	se.base = se.total - int64(len(se.ring))
	seq := se.total
	outs := make([]*sessionOut, 0, len(se.outs))
	for _, o := range se.outs {
		outs = append(outs, o)
	}
	se.mu.Unlock()

	frame := outFrame(se.id, seq, p)
	for _, o := range outs {
		if !o.send(frame) {
			se.detach(o.mc.id)
		}
	}
}

// outFrame builds one session.out stream frame: the bytes travel to the client
// only, base64 in the JSON data field.
func outFrame(sub string, seq int64, p []byte) *wire.Frame {
	data, _ := json.Marshal(base64.StdEncoding.EncodeToString(p))
	return &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: sub, Stream: wire.StreamSessionOut, Seq: seq, Data: data,
	}}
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
			se.finish(exitReason(err))
			return
		}
	}
}

// exitReason says why a session ended when the PTY itself stopped: an orderly
// end of stream is the shell exiting, anything else means the channel was torn
// down (session_close, or the transport went away).
func exitReason(err error) string {
	if err == nil || errors.Is(err, io.EOF) {
		return "exited"
	}
	return "killed"
}

// finish ends the session once: every attached reader gets a session.closed
// frame, the sessions topic learns the state, the id leaves the store and the
// PTY is closed. The byte counts go into the audit row the caller writes; the
// bytes themselves never leave the session.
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
	total := se.total
	se.mu.Unlock()

	frame := &wire.Frame{Kind: wire.KindStream, Stream: &wire.Stream{
		Sub: se.id, Stream: wire.StreamSessionClosed, Seq: total, Reason: reason,
	}}
	for _, o := range outs {
		o.send(frame)
	}
	if se.srv != nil {
		se.srv.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.state", "session": se.id, "host": se.host, "state": "closed", "reason": reason,
		})
	}
	if se.store != nil {
		se.store.remove(se.id)
	}
	_ = se.pty.Close()
}

// attach registers mc as a reader and says where its replay starts: from is
// the first byte offset it will receive and truncated reports that the offset
// it asked for is older than what the ring still holds. The replay frame goes
// out under the session lock so no live frame can overtake it.
func (se *session) attach(mc *muxConn, since int64) (from int64, truncated bool) {
	if since < 0 {
		since = 0
	}
	se.mu.Lock()
	defer se.mu.Unlock()
	if se.outs == nil {
		se.outs = map[string]*sessionOut{}
	}
	se.outs[mc.id] = &sessionOut{mc: mc}
	se.lastSeen = se.nowTime()
	from = since
	if from < se.base {
		from = se.base
	}
	truncated = since < se.base
	if from < se.total {
		start := int(from - se.base)
		if start >= 0 && start < len(se.ring) {
			replay := append([]byte(nil), se.ring[start:]...)
			if mc.sink != nil {
				mc.sink(outFrame(se.id, se.total, replay))
			}
		}
	}
	return from, truncated
}

func (se *session) nowTime() time.Time {
	if se.now != nil {
		return se.now()
	}
	return time.Now()
}

func (se *session) detach(connID string) {
	se.mu.Lock()
	delete(se.outs, connID)
	se.lastSeen = se.nowTime()
	se.mu.Unlock()
}

// detachOwner drops every attachment a connection holds (the client is gone).
// The PTY keeps running: a disconnect is a detach, only session_close kills
// (design #368, on_disconnect = keep).
func (st *sessionStore) detachOwner(connID string) {
	for _, s := range st.snapshot() {
		s.detach(connID)
	}
}

// reap closes the sessions that have had nobody attached for the idle timeout.
// now is passed in so a test can move the clock instead of waiting ten minutes.
func (st *sessionStore) reap(now time.Time) {
	for _, s := range st.snapshot() {
		s.mu.Lock()
		idle := !s.closed && len(s.outs) == 0 && now.Sub(s.lastSeen) > sessionIdleTimeout
		s.mu.Unlock()
		if idle {
			s.finish("idle")
		}
	}
}

// startReaper runs reap on a ticker until done is closed (the server's closed
// channel). Without it nothing would ever call reap and the ten-minute idle
// timeout would not exist.
func (st *sessionStore) startReaper(done <-chan struct{}) {
	interval := st.reapInterval
	if interval <= 0 {
		interval = sessionReapInterval
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				st.reap(st.nowTime())
			}
		}
	}()
}

// closeAll kills every session still open. The server is going away, so its
// PTYs are; the reason is the same one a session_close sends. The readers are
// dropped first: nobody is left to read, and shutdown must not block on a
// client that stopped reading.
func (st *sessionStore) closeAll() {
	for _, s := range st.snapshot() {
		s.mu.Lock()
		s.outs = map[string]*sessionOut{}
		s.mu.Unlock()
		s.finish("killed")
	}
}

// deviceLabel names a device in an audit Detail: its id, plus its name when
// the ledger gave one.
func deviceLabel(d wire.DeviceIdentity) string {
	switch {
	case d.ID == "" && d.Name == "":
		return "unknown device"
	case d.Name == "":
		return d.ID
	default:
		return d.ID + " (" + d.Name + ")"
	}
}

func (se *session) writerOf() string {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.writer
}

// takeLease hands the write lease to connID and returns who held it before.
func (se *session) takeLease(connID, label string) (oldConn, oldLabel string) {
	se.mu.Lock()
	defer se.mu.Unlock()
	oldConn, oldLabel = se.writer, se.writerLabel
	se.writer, se.writerLabel = connID, label
	return oldConn, oldLabel
}

// countIn adds the bytes accepted from the lease holder. They are only ever
// counted, never kept: session_input is a keystroke stream.
func (se *session) countIn(n int64) {
	se.mu.Lock()
	se.inBytes += n
	se.mu.Unlock()
}

// byteCounts is what the session_close audit row reports: input accepted and
// output produced, in bytes. The bytes themselves are not kept anywhere but
// the ring.
func (se *session) byteCounts() (in, out int64, lease string) {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.inBytes, se.total, se.writerLabel
}

// openSessionPTY starts the PTY behind a session. It is a field on the server
// so a test can hand in a fake ptySession and drive the session ops without an
// SSH host.
func (s *Server) openSessionPTY(ctx context.Context, host string, cols, rows int) (ptySession, error) {
	if s.sessionPTY != nil {
		return s.sessionPTY(ctx, host, cols, rows)
	}
	return s.OpenShell(ctx, host, cols, rows)
}

// handleSessionOp dispatches the session_* ops (mux path). The second result
// is the audit Detail for the row that is written for this request (the three
// ops that get one: open, lease, close — see recordMux).
func (s *Server) handleSessionOp(ctx context.Context, mc *muxConn, req proto.Request, raw json.RawMessage) (proto.Response, string) {
	switch req.Op {
	case "session_open":
		var a struct {
			Host string `json:"host"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.Host == "" {
			return fail(proto.ErrUsage, "session_open needs host (and optionally cols, rows)", req.Host), ""
		}
		pty, err := s.openSessionPTY(ctx, a.Host, a.Cols, a.Rows)
		if err != nil {
			// Whatever went wrong opening the shell is passed through as it
			// is: an unknown host is unknown_host, not connect_failed; a host
			// key meeting carries the structured HostKey detail.
			code, msg := codeOf(err)
			resp := fail(code, msg, a.Host)
			if resp.Error != nil {
				resp.Error.HostKey = hostKeyDetail(err)
			}
			return resp, ""
		}
		se := &session{id: "s-" + newID()[:8], host: a.Host, pty: pty, srv: s,
			writer: mc.id, writerLabel: deviceLabel(mc.dev), outs: map[string]*sessionOut{}}
		se.now = s.sessions.nowTime
		se.lastSeen = s.sessions.nowTime()
		s.sessions.add(se)
		s.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.state", "session": se.id, "host": a.Host, "state": "live", "writer": mc.id,
		})
		go se.pump()
		w := true
		detail := fmt.Sprintf("session %s opened on %s; lease granted to %s", se.id, a.Host, se.writerLabel)
		return proto.Response{OK: true, Host: se.host, Session: se.id, Writer: &w}, detail
	case "attach_session":
		var a struct {
			Session  string `json:"session"`
			SinceSeq int64  `json:"since_seq"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
		}
		from, truncated := se.attach(mc, a.SinceSeq)
		w := se.writerOf() == mc.id
		return proto.Response{OK: true, Host: se.host, Session: se.id, SeqFrom: from, Truncated: truncated, Writer: &w}, ""
	case "session_input":
		var a struct {
			Session string `json:"session"`
			Data    string `json:"data"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
		}
		if se.writerOf() != mc.id {
			return fail(codeNotWriter, fmt.Sprintf("session %s: this connection does not hold the write lease (take it with session_lease)", se.id), req.Host), ""
		}
		if _, err := se.pty.Write([]byte(a.Data)); err != nil {
			return fail(proto.ErrRemote, err.Error(), se.host), ""
		}
		se.countIn(int64(len(a.Data)))
		return proto.Response{OK: true, Host: se.host}, ""
	case "session_resize":
		var a struct {
			Session string `json:"session"`
			Cols    int    `json:"cols"`
			Rows    int    `json:"rows"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
		}
		if err := se.pty.Resize(a.Cols, a.Rows); err != nil {
			return fail(proto.ErrRemote, err.Error(), se.host), ""
		}
		return proto.Response{OK: true, Host: se.host}, ""
	case "session_lease":
		var a struct {
			Session string `json:"session"`
			Take    bool   `json:"take"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
		}
		if !a.Take {
			return fail(proto.ErrUsage, "session_lease needs take:true", req.Host), ""
		}
		oldConn, oldLabel := se.takeLease(mc.id, deviceLabel(mc.dev))
		s.bus.publish(wire.TopicSessions, map[string]any{
			"type": "session.lease", "session": se.id, "writer": mc.id, "previous": oldConn,
		})
		w := true
		var detail string
		if oldConn == "" {
			detail = fmt.Sprintf("session %s: lease granted to %s", se.id, deviceLabel(mc.dev))
		} else {
			detail = fmt.Sprintf("session %s: lease transferred from %s to %s", se.id, oldLabel, deviceLabel(mc.dev))
		}
		return proto.Response{OK: true, Host: se.host, Session: se.id, Writer: &w}, detail
	case "session_close":
		var a struct {
			Session string `json:"session"`
		}
		_ = json.Unmarshal(raw, &a)
		se := s.sessions.get(a.Session)
		if se == nil {
			return fail(codeSessionGone, sessionGoneMsg(a.Session), req.Host), ""
		}
		se.finish("killed")
		in, out, lease := se.byteCounts()
		if lease == "" {
			lease = "none"
		}
		detail := fmt.Sprintf("session %s closed (killed); lease %s; in %d bytes, out %d bytes", se.id, lease, in, out)
		return proto.Response{OK: true, Host: se.host, Session: se.id}, detail
	}
	return fail(proto.ErrUnsupported, fmt.Sprintf("unknown session op %q", req.Op), req.Host), ""
}

func sessionGoneMsg(id string) string {
	return fmt.Sprintf("session %q does not exist: it was closed, reaped, or never opened", id)
}

// recordMux is the audit/log hook of the mux path. Two things differ from the
// generic record():
//
//   - session_input leaves no row at all. It is a keystroke stream: one audit
//     row per keystroke would bury the trail, and the bytes are counted on the
//     session and reported once with the session_close row (design #187/#199).
//     Its bytes never reach the audit log or the daemon log.
//   - the session ops that do get a row (open, lease, close) carry the session
//     facts — session id, lease holder, byte counts — in Detail.
func (s *Server) recordMux(ctx context.Context, mc *muxConn, req proto.Request, resp proto.Response, detail, reqID string) {
	if req.Op == "session_input" {
		return
	}
	if detail == "" {
		s.record(ctx, req, resp, reqID)
		return
	}
	req.Source = sourceFor(ctx, req)
	entry := auditFromRequest(req, resp, s.redact)
	entry.Detail = s.redact(detail)
	auditDeviceFor(ctx, &entry)
	s.audit.write(entry)
	s.logRequest(req, entry, resp, reqID)
}
