package health

import (
	"testing"
	"time"
)

func TestRingKeepsSessionBaselineAfterEviction(t *testing.T) {
	r := NewRing(3)
	for i := 0; i < 5; i++ {
		r.Add(Sample{UptimeS: int64(100 + i*100)})
	}
	base := r.Baseline()
	if base == nil || base.UptimeS != 100 {
		t.Fatalf("baseline = %+v", base)
	}
	snap := BuildSnapshot("prod", "s1", r.Samples(), DefaultThresholds(),
		StateConnected, StatusOK, "", "test", 15*time.Second, base)
	for _, d := range snap.Deltas {
		if d.Field == "uptime" {
			if d.SinceStart != 400 {
				t.Fatalf("SinceStart = %v, want 400", d.SinceStart)
			}
			return
		}
	}
	t.Fatal("uptime delta missing")
}
