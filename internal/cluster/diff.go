package cluster

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// ToolDiffFacts labels the facts-collection request a cluster diff sends in
// the audit trail. A diff reads a host with one ordinary OpExec of
// facts.CollectCommand — the same round trip `hufu-ssh facts` and a runbook's
// facts step use — so the daemon's policy, approval gate and audit trail see a
// diff exactly like a hand-run collection; only the Tool name says it came
// from the cross-host comparison.
const ToolDiffFacts = "cluster_diff_facts"

// defaultDiffTimeout is the per-host facts budget when Options.Timeout is not
// set: five small fields over one round trip, so a minute is generous on a
// slow link while a hung host still cannot hold the comparison forever.
const defaultDiffTimeout = 60 * time.Second

// diffFields are the fact fields Diff compares across a cluster's hosts, in
// the order FieldDiff rows come back: the distribution, its version, the
// kernel and the architecture from /etc/os-release and uname, then the sshd
// banner version. The names are "<section>.<field>" over facts.Facts.
var diffFields = []string{"os.id", "os.version_id", "os.kernel", "os.arch", "sshd.version"}

// FieldDiff is one compared field across the hosts: the value each host
// reported, and whether they all agree.
//
// Same follows one rule: the hosts agree when the non-empty values they
// reported collapse to exactly one distinct value. Two consequences worth
// spelling out, because a caller renders Same as a check or a cross:
//
//   - Nobody reported the field (every value "") is Same=false: silence is not
//     agreement, and a diff that says "same" about a field no host answered
//     would be a false green.
//   - A host that answered nothing — it failed, or its snapshot had no such
//     field — writes "" in Values and contributes no value to the comparison,
//     so it neither makes nor breaks Same: the hosts that did answer are
//     compared among themselves, and the gap itself is carried by Values
//     ("" for that host), by Failed (why it did not answer) and by
//     DiffReport.OK.
type FieldDiff struct {
	Name   string            `json:"name"`
	Same   bool              `json:"same"`
	Values map[string]string `json:"values"` // host -> value ("" when the host reported nothing)
}

// DiffReport is the cross-host comparison of one cluster.
//
// Cluster is left empty by Diff (Options carries no cluster name); the caller
// — the CLI, the window, the MCP op — knows the name it asked about and sets
// it before printing. OK is true when no host failed to report, which is the
// same reading `cluster monitor` gives its matrix: a host that failed is
// listed in Failed and turns OK false, it does not abort the comparison.
type DiffReport struct {
	Cluster    string            `json:"cluster,omitempty"`
	Hosts      []string          `json:"hosts"`
	Failed     map[string]string `json:"failed,omitempty"` // host -> 错误消息
	Fields     []FieldDiff       `json:"fields"`
	OK         bool              `json:"ok"` // 没有失败主机
	StartedAt  string            `json:"started_at,omitempty"`
	DurationMs int64             `json:"duration_ms,omitempty"`
}

// diffFieldValue reads one compared field off a parsed snapshot. An unknown
// name reads as "" (the field list is fixed, so that is a programming error,
// not a host's answer).
func diffFieldValue(f facts.Facts, name string) string {
	switch name {
	case "os.id":
		return f.OS.ID
	case "os.version_id":
		return f.OS.VersionID
	case "os.kernel":
		return f.OS.Kernel
	case "os.arch":
		return f.OS.Arch
	case "sshd.version":
		return f.SSHd.Version
	}
	return ""
}

// Diff collects one facts snapshot per target and compares the five fields in
// diffFields across them.
//
// Every host is read with one OpExec of facts.CollectCommand, tagged with
// opts.Source, Tool ToolDiffFacts and the per-host session id
// "<opts.SessionID>-<host>" (opts.SessionID defaults to "cluster" when empty,
// the same convention Run uses for a runbook's per-host session). The
// scheduling is daemon.RunTasks, the runner `cluster run` and `exec --hosts`
// use: opts.Concurrency bounds how many hosts are read at once (0 keeps
// daemon.DefaultBatchConcurrency, 5), and the rows come back in target order.
//
// opts.Timeout is a per-host budget: it bounds this host's facts collection
// (the default is 60 seconds) and is written into the request's Timeout so the
// daemon stops the script at the same moment — a client context alone would
// leave the remote collection running (see requestTimeout). One host that
// fails, exits non-zero or runs past its budget lands in Failed and leaves the
// rest of the comparison intact; its value in every field is "".
//
// Diff leaves Cluster empty for the caller to fill. With no targets it sends
// nothing and returns Hosts: [], Fields: the five names with empty Values maps
// and OK: true — an empty cluster has no failed host.
func Diff(ctx context.Context, targets []string, call Call, opts Options) DiffReport {
	started := time.Now()

	budget := opts.Timeout
	if budget <= 0 {
		budget = defaultDiffTimeout
	}
	base := strings.TrimSpace(opts.SessionID)
	if base == "" {
		base = "cluster"
	}

	task := func(hctx context.Context, host string) daemon.BatchResult {
		hctx, cancel := context.WithTimeout(hctx, budget)
		defer cancel()
		resp := call(hctx, proto.Request{
			Op:        proto.OpExec,
			Host:      host,
			Source:    opts.Source,
			Tool:      ToolDiffFacts,
			SessionID: base + "-" + host,
			Command:   []string{facts.CollectCommand},
			Timeout:   requestTimeout(hctx),
		})
		row := daemon.BatchResult{Host: host, Status: daemon.BatchOK}
		switch {
		case resp.Error != nil:
			row.Status = daemon.BatchFailed
			row.ErrorCode = resp.Error.Code
			row.Error = resp.Error.Message
			if row.Error == "" {
				row.Error = resp.Error.Code
			}
		case resp.ExitCode != nil && *resp.ExitCode != 0:
			// The collector ran and failed (a shell without /etc/os-release
			// still exits 0, so a non-zero code is a real failure to report).
			row.Status = daemon.BatchFailed
			row.ErrorCode = proto.ErrRemote
			row.Error = fmt.Sprintf("the facts collector exited %d", *resp.ExitCode)
		case !resp.OK:
			row.Status = daemon.BatchFailed
			row.ErrorCode = proto.ErrRemote
			row.Error = "the facts collector failed"
		default:
			row.Stdout = resp.Stdout
		}
		if row.Status != daemon.BatchOK && hctx.Err() == context.DeadlineExceeded {
			// A budget that ran out is the readable reason, whoever noticed
			// first (our context, the transport or the daemon's own Timeout).
			row.ErrorCode = proto.ErrTimeout
			row.Error = fmt.Sprintf("timed out after %s", budget)
		}
		return row
	}

	batch, _ := daemon.RunTasks(ctx, targets, daemon.BatchOptions{Concurrency: opts.Concurrency}, task)

	hosts := batch.Targets
	if hosts == nil {
		hosts = []string{}
	}

	// Parse each answering host once: every field reads the same snapshot.
	now := time.Now()
	snaps := make(map[string]facts.Facts, len(hosts))
	failed := map[string]string{}
	for _, row := range batch.Results {
		if row.Status != daemon.BatchOK {
			msg := row.Error
			if msg == "" {
				msg = row.ErrorCode
			}
			if msg == "" {
				msg = string(row.Status)
			}
			failed[row.Host] = msg
			continue
		}
		snaps[row.Host] = facts.Parse(row.Stdout, now)
	}

	fields := make([]FieldDiff, 0, len(diffFields))
	for _, name := range diffFields {
		values := make(map[string]string, len(hosts))
		distinct := map[string]bool{}
		for _, host := range hosts {
			v := ""
			if snap, ok := snaps[host]; ok {
				v = diffFieldValue(snap, name)
			}
			values[host] = v
			if v != "" {
				distinct[v] = true
			}
		}
		fields = append(fields, FieldDiff{
			Name:   name,
			Same:   len(distinct) == 1,
			Values: values,
		})
	}

	out := DiffReport{
		Hosts:      hosts,
		Fields:     fields,
		OK:         len(failed) == 0,
		StartedAt:  started.UTC().Format(time.RFC3339Nano),
		DurationMs: time.Since(started).Milliseconds(),
	}
	if len(failed) > 0 {
		out.Failed = failed
	}
	return out
}
