package health

import (
	"strings"
	"time"
)

// Row statuses of the cluster monitor matrix.
const (
	// ClusterOK: a snapshot came back and no active alert is raised.
	ClusterOK = "ok"
	// ClusterWarn: a snapshot came back and its worst active alert is a warning.
	ClusterWarn = "warn"
	// ClusterAlert: a snapshot came back and one of its active alerts is an
	// error / critical one.
	ClusterAlert = "alert"
	// ClusterError: the host could not be read (errs has a message for it), or
	// no snapshot exists for it at all.
	ClusterError = "error"
)

// ClusterRow is one host's row of the cluster monitor matrix.
type ClusterRow struct {
	Host      string    `json:"host"`
	Status    string    `json:"status"` // ok | warn | alert | error
	Error     string    `json:"error,omitempty"`
	CPUPct    float64   `json:"cpu_pct"`
	MemPct    float64   `json:"mem_pct"`
	DiskPct   float64   `json:"disk_pct"`
	Load1     float64   `json:"load1"`
	Alerts    int       `json:"alerts"`
	Severity  string    `json:"severity,omitempty"`   // most severe active alert (error/critical > warn > info)
	UpdatedAt time.Time `json:"updated_at,omitempty"` // snapshot.TS
}

// Severity ranking used to pick a row's Status and Severity. The collectors
// write "warning" and "critical" (SeverityWarning / SeverityCritical) while a
// policy pack or a hand-written alert may say "warn" or "error"; the two
// spellings of each level rank the same, so a row is never mislabelled
// because of the word that was used. Anything else (an empty severity, a word
// nobody knows) counts as info: it is counted in Alerts but never escalates
// the row.
const (
	severityNone = iota
	severityInfo
	severityWarn
	severityAlert
)

// severityRank places one severity string on the ranking above.
func severityRank(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error", "critical", "crit":
		return severityAlert
	case "warn", "warning":
		return severityWarn
	case "info":
		return severityInfo
	}
	return severityInfo
}

// ClusterMatrix builds the cluster monitor matrix: one row per host, in the
// order the hosts were given (never sorted, never cut — the matrix has exactly
// len(hosts) rows, so a caller that wants a limit applies it before calling).
//
// The status of a host is decided in this order:
//
//  1. errs names the host (its health read failed): status error, Error is the
//     message, every metric stays 0;
//  2. otherwise the host's snapshot decides: an active alert of an
//     error/critical severity makes the row alert, a warning makes it warn,
//     no active alert makes it ok;
//  3. a host with neither an error nor a snapshot has nothing collected for
//     it: status error with an empty Error.
//
// Metrics come from Snapshot.Current (a snapshot without one keeps zero
// metrics). Alerts counts the snapshot's active alerts, and Severity is the
// severity string of the most severe of them, as the alert wrote it ("" when
// there is none). A Cleared alert is the recovery marker of a condition that
// had fired, not a condition the host is in, so it is left out of both.
func ClusterMatrix(hosts []string, snaps map[string]Snapshot, errs map[string]string) []ClusterRow {
	rows := make([]ClusterRow, 0, len(hosts))
	for _, host := range hosts {
		row := ClusterRow{Host: host, Status: ClusterError}
		if msg, failed := errs[host]; failed {
			row.Error = msg
			rows = append(rows, row)
			continue
		}
		snap, ok := snaps[host]
		if !ok {
			// Nothing was collected for this host and nobody said why.
			rows = append(rows, row)
			continue
		}
		row.UpdatedAt = snap.TS
		if cur := snap.Current; cur != nil {
			row.CPUPct = cur.CPUPct
			row.MemPct = cur.MemPct
			row.DiskPct = cur.DiskPct
			row.Load1 = cur.Load1
		}
		rank := severityNone
		for _, al := range snap.Alerts {
			if al.Cleared {
				continue
			}
			row.Alerts++
			if r := severityRank(al.Severity); r > rank {
				rank = r
				row.Severity = al.Severity
			}
		}
		switch {
		case rank >= severityAlert:
			row.Status = ClusterAlert
		case rank >= severityWarn:
			row.Status = ClusterWarn
		default:
			row.Status = ClusterOK
		}
		rows = append(rows, row)
	}
	return rows
}
