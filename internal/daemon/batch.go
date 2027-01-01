package daemon

// Batch execution: one command on many hosts, with a bounded number of
// concurrent connections and a per-host result matrix.
//
// The runner itself (RunTasks, ExecTask, BatchOptions, BatchResult,
// BatchReport) now lives in internal/cluster, so internal/cluster can use it
// without importing the daemon package. Everything is re-exported here as an
// alias so the CLI, the window and the tests keep their exact call sites.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// DefaultBatchConcurrency is the number of hosts a batch touches at once.
const DefaultBatchConcurrency = cluster.DefaultBatchConcurrency

// ErrNoTargets means the selection resolved to nothing (an empty --hosts list,
// a tag nobody carries, or a group with no hosts). It is the same value
// cluster.RunTasks returns.
var ErrNoTargets = cluster.ErrNoTargets

// Batch target statuses, also printed in the result matrix.
const (
	BatchOK        = cluster.BatchOK
	BatchFailed    = cluster.BatchFailed
	BatchSkipped   = cluster.BatchSkipped
	BatchCancelled = cluster.BatchCancelled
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

// The runner's types and functions, re-exported as aliases.
type (
	BatchOptions    = cluster.BatchOptions
	BatchResult     = cluster.BatchResult
	BatchReport     = cluster.BatchReport
	BatchTask       = cluster.BatchTask
	ExecBatchCaller = cluster.ExecBatchCaller
)

// RunTasks is cluster.RunTasks (see there for the scheduling rules).
func RunTasks(ctx context.Context, targets []string, opts BatchOptions, task BatchTask) (BatchReport, error) {
	return cluster.RunTasks(ctx, targets, opts, task)
}

// ExecTask is cluster.ExecTask (see there for the response mapping).
func ExecTask(call ExecBatchCaller) BatchTask { return cluster.ExecTask(call) }

// RunExec is cluster.RunExec.
func RunExec(ctx context.Context, targets []string, opts BatchOptions, call ExecBatchCaller) (BatchReport, error) {
	return cluster.RunExec(ctx, targets, opts, call)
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
