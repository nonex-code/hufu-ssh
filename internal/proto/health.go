package proto

import "github.com/nonex-code/hufu-ssh/internal/health"

// OpSample collects a few samples on demand, without a GUI session, and
// returns them with their deltas. It goes through the same approval and audit
// mechanisms as exec.
const OpSample = "sample"

// HealthSnapshot is the unified health structure: host, session_id, ts,
// current, samples, deltas, thresholds, connection_state plus status, reason,
// alerts and provenance.
type HealthSnapshot = health.Snapshot
