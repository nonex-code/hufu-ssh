package daemon

// Jobs: cluster_run and runbook_run run on the server as jobs (design
// #115/#154), and the per-host change lock (design #224/#225) decides who may
// change a host at a time.
//
// A job is created by one request and answered with its id immediately; the
// work runs in a goroutine that outlives the request (a client may disconnect
// and ask job_get later) but not the server. A changing job — a command, or a
// runbook that executes — takes the change lock of every host it touches, one
// job per host at a time, the rest waiting in FIFO order and reporting
// state=queued with queue_pos and queued_ms. A read-only job (a dry-run
// runbook) takes no change lock and is bounded only by the daemon's own
// concurrency limit. The job's timeout counts from the moment the locks are
// held, never while it queues.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Job states, shared with the protocol constants.
const (
	jobQueued      = proto.JobQueued
	jobRunning     = proto.JobRunning
	jobDone        = proto.JobDone
	jobFailed      = proto.JobFailed
	jobInterrupted = proto.JobInterrupted
	jobCancelled   = proto.JobCancelled
)

// codeJobGone answers a job_get/job_cancel for a job that does not exist (the
// server was restarted and the job was never recorded). Like session_gone it
// is the code itself, so the CLI exits 1.
const codeJobGone = "job_gone"

// job is one unit of server-side work.
type job struct {
	id      string
	op      string
	label   string // the cluster or host it runs on, for humans
	source  string // proto source of the creator
	session string // audit session id: the cluster task id or the runbook run id

	mu    sync.Mutex
	state string
	// hostPos is where each host of this job waits in that host's change-lock
	// queue (host -> 1-based position); a host leaves the map when its lock is
	// granted. One host holds one lock, so there is no hold-and-wait.
	hostPos  map[string]int
	queuedMs int64
	queuedAt time.Time
	created  time.Time
	started  time.Time
	finished time.Time
	rows     []proto.JobRow
	summary  string
	result   json.RawMessage
	errCode  string
	errMsg   string
	cancel   context.CancelFunc
	// done is closed when the goroutine that runs the job has returned.
	done chan struct{}
	// onDone, when set before the job's goroutine starts, runs at the end of
	// that goroutine before done is closed.
	onDone func()
}

func jobTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// setQueued records that the job (or one of its hosts) is waiting for the
// change lock: pos is the place in that host's queue (1 = next). The job is
// queued only while no host of it has started running yet.
func (j *job) setQueued(host string, pos int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if proto.JobTerminal(j.state) {
		// Cancelled while it was being queued: the terminal state wins.
		return
	}
	if j.hostPos == nil {
		j.hostPos = map[string]int{}
	}
	j.hostPos[host] = pos
	if j.queuedAt.IsZero() {
		j.queuedAt = time.Now()
	}
	if j.started.IsZero() {
		j.state = jobQueued
	}
}

// closeDone marks the job's goroutine finished (a no-op when called twice).
// A hook registered with setOnDone runs first, in the job's own goroutine, so
// a waiter on done also sees everything the hook recorded (the scheduler
// records a scheduled run's outcome there).
func (j *job) closeDone() {
	if j.done == nil {
		return
	}
	j.mu.Lock()
	hook := j.onDone
	j.onDone = nil
	j.mu.Unlock()
	if hook != nil {
		hook()
	}
	select {
	case <-j.done:
	default:
		close(j.done)
	}
}

// setOnDone registers fn to run when the job's goroutine is about to finish.
// It must be called before the goroutine that runs the job starts.
func (j *job) setOnDone(fn func()) {
	j.mu.Lock()
	j.onDone = fn
	j.mu.Unlock()
}

// setRunning marks the moment the job is actually working: the first host of
// it holds its lock, so the timeout counts from here and the time spent
// queued is frozen.
func (j *job) setRunning() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.setRunningLocked()
}

func (j *job) setRunningLocked() {
	if proto.JobTerminal(j.state) {
		return
	}
	if j.state != jobRunning {
		if !j.queuedAt.IsZero() {
			j.queuedMs += time.Since(j.queuedAt).Milliseconds()
			j.queuedAt = time.Time{}
		}
		j.state = jobRunning
	}
	if j.started.IsZero() {
		j.started = time.Now()
	}
}

// hostStarted records that one host of the job got its change lock and is
// running its row now.
func (j *job) hostStarted(host string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.hostPos, host)
	j.setRunningLocked()
}

func (j *job) addRow(r proto.JobRow) {
	j.mu.Lock()
	j.rows = append(j.rows, r)
	j.mu.Unlock()
}

// hasRow reports whether this host's row is already in the matrix.
func (j *job) hasRow(host string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.rows {
		if r.Host == host {
			return true
		}
	}
	return false
}

// jobRowOf is the protocol row of one cluster result.
func jobRowOf(r cluster.BatchResult) proto.JobRow {
	return proto.JobRow{
		Host: r.Host, Status: r.Status, ExitCode: r.ExitCode,
		ErrorCode: r.ErrorCode, Error: r.Error, Summary: r.Summary(),
		DurationMs: r.DurationMs,
	}
}

// finish moves the job to a terminal state once and reports whether this call
// is the one that did it; a second call is a no-op that reports false.
func (j *job) finish(state, summary string, result json.RawMessage, errCode, errMsg string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if proto.JobTerminal(j.state) {
		return false
	}
	if !j.queuedAt.IsZero() {
		j.queuedMs += time.Since(j.queuedAt).Milliseconds()
		j.queuedAt = time.Time{}
	}
	j.hostPos = nil
	j.state = state
	j.summary = summary
	j.finished = time.Now()
	if len(result) > 0 {
		j.result = result
	}
	j.errCode, j.errMsg = errCode, errMsg
	return true
}

// cancelJob asks the job to stop and reports whether it was still running.
func (j *job) cancelJob() bool {
	j.mu.Lock()
	done := proto.JobTerminal(j.state)
	cancel := j.cancel
	j.mu.Unlock()
	if done {
		return false
	}
	if cancel != nil {
		cancel()
	}
	return true
}

func (j *job) info() proto.JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	info := proto.JobInfo{
		Job:        j.id,
		Op:         j.op,
		Host:       j.label,
		State:      j.state,
		Session:    j.session,
		QueuedMs:   j.queuedMs,
		Rows:       append([]proto.JobRow(nil), j.rows...),
		Summary:    j.summary,
		CreatedAt:  jobTime(j.created),
		StartedAt:  jobTime(j.started),
		FinishedAt: jobTime(j.finished),
		Result:     j.result,
	}
	// queue_pos is the place in the queue of the host that is holding the job
	// up, and it is only a queued job that has one: once any host of it runs,
	// the job is running and its hosts queue on their own.
	if j.state == jobQueued {
		for _, pos := range j.hostPos {
			if info.QueuePos == 0 || pos < info.QueuePos {
				info.QueuePos = pos
			}
		}
	}
	if !j.queuedAt.IsZero() {
		info.QueuedMs += time.Since(j.queuedAt).Milliseconds()
	}
	start := j.started
	if start.IsZero() {
		start = j.created
	}
	end := j.finished
	if end.IsZero() {
		end = time.Now()
	}
	info.DurationMs = end.Sub(start).Milliseconds()
	if j.errCode != "" || j.errMsg != "" {
		info.Error = &proto.Error{Code: j.errCode, Message: j.errMsg}
	}
	return info
}

// jobStore keeps the jobs of this server and persists their metadata so a
// restart can report what happened to them (design #154: metadata survives,
// jobs that were running are marked interrupted).
type jobStore struct {
	mu    sync.Mutex
	items map[string]*job
	order []string
	path  string
}

func newJobStore(path string) *jobStore {
	st := &jobStore{items: map[string]*job{}, path: path}
	st.load()
	return st
}

func (st *jobStore) create(op, label, src, session, initial string, cancel context.CancelFunc) *job {
	j := &job{id: "j-" + newID()[:8], op: op, label: label, source: src, session: session,
		state: initial, created: time.Now(), cancel: cancel, rows: []proto.JobRow{}, done: make(chan struct{})}
	st.mu.Lock()
	st.items[j.id] = j
	st.order = append(st.order, j.id)
	st.mu.Unlock()
	st.save()
	return j
}

func (st *jobStore) get(id string) *job {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.items[id]
}

// list answers job_list: newest last, the way they were created.
func (st *jobStore) list() []proto.JobInfo {
	st.mu.Lock()
	jobs := make([]*job, 0, len(st.order))
	for _, id := range st.order {
		if j := st.items[id]; j != nil {
			jobs = append(jobs, j)
		}
	}
	st.mu.Unlock()
	out := make([]proto.JobInfo, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.info())
	}
	return out
}

// all lists the jobs themselves (job_list answers with their info copies).
func (st *jobStore) all() []*job {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]*job, 0, len(st.order))
	for _, id := range st.order {
		if j := st.items[id]; j != nil {
			out = append(out, j)
		}
	}
	return out
}

// load reads the metadata written by a previous run. A job that was still
// queued or running when the server stopped never finished: it is reported as
// interrupted instead of pretending to be alive.
func (st *jobStore) load() {
	if st.path == "" {
		return
	}
	raw, err := os.ReadFile(st.path)
	if err != nil {
		return
	}
	var infos []proto.JobInfo
	if err := json.Unmarshal(raw, &infos); err != nil {
		return
	}
	for _, info := range infos {
		if info.Job == "" {
			continue
		}
		j := &job{id: info.Job, op: info.Op, label: info.Host, session: info.Session,
			state: info.State, queuedMs: info.QueuedMs,
			rows: info.Rows, summary: info.Summary, result: info.Result,
			created: parseJobTime(info.CreatedAt), started: parseJobTime(info.StartedAt),
			finished: parseJobTime(info.FinishedAt)}
		if info.Error != nil {
			j.errCode, j.errMsg = info.Error.Code, info.Error.Message
		}
		if !proto.JobTerminal(j.state) {
			prev := j.state
			if prev == "" {
				prev = "running"
			}
			j.state = jobInterrupted
			j.summary = fmt.Sprintf("interrupted: the server restarted while the job was %s", prev)
			j.errCode, j.errMsg = jobInterrupted, j.summary
			j.finished = time.Now()
		}
		st.items[j.id] = j
		st.order = append(st.order, j.id)
	}
}

func parseJobTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// save writes the metadata of every job to disk (atomically: a crash must not
// leave half a file behind). A server without a path keeps them in memory.
func (st *jobStore) save() {
	if st == nil || st.path == "" {
		return
	}
	infos := st.list()
	raw, err := json.Marshal(infos)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, st.path)
}

// hostLocks is the per-host change lock (design #224/#225): one changing job
// per host at a time, the rest waiting in FIFO order.
type hostLocks struct {
	mu    sync.Mutex
	hosts map[string]*hostQueue
}

type hostQueue struct {
	holder  string
	waiters []*lockWaiter
}

type lockWaiter struct {
	job     string
	ch      chan struct{}
	granted bool
}

func newHostLocks() *hostLocks { return &hostLocks{hosts: map[string]*hostQueue{}} }

// grantNext hands a free host to the first waiter, if there is one. The caller
// holds l.mu.
func grantNext(q *hostQueue) {
	if q.holder != "" || len(q.waiters) == 0 {
		return
	}
	w := q.waiters[0]
	q.waiters = q.waiters[1:]
	w.granted = true
	q.holder = w.job
	close(w.ch)
}

func (l *hostLocks) queueLocked(host string) *hostQueue {
	q := l.hosts[host]
	if q == nil {
		q = &hostQueue{}
		l.hosts[host] = q
	}
	return q
}

// acquire takes the change lock of every host, in name order so two jobs can
// never wait on each other. While a host is held it blocks and reports the
// position in that host's queue to onQueued. On cancellation (or any error)
// nothing is left held.
func (l *hostLocks) acquire(ctx context.Context, jobID string, hosts []string, onQueued func(pos int)) (func(), error) {
	ordered := append([]string(nil), hosts...)
	sort.Strings(ordered)
	var held []string
	release := func() {
		l.mu.Lock()
		for _, h := range held {
			q := l.hosts[h]
			if q == nil {
				continue
			}
			if q.holder == jobID {
				q.holder = ""
			}
			grantNext(q)
			if q.holder == "" && len(q.waiters) == 0 {
				delete(l.hosts, h)
			}
		}
		l.mu.Unlock()
		held = nil
	}
	seen := map[string]bool{}
	for _, h := range ordered {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		for {
			l.mu.Lock()
			q := l.queueLocked(h)
			if q.holder == "" {
				q.holder = jobID
				l.mu.Unlock()
				held = append(held, h)
				break
			}
			w := &lockWaiter{job: jobID, ch: make(chan struct{})}
			q.waiters = append(q.waiters, w)
			pos := len(q.waiters)
			l.mu.Unlock()
			if onQueued != nil {
				onQueued(pos)
			}
			select {
			case <-w.ch:
				// The lock was handed to us. If the job was cancelled in the
				// same instant, give it straight back.
				if err := ctx.Err(); err != nil {
					l.mu.Lock()
					if q := l.hosts[h]; q != nil && q.holder == jobID {
						q.holder = ""
						grantNext(q)
					}
					l.mu.Unlock()
					release()
					return nil, err
				}
				held = append(held, h)
			case <-ctx.Done():
				l.mu.Lock()
				if q := l.hosts[h]; q != nil {
					if w.granted {
						if q.holder == jobID {
							q.holder = ""
							grantNext(q)
						}
					} else {
						for i, x := range q.waiters {
							if x == w {
								q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
								break
							}
						}
					}
				}
				l.mu.Unlock()
				release()
				return nil, ctx.Err()
			}
			break
		}
	}
	return release, nil
}

// jobDispatchFunc runs one per-host request of a job. The daemon leaves it nil
// and uses dispatchJobRequest; a test replaces it with a fake transport so a
// job can be driven without an SSH host.
type jobDispatchFunc func(ctx context.Context, req proto.Request, src string) proto.Response

// opArgs reads the JSON arguments of an op that takes a JSON object — the job
// ops (cluster_run, runbook_run) and the forward ops: the object the client
// put in Request.Args, or the request line's own fields when a hand-written
// client wrote them at the top level.
func opArgs(raw json.RawMessage) json.RawMessage {
	var outer struct {
		Args json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(raw, &outer); err == nil && len(outer.Args) > 0 {
		return outer.Args
	}
	return raw
}

// jobSourceNeedsApproval reports whether a source is a model: a runbook or
// command it starts asks for a human in front of every changing step (design
// #154: "confirm=true" can never mean "no approval needed").
func jobSourceNeedsApproval(src string) bool {
	return src == proto.SourceAI || src == proto.SourceMCP
}

// publishJob publishes one jobs-topic event; the bus adds seq and epoch
// (design #369).
func (s *Server) publishJob(j *job, event map[string]any) {
	if s.bus == nil {
		return
	}
	event["job"] = j.id
	event["op"] = j.op
	s.bus.publish(wire.TopicJobs, event)
}

// newJob registers a job with a context of its own: it outlives the request
// that created it but not the server.
func (s *Server) newJob(op, label, src, session string, hosts []string, changing bool) (*job, context.Context) {
	jctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.closed:
			cancel()
		case <-jctx.Done():
		}
	}()
	initial := jobRunning
	if changing && len(hosts) > 0 {
		initial = jobQueued
	}
	j := s.jobs.create(op, label, src, session, initial, cancel)
	return j, jctx
}

// finishJob records the outcome, persists it and tells the jobs topic.
//
// Only the call that actually moved the job to a terminal state writes and
// publishes: job_cancel may have recorded the cancellation first, and the
// job.done event must go out once per job, not once per path that tried.
func (s *Server) finishJob(j *job, state, summary string, result json.RawMessage, errCode, errMsg string) {
	if !j.finish(state, summary, result, errCode, errMsg) {
		return
	}
	s.jobs.save()
	info := j.info()
	s.publishJob(j, map[string]any{
		"type": "job.done", "state": info.State, "summary": info.Summary,
		"queued_ms": info.QueuedMs, "duration_ms": info.DurationMs, "rows": len(info.Rows),
	})
}

// addJobRow adds one host row to the matrix and publishes it.
func (s *Server) addJobRow(j *job, row proto.JobRow) {
	j.addRow(row)
	s.jobs.save()
	ev := map[string]any{"type": "job.row", "host": row.Host, "status": row.Status,
		"summary": row.Summary, "duration_ms": row.DurationMs}
	if row.ExitCode != nil {
		ev["exit_code"] = *row.ExitCode
	}
	if row.ErrorCode != "" {
		ev["error_code"] = row.ErrorCode
	}
	if row.Error != "" {
		ev["error"] = row.Error
	}
	s.publishJob(j, ev)
}

// jobCall is the transport one job uses for its per-host requests: every one
// goes through the daemon's own dispatch, so the shell policy, the approval
// gate and the audit trail see it exactly like a hand-run request (design
// #115). A job.step event marks each host step as it starts and ends.
func (s *Server) jobCall(j *job, src string) cluster.Call {
	do := s.jobDispatch
	if do == nil {
		do = s.dispatchJobRequest
	}
	return func(ctx context.Context, req proto.Request) proto.Response {
		s.publishJob(j, map[string]any{"type": "job.step", "phase": "start", "host": req.Host, "tool": req.Tool})
		resp := do(ctx, req, src)
		ev := map[string]any{"type": "job.step", "phase": "finish", "host": req.Host, "tool": req.Tool, "ok": resp.OK}
		if resp.ExitCode != nil {
			ev["exit_code"] = *resp.ExitCode
		}
		if resp.Error != nil {
			ev["error_code"] = resp.Error.Code
		}
		s.publishJob(j, ev)
		return resp
	}
}

// dispatchJobRequest runs one per-host request of a job in process and audits
// it like any other request.
func (s *Server) dispatchJobRequest(ctx context.Context, req proto.Request, src string) proto.Response {
	jctx := withDialSource(withRequestSource(ctx, src), src)
	req.Source = src
	reqID := newID()[:12]
	resp := s.dispatch(jctx, req)
	if resp.Action == "" {
		resp.Action = req.Op
	}
	if resp.Host == "" {
		resp.Host = req.Host
	}
	s.redactResponse(&resp)
	s.record(jctx, req, resp, reqID)
	return resp
}

// clusterJobArgs are the arguments of cluster_run: the same knobs the CLI has.
type clusterJobArgs struct {
	Cluster     string   `json:"cluster"`
	Hosts       []string `json:"hosts"`
	Command     string   `json:"cmd"`
	Runbook     string   `json:"runbook"`
	DryRun      bool     `json:"dry_run"`
	Concurrency int      `json:"concurrency"`
	FailFast    bool     `json:"fail_fast"`
	BatchSize   int      `json:"batch_size"`
	PauseMs     int64    `json:"pause_ms"`
	TimeoutS    int      `json:"timeout_s"`
	TaskID      string   `json:"task_id"`
	ReportDir   string   `json:"report_dir"`
}

// runbookJobArgs are the arguments of runbook_run: one host, one runbook, the
// same knobs `hufu-ssh run` has.
type runbookJobArgs struct {
	Host      string `json:"host"`
	Runbook   string `json:"runbook"`
	DryRun    bool   `json:"dry_run"`
	RunID     string `json:"run_id"`
	ReportDir string `json:"report_dir"`
}

// handleJobOp answers the job ops on the mux path: the two job-producing ops
// (cluster_run, runbook_run) and job_get, job_list, job_cancel.
func (s *Server) handleJobOp(ctx context.Context, req proto.Request, raw json.RawMessage) proto.Response {
	switch req.Op {
	case "cluster_run":
		return s.startClusterJob(ctx, req, raw)
	case "runbook_run":
		return s.startRunbookJob(ctx, req, raw)
	case "job_get":
		return s.jobGet(req, raw)
	case "job_list":
		return proto.Response{OK: true, Host: req.Host, Jobs: s.jobs.list()}
	case "job_cancel":
		return s.jobCancel(req, raw)
	}
	return fail(proto.ErrUnsupported, "unknown job op", req.Host)
}

func jobIDOf(req proto.Request, raw json.RawMessage) string {
	if id := strings.TrimSpace(req.Job); id != "" {
		return id
	}
	var a struct {
		Job string `json:"job"`
	}
	if err := json.Unmarshal(opArgs(raw), &a); err == nil {
		return strings.TrimSpace(a.Job)
	}
	return ""
}

func (s *Server) jobGet(req proto.Request, raw json.RawMessage) proto.Response {
	id := jobIDOf(req, raw)
	if id == "" {
		return fail(proto.ErrUsage, "job_get needs a job id", req.Host)
	}
	j := s.jobs.get(id)
	if j == nil {
		return fail(codeJobGone, fmt.Sprintf("job %q does not exist", id), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host, Job: j.id, Jobs: []proto.JobInfo{j.info()}}
}

func (s *Server) jobCancel(req proto.Request, raw json.RawMessage) proto.Response {
	id := jobIDOf(req, raw)
	if id == "" {
		return fail(proto.ErrUsage, "job_cancel needs a job id", req.Host)
	}
	j := s.jobs.get(id)
	if j == nil {
		return fail(codeJobGone, fmt.Sprintf("job %q does not exist", id), req.Host)
	}
	if !j.cancelJob() {
		// Already finished: say so with the job's own state rather than an
		// error, so a client that cancels twice is not punished for it.
		return proto.Response{OK: true, Host: req.Host, Job: j.id, Jobs: []proto.JobInfo{j.info()}}
	}
	// The goroutine notices the cancelled context and records the terminal
	// state; a queued job leaves the queue right away, so record it here too.
	// Whichever path moves the job to cancelled owns the one save and the one
	// job.done event; the runner's finishJob then finds it already terminal and
	// stays quiet.
	if j.finish(jobCancelled, "cancelled by job_cancel", nil, "", "") {
		s.jobs.save()
		go s.finishJobPublish(j)
	}
	return proto.Response{OK: true, Host: req.Host, Job: j.id, Jobs: []proto.JobInfo{j.info()}}
}

// finishJobPublish tells the jobs topic a job ended (the job may have been
// cancelled before its goroutine got to publish).
func (s *Server) finishJobPublish(j *job) {
	info := j.info()
	s.publishJob(j, map[string]any{
		"type": "job.done", "state": info.State, "summary": info.Summary,
		"queued_ms": info.QueuedMs, "duration_ms": info.DurationMs, "rows": len(info.Rows),
	})
}

// clusterJobTargets resolves the hosts a cluster_run names: an explicit host
// list, or the members of a cluster resolved against the catalogue the same
// way the CLI does (audience-filtered for a model).
func (s *Server) clusterJobTargets(ctx context.Context, src, clusterName string, hosts []string) ([]string, error) {
	if len(hosts) > 0 {
		out := make([]string, 0, len(hosts))
		for _, h := range hosts {
			if h = strings.TrimSpace(h); h != "" {
				out = append(out, h)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("cluster_run: the host list is empty")
		}
		return out, nil
	}
	clusterName = strings.TrimSpace(clusterName)
	if clusterName == "" {
		return nil, errors.New("cluster_run needs cluster or hosts")
	}
	resp := s.handleHosts(withRequestSource(ctx, src), proto.Request{Op: proto.OpHosts, Source: src})
	for _, c := range resp.Clusters {
		if c.Name == clusterName {
			return c.Members, nil
		}
	}
	return nil, fmt.Errorf("cluster_run: unknown cluster %q", clusterName)
}

// startClusterJob answers cluster_run: it registers the job and returns its id
// at once; the matrix runs on the server.
func (s *Server) startClusterJob(ctx context.Context, req proto.Request, raw json.RawMessage) proto.Response {
	var a clusterJobArgs
	if err := json.Unmarshal(opArgs(raw), &a); err != nil {
		return fail(proto.ErrUsage, "cluster_run: the arguments are not a JSON object", req.Host)
	}
	if (strings.TrimSpace(a.Command) == "") == (strings.TrimSpace(a.Runbook) == "") {
		return fail(proto.ErrUsage, "cluster_run needs exactly one of cmd and runbook", req.Host)
	}
	if a.Command != "" && a.DryRun {
		return fail(proto.ErrUsage, "cluster_run: dry_run applies to a runbook only", req.Host)
	}
	src := sourceFor(ctx, req)
	targets, err := s.clusterJobTargets(ctx, src, a.Cluster, a.Hosts)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}
	task := cluster.Task{Kind: cluster.KindCommand, Command: a.Command}
	if a.Runbook != "" {
		task = cluster.Task{Kind: cluster.KindRunbook, Runbook: a.Runbook, DryRun: a.DryRun}
	}
	// A command changes a host; so does a runbook that is not a dry run. A
	// dry run only reads, so it takes no change lock.
	changing := !task.DryRun
	label := strings.TrimSpace(a.Cluster)
	if label == "" {
		label = strings.Join(targets, ",")
	}
	taskID := strings.TrimSpace(a.TaskID)
	if taskID == "" {
		taskID = fmt.Sprintf("cluster-%s-%s", label, time.Now().UTC().Format("20060102-150405"))
	}
	j, jctx := s.newJob("cluster_run", label, src, taskID, targets, changing)
	go s.runClusterJob(jctx, j, a, task, targets, changing, taskID)
	return proto.Response{OK: true, Host: req.Host, Job: j.id}
}

func (s *Server) runClusterJob(ctx context.Context, j *job, a clusterJobArgs, task cluster.Task, targets []string, changing bool, taskID string) {
	defer j.closeDone()
	if ctx.Err() != nil {
		s.finishJob(j, jobCancelled, "cancelled before it started", nil, "", "")
		return
	}
	if !changing {
		// A read-only run (a dry-run runbook) takes no change lock: it is
		// bounded only by the daemon's own concurrency limit.
		j.setRunning()
		s.jobs.save()
		s.publishJob(j, map[string]any{"type": "job.step", "phase": "start", "hosts": targets})
	}

	call := s.jobCall(j, j.source)
	opts := cluster.Options{
		Concurrency:     a.Concurrency,
		FailFast:        a.FailFast,
		BatchSize:       a.BatchSize,
		PauseBetween:    time.Duration(a.PauseMs) * time.Millisecond,
		Timeout:         time.Duration(a.TimeoutS) * time.Second,
		Source:          j.source,
		SessionID:       taskID,
		ReportDir:       a.ReportDir,
		RequireApproval: jobSourceNeedsApproval(j.source),
	}
	if changing {
		// The change lock is taken per host (design #225 K4): each host's own
		// worker takes that host's lock just before its row runs and releases
		// it as soon as the row is done, so a busy host never holds up the
		// other hosts of this job — nor any other job's host.
		opts.BeforeHost = func(hctx context.Context, host string) (func(), error) {
			release, err := s.locks.acquire(hctx, j.id, []string{host}, func(pos int) {
				j.setQueued(host, pos)
				s.jobs.save()
				s.publishJob(j, map[string]any{"type": "job.step", "phase": "queued", "host": host, "queue_pos": pos})
			})
			if err != nil {
				return nil, err
			}
			j.hostStarted(host)
			s.jobs.save()
			s.publishJob(j, map[string]any{"type": "job.step", "phase": "start", "host": host})
			return release, nil
		}
	}
	rep := cluster.BatchReport{OK: true, Targets: []string{}, Results: []cluster.BatchResult{}}
	if len(targets) > 0 {
		// Rows are reported as each host finishes, not at the end of the run.
		opts.OnRow = func(r cluster.BatchResult) { s.addJobRow(j, jobRowOf(r)) }
		rep = cluster.Run(ctx, targets, task, call, opts)
	}
	rep.Op = proto.OpExec
	if task.Kind == cluster.KindCommand {
		rep.Command = a.Command
	}
	// A row that never reached a worker (skipped by fail-fast, cancelled before
	// it started) was not reported live; fill in whatever is still missing.
	for _, r := range rep.Results {
		if !j.hasRow(r.Host) {
			s.addJobRow(j, jobRowOf(r))
		}
	}
	result, _ := json.Marshal(rep)
	state, summary := jobOutcome(ctx, rep.OK, fmt.Sprintf("%d host(s), %d failed", len(rep.Results), rep.Failed()))
	code, msg := "", ""
	if state == jobFailed {
		// A run that never reached a host (a runbook that does not resolve, an
		// empty command) answers one failed row per host carrying the reason.
		code, msg = proto.ErrRemote, summary
		for _, r := range rep.Results {
			if r.Error != "" {
				msg = r.Error
				break
			}
		}
	}
	s.finishJob(j, state, summary, result, code, msg)
}

// jobOutcome turns a finished run into a terminal state.
func jobOutcome(ctx context.Context, ok bool, summary string) (string, string) {
	if ctx.Err() != nil {
		return jobCancelled, "cancelled"
	}
	if ok {
		return jobDone, summary
	}
	return jobFailed, summary
}

// startRunbookJob answers runbook_run: one host, one runbook, as a job.
func (s *Server) startRunbookJob(ctx context.Context, req proto.Request, raw json.RawMessage) proto.Response {
	resp, start := s.registerRunbookJob(ctx, req, raw, nil)
	if start != nil {
		start()
	}
	return resp
}

// registerRunbookJob validates the arguments and registers the job WITHOUT
// starting it: the returned start (non-nil when the job was registered) runs
// the job's goroutine, and onDone runs when that goroutine is about to finish,
// before the job's done channel closes. The scheduler records the slot on the
// schedule between the two, so a job can never end before the schedule points
// at it (W6-B P2).
func (s *Server) registerRunbookJob(ctx context.Context, req proto.Request, raw json.RawMessage, onDone func(*job)) (proto.Response, func()) {
	var a runbookJobArgs
	if err := json.Unmarshal(opArgs(raw), &a); err != nil {
		return fail(proto.ErrUsage, "runbook_run: the arguments are not a JSON object", req.Host), nil
	}
	a.Host = strings.TrimSpace(a.Host)
	a.Runbook = strings.TrimSpace(a.Runbook)
	if a.Host == "" || a.Runbook == "" {
		return fail(proto.ErrUsage, "runbook_run needs host and runbook", req.Host), nil
	}
	src := sourceFor(ctx, req)
	runID := strings.TrimSpace(a.RunID)
	if runID == "" {
		runID = fmt.Sprintf("run-%s-%s", a.Runbook, time.Now().UTC().Format("20060102-150405"))
	}
	changing := !a.DryRun
	j, jctx := s.newJob("runbook_run", a.Host, src, runID, []string{a.Host}, changing)
	if onDone != nil {
		j.setOnDone(func() { onDone(j) })
	}
	start := func() { go s.runRunbookJob(jctx, j, a, runID, changing) }
	return proto.Response{OK: true, Host: req.Host, Job: j.id}, start
}

func (s *Server) runRunbookJob(ctx context.Context, j *job, a runbookJobArgs, runID string, changing bool) {
	defer j.closeDone()
	if changing {
		release, err := s.locks.acquire(ctx, j.id, []string{a.Host}, func(pos int) {
			j.setQueued(a.Host, pos)
			s.jobs.save()
			s.publishJob(j, map[string]any{"type": "job.step", "phase": "queued", "queue_pos": pos})
		})
		if err != nil {
			s.finishJob(j, jobCancelled, "cancelled while queued for the host change lock", nil, "", "")
			return
		}
		defer release()
	}
	if ctx.Err() != nil {
		s.finishJob(j, jobCancelled, "cancelled before it started", nil, "", "")
		return
	}
	j.setRunning()
	s.jobs.save()
	s.publishJob(j, map[string]any{"type": "job.step", "phase": "start", "host": a.Host})

	rb, err := runbook.Resolve(a.Runbook)
	if err != nil {
		s.finishJob(j, jobFailed, err.Error(), nil, proto.ErrConfig, err.Error())
		return
	}
	src := j.source
	call := s.jobCall(j, src)
	exec := func(ctx context.Context, host, script string, execute bool, tool, sessionID string) runbook.StepOutput {
		resp := call(ctx, proto.Request{
			Op: proto.OpExec, Host: host, Source: src, Tool: tool, SessionID: sessionID,
			Command: []string{script}, RequireApproval: execute || jobSourceNeedsApproval(src),
		})
		return runbookStepOutput(resp)
	}
	collect := func(ctx context.Context, host, tool, sessionID string) (facts.Facts, runbook.StepOutput) {
		resp := call(ctx, proto.Request{
			Op: proto.OpExec, Host: host, Source: src, Tool: tool, SessionID: sessionID,
			Command: []string{facts.CollectCommand}, Timeout: 60,
		})
		out := runbookStepOutput(resp)
		if out.ErrorCode != "" || out.ExitCode != 0 {
			return facts.Facts{}, out
		}
		snap := facts.Parse(resp.Stdout, time.Now())
		snap.Host = host
		return snap, out
	}
	ex := &runbook.Executor{Host: a.Host, RunID: runID, Exec: exec, Collect: collect}
	rep := ex.Run(ctx, rb, runbook.Options{DryRun: a.DryRun, ReportDir: a.ReportDir})
	result, _ := json.Marshal(rep)
	state, summary, code := runbookJobOutcome(ctx, rep)
	s.addJobRow(j, proto.JobRow{
		Host: a.Host, Status: jobRowStatus(state), Summary: summary,
		DurationMs: rep.FinishedAt.Sub(rep.StartedAt).Milliseconds(),
	})
	s.finishJob(j, state, summary, result, code, summary)
}

// runbookStepOutput is the runbook executor's view of one exec answer.
func runbookStepOutput(resp proto.Response) runbook.StepOutput {
	out := runbook.StepOutput{
		Stdout: resp.Stdout, Stderr: resp.Stderr, Approval: resp.Approval, DurationMs: resp.DurationMs,
	}
	if resp.ExitCode != nil {
		out.ExitCode = *resp.ExitCode
	}
	if resp.Error != nil {
		out.ErrorCode = resp.Error.Code
		out.ErrorMessage = resp.Error.Message
	}
	return out
}

func runbookJobOutcome(ctx context.Context, rep runbook.Report) (state, summary, errCode string) {
	if ctx.Err() != nil {
		return jobCancelled, "cancelled", ""
	}
	switch rep.Result {
	case runbook.ResultBlocked:
		return jobFailed, "blocked: " + rep.Error, proto.ErrBlocked
	case runbook.ResultFailed:
		return jobFailed, "failed: " + rep.Error, proto.ErrRemote
	}
	if rep.Error != "" && len(rep.Steps) == 0 {
		return jobFailed, rep.Error, proto.ErrConfig
	}
	return jobDone, fmt.Sprintf("%d step(s), result %s", len(rep.Steps), rep.Result), ""
}

// jobRowStatus names a job's row after its outcome.
func jobRowStatus(state string) string {
	switch state {
	case jobDone:
		return cluster.BatchOK
	case jobCancelled:
		return cluster.BatchCancelled
	}
	return cluster.BatchFailed
}

// jobStoreFileName is the file the job metadata lives in, beside schedules.json.
const jobStoreFileName = "jobs.json"

// jobStorePath is where the job metadata lives: the server data directory
// when there is one (the network form), else next to the audit trail, so a
// local daemon keeps it too. Empty means "in memory only".
func jobStorePath(opts Options, auditPath string) string {
	if opts.Network != nil && opts.Network.DataDir != "" {
		return filepath.Join(opts.Network.DataDir, jobStoreFileName)
	}
	if auditPath != "" {
		return filepath.Join(filepath.Dir(auditPath), jobStoreFileName)
	}
	return ""
}
