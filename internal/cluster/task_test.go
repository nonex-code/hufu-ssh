package cluster

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// factsGolden is the minimum facts.Parse reads as a collected snapshot.
const factsGolden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1
## hufu-facts:sshd-conf
permitrootlogin no
## hufu-facts:sshd-files
600 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1
## hufu-facts:end
`

// recorder collects every request the run sends, so a test can assert on the
// audit labels (Source, Tool, SessionID) and on the order of the hosts.
type recorder struct {
	mu   sync.Mutex
	reqs []proto.Request
}

func (r *recorder) call(handler func(req proto.Request) proto.Response) Call {
	return func(ctx context.Context, req proto.Request) proto.Response {
		r.mu.Lock()
		r.reqs = append(r.reqs, req)
		r.mu.Unlock()
		return handler(req)
	}
}

func (r *recorder) requests() []proto.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proto.Request(nil), r.reqs...)
}

// A command run maps the daemon's answers onto the matrix the way
// `exec --hosts` does (non-zero exit and error are failures, in target order)
// and tags every request with the cluster task's audit labels.
func TestRunCommandMapsRowsAndTagsRequests(t *testing.T) {
	rec := &recorder{}
	call := rec.call(func(req proto.Request) proto.Response {
		code0, code2 := 0, 2
		switch req.Host {
		case "a":
			return proto.Response{OK: true, Host: "a", ExitCode: &code0, Stdout: "up 3 days\n"}
		case "b":
			return proto.Response{OK: true, Host: "b", ExitCode: &code2, Stderr: "boom\n"}
		}
		return proto.Response{OK: false, Host: req.Host,
			Error: &proto.Error{Code: proto.ErrConnect, Message: "dial failed"}}
	})
	report := Run(context.Background(), []string{"a", "b", "c"},
		Task{Kind: KindCommand, Command: "uptime"}, call,
		Options{Source: proto.SourceCLI, SessionID: "task-1", Concurrency: 1})
	if report.OK {
		t.Fatal("a run with failures is not OK")
	}
	if len(report.Results) != 3 {
		t.Fatalf("results = %+v", report.Results)
	}
	// Selection order is kept.
	for i, want := range []string{"a", "b", "c"} {
		if report.Results[i].Host != want {
			t.Fatalf("row %d host = %q, want %q", i, report.Results[i].Host, want)
		}
	}
	if r := report.Results[0]; r.Status != daemon.BatchOK || r.Stdout != "up 3 days\n" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("row a = %+v", r)
	}
	if r := report.Results[1]; r.Status != daemon.BatchFailed || r.ExitCode == nil || *r.ExitCode != 2 || r.Stderr != "boom\n" {
		t.Fatalf("row b = %+v", r)
	}
	if r := report.Results[2]; r.Status != daemon.BatchFailed || r.ErrorCode != proto.ErrConnect || r.Error != "dial failed" {
		t.Fatalf("row c = %+v", r)
	}
	if got := report.FailedHosts(); strings.Join(got, ",") != "b,c" {
		t.Fatalf("FailedHosts = %v, want [b c]", got)
	}
	// Every request is an OpExec tagged with the cluster run's audit labels.
	reqs := rec.requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want one per host: %+v", len(reqs), reqs)
	}
	for _, req := range reqs {
		if req.Op != proto.OpExec || req.Source != proto.SourceCLI || req.Tool != ToolCommand ||
			req.SessionID != "task-1" || len(req.Command) != 1 || req.Command[0] != "uptime" {
			t.Fatalf("request = %+v", req)
		}
		if req.RequireApproval {
			t.Fatalf("a shell command carries the daemon's own policy, not RequireApproval: %+v", req)
		}
	}
}

// opts.Timeout is a per-host budget: a host that never answers is cut off
// while the rest of the matrix still comes back.
func TestRunTimeoutIsPerHost(t *testing.T) {
	call := func(ctx context.Context, req proto.Request) proto.Response {
		if req.Host == "slow" {
			<-ctx.Done()
			return proto.Response{OK: false, Host: "slow",
				Error: &proto.Error{Code: proto.ErrTimeout, Message: "timed out"}}
		}
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: "ok\n"}
	}
	start := time.Now()
	report := Run(context.Background(), []string{"slow", "fast"},
		Task{Kind: KindCommand, Command: "sleep 100"}, call,
		Options{Timeout: 80 * time.Millisecond, Concurrency: 2})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the per-host timeout did not fire: %v", elapsed)
	}
	if len(report.Results) != 2 {
		t.Fatalf("results = %+v", report.Results)
	}
	if r := report.Results[0]; r.Host != "slow" || r.Status != daemon.BatchFailed {
		t.Fatalf("slow row = %+v", r)
	}
	if r := report.Results[1]; r.Host != "fast" || r.Status != daemon.BatchOK {
		t.Fatalf("fast row = %+v", r)
	}
}

// The rolling-batch settings are handed to daemon.RunTasks: the waves really
// pause between them and the report carries the settings for the JSON export.
func TestRunForwardsBatchOptions(t *testing.T) {
	const pause = 30 * time.Millisecond
	start := time.Now()
	report := Run(context.Background(), []string{"h1", "h2", "h3", "h4", "h5"},
		Task{Kind: KindCommand, Command: "id"}, func(_ context.Context, req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code}
		},
		Options{Concurrency: 2, BatchSize: 2, PauseBetween: pause, Source: proto.SourceCLI})
	if !report.OK || len(report.Results) != 5 {
		t.Fatalf("report = %+v", report)
	}
	if elapsed := time.Since(start); elapsed < 2*pause {
		t.Fatalf("the two pauses between the three waves did not happen: %v", elapsed)
	}
	if report.BatchSize != 2 || report.PauseBetweenMs != pause.Milliseconds() {
		t.Fatalf("report batch settings = %d / %d", report.BatchSize, report.PauseBetweenMs)
	}
}

// Fail-fast reaches the run: a failure on the first host leaves the rest
// skipped (not failed), so FailedHosts names only the host that really failed.
func TestRunFailFastStopsTheRest(t *testing.T) {
	rec := &recorder{}
	call := rec.call(func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code}
	})
	report := Run(context.Background(), []string{"a", "b", "c"},
		Task{Kind: KindCommand, Command: "false"}, call,
		Options{FailFast: true, Concurrency: 1, Source: proto.SourceCLI, SessionID: "ff"})
	if len(rec.requests()) != 1 {
		t.Fatalf("requests = %d, want only the first host", len(rec.requests()))
	}
	if report.Results[0].Status != daemon.BatchFailed {
		t.Fatalf("first row = %+v", report.Results[0])
	}
	for _, row := range report.Results[1:] {
		if row.Status != daemon.BatchSkipped {
			t.Fatalf("row %+v should be skipped", row)
		}
	}
	if got := report.FailedHosts(); strings.Join(got, ",") != "a" {
		t.Fatalf("FailedHosts = %v, want [a]", got)
	}
}

// A task that cannot run at all gives every target a failed row carrying the
// reason, and sends no request.
func TestRunUnrunnableTaskFailsEveryHost(t *testing.T) {
	cases := []struct {
		name string
		task Task
		want string
	}{
		{"empty command", Task{Kind: KindCommand, Command: "   "}, "command is empty"},
		{"unknown kind", Task{Kind: "teleport"}, "unknown task kind"},
		{"unknown runbook", Task{Kind: KindRunbook, Runbook: "no-such-runbook-m2"}, "no-such-runbook-m2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			call := rec.call(func(req proto.Request) proto.Response {
				t.Fatalf("no request may be sent for %s", tc.name)
				return proto.Response{}
			})
			report := Run(context.Background(), []string{"a", "b"}, tc.task, call, Options{Source: proto.SourceCLI})
			if len(report.Results) != 2 {
				t.Fatalf("results = %+v", report.Results)
			}
			for _, row := range report.Results {
				if row.Status != daemon.BatchFailed || !strings.Contains(row.Error, tc.want) {
					t.Fatalf("row = %+v, want failed with %q", row, tc.want)
				}
			}
			if got := report.FailedHosts(); len(got) != 2 {
				t.Fatalf("FailedHosts = %v, want both hosts", got)
			}
			if len(rec.requests()) != 0 {
				t.Fatalf("requests = %+v, want none", rec.requests())
			}
		})
	}
}

// writeRunbook writes one runbook file and returns its path.
func writeRunbook(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rb.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A facts runbook runs once per host through facts.CollectCommand: the row is
// ok, its summary is the result line plus one line per step, and every request
// carries the per-host SessionID and the cluster's Source.
func TestRunRunbookFactsStepPerHost(t *testing.T) {
	path := writeRunbook(t, `{"schema":1,"id":"m2facts","title":"facts","steps":[{"name":"collect","facts":["os"]}]}`)
	rec := &recorder{}
	call := rec.call(func(req proto.Request) proto.Response {
		if len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
			t.Fatalf("unexpected command: %+v", req)
		}
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: factsGolden}
	})
	report := Run(context.Background(), []string{"web1", "web2"},
		Task{Kind: KindRunbook, Runbook: path}, call,
		Options{Source: proto.SourceGUI, SessionID: "task-9", Concurrency: 1})
	if !report.OK || len(report.Results) != 2 {
		t.Fatalf("report = %+v", report)
	}
	for i, host := range []string{"web1", "web2"} {
		row := report.Results[i]
		if row.Host != host || row.Status != daemon.BatchOK || row.Error != "" {
			t.Fatalf("row %d = %+v", i, row)
		}
		if !strings.Contains(row.Stdout, "结果：ok") || !strings.Contains(row.Stdout, "#1 collect ok") {
			t.Fatalf("row %d summary = %q", i, row.Stdout)
		}
	}
	reqs := rec.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want one facts collection per host: %+v", len(reqs), reqs)
	}
	seen := map[string]bool{}
	for _, req := range reqs {
		if req.Op != proto.OpExec || req.Source != proto.SourceGUI || req.Tool != "runbook_facts" ||
			req.SessionID != "task-9-"+req.Host || req.RequireApproval {
			t.Fatalf("request = %+v", req)
		}
		if seen[req.Host] {
			t.Fatalf("host %q ran twice", req.Host)
		}
		seen[req.Host] = true
	}
	if !seen["web1"] || !seen["web2"] {
		t.Fatalf("hosts seen = %v", seen)
	}
}

// A safe step runs through runbook_step: a real run carries RequireApproval
// (the human approves each changing step), a dry run only its read-only guard
// (no approval), and a blocked step makes the row failed.
func TestRunRunbookSafeStepApprovalAndBlocked(t *testing.T) {
	path := writeRunbook(t, `{"schema":1,"id":"m2safe","steps":[{"name":"chmod","safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)

	t.Run("real run asks for approval", func(t *testing.T) {
		rec := &recorder{}
		call := rec.call(func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: "done\n"}
		})
		report := Run(context.Background(), []string{"web1"},
			Task{Kind: KindRunbook, Runbook: path, DryRun: false}, call,
			Options{Source: proto.SourceCLI, SessionID: "task-3"})
		if !report.OK || report.Results[0].Status != daemon.BatchOK {
			t.Fatalf("report = %+v", report)
		}
		reqs := rec.requests()
		if len(reqs) != 1 {
			t.Fatalf("requests = %+v", reqs)
		}
		req := reqs[0]
		if req.Op != proto.OpExec || req.Tool != ToolRunbookStep || req.SessionID != "task-3-web1" ||
			req.Source != proto.SourceCLI || !req.RequireApproval {
			t.Fatalf("a real step must carry RequireApproval and the cluster trace: %+v", req)
		}
		if len(req.Command) != 1 || !strings.Contains(req.Command[0], "chmod") {
			t.Fatalf("script = %v", req.Command)
		}
	})

	t.Run("dry run is a guard without approval", func(t *testing.T) {
		rec := &recorder{}
		call := rec.call(func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code}
		})
		report := Run(context.Background(), []string{"web1"},
			Task{Kind: KindRunbook, Runbook: path, DryRun: true}, call,
			Options{Source: proto.SourceCLI, SessionID: "task-4"})
		if !report.OK {
			t.Fatalf("dry run report = %+v", report)
		}
		if reqs := rec.requests(); len(reqs) != 1 || reqs[0].RequireApproval {
			t.Fatalf("a dry-run guard must not carry RequireApproval: %+v", reqs)
		}
	})

	t.Run("a blocked step fails the row", func(t *testing.T) {
		call := func(ctx context.Context, req proto.Request) proto.Response {
			return proto.Response{OK: false, Host: req.Host,
				Error: &proto.Error{Code: proto.ErrBlocked, Message: "denied by policy"}}
		}
		report := Run(context.Background(), []string{"web1", "web2"},
			Task{Kind: KindRunbook, Runbook: path, DryRun: false}, call,
			Options{Source: proto.SourceCLI, SessionID: "task-5", Concurrency: 1})
		if report.OK {
			t.Fatalf("a blocked runbook is not OK: %+v", report)
		}
		for _, row := range report.Results {
			if row.Status != daemon.BatchFailed {
				t.Fatalf("row = %+v, want failed", row)
			}
			if !strings.Contains(row.Stdout, "结果：blocked") {
				t.Fatalf("summary = %q, want the blocked result line", row.Stdout)
			}
		}
		if got := report.FailedHosts(); len(got) != 2 {
			t.Fatalf("FailedHosts = %v, want both hosts", got)
		}
	})
}

// ReportDir receives one report per host, named by a run id that is safe as a
// file name even when the host alias carries '@' and ':'.
func TestRunRunbookReportsPerHostHaveSafeNames(t *testing.T) {
	path := writeRunbook(t, `{"schema":1,"id":"m2rep","steps":[{"name":"collect","facts":["os"]}]}`)
	dir := t.TempDir()
	call := func(ctx context.Context, req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: factsGolden}
	}
	hosts := []string{"web-1", "deploy@10.0.0.5:22"}
	report := Run(context.Background(), hosts,
		Task{Kind: KindRunbook, Runbook: path}, call,
		Options{Source: proto.SourceCLI, SessionID: "task-7", ReportDir: dir, Concurrency: 1})
	if !report.OK {
		t.Fatalf("report = %+v", report)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(hosts) {
		t.Fatalf("reports = %d, want one per host: %v", len(entries), entries)
	}
	for _, e := range entries {
		name := e.Name()
		for _, bad := range []string{":", "@", "/", "\\"} {
			if strings.Contains(name, bad) {
				t.Fatalf("report name %q carries %q", name, bad)
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var rep map[string]any
		if err := json.Unmarshal(b, &rep); err != nil {
			t.Fatalf("%s is not a report JSON: %v", name, err)
		}
		if rep["result"] != "ok" {
			t.Fatalf("%s result = %v", name, rep["result"])
		}
	}
}

// The per-host budget also travels to the daemon as req.Timeout: the daemon's
// handleExec only honours req.Timeout, and it runs every request on
// context.Background(), so a client context alone would leave the remote
// command running after the row already says timeout.
func TestRunCommandTimeoutTravelsAsRequestTimeout(t *testing.T) {
	call := func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code}
	}

	rec := &recorder{}
	Run(context.Background(), []string{"web1"}, Task{Kind: KindCommand, Command: "sleep 120"},
		rec.call(call), Options{Timeout: 5 * time.Second, Source: proto.SourceCLI})
	reqs := rec.requests()
	if len(reqs) != 1 || reqs[0].Timeout != 5 {
		t.Fatalf("req.Timeout = %+v, want 5 seconds", reqs)
	}

	rec = &recorder{}
	Run(context.Background(), []string{"web1"}, Task{Kind: KindCommand, Command: "id"},
		rec.call(call), Options{Source: proto.SourceCLI})
	reqs = rec.requests()
	if len(reqs) != 1 || reqs[0].Timeout != 0 {
		t.Fatalf("req.Timeout = %+v, want 0 when no budget was set", reqs)
	}
}

// The runbook requests carry the daemon timeout too, computed from what is
// left of the host's budget when the step starts (rounded up), and leave it 0
// when no budget was set.
func TestRunRunbookTimeoutTravelsAsRequestTimeout(t *testing.T) {
	factsPath := writeRunbook(t, `{"schema":1,"id":"m2t1","steps":[{"name":"collect","facts":["os"]}]}`)
	safePath := writeRunbook(t, `{"schema":1,"id":"m2t2","steps":[`+
		`{"name":"first","safe":"ssh_safe_chmod","args":{"path":"/tmp/a","mode":"0644"}},`+
		`{"name":"second","safe":"ssh_safe_chmod","args":{"path":"/tmp/b","mode":"0644"}}]}`)

	t.Run("collect carries the budget", func(t *testing.T) {
		rec := &recorder{}
		call := rec.call(func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: factsGolden}
		})
		Run(context.Background(), []string{"web1"}, Task{Kind: KindRunbook, Runbook: factsPath}, call,
			Options{Timeout: 10 * time.Second, Source: proto.SourceCLI, SessionID: "t"})
		reqs := rec.requests()
		if len(reqs) != 1 || reqs[0].Timeout <= 0 || reqs[0].Timeout > 10 {
			t.Fatalf("collect req.Timeout = %+v, want 1..10 seconds", reqs)
		}
	})

	t.Run("no budget leaves the timeout 0", func(t *testing.T) {
		rec := &recorder{}
		call := rec.call(func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: factsGolden}
		})
		Run(context.Background(), []string{"web1"}, Task{Kind: KindRunbook, Runbook: factsPath}, call,
			Options{Source: proto.SourceCLI, SessionID: "t"})
		reqs := rec.requests()
		if len(reqs) != 1 || reqs[0].Timeout != 0 {
			t.Fatalf("collect req.Timeout = %+v, want 0 with no budget", reqs)
		}
	})

	t.Run("each step gets what is left of the budget", func(t *testing.T) {
		rec := &recorder{}
		calls := 0
		call := rec.call(func(req proto.Request) proto.Response {
			calls++
			if calls == 1 {
				// The first step eats half the budget; the second request must
				// ask the daemon for the remainder, not the original number.
				time.Sleep(1500 * time.Millisecond)
			}
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code}
		})
		report := Run(context.Background(), []string{"web1"},
			Task{Kind: KindRunbook, Runbook: safePath, DryRun: true}, call,
			Options{Timeout: 3 * time.Second, Source: proto.SourceCLI, SessionID: "t"})
		if !report.OK {
			t.Fatalf("report = %+v", report)
		}
		reqs := rec.requests()
		if len(reqs) != 2 {
			t.Fatalf("requests = %d, want one per safe step: %+v", len(reqs), reqs)
		}
		if reqs[0].Timeout != 3 {
			t.Fatalf("first step req.Timeout = %d, want 3", reqs[0].Timeout)
		}
		if reqs[1].Timeout < 1 || reqs[1].Timeout > 2 {
			t.Fatalf("second step req.Timeout = %d, want 1 or 2 (what is left of 3s after ~1.5s)", reqs[1].Timeout)
		}
	})
}

// requestTimeout rounds the remaining deadline up to whole seconds, and sends
// nothing (0) when the context has no deadline.
func TestRequestTimeoutRounding(t *testing.T) {
	if got := requestTimeout(context.Background()); got != 0 {
		t.Fatalf("no deadline = %d, want 0", got)
	}
	for _, tc := range []struct {
		budget time.Duration
		want   int
	}{
		{5 * time.Second, 5},
		{10 * time.Second, 10},
		{2*time.Second + 500*time.Millisecond, 3}, // rounded up
	} {
		ctx, cancel := context.WithTimeout(context.Background(), tc.budget)
		if got := requestTimeout(ctx); got != tc.want {
			t.Errorf("requestTimeout(%v) = %d, want %d", tc.budget, got, tc.want)
		}
		cancel()
	}
	// An already expired context still asks the daemon to stop at once.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if got := requestTimeout(ctx); got != 1 {
		t.Fatalf("expired deadline = %d, want 1", got)
	}
}

// The row summary is capped: a runbook with many steps cannot push a huge
// report into the matrix, and the cut keeps the text valid UTF-8.
func TestRunbookRowSummaryIsCapped(t *testing.T) {
	one := runbook.Report{
		Result: runbook.ResultOK,
		Steps:  []runbook.StepReport{{Index: 0, Name: "collect", Kind: runbook.KindFacts, State: runbook.StateOK}},
	}
	long := one
	for i := 0; i < 200; i++ {
		long.Steps = append(long.Steps, one.Steps[0])
	}
	s := runbookRowSummary(long)
	if len(s) > runbookSummaryLimit {
		t.Fatalf("summary is %d bytes, want at most %d", len(s), runbookSummaryLimit)
	}
	if !strings.HasSuffix(s, "…") {
		t.Fatalf("a cut summary is not marked: %q", s[len(s)-20:])
	}
	if !strings.HasPrefix(s, "结果：ok\n#1 ") {
		t.Fatalf("summary start = %q", s[:20])
	}
}
