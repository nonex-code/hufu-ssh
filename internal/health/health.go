// Package health turns one round trip to a remote host into normalized
// metrics, keeps a small ring of samples per session and derives the deltas,
// threshold levels and alerts the window and the AI tools show.
//
// It has no SSH dependency: the daemon hands it an ExecFunc, which keeps the
// parsers and the sampler policy testable without a server.
package health

import (
	"strings"
	"time"
)

// Connection states of a HealthSnapshot.
const (
	StateConnected    = "connected"
	StateSampling     = "sampling"
	StateDisconnected = "disconnected"
	StateNoSession    = "no_session"
)

// Collection statuses.
const (
	// StatusOK: every metric of the platform's collection method parsed.
	StatusOK = "ok"
	// StatusPartial: the host answered, but some metrics are missing.
	StatusPartial = "partial"
	// StatusUnsupported: the host is not Linux/Darwin; only what df and who
	// printed is available.
	StatusUnsupported = "unsupported"
	// StatusSampling: the first sample has not come back yet.
	StatusSampling = "sampling"
	// StatusError: collection failed (timeout, connection drop, ...).
	StatusError = "error"
	// StatusNoSession: nobody is connected to the host right now.
	StatusNoSession = "no_session"
)

// Threshold levels for a percentage.
const (
	LevelOK   = "ok"
	LevelWarn = "warn"
	LevelCrit = "crit"
)

// Default thresholds: 80% warns, 90% is critical.
const (
	DefaultWarn = 80
	DefaultCrit = 90
)

// Thresholds mark a usage percentage as warning or critical. One pair is used
// for CPU, memory, swap, disk and inode usage, so the window colours every
// meter the same way.
type Thresholds struct {
	Warn float64 `json:"warn"`
	Crit float64 `json:"crit"`
}

// DefaultThresholds is the 80/90 pair every host starts with.
func DefaultThresholds() Thresholds { return Thresholds{Warn: DefaultWarn, Crit: DefaultCrit} }

// Level classifies pct against the thresholds.
func (t Thresholds) Level(pct float64) string {
	switch {
	case pct >= t.Crit && t.Crit > 0:
		return LevelCrit
	case pct >= t.Warn && t.Warn > 0:
		return LevelWarn
	}
	return LevelOK
}

// Service is one of the host's critical services.
type Service struct {
	Name string `json:"name"`
	// State is systemd's ActiveState (active, inactive, failed, activating,
	// ...) or "unknown" when the unit does not exist (LoadState not-found) or
	// the host could not answer (no systemd, no systemctl). "unknown" is not
	// a failed service: it never raises an alert (issue #21).
	State string `json:"state"` // active | inactive | failed | ... | unknown
}

// Disk is one mounted filesystem.
type Disk struct {
	Mount      string  `json:"mount"`
	TotalKB    int64   `json:"total_kb"`
	UsedKB     int64   `json:"used_kb"`
	AvailKB    int64   `json:"avail_kb"`
	Pct        float64 `json:"pct"`
	Inodes     int64   `json:"inodes,omitempty"`
	InodesUsed int64   `json:"inodes_used,omitempty"`
	InodePct   float64 `json:"inode_pct,omitempty"`
}

// NetIface is one network interface's counters and, once two samples have
// been compared, the byte rates derived from them.
//
// RxBps/TxBps have no value on the first sample (or after an interface reset);
// HasRate says whether they do, so the window shows a dash instead of a fake
// 0 B/s. HasRate is never serialized: a persisted sample carries counters
// only, and history recomputes the rate from neighbouring samples.
type NetIface struct {
	Name    string  `json:"name"`
	RxBytes int64   `json:"rx_bytes,omitempty"`
	TxBytes int64   `json:"tx_bytes,omitempty"`
	RxErr   int64   `json:"rx_err,omitempty"`
	TxErr   int64   `json:"tx_err,omitempty"`
	RxDrops int64   `json:"rx_drops,omitempty"`
	TxDrops int64   `json:"tx_drops,omitempty"`
	RxBps   float64 `json:"rx_bps,omitempty"`
	TxBps   float64 `json:"tx_bps,omitempty"`
	HasRate bool    `json:"-"`
}

// TCPCounts is the socket count per TCP state.
type TCPCounts struct {
	Established int `json:"established"`
	TimeWait    int `json:"timewait"`
	Listen      int `json:"listen"`
}

// Proc is one process row of a deep sample.
type Proc struct {
	PID    int     `json:"pid"`
	Comm   string  `json:"comm"`
	CPUPct float64 `json:"cpu_pct"`
	MemPct float64 `json:"mem_pct"`
}

// DiskIO is the per-device throughput between two deep samples.
type DiskIO struct {
	Dev      string  `json:"dev"`
	ReadBps  float64 `json:"read_bps,omitempty"`
	WriteBps float64 `json:"write_bps,omitempty"`
	UtilPct  float64 `json:"util_pct,omitempty"`
}

// Deep is one deep-sampling round: top processes, disk IO and the open file
// handle count. It is opt-in (monitor.deep_interval): a nil Sample.Deep means
// deep sampling is off, and the window says so instead of showing zeros.
type Deep struct {
	At          time.Time `json:"at"`
	TopCPU      []Proc    `json:"top_cpu,omitempty"`
	TopMem      []Proc    `json:"top_mem,omitempty"`
	DiskIO      []DiskIO  `json:"disk_io,omitempty"`
	OpenFiles   int       `json:"open_files,omitempty"`
	Unsupported []string  `json:"unsupported,omitempty"`

	// counters keeps the raw /proc/diskstats counters of this round so the
	// next one can subtract them. Never serialized.
	counters map[string]diskCounter `json:"-"`
}

// Sample is one normalized collection point. Missing metrics are zero; the
// snapshot's status and the Unsupported list say whether the collection was
// complete. New fields are additive (omitempty), so older JSON consumers keep
// working.
type Sample struct {
	Time         time.Time `json:"ts"`
	OS           string    `json:"os"`
	CPUPct       float64   `json:"cpu_pct"`
	CPUUser      float64   `json:"cpu_user,omitempty"`
	CPUSys       float64   `json:"cpu_sys,omitempty"`
	CPUIowait    float64   `json:"cpu_iowait,omitempty"`
	CPUSteal     float64   `json:"cpu_steal,omitempty"`
	Cores        int       `json:"cores"`
	Load1        float64   `json:"load1"`
	Load5        float64   `json:"load5"`
	Load15       float64   `json:"load15"`
	MemTotalKB   int64     `json:"mem_total_kb"`
	MemUsedKB    int64     `json:"mem_used_kb"`
	MemAvailKB   int64     `json:"mem_avail_kb"`
	MemCachedKB  int64     `json:"mem_cached_kb,omitempty"`
	MemBuffersKB int64     `json:"mem_buffers_kb,omitempty"`
	MemSlabKB    int64     `json:"mem_slab_kb,omitempty"`
	MemPct       float64   `json:"mem_pct"`
	SwapTotalKB  int64     `json:"swap_total_kb"`
	SwapUsedKB   int64     `json:"swap_used_kb"`
	SwapPct      float64   `json:"swap_pct"`
	Disks        []Disk    `json:"disks,omitempty"`
	DiskPct      float64   `json:"disk_pct"`
	InodePct     float64   `json:"inode_pct"`
	UptimeS      int64     `json:"uptime_s"`
	Users        int       `json:"users"`
	Services     []Service `json:"services,omitempty"`
	// Net is every interface's counters; nil when the host has no
	// /sys/class/net (a non-Linux host).
	Net []NetIface `json:"net,omitempty"`
	// TCP is nil when the host could not answer the socket block: an absent
	// count is null, never 0.
	TCP         *TCPCounts `json:"tcp,omitempty"`
	Procs       int        `json:"procs,omitempty"`
	FailedUnits int        `json:"failed_units,omitempty"`
	OOMKill     int64      `json:"oom_kill,omitempty"`
	// Unsupported names the collections the host could not answer (no ss, no
	// systemctl, not Linux, ...): an absent metric is named, not shown as 0.
	Unsupported []string `json:"unsupported,omitempty"`
	Deep        *Deep    `json:"deep,omitempty"`
	// Raw is the collection output kept when the platform could not be
	// parsed: the window shows it instead of an empty panel.
	Raw string `json:"raw,omitempty"`
}

// Supports reports whether the named collection is listed as unsupported.
func (s Sample) Supports(block string) bool {
	for _, u := range s.Unsupported {
		if u == block {
			return false
		}
	}
	return true
}

// NetRate sums the interface byte rates. ok is false while no interface has a
// rate yet (the first sample), so callers show a dash instead of 0 B/s.
func (s Sample) NetRate() (rx, tx float64, ok bool) {
	for _, n := range s.Net {
		if !n.HasRate {
			continue
		}
		rx += n.RxBps
		tx += n.TxBps
		ok = true
	}
	return round1(rx), round1(tx), ok
}

// RateFrom fills RxBps/TxBps of every interface that prev also saw. A
// counter that went backwards (interface down and up again) or an interface
// with no earlier sample keeps HasRate false: unknown, not zero.
func (s *Sample) RateFrom(prev *Sample) {
	if s == nil || prev == nil {
		return
	}
	dt := s.Time.Sub(prev.Time).Seconds()
	if dt <= 0 {
		return
	}
	prevNet := make(map[string]NetIface, len(prev.Net))
	for _, n := range prev.Net {
		prevNet[n.Name] = n
	}
	for i := range s.Net {
		p, ok := prevNet[s.Net[i].Name]
		if !ok {
			continue
		}
		drx := s.Net[i].RxBytes - p.RxBytes
		dtx := s.Net[i].TxBytes - p.TxBytes
		if drx < 0 || dtx < 0 {
			continue
		}
		s.Net[i].RxBps = round1(float64(drx) / dt)
		s.Net[i].TxBps = round1(float64(dtx) / dt)
		s.Net[i].HasRate = true
	}
}

// IsLinux reports whether the sample came from the Linux collector.
func (s Sample) IsLinux() bool { return strings.EqualFold(s.OS, "linux") }

// DiskAt returns the disk mounted at mount.
func (s Sample) DiskAt(mount string) (Disk, bool) {
	for _, d := range s.Disks {
		if d.Mount == mount {
			return d, true
		}
	}
	return Disk{}, false
}

// Busiest returns the disk with the highest usage, and whether there was one.
func (s Sample) Busiest() (Disk, bool) {
	var best Disk
	ok := false
	for _, d := range s.Disks {
		if !ok || d.Pct > best.Pct {
			best, ok = d, true
		}
	}
	return best, ok
}

// BusiestInode returns the filesystem with the highest inode usage.
func (s Sample) BusiestInode() (Disk, bool) {
	var best Disk
	ok := false
	for _, d := range s.Disks {
		if d.Inodes <= 0 {
			continue
		}
		if !ok || d.InodePct > best.InodePct {
			best, ok = d, true
		}
	}
	return best, ok
}

// ServiceState reports the last known state of a service.
func (s Sample) ServiceState(name string) (string, bool) {
	for _, sv := range s.Services {
		if sv.Name == name {
			return sv.State, true
		}
	}
	return "", false
}

// Result is one parsed collection round.
type Result struct {
	Sample Sample
	Status string
	Reason string
}

// Delta compares one metric now, with the previous sample and with the first
// sample of the session.
type Delta struct {
	Field      string  `json:"field"`
	Current    float64 `json:"current"`
	Prev       float64 `json:"prev"`
	SincePrev  float64 `json:"since_prev"`
	SinceStart float64 `json:"since_start"`
	Unit       string  `json:"unit,omitempty"`
}

// Snapshot is the unified health structure the GUI, the AI tool and the MCP
// tool all read (proto.HealthSnapshot aliases it).
type Snapshot struct {
	Host            string     `json:"host"`
	SessionID       string     `json:"session_id,omitempty"`
	TS              time.Time  `json:"ts"`
	Current         *Sample    `json:"current,omitempty"`
	Samples         []Sample   `json:"samples,omitempty"`
	Deltas          []Delta    `json:"deltas,omitempty"`
	Thresholds      Thresholds `json:"thresholds"`
	ConnectionState string     `json:"connection_state"`
	Status          string     `json:"status"`
	Reason          string     `json:"reason,omitempty"`
	Source          string     `json:"source,omitempty"`
	IntervalS       int        `json:"interval_s,omitempty"`
	Total           int        `json:"total,omitempty"`
	Alerts          []Alert    `json:"alerts,omitempty"`
	// Notify says whether this host opted into desktop notifications; the
	// in-app banner shows regardless.
	Notify bool `json:"notify,omitempty"`
}

// pctOf is used, 0-100, rounded to one decimal for a stable wire format.
func pctOf(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	v := float64(used) * 100 / float64(total)
	return round1(v)
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

// round2 rounds to two decimals, for load averages.
func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
