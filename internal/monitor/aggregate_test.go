package monitor

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

func TestAggregateGapsAndMeans(t *testing.T) {
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	var samples []health.Sample
	// Minute 0 and 1 have two samples each; minute 2 is empty; minute 3 has one.
	for _, m := range []struct {
		sec int
		cpu float64
	}{{0, 10}, {30, 20}, {60, 30}, {90, 40}, {180, 80}} {
		at := base.Add(time.Duration(m.sec) * time.Second)
		samples = append(samples, sampleAt(at, m.cpu))
	}
	series := Aggregate(samples, base, base.Add(5*time.Minute), time.Minute)
	if len(series) != len(FieldNames) {
		t.Fatalf("series = %d, want %d", len(series), len(FieldNames))
	}
	var cpu *Series
	for i := range series {
		if series[i].Field == "cpu" {
			cpu = &series[i]
		}
	}
	if cpu == nil {
		t.Fatal("no cpu series")
	}
	if len(cpu.Points) != 3 {
		t.Fatalf("points = %+v (an empty bucket must not become a point)", cpu.Points)
	}
	if cpu.Points[0].Vals["cpu"] != 15 || cpu.Points[0].N != 2 {
		t.Fatalf("first bucket = %+v", cpu.Points[0])
	}
	if cpu.Points[1].Vals["cpu"] != 35 || cpu.Points[1].N != 2 {
		t.Fatalf("second bucket = %+v", cpu.Points[1])
	}
	if cpu.Points[2].At != base.Add(3*time.Minute) || cpu.Points[2].Vals["cpu"] != 80 {
		t.Fatalf("third bucket = %+v", cpu.Points[2])
	}
	if len(cpu.Gaps) != 1 {
		t.Fatalf("gaps = %+v", cpu.Gaps)
	}
	gap := cpu.Gaps[0]
	if !gap.From.Equal(base.Add(2*time.Minute)) || !gap.To.Equal(base.Add(3*time.Minute)) {
		t.Fatalf("gap = %+v, want 10:02→10:03", gap)
	}
}

func TestAggregateNoPseudoZero(t *testing.T) {
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	samples := []health.Sample{
		{Time: base, OS: "linux", CPUPct: 10, Net: []health.NetIface{{Name: "eth0", RxBytes: 1000, TxBytes: 1000}}},
		{Time: base.Add(10 * time.Second), OS: "linux", CPUPct: 20, Net: []health.NetIface{{Name: "eth0", RxBytes: 3000, TxBytes: 2000}}},
	}
	series := Aggregate(samples, base, base.Add(time.Minute), 15*time.Second)
	byField := map[string]Series{}
	for _, s := range series {
		byField[s.Field] = s
	}
	rx := byField["net_rx"]
	if len(rx.Points) != 1 {
		t.Fatalf("net_rx points = %+v (the first sample has no rate and must not produce a 0 point)", rx.Points)
	}
	if rx.Points[0].Vals["net_rx"] != 200 {
		t.Fatalf("net_rx = %+v", rx.Points[0])
	}
	// A host that never answered TCP or procs has no series at all.
	if _, ok := byField["tcp_est"]; ok {
		t.Fatal("a nil TCP block must not become a zero series")
	}
	if _, ok := byField["procs"]; ok {
		t.Fatal("procs=0 (absent) must not become a zero series")
	}
}

func TestRatesDoesNotMutateInputAndHandlesReset(t *testing.T) {
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	in := []health.Sample{
		{Time: base, Net: []health.NetIface{{Name: "eth0", RxBytes: 1000, TxBytes: 100}}},
		{Time: base.Add(10 * time.Second), Net: []health.NetIface{{Name: "eth0", RxBytes: 2000, TxBytes: 200}}},
		{Time: base.Add(20 * time.Second), Net: []health.NetIface{{Name: "eth0", RxBytes: 10, TxBytes: 10}}},
	}
	out := Rates(in)
	if in[1].Net[0].RxBps != 0 || in[1].Net[0].HasRate {
		t.Fatalf("Rates mutated its input: %+v", in[1].Net[0])
	}
	if out[0].Net[0].HasRate {
		t.Fatal("the first sample has no rate")
	}
	if !out[1].Net[0].HasRate || out[1].Net[0].RxBps != 100 {
		t.Fatalf("second sample = %+v", out[1].Net[0])
	}
	if out[2].Net[0].HasRate {
		t.Fatalf("a counter reset must stay unknown: %+v", out[2].Net[0])
	}
}

func TestTrimHistoryStaysWithinBudget(t *testing.T) {
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	var samples []health.Sample
	for i := 0; i < 200; i++ {
		samples = append(samples, sampleAt(base.Add(time.Duration(i)*15*time.Second), float64(i%50)))
	}
	h := History{
		Host: "prod", Range: "24h", From: base, To: base.Add(time.Hour), StepS: 15,
		Series: Aggregate(samples, base, base.Add(time.Hour), 15*time.Second),
		Coverage: Coverage{
			First: base, Last: base.Add(time.Hour), Points: 200, Bytes: 1 << 20,
			Runs:  []Run{{Start: base, End: base.Add(time.Hour)}},
			Gaps:  []Gap{{From: base.Add(30 * time.Minute), To: base.Add(31 * time.Minute)}},
			State: StateOK,
		},
		Points: 200,
	}
	full, _ := json.Marshal(h)
	if len(full) <= 4096 {
		t.Fatalf("test setup is too small: %d bytes", len(full))
	}
	TrimHistory(&h, 4096)
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 4096 {
		t.Fatalf("trimmed history is %d bytes", len(b))
	}
	if h.Coverage.State != StateOK || h.Coverage.First.IsZero() {
		t.Fatalf("coverage lost its identity: %+v", h.Coverage)
	}
	// Points are dropped oldest-first, never invented.
	for _, s := range h.Series {
		for i := 1; i < len(s.Points); i++ {
			if s.Points[i].At.Before(s.Points[i-1].At) {
				t.Fatalf("series %s is out of order after trimming", s.Field)
			}
		}
	}
}
