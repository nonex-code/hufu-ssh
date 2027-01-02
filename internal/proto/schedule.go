package proto

// Schedules: the server-side scheduler runs a read-only check on a host on a
// fixed cadence (design #522/#525). Only two targets exist — a dry-run runbook
// and a health sample — so a scheduled run can never change a host.

// The scheduler's operations.
const (
	OpScheduleList   = "schedule_list"
	OpScheduleSave   = "schedule_save"
	OpScheduleDelete = "schedule_delete"
)

// Schedule targets: the two read-only kinds a schedule may run.
const (
	ScheduleTargetHealth  = "health"
	ScheduleTargetRunbook = "runbook"
)

// Schedule states: what the last planned run came to.
const (
	// SchedulePending is a schedule that has not had its first run yet.
	SchedulePending = "pending"
	// ScheduleOK is a run that finished cleanly, ScheduleFailed one that did not.
	ScheduleOK     = "ok"
	ScheduleFailed = "failed"
	// ScheduleMissed marks a slot that passed while the server was not running.
	// It is recorded and not made up: the next run is the next slot (#522.7).
	ScheduleMissed = "missed"
)

// ScheduleInfo is one saved schedule as schedule_list and schedule_save report
// it. A schedule is either an interval (Every, a duration like "5m", counted
// from the last planned run or from creation) or a daily wall-clock time (At,
// "HH:MM" in the server's local time zone) — never both.
type ScheduleInfo struct {
	ID      string `json:"id"`
	Target  string `json:"target"`
	Host    string `json:"host"`
	Runbook string `json:"runbook,omitempty"`
	Every   string `json:"every,omitempty"`
	At      string `json:"at,omitempty"`

	// State, Job, LastPlannedAt, LastRunAt and Error describe the most recent
	// slot: what it came to, which job it started, when it was due and when it
	// ran. A missed slot carries no job.
	State         string `json:"state"`
	Job           string `json:"job,omitempty"`
	LastPlannedAt string `json:"last_planned_at,omitempty"`
	LastRunAt     string `json:"last_run_at,omitempty"`
	NextAt        string `json:"next_at,omitempty"`
	Error         string `json:"error,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
}
