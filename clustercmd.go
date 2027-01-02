package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The cluster CLI:
//
//	hufu-ssh cluster ls [--endpoint ADDR]
//	hufu-ssh cluster show <name> [--endpoint ADDR]
//	hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
//	hufu-ssh cluster diff <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
//	hufu-ssh cluster run <cluster> (--cmd "<command>" | --runbook <id|file>) ...
//
// A cluster is a named set of hosts kept in the vault's catalogue (explicit
// members plus a selector on tags / group / keyword). This process is
// credential free: it reads the clusters from the agent's OpHosts answer (the
// agent has already resolved the members) and asks for one OpHealth per member
// for the monitor matrix. Every answer is one JSON object on stdout, like the
// other agent-facing commands.
func cmdCluster(args []string) int {
	if len(args) == 0 {
		return failResp(proto.OpHosts, proto.ErrUsage,
			"usage: hufu-ssh cluster ls|show|monitor|diff|run ... [--endpoint ADDR]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls":
		return cmdClusterLs(rest)
	case "show":
		return cmdClusterShow(rest)
	case "monitor":
		return cmdClusterMonitor(rest)
	case "diff":
		return cmdClusterDiff(rest)
	case "run":
		return cmdClusterRun(rest)
	}
	return failResp(proto.OpHosts, proto.ErrUsage,
		fmt.Sprintf("unknown cluster subcommand %q (want ls, show, monitor, diff or run)", sub))
}

// clusterSummary is one line of `cluster ls`: the name, the members the agent
// resolved, the roles and the notes. The declaration (declared members and the
// selector) is the full record `cluster show` prints.
type clusterSummary struct {
	Name    string            `json:"name"`
	Members []string          `json:"members"`
	Roles   map[string]string `json:"roles,omitempty"`
	Notes   string            `json:"notes,omitempty"`
}

// clusterList asks the agent for the catalogue's clusters. A daemon error is
// returned as the response itself, so the caller can emit it unchanged and
// keep its exit code (blocked = 5, unlock required = 2, ...).
func clusterList(ctx context.Context, ep ipc.Endpoint) ([]proto.ClusterInfo, *proto.Response) {
	resp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts, Source: proto.SourceCLI, Tool: "cluster"})
	if resp.Error != nil {
		return nil, &resp
	}
	return resp.Clusters, nil
}

// clusterFind looks one cluster up by name in the agent's answer.
func clusterFind(ctx context.Context, ep ipc.Endpoint, name string) (proto.ClusterInfo, bool, *proto.Response) {
	clusters, failed := clusterList(ctx, ep)
	if failed != nil {
		return proto.ClusterInfo{}, false, failed
	}
	for _, c := range clusters {
		if c.Name == name {
			return c, true, nil
		}
	}
	return proto.ClusterInfo{}, false, nil
}

// cmdClusterLs prints every cluster with its resolved members:
// {"ok":true,"count":N,"clusters":[{"name","members","roles","notes"}]}.
func cmdClusterLs(args []string) int {
	f, err := parseFlags(args, map[string]bool{"endpoint": true})
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 0 {
		return failResp(proto.OpHosts, proto.ErrUsage, "usage: hufu-ssh cluster ls [--endpoint ADDR]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrConfig, err.Error())
	}
	clusters, failed := clusterList(context.Background(), ep)
	if failed != nil {
		return emit(*failed)
	}
	out := make([]clusterSummary, 0, len(clusters))
	for _, c := range clusters {
		members := c.Members
		if members == nil {
			members = []string{}
		}
		out = append(out, clusterSummary{Name: c.Name, Members: members, Roles: c.Roles, Notes: c.Notes})
	}
	return writeJSONLine(clusterListJSON{OK: true, Count: len(out), Clusters: out})
}

// clusterListJSON is the `cluster ls` answer.
type clusterListJSON struct {
	OK       bool             `json:"ok"`
	Count    int              `json:"count"`
	Clusters []clusterSummary `json:"clusters"`
}

// clusterShowJSON is the `cluster show` answer: the full ClusterInfo the agent
// reports (resolved members, declaration, selector, roles and notes).
type clusterShowJSON struct {
	OK      bool              `json:"ok"`
	Cluster proto.ClusterInfo `json:"cluster"`
}

// cmdClusterShow prints one cluster in full — the resolved members, the
// declaration beside them, the selector, the roles and the notes:
// {"ok":true,"cluster":{...}. An unknown name is a usage error.
func cmdClusterShow(args []string) int {
	f, err := parseFlags(args, map[string]bool{"endpoint": true})
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpHosts, proto.ErrUsage, "usage: hufu-ssh cluster show <name> [--endpoint ADDR]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrConfig, err.Error())
	}
	name := strings.TrimSpace(f.pos[0])
	c, ok, failed := clusterFind(context.Background(), ep, name)
	if failed != nil {
		return emit(*failed)
	}
	if !ok {
		return failResp(proto.OpHosts, proto.ErrUsage, fmt.Sprintf("unknown cluster %q", name))
	}
	return writeJSONLine(clusterShowJSON{OK: true, Cluster: c})
}

// The cluster monitor's limits.
const (
	// defaultClusterConcurrency is how many hosts are read at once when
	// --concurrency is left out (or given as 0 or a negative number).
	defaultClusterConcurrency = 5
	// maxClusterConcurrency caps --concurrency: the agent serialises the SSH
	// work on its side, and a typo like 1000 must not open a thousand timers
	// here, so a larger value is clamped to this.
	maxClusterConcurrency = 32
	// defaultClusterTimeoutS is the per-host health budget in seconds.
	defaultClusterTimeoutS = 20
	// maxClusterTimeoutS is the largest --timeout accepted: a member must not
	// be able to hang the matrix for an hour.
	maxClusterTimeoutS = 300
)

// cmdClusterMonitor reads the health of every member of a cluster and prints
// the monitor matrix:
//
//	{"ok":bool,"cluster":"x","ts":"RFC3339","count":N,"matrix":[]health.ClusterRow}
//
// ok is true when no row is in the error state. A successful answer exits 0
// even when some members failed — the failures are rows in the matrix — and
// only a usage error, an unknown cluster or a daemon error exits non-zero.
func cmdClusterMonitor(args []string) int {
	f, err := parseFlags(args, map[string]bool{"endpoint": true, "concurrency": true, "timeout": true})
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpHosts, proto.ErrUsage,
			"usage: hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]")
	}
	concurrency, err := clusterConcurrency(f.str("concurrency", ""))
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	timeout, err := clusterTimeout(f.str("timeout", ""))
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrConfig, err.Error())
	}
	name := strings.TrimSpace(f.pos[0])
	c, ok, failed := clusterFind(context.Background(), ep, name)
	if failed != nil {
		return emit(*failed)
	}
	if !ok {
		return failResp(proto.OpHosts, proto.ErrUsage, fmt.Sprintf("unknown cluster %q", name))
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	members := c.Members
	if len(members) == 0 {
		// An empty cluster is a valid cluster with an empty matrix.
		return writeJSONLine(clusterMonitorJSON{
			OK: true, Cluster: name, TS: ts, Count: 0, Matrix: []health.ClusterRow{},
		})
	}
	snaps, errs := clusterHealth(context.Background(), ep, members, concurrency, timeout)
	matrix := health.ClusterMatrix(members, snaps, errs)
	allOK := true
	for _, row := range matrix {
		if row.Status == health.ClusterError {
			allOK = false
			break
		}
	}
	return writeJSONLine(clusterMonitorJSON{
		OK: allOK, Cluster: name, TS: ts, Count: len(matrix), Matrix: matrix,
	})
}

// clusterConcurrency reads --concurrency for the monitor: 5 by default, a
// value <= 0 keeps the default, anything above 32 is clamped to 32; a value
// that is not a number is a usage error.
func clusterConcurrency(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultClusterConcurrency, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("--concurrency must be a number (got %q)", raw)
	}
	switch {
	case n <= 0:
		return defaultClusterConcurrency, nil
	case n > maxClusterConcurrency:
		return maxClusterConcurrency, nil
	}
	return n, nil
}

// clusterTimeout reads --timeout: the per-host budget in seconds, 20 by
// default. Zero, a negative number or more than 300 seconds is refused — the
// matrix would otherwise wait forever on one host, or accept a value that is
// no timeout at all.
func clusterTimeout(raw string) (time.Duration, error) {
	return clusterTimeoutWithDefault(raw, defaultClusterTimeoutS)
}

// clusterTimeoutWithDefault is clusterTimeout with an explicit default, so a
// subcommand whose per-host work is longer (cluster diff collects facts, 60
// seconds) can keep the same parsing and limits while defaulting higher.
func clusterTimeoutWithDefault(raw string, defS int) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Duration(defS) * time.Second, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("--timeout must be a number of seconds (got %q)", raw)
	}
	if n <= 0 || n > maxClusterTimeoutS {
		return 0, fmt.Errorf("--timeout must be between 1 and %d seconds (got %d)", maxClusterTimeoutS, n)
	}
	return time.Duration(n) * time.Second, nil
}

// clusterHealth asks the agent for one health snapshot per member, at most
// concurrency requests in flight at once. The timeout is per host: a slow or
// hung host cannot eat the others' budget. A member whose read failed (a
// daemon error or no snapshot at all) lands in errs with a readable message,
// which is what health.ClusterMatrix turns into an error row.
func clusterHealth(ctx context.Context, ep ipc.Endpoint, members []string, concurrency int, timeout time.Duration) (map[string]health.Snapshot, map[string]string) {
	if concurrency < 1 {
		concurrency = defaultClusterConcurrency
	}
	snaps := make(map[string]health.Snapshot, len(members))
	errs := make(map[string]string)
	var mu sync.Mutex
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for _, host := range members {
		host := host
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			resp := callAgent(hctx, ep, proto.Request{
				Op: proto.OpHealth, Host: host, Source: proto.SourceCLI, Tool: "cluster_monitor",
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case resp.Error != nil:
				errs[host] = resp.Error.Message
			case resp.Health == nil:
				errs[host] = "no health snapshot"
			default:
				snaps[host] = *resp.Health
			}
		}()
	}
	wg.Wait()
	return snaps, errs
}

// clusterMonitorJSON is the `cluster monitor` answer: the matrix rows in the
// order the cluster's members were resolved, and ok=false as soon as one row
// is in the error state.
type clusterMonitorJSON struct {
	OK      bool                `json:"ok"`
	Cluster string              `json:"cluster"`
	TS      string              `json:"ts"`
	Count   int                 `json:"count"`
	Matrix  []health.ClusterRow `json:"matrix"`
}

// --- cluster diff ─────────────────────────────────────────────────────────

// defaultDiffTimeoutS is the per-host facts budget of `cluster diff`: the
// collector is one round trip of a few commands, longer than a health read
// (20 seconds) but still bounded.
const defaultDiffTimeoutS = 60

// clusterDiffJSON is the `cluster diff` answer: ok and the cluster's name
// first, then the DiffReport's own fields flattened beside them (hosts,
// failed, fields, started_at, duration_ms). The outer OK and Cluster shadow
// the embedded ones, which carry the same values.
//
// ok is true when no member failed to report — the same reading
// `cluster monitor` gives its matrix (ok=false as soon as one row is in the
// error state, and the command still exits 0: the failures are in the answer,
// not a reason the program failed). Only a usage error, an unknown cluster, a
// broken config or a daemon error exits non-zero.
type clusterDiffJSON struct {
	OK      bool   `json:"ok"`
	Cluster string `json:"cluster,omitempty"`
	cluster.DiffReport
}

// cmdClusterDiff compares the facts of every member of a cluster:
//
//	hufu-ssh cluster diff <cluster> [--concurrency N] [--timeout S] [--endpoint ADDR]
//
// Each member is read with one OpExec of facts.CollectCommand through
// internal/cluster.Diff (Tool cluster_diff_facts, Source CLI, session id
// cluster-<name>-<YYYYMMDD-HHMMSS>-<host>), and the five compared fields are
// printed in a fixed order with the value each host reported. --concurrency
// defaults to 5 and is clamped to 32; --timeout is the per-host budget,
// default 60 seconds (1..300).
func cmdClusterDiff(args []string) int {
	f, err := parseFlags(args, map[string]bool{"endpoint": true, "concurrency": true, "timeout": true})
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpHosts, proto.ErrUsage,
			"usage: hufu-ssh cluster diff <name> [--concurrency N] [--timeout S] [--endpoint ADDR]")
	}
	concurrency, err := clusterConcurrency(f.str("concurrency", ""))
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	timeout, err := clusterTimeoutWithDefault(f.str("timeout", ""), defaultDiffTimeoutS)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrConfig, err.Error())
	}
	name := strings.TrimSpace(f.pos[0])
	c, ok, failed := clusterFind(context.Background(), ep, name)
	if failed != nil {
		return emit(*failed)
	}
	if !ok {
		return failResp(proto.OpHosts, proto.ErrUsage, fmt.Sprintf("unknown cluster %q", name))
	}
	taskID := fmt.Sprintf("cluster-%s-%s", name, time.Now().UTC().Format("20060102-150405"))
	call := func(ctx context.Context, req proto.Request) proto.Response {
		return callAgent(ctx, ep, req)
	}
	// An empty cluster goes through Diff too: no request is sent, and the
	// answer is ok with no hosts and the five field names (values {}).
	rep := cluster.Diff(context.Background(), c.Members, call, cluster.Options{
		Concurrency: concurrency,
		Timeout:     timeout,
		Source:      proto.SourceCLI,
		SessionID:   taskID,
	})
	rep.Cluster = name
	return writeJSONLine(clusterDiffJSON{OK: rep.OK, Cluster: name, DiffReport: rep})
}

// --- cluster run ──────────────────────────────────────────────────────────

// clusterRunJSON is the `cluster run` answer: the batch report flattened, with
// the cluster's name and the task id beside it, so the matrix reads like the
// one `exec --hosts` writes.
type clusterRunJSON struct {
	Cluster string `json:"cluster"`
	TaskID  string `json:"task_id"`
	daemon.BatchReport
}

// cmdClusterRun serves `cluster run`:
//
//	hufu-ssh cluster run <cluster> (--cmd "<command>" | --runbook <id|file>)
//	    [--dry-run] [--concurrency N] [--fail-fast] [--batch-size N] [--pause S]
//	    [--timeout S] [--report-dir DIR] [--endpoint ADDR]
//
// The task runs on every member of the cluster through internal/cluster, so a
// shell command and a runbook go over the same OpExec path with the same
// approval gate and audit trail as a hand-run command. The task id is the
// SessionID every request carries (cluster-<name>-<YYYYMMDD-HHMMSS>).
//
// Exit code: 0 when no row failed, 5 (ExitBlocked) when every failure was a
// denial, 3 (ExitRemote) for any other failure — the same reading `hufu-ssh
// run` has for a blocked runbook.
func cmdClusterRun(args []string) int {
	spec := map[string]bool{
		"endpoint": true, "cmd": true, "runbook": true, "dry-run": false,
		"concurrency": true, "fail-fast": false, "batch-size": true,
		"pause": true, "timeout": true, "report-dir": true,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpExec, proto.ErrUsage,
			`usage: hufu-ssh cluster run <cluster> (--cmd "<command>" | --runbook <id|file>) [--dry-run] [--concurrency N] [--fail-fast] [--batch-size N] [--pause S] [--timeout S] [--report-dir DIR] [--endpoint ADDR]`)
	}
	cmdLine := strings.TrimSpace(f.str("cmd", ""))
	runbookRef := strings.TrimSpace(f.str("runbook", ""))
	if (cmdLine == "") == (runbookRef == "") {
		return failResp(proto.OpExec, proto.ErrUsage, "give exactly one of --cmd and --runbook")
	}
	if cmdLine != "" && f.bool("dry-run") {
		return failResp(proto.OpExec, proto.ErrUsage, "--dry-run applies to --runbook only")
	}
	concurrency, err := clusterConcurrency(f.str("concurrency", ""))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	timeout, err := clusterTimeout(f.str("timeout", ""))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	batchSize, err := clusterBatchSize(f.str("batch-size", ""))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	pause, err := clusterPause(f.str("pause", ""))
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	name := strings.TrimSpace(f.pos[0])
	c, ok, failed := clusterFind(context.Background(), ep, name)
	if failed != nil {
		return emit(*failed)
	}
	if !ok {
		return failResp(proto.OpHosts, proto.ErrUsage, fmt.Sprintf("unknown cluster %q", name))
	}
	taskID := fmt.Sprintf("cluster-%s-%s", name, time.Now().UTC().Format("20060102-150405"))
	task := cluster.Task{Kind: cluster.KindCommand, Command: cmdLine}
	if runbookRef != "" {
		task = cluster.Task{Kind: cluster.KindRunbook, Runbook: runbookRef, DryRun: f.bool("dry-run")}
	}
	opts := cluster.Options{
		Concurrency:  concurrency,
		FailFast:     f.bool("fail-fast"),
		BatchSize:    batchSize,
		PauseBetween: pause,
		Timeout:      timeout,
		Source:       proto.SourceCLI,
		SessionID:    taskID,
		ReportDir:    f.str("report-dir", ""),
	}
	var report daemon.BatchReport
	// On a network endpoint the server runs the matrix as a job: it answers
	// with the job id and we wait by asking job_get, so the run survives a
	// dropped connection. The JSON and the exit code are the same as the
	// local path's (#115).
	if ep.Network == ipc.NetworkTLS && len(c.Members) > 0 {
		args := map[string]any{
			"cluster": name, "hosts": c.Members, "task_id": taskID,
			"concurrency": concurrency, "fail_fast": opts.FailFast, "batch_size": batchSize,
			"pause_ms": pause.Milliseconds(), "timeout_s": int(timeout.Seconds()),
			"report_dir": f.str("report-dir", ""),
		}
		if task.Kind == cluster.KindCommand {
			args["cmd"] = cmdLine
		} else {
			args["runbook"] = runbookRef
			args["dry_run"] = task.DryRun
		}
		jobReport, jobResp, status := clusterRunJob(context.Background(), ep, name, taskID, args)
		switch status {
		case jobStatusDone:
			if code := writeJSONLine(clusterRunJSON{Cluster: name, TaskID: taskID, BatchReport: jobReport}); code != proto.ExitOK {
				return code
			}
			return clusterRunExit(jobReport)
		case jobStatusError:
			return emit(jobResp)
		}
		// jobStatusUnsupported: a server without jobs; run the matrix from here.
	}
	if len(c.Members) == 0 {
		// An empty cluster is a valid cluster with nothing to run: the matrix is
		// empty, nothing failed and the command exits 0 (the same reading
		// `cluster monitor` has of an empty cluster).
		report = daemon.BatchReport{OK: true, Targets: []string{}, Results: []daemon.BatchResult{}}
	} else {
		call := func(ctx context.Context, req proto.Request) proto.Response {
			return callAgent(ctx, ep, req)
		}
		report = cluster.Run(context.Background(), c.Members, task, call, opts)
		report.Op = proto.OpExec
		if task.Kind == cluster.KindCommand {
			report.Command = cmdLine
		}
	}
	if code := writeJSONLine(clusterRunJSON{Cluster: name, TaskID: taskID, BatchReport: report}); code != proto.ExitOK {
		return code
	}
	return clusterRunExit(report)
}

// clusterRunExit turns the matrix into the process exit code: 0 when no row
// failed, 5 (ExitBlocked) when every failed row was a denial, 3 (ExitRemote)
// for any other failure. When a denial and a real failure both happened the
// real failure wins: the operator has a host whose command actually ran and
// failed to look at. Skipped and cancelled rows did not fail (fail-fast, a
// cancel), so they do not change the exit code on their own.
func clusterRunExit(report daemon.BatchReport) int {
	failed, blocked := 0, 0
	for _, row := range report.Results {
		switch row.Status {
		case daemon.BatchOK, daemon.BatchSkipped, daemon.BatchCancelled:
			continue
		}
		failed++
		if clusterRowBlocked(row) {
			blocked++
		}
	}
	switch {
	case failed == 0:
		return proto.ExitOK
	case blocked == failed:
		return proto.ExitBlocked
	}
	return proto.ExitRemote
}

// clusterRowBlocked reports whether a failed row is a denial rather than a
// command that ran and failed: the daemon's blocked / policy / approval error
// codes, or a runbook whose report result was blocked (its first summary line
// says so).
func clusterRowBlocked(row daemon.BatchResult) bool {
	switch row.ErrorCode {
	case proto.ErrBlocked, proto.ErrPathDenied, proto.ErrElevDenied,
		proto.ErrApprovalDenied, proto.ErrApprovalUnavailable, proto.ErrApprovalTimeout:
		return true
	}
	first, _, _ := strings.Cut(row.Stdout, "\n")
	return first == "结果：blocked"
}

// clusterBatchSize reads --batch-size for `cluster run`: 0 (the default, one
// wave over every host) or a positive number of hosts per wave; a negative
// number or a word is a usage error.
func clusterBatchSize(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("--batch-size must be a number (got %q)", raw)
	}
	if n < 0 {
		return 0, fmt.Errorf("--batch-size must be 0 or more (got %d)", n)
	}
	return n, nil
}

// clusterPause reads --pause: the wait between two waves, in seconds. A
// fractional value is allowed (0.5 is half a second) because a short pause is
// the usual choice; a negative one or a word is a usage error.
func clusterPause(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	secs, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("--pause must be a number of seconds (got %q)", raw)
	}
	if secs < 0 {
		return 0, fmt.Errorf("--pause must not be negative (got %q)", raw)
	}
	return time.Duration(secs * float64(time.Second)), nil
}
