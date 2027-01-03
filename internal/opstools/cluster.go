package opstools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// The cluster surface (服务器管理页的集群段) as shared operations, for both the
// AI copilot and the MCP hufu_op catalog:
//
//   - cluster_list    read-only: the configured clusters with their members
//                     resolved (the daemon resolves them on OpHosts);
//   - cluster_monitor read-only: the monitor matrix of one cluster, one
//                     OpHealth per member (the same read the window's matrix
//                     makes);
//   - cluster_diff    read-only: the cross-host facts comparison
//                     (internal/cluster.Diff) over one cluster or explicit
//                     hosts;
//   - cluster_run     changing: one command or one runbook over every target.
//                     Plan-first and gated like every other write op — a
//                     command is never sent on a dry run (only the plan comes
//                     back); a runbook dry run runs its read-only guards, the
//                     same way runbook_run does; the real run sets
//                     RequireApproval on every changing request.
//
// Every request is an ordinary proto op (OpHosts, OpHealth, OpExec) tagged
// with the caller's Source/SessionID/Tool, so policy, approval and the audit
// trail stay the daemon's single path. The cluster session id of a run is
// "cluster-<name>-<UTC>" as the brief requires.

// clusterFetchConcurrency is how many members cluster_monitor reads at once.
const clusterFetchConcurrency = 5

// clusterCatalogue asks the daemon for the host list, which carries the
// configured clusters with their members already resolved (OpHosts).
func clusterCatalogue(ctx context.Context, d Deps, tool string) ([]proto.ClusterInfo, Result, bool) {
	if err := ensure(ctx, d); err != nil {
		return nil, errorResult(proto.ErrUnlockRequired, err.Error()), false
	}
	resp := d.Call(ctx, proto.Request{
		Op:        proto.OpHosts,
		Source:    d.Source,
		Tool:      tool,
		SessionID: d.SessionID,
	})
	if resp.Error != nil {
		return nil, errorResult(resp.Error.Code, resp.Error.Message), false
	}
	return resp.Clusters, Result{}, true
}

// clusterTargets resolves a cluster name and/or an explicit host list into the
// run's targets: the cluster's members (resolved by the daemon) followed by
// the explicit hosts, de-duplicated in that order. An unknown cluster name is
// a usage error; no target at all is a usage error too.
func clusterTargets(ctx context.Context, d Deps, tool, clusterName string, hosts []string) ([]string, string, Result, bool) {
	var out []string
	seen := map[string]bool{}
	add := func(alias string) {
		alias = strings.TrimSpace(alias)
		if alias == "" || seen[alias] {
			return
		}
		seen[alias] = true
		out = append(out, alias)
	}
	name := strings.TrimSpace(clusterName)
	if name != "" {
		clusters, fail, ok := clusterCatalogue(ctx, d, tool)
		if !ok {
			return nil, "", fail, false
		}
		found := false
		for _, c := range clusters {
			if c.Name == name {
				found = true
				for _, m := range c.Members {
					add(m)
				}
				break
			}
		}
		if !found {
			return nil, "", errorResult(proto.ErrUsage, fmt.Sprintf("unknown cluster %q (call cluster_list for the configured clusters)", name)), false
		}
	}
	for _, h := range hosts {
		add(h)
	}
	if len(out) == 0 {
		return nil, "", errorResult(proto.ErrUsage, "cluster or hosts is required (cluster_list shows the configured clusters)"), false
	}
	label := name
	if label == "" {
		label = "adhoc"
	}
	return out, label, Result{}, true
}

// ── cluster_list ───────────────────────────────────────────────────────────

// clusterList answers cluster_list: every configured cluster with its resolved
// members. Read-only.
func clusterList(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Name string `json:"name"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	clusters, fail, ok := clusterCatalogue(ctx, d, "cluster_list")
	if !ok {
		return fail
	}
	want := strings.TrimSpace(a.Name)
	out := make([]proto.ClusterInfo, 0, len(clusters))
	for _, c := range clusters {
		if want != "" && c.Name != want {
			continue
		}
		out = append(out, c)
	}
	if want != "" && len(out) == 0 {
		return errorResult(proto.ErrUsage, fmt.Sprintf("unknown cluster %q (call cluster_list without a name for the configured clusters)", want))
	}
	return Result{Value: map[string]any{"ok": true, "count": len(out), "clusters": out}}
}

// ── cluster_monitor ────────────────────────────────────────────────────────

// clusterMonitor answers cluster_monitor: the monitor matrix of one cluster
// (or an explicit host list), one OpHealth read per member. Read-only: it
// starts nothing and changes nothing.
func clusterMonitor(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Cluster string   `json:"cluster"`
		Hosts   []string `json:"hosts"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	targets, label, fail, ok := clusterTargets(ctx, d, "cluster_monitor", a.Cluster, a.Hosts)
	if !ok {
		return fail
	}
	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	snaps := make(map[string]health.Snapshot, len(targets))
	errs := make(map[string]string)
	var mu sync.Mutex
	sem := make(chan struct{}, clusterFetchConcurrency)
	var wg sync.WaitGroup
	for _, host := range targets {
		host := host
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			resp := d.Call(ctx, proto.Request{
				Op:        proto.OpHealth,
				Host:      host,
				Source:    d.Source,
				Tool:      "cluster_monitor",
				SessionID: d.SessionID,
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case resp.Error != nil:
				errs[host] = resp.Error.Message
			case resp.Health == nil:
				errs[host] = fmt.Sprintf("no health answer for %s", host)
			default:
				snaps[host] = *resp.Health
			}
		}()
	}
	wg.Wait()
	rows := health.ClusterMatrix(targets, snaps, errs)
	failed := 0
	for _, r := range rows {
		if r.Status == health.ClusterError {
			failed++
		}
	}
	out := map[string]any{
		"ok":      true,
		"tool":    "cluster_monitor",
		"cluster": label,
		"hosts":   targets,
		"rows":    rows,
		"summary": map[string]any{"hosts": len(rows), "failed": failed},
	}
	if strings.TrimSpace(a.Cluster) == "" {
		delete(out, "cluster")
	}
	return Result{Value: out}
}

// ── cluster_diff ───────────────────────────────────────────────────────────

// clusterDiff answers cluster_diff: the cross-host facts comparison
// (internal/cluster.Diff) over one cluster or an explicit host list. Read-only:
// each member gets one facts collection (OpExec of facts.CollectCommand).
func clusterDiff(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Cluster     string   `json:"cluster"`
		Hosts       []string `json:"hosts"`
		TimeoutS    int      `json:"timeout_s"`
		Concurrency int      `json:"concurrency"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	targets, label, fail, ok := clusterTargets(ctx, d, "cluster_diff", a.Cluster, a.Hosts)
	if !ok {
		return fail
	}
	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	opts := cluster.Options{
		Source:      d.Source,
		SessionID:   "cluster-" + label,
		Concurrency: a.Concurrency,
		Timeout:     time.Duration(a.TimeoutS) * time.Second,
	}
	rep := cluster.Diff(ctx, targets, cluster.Call(d.Call), opts)
	rep.Cluster = ""
	if strings.TrimSpace(a.Cluster) != "" {
		rep.Cluster = strings.TrimSpace(a.Cluster)
	}
	out := map[string]any{
		"ok":     true,
		"tool":   "cluster_diff",
		"hosts":  targets,
		"report": rep,
	}
	if rep.Cluster != "" {
		out["cluster"] = rep.Cluster
	}
	return Result{Value: out}
}

// ── cluster_run ────────────────────────────────────────────────────────────

// clusterRun answers cluster_run: one command or one runbook over every target
// of a cluster (or an explicit host list).
//
// Plan-first: without confirm=true and dry_run=false nothing changes. A dry
// run of a command sends nothing at all — it answers the targets, the command
// and the plan; a dry run of a runbook runs the runbook's read-only guards on
// every host (Task.DryRun, exactly what runbook_run's dry run does) so the
// caller sees the verdicts. The real run sets RequireApproval on every
// changing request (cluster.Options.RequireApproval), so a human approves each
// host, and passes the AI participation gate first (the runbook's own ai
// declaration when the task is a runbook, else the global setting): deny
// refuses everything, ask refuses the real run, allow permits it.
func clusterRun(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Cluster     string   `json:"cluster"`
		Hosts       []string `json:"hosts"`
		Kind        string   `json:"kind"`
		Command     string   `json:"command"`
		Runbook     string   `json:"runbook"`
		DryRun      *bool    `json:"dry_run"`
		Confirm     bool     `json:"confirm"`
		TimeoutS    int      `json:"timeout_s"`
		Concurrency int      `json:"concurrency"`
		FailFast    bool     `json:"fail_fast"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	kind := strings.ToLower(strings.TrimSpace(a.Kind))
	if kind == "" {
		switch {
		case strings.TrimSpace(a.Command) != "":
			kind = cluster.KindCommand
		case strings.TrimSpace(a.Runbook) != "":
			kind = cluster.KindRunbook
		}
	}
	switch kind {
	case cluster.KindCommand:
		if strings.TrimSpace(a.Command) == "" {
			return Usage("command is required for kind=command")
		}
	case cluster.KindRunbook:
		if strings.TrimSpace(a.Runbook) == "" {
			return Usage("runbook is required for kind=runbook")
		}
	default:
		return Usage(fmt.Sprintf("unknown kind %q (want command or runbook)", a.Kind))
	}
	dry := a.DryRun == nil || *a.DryRun
	execute := a.Confirm && !dry

	// The participation gate: a runbook brings its own ai declaration (step
	// level overriding the runbook level, fused with the global setting), a
	// command follows the global setting.
	var (
		rb   runbook.Runbook
		mode = participationFor(d)
		what = "cluster_run"
	)
	if kind == cluster.KindRunbook {
		resolved, err := runbook.Resolve(a.Runbook)
		if err != nil {
			return errorResult(proto.ErrConfig, err.Error())
		}
		rb = resolved
		mode = runbook.AIMode(rb, participationFor(d))
		what = "cluster_run " + rb.ID
	}
	dec := DecideWrite(mode, execute, what)
	if !dec.Allowed {
		return Result{
			Value: map[string]any{
				"ok":   false,
				"tool": name,
				"ai": map[string]any{
					"mode":    dec.Mode,
					"global":  participationFor(d),
					"execute": execute,
				},
				"error": map[string]any{"code": dec.Code, "message": dec.Message},
			},
			IsError: true,
			ErrText: dec.Message,
		}
	}

	targets, label, fail, ok := clusterTargets(ctx, d, "cluster_run", a.Cluster, a.Hosts)
	if !ok {
		return fail
	}
	sid := fmt.Sprintf("cluster-%s-%s", label, time.Now().UTC().Format("20060102-150405"))
	extra := map[string]any{
		"cluster":    nil,
		"hosts":      targets,
		"kind":       kind,
		"session_id": sid,
	}
	if strings.TrimSpace(a.Cluster) != "" {
		extra["cluster"] = label
	}

	task := cluster.Task{Kind: kind}
	switch kind {
	case cluster.KindCommand:
		task.Command = a.Command
	case cluster.KindRunbook:
		task.Runbook = a.Runbook
		task.DryRun = !execute
	}

	if kind == cluster.KindCommand && !execute {
		// A command dry run is a plan: no request leaves this process.
		plan := []string{
			fmt.Sprintf("在 %d 台主机上执行命令：%s", len(targets), a.Command),
			"目标：" + strings.Join(targets, ", "),
		}
		out := map[string]any{
			"ok":      true,
			"tool":    name,
			"dry_run": true,
			"plan":    plan,
			"command": a.Command,
		}
		for k, v := range extra {
			if v != nil {
				out[k] = v
			}
		}
		out["approval_required"] = true
		out["note"] = writePlanNote
		return Result{Value: out}
	}

	if err := ensure(ctx, d); err != nil {
		return errorResult(proto.ErrUnlockRequired, err.Error())
	}
	opts := cluster.Options{
		Source:          d.Source,
		SessionID:       sid,
		Concurrency:     a.Concurrency,
		Timeout:         time.Duration(a.TimeoutS) * time.Second,
		FailFast:        a.FailFast,
		RequireApproval: execute,
	}
	report := cluster.Run(ctx, targets, task, cluster.Call(d.Call), opts)

	out := map[string]any{
		"ok":      report.OK,
		"tool":    name,
		"dry_run": !execute,
		"report":  report,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	if execute {
		out["approval_required"] = true
	} else {
		out["note"] = writePlanNote
	}
	return Result{Value: out}
}

// clusterOp runs the cluster operations.
func clusterOp(ctx context.Context, d Deps, name string, data []byte) Result {
	switch name {
	case "cluster_list":
		return clusterList(ctx, d, name, data)
	case "cluster_monitor":
		return clusterMonitor(ctx, d, name, data)
	case "cluster_diff":
		return clusterDiff(ctx, d, name, data)
	case "cluster_run":
		return clusterRun(ctx, d, name, data)
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// clusterSchema is the input schema of the four cluster operations.
func clusterSchema(name string) map[string]any {
	targetProps := func() map[string]any {
		return map[string]any{
			"cluster": map[string]any{"type": "string", "description": "集群名（来自 cluster_list）"},
			"hosts":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "额外的或显式的目标主机别名（与 cluster 可同时给，去重后按顺序执行）"},
		}
	}
	switch name {
	case "cluster_list":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "只看这一个集群（缺省全部）"},
			},
		}
	case "cluster_monitor":
		props := targetProps()
		return map[string]any{"type": "object", "properties": props}
	case "cluster_diff":
		props := targetProps()
		props["timeout_s"] = map[string]any{"type": "integer", "description": "每台主机的 facts 采集预算秒数（默认 60）"}
		props["concurrency"] = map[string]any{"type": "integer", "description": "同时读几台主机（默认 5）"}
		return map[string]any{"type": "object", "properties": props}
	case "cluster_run":
		props := targetProps()
		props["kind"] = map[string]any{"type": "string", "enum": []any{"command", "runbook"}, "description": "执行什么：command 一条命令 / runbook 一个流程（缺省按 command 或 runbook 字段判断）"}
		props["command"] = map[string]any{"type": "string", "description": "kind=command：要在每台主机上执行的 shell 命令行"}
		props["runbook"] = map[string]any{"type": "string", "description": "kind=runbook：runbook id 或路径（来自 runbook_list）"}
		props["timeout_s"] = map[string]any{"type": "integer", "description": "每台主机的预算秒数（0 = 不设）"}
		props["concurrency"] = map[string]any{"type": "integer", "description": "同时跑几台主机（默认 5）"}
		props["fail_fast"] = map[string]any{"type": "boolean", "description": "true 时第一台失败后不再调度新主机，默认 false"}
		props["confirm"] = confirmProp()
		props["dry_run"] = dryRunProp()
		return map[string]any{"type": "object", "properties": props}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
