package monitor

import (
	"encoding/json"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

// Point is one aggregated bucket: the mean of the raw samples inside it, when
// it starts, and how many raw samples it holds.
type Point struct {
	At   time.Time          `json:"at"`
	Vals map[string]float64 `json:"vals,omitempty"`
	N    int                `json:"n"`
}

// Gap is an interval without samples inside a series: the line breaks there.
// Gaps are never interpolated and never filled with zeros.
type Gap struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Series is one metric over the aggregator's points, with the gaps where the
// line has to break.
type Series struct {
	Field  string  `json:"field"`
	Points []Point `json:"points,omitempty"`
	Gaps   []Gap   `json:"gaps,omitempty"`
}

// FieldNames is every metric the aggregator yields, in the order the panel
// and the CLI list them.
var FieldNames = []string{
	"cpu", "load1", "load5", "load15", "mem", "swap", "disk", "inode",
	"net_rx", "net_tx", "tcp_est", "tcp_tw", "tcp_listen",
	"procs", "failed_units", "oom_kill",
}

// fieldValue reads one metric out of a sample. ok is false when the sample
// does not have the metric (the first sample has no network rate, a host
// without ss has no TCP counts): a missing value must not become zero.
func fieldValue(s health.Sample, field string) (float64, bool) {
	switch field {
	case "cpu":
		return s.CPUPct, true
	case "load1":
		return s.Load1, true
	case "load5":
		return s.Load5, true
	case "load15":
		return s.Load15, true
	case "mem":
		return s.MemPct, true
	case "swap":
		return s.SwapPct, true
	case "disk":
		return s.DiskPct, true
	case "inode":
		return s.InodePct, true
	case "net_rx":
		rx, _, ok := s.NetRate()
		return rx, ok
	case "net_tx":
		_, tx, ok := s.NetRate()
		return tx, ok
	case "tcp_est":
		if s.TCP == nil {
			return 0, false
		}
		return float64(s.TCP.Established), true
	case "tcp_tw":
		if s.TCP == nil {
			return 0, false
		}
		return float64(s.TCP.TimeWait), true
	case "tcp_listen":
		if s.TCP == nil {
			return 0, false
		}
		return float64(s.TCP.Listen), true
	case "procs":
		if !s.Supports("procs") || s.Procs == 0 {
			return 0, false
		}
		return float64(s.Procs), true
	case "failed_units":
		if !s.Supports("failedunits") {
			return 0, false
		}
		return float64(s.FailedUnits), true
	case "oom_kill":
		if !s.Supports("vmstat") {
			return 0, false
		}
		return float64(s.OOMKill), true
	}
	return 0, false
}

// Rates fills the interface rates of each sample from its predecessor. A
// persisted sample carries cumulative counters only, so history recomputes
// the rate instead of trusting a saved 0; the first sample of the slice and a
// counter that went backwards keep HasRate false (a dash, not 0 B/s).
//
// The input slice is not modified: the samples are copied (including their
// interface slices) before the rates are written.
func Rates(samples []health.Sample) []health.Sample {
	out := make([]health.Sample, len(samples))
	for i, s := range samples {
		if len(s.Net) > 0 {
			s.Net = append([]health.NetIface(nil), s.Net...)
			for j := range s.Net {
				s.Net[j].RxBps, s.Net[j].TxBps, s.Net[j].HasRate = 0, 0, false
			}
		}
		out[i] = s
	}
	for i := 1; i < len(out); i++ {
		out[i].RateFrom(&out[i-1])
	}
	return out
}

// Aggregate buckets samples by step and averages each metric inside a bucket.
// A bucket with no samples produces no point; the gap between two points more
// than one bucket apart is recorded in Series.Gaps. Nothing is interpolated
// and no empty bucket becomes a zero.
func Aggregate(samples []health.Sample, from, to time.Time, step time.Duration) []Series {
	if step <= 0 {
		step = time.Minute
	}
	if len(samples) == 0 {
		return nil
	}
	// Rates are derived from neighbouring samples, not stored.
	rates := Rates(samples)
	if from.IsZero() {
		from = rates[0].Time
	}
	// The bucket grid starts at from; samples before it are outside the range.
	type acc struct {
		sum, count float64
		n          int
	}
	type fieldAcc struct {
		buckets map[int]*acc
	}
	fields := make(map[string]*fieldAcc, len(FieldNames))
	for _, name := range FieldNames {
		fields[name] = &fieldAcc{buckets: map[int]*acc{}}
	}
	inRange := 0
	for _, s := range rates {
		if s.Time.Before(from) {
			continue
		}
		if !to.IsZero() && s.Time.After(to) {
			continue
		}
		inRange++
		idx := int(s.Time.Sub(from) / step)
		for _, name := range FieldNames {
			v, ok := fieldValue(s, name)
			if !ok {
				continue
			}
			fa := fields[name]
			a := fa.buckets[idx]
			if a == nil {
				a = &acc{}
				fa.buckets[idx] = a
			}
			a.sum += v
			a.count++
			a.n++
		}
	}
	if inRange == 0 {
		return nil
	}
	out := make([]Series, 0, len(FieldNames))
	for _, name := range FieldNames {
		fa := fields[name]
		if len(fa.buckets) == 0 {
			continue
		}
		idxs := make([]int, 0, len(fa.buckets))
		for idx := range fa.buckets {
			idxs = append(idxs, idx)
		}
		sortInts(idxs)
		ser := Series{Field: name}
		for i, idx := range idxs {
			a := fa.buckets[idx]
			at := from.Add(time.Duration(idx) * step)
			ser.Points = append(ser.Points, Point{
				At:   at,
				Vals: map[string]float64{name: round2(a.sum / a.count)},
				N:    a.n,
			})
			if i > 0 {
				prev := idxs[i-1]
				if idx-prev > 1 {
					ser.Gaps = append(ser.Gaps, Gap{
						From: from.Add(time.Duration(prev+1) * step),
						To:   at,
					})
				}
			}
		}
		out = append(out, ser)
	}
	return out
}

func sortInts(v []int) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// History is the answer to a monitor history query: what range was asked, the
// aggregated series, the coverage and the point count. proto.MonitorHistory
// is an alias of this type, so the wire shape lives in one place.
type History struct {
	Host     string    `json:"host"`
	Range    string    `json:"range"` // realtime | 1h | 24h | 7d | all
	From     time.Time `json:"from,omitempty"`
	To       time.Time `json:"to,omitempty"`
	StepS    int       `json:"step_s,omitempty"`
	Series   []Series  `json:"series,omitempty"`
	Coverage Coverage  `json:"coverage"`
	Points   int       `json:"points"`
}

// TrimHistory drops the oldest points, then empty series, then the runs and
// gaps, keeping the history within maxBytes as JSON, the same way
// TrimSnapshot bounds a snapshot. Coverage keeps First/Last/State when
// everything else is gone.
//
// Points are dropped in batches estimated from the overshoot (the loop runs a
// handful of marshals, not one per dropped point): a real 24h answer has 16
// series × 240 buckets, and trimming it one point at a time would marshal the
// whole document thousands of times.
func TrimHistory(h *History, maxBytes int) {
	if h == nil {
		return
	}
	if maxBytes <= 0 {
		maxBytes = health.MaxToolBytes
	}
	for {
		b, err := json.Marshal(*h)
		if err != nil || len(b) <= maxBytes {
			return
		}
		total := 0
		for i := range h.Series {
			total += len(h.Series[i].Points)
		}
		if total > 0 {
			// Estimate how many points the overshoot is worth. Per-point size
			// is measured including the document's fixed overhead, so the
			// estimate errs on the side of dropping too few, never too many
			// (the next round corrects it).
			perPoint := len(b) / total
			if perPoint < 1 {
				perPoint = 1
			}
			drop := (len(b)-maxBytes)/perPoint + 1
			if drop > total {
				drop = total
			}
			dropOldestPoints(h, drop)
			continue
		}
		if dropEmptySeries(h) {
			continue
		}
		if len(h.Coverage.Runs) > 0 {
			h.Coverage.Runs = nil
			continue
		}
		dropped := false
		for i := range h.Series {
			if len(h.Series[i].Gaps) > 0 {
				h.Series[i].Gaps = nil
				dropped = true
				break
			}
		}
		if dropped {
			continue
		}
		if len(h.Coverage.Gaps) > 0 {
			h.Coverage.Gaps = nil
			continue
		}
		if h.Coverage.Bytes != 0 {
			h.Coverage.Bytes = 0
			continue
		}
		return
	}
}

// dropOldestPoints removes k points, one from each series in turn so the
// series stay aligned in time.
func dropOldestPoints(h *History, k int) {
	for k > 0 {
		progress := false
		for i := range h.Series {
			if k == 0 {
				return
			}
			if len(h.Series[i].Points) == 0 {
				continue
			}
			h.Series[i].Points = h.Series[i].Points[1:]
			if len(h.Series[i].Points) == 0 {
				h.Series[i].Gaps = nil
			}
			k--
			progress = true
		}
		if !progress {
			return
		}
	}
}

// dropEmptySeries removes series that have no points left, so a history with
// more series than the aggregator produces still converges.
func dropEmptySeries(h *History) bool {
	kept := h.Series[:0]
	changed := false
	for _, s := range h.Series {
		if len(s.Points) == 0 {
			changed = true
			continue
		}
		kept = append(kept, s)
	}
	h.Series = kept
	return changed
}
