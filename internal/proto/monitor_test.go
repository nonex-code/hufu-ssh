package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
)

func TestMonitorHistoryRequestRoundTrip(t *testing.T) {
	req := Request{Op: OpMonitorHistory, Host: "web", Range: "24h", SinceS: 1700000000, UntilS: 1700086400, StepS: 300}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"range":"24h"`, `"since_s":1700000000`, `"until_s":1700086400`, `"step_s":300`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("request JSON is missing %s: %s", key, b)
		}
	}
	var back Request
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Op != OpMonitorHistory || back.Range != "24h" || back.SinceS != 1700000000 || back.StepS != 300 {
		t.Fatalf("round trip lost fields: %+v", back)
	}
	// Deleting history is its own op, not a flag smuggled into the read-only
	// request: a history request has no field that can purge.
	if strings.Contains(string(b), "purge") {
		t.Fatalf("a history request must not carry a purge flag: %s", b)
	}
	if OpMonitorPurge == OpMonitorHistory || OpMonitorPurge == "" {
		t.Fatalf("OpMonitorPurge = %q", OpMonitorPurge)
	}
	purge, err := json.Marshal(Request{Op: OpMonitorPurge, Host: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(purge), `"op":"monitor_purge"`) {
		t.Fatalf("purge request = %s", purge)
	}
}

func TestMonitorHistoryOnlyOnMonitorOpResponse(t *testing.T) {
	ts := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	hist := MonitorHistory{
		Host: "web", Range: "1h", From: ts, To: ts.Add(time.Hour), StepS: 60,
		Series: []monitor.Series{{Field: "cpu", Points: []monitor.Point{{At: ts, Vals: map[string]float64{"cpu": 12.5}, N: 2}}}},
		Coverage: monitor.Coverage{
			First: ts, Last: ts.Add(time.Hour), Points: 120, Bytes: 4096,
			State: monitor.StateOK,
		},
		Points: 120,
	}
	b, err := json.Marshal(Response{OK: true, Host: "web", Monitor: &hist})
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, key := range []string{`"monitor"`, `"coverage"`, `"series"`, `"state":"ok"`, `"step_s":60`} {
		if !strings.Contains(js, key) {
			t.Fatalf("response JSON is missing %s: %s", key, js)
		}
	}
	// A health answer never grows a monitor field, and the snapshot never
	// grows a coverage field (its size contract is bounded separately).
	snap := HealthSnapshot{Host: "web", TS: ts, Thresholds: health.DefaultThresholds()}
	b, err = json.Marshal(Response{OK: true, Host: "web", Health: &snap})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"monitor"`) {
		t.Fatalf("health response carries monitor: %s", b)
	}
	b, _ = json.Marshal(snap)
	if strings.Contains(string(b), `"coverage"`) {
		t.Fatalf("HealthSnapshot carries coverage: %s", b)
	}
}
