package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func batchHosts() []proto.HostInfo {
	return []proto.HostInfo{
		{Alias: "web1", User: "u", Addr: "10.0.0.1:22", Group: "prod", Tags: []string{"env=prod", "role=web"}},
		{Alias: "web2", User: "u", Addr: "10.0.0.2:22", Group: "prod", Tags: []string{"env=prod", "role=web"}},
		{Alias: "db1", User: "u", Addr: "10.0.0.3:22", Group: "test", Tags: []string{"env=test", "role=db"}, Notes: "primary database"},
		{Alias: "box", User: "u", Addr: "10.0.0.4:22"},
	}
}

func TestSelectTargetsByTagGroupAndKeyword(t *testing.T) {
	hosts := batchHosts()
	cases := []struct {
		name string
		spec BatchTargetSpec
		want []string
	}{
		{"explicit keeps order and dedupes", BatchTargetSpec{Hosts: []string{"web2", " web1 ", "web2"}}, []string{"web2", "web1"}},
		{"tag", BatchTargetSpec{Tags: []string{"env=prod"}}, []string{"web1", "web2"}},
		{"bare tag value", BatchTargetSpec{Tags: []string{"web"}}, []string{"web1", "web2"}},
		{"group", BatchTargetSpec{Group: "test"}, []string{"db1"}},
		{"two tags are ANDed", BatchTargetSpec{Tags: []string{"env=prod", "role=db"}}, nil},
		{"keyword searches notes", BatchTargetSpec{Keyword: "primary"}, []string{"db1"}},
		{"union of explicit and tag", BatchTargetSpec{Hosts: []string{"box"}, Tags: []string{"role=db"}}, []string{"box", "db1"}},
		{"unknown alias is kept", BatchTargetSpec{Hosts: []string{"ghost"}}, []string{"ghost"}},
		{"empty spec", BatchTargetSpec{}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := SelectTargets(hosts, c.spec)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("targets = %v, want %v", got, c.want)
			}
		})
	}
}

func TestRunTasksEmptyTargets(t *testing.T) {
	report, err := RunTasks(context.Background(), []string{" ", ""}, BatchOptions{}, func(context.Context, string) BatchResult {
		t.Fatal("the task must not run without targets")
		return BatchResult{}
	})
	if !errors.Is(err, ErrNoTargets) {
		t.Fatalf("err = %v", err)
	}
	if len(report.Targets) != 0 || len(report.Results) != 0 {
		t.Fatalf("report = %+v", report)
	}
}

func TestRunTasksDedupesAndKeepsOrder(t *testing.T) {
	report, err := RunTasks(context.Background(), []string{"a", "b", "a"}, BatchOptions{Concurrency: 2},
		func(_ context.Context, host string) BatchResult {
			return BatchResult{Host: host, Status: BatchOK, Stdout: host + "\n"}
		})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(report.Targets, ",") != "a,b" {
		t.Fatalf("targets = %v", report.Targets)
	}
	if len(report.Results) != 2 || report.Results[0].Host != "a" || report.Results[1].Host != "b" {
		t.Fatalf("results = %+v", report.Results)
	}
	if !report.OK || report.Failed() != 0 {
		t.Fatalf("report = %+v", report)
	}
}

func TestRunTasksPartialFailure(t *testing.T) {
	report, err := RunExec(context.Background(), []string{"ok1", "bad", "ok2"}, BatchOptions{Concurrency: 2},
		func(_ context.Context, host string) proto.Response {
			if host == "bad" {
				code := 7
				return proto.Response{OK: false, Host: host, ExitCode: &code, Stderr: "nope\n"}
			}
			return proto.Response{OK: true, Host: host, Stdout: "fine\n"}
		})
	if err != nil {
		t.Fatal(err)
	}
	if report.Op != proto.OpExec {
		t.Fatalf("op = %q", report.Op)
	}
	if report.OK || report.Failed() != 1 {
		t.Fatalf("report = %+v", report)
	}
	rows := map[string]BatchResult{}
	for _, row := range report.Results {
		rows[row.Host] = row
	}
	if rows["bad"].Status != BatchFailed || rows["bad"].ExitCode == nil || *rows["bad"].ExitCode != 7 {
		t.Fatalf("bad row = %+v", rows["bad"])
	}
	if rows["bad"].Summary() != "nope" {
		t.Fatalf("summary = %q", rows["bad"].Summary())
	}
	if rows["ok1"].Status != BatchOK || rows["ok1"].Summary() != "fine" {
		t.Fatalf("ok row = %+v", rows["ok1"])
	}
	if !strings.Contains(report.SummaryLine(), "1 失败") {
		t.Fatalf("summary line = %q", report.SummaryLine())
	}
}

func TestRunExecMapsInfrastructureError(t *testing.T) {
	report, err := RunExec(context.Background(), []string{"h"}, BatchOptions{},
		func(_ context.Context, host string) proto.Response {
			return proto.Response{OK: false, Host: host,
				Error: &proto.Error{Code: proto.ErrConnect, Message: "dial failed"}}
		})
	if err != nil {
		t.Fatal(err)
	}
	row := report.Results[0]
	if row.Status != BatchFailed || row.ErrorCode != proto.ErrConnect || row.Error != "dial failed" {
		t.Fatalf("row = %+v", row)
	}
}

// concurrencyBarrier runs one task per worker and releases them only after the
// whole pool has arrived, so the measured maximum is a real value and not a
// coincidence of scheduling: a serial runner would deadlock waiting for the
// pool to fill, and the test would fail instead of passing with maxSeen = 1.
func concurrencyBarrier(t *testing.T, limit int) (maxSeen *int32, run func(context.Context, string) BatchResult, wait func()) {
	t.Helper()
	arrived := make(chan struct{}, limit)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		for i := 0; i < limit; i++ {
			select {
			case <-arrived:
			case <-done:
				return
			}
		}
		close(release)
	}()
	var peak, current, sent int32
	run = func(context.Context, string) BatchResult {
		n := atomic.AddInt32(&current, 1)
		for {
			old := atomic.LoadInt32(&peak)
			if n <= old || atomic.CompareAndSwapInt32(&peak, old, n) {
				break
			}
		}
		// Only the first pool-sized wave waits for the barrier; later tasks
		// find release already closed and simply run.
		if atomic.AddInt32(&sent, 1) <= int32(limit) {
			arrived <- struct{}{}
			<-release
		}
		atomic.AddInt32(&current, -1)
		return BatchResult{Status: BatchOK}
	}
	wait = func() { close(done) }
	return &peak, run, wait
}

func TestRunTasksHonoursConcurrencyLimit(t *testing.T) {
	const limit = 3
	maxSeen, task, stop := concurrencyBarrier(t, limit)
	defer stop()
	report, err := RunTasks(context.Background(), []string{"a", "b", "c", "d", "e", "f", "g", "h"},
		BatchOptions{Concurrency: limit}, task)
	if err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(maxSeen); got != limit {
		t.Fatalf("ran %d tasks at once, want exactly %d", got, limit)
	}
	if report.Concurrency != limit || len(report.Results) != 8 {
		t.Fatalf("report = %+v", report)
	}
}

func TestRunTasksDefaultConcurrencyIsFive(t *testing.T) {
	targets := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	maxSeen, task, stop := concurrencyBarrier(t, DefaultBatchConcurrency)
	defer stop()
	report, err := RunTasks(context.Background(), targets, BatchOptions{}, task)
	if err != nil {
		t.Fatal(err)
	}
	if report.Concurrency != DefaultBatchConcurrency {
		t.Fatalf("concurrency = %d", report.Concurrency)
	}
	if got := atomic.LoadInt32(maxSeen); got != DefaultBatchConcurrency {
		t.Fatalf("ran %d tasks at once, want exactly %d", got, DefaultBatchConcurrency)
	}
}

func TestRunTasksFailFastSkipsTheRest(t *testing.T) {
	var mu sync.Mutex
	ran := []string{}
	report, err := RunTasks(context.Background(), []string{"a", "b", "c", "d"},
		BatchOptions{Concurrency: 1, FailFast: true}, func(_ context.Context, host string) BatchResult {
			mu.Lock()
			ran = append(ran, host)
			mu.Unlock()
			if host == "a" {
				return BatchResult{Status: BatchFailed, Error: "boom"}
			}
			return BatchResult{Status: BatchOK}
		})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, ",") != "a" {
		t.Fatalf("ran = %v", ran)
	}
	for _, row := range report.Results[1:] {
		if row.Status != BatchSkipped {
			t.Fatalf("row %+v should be skipped", row)
		}
	}
	if report.OK || report.Failed() != 4 {
		t.Fatalf("report = %+v", report)
	}
}

func TestRunTasksCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	done := make(chan BatchReport, 1)
	go func() {
		report, _ := RunTasks(ctx, []string{"a", "b", "c"}, BatchOptions{Concurrency: 1},
			func(ctx context.Context, host string) BatchResult {
				if host == "a" {
					close(first)
				}
				<-ctx.Done()
				return BatchResult{Status: BatchFailed, Error: "cancelled"}
			})
		done <- report
	}()
	<-first
	cancel()
	report := <-done
	if len(report.Results) != 3 {
		t.Fatalf("results = %+v", report.Results)
	}
	// The host that was running when the batch was cancelled is cancelled, not
	// failed: a cancel must not look like an outage in the matrix.
	if report.Results[0].Status != BatchCancelled {
		t.Fatalf("first = %+v", report.Results[0])
	}
	if report.Results[1].Status != BatchCancelled || report.Results[2].Status != BatchCancelled {
		t.Fatalf("unscheduled rows = %+v", report.Results[1:])
	}
	if report.OK {
		t.Fatal("a cancelled batch is not OK")
	}
}

// A row that already failed before the cancel keeps its failure: only rows that
// observed the cancellation are marked cancelled.
func TestRunTasksKeepsFailuresFromBeforeTheCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan struct{})
	done := make(chan BatchReport, 1)
	go func() {
		report, _ := RunTasks(ctx, []string{"a", "b", "c"}, BatchOptions{Concurrency: 1},
			func(ctx context.Context, host string) BatchResult {
				if host == "a" {
					return BatchResult{Status: BatchFailed, Error: "boom"}
				}
				if host == "b" {
					close(second)
				}
				<-ctx.Done()
				return BatchResult{Status: BatchFailed, Error: "cancelled"}
			})
		done <- report
	}()
	<-second
	cancel()
	report := <-done
	if report.Results[0].Status != BatchFailed {
		t.Fatalf("a real failure was relabelled: %+v", report.Results[0])
	}
	if report.Results[1].Status != BatchCancelled {
		t.Fatalf("in-flight row = %+v", report.Results[1])
	}
}

func TestWriteBatchReport(t *testing.T) {
	report, err := RunExec(context.Background(), []string{"a"}, BatchOptions{},
		func(_ context.Context, host string) proto.Response {
			return proto.Response{OK: true, Host: host, Stdout: "hi\n"}
		})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "batch.json")
	if err := WriteBatchReport(path, report); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back BatchReport
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Targets[0] != "a" || back.Results[0].Summary() != "hi" {
		t.Fatalf("exported report = %+v", back)
	}
	if info, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("report mode = %v, want 0600", info.Mode().Perm())
	}
}

// Remote output is not always ASCII; the summary must not slice a multi-byte
// rune in half.
func TestBatchSummaryTruncatesRunesNotBytes(t *testing.T) {
	line := strings.Repeat("远程输出", 40) // 160 runes, 480 bytes
	got := BatchResult{Stdout: line}.Summary()
	if !utf8.ValidString(got) {
		t.Fatalf("summary is not valid UTF-8: %q", got)
	}
	if n := utf8.RuneCountInString(got); n != 80 {
		t.Fatalf("summary is %d runes, want 80 (79 + ellipsis)", n)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("summary is not marked as truncated: %q", got)
	}
	// A short line is untouched, and the byte length stays under the old cap.
	if short := (BatchResult{Stdout: "正常"}).Summary(); short != "正常" {
		t.Fatalf("short summary = %q", short)
	}
}

// Rolling batches: with BatchSize > 0 the targets run in waves of that many
// hosts, a wave ends before the pause, and the pause really happens between
// waves (no host of wave N+1 starts before the gap).
func TestRunTasksWavesAndPause(t *testing.T) {
	const pause = 40 * time.Millisecond
	var mu sync.Mutex
	var events []string
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	targets := []string{"h1", "h2", "h3", "h4", "h5"}
	start := time.Now()
	report, err := RunTasks(context.Background(), targets,
		BatchOptions{Concurrency: 2, BatchSize: 2, PauseBetween: pause},
		func(_ context.Context, host string) BatchResult {
			record("start:" + host)
			time.Sleep(5 * time.Millisecond)
			record("end:" + host)
			return BatchResult{Status: BatchOK}
		})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 2*pause {
		t.Fatalf("two pauses of %v did not happen: run took %v", pause, elapsed)
	}
	if len(report.Results) != len(targets) || !report.OK {
		t.Fatalf("report = %+v", report)
	}
	idx := map[string]int{}
	for i, ev := range events {
		idx[ev] = i
	}
	// Wave 1 = h1,h2; wave 2 = h3,h4; wave 3 = h5. Every host of a wave ends
	// before any host of the next wave starts.
	for _, w := range []struct{ earlier, next []string }{
		{[]string{"h1", "h2"}, []string{"h3", "h4"}},
		{[]string{"h3", "h4"}, []string{"h5"}},
	} {
		for _, a := range w.earlier {
			for _, b := range w.next {
				if idx["end:"+a] > idx["start:"+b] {
					t.Fatalf("wave overlap: end:%s (event %d) after start:%s (event %d): %v",
						a, idx["end:"+a], b, idx["start:"+b], events)
				}
			}
		}
	}
	// Batch settings are reported for the JSON export.
	if report.BatchSize != 2 || report.PauseBetweenMs != pause.Milliseconds() {
		t.Fatalf("report batch settings = %d / %d ms", report.BatchSize, report.PauseBetweenMs)
	}
}

// A run without BatchSize keeps the old shape: one wave, no pause, and the
// batch fields stay out of the JSON when they were not used.
func TestRunTasksSingleWaveKeepsTheOldReport(t *testing.T) {
	report, err := RunTasks(context.Background(), []string{"a", "b", "c"},
		BatchOptions{Concurrency: 2, PauseBetween: time.Hour},
		func(context.Context, string) BatchResult { return BatchResult{Status: BatchOK} })
	if err != nil {
		t.Fatal(err)
	}
	if report.BatchSize != 0 || report.PauseBetweenMs != 0 {
		t.Fatalf("report batch settings = %d / %d, want zero without BatchSize", report.BatchSize, report.PauseBetweenMs)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "batch_size") || strings.Contains(string(raw), "pause_between_ms") {
		t.Fatalf("a single-wave report must not carry batch settings: %s", raw)
	}
}

// The pause between waves is interruptible: cancelling the context ends the
// run at once instead of sleeping it out, and the hosts that never ran are
// cancelled rather than failed.
func TestRunTasksPauseIsInterruptedByCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ran []string
	var mu sync.Mutex
	start := time.Now()
	report, err := RunTasks(ctx, []string{"h1", "h2", "h3", "h4"},
		BatchOptions{Concurrency: 2, BatchSize: 2, PauseBetween: 5 * time.Second},
		func(_ context.Context, host string) BatchResult {
			mu.Lock()
			ran = append(ran, host)
			mu.Unlock()
			if host == "h2" {
				// The wave is done; the scheduler is about to pause.
				cancel()
			}
			return BatchResult{Status: BatchOK}
		})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the pause was not interrupted by the cancel: took %v", elapsed)
	}
	sort.Strings(ran)
	if strings.Join(ran, ",") != "h1,h2" {
		t.Fatalf("ran = %v, want only the first wave", ran)
	}
	for _, row := range report.Results[2:] {
		if row.Status != BatchCancelled {
			t.Fatalf("row %+v should be cancelled", row)
		}
	}
}

// Fail-fast reaches across waves: a failure in wave 1 stops the later waves
// from starting, and their rows stay skipped.
func TestRunTasksFailFastStopsLaterWaves(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	report, err := RunTasks(context.Background(), []string{"h1", "h2", "h3", "h4"},
		BatchOptions{Concurrency: 1, BatchSize: 2, PauseBetween: time.Millisecond, FailFast: true},
		func(_ context.Context, host string) BatchResult {
			mu.Lock()
			ran = append(ran, host)
			mu.Unlock()
			if host == "h1" {
				return BatchResult{Status: BatchFailed, Error: "boom"}
			}
			return BatchResult{Status: BatchOK}
		})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, ",") != "h1" {
		t.Fatalf("ran = %v, want only h1 (the failure stops the wave and the later waves)", ran)
	}
	if report.Results[0].Status != BatchFailed {
		t.Fatalf("first row = %+v", report.Results[0])
	}
	for _, row := range report.Results[1:] {
		if row.Status != BatchSkipped {
			t.Fatalf("row %+v should be skipped, not failed", row)
		}
	}
	if got := report.FailedHosts(); strings.Join(got, ",") != "h1" {
		t.Fatalf("FailedHosts = %v, want only the host that failed", got)
	}
}

// FailedHosts is the retry list: only rows that really failed (remote exit
// code, remote error, infrastructure error), never the skipped or cancelled
// ones.
func TestBatchFailedHosts(t *testing.T) {
	code := 2
	failedRow := BatchResult{Host: "b", Status: BatchFailed, ExitCode: &code}
	withErr := BatchResult{Host: "d", Status: BatchFailed, Error: "dial tcp: timeout", ErrorCode: proto.ErrConnect}
	report := BatchReport{Results: []BatchResult{
		{Host: "a", Status: BatchOK},
		failedRow,
		{Host: "c", Status: BatchSkipped},
		withErr,
		{Host: "e", Status: BatchCancelled},
	}}
	got := report.FailedHosts()
	if strings.Join(got, ",") != "b,d" {
		t.Fatalf("FailedHosts = %v, want [b d]", got)
	}
	// A clean run has no failed hosts, and an empty report gives nothing back.
	if got := (BatchReport{Results: []BatchResult{{Host: "a", Status: BatchOK}}}).FailedHosts(); len(got) != 0 {
		t.Fatalf("clean FailedHosts = %v", got)
	}
	if got := (BatchReport{}).FailedHosts(); len(got) != 0 {
		t.Fatalf("empty FailedHosts = %v", got)
	}
}
