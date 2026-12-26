package monitor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Run is one interval the client was alive and recording a host. It is a
// process interval, not a sampling instant: the panel reads runs.jsonl to tell
// "the client was not running" from "the client was running but no sample
// arrived".
type Run struct {
	ID    string    `json:"id,omitempty"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	PID   int       `json:"pid,omitempty"`
	App   string    `json:"app,omitempty"` // gui | agent
}

// Three-state verdict of a host's recording.
const (
	StateOK         = "ok"          // recording, samples arriving
	StateError      = "error"       // recording (or was just), samples not arriving
	StateNotRunning = "not_running" // the client was not running
)

// OpenRun appends the start of a run to runs.jsonl and returns its id.
func (s *Store) OpenRun(r Run) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	if r.ID == "" {
		r.ID = fmt.Sprintf("%d-%d", os.Getpid(), s.seq)
	}
	if r.Start.IsZero() {
		r.Start = time.Now()
	}
	if r.PID == 0 {
		r.PID = os.Getpid()
	}
	r.End = time.Time{}
	if err := s.appendRun(r); err != nil {
		return "", err
	}
	s.openRuns[r.ID] = r
	return r.ID, nil
}

// CloseRun appends the end of a run. An unknown id is a no-op: a run closed
// twice (or after a restart) must not fail the caller.
func (s *Store) CloseRun(id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.openRuns[id]
	if !ok {
		return nil
	}
	delete(s.openRuns, id)
	if at.IsZero() {
		at = time.Now()
	}
	r.End = at
	return s.appendRun(r)
}

func (s *Store) appendRun(r Run) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, runsFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("monitor: open %s: %w", path, err)
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReadRuns reads runs.jsonl. The file is append-only: a run is written when it
// opens and written again with its end when it closes, so the later line of
// the same id wins.
func (s *Store) ReadRuns() []Run {
	path := filepath.Join(s.dir, runsFile)
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	byID := map[string]Run{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Run
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			continue
		}
		if r.Start.IsZero() {
			continue
		}
		key := runKey(r)
		if _, seen := byID[key]; !seen {
			order = append(order, key)
		}
		// Later line wins, but an end is never dropped by a line without one.
		if prev, ok := byID[key]; ok && !prev.End.IsZero() && r.End.IsZero() {
			r.End = prev.End
		}
		byID[key] = r
	}
	out := make([]Run, 0, len(order))
	for _, key := range order {
		out = append(out, byID[key])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// runKey identifies a run: its id when it has one, else its start and pid (a
// hand-written runs.jsonl may omit the id).
func runKey(r Run) string {
	if r.ID != "" {
		return r.ID
	}
	return fmt.Sprintf("%s|%d", r.Start.Format(time.RFC3339Nano), r.PID)
}

// MergeRuns sorts the runs and merges overlapping or touching intervals. An
// open run (zero End) extends to now.
func MergeRuns(runs []Run, now time.Time) []Run {
	if len(runs) == 0 {
		return nil
	}
	sorted := append([]Run(nil), runs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start.Before(sorted[j].Start) })
	out := []Run{sorted[0]}
	for _, r := range sorted[1:] {
		last := &out[len(out)-1]
		lastEnd := last.End
		open := lastEnd.IsZero()
		if open {
			lastEnd = now
		}
		if !r.Start.After(lastEnd) {
			// Overlap or touch: extend.
			switch {
			case last.End.IsZero() || r.End.IsZero():
				last.End = time.Time{} // still open
			case r.End.After(last.End):
				last.End = r.End
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

// gapsFromRuns is every interval the client was not running: between two
// merged run intervals.
func gapsFromRuns(runs []Run, now time.Time) []Gap {
	merged := MergeRuns(runs, now)
	var gaps []Gap
	for i := 1; i < len(merged); i++ {
		prevEnd := merged[i-1].End
		if prevEnd.IsZero() {
			prevEnd = now
		}
		if merged[i].Start.After(prevEnd) {
			gaps = append(gaps, Gap{From: prevEnd, To: merged[i].Start})
		}
	}
	return gaps
}

// State is the three-state verdict from the run intervals alone: "ok" when a
// run covers now (still open, or ended within runGrace), else "not_running".
// "error" needs the sample times too, so Coverage refines it.
func State(runs []Run, now time.Time) string {
	for _, r := range runs {
		end := r.End
		if end.IsZero() {
			if now.Sub(r.Start) >= 0 {
				return StateOK
			}
			continue
		}
		if now.Sub(end) <= runGrace {
			return StateOK
		}
	}
	return StateNotRunning
}

// sampleGaps finds the intervals with no sample: between two consecutive
// samples whose distance is more than three times the typical interval (60s
// when there are too few samples to tell).
func sampleGaps(recs []record, now time.Time) []Gap {
	if len(recs) < 2 {
		return nil
	}
	deltas := make([]time.Duration, 0, len(recs)-1)
	for i := 1; i < len(recs); i++ {
		if d := recs[i].Sample.Time.Sub(recs[i-1].Sample.Time); d > 0 {
			deltas = append(deltas, d)
		}
	}
	if len(deltas) == 0 {
		return nil
	}
	sort.Slice(deltas, func(i, j int) bool { return deltas[i] < deltas[j] })
	typical := deltas[len(deltas)/2]
	threshold := 3 * typical
	if threshold < 60*time.Second {
		threshold = 60 * time.Second
	}
	var gaps []Gap
	for i := 1; i < len(recs); i++ {
		a, b := recs[i-1].Sample.Time, recs[i].Sample.Time
		if b.Sub(a) > threshold {
			gaps = append(gaps, Gap{From: a, To: b})
		}
	}
	return gaps
}

// mergeGaps sorts gaps and merges overlapping ones.
func mergeGaps(lists ...[]Gap) []Gap {
	var all []Gap
	for _, l := range lists {
		all = append(all, l...)
	}
	if len(all) == 0 {
		return nil
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].From.Before(all[j].From) })
	out := []Gap{all[0]}
	for _, g := range all[1:] {
		last := &out[len(out)-1]
		if !g.From.After(last.To) {
			if g.To.After(last.To) {
				last.To = g.To
			}
			continue
		}
		out = append(out, g)
	}
	return out
}
