package daemon

// Tests for the server-side scheduler: saving and deleting a schedule, a due
// slot starting exactly one job, a slot lost while the server was down being
// recorded as missed instead of made up, the read-only-only rule, the admin
// capability gate, a corrupt schedules file, and the loop that drives it.

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// scheduleTestServer is a daemon whose per-host requests go to a fake that
// answers ok, so a scheduled health run finishes at once.
func scheduleTestServer(t *testing.T) (*Server, *jobFake, *frameSink) {
	t.Helper()
	// An unlocked vault: the mux path refuses every op but unlock and
	// server_info while it is locked, and the gate test drives that path.
	s := newTestServer(t, nil, "correct-horse")
	fake := newJobFake()
	s.jobDispatch = fake.dispatch
	sink := &frameSink{}
	s.bus.subscribe("sub-sched", "conn-9", []string{wire.TopicJobs}, nil, sink.sink())
	t.Cleanup(func() {
		for _, j := range s.jobs.all() {
			select {
			case <-j.done:
			case <-time.After(3 * time.Second):
			}
		}
	})
	return s, fake, sink
}

func scheduleSave(t *testing.T, s *Server, args map[string]any) proto.Response {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return s.handleScheduleOp(context.Background(), proto.Request{Op: proto.OpScheduleSave, Args: raw})
}

func scheduleDelete(t *testing.T, s *Server, id string) proto.Response {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": id})
	return s.handleScheduleOp(context.Background(), proto.Request{Op: proto.OpScheduleDelete, Args: raw})
}

func scheduleList(t *testing.T, s *Server) []proto.ScheduleInfo {
	t.Helper()
	resp := s.handleScheduleOp(context.Background(), proto.Request{Op: proto.OpScheduleList})
	if !resp.OK {
		t.Fatalf("schedule_list = %+v", resp)
	}
	return resp.Schedules
}

// backdate moves a schedule's creation and last slot into the past, the way a
// clock would have.
func backdate(t *testing.T, s *Server, id string, created, lastPlanned time.Time) {
	t.Helper()
	if !s.schedules.update(id, func(sc *schedule) {
		sc.created = created
		sc.lastPlanned = lastPlanned
	}) {
		t.Fatalf("no schedule %s", id)
	}
}

func TestScheduleSaveListDelete(t *testing.T) {
	s, _, _ := scheduleTestServer(t)

	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "5m"})
	if !save.OK || len(save.Schedules) != 1 {
		t.Fatalf("schedule_save = %+v", save)
	}
	sc := save.Schedules[0]
	if sc.ID == "" || sc.Target != "health" || sc.Host != "h1" || sc.Every != "5m0s" {
		t.Fatalf("saved schedule = %+v", sc)
	}
	if sc.State != proto.SchedulePending || sc.NextAt == "" {
		t.Fatalf("a new schedule must be pending with a next slot: %+v", sc)
	}

	list := scheduleList(t, s)
	if len(list) != 1 || list[0].ID != sc.ID {
		t.Fatalf("schedule_list = %+v", list)
	}

	// a daily schedule carries at, not every
	daily := scheduleSave(t, s, map[string]any{"target": "runbook", "host": "h1", "runbook": "ssh-hardening", "at": "03:30"})
	if !daily.OK || len(daily.Schedules) != 1 || daily.Schedules[0].At != "03:30" || daily.Schedules[0].Every != "" {
		t.Fatalf("daily schedule_save = %+v", daily)
	}
	if daily.Schedules[0].Runbook != "ssh-hardening" {
		t.Fatalf("the runbook was not kept: %+v", daily.Schedules[0])
	}
	if len(scheduleList(t, s)) != 2 {
		t.Fatalf("schedule_list = %d, want 2", len(scheduleList(t, s)))
	}

	// saving an existing id changes it in place and keeps its id
	upd := scheduleSave(t, s, map[string]any{"id": sc.ID, "target": "health", "host": "h2", "every": "10m"})
	if !upd.OK || len(upd.Schedules) != 1 || upd.Schedules[0].ID != sc.ID || upd.Schedules[0].Host != "h2" || upd.Schedules[0].Every != "10m0s" {
		t.Fatalf("schedule_save update = %+v", upd)
	}
	if len(scheduleList(t, s)) != 2 {
		t.Fatalf("an update added a schedule: %d", len(scheduleList(t, s)))
	}
	if bad := scheduleSave(t, s, map[string]any{"id": "sc-nope", "target": "health", "host": "h1", "every": "5m"}); bad.Error == nil || bad.Error.Code != proto.ErrUsage {
		t.Fatalf("saving an unknown id = %+v, want usage", bad)
	}

	// delete removes it and is idempotent
	if del := scheduleDelete(t, s, sc.ID); !del.OK {
		t.Fatalf("schedule_delete = %+v", del)
	}
	if got := len(scheduleList(t, s)); got != 1 {
		t.Fatalf("after delete schedule_list = %d, want 1", got)
	}
	if del := scheduleDelete(t, s, sc.ID); !del.OK || del.Error != nil {
		t.Fatalf("deleting twice = %+v, want ok", del)
	}
	if bad := s.handleScheduleOp(context.Background(), proto.Request{Op: proto.OpScheduleDelete, Args: json.RawMessage(`{}`)}); bad.Error == nil || bad.Error.Code != proto.ErrUsage {
		t.Fatalf("schedule_delete without an id = %+v", bad)
	}
}

// A slot that has come due starts exactly one job, and the same slot never
// starts a second one.
func TestScheduleFiresOnceWhenDue(t *testing.T) {
	s, fake, sink := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "1m"})
	id := save.Schedules[0].ID

	now := time.Now()
	backdate(t, s, id, now.Add(-90*time.Second), time.Time{})
	// one slot (created+1m) is in the past, the next one is not: it is due now
	s.runDueSchedules(now)

	rows := scheduleList(t, s)
	if len(rows) != 1 || rows[0].State != proto.ScheduleOK || rows[0].Job == "" {
		t.Fatalf("after the due tick: %+v", rows)
	}
	jobID := rows[0].Job
	if rows[0].LastPlannedAt == "" || rows[0].LastRunAt == "" {
		t.Fatalf("the run did not record its slot: %+v", rows[0])
	}

	// The run went through the job path: job_get answers and the jobs topic
	// carried it.
	j := s.jobs.get(jobID)
	if j == nil {
		t.Fatalf("no job %s in the registry", jobID)
	}
	get := s.handleJobOp(context.Background(), proto.Request{Op: "job_get", Job: jobID}, nil)
	if !get.OK || len(get.Jobs) != 1 || get.Jobs[0].Job != jobID || get.Jobs[0].Op != "health" {
		t.Fatalf("job_get of the scheduled run = %+v", get)
	}
	select {
	case <-j.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the scheduled health job did not finish")
	}
	finished := s.handleJobOp(context.Background(), proto.Request{Op: "job_get", Job: jobID}, nil)
	if len(finished.Jobs) != 1 {
		t.Fatalf("job_get after the run = %+v", finished)
	}
	if got := finished.Jobs[0]; got.State != proto.JobDone || len(got.Rows) != 1 || got.Rows[0].Host != "h1" {
		t.Fatalf("the scheduled job = %+v", got)
	}
	if fake.count() != 1 {
		t.Fatalf("health requests = %d, want 1", fake.count())
	}
	if len(sink.events(wire.TopicJobs)) == 0 {
		t.Fatal("the scheduled run did not reach the jobs topic")
	}

	// The same slot is not due again.
	s.runDueSchedules(now)
	if rows := scheduleList(t, s); rows[0].Job != jobID || rows[0].State != proto.ScheduleOK {
		t.Fatalf("the slot fired twice: %+v", rows[0])
	}
	if got := len(s.jobs.list()); got != 1 {
		t.Fatalf("jobs = %d, want 1", got)
	}
}

// A runbook schedule starts a dry-run runbook job (never a changing one).
func TestScheduleRunbookStartsADryRunJob(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "runbook", "host": "h1", "runbook": "ssh-hardening", "every": "1m"})
	id := save.Schedules[0].ID
	now := time.Now()
	backdate(t, s, id, now.Add(-90*time.Second), time.Time{})

	s.runDueSchedules(now)
	rows := scheduleList(t, s)
	if len(rows) != 1 || rows[0].Job == "" {
		t.Fatalf("the runbook schedule did not fire: %+v", rows)
	}
	j := s.jobs.get(rows[0].Job)
	if j == nil {
		t.Fatalf("no job %s", rows[0].Job)
	}
	if j.op != "runbook_run" {
		t.Fatalf("job op = %q, want runbook_run", j.op)
	}
	if j.source != proto.SourceServer {
		t.Fatalf("job source = %q, want the server", j.source)
	}
	// A read-only job takes no change lock, so nothing is held anywhere.
	s.locks.mu.Lock()
	held := len(s.locks.hosts)
	s.locks.mu.Unlock()
	if held != 0 {
		t.Fatalf("a read-only scheduled run holds %d host lock(s)", held)
	}
	select {
	case <-j.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runbook job did not finish")
	}
}

// A slot that passed while the server was down is recorded as missed and is
// not made up: no job is started, and the cadence moves on.
func TestMissedSlotIsRecordedAndNotMadeUp(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "1m"})
	id := save.Schedules[0].ID

	now := time.Now()
	// created five minutes ago, nothing ever ran: five slots are behind us
	backdate(t, s, id, now.Add(-5*time.Minute), time.Time{})
	s.runDueSchedules(now)

	rows := scheduleList(t, s)
	if len(rows) != 1 || rows[0].State != proto.ScheduleMissed {
		t.Fatalf("state = %q, want missed: %+v", rows[0].State, rows[0])
	}
	if rows[0].Job != "" {
		t.Fatalf("a missed slot started a job: %+v", rows[0])
	}
	if len(s.jobs.list()) != 0 {
		t.Fatalf("a missed slot created %d job(s), want 0 (no catch-up)", len(s.jobs.list()))
	}
	if !strings.Contains(rows[0].Error, "missed") {
		t.Fatalf("the missed slot carries no reason: %q", rows[0].Error)
	}
	planned := parseJobTime(rows[0].LastPlannedAt)
	if planned.IsZero() || now.Sub(planned) > time.Minute {
		t.Fatalf("last_planned_at = %q, want the latest slot at or before now", rows[0].LastPlannedAt)
	}
	next := parseJobTime(rows[0].NextAt)
	if !next.After(now) {
		t.Fatalf("next_at = %q, want the next slot after now", rows[0].NextAt)
	}

	// The missed slot is not retried on the next tick either.
	s.runDueSchedules(now.Add(time.Second))
	if len(s.jobs.list()) != 0 {
		t.Fatalf("a missed slot was made up later: %d job(s)", len(s.jobs.list()))
	}

	// A daily schedule loses a slot the same way (the server was down over it).
	daily := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "at": "03:30"})
	did := daily.Schedules[0].ID
	backdate(t, s, did, now.Add(-50*time.Hour), time.Time{})
	s.runDueSchedules(now)
	for _, row := range scheduleList(t, s) {
		if row.ID == did && row.State != proto.ScheduleMissed {
			t.Fatalf("the daily schedule state = %q, want missed", row.State)
		}
		if row.ID == did && row.Job != "" {
			t.Fatalf("the daily missed slot started a job: %+v", row)
		}
	}
}

// Only a read-only target may be scheduled; the cadence is every xor at.
func TestScheduleSaveRefusesWhatItCannotRun(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	no := map[string]any{"target": "health", "host": "h1", "every": "5m"}
	if r := scheduleSave(t, s, map[string]any{"target": "exec", "host": "h1", "every": "5m"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("a changing target = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, map[string]any{"target": "runbook", "host": "h1", "runbook": "x", "dry_run": false, "every": "5m"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("dry_run=false = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, map[string]any{"target": "health", "host": "", "every": "5m"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("no host = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, map[string]any{"target": "runbook", "host": "h1", "every": "5m"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("a runbook schedule without a runbook = %+v, want usage", r)
	}
	both := map[string]any{"target": "health", "host": "h1", "every": "5m", "at": "03:30"}
	if r := scheduleSave(t, s, both); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("every and at together = %+v, want usage", r)
	}
	none := map[string]any{"target": "health", "host": "h1"}
	if r := scheduleSave(t, s, none); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("neither every nor at = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "30s"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("every 30s = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "at": "25:00"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("at 25:00 = %+v, want usage", r)
	}
	if r := scheduleSave(t, s, no); !r.OK {
		t.Fatalf("the sane schedule was refused: %+v", r)
	}
}

// schedule_list needs read; schedule_save and schedule_delete need admin.
func TestScheduleOpsAreGated(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	ctx := context.Background()
	args := json.RawMessage(`{"target":"health","host":"h1","every":"5m"}`)

	reader := &muxConn{id: "conn-r", dev: wire.DeviceIdentity{ID: "d-r", Kind: wire.DeviceCLI, Caps: []string{"read"}}}
	if resp, _ := s.muxDispatch(ctx, reader, "r1", proto.Request{Op: proto.OpScheduleList}, nil); resp.Error != nil || !resp.OK {
		t.Fatalf("schedule_list for a reader = %+v", resp)
	}
	if resp, _ := s.muxDispatch(ctx, reader, "r2", proto.Request{Op: proto.OpScheduleSave, Args: args}, nil); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("schedule_save without admin = %+v, want blocked", resp)
	}
	if resp, _ := s.muxDispatch(ctx, reader, "r3", proto.Request{Op: proto.OpScheduleDelete, Args: json.RawMessage(`{"id":"sc-1"}`)}, nil); resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("schedule_delete without admin = %+v, want blocked", resp)
	}

	admin := &muxConn{id: "conn-a", dev: wire.DeviceIdentity{ID: "d-a", Kind: wire.DeviceCLI, Caps: []string{"read", "admin"}}}
	if resp, _ := s.muxDispatch(ctx, admin, "r4", proto.Request{Op: proto.OpScheduleSave, Args: args}, nil); resp.Error != nil || !resp.OK {
		t.Fatalf("schedule_save with admin = %+v", resp)
	}
	if got := len(scheduleList(t, s)); got != 1 {
		t.Fatalf("schedules after the admin save = %d, want 1", got)
	}
}

// A schedules.json that cannot be read is moved aside (never overwritten) and
// the server starts with no schedules; a single bad entry drops only itself.
func TestCorruptSchedulesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedules.json")

	if err := os.WriteFile(path, []byte("{not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := newScheduleStore(path)
	if st.loadErr == nil {
		t.Fatal("a corrupt schedules.json was not reported")
	}
	if len(st.list()) != 0 {
		t.Fatalf("schedules = %d, want 0", len(st.list()))
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatalf("the corrupt file was not moved aside: %v", err)
	}
	// and the store still works afterwards
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}

	// one bad entry among good ones: the good one survives
	good, _ := json.Marshal([]proto.ScheduleInfo{
		{ID: "sc-good", Target: "health", Host: "h1", Every: "5m0s", State: proto.SchedulePending},
		{ID: "sc-bad", Target: "health", Host: "h1", At: "nope"},
		{ID: "sc-neither", Target: "health", Host: "h1"},
	})
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	st = newScheduleStore(path)
	if st.loadErr == nil || !strings.Contains(st.loadErr.Error(), "dropped") {
		t.Fatalf("loadErr = %v, want a note about the dropped entries", st.loadErr)
	}
	if rows := st.list(); len(rows) != 1 || rows[0].ID != "sc-good" || rows[0].Every != "5m0s" {
		t.Fatalf("surviving schedules = %+v", rows)
	}
}

// The loop started with the server ticks on its own and stops with Shutdown.
func TestSchedulerLoopFiresAndStops(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "1m"})
	id := save.Schedules[0].ID

	var mu sync.Mutex
	now := time.Now()
	s.scheduleNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	s.scheduleTick = 5 * time.Millisecond
	backdate(t, s, id, now.Add(-90*time.Second), time.Time{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startScheduler(ctx)

	waitFor(t, "the scheduler loop to fire the due schedule", func() bool {
		rows := scheduleList(t, s)
		return len(rows) == 1 && rows[0].Job != "" && rows[0].State == proto.ScheduleOK
	})
	first := scheduleList(t, s)[0].Job
	if first == "" {
		t.Fatal("no job from the scheduler loop")
	}

	// Shutdown stops the loop: moving the clock past the next slot starts
	// nothing more.
	s.Shutdown()
	mu.Lock()
	now = now.Add(5 * time.Minute)
	mu.Unlock()
	time.Sleep(80 * time.Millisecond)
	if got := len(s.jobs.list()); got != 1 {
		t.Fatalf("jobs after Shutdown = %d, want 1 (the loop must have stopped)", got)
	}
}

// A scheduled run that fails records the failure on the schedule: the state
// follows the job's terminal state and carries the job's error text, so "ok"
// never stands for a run that failed (W6-B S1).
func TestFailedScheduledRunIsRecordedAsFailed(t *testing.T) {
	// An empty catalogue: the health sample for this host fails with
	// unknown_host inside the job.
	s := newTestServer(t, nil, "correct-horse")
	t.Cleanup(func() {
		for _, j := range s.jobs.all() {
			select {
			case <-j.done:
			case <-time.After(3 * time.Second):
			}
		}
	})
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "nope-host", "every": "1m"})
	id := save.Schedules[0].ID
	now := time.Now()
	backdate(t, s, id, now.Add(-90*time.Second), time.Time{})
	s.runDueSchedules(now)

	waitFor(t, "the schedule to record the failed run", func() bool {
		rows := scheduleList(t, s)
		return len(rows) == 1 && rows[0].State == proto.ScheduleFailed
	})
	// The outcome is written to schedules.json as well: wait for that write so
	// the test's temp dir is not removed under it.
	waitFor(t, "the failed run to reach schedules.json", func() bool {
		raw, err := os.ReadFile(s.schedules.path)
		return err == nil && strings.Contains(string(raw), proto.ScheduleFailed)
	})
	rows := scheduleList(t, s)
	if rows[0].Job == "" {
		t.Fatalf("the failed run did not record its job: %+v", rows[0])
	}
	if !strings.Contains(rows[0].Error, proto.ErrUnknownHost) {
		t.Fatalf("schedule error = %q, want the job's %s", rows[0].Error, proto.ErrUnknownHost)
	}
	info := jobInfoOf(t, s, rows[0].Job)
	if info.State != proto.JobFailed {
		t.Fatalf("job state = %q, want failed", info.State)
	}
}

// A healthy run leaves the schedule ok once the job has ended, with no error.
func TestSuccessfulScheduledRunStaysOK(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "1m"})
	id := save.Schedules[0].ID
	now := time.Now()
	backdate(t, s, id, now.Add(-90*time.Second), time.Time{})
	s.runDueSchedules(now)
	rows := scheduleList(t, s)
	if len(rows) != 1 || rows[0].Job == "" {
		t.Fatalf("the due slot did not fire: %+v", rows)
	}
	j := s.jobs.get(rows[0].Job)
	select {
	case <-j.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the scheduled health job did not finish")
	}
	waitFor(t, "the schedule to record the successful run", func() bool {
		rows := scheduleList(t, s)
		return len(rows) == 1 && rows[0].State == proto.ScheduleOK && rows[0].Error == ""
	})
}

// Changing a schedule's cadence restarts the count from the save: next_at is
// in the future and the next tick does not report the edit itself as a missed
// slot (W6-B S2).
func TestCadenceChangeMovesNextAtIntoTheFuture(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	save := scheduleSave(t, s, map[string]any{"target": "health", "host": "h1", "every": "5m"})
	id := save.Schedules[0].ID
	now := time.Now()
	// A schedule created two hours ago, last due five minutes ago.
	backdate(t, s, id, now.Add(-2*time.Hour), now.Add(-5*time.Minute))

	upd := scheduleSave(t, s, map[string]any{"id": id, "target": "health", "host": "h1", "every": "1h"})
	if !upd.OK || len(upd.Schedules) != 1 {
		t.Fatalf("schedule_save = %+v", upd)
	}
	next := parseJobTime(upd.Schedules[0].NextAt)
	if !next.After(now) {
		t.Fatalf("next_at after the cadence change = %q, want a slot in the future", upd.Schedules[0].NextAt)
	}
	// The next ticks neither call it a miss nor start a job.
	s.runDueSchedules(now)
	s.runDueSchedules(now.Add(2 * time.Second))
	rows := scheduleList(t, s)
	if rows[0].State == proto.ScheduleMissed || strings.Contains(rows[0].Error, "missed") {
		t.Fatalf("a cadence change was reported as a missed slot: %+v", rows[0])
	}
	if got := len(s.jobs.list()); got != 0 {
		t.Fatalf("a cadence change started %d job(s), want 0", got)
	}

	// A save that keeps the cadence keeps the anchor too: next_at does not move.
	kept := scheduleSave(t, s, map[string]any{"id": id, "target": "health", "host": "h1", "every": "1h"})
	if !kept.OK || len(kept.Schedules) != 1 {
		t.Fatalf("schedule_save (same cadence) = %+v", kept)
	}
	if kept.Schedules[0].NextAt != upd.Schedules[0].NextAt {
		t.Fatalf("a same-cadence save moved next_at: %q -> %q", upd.Schedules[0].NextAt, kept.Schedules[0].NextAt)
	}
}

// Changing a schedule and writing schedules.json are one step: concurrent
// writers must never leave an older state on disk than in memory (W6-B P1).
func TestScheduleStoreConcurrentUpdatesMatchDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedules.json")
	st := newScheduleStore(path)
	st.add(&schedule{id: "sc-1", target: proto.ScheduleTargetHealth, host: "h1", every: time.Minute,
		state: proto.SchedulePending, created: time.Now()})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				st.update("sc-1", func(sc *schedule) {
					if (w+n)%2 == 0 {
						sc.state, sc.errMsg = proto.ScheduleOK, ""
					} else {
						sc.state, sc.errMsg = proto.ScheduleFailed, "boom"
					}
				})
			}
		}(w)
	}
	wg.Wait()
	want, ok := st.snapshot("sc-1")
	if !ok {
		t.Fatal("the schedule vanished")
	}
	reloaded := newScheduleStore(path)
	got, ok := reloaded.snapshot("sc-1")
	if !ok {
		t.Fatal("schedules.json lost the schedule")
	}
	if got.state != want.state || got.errMsg != want.errMsg {
		t.Fatalf("schedules.json says state=%q err=%q, the store says state=%q err=%q (a stale write won)",
			got.state, got.errMsg, want.state, want.errMsg)
	}
}

// readMuxResponse reads frames from a mux connection until the response for id
// arrives and hands back the line as it was on the wire.
func readMuxResponse(t *testing.T, rd *wire.Reader, id string) (*wire.Frame, string) {
	t.Helper()
	for {
		f, err := rd.Next()
		if err != nil {
			t.Fatalf("reading the response for %s: %v", id, err)
		}
		if f.Kind == wire.KindResponse && f.Response != nil && f.Response.ID == id {
			return f, string(f.Raw)
		}
	}
}

// The mux path answers schedule_save and schedule_list with the schedules
// array on the wire: the response frame carries resp.schedules[] with the
// saved row, field for field. The test reads the frame over a real mux
// connection (hello, then request/response), so the assembly
// (serveMuxRequest -> wire.Response.Resp -> Encode) is covered and not only
// the Go value muxDispatch returned. A probe that re-marshals a stale
// proto.Response would hide the field; the daemon must send it (W8 follow-up).
func TestMuxPathCarriesSchedules(t *testing.T) {
	s, _, _ := scheduleTestServer(t)
	client, server := net.Pipe()
	go s.serveConn(server, "unix") // a local socket: every capability
	defer client.Close()
	rd := wire.NewReader(client)
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))

	if _, err := client.Write([]byte(`{"op":"hello","proto":2,"proto_caps":["mux","stream","subscribe"]}` + "\n")); err != nil {
		t.Fatal(err)
	}
	f, err := rd.Next()
	if err != nil || f.Kind != wire.KindHelloAck || f.HelloAck == nil || !f.HelloAck.OK {
		t.Fatalf("hello ack: %v %+v", err, f)
	}

	// schedule_save over the mux path.
	if _, err := client.Write([]byte(`{"id":"s1","op":"schedule_save","args":{"target":"health","host":"h1","every":"5m"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	saveFrame, saveLine := readMuxResponse(t, rd, "s1")
	saved := saveFrame.Response.Resp
	if !saved.OK || saved.Action != proto.OpScheduleSave || len(saved.Schedules) != 1 {
		t.Fatalf("schedule_save over mux = %s", saveLine)
	}
	if !strings.Contains(saveLine, `"schedules":[`) {
		t.Fatalf("schedule_save line on the wire lacks the schedules array: %s", saveLine)
	}
	sc := saved.Schedules[0]
	if sc.ID == "" || sc.Target != proto.ScheduleTargetHealth || sc.Host != "h1" ||
		sc.Every != "5m0s" || sc.State != proto.SchedulePending || sc.NextAt == "" {
		t.Fatalf("schedule_save row over mux = %+v", sc)
	}

	// schedule_list over the mux path: the same row, deep-compared.
	if _, err := client.Write([]byte(`{"id":"s2","op":"schedule_list"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	listFrame, listLine := readMuxResponse(t, rd, "s2")
	listed := listFrame.Response.Resp
	if !listed.OK || listed.Action != proto.OpScheduleList || len(listed.Schedules) != 1 {
		t.Fatalf("schedule_list over mux = %s", listLine)
	}
	if !strings.Contains(listLine, `"schedules":[`) {
		t.Fatalf("schedule_list line on the wire lacks the schedules array: %s", listLine)
	}
	if got := listed.Schedules[0]; got != sc {
		t.Fatalf("schedule_list row over mux = %+v, want the saved row %+v", got, sc)
	}

	// An empty list keeps the response's convention (every list field is
	// omitempty): delete the schedule and the key goes away, in both paths.
	if _, err := client.Write([]byte(`{"id":"s3","op":"schedule_delete","args":{"id":"` + sc.ID + `"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	_, delLine := readMuxResponse(t, rd, "s3")
	if strings.Contains(delLine, `"schedules":[`) {
		t.Fatalf("schedule_delete line carries a schedules array: %s", delLine)
	}
	if _, err := client.Write([]byte(`{"id":"s4","op":"schedule_list"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	_, emptyLine := readMuxResponse(t, rd, "s4")
	if !strings.Contains(emptyLine, `"ok":true`) {
		t.Fatalf("empty schedule_list over mux = %s", emptyLine)
	}
}
