package daemon

// Batch execution: one command on many hosts, with a bounded number of
// concurrent connections and a per-host result matrix. The runner is pure
// orchestration — it takes a caller function — so the CLI, the window and the
// tests all share exactly the same scheduling, fail-fast and cancellation
// behaviour without needing a live agent.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// DefaultBatchConcurrency is the number of hosts a batch touches at once. It is
// deliberately small: each exec opens its own SSH connection and the remote
// side is often a shared jump host.
const DefaultBatchConcurrency = 5

// ErrNoTargets means the selection resolved to nothing (an empty --hosts list,
// a tag nobody carries, or a group with no hosts).
var ErrNoTargets = errors.New("no target hosts")

// Batch target statuses, also printed in the result matrix.
const (
	BatchOK        = "ok"
	BatchFailed    = "failed"
	BatchSkipped   = "skipped"
	BatchCancelled = "cancelled"
)

// BatchTargetSpec is how the caller names the target set. Hosts are explicit
// aliases (they win even when the catalogue does not know them, so a typo
// produces a per-host error instead of silently running somewhere else); Tags
// and Group filter the catalogue. When both are given the result is their
// union, de-duplicated, with explicit aliases first.
type BatchTargetSpec struct {
	Hosts   []string
	Tags    []string
	Group   string
	Keyword string
}

// Empty reports whether the spec names nothing at all.
func (s BatchTargetSpec) Empty() bool {
	return len(s.Hosts) == 0 && len(s.Tags) == 0 &&
		strings.TrimSpace(s.Group) == "" && strings.TrimSpace(s.Keyword) == ""
}

// SelectTargets resolves a spec against the catalogue. Unknown explicit aliases
// are kept, so the matrix shows them as failures rather than dropping them.
func SelectTargets(hosts []proto.HostInfo, spec BatchTargetSpec) []string {
	out := make([]string, 0, len(spec.Hosts))
	seen := make(map[string]bool, len(spec.Hosts))
	add := func(alias string) {
		alias = strings.TrimSpace(alias)
		if alias == "" || seen[alias] {
			return
		}
		seen[alias] = true
		out = append(out, alias)
	}
	for _, h := range spec.Hosts {
		add(h)
	}
	filter := config.HostFilter{
		Keyword: spec.Keyword,
		Tags:    spec.Tags,
		Group:   spec.Group,
	}
	if filter.Active() {
		for _, h := range hosts {
			if filter.Match(hostMeta(h)) {
				add(h.Alias)
			}
		}
	}
	return out
}

func hostMeta(h proto.HostInfo) config.HostMeta {
	return config.HostMeta{
		Alias: h.Alias,
		Addr:  h.Addr,
		User:  h.User,
		Group: h.Group,
		Notes: h.Notes,
		Tags:  h.Tags,
	}
}

// BatchOptions tunes one run.
type BatchOptions struct {
	Concurrency int  // 0 or negative = DefaultBatchConcurrency
	FailFast    bool // stop scheduling new hosts after the first failure
	// BatchSize > 0 runs the targets in waves of this many hosts: a wave uses
	// the same worker pool as the single-wave case, and PauseBetween is waited
	// out between two waves (a pause the context cancels). 0 or negative is
	// the old behaviour: one wave over every target.
	BatchSize    int
	PauseBetween time.Duration
}

func (o BatchOptions) workers(n int) int {
	w := o.Concurrency
	if w <= 0 {
		w = DefaultBatchConcurrency
	}
	if w > n {
		w = n
	}
	if w < 1 {
		w = 1
	}
	return w
}

// BatchResult is one row of the matrix.
type BatchResult struct {
	Host       string `json:"host"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes,omitempty"`
}

// OK reports whether this row succeeded.
func (r BatchResult) OK() bool { return r.Status == BatchOK }

// Summary is the one-line output digest the matrix shows: the first non-empty
// output line, capped so a huge remote dump cannot break the table.
func (r BatchResult) Summary() string {
	text := strings.TrimSpace(r.Stdout)
	if text == "" {
		text = strings.TrimSpace(r.Stderr)
	}
	if text == "" {
		if r.Error != "" {
			return r.Error
		}
		return ""
	}
	line := strings.SplitN(text, "\n", 2)[0]
	// Truncate by rune, not byte: remote output is often UTF-8 (Chinese logs,
	// box drawing), and cutting mid-rune would emit invalid text into the
	// matrix, the JSON export and anything downstream of it.
	if runes := []rune(line); len(runes) > 80 {
		line = string(runes[:79]) + "…"
	}
	return line
}

// BatchReport is the machine-readable batch result. Targets keeps the selection
// order even when fail-fast stops before every host ran.
type BatchReport struct {
	Op          string `json:"op,omitempty"`
	Command     string `json:"command,omitempty"`
	OK          bool   `json:"ok"`
	FailFast    bool   `json:"fail_fast,omitempty"`
	Concurrency int    `json:"concurrency"`
	// BatchSize and PauseBetweenMs are the rolling-batch settings of the run,
	// left out of the JSON when the run was a single wave (BatchSize <= 0).
	BatchSize      int           `json:"batch_size,omitempty"`
	PauseBetweenMs int64         `json:"pause_between_ms,omitempty"`
	Targets        []string      `json:"targets"`
	Results        []BatchResult `json:"results"`
	StartedAt      string        `json:"started_at,omitempty"`
	FinishedAt     string        `json:"finished_at,omitempty"`
	DurationMs     int64         `json:"duration_ms"`
}

// Failed counts rows that did not succeed, including skipped ones.
func (r BatchReport) Failed() int {
	n := 0
	for _, row := range r.Results {
		if !row.OK() {
			n++
		}
	}
	return n
}

// FailedHosts lists the hosts whose row really failed — a non-zero exit code,
// a remote error or an infrastructure error — leaving out the rows fail-fast
// skipped and the ones the cancellation cut off: those did not fail, they
// never ran (or were stopped in flight), so a retry list built from this holds
// only hosts worth retrying.
func (r BatchReport) FailedHosts() []string {
	var out []string
	for _, row := range r.Results {
		switch row.Status {
		case BatchOK, BatchSkipped, BatchCancelled:
			continue
		}
		out = append(out, row.Host)
	}
	return out
}

// SummaryLine renders "12 台：9 成功，2 失败，1 跳过" for humans.
func (r BatchReport) SummaryLine() string {
	ok, failed, skipped := 0, 0, 0
	for _, row := range r.Results {
		switch row.Status {
		case BatchOK:
			ok++
		case BatchSkipped, BatchCancelled:
			skipped++
		default:
			failed++
		}
	}
	return fmt.Sprintf("%d 台：%d 成功，%d 失败，%d 跳过", len(r.Results), ok, failed, skipped)
}

// BatchTask runs one host and returns its row. DurationMs is filled by the
// runner, so a task only reports status and output.
type BatchTask func(ctx context.Context, host string) BatchResult

// RunTasks is the scheduler behind every batch. It is safe for concurrent use
// and always returns one row per target, in selection order.
//
// With BatchOptions.BatchSize > 0 the targets run in waves of that many hosts:
// each wave uses the same bounded worker pool as a single-wave run, the wave
// finishes before the pause, and BatchOptions.PauseBetween is waited out
// between two waves — a pause the context interrupts, so a cancelled run stops
// at once instead of sleeping. BatchSize <= 0 keeps the old behaviour: one
// wave over every target.
func RunTasks(ctx context.Context, targets []string, opts BatchOptions, task BatchTask) (BatchReport, error) {
	clean := make([]string, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	report := BatchReport{
		FailFast: opts.FailFast,
		Targets:  clean,
	}
	if len(clean) == 0 {
		report.OK = false
		return report, ErrNoTargets
	}
	// waveSize is the largest wave the run will see; the worker pool is sized
	// from it, so a wave smaller than Concurrency does not open idle workers.
	waveSize := len(clean)
	if opts.BatchSize > 0 {
		report.BatchSize = opts.BatchSize
		report.PauseBetweenMs = opts.PauseBetween.Milliseconds()
		if waveSize > opts.BatchSize {
			waveSize = opts.BatchSize
		}
	}
	workers := opts.workers(waveSize)
	report.Concurrency = workers

	started := time.Now()
	report.StartedAt = started.UTC().Format(time.RFC3339Nano)

	results := make([]BatchResult, len(clean))
	for i, host := range clean {
		results[i] = BatchResult{Host: host, Status: BatchSkipped}
	}

	var stop atomic.Bool
waves:
	for start := 0; start < len(clean); start += waveSize {
		end := start + waveSize
		if end > len(clean) {
			end = len(clean)
		}
		jobs := make(chan int)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					if stop.Load() || ctx.Err() != nil {
						continue // the prefilled skipped row stands
					}
					begin := time.Now()
					row := task(ctx, clean[i])
					row.Host = clean[i]
					if row.Status == "" {
						row.Status = BatchOK
					}
					if ctx.Err() != nil && row.Status != BatchOK {
						// The batch was cancelled while this host ran: the row is
						// cancelled, not failed, so a cancelled matrix never looks
						// like a real outage.
						row.Status = BatchCancelled
					}
					row.DurationMs = time.Since(begin).Milliseconds()
					results[i] = row
					if opts.FailFast && row.Status != BatchOK {
						stop.Store(true)
					}
				}
			}()
		}

	feed:
		for i := start; i < end; i++ {
			if stop.Load() || ctx.Err() != nil {
				break feed
			}
			select {
			case <-ctx.Done():
				break feed
			case jobs <- i:
			}
		}
		close(jobs)
		wg.Wait()

		if end >= len(clean) || stop.Load() || ctx.Err() != nil {
			break waves
		}
		if opts.PauseBetween > 0 {
			timer := time.NewTimer(opts.PauseBetween)
			select {
			case <-ctx.Done():
				timer.Stop()
				break waves
			case <-timer.C:
			}
		}
	}

	if ctx.Err() != nil {
		for i := range results {
			if results[i].Status == BatchSkipped {
				results[i].Status = BatchCancelled
			}
		}
	}

	report.Results = results
	report.OK = true
	for _, row := range results {
		if !row.OK() {
			report.OK = false
			break
		}
	}
	finished := time.Now()
	report.FinishedAt = finished.UTC().Format(time.RFC3339Nano)
	report.DurationMs = finished.Sub(started).Milliseconds()
	return report, nil
}

// ExecBatchCaller is the per-host exec the CLI and the window provide.
type ExecBatchCaller func(ctx context.Context, host string) proto.Response

// ExecTask turns an exec caller into a batch task, mapping the response onto a
// matrix row. A non-zero remote exit code is a failure row, not an
// infrastructure error.
func ExecTask(call ExecBatchCaller) BatchTask {
	return func(ctx context.Context, host string) BatchResult {
		resp := call(ctx, host)
		row := BatchResult{
			Host:     host,
			Status:   BatchOK,
			ExitCode: resp.ExitCode,
			Stdout:   resp.Stdout,
			Stderr:   resp.Stderr,
			Bytes:    resp.Bytes,
		}
		switch {
		case resp.Error != nil:
			row.Status = BatchFailed
			row.ErrorCode = resp.Error.Code
			row.Error = resp.Error.Message
		case resp.ExitCode != nil && *resp.ExitCode != 0:
			row.Status = BatchFailed
		case !resp.OK:
			row.Status = BatchFailed
			row.ErrorCode = proto.ErrRemote
			row.Error = "the remote command failed"
		}
		return row
	}
}

// RunExec is RunTasks with the exec mapping applied.
func RunExec(ctx context.Context, targets []string, opts BatchOptions, call ExecBatchCaller) (BatchReport, error) {
	report, err := RunTasks(ctx, targets, opts, ExecTask(call))
	report.Op = proto.OpExec
	return report, err
}

// MarshalBatchReport renders the export file.
func MarshalBatchReport(r BatchReport) ([]byte, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// WriteBatchReport saves the matrix where the operator asked for it. The file
// is created 0600: it can contain command output.
func WriteBatchReport(path string, r BatchReport) error {
	b, err := MarshalBatchReport(r)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write batch report: %w", err)
	}
	return nil
}
