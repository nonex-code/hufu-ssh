package health

import (
	"testing"
	"time"
)

func matrixSample(cpu, mem, disk, load1 float64) *Sample {
	return &Sample{CPUPct: cpu, MemPct: mem, DiskPct: disk, Load1: load1}
}

// The four statuses: a clean snapshot is ok, a warning alert is warn, an
// error/critical alert is alert, and a failed read (or no snapshot at all) is
// error.
func TestClusterMatrixStatuses(t *testing.T) {
	ts := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	snaps := map[string]Snapshot{
		"ok1":    {Host: "ok1", TS: ts, Current: matrixSample(12.5, 40, 55, 0.35)},
		"warn1":  {Host: "warn1", TS: ts, Current: matrixSample(91, 50, 60, 2.1), Alerts: []Alert{{Kind: "cpu", Severity: SeverityWarning, Message: "high cpu"}}},
		"alert1": {Host: "alert1", TS: ts, Current: matrixSample(99, 95, 60, 4), Alerts: []Alert{{Kind: AlertMemory, Severity: SeverityCritical, Message: "out of memory"}}},
	}
	errs := map[string]string{"bad1": "no_session: connect to the host first"}

	rows := ClusterMatrix([]string{"bad1", "ok1", "warn1", "alert1"}, snaps, errs)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want one per host", len(rows))
	}
	want := []struct {
		host   string
		status string
		errMsg string
	}{
		{"bad1", ClusterError, "no_session: connect to the host first"},
		{"ok1", ClusterOK, ""},
		{"warn1", ClusterWarn, ""},
		{"alert1", ClusterAlert, ""},
	}
	for i, w := range want {
		got := rows[i]
		if got.Host != w.host || got.Status != w.status || got.Error != w.errMsg {
			t.Errorf("row %d = %+v, want host=%q status=%q error=%q", i, got, w.host, w.status, w.errMsg)
		}
	}
	// The error row carries no metrics and no timestamp; the ok row carries
	// the snapshot's numbers.
	if rows[0].CPUPct != 0 || rows[0].MemPct != 0 || rows[0].DiskPct != 0 || rows[0].Load1 != 0 || !rows[0].UpdatedAt.IsZero() {
		t.Errorf("an error row must stay zeroed: %+v", rows[0])
	}
	ok := rows[1]
	if ok.CPUPct != 12.5 || ok.MemPct != 40 || ok.DiskPct != 55 || ok.Load1 != 0.35 || !ok.UpdatedAt.Equal(ts) {
		t.Errorf("ok row = %+v", ok)
	}
	if ok.Alerts != 0 || ok.Severity != "" {
		t.Errorf("ok row alerts = %d severity = %q, want none", ok.Alerts, ok.Severity)
	}
}

// The matrix keeps the order it was given, whatever the map iteration order
// is, and never drops or adds a row.
func TestClusterMatrixKeepsTheGivenOrder(t *testing.T) {
	hosts := []string{"zeta", "alpha", "mid", "beta"}
	snaps := map[string]Snapshot{
		"zeta":  {Host: "zeta", Current: matrixSample(1, 1, 1, 1)},
		"alpha": {Host: "alpha", Current: matrixSample(2, 2, 2, 2)},
		"mid":   {Host: "mid", Current: matrixSample(3, 3, 3, 3)},
		"beta":  {Host: "beta", Current: matrixSample(4, 4, 4, 4)},
	}
	for run := 0; run < 20; run++ {
		rows := ClusterMatrix(hosts, snaps, nil)
		if len(rows) != len(hosts) {
			t.Fatalf("rows = %d, want %d", len(rows), len(hosts))
		}
		for i, host := range hosts {
			if rows[i].Host != host {
				t.Fatalf("run %d: row %d = %q, want %q (order must follow hosts)", run, i, rows[i].Host, host)
			}
			if rows[i].CPUPct != float64(i+1) {
				t.Fatalf("run %d: row %d cpu = %v, want %d", run, i, rows[i].CPUPct, i+1)
			}
		}
	}
}

// A host with no snapshot and no error is still a row: status error, no
// message (nobody said why, so nothing is invented), zero metrics.
func TestClusterMatrixMissingSnapshot(t *testing.T) {
	rows := ClusterMatrix([]string{"ghost", "known"}, map[string]Snapshot{
		"known": {Host: "known", Current: matrixSample(5, 6, 7, 0.1)},
	}, nil)
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	g := rows[0]
	if g.Host != "ghost" || g.Status != ClusterError || g.Error != "" {
		t.Errorf("missing snapshot row = %+v, want status error with empty Error", g)
	}
	if g.CPUPct != 0 || g.MemPct != 0 || g.DiskPct != 0 || g.Load1 != 0 || !g.UpdatedAt.IsZero() {
		t.Errorf("missing snapshot row must stay zeroed: %+v", g)
	}
	if rows[1].Status != ClusterOK {
		t.Errorf("known row = %+v", rows[1])
	}
	// No snapshot map at all and no error map: every host is an error row.
	rows = ClusterMatrix([]string{"a", "b"}, nil, nil)
	if len(rows) != 2 || rows[0].Status != ClusterError || rows[1].Status != ClusterError {
		t.Fatalf("nil maps = %+v", rows)
	}
	// An empty host list is an empty matrix, not nil noise.
	if rows := ClusterMatrix(nil, nil, nil); len(rows) != 0 {
		t.Fatalf("empty hosts = %+v", rows)
	}
}

// errs wins over a snapshot: a failed read is an error row with its message,
// even when an older snapshot for that host is still around.
func TestClusterMatrixErrorBeatsSnapshot(t *testing.T) {
	ts := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	snaps := map[string]Snapshot{
		"web1": {
			Host: "web1", TS: ts,
			Current: matrixSample(95, 95, 95, 9),
			Alerts:  []Alert{{Kind: "cpu", Severity: SeverityCritical, Message: "hot"}},
		},
	}
	rows := ClusterMatrix([]string{"web1"}, snaps, map[string]string{"web1": "dial tcp: i/o timeout"})
	got := rows[0]
	if got.Status != ClusterError || got.Error != "dial tcp: i/o timeout" {
		t.Fatalf("row = %+v, want the error and its message", got)
	}
	if got.CPUPct != 0 || got.Alerts != 0 || got.Severity != "" || !got.UpdatedAt.IsZero() {
		t.Fatalf("an error row must not keep the stale snapshot values: %+v", got)
	}
}

// Alerts counts the active alerts, Severity is the most severe active alert's
// own string (error/critical > warn > info, either spelling), and a Cleared
// alert — a recovery marker — counts towards neither.
func TestClusterMatrixAlertsAndSeverity(t *testing.T) {
	ts := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	snaps := map[string]Snapshot{
		"mixed": {
			Host: "mixed", TS: ts, Current: matrixSample(50, 50, 50, 1),
			Alerts: []Alert{
				{Kind: "cpu", Severity: SeverityWarning, Message: "warn"},
				{Kind: AlertDisk, Severity: SeverityCritical, Message: "crit"},
				{Kind: AlertMemory, Severity: "info", Message: "note"},
			},
		},
		"warnOnly": {
			Host: "warnOnly", TS: ts,
			Alerts: []Alert{{Kind: "cpu", Severity: "warn", Message: "warn"}},
		},
		"errorWord": {
			Host: "errorWord", TS: ts,
			Alerts: []Alert{{Kind: AlertService, Severity: "error", Message: "failed"}},
		},
		"infoOnly": {
			Host: "infoOnly", TS: ts,
			Alerts: []Alert{{Kind: "cpu", Severity: "info", Message: "note"}},
		},
		"clearedOnly": {
			Host: "clearedOnly", TS: ts,
			Alerts: []Alert{
				{Kind: "cpu", Severity: SeverityCritical, Message: "recovered", Cleared: true},
				{Kind: AlertDisk, Severity: SeverityWarning, Message: "recovered", Cleared: true},
			},
		},
		"clearedAndLive": {
			Host: "clearedAndLive", TS: ts,
			Alerts: []Alert{
				{Kind: "cpu", Severity: SeverityCritical, Message: "recovered", Cleared: true},
				{Kind: AlertDisk, Severity: SeverityWarning, Message: "still full"},
			},
		},
	}
	rows := ClusterMatrix([]string{"mixed", "warnOnly", "errorWord", "infoOnly", "clearedOnly", "clearedAndLive"}, snaps, nil)
	byHost := map[string]ClusterRow{}
	for _, r := range rows {
		byHost[r.Host] = r
	}

	if got := byHost["mixed"]; got.Alerts != 3 || got.Severity != SeverityCritical || got.Status != ClusterAlert {
		t.Errorf("mixed = %+v, want 3 alerts, critical severity, alert status", got)
	}
	if got := byHost["warnOnly"]; got.Alerts != 1 || got.Severity != "warn" || got.Status != ClusterWarn {
		t.Errorf("warnOnly = %+v, want warn status with the alert's own word", got)
	}
	if got := byHost["errorWord"]; got.Alerts != 1 || got.Severity != "error" || got.Status != ClusterAlert {
		t.Errorf("errorWord = %+v, want alert status (error ranks with critical)", got)
	}
	// An info alert is counted but does not escalate the row.
	if got := byHost["infoOnly"]; got.Alerts != 1 || got.Severity != "info" || got.Status != ClusterOK {
		t.Errorf("infoOnly = %+v, want ok status with one counted alert", got)
	}
	// Cleared alerts are recoveries: out of the count, the severity and the
	// status.
	if got := byHost["clearedOnly"]; got.Alerts != 0 || got.Severity != "" || got.Status != ClusterOK {
		t.Errorf("clearedOnly = %+v, want nothing active", got)
	}
	if got := byHost["clearedAndLive"]; got.Alerts != 1 || got.Severity != SeverityWarning || got.Status != ClusterWarn {
		t.Errorf("clearedAndLive = %+v, want the live warning only", got)
	}
	// A snapshot without Current keeps zero metrics but still has its status
	// and timestamp.
	if got := byHost["warnOnly"]; got.CPUPct != 0 || got.MemPct != 0 || got.DiskPct != 0 || got.Load1 != 0 || !got.UpdatedAt.Equal(ts) {
		t.Errorf("warnOnly metrics/timestamp = %+v", got)
	}
}

// A snapshot without Current (the first sample has not landed yet) is still a
// row with zeroed metrics; its status comes from the alerts it carries.
func TestClusterMatrixSnapshotWithoutCurrent(t *testing.T) {
	ts := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	rows := ClusterMatrix([]string{"cold"}, map[string]Snapshot{
		"cold": {Host: "cold", TS: ts, Status: StatusSampling, ConnectionState: StateSampling},
	}, nil)
	got := rows[0]
	if got.Status != ClusterOK || got.Error != "" {
		t.Fatalf("row = %+v, want ok", got)
	}
	if got.CPUPct != 0 || got.MemPct != 0 || got.DiskPct != 0 || got.Load1 != 0 {
		t.Fatalf("metrics = %+v, want zeros without a sample", got)
	}
	if !got.UpdatedAt.Equal(ts) {
		t.Fatalf("updated_at = %v, want the snapshot ts", got.UpdatedAt)
	}
}
