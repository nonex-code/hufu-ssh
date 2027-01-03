package daemon

// The server-side scheduler (design #522/#525).
//
// A schedule names one host and one read-only target — a dry-run runbook or a
// health sample — and a cadence: either an interval (every 5m) or a daily
// wall-clock time (at 03:30 in the server's local time zone), never both. When
// a slot comes due the scheduler starts the run through the ordinary job path,
// so it lands on the jobs topic as a job (with the job's own rows and state),
// its audit rows carry source=server / actor=system, and the per-host change
// lock is whatever the job path decides (a read-only job takes none).
//
// A slot that passed while the server was not running is recorded as missed
// and is not made up: the next run is the next slot. There is no catch-up
// burst after a restart.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const (
	// scheduleTickInterval is how often the loop looks for due schedules. It
	// only bounds how late a due run starts, not when it is due.
	scheduleTickInterval = 30 * time.Second
	// scheduleMinInterval is the shortest "every" a schedule may have.
	scheduleMinInterval = time.Minute
)

// schedule is one saved schedule. Every field is read and written under the
// store's lock.
type schedule struct {
	id      string
	target  string
	host    string
	runbook string
	// every > 0 for an interval schedule; at "HH:MM" for a daily one.
	every  time.Duration
	at     string
	atHour int
	atMin  int

	created     time.Time
	lastPlanned time.Time // the slot that was last due (run or missed)
	lastRun     time.Time
	lastJob     string
	state       string
	errMsg      string
}

// nextSlot is the first slot strictly after t.
func (sc *schedule) nextSlot(t time.Time) time.Time {
	if sc.every > 0 {
		return t.Add(sc.every)
	}
	loc := t.Local()
	slot := time.Date(t.Year(), t.Month(), t.Day(), sc.atHour, sc.atMin, 0, 0, loc.Location())
	if !slot.After(t) {
		slot = slot.AddDate(0, 0, 1)
	}
	return slot
}

// base is where the cadence is counted from: the last slot that was due, or
// the moment the schedule was created.
func (sc *schedule) base() time.Time {
	if !sc.lastPlanned.IsZero() {
		return sc.lastPlanned
	}
	return sc.created
}

func (sc *schedule) info() proto.ScheduleInfo {
	info := proto.ScheduleInfo{
		ID: sc.id, Target: sc.target, Host: sc.host, Runbook: sc.runbook,
		At: sc.at, State: sc.state, Job: sc.lastJob, Error: sc.errMsg,
		CreatedAt: jobTime(sc.created),
		NextAt:    jobTime(sc.nextSlot(sc.base())),
	}
	if sc.every > 0 {
		info.Every = sc.every.String()
	}
	if !sc.lastPlanned.IsZero() {
		info.LastPlannedAt = jobTime(sc.lastPlanned)
	}
	if !sc.lastRun.IsZero() {
		info.LastRunAt = jobTime(sc.lastRun)
	}
	return info
}

// scheduleStore keeps the schedules of this server and persists them next to
// the job metadata.
type scheduleStore struct {
	mu    sync.Mutex
	items map[string]*schedule
	order []string
	path  string
	// loadErr is what went wrong reading the file at startup (a corrupt
	// schedules.json is moved aside and the server starts with none): the
	// scheduler logs it once.
	loadErr error
}

func newScheduleStore(path string) *scheduleStore {
	st := &scheduleStore{items: map[string]*schedule{}, path: path}
	st.load()
	return st
}

func (st *scheduleStore) add(sc *schedule) {
	st.mu.Lock()
	if _, dup := st.items[sc.id]; !dup {
		st.order = append(st.order, sc.id)
	}
	st.items[sc.id] = sc
	st.saveLocked()
	st.mu.Unlock()
}

func (st *scheduleStore) get(id string) *schedule {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.items[id]
}

func (st *scheduleStore) remove(id string) bool {
	st.mu.Lock()
	_, ok := st.items[id]
	delete(st.items, id)
	for i, x := range st.order {
		if x == id {
			st.order = append(st.order[:i], st.order[i+1:]...)
			break
		}
	}
	if ok {
		st.saveLocked()
	}
	st.mu.Unlock()
	return ok
}

// list answers schedule_list: every schedule, oldest first.
func (st *scheduleStore) list() []proto.ScheduleInfo {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]proto.ScheduleInfo, 0, len(st.order))
	for _, id := range st.order {
		if sc := st.items[id]; sc != nil {
			out = append(out, sc.info())
		}
	}
	return out
}

// ids lists the schedule ids in creation order.
func (st *scheduleStore) ids() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.order...)
}

// update runs fn on the schedule under the store's lock and persists the
// result — the change and the file that records it are one step, so two
// writers racing cannot leave an older state on disk than in memory (W6-B
// P1). It reports false when the schedule is gone.
func (st *scheduleStore) update(id string, fn func(sc *schedule)) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	sc := st.items[id]
	if sc == nil {
		return false
	}
	fn(sc)
	st.saveLocked()
	return true
}

// snapshot copies one schedule for a read that does not hold the lock.
func (st *scheduleStore) snapshot(id string) (schedule, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	sc := st.items[id]
	if sc == nil {
		return schedule{}, false
	}
	return *sc, true
}

// saveLocked writes the schedules to disk atomically (tmp + rename), the same
// shape jobs.json uses: a crash must not leave half a file behind. The
// store's lock is already held (add/remove/update), so the snapshot it writes
// is the state those writers changed and no second writer can interleave its
// tmp file or put an older snapshot back on disk.
func (st *scheduleStore) saveLocked() {
	if st == nil || st.path == "" {
		return
	}
	rows := make([]proto.ScheduleInfo, 0, len(st.order))
	for _, id := range st.order {
		if sc := st.items[id]; sc != nil {
			rows = append(rows, sc.info())
		}
	}
	raw, err := json.Marshal(rows)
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

// load reads the schedules a previous run wrote. A file that cannot be parsed
// is moved aside (never silently overwritten) and the server starts with no
// schedules; an entry that does not parse is skipped and the rest survive.
func (st *scheduleStore) load() {
	if st.path == "" {
		return
	}
	raw, err := os.ReadFile(st.path)
	if err != nil {
		return
	}
	var rows []proto.ScheduleInfo
	if err := json.Unmarshal(raw, &rows); err != nil {
		st.loadErr = fmt.Errorf("schedules.json is not readable (%v); moved to %s.corrupt", err, st.path)
		_ = os.Rename(st.path, st.path+".corrupt")
		return
	}
	var bad int
	for _, info := range rows {
		sc, err := scheduleFromInfo(info)
		if err != nil {
			bad++
			continue
		}
		st.items[sc.id] = sc
		st.order = append(st.order, sc.id)
	}
	if bad > 0 {
		st.loadErr = fmt.Errorf("%d schedule(s) in schedules.json were dropped: they do not parse", bad)
	}
}

// scheduleFromInfo rebuilds one schedule from its saved form.
func scheduleFromInfo(info proto.ScheduleInfo) (*schedule, error) {
	if strings.TrimSpace(info.ID) == "" {
		return nil, fmt.Errorf("a schedule without an id")
	}
	sc := &schedule{id: info.ID, target: info.Target, host: info.Host, runbook: info.Runbook,
		state: info.State, lastJob: info.Job, errMsg: info.Error,
		created: parseJobTime(info.CreatedAt), lastPlanned: parseJobTime(info.LastPlannedAt),
		lastRun: parseJobTime(info.LastRunAt)}
	if sc.state == "" {
		sc.state = proto.SchedulePending
	}
	if sc.created.IsZero() {
		sc.created = time.Now()
	}
	switch {
	case info.Every != "":
		d, err := parseScheduleEvery(info.Every)
		if err != nil {
			return nil, err
		}
		sc.every = d
	case info.At != "":
		h, m, err := parseScheduleAt(info.At)
		if err != nil {
			return nil, err
		}
		sc.at, sc.atHour, sc.atMin = info.At, h, m
	default:
		return nil, fmt.Errorf("schedule %q has neither every nor at", info.ID)
	}
	return sc, nil
}

func parseScheduleEvery(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("every %q is not a duration (want something like 5m or 24h)", raw)
	}
	if d < scheduleMinInterval {
		return 0, fmt.Errorf("every %s is too short: the shortest interval is %s", d, scheduleMinInterval)
	}
	return d, nil
}

// parseScheduleAt reads "HH:MM" as a 24-hour wall-clock time.
func parseScheduleAt(raw string) (hour, min int, err error) {
	raw = strings.TrimSpace(raw)
	h, m, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, 0, fmt.Errorf("at %q is not HH:MM", raw)
	}
	hour, herr := strconv.Atoi(h)
	min, merr := strconv.Atoi(m)
	if herr != nil || merr != nil || hour < 0 || hour > 23 || min < 0 || min > 59 || len(m) != 2 {
		return 0, 0, fmt.Errorf("at %q is not a 24-hour HH:MM time", raw)
	}
	return hour, min, nil
}

// scheduleArgs are the arguments of schedule_save (Request.Args).
type scheduleArgs struct {
	ID      string `json:"id"`
	Target  string `json:"target"`
	Host    string `json:"host"`
	Runbook string `json:"runbook"`
	Every   string `json:"every"`
	At      string `json:"at"`
	// DryRun is accepted only as true or absent: a scheduled run is read-only.
	// An explicit false is refused rather than ignored.
	DryRun *bool `json:"dry_run"`
}

// handleScheduleOp answers schedule_list, schedule_save and schedule_delete.
// The capability gate has already run on the mux path (opcap: list is read,
// save and delete are admin).
func (s *Server) handleScheduleOp(ctx context.Context, req proto.Request) proto.Response {
	switch req.Op {
	case proto.OpScheduleList:
		return proto.Response{OK: true, Host: req.Host, Schedules: s.schedules.list()}
	case proto.OpScheduleSave:
		var a scheduleArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, "schedule_save: the arguments are not a JSON object", req.Host)
		}
		return s.saveSchedule(req, a)
	case proto.OpScheduleDelete:
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(req.Args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
			return fail(proto.ErrUsage, "schedule_delete needs the schedule id", req.Host)
		}
		// Deleting is idempotent: a schedule that is already gone is not an
		// error, the client got what it asked for.
		if !s.schedules.remove(strings.TrimSpace(a.ID)) {
			return proto.Response{OK: true, Host: req.Host}
		}
		return proto.Response{OK: true, Host: req.Host}
	}
	return fail(proto.ErrUnsupported, "unknown schedule op", req.Host)
}

func (s *Server) saveSchedule(req proto.Request, a scheduleArgs) proto.Response {
	a.ID = strings.TrimSpace(a.ID)
	a.Target = strings.TrimSpace(a.Target)
	a.Host = strings.TrimSpace(a.Host)
	a.Runbook = strings.TrimSpace(a.Runbook)
	a.Every = strings.TrimSpace(a.Every)
	a.At = strings.TrimSpace(a.At)

	// Only read-only targets exist (#525): a dry-run runbook or a health
	// sample. A schedule can never change a host.
	if a.Target != proto.ScheduleTargetHealth && a.Target != proto.ScheduleTargetRunbook {
		return fail(proto.ErrUsage, fmt.Sprintf("schedule_save: target must be %q or %q (a scheduled run is read-only)", proto.ScheduleTargetHealth, proto.ScheduleTargetRunbook), req.Host)
	}
	if a.DryRun != nil && !*a.DryRun {
		return fail(proto.ErrUsage, "schedule_save: a scheduled run is read-only; dry_run=false is not allowed", req.Host)
	}
	if a.Host == "" {
		return fail(proto.ErrUsage, "schedule_save needs host", req.Host)
	}
	if a.Target == proto.ScheduleTargetRunbook && a.Runbook == "" {
		return fail(proto.ErrUsage, "schedule_save: a runbook schedule needs runbook", req.Host)
	}
	if a.Target == proto.ScheduleTargetHealth && a.Runbook != "" {
		return fail(proto.ErrUsage, "schedule_save: a health schedule takes no runbook", req.Host)
	}
	// Exactly one cadence: every <dur> or at HH:MM, never both and never none.
	if (a.Every == "") == (a.At == "") {
		return fail(proto.ErrUsage, "schedule_save needs exactly one of every (a duration like 5m) and at (a daily HH:MM)", req.Host)
	}
	sc := &schedule{target: a.Target, host: a.Host, runbook: a.Runbook, state: proto.SchedulePending, created: time.Now()}
	if a.Every != "" {
		d, err := parseScheduleEvery(a.Every)
		if err != nil {
			return fail(proto.ErrUsage, "schedule_save: "+err.Error(), req.Host)
		}
		sc.every = d
	} else {
		h, m, err := parseScheduleAt(a.At)
		if err != nil {
			return fail(proto.ErrUsage, "schedule_save: "+err.Error(), req.Host)
		}
		sc.at, sc.atHour, sc.atMin = a.At, h, m
	}
	if a.ID == "" {
		sc.id = "sc-" + newID()[:8]
	} else {
		old, ok := s.schedules.snapshot(a.ID)
		if !ok {
			return fail(proto.ErrUsage, fmt.Sprintf("schedule_save: no schedule %q to change", a.ID), req.Host)
		}
		// Changing a schedule keeps what it has done so far: a save is not a
		// reset. The one exception is the cadence itself — when every or at
		// changes, the old slot means nothing and the cadence starts again.
		sc.id = a.ID
		sc.lastRun, sc.lastJob, sc.state, sc.errMsg = old.lastRun, old.lastJob, old.state, old.errMsg
		if old.every == sc.every && old.at == sc.at {
			// Same cadence: the schedule keeps its anchor (its creation, or the
			// last slot it was due at) and so its next slot.
			sc.created = old.created
			sc.lastPlanned = old.lastPlanned
		} else {
			// A new cadence restarts the count from this save. Keeping the old
			// anchor (created or last_planned) would put next_at in the past and
			// let the next tick report the edit itself as a missed slot (W6-B S2).
			sc.created = s.scheduleNowTime()
		}
	}
	s.schedules.add(sc)
	for _, row := range s.schedules.list() {
		if row.ID == sc.id {
			return proto.Response{OK: true, Host: req.Host, Schedules: []proto.ScheduleInfo{row}}
		}
	}
	return fail(proto.ErrInternal, "schedule_save: the schedule did not land in the list", req.Host)
}

// scheduleStoreFileName is the file the schedules live in, beside jobs.json.
const scheduleStoreFileName = "schedules.json"

// scheduleStorePath puts schedules.json beside jobs.json (same directory, same
// 0700/0600 rules), so a server keeps all of its own metadata in one place.
func scheduleStorePath(opts Options, auditPath string) string {
	jobs := jobStorePath(opts, auditPath)
	if jobs == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(jobs), scheduleStoreFileName)
}

// startScheduler runs the scheduling loop until ctx ends or the server closes.
// A test replaces the tick interval and the clock (s.scheduleTick,
// s.scheduleNow) or calls runDueSchedules directly.
func (s *Server) startScheduler(ctx context.Context) {
	if s.schedules == nil {
		return
	}
	if s.schedules.loadErr != nil {
		s.serverLogEvent(logWarn, "daemon", "", "schedules", "err", s.schedules.loadErr.Error())
	}
	interval := s.scheduleTick
	if interval <= 0 {
		interval = scheduleTickInterval
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-t.C:
				s.runDueSchedules(s.scheduleNowTime())
			}
		}
	}()
}

func (s *Server) scheduleNowTime() time.Time {
	if s.scheduleNow != nil {
		return s.scheduleNow()
	}
	return time.Now()
}

// runDueSchedules is one pass: every schedule whose slot has come starts its
// run, every schedule that lost a slot while the server was down is marked
// missed (and never made up).
func (s *Server) runDueSchedules(now time.Time) {
	if s.schedules == nil {
		return
	}
	for _, id := range s.schedules.ids() {
		s.tickSchedule(id, now)
	}
}

func (s *Server) tickSchedule(id string, now time.Time) {
	sc, ok := s.schedules.snapshot(id)
	if !ok {
		return
	}
	due := sc.nextSlot(sc.base())
	if due.After(now) {
		return
	}
	// A slot that is already behind by a whole cadence means at least one
	// slot passed while nobody was running the server: record the miss and
	// move the cadence on to the latest slot instead of catching up.
	if next := sc.nextSlot(due); !next.After(now) {
		last := due
		for slot := next; !slot.After(now); slot = sc.nextSlot(slot) {
			last = slot
		}
		s.schedules.update(id, func(sc *schedule) {
			sc.lastPlanned = last
			sc.state = proto.ScheduleMissed
			sc.errMsg = fmt.Sprintf("missed: the slot at %s passed while the server was not running", jobTime(last))
		})
		return
	}
	s.fireSchedule(sc, due, now)
}

// fireSchedule starts the scheduled run as a job and records the slot. The
// slot (last_planned, last_run, last_job) is written on the schedule BEFORE
// the job's goroutine starts, so a job can never finish before the schedule
// points at it (W6-B P2). The state is announced as ok when the run got under
// way; the job's own completion then records what it came to
// (recordScheduledOutcome, run before the job's done channel closes), so "ok"
// never stands for a run that failed (W6-B S1).
func (s *Server) fireSchedule(sc schedule, due, now time.Time) {
	j, start, err := s.startScheduledRun(sc)
	if err != nil {
		s.schedules.update(sc.id, func(s2 *schedule) {
			s2.lastPlanned = due
			s2.lastRun = now
			s2.state = proto.ScheduleFailed
			s2.errMsg = err.Error()
		})
		return
	}
	s.schedules.update(sc.id, func(s2 *schedule) {
		s2.lastPlanned = due
		s2.lastRun = now
		s2.lastJob = j.id
		s2.state = proto.ScheduleOK
		s2.errMsg = ""
	})
	start()
}

// recordScheduledOutcome writes what a scheduled job came to on its schedule:
// done leaves it ok, failed records the job's error text, cancelled says so. A
// newer slot that fired while this job ran wins (the schedule no longer points
// at this job), and a clean run whose ok is already recorded writes nothing.
func (s *Server) recordScheduledOutcome(id string, j *job) {
	info := j.info()
	state := proto.ScheduleOK
	errMsg := ""
	switch info.State {
	case jobDone:
	case jobCancelled:
		state, errMsg = proto.ScheduleFailed, "the scheduled run was cancelled"
	default:
		state = proto.ScheduleFailed
		if info.Error != nil && info.Error.Code != "" {
			errMsg = info.Error.Code
			if info.Error.Message != "" {
				errMsg += ": " + info.Error.Message
			}
		} else {
			errMsg = info.Summary
		}
		if errMsg == "" {
			errMsg = "the scheduled run failed (" + info.State + ")"
		}
	}
	sc, ok := s.schedules.snapshot(id)
	if !ok || sc.lastJob != j.id || (sc.state == state && sc.errMsg == errMsg) {
		return
	}
	s.schedules.update(id, func(s2 *schedule) {
		if s2.lastJob != j.id {
			return
		}
		s2.state = state
		s2.errMsg = errMsg
	})
}

// startScheduledRun registers the job of one due slot and returns the
// function that runs it. Both targets go through the ordinary job path: the
// runbook one is the runbook_run job the mux op starts, the health one is a
// job over the health op. Registering is separate from starting so the slot
// can be recorded on the schedule before the job exists to finish (W6-B P2).
func (s *Server) startScheduledRun(sc schedule) (*job, func(), error) {
	switch sc.target {
	case proto.ScheduleTargetRunbook:
		return s.startScheduledRunbook(sc)
	case proto.ScheduleTargetHealth:
		return s.startScheduledHealth(sc)
	}
	return nil, nil, fmt.Errorf("unknown schedule target %q", sc.target)
}

// startScheduledRunbook registers the dry-run runbook job exactly as a client
// would, with the server as its source. A read-only job takes no change lock.
func (s *Server) startScheduledRunbook(sc schedule) (*job, func(), error) {
	args, err := json.Marshal(map[string]any{
		"host": sc.host, "runbook": sc.runbook, "dry_run": true,
		"run_id": fmt.Sprintf("run-%s-%s", sc.runbook, sc.id),
	})
	if err != nil {
		return nil, nil, err
	}
	ctx := withRequestSource(context.Background(), proto.SourceServer)
	resp, start := s.registerRunbookJob(ctx, proto.Request{
		Op: "runbook_run", Host: sc.host, Source: proto.SourceServer, Tool: "schedule", SessionID: "schedule-" + sc.id,
	}, args, func(j *job) { s.recordScheduledOutcome(sc.id, j) })
	if !resp.OK || resp.Job == "" || start == nil {
		if resp.Error != nil {
			return nil, nil, fmt.Errorf("%s: %s", resp.Error.Code, resp.Error.Message)
		}
		return nil, nil, fmt.Errorf("the runbook job did not start")
	}
	j := s.jobs.get(resp.Job)
	if j == nil {
		return nil, nil, fmt.Errorf("the runbook job %s is not in the registry", resp.Job)
	}
	return j, start, nil
}

// startScheduledHealth registers one health sample as a job. The op is health,
// which the daemon serves on the mux path too; the job records the outcome so
// the jobs topic and job_get show scheduled runs like any other job. Whether
// the sample worked (an unknown host, a refused connection) is the job's
// terminal state, not an error this function can refuse up front: the job's
// completion records it on the schedule (recordScheduledOutcome).
func (s *Server) startScheduledHealth(sc schedule) (*job, func(), error) {
	j, jctx := s.newJob("health", sc.host, proto.SourceServer, "schedule-"+sc.id, []string{sc.host}, false)
	j.setOnDone(func() { s.recordScheduledOutcome(sc.id, j) })
	return j, func() { go s.runHealthJob(jctx, j, sc.host) }, nil
}

// runHealthJob runs the health op once for one host and finishes the job.
func (s *Server) runHealthJob(ctx context.Context, j *job, host string) {
	defer j.closeDone()
	if ctx.Err() != nil {
		s.finishJob(j, jobCancelled, "cancelled before it started", nil, "", "")
		return
	}
	j.setRunning()
	s.jobs.save()
	s.publishJob(j, map[string]any{"type": "job.step", "phase": "start", "host": host})

	// The request goes through the job's own transport (jobCall), so it is the
	// same path a job's per-host request takes: the daemon's dispatch, the
	// audit row with source=server, and a job.step event around it.
	call := s.jobCall(j, proto.SourceServer)
	resp := call(ctx, proto.Request{
		Op: proto.OpHealth, Host: host, Source: proto.SourceServer, Tool: "schedule", SessionID: j.session,
	})

	row := proto.JobRow{Host: host, Status: cluster.BatchOK, DurationMs: resp.DurationMs}
	state, code, msg := jobDone, "", ""
	switch {
	case ctx.Err() != nil:
		state, row.Status = jobCancelled, cluster.BatchCancelled
	case resp.Error != nil:
		state, row.Status = jobFailed, cluster.BatchFailed
		row.ErrorCode, row.Error = resp.Error.Code, resp.Error.Message
		code, msg = resp.Error.Code, resp.Error.Message
	case resp.ExitCode != nil && *resp.ExitCode != 0:
		state, row.Status = jobFailed, cluster.BatchFailed
		row.ExitCode = resp.ExitCode
		code = proto.ErrRemote
		msg = fmt.Sprintf("health exited %d", *resp.ExitCode)
	}
	if resp.Health != nil {
		row.Summary = "health " + resp.Health.Status
		if resp.Health.Reason != "" {
			row.Summary += ": " + resp.Health.Reason
		}
		// A sample that came back as an error or that needed a session the
		// server no longer has is not a healthy run: the job says so.
		if state == jobDone && (resp.Health.Status == health.StatusError || resp.Health.Status == health.StatusNoSession) {
			state, row.Status = jobFailed, cluster.BatchFailed
			code, msg = proto.ErrRemote, row.Summary
		}
	}
	if row.Summary == "" {
		row.Summary = state + " (" + host + ")"
	}
	s.addJobRow(j, row)
	result, _ := json.Marshal(resp)
	s.finishJob(j, state, row.Summary, result, code, msg)
}
