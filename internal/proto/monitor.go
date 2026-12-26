package proto

import "github.com/nonex-code/hufu-ssh/internal/monitor"

// OpMonitorHistory reads the stored monitoring history of one host: the
// aggregated series of a range plus the coverage (first and last sample, gaps,
// run intervals and the three-state verdict). It is read-only, needs no
// approval (like OpHealth), and each explicit call is one audit line.
const OpMonitorHistory = "monitor_history"

// OpMonitorPurge deletes the stored monitoring history of one host (samples
// and run intervals; the directory's meta.json stays). It is the one
// operation of the monitor set that writes: unlike OpMonitorHistory it goes
// through the same approval gate as any other state-changing op, so a client
// that can reach the daemon cannot delete data through a read-only call.
const OpMonitorPurge = "monitor_purge"

// MonitorHistory is the answer to OpMonitorHistory and OpMonitorPurge (the
// latter answers the now empty coverage). It is an alias of monitor.History so
// the wire shape and its bounding (monitor.TrimHistory) live in one place and
// proto only names it. It is deliberately not part of HealthSnapshot: the
// coverage can be large, and health.Snapshot has its own size-bounded contract.
type MonitorHistory = monitor.History
