package health

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// MaxToolBytes is the cap on what a health tool returns to a model. The
// snapshot is trimmed (oldest samples first, then the raw fallback) rather than
// truncated mid-JSON, so the model always gets parseable data.
const MaxToolBytes = 12 * 1024

// EncodeSnapshot renders a snapshot as compact JSON, bounded to maxBytes.
func EncodeSnapshot(s Snapshot, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxToolBytes
	}
	trimmed := s
	trimmed.Samples = append([]Sample{}, s.Samples...)
	for {
		b, err := marshal(trimmed)
		if err != nil {
			return nil, err
		}
		if len(b) <= maxBytes {
			return b, nil
		}
		switch {
		case len(trimmed.Samples) > 1:
			trimmed.Samples = trimmed.Samples[1:]
		case trimmed.Current != nil && trimmed.Current.Raw != "":
			cur := *trimmed.Current
			cur.Raw = ""
			trimmed.Current = &cur
			trimmed.Samples = nil
		case trimmed.Current != nil:
			trimmed.Current = nil
			trimmed.Samples = nil
			trimmed.Deltas = nil
			trimmed.Alerts = nil
		default:
			return nil, fmt.Errorf("health: snapshot cannot be bounded to %d bytes", maxBytes)
		}
	}
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// TrimSnapshot drops the oldest samples (then the raw fallback) until the
// snapshot fits maxBytes as JSON. The snapshot stays valid; only history is
// lost, and Total keeps saying how many points the session actually has.
func TrimSnapshot(s *Snapshot, maxBytes int) {
	if s == nil {
		return
	}
	if maxBytes <= 0 {
		maxBytes = MaxToolBytes
	}
	for {
		b, err := marshal(*s)
		if err != nil || len(b) <= maxBytes {
			return
		}
		total := s.Total
		switch {
		case len(s.Samples) > 1:
			s.Samples = s.Samples[1:]
		case s.Current != nil && s.Current.Raw != "":
			cur := *s.Current
			cur.Raw = ""
			s.Current = &cur
			s.Samples = nil
		default:
			s.Samples = nil
			s.Current = nil
			s.Deltas = nil
			s.Alerts = nil
			s.Total = total
			return
		}
	}
}

// SnapshotJSON is the pretty form the window's export writes.
func SnapshotJSON(s Snapshot) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// SamplesCSV is the spreadsheet form: one row per sample. The first 15
// columns are the original contract and keep their order; the monitoring
// columns are appended after them, so an existing script reading by position
// keeps working.
func SamplesCSV(samples []Sample) ([]byte, error) {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	header := []string{
		"ts", "os", "cpu_pct", "cores", "load1", "load5", "load15",
		"mem_pct", "mem_used_kb", "mem_total_kb", "swap_pct",
		"disk_pct", "inode_pct", "uptime_s", "users",
		"cpu_user", "cpu_sys", "cpu_iowait", "cpu_steal",
		"mem_cached_kb", "mem_buffers_kb", "mem_slab_kb",
		"net_rx_bps", "net_tx_bps", "tcp_established", "tcp_timewait", "tcp_listen",
		"procs", "failed_units", "oom_kill",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}
	for _, s := range samples {
		rx, tx, hasNet := s.NetRate()
		netRx, netTx := "", ""
		if hasNet {
			netRx, netTx = f(rx), f(tx)
		}
		tcpEst, tcpTw, tcpListen := "", "", ""
		if s.TCP != nil {
			tcpEst = strconv.Itoa(s.TCP.Established)
			tcpTw = strconv.Itoa(s.TCP.TimeWait)
			tcpListen = strconv.Itoa(s.TCP.Listen)
		}
		row := []string{
			s.Time.Format("2006-01-02T15:04:05Z07:00"),
			s.OS,
			f(s.CPUPct), strconv.Itoa(s.Cores),
			f(s.Load1), f(s.Load5), f(s.Load15),
			f(s.MemPct), strconv.FormatInt(s.MemUsedKB, 10), strconv.FormatInt(s.MemTotalKB, 10),
			f(s.SwapPct), f(s.DiskPct), f(s.InodePct),
			strconv.FormatInt(s.UptimeS, 10), strconv.Itoa(s.Users),
			f(s.CPUUser), f(s.CPUSys), f(s.CPUIowait), f(s.CPUSteal),
			strconv.FormatInt(s.MemCachedKB, 10), strconv.FormatInt(s.MemBuffersKB, 10), strconv.FormatInt(s.MemSlabKB, 10),
			netRx, netTx, tcpEst, tcpTw, tcpListen,
			strconv.Itoa(s.Procs), strconv.Itoa(s.FailedUnits), strconv.FormatInt(s.OOMKill, 10),
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func f(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// RedactSnapshot replaces every known secret in the text a snapshot carries.
// Samples are structured numbers, but Raw and alerts echo remote output, and
// that is where a secret could leak.
func RedactSnapshot(s *Snapshot, secrets []string) {
	if s == nil || len(secrets) == 0 {
		return
	}
	scrub := func(in string) string {
		for _, sec := range secrets {
			if sec != "" {
				in = strings.ReplaceAll(in, sec, "***")
			}
		}
		return in
	}
	if s.Reason != "" {
		s.Reason = scrub(s.Reason)
	}
	if s.Current != nil {
		s.Current.Raw = scrub(s.Current.Raw)
	}
	for i := range s.Samples {
		s.Samples[i].Raw = scrub(s.Samples[i].Raw)
	}
	for i := range s.Alerts {
		s.Alerts[i].Message = scrub(s.Alerts[i].Message)
	}
}
