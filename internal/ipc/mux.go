package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// ErrEpochChanged says the server's epoch for a topic moved: the sequence
// numbers of that subscription no longer mean anything, so the caller must
// resubscribe and refetch instead of assuming continuity.
var ErrEpochChanged = errors.New("subscription epoch changed")

// ErrSessionClosed is returned by Do/Subscribe once the connection is gone.
var ErrSessionClosed = errors.New("mux session closed")

// StreamChunk is one stream frame delivered to the reader that registered its
// key — the id of the request that asked for it, or the sub of a stream.
type StreamChunk struct {
	Key    string
	Stream string
	Seq    int64
	Gap    int64 // non-zero: this many bytes/frames were dropped before it
	Data   json.RawMessage
	Reason string
}

// Event is one subscription event.
type Event struct {
	Sub     string
	Topic   string
	Payload json.RawMessage
	// Gap is the number of events the server dropped before this one. A
	// non-zero value means "refetch", not "you saw everything".
	Gap int64
	// Seq and Epoch are the optional continuity labels the payload or the
	// envelope carried.
	Seq   string
	Epoch string
	// Err is set when continuity was lost (the topic's epoch moved). The
	// subscription's channel is closed right after this value.
	Err error
}

// Subscription is one subscribe request's event stream. Events arrive on the
// channel; the caller must keep draining it (a subscriber that stops reading
// stops the connection's reader, so Close it when done).
type Subscription struct {
	// Sub is the id the events carry: the subscribe request's own id.
	Sub    string
	Topics []string
	Events <-chan Event

	sess   *MuxSession
	ch     chan Event
	epochs map[string]string // topic -> epoch expected (from hello)

	// mu guards the channel against a send racing the close (a send on a
	// closed channel panics), and the count of events dropped because the
	// caller was not reading fast enough — reported as the next Gap.
	mu       sync.Mutex
	isClosed bool
	dropped  int64
}

// deliver hands one event to the caller, or drops it when the buffer is full
// (the next delivered event then carries the drop count in Gap). It reports
// whether the subscription still accepts events.
func (sub *Subscription) deliver(e Event) bool {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.isClosed {
		return false
	}
	if e.Gap == 0 && sub.dropped > 0 {
		e.Gap = sub.dropped
		sub.dropped = 0
	}
	select {
	case sub.ch <- e:
	default:
		sub.dropped++
	}
	return true
}

// closeLocal closes the channel exactly once; safe to call from the reader
// goroutine and from Close at the same time.
func (sub *Subscription) closeLocal() {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.isClosed {
		return
	}
	sub.isClosed = true
	close(sub.ch)
}

// Close ends the subscription: the local channel is closed and an unsubscribe
// request is sent (best effort — the connection may already be gone).
func (sub *Subscription) Close() error {
	if sub == nil {
		return nil
	}
	sub.closeLocal()
	if sub.sess != nil {
		sub.sess.dropSub(sub.Sub)
		line := map[string]any{"id": sub.sess.NextID(), "op": "unsubscribe", "subs": []string{sub.Sub}}
		return sub.sess.sendJSON(line)
	}
	return nil
}

// MuxSession is one mux-path connection to a server: hello has been exchanged,
// a reader goroutine dispatches every frame, and requests, stream chunks and
// subscriptions share the connection.
type MuxSession struct {
	conn   net.Conn
	rd     *wire.Reader
	Info   wire.ServerInfo
	client wire.ClientInfo // what the hello declared (see DialMuxAs)

	mu      sync.Mutex
	next    int
	pending map[string]chan proto.Response
	streams map[string]chan StreamChunk
	// streamDropped counts chunks dropped for a stream whose reader is behind;
	// the count goes into the next delivered chunk's Gap.
	streamDropped map[string]int64
	subs          map[string]*Subscription
	failed        error // why the reader stopped (ErrSessionClosed when we closed it)

	wmu       sync.Mutex // one frame written at a time
	done      chan struct{}
	closeOnce sync.Once
}

func newMuxSession(conn net.Conn, rd *wire.Reader) *MuxSession {
	return &MuxSession{
		conn:          conn,
		rd:            rd,
		pending:       map[string]chan proto.Response{},
		streams:       map[string]chan StreamChunk{},
		streamDropped: map[string]int64{},
		subs:          map[string]*Subscription{},
		done:          make(chan struct{}),
	}
}

// NextID returns a fresh request id for this connection.
func (s *MuxSession) NextID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	return fmt.Sprintf("c%d", s.next)
}

// sendJSON writes one NDJSON line built from v. It is how frames that
// proto.Request cannot express (subscribe, unsubscribe) go out.
func (s *MuxSession) sendJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}
	if len(b) > wire.MaxLineBytes {
		return wire.ErrLineTooLong
	}
	b = append(b, '\n')
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.conn.Write(b)
	if err != nil {
		return fmt.Errorf("send frame: %w", err)
	}
	return nil
}

func (s *MuxSession) send(f *wire.Frame) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return wire.Encode(s.conn, f)
}

// readLoop reads frames until the connection ends and hands each one to the
// waiter that asked for it: responses by request id, stream chunks by id or
// sub, events by sub.
func (s *MuxSession) readLoop() {
	err := s.loop()
	s.mu.Lock()
	if s.failed == nil {
		if err == nil {
			err = ErrSessionClosed
		}
		s.failed = err
	}
	pending, subs := s.pending, s.subs
	s.pending = map[string]chan proto.Response{}
	s.subs = map[string]*Subscription{}
	s.mu.Unlock()

	close(s.done)
	// Wake every waiter: a request that will never be answered must not leave
	// its caller waiting for a context timeout.
	for _, ch := range pending {
		close(ch)
	}
	for _, sub := range subs {
		sub.closeLocal()
	}
}

func (s *MuxSession) loop() error {
	for {
		frame, err := s.rd.Next()
		if err != nil {
			return err
		}
		switch frame.Kind {
		case wire.KindResponse:
			if frame.Response == nil {
				continue
			}
			s.mu.Lock()
			ch := s.pending[frame.Response.ID]
			delete(s.pending, frame.Response.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- frame.Response.Resp
			}
		case wire.KindHelloAck:
			// A later hello answer (the server_info reply) refreshes the
			// session's copy of the server description.
			if frame.HelloAck != nil && frame.HelloAck.OK && frame.HelloAck.ServerInfo != nil {
				s.mu.Lock()
				s.Info = *frame.HelloAck.ServerInfo
				s.mu.Unlock()
			}
		case wire.KindStream:
			st := frame.Stream
			if st == nil {
				continue
			}
			key := st.Sub
			if key == "" {
				key = st.ID
			}
			s.mu.Lock()
			ch := s.streams[key]
			dropped := s.streamDropped[key]
			s.mu.Unlock()
			if ch != nil {
				chunk := StreamChunk{Key: key, Stream: st.Stream, Seq: st.Seq, Gap: st.Gap, Data: st.Data, Reason: st.Reason}
				if chunk.Gap == 0 && dropped > 0 {
					chunk.Gap = dropped
					s.mu.Lock()
					s.streamDropped[key] = 0
					s.mu.Unlock()
				}
				// Never block the connection's reader on one slow stream: a
				// chunk that does not fit is dropped and counted, and the next
				// chunk the caller receives carries the count in Gap — the
				// same "refetch, do not pretend continuity" rule as events.
				select {
				case ch <- chunk:
				default:
					s.mu.Lock()
					s.streamDropped[key]++
					s.mu.Unlock()
				}
			}
		case wire.KindEvent:
			s.deliverEvent(frame)
		case wire.KindClosed:
			if frame.Closed != nil {
				s.closeSub(frame.Closed.Sub)
			}
		}
	}
}

// eventExtras are the optional continuity fields an event envelope may carry
// next to {sub, topic, event}: nothing in wire.Event holds them, so they are
// read from the raw line (a server that sends none is simply not checked).
type eventExtras struct {
	Gap   int64           `json:"gap"`
	Seq   json.RawMessage `json:"seq"`
	Epoch string          `json:"epoch"`
}

func (s *MuxSession) deliverEvent(frame *wire.Frame) {
	ev := frame.Event
	if ev == nil {
		return
	}
	s.mu.Lock()
	sub := s.subs[ev.Sub]
	s.mu.Unlock()
	if sub == nil {
		return
	}
	var ex eventExtras
	_ = json.Unmarshal(frame.Raw, &ex)
	out := Event{Sub: ev.Sub, Topic: ev.Topic, Payload: ev.Event, Gap: ex.Gap, Epoch: ex.Epoch}
	if len(ex.Seq) > 0 {
		out.Seq = trimJSONString(ex.Seq)
	}
	if out.Epoch == "" && len(ev.Event) > 0 {
		// The payload may carry the epoch itself.
		var pl struct {
			Epoch string `json:"epoch"`
		}
		if json.Unmarshal(ev.Event, &pl) == nil {
			out.Epoch = pl.Epoch
		}
	}
	if want := sub.epochs[ev.Topic]; want != "" && out.Epoch != "" && out.Epoch != want {
		out.Err = fmt.Errorf("%w: topic %s moved from %s to %s", ErrEpochChanged, ev.Topic, want, out.Epoch)
	}
	if !sub.deliver(out) {
		return
	}
	if out.Err != nil {
		// Continuity is gone: close the subscription rather than letting the
		// caller keep reading a stream with meaningless sequence numbers.
		s.closeSub(ev.Sub)
	}
}

func trimJSONString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func (s *MuxSession) closeSub(subID string) {
	s.mu.Lock()
	sub := s.subs[subID]
	delete(s.subs, subID)
	s.mu.Unlock()
	if sub != nil {
		sub.closeLocal()
	}
}

func (s *MuxSession) dropSub(subID string) {
	s.mu.Lock()
	delete(s.subs, subID)
	s.mu.Unlock()
}

// OpenStream registers interest in the stream frames of key — the id of a
// request you are about to send (DoID) or the sub of a subscription — and
// returns the channel plus the function that unregisters it.
//
// The channel is buffered (64): a chunk that arrives while it is full is
// dropped and counted, and the next chunk delivered carries the count in its
// Gap. A slow reader therefore never stalls the connection's other requests;
// it loses chunks, visibly.
func (s *MuxSession) OpenStream(key string) (<-chan StreamChunk, func()) {
	ch := make(chan StreamChunk, 64)
	s.mu.Lock()
	s.streams[key] = ch
	delete(s.streamDropped, key)
	s.mu.Unlock()
	off := func() {
		s.mu.Lock()
		if s.streams[key] == ch {
			delete(s.streams, key)
		}
		s.mu.Unlock()
	}
	return ch, off
}

// defaultRequestWait bounds Do/Subscribe when the caller's context carries no
// deadline of its own: an answer that never comes must not park a CLI forever.
const defaultRequestWait = 10 * time.Minute

// withDefaultDeadline gives ctx the session's default wait when it has none.
func withDefaultDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultRequestWait)
}

// Do sends req under a fresh request id and waits for its answer.
func (s *MuxSession) Do(ctx context.Context, req proto.Request) (proto.Response, error) {
	return s.DoID(ctx, s.NextID(), req)
}

// DoID sends req under a caller-chosen id (pair it with OpenStream(id) to get
// the request's stream frames) and waits for its answer.
func (s *MuxSession) DoID(ctx context.Context, id string, req proto.Request) (proto.Response, error) {
	ctx, cancel := withDefaultDeadline(ctx)
	defer cancel()
	ch := make(chan proto.Response, 1)
	s.mu.Lock()
	if s.failed != nil {
		err := s.failed
		s.mu.Unlock()
		return proto.Response{}, err
	}
	s.pending[id] = ch
	s.mu.Unlock()

	if err := s.send(&wire.Frame{Kind: wire.KindRequest, Request: &wire.Request{ID: id, Request: req}}); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return proto.Response{}, err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return proto.Response{}, s.sessionErr()
		}
		return resp, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return proto.Response{}, ctx.Err()
	}
}

// DoLine sends one hand-built NDJSON request line under a fresh request id and
// waits for its answer. It is the escape hatch for ops whose parameters are
// not fields of proto.Request — the session_* ops read session, cols, rows,
// data, since_seq and take from the top level of the request line: the map is
// sent as the line itself, with "op" required and "id" supplied by this method.
//
// The line is copied before "id" is set, so the caller's map is never
// modified (an "id" in it is ignored). A caller that needs the id before the
// send — to register OpenStream(id) for the request's stream frames — uses
// DoLineID and picks the id itself.
func (s *MuxSession) DoLine(ctx context.Context, line map[string]any) (proto.Response, error) {
	return s.DoLineID(ctx, s.NextID(), line)
}

// DoLineID is DoLine under a caller-chosen id, the way DoID is Do under a
// caller-chosen id: pair it with OpenStream(id) before the call and every
// stream frame carrying that id (or that sub) reaches the channel.
func (s *MuxSession) DoLineID(ctx context.Context, id string, line map[string]any) (proto.Response, error) {
	if id == "" {
		return proto.Response{}, errors.New("DoLineID needs a request id")
	}
	if line == nil {
		return proto.Response{}, errors.New("DoLine needs the request line")
	}
	if op, _ := line["op"].(string); op == "" {
		return proto.Response{}, errors.New("the request line needs an op")
	}
	req := make(map[string]any, len(line)+1)
	for k, v := range line {
		req[k] = v
	}
	// Requests and answers are matched by id: the line's own "id" (if any) is
	// replaced so the answer cannot be waited for under another key.
	req["id"] = id
	return s.requestWithLine(ctx, id, req)
}

func (s *MuxSession) sessionErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return s.failed
	}
	return ErrSessionClosed
}

// Subscribe sends one subscribe request and returns its event stream. The
// subscription's id is the request id, so every event carries it in "sub".
// The topic epochs of the hello answer are recorded: an event whose epoch
// differs closes the subscription with ErrEpochChanged (see Event.Err).
//
// since is per topic, in the server's sequence numbers (integers, the same
// type as wire.Stream.Seq): a missing topic means "from now on", 0 means
// "from the oldest sequence the server still buffers".
func (s *MuxSession) Subscribe(ctx context.Context, topics []string, since map[string]int64) (*Subscription, error) {
	id := s.NextID()
	line := map[string]any{"id": id, "op": "subscribe", "topics": topics}
	if len(since) > 0 {
		line["since"] = since
	}
	resp, err := s.requestWithLine(ctx, id, line)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%s: %s", resp.Error.Code, resp.Error.Message)
	}
	epochs := map[string]string{}
	s.mu.Lock()
	if s.Info.Epoch != nil {
		for _, t := range topics {
			epochs[t] = s.Info.Epoch[t]
		}
	}
	s.mu.Unlock()
	sub := &Subscription{
		Sub:    id,
		Topics: append([]string(nil), topics...),
		ch:     make(chan Event, 64),
		epochs: epochs,
		sess:   s,
	}
	sub.Events = sub.ch
	s.mu.Lock()
	if s.failed != nil {
		err := s.failed
		s.mu.Unlock()
		return nil, err
	}
	s.subs[id] = sub
	s.mu.Unlock()
	return sub, nil
}

// requestWithLine sends a hand-built NDJSON request line under id and waits for
// its answer.
func (s *MuxSession) requestWithLine(ctx context.Context, id string, line map[string]any) (proto.Response, error) {
	ctx, cancel := withDefaultDeadline(ctx)
	defer cancel()
	ch := make(chan proto.Response, 1)
	s.mu.Lock()
	if s.failed != nil {
		err := s.failed
		s.mu.Unlock()
		return proto.Response{}, err
	}
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.sendJSON(line); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return proto.Response{}, err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return proto.Response{}, s.sessionErr()
		}
		return resp, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return proto.Response{}, ctx.Err()
	}
}
