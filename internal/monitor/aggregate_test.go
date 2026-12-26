package monitor

import (
	"encoding/json"
	"strconv"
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

// bigHistory builds a history of the shape a real answer has: every field the
// aggregator produces, one point per bucket across span at step.
func bigHistory(span, step time.Duration) History {
	base := time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)
	var samples []health.Sample
	for at := base; !at.After(base.Add(span)); at = at.Add(15 * time.Second) {
		samples = append(samples, sampleAt(at, float64(at.Minute()%50)))
	}
	return History{
		Host: "prod", Range: "24h", From: base, To: base.Add(span), StepS: int(step / time.Second),
		Series: Aggregate(samples, base, base.Add(span), step),
		Coverage: Coverage{
			First: base, Last: base.Add(span), Points: len(samples), Bytes: 1 << 20,
			Runs: []Run{{Start: base, End: base.Add(span)}}, State: StateOK,
		},
		Points: len(samples),
	}
}

// TestTrimHistoryLargeShapesStayFast locks the regression the review found: the
// first version dropped one point per marshal (O(n²)), which took 5.5s for the
// 16 × 240 shape and minutes for 16 × 1440. Trimming must take a handful of
// marshals.
func TestTrimHistoryLargeShapesStayFast(t *testing.T) {
	for _, tc := range []struct {
		name    string
		span    time.Duration
		step    time.Duration
		budget  int
		maxWait time.Duration
	}{
		{"16 fields × 240 buckets (4h at --step 1m)", 4 * time.Hour, time.Minute, 10240, 2 * time.Second},
		{"16 fields × 1440 buckets (24h at --step 1m)", 24 * time.Hour, time.Minute, 10240, 3 * time.Second},
	} {
		h := bigHistory(tc.span, tc.step)
		total := 0
		for _, s := range h.Series {
			total += len(s.Points)
		}
		if total < len(FieldNames)*240 {
			t.Fatalf("%s: test shape is too small (%d points)", tc.name, total)
		}
		full, _ := json.Marshal(h)
		if len(full) < 50*1024 {
			t.Fatalf("%s: test shape is too small (%d bytes)", tc.name, len(full))
		}
		// The newest point of each series is the one that must survive: trimming
		// drops from the head.
		tails := map[string]time.Time{}
		for _, s := range h.Series {
			if len(s.Points) > 0 {
				tails[s.Field] = s.Points[len(s.Points)-1].At
			}
		}

		start := time.Now()
		TrimHistory(&h, tc.budget)
		elapsed := time.Since(start)
		if elapsed > tc.maxWait {
			t.Fatalf("%s: TrimHistory took %v (want under %v)", tc.name, elapsed, tc.maxWait)
		}
		t.Logf("%s: %d points, %d bytes → %d bytes in %v", tc.name, total, len(full), mustJSONLen(h), elapsed)

		if got := mustJSONLen(h); got > tc.budget {
			t.Fatalf("%s: trimmed history is %d bytes, budget %d", tc.name, got, tc.budget)
		}
		// Every series keeps its newest point: trimming drops from the head in
		// turn, never from the tail and never invents a point.
		if h.Coverage.State != StateOK || h.Coverage.First.IsZero() {
			t.Fatalf("%s: coverage lost its identity: %+v", tc.name, h.Coverage)
		}
		if len(h.Series) != len(tails) {
			t.Fatalf("%s: %d series left, want %d", tc.name, len(h.Series), len(tails))
		}
		for _, s := range h.Series {
			if len(s.Points) == 0 {
				t.Fatalf("%s: series %s lost every point", tc.name, s.Field)
			}
			if got := s.Points[len(s.Points)-1].At; !got.Equal(tails[s.Field]) {
				t.Fatalf("%s: series %s ends at %v, want its newest %v", tc.name, s.Field, got, tails[s.Field])
			}
			for i := 1; i < len(s.Points); i++ {
				if s.Points[i].At.Before(s.Points[i-1].At) {
					t.Fatalf("%s: series %s is out of order", tc.name, s.Field)
				}
			}
		}
	}
}

// TestTrimHistoryDropsEmptySeries: once the points are gone, a series with
// nothing left is removed too, so a history with more series than the
// aggregator produces still converges on the budget.
func TestTrimHistoryDropsEmptySeries(t *testing.T) {
	base := time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)
	h := History{Host: "prod", Range: "all", Coverage: Coverage{State: StateOK}}
	for i := 0; i < 200; i++ {
		h.Series = append(h.Series, Series{
			Field:  "f" + strconv.Itoa(i),
			Points: []Point{{At: base, Vals: map[string]float64{"x": float64(i)}, N: 1}},
		})
	}
	TrimHistory(&h, 1024)
	if got := mustJSONLen(h); got > 1024 {
		t.Fatalf("trimmed history is %d bytes", got)
	}
	for _, s := range h.Series {
		if len(s.Points) == 0 {
			t.Fatalf("an empty series survived: %s", s.Field)
		}
	}
}

func mustJSONLen(h History) int {
	b, err := json.Marshal(h)
	if err != nil {
		return -1
	}
	return len(b)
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
