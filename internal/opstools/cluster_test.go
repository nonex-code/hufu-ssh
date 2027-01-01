package opstools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/cluster"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// clusterTransport answers the daemon ops the cluster operations send:
// OpHosts with one configured cluster, OpHealth with a plain snapshot per
// host, and OpExec with the facts fixture (so a diff sees two equal hosts).
type clusterTransport struct {
	reqs []proto.Request
}

func (c *clusterTransport) deps() Deps {
	return Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			c.reqs = append(c.reqs, req)
			code := 0
			switch req.Op {
			case proto.OpHosts:
				return proto.Response{OK: true, Clusters: []proto.ClusterInfo{{
					Name:    "prod",
					Members: []string{"web1", "web2"},
				}}}
			case proto.OpHealth:
				return proto.Response{OK: true, Health: &health.Snapshot{}}
			default:
				return proto.Response{OK: true, Stdout: opsFactsFixture, ExitCode: &code}
			}
		},
		Source:    proto.SourceAI,
		SessionID: "test",
		RunPrefix: "ai",
	}
}

func clusterValue(t *testing.T, res Result) map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.ErrText)
	}
	v, ok := res.Value.(map[string]any)
	if !ok {
		t.Fatalf("result value is %T, want map", res.Value)
	}
	return v
}

// cluster_list, cluster_monitor and cluster_diff read through ordinary daemon
// ops (OpHosts, OpHealth, OpExec) and change nothing.
func TestClusterReadOps(t *testing.T) {
	installParticipation(t, "ask")
	ft := &clusterTransport{}
	d := ft.deps()
	ctx := context.Background()

	v := clusterValue(t, WriteOp(ctx, d, "cluster_list", json.RawMessage(`{}`)))
	if v["count"] != 1 {
		t.Fatalf("cluster_list = %v", v)
	}
	cl := v["clusters"].([]proto.ClusterInfo)[0]
	if cl.Name != "prod" || len(cl.Members) != 2 {
		t.Fatalf("cluster = %+v", cl)
	}
	if res := WriteOp(ctx, d, "cluster_list", json.RawMessage(`{"name":"nope"}`)); !res.IsError {
		t.Fatal("cluster_list accepted an unknown cluster")
	}

	v = clusterValue(t, WriteOp(ctx, d, "cluster_monitor", json.RawMessage(`{"cluster":"prod"}`)))
	rows := v["rows"].([]health.ClusterRow)
	if len(rows) != 2 || rows[0].Host != "web1" || rows[0].Status != health.ClusterOK {
		t.Fatalf("cluster_monitor rows = %+v", rows)
	}

	v = clusterValue(t, WriteOp(ctx, d, "cluster_diff", json.RawMessage(`{"cluster":"prod"}`)))
	rep := v["report"].(cluster.DiffReport)
	if !rep.OK || len(rep.Hosts) != 2 || len(rep.Fields) == 0 {
		t.Fatalf("cluster_diff report = %+v", rep)
	}
	for _, f := range rep.Fields {
		if !f.Same {
			t.Fatalf("field %s should agree on identical fixtures: %+v", f.Name, f)
		}
	}
	for _, req := range ft.reqs {
		if req.RequireApproval {
			t.Fatalf("a read-only cluster op asked for approval: %+v", req)
		}
	}
}

// cluster_run is plan-first and gated: a command dry run sends nothing, ask
// refuses the real run, allow sends one OpExec per host with RequireApproval
// and the cluster-<name>-<UTC> session id; a runbook dry run runs only its
// read-only guards.
func TestClusterRunPlanFirstAndGate(t *testing.T) {
	installParticipation(t, "ask")
	ft := &clusterTransport{}
	d := ft.deps()
	ctx := context.Background()

	// Dry run of a command: the plan lists the targets, nothing is sent.
	v := clusterValue(t, WriteOp(ctx, d, "cluster_run",
		json.RawMessage(`{"cluster":"prod","kind":"command","command":"uptime"}`)))
	if v["dry_run"] != true || v["command"] != "uptime" {
		t.Fatalf("dry cluster_run = %v", v)
	}
	hosts := v["hosts"].([]string)
	if len(hosts) != 2 || hosts[0] != "web1" {
		t.Fatalf("targets = %v", hosts)
	}
	if len(ft.reqs) != 1 || ft.reqs[0].Op != proto.OpHosts {
		t.Fatalf("a command dry run sent more than the cluster lookup: %+v", ft.reqs)
	}

	// ask refuses the real run and sends nothing beyond the lookup.
	ft.reqs = nil
	res := WriteOp(ctx, d, "cluster_run",
		json.RawMessage(`{"cluster":"prod","kind":"command","command":"uptime","confirm":true,"dry_run":false}`))
	if !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}
	if len(ft.reqs) != 0 {
		t.Fatalf("an ask refusal sent requests: %+v", ft.reqs)
	}

	// allow: one OpExec per host, RequireApproval, the cluster session id.
	installParticipation(t, "allow")
	v = clusterValue(t, WriteOp(ctx, d, "cluster_run",
		json.RawMessage(`{"cluster":"prod","kind":"command","command":"uptime","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false {
		t.Fatalf("real cluster_run = %v", v)
	}
	sid, _ := v["session_id"].(string)
	if !strings.HasPrefix(sid, "cluster-prod-") {
		t.Fatalf("session_id = %q, want cluster-prod-<UTC>", sid)
	}
	var execs []proto.Request
	for _, req := range ft.reqs {
		if req.Op == proto.OpExec {
			execs = append(execs, req)
		}
	}
	if len(execs) != 2 {
		t.Fatalf("real cluster_run sent %d execs, want 2: %+v", len(execs), ft.reqs)
	}
	for _, req := range execs {
		if !req.RequireApproval || req.Tool != "cluster_run" || req.SessionID != sid ||
			req.Source != proto.SourceAI || len(req.Command) != 1 || req.Command[0] != "uptime" {
			t.Fatalf("cluster exec request = %+v", req)
		}
	}

	// A runbook dry run runs the read-only guards on every host: no request
	// carries RequireApproval.
	ft.reqs = nil
	v = clusterValue(t, WriteOp(ctx, d, "cluster_run",
		json.RawMessage(`{"cluster":"prod","kind":"runbook","runbook":"ssh-hardening"}`)))
	if v["dry_run"] != true {
		t.Fatalf("runbook dry run = %v", v)
	}
	if len(ft.reqs) == 0 {
		t.Fatal("a runbook dry run sent no guard requests")
	}
	for _, req := range ft.reqs {
		if req.RequireApproval {
			t.Fatalf("a runbook dry run asked for approval: %+v", req)
		}
	}
	if _, ok := v["report"]; !ok {
		t.Fatalf("runbook dry run has no report: %v", v)
	}
}
