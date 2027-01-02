package proto

import "encoding/json"

// Job states (design #154). A job starts queued while it waits for the
// per-host change lock (or running straight away when it is read-only) and
// ends in one of done, failed, cancelled or interrupted. A job that was still
// running when the server stopped is reported as interrupted afterwards.
const (
	JobQueued      = "queued"
	JobRunning     = "running"
	JobDone        = "done"
	JobFailed      = "failed"
	JobInterrupted = "interrupted"
	JobCancelled   = "cancelled"
)

// JobTerminal reports whether a state is one a job never leaves.
func JobTerminal(state string) bool {
	switch state {
	case JobDone, JobFailed, JobCancelled, JobInterrupted:
		return true
	}
	return false
}

// JobInfo is one job as job_get, job_list and job_cancel report it.
type JobInfo struct {
	Job     string `json:"job"`
	Op      string `json:"op"`
	Host    string `json:"host,omitempty"`
	State   string `json:"state"`
	Session string `json:"session,omitempty"`

	// QueuePos is the job's place in the FIFO queue of the host it is waiting
	// for (1 = next), and QueuedMs is how long it has waited so far. Both are
	// zero for a job that never waited.
	QueuePos int   `json:"queue_pos,omitempty"`
	QueuedMs int64 `json:"queued_ms,omitempty"`

	Rows    []JobRow `json:"rows,omitempty"`
	Summary string   `json:"summary,omitempty"`

	CreatedAt  string `json:"created_at,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`

	// Result is the operation's own report (a cluster.BatchReport for
	// cluster_run, a runbook.Report for runbook_run), so a client prints
	// exactly what the operation has always printed.
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// JobRow is one host of a job: the row of the result matrix.
type JobRow struct {
	Host       string `json:"host"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	Error      string `json:"error,omitempty"`
	Summary    string `json:"summary,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}
