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
// and can hold the requests of one tool until the test lets them go.
type jobFake struct {
	mu       sync.Mutex
	calls    []proto.Request
	holdTool string
	holdCh   chan struct{}
}

func (f *jobFake) dispatch(ctx context.Context, req proto.Request, src string) proto.Response {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	ch, tool := f.holdCh, f.holdTool
	f.mu.Unlock()
	if ch != nil && req.Tool == tool {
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

// jobTestServer is a daemon whose job requests go to the fake transport and
// whose jobs topic is collected by the returned sink.
func jobTestServer(t *testing.T) (*Server, *jobFake, *frameSink) {
	t.Helper()
	s := newTestServer(t, nil, "")
	fake := &jobFake{}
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

func TestChangeLockQueuesFIFOAndTheTimeoutStartsWhenHeld(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	hold := make(chan struct{})
	fake.mu.Lock()
	fake.holdTool = cluster.ToolCommand
	fake.holdCh = hold
	fake.mu.Unlock()

	first := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "sleep 1"})
	waitFor(t, "the first job to hold the host", func() bool { return fake.count() == 1 })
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
	if fake.count() != 1 {
		t.Fatalf("the queued job ran while the host was held (%d requests)", fake.count())
	}

	// Let the first job go: the second one gets the lock and finishes in time.
	close(hold)
	waitJobState(t, s, first, jobDone)
	info = waitJobState(t, s, second, jobDone)
	if info.QueuePos != 0 {
		t.Fatalf("queue_pos after running = %d, want 0", info.QueuePos)
	}
	if info.QueuedMs < 1000 {
		t.Fatalf("queued_ms = %d, want the time it queued", info.QueuedMs)
	}
	if fake.count() != 2 {
		t.Fatalf("exec requests = %d, want 2", fake.count())
	}
}

func TestCancelQueuedJob(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	hold := make(chan struct{})
	fake.mu.Lock()
	fake.holdTool = cluster.ToolCommand
	fake.holdCh = hold
	fake.mu.Unlock()

	first := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "sleep 1"})
	waitFor(t, "the first job to hold the host", func() bool { return fake.count() == 1 })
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
	close(hold)
	waitJobState(t, s, first, jobDone)
	time.Sleep(100 * time.Millisecond)
	if got := fake.count(); got != 1 {
		t.Fatalf("exec requests = %d, want 1: the cancelled job must not run", got)
	}
	if info := jobInfoOf(t, s, second); info.State != jobCancelled {
		t.Fatalf("cancelled job state = %q", info.State)
	}
}

// A read-only job (a dry-run runbook) takes no change lock: it runs while a
// changing job holds the host.
func TestReadOnlyRunbookJobTakesNoChangeLock(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	hold := make(chan struct{})
	fake.mu.Lock()
	fake.holdTool = cluster.ToolCommand
	fake.holdCh = hold
	fake.mu.Unlock()

	changing := startJobOp(t, s, "cluster_run", map[string]any{"hosts": []string{"h1"}, "cmd": "systemctl restart x"})
	waitFor(t, "the changing job to hold the host", func() bool { return fake.count() >= 1 })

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
	close(hold)
	waitJobState(t, s, changing, jobDone)
}

func TestJobGoneAndJobList(t *testing.T) {
	s, fake, _ := jobTestServer(t)
	if resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_get", Job: "j-nope"}, nil); resp.Error == nil || resp.Error.Code != codeJobGone {
		t.Fatalf("job_get of an unknown job = %+v, want code %s", resp, codeJobGone)
	}
	if resp := s.handleJobOp(context.Background(), proto.Request{Op: "job_cancel", Job: "j-nope"}, nil); resp.Error == nil || resp.Error.Code != codeJobGone {
		t.Fatalf("job_cancel of an unknown job = %+v, want code %s", resp, codeJobGone)
	}
	fake.mu.Lock()
	fake.holdTool = ""
	fake.mu.Unlock()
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
