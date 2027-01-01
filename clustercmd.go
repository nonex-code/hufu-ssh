package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The cluster CLI:
//
//	hufu-ssh cluster ls [--endpoint ADDR]
//	hufu-ssh cluster show <name> [--endpoint ADDR]
//	hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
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
			"usage: hufu-ssh cluster ls|show|monitor ... [--endpoint ADDR]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls":
		return cmdClusterLs(rest)
	case "show":
		return cmdClusterShow(rest)
	case "monitor":
		return cmdClusterMonitor(rest)
	}
	return failResp(proto.OpHosts, proto.ErrUsage,
		fmt.Sprintf("unknown cluster subcommand %q (want ls, show or monitor)", sub))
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
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Duration(defaultClusterTimeoutS) * time.Second, nil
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
