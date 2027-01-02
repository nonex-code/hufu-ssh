package daemon

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

type collected struct {
	mu     bool
	frames []wire.Event
}

func sinkInto(c *collected) eventSink {
	return func(f *wire.Frame) bool {
		if f.Kind == wire.KindEvent && f.Event != nil {
			c.frames = append(c.frames, *f.Event)
		}
		return true
	}
}

func testEpochs() map[string]string {
	return map[string]string{"jobs": "ep-jobs", "sessions": "ep-sessions", "forwards": "ep-fw"}
}

func TestPublishPutsSeqAndEpochInThePayload(t *testing.T) {
	bus := newEventBus(testEpochs())
	var got collected
	bus.subscribe("sub-1", "conn-1", []string{"jobs"}, nil, sinkInto(&got))
	bus.publish("jobs", map[string]any{"type": "job.row", "job": "j-1"})
	bus.publish("jobs", map[string]any{"type": "job.done", "job": "j-1"})
	if len(got.frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(got.frames))
	}
	for i, f := range got.frames {
		if f.Sub != "sub-1" || f.Topic != "jobs" {
			t.Fatalf("frame %d: sub=%q topic=%q", i, f.Sub, f.Topic)
		}
		var payload struct {
			Seq   int64  `json:"seq"`
			Epoch string `json:"epoch"`
			Type  string `json:"type"`
		}
		if err := json.Unmarshal(f.Event, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Seq != int64(i+1) {
			t.Errorf("frame %d: seq = %d, want %d", i, payload.Seq, i+1)
		}
		if payload.Epoch != "ep-jobs" {
			t.Errorf("frame %d: epoch = %q, want the hello epoch", i, payload.Epoch)
		}
		if payload.Type == "" {
			t.Errorf("frame %d: type is missing", i)
		}
	}
}

func TestSubscribeReplaysFromSinceAndThenGoesLive(t *testing.T) {
	bus := newEventBus(testEpochs())
	bus.publish("jobs", map[string]any{"type": "job.row"})
	bus.publish("jobs", map[string]any{"type": "job.row"})
	bus.publish("jobs", map[string]any{"type": "job.row"})
	var got collected
	bus.subscribe("sub-1", "conn-1", []string{"jobs"}, map[string]int64{"jobs": 1}, sinkInto(&got))
	if len(got.frames) != 2 {
		t.Fatalf("replay = %d frames, want 2 (seq 2 and 3)", len(got.frames))
	}
	var seq int64
	_ = json.Unmarshal(got.frames[0].Event, &struct {
		Seq *int64 `json:"seq"`
	}{Seq: &seq})
	if seq != 2 {
		t.Fatalf("first replayed seq = %d, want 2", seq)
	}
	// Live delivery continues after the replay.
	bus.publish("jobs", map[string]any{"type": "job.done"})
	if len(got.frames) != 3 {
		t.Fatalf("after live publish: %d frames, want 3", len(got.frames))
	}
}

func TestSubscribeWithoutSinceStartsAtNow(t *testing.T) {
	bus := newEventBus(testEpochs())
	bus.publish("jobs", map[string]any{"type": "job.row"})
	var got collected
	bus.subscribe("sub-1", "conn-1", []string{"jobs"}, nil, sinkInto(&got))
	if len(got.frames) != 0 {
		t.Fatalf("frames = %d, want 0: an omitted topic means from now", len(got.frames))
	}
	bus.publish("jobs", map[string]any{"type": "job.done"})
	if len(got.frames) != 1 {
		t.Fatalf("frames = %d, want 1", len(got.frames))
	}
}

func TestUnsubscribeAndOwnerDropStopDelivery(t *testing.T) {
	bus := newEventBus(testEpochs())
	var a, b collected
	bus.subscribe("sub-a", "conn-1", []string{"jobs"}, nil, sinkInto(&a))
	bus.subscribe("sub-b", "conn-2", []string{"jobs"}, nil, sinkInto(&b))
	bus.dropSub("sub-a")
	bus.publish("jobs", map[string]any{"type": "job.row"})
	if len(a.frames) != 0 {
		t.Fatalf("a got %d frames after unsubscribe", len(a.frames))
	}
	if len(b.frames) != 1 {
		t.Fatalf("b got %d frames, want 1", len(b.frames))
	}
	bus.dropOwner("conn-2")
	bus.publish("jobs", map[string]any{"type": "job.done"})
	if len(b.frames) != 1 {
		t.Fatalf("b got %d frames after its connection dropped, want 1", len(b.frames))
	}
}

func TestRingOverflowLeavesASeqHoleNotAGapFrame(t *testing.T) {
	bus := newEventBus(testEpochs())
	for i := 0; i < eventRingCap+10; i++ {
		bus.publish("jobs", map[string]any{"type": "job.row"})
	}
	var got collected
	bus.subscribe("sub-1", "conn-1", []string{"jobs"}, map[string]int64{"jobs": 0}, sinkInto(&got))
	if len(got.frames) != eventRingCap {
		t.Fatalf("replay = %d frames, want %d (the ring)", len(got.frames), eventRingCap)
	}
	var first struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(got.frames[0].Event, &first); err != nil {
		t.Fatal(err)
	}
	if first.Seq != 11 {
		t.Fatalf("first replayed seq = %d, want 11 (the oldest retained; the jump is the gap)", first.Seq)
	}
	// A dead sink loses its subscription instead of failing the publisher.
	dead := eventSink(func(*wire.Frame) bool { return false })
	bus.subscribe("sub-dead", "conn-9", []string{"sessions"}, nil, dead)
	bus.publish("sessions", map[string]any{"type": "session.state"})
	bus.mu.Lock()
	_, still := bus.subs["sub-dead"]
	bus.mu.Unlock()
	if still {
		t.Fatal("a dead sink kept its subscription")
	}
}

func TestParseSince(t *testing.T) {
	got, err := parseSince(json.RawMessage(`{"jobs":12,"sessions":"7"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got["jobs"] != 12 || got["sessions"] != 7 {
		t.Fatalf("parseSince = %v", got)
	}
	if got, err := parseSince(nil); err != nil || got != nil {
		t.Fatalf("nil since: got=%v err=%v", got, err)
	}
	for _, bad := range []string{`[]`, `{"jobs":"x"}`, `{"jobs":{}}`} {
		if _, err := parseSince(json.RawMessage(bad)); err == nil {
			t.Errorf("parseSince(%s) was accepted", bad)
		}
	}
}

func TestTopicKnownCoversTheEightTopics(t *testing.T) {
	if len(wire.Topics) != 8 {
		t.Fatalf("wire.Topics has %d entries, want 8", len(wire.Topics))
	}
	for _, topic := range wire.Topics {
		if !topicKnown(topic) {
			t.Errorf("topicKnown(%q) = false", topic)
		}
	}
	if topicKnown("nope") {
		t.Error("topicKnown accepted an unknown topic")
	}
	_ = fmt.Sprint()
}
