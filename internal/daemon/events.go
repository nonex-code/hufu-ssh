package daemon

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// eventRingCap is how many events per topic the bus keeps so a reconnecting
// subscriber can resume with `since`. Older events are dropped; the seq jump
// the subscriber then sees is how it learns there is a hole (design #143/#369:
// events carry their gap in the sequence numbers, there is no gap frame).
const eventRingCap = 256

// eventRec is one retained event: its sequence number and the payload as it
// was sent (seq and epoch already inside).
type eventRec struct {
	seq int64
	raw json.RawMessage
}

// eventSink writes one frame to a mux connection. It reports false when the
// connection is gone, in which case the bus drops the subscription.
type eventSink func(frame *wire.Frame) bool

// eventSub is one live subscription: the sub id (the subscribe request's id),
// the owning connection and the topics it follows.
type eventSub struct {
	id     string
	owner  string
	topics map[string]bool
	sink   eventSink
	// deliverMu serialises the frames handed to this subscription's sink. A
	// replay and a live publish must never interleave: subscribe takes it
	// before the subscription becomes visible (so a live event waits for the
	// replay to finish), publish takes it for the one frame it delivers.
	deliverMu sync.Mutex
}

// eventBus is the server's publish/subscribe hub for the eight wire topics.
// Every topic has a monotonic seq and an epoch (the same value hello and
// server_info report); both live inside the event payload, never on the wire
// envelope (wire.Event has no room for them, wire.go:139).
type eventBus struct {
	mu     sync.Mutex
	epochs map[string]string
	seq    map[string]int64
	ring   map[string][]eventRec
	subs   map[string]*eventSub
}

// Which topics carry events: approvals (server.go), alerts (watch.go, one row
// per Fresh alert), audit (audit.go, every row written), config (vault.go /
// configedit.go), sessions (sessions.go), jobs (jobs.go) and forwards
// (forwards.go). `monitor` is reserved: it is subscribable (a read capability)
// and has an epoch like the rest, but this build publishes nothing on it.
// A client must treat it as a quiet topic, not as a stream that is about to
// speak.

func newEventBus(epochs map[string]string) *eventBus {
	return &eventBus{
		epochs: epochs,
		seq:    map[string]int64{},
		ring:   map[string][]eventRec{},
		subs:   map[string]*eventSub{},
	}
}

// publish adds seq and epoch to event and delivers it to every subscriber of
// the topic. Delivery happens outside the lock; a sink that reports a dead
// connection has its subscription dropped.
func (b *eventBus) publish(topic string, event map[string]any) {
	b.mu.Lock()
	b.seq[topic]++
	seq := b.seq[topic]
	event["seq"] = seq
	event["epoch"] = b.epochs[topic]
	raw, err := json.Marshal(event)
	if err != nil {
		b.mu.Unlock()
		return
	}
	ring := append(b.ring[topic], eventRec{seq: seq, raw: raw})
	if len(ring) > eventRingCap {
		ring = ring[len(ring)-eventRingCap:]
	}
	b.ring[topic] = ring
	targets := make([]*eventSub, 0, len(b.subs))
	for _, sub := range b.subs {
		if sub.topics[topic] {
			targets = append(targets, sub)
		}
	}
	b.mu.Unlock()

	for _, sub := range targets {
		ok := sub.send(&wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{
			Sub: sub.id, Topic: topic, Event: raw,
		}})
		if !ok {
			b.dropSub(sub.id)
		}
	}
}

// publishValue publishes one event given as a value rather than a map: the
// audit and alert rows go out as the very struct written to disk. It is
// turned into the JSON object it is on disk so the bus can add seq and epoch
// like to any other event.
func (b *eventBus) publishValue(topic string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	b.publish(topic, payload)
}

// send hands one frame to the subscription's sink with its delivery lock held,
// so frames of one subscription arrive in the order they were handed over.
func (sub *eventSub) send(frame *wire.Frame) bool {
	sub.deliverMu.Lock()
	defer sub.deliverMu.Unlock()
	return sub.sink(frame)
}

// hasSubscriber reports whether any live subscription follows topic. The
// approval hub asks it to decide whether a mux client can answer an approval
// at all: a daemon with nobody listening refuses at once (approval_unavailable)
// instead of waiting for a timeout.
func (b *eventBus) hasSubscriber(topic string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.subs {
		if sub.topics[topic] {
			return true
		}
	}
	return false
}

// subscribe registers a subscription and replays the retained events of each
// topic whose `since` entry is present (an explicit 0 means "from the oldest
// event still retained"; an omitted topic means "from now on").
//
// The replay is guaranteed to be written before any live event: the
// subscription's delivery lock is held from before it becomes visible until
// the last replayed frame is out, so a publish that lands in between waits
// instead of overtaking it.
func (b *eventBus) subscribe(subID, owner string, topics []string, since map[string]int64, sink eventSink) {
	b.mu.Lock()
	sub := &eventSub{id: subID, owner: owner, topics: map[string]bool{}, sink: sink}
	for _, t := range topics {
		sub.topics[t] = true
	}
	type replay struct {
		topic string
		raw   json.RawMessage
	}
	var replayFrames []replay
	for _, t := range topics {
		from, ok := since[t]
		if !ok {
			continue
		}
		for _, rec := range b.ring[t] {
			if rec.seq > from {
				replayFrames = append(replayFrames, replay{topic: t, raw: rec.raw})
			}
		}
	}
	sub.deliverMu.Lock()
	b.subs[subID] = sub
	b.mu.Unlock()

	for _, f := range replayFrames {
		if !sink(&wire.Frame{Kind: wire.KindEvent, Event: &wire.Event{Sub: subID, Topic: f.topic, Event: f.raw}}) {
			b.dropSub(subID)
			break
		}
	}
	sub.deliverMu.Unlock()
}

// dropSub removes one subscription.
func (b *eventBus) dropSub(subID string) {
	b.mu.Lock()
	delete(b.subs, subID)
	b.mu.Unlock()
}

// dropOwner removes every subscription a connection created (the client is
// gone; there is nobody to tell).
func (b *eventBus) dropOwner(owner string) {
	b.mu.Lock()
	for id, sub := range b.subs {
		if sub.owner == owner {
			delete(b.subs, id)
		}
	}
	b.mu.Unlock()
}

// parseSince reads the `since` map of a subscribe request: values are numbers
// (map[string]int64); a number written as a JSON string is accepted too so an
// older client is not refused for a formatting detail.
func parseSince(raw json.RawMessage) (map[string]int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var loose map[string]json.RawMessage
	if err := json.Unmarshal(raw, &loose); err != nil {
		return nil, fmt.Errorf("since must be an object of topic -> sequence number")
	}
	out := make(map[string]int64, len(loose))
	for k, v := range loose {
		var n int64
		if err := json.Unmarshal(v, &n); err == nil {
			out[k] = n
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			parsed, perr := strconv.ParseInt(s, 10, 64)
			if perr != nil {
				return nil, fmt.Errorf("since[%q] is not a number", k)
			}
			out[k] = parsed
			continue
		}
		return nil, fmt.Errorf("since[%q] is not a number", k)
	}
	return out, nil
}

// handleSubscribe creates the subscription whose id is the request id: events
// and the closing frame are addressed by it (design #369).
//
// Every topic in wire.Topics is accepted when the device holds its capability
// (opcap.TopicRequired), but `monitor` is reserved: nothing is published on it
// in this build (see the note beside eventBus).
func (s *Server) handleSubscribe(mc *muxConn, id string, raw json.RawMessage) proto.Response {
	var body struct {
		Topics []string        `json:"topics"`
		Since  json.RawMessage `json:"since"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fail(proto.ErrUsage, "malformed subscribe request", "")
	}
	if len(body.Topics) == 0 {
		return fail(proto.ErrUsage, "subscribe needs at least one topic", "")
	}
	if perr := subscribeGate(mc.dev, body.Topics); perr != nil {
		return proto.Response{Error: perr}
	}
	since, err := parseSince(body.Since)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), "")
	}
	for t := range since {
		if !topicKnown(t) {
			return fail(proto.ErrUsage, fmt.Sprintf("unknown subscription topic %q in since", t), "")
		}
	}
	s.bus.subscribe(id, mc.id, body.Topics, since, mc.sink)
	return proto.Response{OK: true}
}

// handleUnsubscribe ends the subscriptions named by sub id. It answers the
// request and then sends one {sub, closed:true} per subscription, so a client
// reading either the response or the stream learns the same thing.
func (s *Server) handleUnsubscribe(mc *muxConn, raw json.RawMessage) proto.Response {
	var body struct {
		Subs []string `json:"subs"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fail(proto.ErrUsage, "malformed unsubscribe request", "")
	}
	if len(body.Subs) == 0 {
		return fail(proto.ErrUsage, "unsubscribe needs at least one sub id", "")
	}
	for _, sub := range body.Subs {
		s.bus.dropSub(sub)
	}
	for _, sub := range body.Subs {
		mc.sink(&wire.Frame{Kind: wire.KindClosed, Closed: &wire.Closed{Sub: sub, Closed: true}})
	}
	return proto.Response{OK: true}
}

// topicKnown reports whether topic is one of the eight wire topics.
func topicKnown(topic string) bool {
	for _, t := range wire.Topics {
		if t == topic {
			return true
		}
	}
	return false
}
