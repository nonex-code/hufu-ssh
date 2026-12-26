package gui

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// transferJob is one queued upload or download.
type transferJob struct {
	id     int
	up     bool // local -> remote when true
	local  string
	remote string

	resume bool
	dir    bool   // the job moves a whole directory
	count  int64  // files moved, for a directory
	state  string // queued | running | done | failed | canceled
	done   int64
	total  int64
	err    string

	// cancel stops a running job (issue #35). It is set and cleared under
	// the queue's mutex, and started is set on the main thread when the job
	// begins, so the panel can show a speed.
	cancel  context.CancelFunc
	started time.Time

	files *agent.Files
}

// transferQueue moves files one at a time, so a batch of uploads does not open
// a dozen concurrent channels on the same session.
type transferQueue struct {
	mu   sync.Mutex
	jobs []*transferJob
	ch   chan *transferJob
	next int
}

func newTransferQueue() *transferQueue {
	return &transferQueue{ch: make(chan *transferJob, 64)}
}

// add queues a job and returns its id.
func (q *transferQueue) add(j *transferJob) int {
	q.mu.Lock()
	q.next++
	j.id = q.next
	j.state = "queued"
	q.jobs = append(q.jobs, j)
	if len(q.jobs) > 40 {
		q.jobs = q.jobs[len(q.jobs)-40:]
	}
	q.mu.Unlock()
	q.ch <- j
	return j.id
}

func (q *transferQueue) snapshot(n int) []*transferJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.jobs) <= n {
		out := make([]*transferJob, len(q.jobs))
		copy(out, q.jobs)
		return out
	}
	out := make([]*transferJob, n)
	copy(out, q.jobs[len(q.jobs)-n:])
	return out
}

// cancelJob stops a job: a queued one never starts, a running one has its
// context cancelled so the transfer gives up. A job already finished is left
// as it is.
func (q *transferQueue) cancelJob(id int) {
	q.mu.Lock()
	var stop context.CancelFunc
	for _, j := range q.jobs {
		if j.id != id {
			continue
		}
		switch j.state {
		case "queued":
			j.state = "canceled"
			stop = j.cancel // the worker may already have taken it
		case "running":
			j.state = "canceled"
			stop = j.cancel
		}
		break
	}
	q.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// clearFinished drops every job that has ended (done, failed or canceled) and
// keeps the ones still queued or running.
func (q *transferQueue) clearFinished() {
	q.mu.Lock()
	defer q.mu.Unlock()
	keep := q.jobs[:0]
	for _, j := range q.jobs {
		if j.state == "queued" || j.state == "running" {
			keep = append(keep, j)
		}
	}
	q.jobs = keep
}

func (q *transferQueue) active() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, j := range q.jobs {
		if j.state == "queued" || j.state == "running" {
			n++
		}
	}
	return n
}

// run is the worker. It stops when ctx is cancelled.
func (a *App) runQueue(ctx context.Context) {
	q := a.q
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-q.ch:
			a.runJob(ctx, job)
		}
	}
}

func (a *App) runJob(ctx context.Context, job *transferJob) {
	q := a.q
	q.mu.Lock()
	if job.state == "canceled" {
		q.mu.Unlock()
		return
	}
	jctx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	q.mu.Unlock()
	defer cancel()

	a.onMain(func() {
		job.started = time.Now()
		job.state = "running"
		a.invalidate()
	})

	progress := func(done, total int64) {
		last := -1
		if job.total > 0 {
			last = int(job.done * 100 / job.total)
		}
		now := 0
		if total > 0 {
			now = int(done * 100 / total)
		}
		if now == last && done != total {
			return
		}
		a.onMain(func() {
			job.done, job.total = done, total
			a.invalidate()
		})
	}

	var err error
	var files int64
	opts := agent.Transfer{Progress: progress, Resume: job.resume, Retries: 2}
	switch {
	case job.dir && job.up:
		files, _, err = job.files.UploadDir(jctx, job.local, job.remote, opts)
	case job.dir:
		files, _, err = job.files.DownloadDir(jctx, job.remote, job.local, opts)
	case job.up:
		_, err = job.files.Upload(jctx, job.local, job.remote, opts)
		files = 1
	default:
		_, err = job.files.Download(jctx, job.remote, job.local, opts)
		files = 1
	}

	a.onMain(func() {
		q.mu.Lock()
		job.cancel = nil
		q.mu.Unlock()
		job.count = files
		switch {
		case job.state == "canceled" || errors.Is(err, context.Canceled):
			job.state = "canceled"
		case err != nil:
			job.state = "failed"
			job.err = err.Error()
		default:
			job.state = "done"
			job.done = job.total
		}
		a.invalidate()
	})
}
