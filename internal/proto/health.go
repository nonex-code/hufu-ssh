package proto

import "github.com/nonex-code/hufu-ssh/internal/health"

// Health operations. The shared contract (item 9.2) puts HealthSnapshot and
// these constant names in package proto; this file is the A3 working copy
// created because the contract was not in this branch yet. On merge A1's
// definition wins and this file is dropped or reduced to nothing.
const (
	// OpHealth answers with the HealthSnapshot of a live session (the most
	// recent one for the host when no session id is given), or an explicit
	// no_session snapshot with host, time and reason.
	OpHealth = "health"
	// OpSample collects a few samples on demand, without a GUI session, and
	// returns them with their deltas. It goes through the same approval and
	// audit mechanisms as exec.
	OpSample = "sample"
)

// HealthSnapshot is the unified health structure: host, session_id, ts,
// current, samples, deltas, thresholds, connection_state plus status, reason,
// alerts and provenance.
type HealthSnapshot = health.Snapshot
