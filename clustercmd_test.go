package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// clusterTestSeq disambiguates the cluster tests' fake agent endpoints: the
// pid and the clock are not enough on Windows, where two listeners built in
// the same clock tick would ask for the same pipe name and the second Listen
// fails with "Access is denied".
var clusterTestSeq atomic.Uint64

// clusterAgent is the stand-in agent of the cluster tests: it records the
// requests and answers from handler. It is safeCLIDaemon's shape with a more
// robust endpoint name — a process-wide counter beside the pid and the clock —
// and it retries a Listen that still fails (a pipe name held by a dying
// process or by antivirus on Windows), so a busy machine cannot turn a green
// test red.
func clusterAgent(t *testing.T, handler func(proto.Request) proto.Response) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	var (
		ep  ipc.Endpoint
		ln  net.Listener
		err error
	)
	for attempt := 0; attempt < 8; attempt++ {
		unique := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), clusterTestSeq.Add(1))
		var addr string
		if runtime.GOOS == "windows" {
			addr = `\.\pipe\hufu-ssh-cluster-` + unique
		} else {
			addr = filepath.Join(t.TempDir(), "agent-"+unique+".sock")
		}
		ep = ipc.FromAddr(addr)
		if ln, err = ep.Listen(); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var got []proto.Request
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var req proto.Request
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				mu.Lock()
				got = append(got, req)
				mu.Unlock()
				_ = json.NewEncoder(c).Encode(handler(req))
			}(conn)
		}
	}()
	return ep, func() []proto.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]proto.Request(nil), got...)
	}
}

// clusterDaemon is the stand-in agent of the cluster tests: OpHosts answers
// with clusters, OpHealth answers from a per-host table (a host missing from
// the table answers with an error).
func clusterDaemon(t *testing.T, clusters []proto.ClusterInfo, healthOf func(host string) proto.Response) (string, func() []proto.Request) {
	t.Helper()
	ep, requests := clusterAgent(t, func(req proto.Request) proto.Response {
		switch req.Op {
		case proto.OpHosts:
			return proto.Response{OK: true, Action: req.Op, Clusters: clusters}
		case proto.OpHealth:
			if healthOf != nil {
				return healthOf(req.Host)
			}
			return proto.Response{OK: false, Action: req.Op, Host: req.Host,
				Error: &proto.Error{Code: proto.ErrUnknownHost, Message: "unknown host " + req.Host}}
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host}
	})
	return ep.Addr, requests
}

func monitorSnapshot(host string, cpu, mem, disk, load float64, alerts ...health.Alert) proto.Response {
	snap := health.Snapshot{
		Host:    host,
		TS:      time.Date(2025, 7, 8, 9, 10, 11, 0, time.UTC),
		Current: &health.Sample{CPUPct: cpu, MemPct: mem, DiskPct: disk, Load1: load},
		Alerts:  alerts,
	}
	return proto.Response{OK: true, Action: proto.OpHealth, Host: host, Health: &snap}
}

type monitorOut struct {
	OK      bool                `json:"ok"`
	Cluster string              `json:"cluster"`
	TS      string              `json:"ts"`
	Count   int                 `json:"count"`
	Matrix  []health.ClusterRow `json:"matrix"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// A missing subcommand, an unknown one and an extra positional are usage errors
// printed as one JSON object, with exit 1.
func TestClusterUsageIsOneJSONObject(t *testing.T) {
	for _, args := range [][]string{
		{"cluster"},
		{"cluster", "bogus"},
		{"cluster", "show"},
		{"cluster", "show", "a", "b"},
		{"cluster", "monitor"},
		{"cluster", "ls", "extra"},
		{"cluster", "ls", "--bogus"},
	} {
		code, out := captureStdout(t, func() int { return run(args) })
		if code != 1 {
			t.Fatalf("%v: exit = %d, want 1 (usage); out = %s", args, code, out)
		}
		var resp monitorOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
			t.Fatalf("%v: stdout is not one JSON object: %v (%q)", args, err, out)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code != "usage" {
			t.Fatalf("%v: response = %+v", args, resp)
		}
	}
}

// cluster ls prints the agent's clusters as {ok, count, clusters:[name,
// members, roles, notes]}; an empty catalogue is count 0 with an empty array.
func TestClusterLs(t *testing.T) {
	clusters := []proto.ClusterInfo{
		{Name: "data", Members: []string{"db1"}},
		{Name: "web", Members: []string{"web1", "web2"}, Declared: []string{"web1"},
			Tags: []string{"env=prod"}, Group: "prod", Roles: map[string]string{"web1": "primary"}, Notes: "tier one"},
	}
	ep, requests := clusterDaemon(t, clusters, nil)
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "ls", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got struct {
		OK       bool `json:"ok"`
		Count    int  `json:"count"`
		Clusters []struct {
			Name    string            `json:"name"`
			Members []string          `json:"members"`
			Roles   map[string]string `json:"roles"`
			Notes   string            `json:"notes"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Count != 2 || len(got.Clusters) != 2 {
		t.Fatalf("ls = %+v", got)
	}
	if got.Clusters[0].Name != "data" || len(got.Clusters[0].Members) != 1 || got.Clusters[0].Members[0] != "db1" {
		t.Fatalf("first cluster = %+v", got.Clusters[0])
	}
	if got.Clusters[0].Roles != nil || got.Clusters[0].Notes != "" {
		t.Fatalf("roles/notes must be left out when empty: %+v", got.Clusters[0])
	}
	if got.Clusters[1].Name != "web" || len(got.Clusters[1].Members) != 2 || got.Clusters[1].Roles["web1"] != "primary" || got.Clusters[1].Notes != "tier one" {
		t.Fatalf("second cluster = %+v", got.Clusters[1])
	}
	// ls only reads the list: one OpHosts request, nothing else.
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Op != proto.OpHosts || reqs[0].Source != proto.SourceCLI {
		t.Fatalf("requests = %+v", reqs)
	}

	// No clusters at all: count 0 and clusters is [] (not null).
	ep2, _ := clusterDaemon(t, nil, nil)
	code, out = captureStdout(t, func() int { return run([]string{"cluster", "ls", "--endpoint", ep2}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if !strings.Contains(out, `"count":0`) || !strings.Contains(out, `"clusters":[]`) {
		t.Fatalf("empty ls = %s", out)
	}
}

// cluster show prints the whole ClusterInfo — resolved members, declaration and
// selector beside them — and an unknown name is a usage error with exit 1.
func TestClusterShow(t *testing.T) {
	clusters := []proto.ClusterInfo{{
		Name: "web", Members: []string{"web1", "web2"}, Declared: []string{"web1"},
		Tags: []string{"env=prod"}, Group: "prod", Keyword: "nginx",
		Roles: map[string]string{"web1": "primary"}, Notes: "tier one",
	}}
	ep, _ := clusterDaemon(t, clusters, nil)
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "show", "web", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got struct {
		OK      bool              `json:"ok"`
		Cluster proto.ClusterInfo `json:"cluster"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	c := got.Cluster
	if !got.OK || c.Name != "web" || len(c.Members) != 2 || len(c.Declared) != 1 ||
		c.Group != "prod" || c.Keyword != "nginx" || len(c.Tags) != 1 ||
		c.Roles["web1"] != "primary" || c.Notes != "tier one" {
		t.Fatalf("show = %+v", got)
	}

	code, out = captureStdout(t, func() int { return run([]string{"cluster", "show", "nope", "--endpoint", ep}) })
	if code != 1 {
		t.Fatalf("unknown cluster exit = %d, out = %s", code, out)
	}
	if !strings.Contains(out, `"code":"usage"`) || !strings.Contains(out, `unknown cluster \"nope\"`) {
		t.Fatalf("unknown cluster = %s", out)
	}
}

// cluster monitor reads one OpHealth per member, prints the matrix in member
// order, and exits 0 even when some members failed: the failures are error rows
// and ok is false.
func TestClusterMonitorMatrix(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2", "ghost"}}}
	ep, requests := clusterDaemon(t, clusters, func(host string) proto.Response {
		switch host {
		case "web1":
			return monitorSnapshot("web1", 12.5, 40, 55, 0.35)
		case "web2":
			return monitorSnapshot("web2", 99, 50, 60, 4,
				health.Alert{Kind: health.AlertMemory, Severity: health.SeverityCritical, Message: "out of memory"})
		}
		return proto.Response{OK: false, Action: proto.OpHealth, Host: host,
			Error: &proto.Error{Code: proto.ErrUnknownHost, Message: "unknown host " + host}}
	})
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "monitor", "web", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d (a partial failure is still a matrix), out = %s", code, out)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.OK {
		t.Fatalf("ok must be false when a row is an error: %s", out)
	}
	if got.Cluster != "web" || got.Count != 3 || len(got.Matrix) != 3 {
		t.Fatalf("answer = %+v", got)
	}
	if _, err := time.Parse(time.RFC3339, got.TS); err != nil {
		t.Fatalf("ts %q is not RFC3339: %v", got.TS, err)
	}
	// The rows keep the member order and carry the matrix values.
	wantHosts := []string{"web1", "web2", "ghost"}
	wantStatus := []string{health.ClusterOK, health.ClusterAlert, health.ClusterError}
	for i, row := range got.Matrix {
		if row.Host != wantHosts[i] || row.Status != wantStatus[i] {
			t.Fatalf("row %d = %+v, want host %q status %q", i, row, wantHosts[i], wantStatus[i])
		}
	}
	if got.Matrix[0].CPUPct != 12.5 || got.Matrix[0].MemPct != 40 || got.Matrix[0].DiskPct != 55 || got.Matrix[0].Load1 != 0.35 {
		t.Fatalf("web1 metrics = %+v", got.Matrix[0])
	}
	if got.Matrix[1].Severity != health.SeverityCritical || got.Matrix[1].Alerts != 1 {
		t.Fatalf("web2 alerts = %+v", got.Matrix[1])
	}
	if got.Matrix[2].Error != "unknown host ghost" || got.Matrix[2].CPUPct != 0 {
		t.Fatalf("ghost row = %+v", got.Matrix[2])
	}

	// One OpHosts to resolve the members, then one OpHealth per member, all
	// tagged cli / cluster_monitor.
	reqs := requests()
	if len(reqs) != 4 {
		t.Fatalf("requests = %d, want 1 OpHosts + 3 OpHealth: %+v", len(reqs), reqs)
	}
	seen := map[string]bool{"web1": false, "web2": false, "ghost": false}
	for _, r := range reqs {
		if r.Source != proto.SourceCLI {
			t.Fatalf("request source = %q, want cli", r.Source)
		}
		if r.Op == proto.OpHosts {
			continue
		}
		if r.Op != proto.OpHealth || r.Tool != "cluster_monitor" {
			t.Fatalf("request = %+v, want OpHealth/cluster_monitor", r)
		}
		if _, ok := seen[r.Host]; !ok {
			t.Fatalf("unexpected health host %q", r.Host)
		}
		seen[r.Host] = true
	}
	for host, got := range seen {
		if !got {
			t.Fatalf("no OpHealth request for member %q: %+v", host, reqs)
		}
	}
}

// Every member healthy: ok is true and the matrix carries the metrics.
func TestClusterMonitorAllOK(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2"}}}
	ep, _ := clusterDaemon(t, clusters, func(host string) proto.Response {
		return monitorSnapshot(host, 10, 20, 30, 0.5)
	})
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "monitor", "web", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Count != 2 || got.Matrix[0].Status != health.ClusterOK || got.Matrix[1].Status != health.ClusterOK {
		t.Fatalf("answer = %+v", got)
	}
}

// An OpHealth answer with no snapshot is a failed member too (a readable
// message rather than an empty row), and the answer is still exit 0.
func TestClusterMonitorNoSnapshotIsAnErrorRow(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}}
	ep, _ := clusterDaemon(t, clusters, func(host string) proto.Response {
		return proto.Response{OK: true, Action: proto.OpHealth, Host: host}
	})
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "monitor", "web", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.OK || len(got.Matrix) != 1 || got.Matrix[0].Status != health.ClusterError || got.Matrix[0].Error == "" {
		t.Fatalf("answer = %+v", got)
	}
	if !strings.Contains(got.Matrix[0].Error, "no health snapshot") {
		t.Fatalf("message = %q, want a readable one", got.Matrix[0].Error)
	}
}

// An empty cluster is a valid cluster: ok, count 0, an empty matrix, exit 0,
// and no OpHealth is sent.
func TestClusterMonitorEmptyCluster(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "empty", Members: []string{}}}
	ep, requests := clusterDaemon(t, clusters, func(host string) proto.Response {
		t.Fatalf("an empty cluster must not read a host (got %q)", host)
		return proto.Response{}
	})
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "monitor", "empty", "--endpoint", ep}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Cluster != "empty" || got.Count != 0 || len(got.Matrix) != 0 {
		t.Fatalf("answer = %+v", got)
	}
	if !strings.Contains(out, `"matrix":[]`) || !strings.Contains(out, `"count":0`) {
		t.Fatalf("empty matrix = %s", out)
	}
	if reqs := requests(); len(reqs) != 1 || reqs[0].Op != proto.OpHosts {
		t.Fatalf("requests = %+v, want just the OpHosts", reqs)
	}
}

// An unknown cluster is a usage error with exit 1 — the matrix is never built
// from an empty member list by accident.
func TestClusterMonitorUnknownCluster(t *testing.T) {
	ep, _ := clusterDaemon(t, []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}}, nil)
	code, out := captureStdout(t, func() int { return run([]string{"cluster", "monitor", "nope", "--endpoint", ep}) })
	if code != 1 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.OK || got.Error == nil || got.Error.Code != "usage" || !strings.Contains(got.Error.Message, "unknown cluster") {
		t.Fatalf("answer = %+v", got)
	}
}

// The flag readers: concurrency defaults to 5, <=0 keeps the default, above 32
// clamps to 32; the timeout is 20s by default and anything outside 1..300 is
// refused.
func TestClusterFlagReaders(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 5}, {"0", 5}, {"-3", 5}, {"1", 1}, {"12", 12}, {"32", 32}, {"33", 32}, {"1000", 32},
	} {
		got, err := clusterConcurrency(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("clusterConcurrency(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
	if _, err := clusterConcurrency("abc"); err == nil {
		t.Error("clusterConcurrency(abc) should fail")
	}

	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"", 20 * time.Second}, {"1", time.Second}, {"20", 20 * time.Second}, {"300", 300 * time.Second},
	} {
		got, err := clusterTimeout(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("clusterTimeout(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"0", "-1", "301", "abc"} {
		if _, err := clusterTimeout(bad); err == nil {
			t.Errorf("clusterTimeout(%q) should fail", bad)
		}
	}

	// The bad values reach the command as usage errors with exit 1.
	ep, _ := clusterDaemon(t, []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}}, nil)
	for _, args := range [][]string{
		{"--timeout", "0"}, {"--timeout", "-1"}, {"--timeout", "301"}, {"--concurrency", "abc"},
	} {
		full := append([]string{"cluster", "monitor", "web"}, append(args, "--endpoint", ep)...)
		code, out := captureStdout(t, func() int { return run(full) })
		if code != 1 || !strings.Contains(out, `"code":"usage"`) {
			t.Fatalf("%v: exit=%d out=%s", args, code, out)
		}
	}
}

// --timeout is per host: one member that never answers turns into an error row
// while the rest of the matrix still comes back, and the command exits 0.
func TestClusterMonitorTimeoutIsPerHost(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for a one second timeout")
	}
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"slow", "fast"}}}
	ep, _ := clusterDaemon(t, clusters, func(host string) proto.Response {
		if host == "slow" {
			time.Sleep(1500 * time.Millisecond)
		}
		return monitorSnapshot(host, 10, 20, 30, 0.5)
	})
	start := time.Now()
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "monitor", "web", "--timeout", "1", "--concurrency", "2", "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if elapsed := time.Since(start); elapsed > 1400*time.Millisecond {
		t.Fatalf("the per-host timeout did not fire: took %v", elapsed)
	}
	var got monitorOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.OK || got.Count != 2 {
		t.Fatalf("answer = %+v", got)
	}
	if got.Matrix[0].Host != "slow" || got.Matrix[0].Status != health.ClusterError || got.Matrix[0].Error == "" {
		t.Fatalf("slow row = %+v", got.Matrix[0])
	}
	if got.Matrix[1].Host != "fast" || got.Matrix[1].Status != health.ClusterOK {
		t.Fatalf("fast row = %+v", got.Matrix[1])
	}
}

// --concurrency bounds how many hosts are read at once: with --concurrency 1
// and three members the daemon never sees two OpHealth requests at the same
// time; with the default (or a larger value) it does.
func TestClusterMonitorConcurrencyLimit(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"a", "b", "c"}}}
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	ep, _ := clusterAgent(t, func(req proto.Request) proto.Response {
		if req.Op == proto.OpHosts {
			return proto.Response{OK: true, Action: req.Op, Clusters: clusters}
		}
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return monitorSnapshot(req.Host, 1, 2, 3, 0.1)
	})
	peak := func() int {
		mu.Lock()
		defer mu.Unlock()
		return maxInFlight
	}
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "monitor", "web", "--concurrency", "1", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if got := peak(); got != 1 {
		t.Fatalf("with --concurrency 1 the agent saw %d health reads at once", got)
	}
	// The default 5 lets the three members run together.
	mu.Lock()
	maxInFlight = 0
	mu.Unlock()
	code, out = captureStdout(t, func() int {
		return run([]string{"cluster", "monitor", "web", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	if got := peak(); got < 2 {
		t.Fatalf("the default concurrency read the three members one by one (max in flight %d)", got)
	}
}

// --- cluster run -----------------------------------------------------------------

// runOut is the `cluster run` JSON: the batch report flattened plus cluster
// and task_id.
type runOut struct {
	Cluster        string   `json:"cluster"`
	TaskID         string   `json:"task_id"`
	OK             bool     `json:"ok"`
	Op             string   `json:"op"`
	Command        string   `json:"command"`
	BatchSize      int      `json:"batch_size"`
	PauseBetweenMs int64    `json:"pause_between_ms"`
	Targets        []string `json:"targets"`
	Results        []struct {
		Host      string `json:"host"`
		Status    string `json:"status"`
		Stdout    string `json:"stdout"`
		Stderr    string `json:"stderr"`
		ErrorCode string `json:"error_code"`
		Error     string `json:"error"`
		ExitCode  *int   `json:"exit_code"`
	} `json:"results"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// runDaemon is the fake agent of the run tests: OpHosts answers with the
// clusters, OpExec answers from execOf(host, command) and records the requests.
func runDaemon(t *testing.T, clusters []proto.ClusterInfo, execOf func(host, command string) proto.Response) (string, func() []proto.Request) {
	t.Helper()
	ep, requests := clusterAgent(t, func(req proto.Request) proto.Response {
		switch req.Op {
		case proto.OpHosts:
			return proto.Response{OK: true, Action: req.Op, Clusters: clusters}
		case proto.OpExec:
			return execOf(req.Host, strings.Join(req.Command, " "))
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host}
	})
	return ep.Addr, requests
}

// --cmd and --runbook are exclusive, both are required, and a bad flag value
// is a usage error with exit 1.
func TestClusterRunUsageErrors(t *testing.T) {
	ep, _ := runDaemon(t, []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}},
		func(string, string) proto.Response { return proto.Response{OK: true} })
	for _, tc := range [][]string{
		{"cluster", "run"},
		{"cluster", "run", "web", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--runbook", "rb", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--dry-run", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--batch-size", "-1", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--pause", "-1", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--pause", "soon", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--timeout", "0", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--concurrency", "abc", "--endpoint", ep},
		{"cluster", "run", "web", "--cmd", "id", "--bogus", "--endpoint", ep},
	} {
		code, out := captureStdout(t, func() int { return run(tc) })
		if code != 1 {
			t.Fatalf("%v: exit = %d, want 1; out = %s", tc, code, out)
		}
		var got runOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("%v: stdout is not one JSON object: %v (%q)", tc, err, out)
		}
		if got.OK || got.Error == nil || got.Error.Code != "usage" {
			t.Fatalf("%v: answer = %+v", tc, got)
		}
	}
}

// A command run on a cluster prints the batch matrix in member order, tags
// every request with the task id, and exits 3 when a host failed.
func TestClusterRunCommandMatrix(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2", "bad"}}}
	ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
		code0, code2 := 0, 2
		switch host {
		case "web1":
			return proto.Response{OK: true, Host: host, ExitCode: &code0, Stdout: "up 3 days\n"}
		case "web2":
			return proto.Response{OK: true, Host: host, ExitCode: &code2, Stderr: "boom\n"}
		}
		return proto.Response{OK: false, Host: host,
			Error: &proto.Error{Code: proto.ErrConnect, Message: "dial failed"}}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "run", "web", "--cmd", "uptime", "--concurrency", "1", "--endpoint", ep})
	})
	if code != proto.ExitRemote {
		t.Fatalf("exit = %d, want %d (a host failed); out = %s", code, proto.ExitRemote, out)
	}
	var got runOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.Cluster != "web" || got.TaskID == "" {
		t.Fatalf("answer = %+v", got)
	}
	// task_id = cluster-<name>-<YYYYMMDD-HHMMSS>
	if parts := strings.Split(got.TaskID, "-"); len(parts) != 4 || parts[0] != "cluster" || parts[1] != "web" || len(parts[2]) != 8 || len(parts[3]) != 6 {
		t.Fatalf("task_id = %q", got.TaskID)
	}
	if got.OK || got.Op != proto.OpExec || got.Command != "uptime" {
		t.Fatalf("answer = %+v", got)
	}
	if strings.Join(got.Targets, ",") != "web1,web2,bad" || len(got.Results) != 3 {
		t.Fatalf("targets/results = %v / %d", got.Targets, len(got.Results))
	}
	for i, want := range []string{"ok", "failed", "failed"} {
		if got.Results[i].Status != want {
			t.Fatalf("row %d = %+v, want %s", i, got.Results[i], want)
		}
	}
	if got.Results[1].ExitCode == nil || *got.Results[1].ExitCode != 2 || got.Results[1].Stderr != "boom\n" {
		t.Fatalf("web2 row = %+v", got.Results[1])
	}
	if got.Results[2].ErrorCode != proto.ErrConnect || got.Results[2].Error != "dial failed" {
		t.Fatalf("bad row = %+v", got.Results[2])
	}
	// Every exec request carries the task id and the cluster_run label.
	execs := 0
	for _, req := range requests() {
		if req.Op == proto.OpHosts {
			continue
		}
		execs++
		if req.Op != proto.OpExec || req.Source != proto.SourceCLI || req.Tool != "cluster_run" ||
			req.SessionID != got.TaskID || len(req.Command) != 1 || req.Command[0] != "uptime" {
			t.Fatalf("request = %+v", req)
		}
	}
	if execs != 3 {
		t.Fatalf("exec requests = %d, want 3", execs)
	}
}

// A clean run exits 0, and a run where every failure is a denial exits 5
// (ExitBlocked), the same reading `hufu-ssh run` has for a blocked runbook.
func TestClusterRunExitCodes(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2"}}}
	t.Run("all ok", func(t *testing.T) {
		ep, _ := runDaemon(t, clusters, func(host, command string) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: host, ExitCode: &code, Stdout: "ok\n"}
		})
		code, out := captureStdout(t, func() int {
			return run([]string{"cluster", "run", "web", "--cmd", "id", "--endpoint", ep})
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0; out = %s", code, out)
		}
		var got runOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
		}
		if !got.OK {
			t.Fatalf("answer = %+v", got)
		}
	})
	t.Run("every failure blocked", func(t *testing.T) {
		ep, _ := runDaemon(t, clusters, func(host, command string) proto.Response {
			return proto.Response{OK: false, Host: host,
				Error: &proto.Error{Code: proto.ErrBlocked, Message: "deny rule"}}
		})
		code, out := captureStdout(t, func() int {
			return run([]string{"cluster", "run", "web", "--cmd", "reboot", "--endpoint", ep})
		})
		if code != proto.ExitBlocked {
			t.Fatalf("exit = %d, want %d (blocked); out = %s", code, proto.ExitBlocked, out)
		}
		var got runOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
		}
		if got.OK || len(got.Results) != 2 || got.Results[0].ErrorCode != proto.ErrBlocked {
			t.Fatalf("answer = %+v", got)
		}
	})
	t.Run("a real failure beats a denied one", func(t *testing.T) {
		code0, code1 := 0, 1
		ep, _ := runDaemon(t, clusters, func(host, command string) proto.Response {
			if host == "web1" {
				return proto.Response{OK: false, Host: host,
					Error: &proto.Error{Code: proto.ErrBlocked, Message: "deny rule"}}
			}
			return proto.Response{OK: true, Host: host, ExitCode: &code1}
		})
		_ = code0
		code, out := captureStdout(t, func() int {
			return run([]string{"cluster", "run", "web", "--cmd", "false", "--endpoint", ep})
		})
		if code != proto.ExitRemote {
			t.Fatalf("exit = %d, want %d (a host ran and failed); out = %s", code, proto.ExitRemote, out)
		}
	})
}

// An unknown cluster is a usage error; an empty cluster runs nothing and exits
// 0 with an empty matrix (the same reading `cluster monitor` has).
func TestClusterRunUnknownAndEmptyCluster(t *testing.T) {
	clusters := []proto.ClusterInfo{
		{Name: "empty", Members: []string{}},
		{Name: "web", Members: []string{"web1"}},
	}
	ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
		t.Fatalf("no exec may be sent for an empty cluster (host %q)", host)
		return proto.Response{}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "run", "empty", "--cmd", "id", "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("empty cluster exit = %d, want 0; out = %s", code, out)
	}
	var got runOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Cluster != "empty" || len(got.Targets) != 0 || len(got.Results) != 0 {
		t.Fatalf("answer = %+v", got)
	}
	if !strings.Contains(out, `"targets":[]`) || !strings.Contains(out, `"results":[]`) {
		t.Fatalf("empty matrix = %s", out)
	}
	for _, req := range requests() {
		if req.Op == proto.OpExec {
			t.Fatalf("an empty cluster sent an exec: %+v", req)
		}
	}

	code, out = captureStdout(t, func() int {
		return run([]string{"cluster", "run", "nope", "--cmd", "id", "--endpoint", ep})
	})
	if code != 1 {
		t.Fatalf("unknown cluster exit = %d, want 1; out = %s", code, out)
	}
	var bad runOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &bad); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if bad.OK || bad.Error == nil || bad.Error.Code != "usage" || !strings.Contains(bad.Error.Message, "unknown cluster") {
		t.Fatalf("answer = %+v", bad)
	}
}

// --fail-fast leaves the later hosts skipped (not failed), and --batch-size
// with --pause rolls the waves and reports the settings in the matrix.
func TestClusterRunFailFastAndBatches(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"h1", "h2", "h3"}}}
	t.Run("fail-fast", func(t *testing.T) {
		ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
			code := 1
			return proto.Response{OK: true, Host: host, ExitCode: &code}
		})
		code, out := captureStdout(t, func() int {
			return run([]string{"cluster", "run", "web", "--cmd", "false", "--fail-fast", "--concurrency", "1", "--endpoint", ep})
		})
		if code != proto.ExitRemote {
			t.Fatalf("exit = %d, want %d; out = %s", code, proto.ExitRemote, out)
		}
		var got runOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
		}
		if len(got.Results) != 3 || got.Results[0].Status != "failed" {
			t.Fatalf("answer = %+v", got)
		}
		for _, row := range got.Results[1:] {
			if row.Status != "skipped" {
				t.Fatalf("row %+v should be skipped", row)
			}
		}
		execs := 0
		for _, req := range requests() {
			if req.Op == proto.OpExec {
				execs++
			}
		}
		if execs != 1 {
			t.Fatalf("exec requests = %d, want only the first host", execs)
		}
	})
	t.Run("batches and pause", func(t *testing.T) {
		ep, _ := runDaemon(t, clusters, func(host, command string) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: host, ExitCode: &code}
		})
		start := time.Now()
		code, out := captureStdout(t, func() int {
			return run([]string{"cluster", "run", "web", "--cmd", "id", "--batch-size", "2", "--pause", "0.12", "--endpoint", ep})
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0; out = %s", code, out)
		}
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("the pause between the two waves did not happen: %v", elapsed)
		}
		var got runOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
		}
		if got.BatchSize != 2 || got.PauseBetweenMs != 120 {
			t.Fatalf("batch settings = %d / %d ms", got.BatchSize, got.PauseBetweenMs)
		}
	})
}

// A runbook runs once per host through the cluster engine: the row is ok with
// the short summary, every request carries the per-host SessionID, and the
// report dir receives one file per host.
func TestClusterRunRunbook(t *testing.T) {
	rbPath := filepath.Join(t.TempDir(), "rb.json")
	content := `{"schema":1,"id":"m2run","steps":[{"name":"collect","facts":["os"]}]}`
	if err := os.WriteFile(rbPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2"}}}
	const golden = "## hufu-facts:os\nid=ubuntu\nversion_id=24.04\n## hufu-facts:end\n"
	ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
		if !strings.Contains(command, "hufu-facts") {
			t.Fatalf("unexpected runbook command on %s: %q", host, command)
		}
		code := 0
		return proto.Response{OK: true, Host: host, ExitCode: &code, Stdout: golden}
	})
	reportDir := t.TempDir()
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "run", "web", "--runbook", rbPath, "--dry-run", "--concurrency", "1", "--report-dir", reportDir, "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0; out = %s", code, out)
	}
	var got runOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || len(got.Results) != 2 {
		t.Fatalf("answer = %+v", got)
	}
	for i, host := range []string{"web1", "web2"} {
		row := got.Results[i]
		if row.Host != host || row.Status != "ok" || !strings.Contains(row.Stdout, "结果：ok") || !strings.Contains(row.Stdout, "#1 collect ok") {
			t.Fatalf("row %d = %+v", i, row)
		}
	}
	for _, req := range requests() {
		if req.Op == proto.OpHosts {
			continue
		}
		if req.Op != proto.OpExec || req.Source != proto.SourceCLI || req.SessionID != got.TaskID+"-"+req.Host {
			t.Fatalf("request = %+v", req)
		}
	}
	entries, err := os.ReadDir(reportDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("report files = %d, want one per host", len(entries))
	}
}

// --timeout is both the client's per-host budget and the daemon's own Timeout
// on every request: the CLI default is 20 seconds, an explicit --timeout 7
// sends 7, and the row that runs past it is a timeout row.
func TestClusterRunTimeoutReachesTheDaemon(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"cluster", "run", "web", "--cmd", "id", "--timeout", "7"}, 7},
		{[]string{"cluster", "run", "web", "--cmd", "id"}, 20},
	} {
		ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: host, ExitCode: &code}
		})
		full := append(append([]string{}, tc.args...), "--endpoint", ep)
		code, out := captureStdout(t, func() int { return run(full) })
		if code != 0 {
			t.Fatalf("%v: exit = %d; out = %s", tc.args, code, out)
		}
		found := false
		for _, req := range requests() {
			if req.Op != proto.OpExec {
				continue
			}
			found = true
			if req.Timeout != tc.want {
				t.Fatalf("%v: req.Timeout = %d, want %d", tc.args, req.Timeout, tc.want)
			}
		}
		if !found {
			t.Fatalf("%v: no exec request was sent", tc.args)
		}
	}
}

func TestClusterRunFlagReaders(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		bad  bool
	}{
		{"", 0, false}, {"0", 0, false}, {"4", 4, false}, {"-1", 0, true}, {"abc", 0, true},
	} {
		got, err := clusterBatchSize(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("clusterBatchSize(%q) should fail", tc.in)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("clusterBatchSize(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		in   string
		want time.Duration
		bad  bool
	}{
		{"", 0, false}, {"0", 0, false}, {"2", 2 * time.Second, false}, {"0.5", 500 * time.Millisecond, false},
		{"-1", 0, true}, {"soon", 0, true},
	} {
		got, err := clusterPause(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("clusterPause(%q) should fail", tc.in)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("clusterPause(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

// --- cluster diff ─────────────────────────────────────────────────────────

// diffOut is the `cluster diff` JSON: ok and cluster, then the DiffReport
// fields flattened beside them.
type diffOut struct {
	OK         bool                `json:"ok"`
	Cluster    string              `json:"cluster"`
	Hosts      []string            `json:"hosts"`
	Failed     map[string]string   `json:"failed"`
	Fields     []cluster.FieldDiff `json:"fields"`
	StartedAt  string              `json:"started_at"`
	DurationMs int64               `json:"duration_ms"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// cliFacts is one host's collector output for the diff tests.
func cliFacts(id, versionID, kernel, arch, sshd string) string {
	return fmt.Sprintf("%sos\nid=%s\nversion_id=%s\nkernel=%s\narch=%s\n%ssshd-ver\n%s\n%send\n",
		facts.Marker, id, versionID, kernel, arch, facts.Marker, sshd, facts.Marker)
}

// diffField returns the field row with that name from the CLI answer.
func diffField(t *testing.T, out diffOut, name string) cluster.FieldDiff {
	t.Helper()
	for _, f := range out.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no field %q in %+v", name, out.Fields)
	return cluster.FieldDiff{}
}

// cluster diff collects one facts snapshot per member, prints the five fields
// in a fixed order with each host's value, and exits 0: the comparison itself
// is the answer, even when a field differs.
func TestClusterDiffComparesFacts(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "web2", "web3"}}}
	ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
		code := 0
		if host == "web3" {
			return proto.Response{OK: true, Host: host, ExitCode: &code,
				Stdout: cliFacts("ubuntu", "24.04", "6.5", "x86_64", "OpenSSH_9.6p1")}
		}
		return proto.Response{OK: true, Host: host, ExitCode: &code,
			Stdout: cliFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "diff", "web", "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0; out = %s", code, out)
	}
	var got diffOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Cluster != "web" {
		t.Fatalf("answer = %+v", got)
	}
	if strings.Join(got.Hosts, ",") != "web1,web2,web3" {
		t.Fatalf("hosts = %v", got.Hosts)
	}
	if got.Failed != nil {
		t.Fatalf("failed = %+v, want omitted", got.Failed)
	}
	if got.StartedAt == "" {
		t.Fatalf("answer = %+v", got)
	}
	wantNames := []string{"os.id", "os.version_id", "os.kernel", "os.arch", "sshd.version"}
	if len(got.Fields) != len(wantNames) {
		t.Fatalf("fields = %+v", got.Fields)
	}
	for i, name := range wantNames {
		if got.Fields[i].Name != name {
			t.Fatalf("field %d = %q, want %q", i, got.Fields[i].Name, name)
		}
	}
	if f := diffField(t, got, "os.id"); !f.Same || f.Values["web3"] != "ubuntu" {
		t.Fatalf("os.id = %+v", f)
	}
	if f := diffField(t, got, "sshd.version"); !f.Same || f.Values["web1"] != "OpenSSH_9.6p1" {
		t.Fatalf("sshd.version = %+v", f)
	}
	if f := diffField(t, got, "os.kernel"); f.Same || f.Values["web1"] != "6.8" || f.Values["web3"] != "6.5" {
		t.Fatalf("os.kernel = %+v", f)
	}

	// One facts collection per member, tagged with the task id.
	execs := 0
	for _, req := range requests() {
		if req.Op != proto.OpExec {
			continue
		}
		execs++
		if req.Tool != "cluster_diff_facts" || req.Source != proto.SourceCLI ||
			len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
			t.Fatalf("request = %+v", req)
		}
		// session = cluster-web-<YYYYMMDD-HHMMSS>-<host>
		sid := req.SessionID
		if !strings.HasPrefix(sid, "cluster-web-") || !strings.HasSuffix(sid, "-"+req.Host) {
			t.Fatalf("session id = %q, want cluster-web-YYYYMMDD-HHMMSS-%s", sid, req.Host)
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(sid, "cluster-web-"), "-"+req.Host)
		if len(stamp) != 15 || stamp[8] != '-' {
			t.Fatalf("session id = %q, want a YYYYMMDD-HHMMSS stamp", sid)
		}
		for i, r := range stamp {
			if i != 8 && (r < '0' || r > '9') {
				t.Fatalf("session id = %q, want a YYYYMMDD-HHMMSS stamp", sid)
			}
		}
		if req.Timeout != 60 {
			t.Fatalf("default timeout = %d, want 60", req.Timeout)
		}
	}
	if execs != 3 {
		t.Fatalf("exec requests = %d, want 3", execs)
	}
}

// A member that cannot report is listed in failed and turns ok false, but the
// command still exits 0 — the reading `cluster monitor` has of an error row:
// ok reflects the failures, the exit code says the command answered.
func TestClusterDiffFailedMemberStillExitsZero(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1", "bad"}}}
	ep, _ := runDaemon(t, clusters, func(host, command string) proto.Response {
		if host == "bad" {
			return proto.Response{OK: false, Host: host,
				Error: &proto.Error{Code: proto.ErrConnect, Message: "dial failed"}}
		}
		code := 0
		return proto.Response{OK: true, Host: host, ExitCode: &code,
			Stdout: cliFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "diff", "web", "--concurrency", "1", "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (failures live in the answer); out = %s", code, out)
	}
	var got diffOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if got.OK {
		t.Fatalf("ok = true with a failed member: %+v", got)
	}
	if got.Failed["bad"] != "dial failed" || len(got.Failed) != 1 {
		t.Fatalf("failed = %+v", got.Failed)
	}
	if strings.Join(got.Hosts, ",") != "web1,bad" {
		t.Fatalf("hosts = %v", got.Hosts)
	}
	f := diffField(t, got, "os.id")
	if !f.Same || f.Values["web1"] != "ubuntu" || f.Values["bad"] != "" {
		t.Fatalf("os.id = %+v", f)
	}
}

// An empty cluster is ok with no hosts and the five field names; an unknown
// name and a bad flag are usage errors with exit 1.
func TestClusterDiffEmptyUnknownAndUsage(t *testing.T) {
	clusters := []proto.ClusterInfo{
		{Name: "empty"},
		{Name: "web", Members: []string{"web1"}},
	}
	ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
		t.Fatalf("nothing should be collected: %s %s", host, command)
		return proto.Response{}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"cluster", "diff", "empty", "--endpoint", ep})
	})
	if code != 0 {
		t.Fatalf("empty cluster exit = %d; out = %s", code, out)
	}
	var got diffOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || got.Hosts == nil || len(got.Hosts) != 0 {
		t.Fatalf("empty answer = %+v", got)
	}
	if !strings.Contains(out, `"hosts":[]`) || len(got.Fields) != 5 {
		t.Fatalf("empty answer = %s", out)
	}
	for _, f := range got.Fields {
		if f.Same || len(f.Values) != 0 {
			t.Fatalf("empty field = %+v", f)
		}
	}
	for _, req := range requests() {
		if req.Op == proto.OpExec {
			t.Fatalf("an empty cluster must not collect anything: %+v", req)
		}
	}

	code, out = captureStdout(t, func() int {
		return run([]string{"cluster", "diff", "nope", "--endpoint", ep})
	})
	if code != 1 || !strings.Contains(out, `"code":"usage"`) || !strings.Contains(out, `unknown cluster \"nope\"`) {
		t.Fatalf("unknown cluster: exit=%d out=%s", code, out)
	}

	for _, args := range [][]string{
		{"cluster", "diff"},
		{"cluster", "diff", "web", "--timeout", "0"},
		{"cluster", "diff", "web", "--timeout", "301"},
		{"cluster", "diff", "web", "--timeout", "abc"},
		{"cluster", "diff", "web", "--concurrency", "abc"},
		{"cluster", "diff", "web", "--bogus"},
	} {
		full := append(append([]string{}, args...), "--endpoint", ep)
		code, out := captureStdout(t, func() int { return run(full) })
		if code != 1 {
			t.Fatalf("%v: exit = %d, want 1; out = %s", args, code, out)
		}
		var bad diffOut
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &bad); err != nil {
			t.Fatalf("%v: stdout is not one JSON object: %v (%q)", args, err, out)
		}
		if bad.OK || bad.Error == nil || bad.Error.Code != "usage" {
			t.Fatalf("%v: answer = %+v", args, bad)
		}
	}
}

// --timeout is the per-host budget and travels to the daemon as the request
// Timeout: 60 seconds by default, an explicit --timeout 7 sends 7.
func TestClusterDiffTimeoutReachesTheDaemon(t *testing.T) {
	clusters := []proto.ClusterInfo{{Name: "web", Members: []string{"web1"}}}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"cluster", "diff", "web", "--timeout", "7"}, 7},
		{[]string{"cluster", "diff", "web"}, 60},
	} {
		ep, requests := runDaemon(t, clusters, func(host, command string) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: host, ExitCode: &code,
				Stdout: cliFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")}
		})
		full := append(append([]string{}, tc.args...), "--endpoint", ep)
		code, out := captureStdout(t, func() int { return run(full) })
		if code != 0 {
			t.Fatalf("%v: exit = %d; out = %s", tc.args, code, out)
		}
		found := false
		for _, req := range requests() {
			if req.Op != proto.OpExec {
				continue
			}
			found = true
			if req.Timeout != tc.want {
				t.Fatalf("%v: req.Timeout = %d, want %d", tc.args, req.Timeout, tc.want)
			}
		}
		if !found {
			t.Fatalf("%v: no exec request was sent", tc.args)
		}
	}
}
