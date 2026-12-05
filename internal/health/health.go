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
	Name  string `json:"name"`
	State string `json:"state"` // active | inactive | failed | unknown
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

// Sample is one normalized collection point. Missing metrics are zero; the
// snapshot's status says whether the collection was complete.
type Sample struct {
	Time        time.Time `json:"ts"`
	OS          string    `json:"os"`
	CPUPct      float64   `json:"cpu_pct"`
	Cores       int       `json:"cores"`
	Load1       float64   `json:"load1"`
	Load5       float64   `json:"load5"`
	Load15      float64   `json:"load15"`
	MemTotalKB  int64     `json:"mem_total_kb"`
	MemUsedKB   int64     `json:"mem_used_kb"`
	MemAvailKB  int64     `json:"mem_avail_kb"`
	MemPct      float64   `json:"mem_pct"`
	SwapTotalKB int64     `json:"swap_total_kb"`
	SwapUsedKB  int64     `json:"swap_used_kb"`
	SwapPct     float64   `json:"swap_pct"`
	Disks       []Disk    `json:"disks,omitempty"`
	DiskPct     float64   `json:"disk_pct"`
	InodePct    float64   `json:"inode_pct"`
	UptimeS     int64     `json:"uptime_s"`
	Users       int       `json:"users"`
	Services    []Service `json:"services,omitempty"`
	// Raw is the collection output kept when the platform could not be
	// parsed: the window shows it instead of an empty panel.
	Raw string `json:"raw,omitempty"`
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
