package daemon

// Tests for the job registry and the per-host change lock. The per-host work
// is a fake transport (Server.jobDispatch), so nothing here needs an SSH host.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// jobFake is the transport a job uses in these tests: it records every request
// and can hold the requests of a host (optionally only those of one tool) until
// the test lets them go.
type jobFake struct {
	mu       sync.Mutex
	calls    []proto.Request
	holds    map[string]chan struct{}
	holdTool string
}

func newJobFake() *jobFake { return &jobFake{holds: map[string]chan struct{}{}} }

// hold makes every request to host wait until the returned function is called.
// When tool is not empty only requests carrying that tool are held.
func (f *jobFake) hold(host, tool string) (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.holds[host] = ch
	if tool != "" {
		f.holdTool = tool
	}
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

func (f *jobFake) dispatch(ctx context.Context, req proto.Request, src string) proto.Response {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	ch := f.holds[req.Host]
	tool := f.holdTool
	f.mu.Unlock()
	if ch != nil && (tool == "" || req.Tool == tool) {
		select {
		case <-ch:
		case <-ctx.Done():
			return proto.Response{OK: false, Host: req.Host,
				Error: &proto.Error{Code: proto.ErrTimeout, Message: "cancelled"}}
		}
	}
	code := 0
	return proto.Response{OK: true, Host: req.Host, Stdout: "ok\n", ExitCode: &code}
}

func (f *jobFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *jobFake) countFor(host string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Host == host {
			n++
		}
	}
	return n
}

// jobTestServer is a daemon whose job requests go to the fake transport and
// whose jobs topic is collected by the returned sink.
func jobTestServer(t *testing.T) (*Server, *jobFake, *frameSink) {
	t.Helper()
	s := newTestServer(t, nil, "")
	fake := newJobFake()
	s.jobDispatch = fake.dispatch
	sink := &frameSink{}
	s.bus.subscribe("sub-jobs", "conn-9", []string{wire.TopicJobs}, nil, sink.sink())
	// Wait for the jobs' goroutines before the test's temp dir goes away: they
	// write the job metadata on every state change.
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

// jobRaw is a request line carrying the arguments the way a client sends them:
// inside Request.Args.
func jobRaw(t *testing.T, args map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func jobInfoOf(t *testing.T, s *Server, id string) proto.JobInfo {
	t.Helper()
	resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_get", Job: id}, nil)
	if !resp.OK || len(resp.Jobs) != 1 {
		t.Fatalf("job_get %s = %+v", id, resp)
	}
	return resp.Jobs[0]
}

func waitJobState(t *testing.T, s *Server, id, state string) proto.JobInfo {
	t.Helper()
	var info proto.JobInfo
	waitFor(t, fmt.Sprintf("job %s to reach %s", id, state), func() bool {
		info = jobInfoOf(t, s, id)
		return info.State == state
	})
	return info
}

func startJobOp(t *testing.T, s *Server, op string, args map[string]any) string {
	t.Helper()
	resp := s.handleJobOp(context.Background(), proto.Request{Op: op, Host: "web"}, jobRaw(t, args))
	if !resp.OK || resp.Job == "" {
		t.Fatalf("%s = %+v, want a job id", op, resp)
	}
	return resp.Job
}

// rowsByHost maps the rows a job has reported so far by host name.
func rowsByHost(info proto.JobInfo) map[string]proto.JobRow {
	out := map[string]proto.JobRow{}
	for _, r := range info.Rows {
		out[r.Host] = r
	}
	return out
}

func TestClusterRunJobAnswersWithIDAndReportsRows(t *testing.T) {
	s, fake, sink := jobTestServer(t)

	id := startJobOp(t, s, "cluster_run", map[string]any{
		"hosts": []string{"h1", "h2"}, "cmd": "uptime", "task_id": "t-1",
	})
	info := waitJobState(t, s, id, jobDone)
	if len(info.Rows) != 2 {
		t.Fatalf("rows = %d, want one per host: %+v", len(info.Rows), info.Rows)
	}
	for _, row := range info.Rows {
		if row.Status != cluster.BatchOK || row.Host == "" {
			t.Fatalf("row = %+v", row)
		}
	}
	var rep cluster.BatchReport
	if err := json.Unmarshal(info.Result, &rep); err != nil {
		t.Fatalf("result is not a cluster report: %v", err)
	}
	if len(rep.Results) != 2 || !rep.OK {
		t.Fatalf("report = %+v", rep)
	}
	if got := fake.count(); got != 2 {
		t.Fatalf("exec requests = %d, want one per host", got)
	}

	// The jobs topic carried the steps, the rows and the end, each with the
	// seq and epoch the bus adds.
	waitFor(t, "the job.done event", func() bool {
		for _, ev := range sink.events(wire.TopicJobs) {
			if ev["type"] == "job.done" {
				return true
			}
		}
		return false
	})
	var steps, rows, dones int
	for _, ev := range sink.events(wire.TopicJobs) {
		if ev["seq"] == nil || ev["epoch"] == nil {
			t.Fatalf("event without seq/epoch: %v", ev)
		}
		if ev["job"] != id {
			t.Fatalf("event for another job: %v", ev)
		}
		switch ev["type"] {
		case "job.step":
			steps++
		case "job.row":
			rows++
		case "job.done":
			dones++
			if ev["state"] != jobDone {
				t.Fatalf("job.done state = %v", ev["state"])
			}
		}
	}
	if steps == 0 || rows != 2 || dones != 1 {
		t.Fatalf("events: steps=%d rows=%d done=%d", steps, rows, dones)
	}
}

// The change lock is taken per host: a host that is busy makes only its own
// row wait, the other hosts of the job run and release as usual (design #225
// K4, acceptance 1).
func TestChangeLockIsPerHost(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	releaseA := fake.hold("A", cluster.ToolCommand)

	holder := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"A"}, "cmd": "sleep 1"})
	waitFor(t, "the holding job to run on A", func() bool { return fake.countFor("A") == 1 })

	both := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"A", "B"}, "cmd": "uptime"})

	// B is free: its row runs and its lock is released while A still waits.
	waitFor(t, "the job to finish its row on B", func() bool { return fake.countFor("B") == 1 })
	info := jobInfoOf(t, s, both)
	if info.State != jobRunning {
		t.Fatalf("state = %q, want running while B is done and A still queues", info.State)
	}
	rows := rowsByHost(info)
	if r, ok := rows["B"]; !ok || r.Status != cluster.BatchOK {
		t.Fatalf("row for the free host B = %+v (present=%v)", r, ok)
	}
	if _, ok := rows["A"]; ok {
		t.Fatalf("the row for the held host A appeared before its lock was granted: %+v", rows["A"])
	}
	if fake.countFor("A") != 1 {
		t.Fatalf("requests to A = %d, want only the holding job's one", fake.countFor("A"))
	}

	releaseA()
	waitJobState(t, s, holder, jobDone)
	info = waitJobState(t, s, both, jobDone)
	if len(info.Rows) != 2 {
		t.Fatalf("rows after the release = %d, want 2", len(info.Rows))
	}
}

// A job never holds a host it is not working on right now: after a host's row
// is done, another job can take that host at once (acceptance 2).
func TestChangeLockDoesNotKeepAnIdleHost(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	releaseB := fake.hold("B", cluster.ToolCommand)

	holder := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"B"}, "cmd": "sleep 1"})
	waitFor(t, "the holding job to run on B", func() bool { return fake.countFor("B") == 1 })

	both := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"A", "B"}, "cmd": "uptime"})
	waitFor(t, "the job to finish its row on the free host A", func() bool { return fake.countFor("A") == 1 })

	// A is free again: a third job that wants only A runs to completion while
	// the second job is still waiting for B.
	other := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"A"}, "cmd": "true"})
	waitJobState(t, s, other, jobDone)
	if info := jobInfoOf(t, s, both); proto.JobTerminal(info.State) {
		t.Fatalf("the second job finished although B is still held: %+v", info)
	}
	if fake.countFor("A") != 2 {
		t.Fatalf("requests to A = %d, want 2 (the second job's row, then the third job's)", fake.countFor("A"))
	}

	releaseB()
	waitJobState(t, s, holder, jobDone)
	waitJobState(t, s, both, jobDone)
}

// With --batch-size and --pause, the hosts of a later wave are not locked
// while the pause runs: another job may take them (acceptance 3).
func TestBatchSizeAndPauseDoNotLockLaterWaves(t *testing.T) {
	s, fake, _ := jobTestServer(t)

	waved := startJobOp(t, s, "cluster_run", map[string]any{
		"hosts": []string{"A", "B"}, "cmd": "uptime",
		"batch_size": 1, "pause_ms": 600,
	})
	// Wave one (A) has run; the pause between the waves is running now.
	waitFor(t, "the first wave to reach host A", func() bool { return fake.countFor("A") == 1 })
	waitFor(t, "the first wave's row to settle", func() bool {
		return fake.countFor("A") == 1 && fake.countFor("B") == 0
	})
	time.Sleep(100 * time.Millisecond)

	// B belongs to the second wave and must not be locked yet.
	other := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"B"}, "cmd": "true"})
	waitJobState(t, s, other, jobDone)
	if info := jobInfoOf(t, s, waved); proto.JobTerminal(info.State) {
		t.Fatalf("the waving job already finished: %+v", info)
	}

	info := waitJobState(t, s, waved, jobDone)
	if len(info.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(info.Rows))
	}
	if got := fake.countFor("B"); got != 2 {
		t.Fatalf("requests to B = %d, want 2 (the other job's, then the second wave's)", got)
	}
}

// A job whose hosts are all held queues, reports where it is, and its timeout
// does not run while it waits (design #225: the timeout counts from the moment
// the lock is held).
func TestChangeLockQueuesAndTheTimeoutStartsWhenHeld(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	release := fake.hold("h1", cluster.ToolCommand)

	first := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "sleep 1"})
	waitFor(t, "the first job to hold the host", func() bool { return fake.countFor("h1") == 1 })
	if info := jobInfoOf(t, s, first); info.State != jobRunning {
		t.Fatalf("first job state = %q, want running", info.State)
	}

	// A second changing job on the same host queues instead of being refused.
	second := startJobOp(t, s, "cluster_run", map[string]any{
		"hosts": []string{"h1"}, "cmd": "uptime", "timeout_s": 1,
	})
	var info proto.JobInfo
	waitFor(t, "the second job to queue at position 1", func() bool {
		info = jobInfoOf(t, s, second)
		return info.State == jobQueued && info.QueuePos == 1
	})
	// The timeout must not run out while the job is only queued: it waits
	// longer than timeout_s and is still queued, not failed.
	time.Sleep(1200 * time.Millisecond)
	info = jobInfoOf(t, s, second)
	if info.State != jobQueued {
		t.Fatalf("queued job state = %q, want still queued (the timeout must not start while queued)", info.State)
	}
	if info.QueuedMs < 1000 {
		t.Fatalf("queued_ms = %d, want at least the wait so far", info.QueuedMs)
	}
	if fake.countFor("h1") != 1 {
		t.Fatalf("the queued job ran while the host was held (%d requests)", fake.countFor("h1"))
	}

	// Let the first job go: the second one gets the lock and finishes in time.
	release()
	waitJobState(t, s, first, jobDone)
	info = waitJobState(t, s, second, jobDone)
	if info.QueuePos != 0 {
		t.Fatalf("queue_pos after running = %d, want 0", info.QueuePos)
	}
	if info.QueuedMs < 1000 {
		t.Fatalf("queued_ms = %d, want the time it queued", info.QueuedMs)
	}
	if fake.countFor("h1") != 2 {
		t.Fatalf("requests to the host = %d, want 2", fake.countFor("h1"))
	}
}

// Cancelling a queued job takes it out of the queue; it never touches the host
// (acceptance 4).
func TestCancelQueuedJob(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	release := fake.hold("h1", cluster.ToolCommand)

	first := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "sleep 1"})
	waitFor(t, "the first job to hold the host", func() bool { return fake.countFor("h1") == 1 })
	second := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "uptime"})
	waitJobState(t, s, second, jobQueued)

	cancel := s.handleJobOp(context.Background(), proto.Request{Op: "job_cancel", Job: second}, nil)
	if !cancel.OK || len(cancel.Jobs) != 1 || cancel.Jobs[0].State != jobCancelled {
		t.Fatalf("job_cancel of a queued job = %+v", cancel)
	}
	// Cancelling again is not an error: the job is simply already finished.
	again := s.handleJobOp(context.Background(), proto.Request{Op: "job_cancel", Job: second}, nil)
	if !again.OK || again.Jobs[0].State != jobCancelled {
		t.Fatalf("second job_cancel = %+v", again)
	}

	// The host is released and the cancelled job never touches it.
	release()
	waitJobState(t, s, first, jobDone)
	time.Sleep(100 * time.Millisecond)
	if got := fake.countFor("h1"); got != 1 {
		t.Fatalf("requests to the host = %d, want 1: the cancelled job must not run", got)
	}
	if info := jobInfoOf(t, s, second); info.State != jobCancelled {
		t.Fatalf("cancelled job state = %q", info.State)
	}
}

// A read-only job (a dry-run runbook) takes no change lock: it runs while a
// changing job holds the host.
func TestReadOnlyRunbookJobTakesNoChangeLock(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	release := fake.hold("h1", cluster.ToolCommand)

	changing := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "systemctl restart x"})
	waitFor(t, "the changing job to hold the host", func() bool { return fake.countFor("h1") >= 1 })

	readOnly := startJobOp(t, s, "runbook_run", map[string]any{
		"host": "h1", "runbook": "ssh-hardening", "dry_run": true, "run_id": "run-dry-1",
	})
	var info proto.JobInfo
	waitFor(t, "the dry-run job to finish while the host is held", func() bool {
		info = jobInfoOf(t, s, readOnly)
		return proto.JobTerminal(info.State)
	})
	if info.QueuedMs != 0 || info.QueuePos != 0 {
		t.Fatalf("a read-only job reported queueing: queued_ms=%d queue_pos=%d", info.QueuedMs, info.QueuePos)
	}
	if st := jobInfoOf(t, s, changing).State; st != jobRunning {
		t.Fatalf("the changing job state = %q, want it still running", st)
	}
	release()
	waitJobState(t, s, changing, jobDone)
}

func TestJobGoneAndJobList(t *testing.T) {
	s, _, _ := jobTestServer(t)
	if resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_get", Job: "j-nope"}, nil); resp.Error == nil || resp.Error.Code != codeJobGone {
		t.Fatalf("job_get of an unknown job = %+v, want code %s", resp, codeJobGone)
	}
	if resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_cancel", Job: "j-nope"}, nil); resp.Error == nil || resp.Error.Code != codeJobGone {
		t.Fatalf("job_cancel of an unknown job = %+v, want code %s", resp, codeJobGone)
	}
	id := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "true"})
	waitJobState(t, s, id, jobDone)
	list := s.handleJobOp(context.Background(), proto.Request{Op: "job_list"}, nil)
	if !list.OK || len(list.Jobs) != 1 || list.Jobs[0].Job != id {
		t.Fatalf("job_list = %+v", list)
	}
}

// Job metadata survives a restart, and a job that was still running is
// reported as interrupted instead of pretending to be alive.
func TestJobStoreReloadMarksRunningJobsInterrupted(t *testing.T) {
	path := t.TempDir() + "/jobs.json"
	st := newJobStore(path)
	running := st.create("cluster_run", "web", proto.SourceCLI, "t-1", jobRunning, nil)
	running.addRow(proto.JobRow{Host: "h1", Status: cluster.BatchOK})
	done := st.create("cluster_run", "web", proto.SourceCLI, "t-2", jobQueued, nil)
	done.finish(jobDone, "2 host(s), 0 failed", json.RawMessage(`{"ok":true}`), "", "")
	st.save()

	reloaded := newJobStore(path)
	info := reloaded.get(running.id).info()
	if info.State != jobInterrupted {
		t.Fatalf("state after reload = %q, want interrupted", info.State)
	}
	if len(info.Rows) != 1 || info.Rows[0].Host != "h1" {
		t.Fatalf("the row did not survive the restart: %+v", info.Rows)
	}
	if info.Error == nil || info.Error.Code != jobInterrupted {
		t.Fatalf("interrupted job error = %+v", info.Error)
	}
	finished := reloaded.get(done.id).info()
	if finished.State != jobDone || string(finished.Result) != `{"ok":true}` {
		t.Fatalf("finished job after reload = %+v", finished)
	}
	if len(reloaded.list()) != 2 {
		t.Fatalf("list = %d jobs, want 2", len(reloaded.list()))
	}
}

// The change lock hands a host to its waiters in arrival order.
func TestHostLocksAreFIFO(t *testing.T) {
	l := newHostLocks()
	ctx := context.Background()
	releaseA, err := l.acquire(ctx, "job-a", []string{"h1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	order := make(chan string, 2)
	got := make(chan int, 4)
	go func() {
		rel, err := l.acquire(ctx, "job-b", []string{"h1"}, func(pos int) { got <- pos })
		if err == nil {
			order <- "b"
			rel()
		}
	}()
	if pos := <-got; pos != 1 {
		t.Fatalf("first waiter position = %d, want 1", pos)
	}
	go func() {
		rel, err := l.acquire(ctx, "job-c", []string{"h1"}, nil)
		if err == nil {
			order <- "c"
			rel()
		}
	}()
	waitFor(t, "the third job to queue", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		q := l.hosts["h1"]
		return q != nil && len(q.waiters) == 2
	})
	releaseA()
	if first := <-order; first != "b" {
		t.Fatalf("first granted = %q, want b (FIFO)", first)
	}
	if second := <-order; second != "c" {
		t.Fatalf("second granted = %q, want c", second)
	}
}

// Cancelling a running job publishes exactly one job.done: job_cancel records
// the terminal state and tells the topic once, and the runner's own finishJob
// then finds the job already terminal and says nothing (W8-E1).
func TestCancelRunningJobPublishesOneDone(t *testing.T) {
	s, fake, sink := jobTestServer(t)
	release := fake.hold("h1", cluster.ToolCommand)
	id := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "sleep 99"})
	waitFor(t, "the job to reach the fake host", func() bool { return fake.countFor("h1") == 1 })

	resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_cancel", Job: id}, nil)
	if !resp.OK || len(resp.Jobs) != 1 || resp.Jobs[0].State != jobCancelled {
		t.Fatalf("job_cancel = %+v", resp)
	}
	release()
	j := s.jobs.get(id)
	select {
	case <-j.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled job's goroutine never returned")
	}
	waitFor(t, "the job.done event", func() bool {
		for _, ev := range sink.events(wire.TopicJobs) {
			if ev["type"] == "job.done" && ev["job"] == id {
				return true
			}
		}
		return false
	})
	// Give a second, stale publish every chance to show up.
	time.Sleep(50 * time.Millisecond)
	dones := 0
	for _, ev := range sink.events(wire.TopicJobs) {
		if ev["type"] == "job.done" && ev["job"] == id {
			dones++
		}
	}
	if dones != 1 {
		t.Fatalf("job.done events for a cancelled job = %d, want 1", dones)
	}
}
