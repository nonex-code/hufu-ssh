package proto

import "github.com/nonex-code/hufu-ssh/internal/monitor"

// OpMonitorHistory reads the stored monitoring history of one host: the
// aggregated series of a range plus the coverage (first and last sample,
// gaps, run intervals and the three-state verdict). It is read-only, needs no
// approval (like OpHealth), and each explicit call is one audit line.
const OpMonitorHistory = "monitor_history"

// MonitorHistory is the answer to OpMonitorHistory. It is an alias of
// monitor.History so the wire shape and its bounding (monitor.TrimHistory)
// live in one place and proto only names it. It is deliberately not part of
// HealthSnapshot: the coverage can be large, and health.Snapshot has its own
// size-bounded contract.
type MonitorHistory = monitor.History
