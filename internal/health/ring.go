package health

import (
	"sort"
	"sync"
	"time"
)

// DefaultRetain is the number of samples a session keeps: 120 points, thirty
// minutes at the 15s interval.
const DefaultRetain = 120

// Ring is the in-memory sample buffer of one session. It is bounded: once
// full, the oldest sample is dropped, so a forgotten tab cannot grow without
// limit.
type Ring struct {
	mu       sync.Mutex
	size     int
	buf      []Sample
	baseline *Sample
}

// NewRing builds a ring of at most n samples.
func NewRing(n int) *Ring {
	if n <= 0 {
		n = DefaultRetain
	}
	return &Ring{size: n}
}

// Add appends a sample, dropping the oldest when the ring is full.
func (r *Ring) Add(s Sample) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) == 0 && r.baseline == nil {
		b := s
		r.baseline = &b
	}
	if len(r.buf) >= r.size {
		copy(r.buf, r.buf[1:])
		r.buf = r.buf[:len(r.buf)-1]
	}
	r.buf = append(r.buf, s)
}

// Samples copies the buffer, oldest first.
func (r *Ring) Samples() []Sample {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Sample, len(r.buf))
	copy(out, r.buf)
	return out
}

// Baseline returns the first sample of the session, even after the ring has
// evicted it. It is the correct "since session start" reference.
func (r *Ring) Baseline() *Sample {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.baseline == nil {
		return nil
	}
	b := *r.baseline
	return &b
}

// Len reports how many samples the ring holds.
func (r *Ring) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.buf)
}

// Cap reports the ring's bound.
func (r *Ring) Cap() int {
	if r == nil {
		return 0
	}
	return r.size
}

// Deltas compares the newest sample with the one before and with the first
// sample of the session. samples is oldest first; nil means "no data yet".
func Deltas(samples []Sample) []Delta {
	return DeltasWithBaseline(samples, nil)
}

// DeltasWithBaseline is Deltas with an explicit session-start sample. The
// ring keeps its first sample after eviction so SinceStart does not slide.
func DeltasWithBaseline(samples []Sample, baseline *Sample) []Delta {
	if len(samples) == 0 {
		return nil
	}
	cur := samples[len(samples)-1]
	prev := cur
	if len(samples) > 1 {
		prev = samples[len(samples)-2]
	}
	start := samples[0]
	if baseline != nil {
		start = *baseline
	}

	fields := []struct {
		name  string
		unit  string
		value func(Sample) float64
	}{
		{"cpu", "%", func(s Sample) float64 { return s.CPUPct }},
		{"load1", "", func(s Sample) float64 { return s.Load1 }},
		{"mem", "%", func(s Sample) float64 { return s.MemPct }},
		{"swap", "%", func(s Sample) float64 { return s.SwapPct }},
		{"disk", "%", func(s Sample) float64 { return s.DiskPct }},
		{"inode", "%", func(s Sample) float64 { return s.InodePct }},
		{"uptime", "s", func(s Sample) float64 { return float64(s.UptimeS) }},
	}
	out := make([]Delta, 0, len(fields))
	for _, f := range fields {
		c := f.value(cur)
		out = append(out, Delta{
			Field:      f.name,
			Unit:       f.unit,
			Current:    c,
			Prev:       f.value(prev),
			SincePrev:  c - f.value(prev),
			SinceStart: c - f.value(start),
		})
	}
	return out
}

// TopChanges returns the n deltas with the largest absolute change since the
// previous sample. A session with one sample has no change to report, so it
// ranks by the current value instead, which keeps the row stable.
func TopChanges(deltas []Delta, n int) []Delta {
	if n <= 0 {
		return nil
	}
	out := make([]Delta, len(deltas))
	copy(out, deltas)
	oneSample := true
	for _, d := range deltas {
		if d.SincePrev != 0 {
			oneSample = false
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if oneSample {
			return out[i].Current > out[j].Current
		}
		return abs(out[i].SincePrev) > abs(out[j].SincePrev)
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// BuildSnapshot assembles the unified structure from the sample buffer.
func BuildSnapshot(host, sessionID string, samples []Sample, th Thresholds, state, status, reason, source string, interval time.Duration, baseline ...*Sample) Snapshot {
	var base *Sample
	if len(baseline) > 0 {
		base = baseline[0]
	}
	snap := Snapshot{
		Host:            host,
		SessionID:       sessionID,
		TS:              time.Now(),
		Samples:         samples,
		Deltas:          DeltasWithBaseline(samples, base),
		Thresholds:      th,
		ConnectionState: state,
		Status:          status,
		Reason:          reason,
		Source:          source,
		IntervalS:       int(interval / time.Second),
		Total:           len(samples),
	}
	if len(samples) > 0 {
		cur := samples[len(samples)-1]
		snap.Current = &cur
		snap.TS = cur.Time
	}
	return snap
}

// NoSessionSnapshot is the explicit answer to a health tool asked about a host
// nobody is connected to: who, when, why, and what to do next.
func NoSessionSnapshot(host, sessionID string, ts time.Time, th Thresholds) Snapshot {
	reason := "no active session for host " + host + "; connect to it in the hufu-ssh window first"
	if sessionID != "" {
		reason = "session " + sessionID + " is not active; connect to host " + host + " in the hufu-ssh window first"
	}
	return Snapshot{
		Host:            host,
		SessionID:       sessionID,
		TS:              ts,
		Thresholds:      th,
		ConnectionState: StateNoSession,
		Status:          StatusNoSession,
		Reason:          reason,
		Source:          "daemon session sampler",
	}
}
