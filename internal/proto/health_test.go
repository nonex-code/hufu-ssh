package proto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

func TestHealthRequestFieldsRoundTrip(t *testing.T) {
	in := Request{Op: OpHealth, Host: "prod", SessionID: "prod#1"}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Request
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Op != OpHealth || out.SessionID != "prod#1" || out.Host != "prod" {
		t.Fatalf("request = %+v", out)
	}

	sample, err := json.Marshal(Request{Op: OpSample, Host: "prod", Samples: 3, Interval: 10, Timeout: 60})
	if err != nil {
		t.Fatal(err)
	}
	var sp Request
	if err := json.Unmarshal(sample, &sp); err != nil {
		t.Fatal(err)
	}
	if sp.Samples != 3 || sp.Interval != 10 || sp.Timeout != 60 {
		t.Fatalf("sample request = %+v", sp)
	}
}

func TestHealthSnapshotOnResponse(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	snap := health.Snapshot{
		Host: "prod", SessionID: "prod#1", TS: now,
		Thresholds:      health.DefaultThresholds(),
		ConnectionState: health.StateConnected, Status: health.StatusOK,
		Current: &health.Sample{Time: now, OS: "linux", CPUPct: 12.5},
		Deltas:  []health.Delta{{Field: "cpu", Current: 12.5, SincePrev: 2.5}},
	}
	b, err := json.Marshal(Response{OK: true, Action: OpHealth, Host: "prod", Health: &snap})
	if err != nil {
		t.Fatal(err)
	}
	var out Response
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Health == nil || out.Health.Host != "prod" || out.Health.Current == nil {
		t.Fatalf("response = %+v", out)
	}
	if out.Health.Current.CPUPct != 12.5 || out.Health.Deltas[0].Field != "cpu" {
		t.Fatalf("snapshot = %+v", out.Health)
	}
	if out.Health.Thresholds.Crit != 90 || out.Health.SessionID != "prod#1" {
		t.Fatalf("snapshot = %+v", out.Health)
	}
}
