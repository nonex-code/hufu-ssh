package daemon

// The subscription topics that used to have a subscriber gate and no
// publisher: `alerts` carries every alert row that landed in the store and
// `audit` carries every audit row that landed on disk. Also the ordering rule
// of a replay subscription (replay first, live events after).

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// alerts: one Fresh alert written to the store is one event on the alerts
// topic, carrying the very fields of the stored row plus seq and epoch.
func TestAlertsTopicPublishesEachRowWritten(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	s, _ := configEditServer(t, oneHostDoc)

	sink := &frameSink{}
	s.bus.subscribe("sub-alerts", "conn-1", []string{wire.TopicAlerts}, nil, sink.sink())

	now := time.Now()
	alerts := []health.Alert{{
		Kind: health.AlertDisk, Target: "/", Severity: health.SeverityCritical,
		Value: 91.5, Message: "disk usage critical", At: now, Fresh: true,
	}}
	s.recordWorkerAlerts("web1", alerts, map[string]time.Time{}, now)

	evs := sink.events(wire.TopicAlerts)
	if len(evs) != 1 {
		t.Fatalf("alerts topic events = %d, want 1", len(evs))
	}
	ev := evs[0]
	for _, key := range []string{"ts", "host", "kind", "target", "severity", "message", "state", "first_at", "cleared_at", "trigger", "source"} {
		if _, ok := ev[key]; !ok {
			t.Fatalf("alert event lacks %q: %v", key, ev)
		}
	}
	if ev["host"] != "web1" || ev["state"] != "firing" || ev["severity"] != health.SeverityCritical {
		t.Fatalf("alert event = %v", ev)
	}
	if ev["seq"] == nil || ev["epoch"] == nil {
		t.Fatalf("alert event lacks seq/epoch: %v", ev)
	}

	// The payload is the row that was written: same fields, same values.
	rows, err := readAlerts(alertDir(s.config().MonitorFor("web1"), "web1"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored alert rows = %d, err %v", len(rows), err)
	}
	stored, err := json.Marshal(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	var storedMap map[string]any
	if err := json.Unmarshal(stored, &storedMap); err != nil {
		t.Fatal(err)
	}
	delete(ev, "seq")
	delete(ev, "epoch")
	for k, v := range storedMap {
		if !reflect.DeepEqual(ev[k], v) {
			t.Fatalf("event field %q = %v, stored row has %v", k, ev[k], v)
		}
	}
	if len(ev) != len(storedMap) {
		t.Fatalf("event has %d fields, the stored row has %d: %v", len(ev), len(storedMap), ev)
	}

	// A non-Fresh repeat writes nothing and publishes nothing.
	s.recordWorkerAlerts("web1", []health.Alert{{
		Kind: health.AlertDisk, Target: "/", Severity: health.SeverityCritical,
		Value: 92, Message: "disk usage critical", At: now, Fresh: false,
	}}, map[string]time.Time{}, now.Add(time.Second))
	if got := len(sink.events(wire.TopicAlerts)); got != 1 {
		t.Fatalf("a non-fresh alert published: %d events", got)
	}
}

// audit: every row that lands in audit.log is published on the audit topic as
// written (the six identity fields included), with seq and epoch added.
func TestAuditTopicPublishesRowsWritten(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	sink := &frameSink{}
	s.bus.subscribe("sub-audit", "conn-1", []string{wire.TopicAudit}, nil, sink.sink())

	req := proto.Request{Op: proto.OpHosts, Source: proto.SourceCLI}
	resp := proto.Response{OK: true, Action: proto.OpHosts}
	s.record(context.Background(), req, resp, "req-1")

	evs := sink.events(wire.TopicAudit)
	if len(evs) != 1 {
		t.Fatalf("audit topic events = %d, want 1", len(evs))
	}
	ev := evs[0]
	if ev["op"] != proto.OpHosts || ev["ok"] != true || ev["source"] != proto.SourceCLI {
		t.Fatalf("audit event = %v", ev)
	}
	if ev["seq"] == nil || ev["epoch"] == nil {
		t.Fatalf("audit event lacks seq/epoch: %v", ev)
	}
	for _, key := range []string{"device_id", "device_name", "device_kind", "caps", "user", "approval_by"} {
		if _, ok := ev[key]; !ok {
			t.Fatalf("audit event lacks %q: %v", key, ev)
		}
	}

	// The event is the row on disk (the last line of audit.log), field for
	// field, apart from the seq and epoch the bus adds.
	raw, err := os.ReadFile(s.audit.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("audit.log lines = %d, want 1", len(lines))
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &stored); err != nil {
		t.Fatal(err)
	}
	delete(ev, "seq")
	delete(ev, "epoch")
	if len(ev) != len(stored) {
		t.Fatalf("event has %d fields, the stored row has %d: %v vs %v", len(ev), len(stored), ev, stored)
	}
	for k, v := range stored {
		if !reflect.DeepEqual(ev[k], v) {
			t.Fatalf("event field %q = %v, stored row has %v", k, ev[k], v)
		}
	}
}

// A replay must be written before any live event of the same subscription: a
// publish that lands while the replay is still being written waits for it.
func TestSubscribeReplayPrecedesLiveEvents(t *testing.T) {
	bus := newEventBus(testEpochs())
	bus.publish("jobs", map[string]any{"type": "a"}) // seq 1
	bus.publish("jobs", map[string]any{"type": "b"}) // seq 2

	var mu sync.Mutex
	var seqs []int64
	firstWritten := make(chan struct{})
	release := make(chan struct{})
	sink := func(f *wire.Frame) bool {
		var p struct {
			Seq int64 `json:"seq"`
		}
		_ = json.Unmarshal(f.Event.Event, &p)
		mu.Lock()
		seqs = append(seqs, p.Seq)
		n := len(seqs)
		mu.Unlock()
		if n == 1 {
			// Hold the replay after its first frame so a live publish has
			// every chance to overtake it.
			close(firstWritten)
			<-release
		}
		return true
	}

	subscribed := make(chan struct{})
	go func() {
		bus.subscribe("sub-1", "conn-1", []string{"jobs"}, map[string]int64{"jobs": 0}, sink)
		close(subscribed)
	}()
	<-firstWritten
	published := make(chan struct{})
	go func() {
		bus.publish("jobs", map[string]any{"type": "c"}) // seq 3, live
		close(published)
	}()
	time.Sleep(30 * time.Millisecond)
	close(release)
	<-subscribed
	<-published

	mu.Lock()
	got := append([]int64(nil), seqs...)
	mu.Unlock()
	want := []int64{1, 2, 3}
	if len(got) != len(want) {
		t.Fatalf("frames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frame order = %v, want replay (1,2) before the live event (3)", got)
		}
	}
}
