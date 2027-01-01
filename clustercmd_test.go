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
