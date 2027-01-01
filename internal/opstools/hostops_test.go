package opstools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

type configTransport struct {
	reqs []proto.Request
}

func (c *configTransport) deps() Deps {
	return Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			c.reqs = append(c.reqs, req)
			return proto.Response{
				OK:       true,
				Host:     req.Host,
				Approval: "approved",
				Config:   &proto.ConfigEditResult{Action: req.Config.Action, Summary: "saved"},
			}
		},
		Source:    proto.SourceAI,
		SessionID: "test",
		RunPrefix: "ai",
	}
}

// The catalogue operations are plan-first, gated, and send exactly one
// OpConfigEdit carrying RequireApproval on the real run.
func TestHostCatalogueOps(t *testing.T) {
	installParticipation(t, "ask")
	ct := &configTransport{}
	d := ct.deps()
	ctx := context.Background()

	v := writeValue(t, WriteOp(ctx, d, "host_save",
		json.RawMessage(`{"alias":"web1","addr":"10.0.0.9","user":"deploy","auth_type":"key","key":"/k","group":"prod","notes":"n"}`)))
	if v["dry_run"] != true || v["alias"] != "web1" {
		t.Fatalf("dry host_save = %v", v)
	}
	if len(ct.reqs) != 0 {
		t.Fatalf("a dry host_save sent requests: %+v", ct.reqs)
	}

	// A new host needs addr and user; a literal password is refused before the gate.
	if res := WriteOp(ctx, d, "host_save", json.RawMessage(`{"alias":"x"}`)); !res.IsError {
		t.Fatal("host_save accepted a new host without addr/user")
	}
	if res := WriteOp(ctx, d, "host_save",
		json.RawMessage(`{"alias":"x","addr":"10.0.0.9","user":"u","auth_type":"password","password_ref":"hunter2"}`)); !res.IsError || !strings.Contains(res.ErrText, "env:") {
		t.Fatalf("literal password accepted: %+v", res)
	}

	// ask refuses the real edit and sends nothing.
	res := WriteOp(ctx, d, "host_save",
		json.RawMessage(`{"alias":"web1","addr":"10.0.0.9","user":"deploy","auth_type":"key","key":"/k","confirm":true,"dry_run":false}`))
	if !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}
	if len(ct.reqs) != 0 {
		t.Fatalf("an ask refusal sent requests: %+v", ct.reqs)
	}

	// allow: one OpConfigEdit with RequireApproval and the host in the audit
	// label; the daemon's summary and approval come back.
	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "host_save",
		json.RawMessage(`{"alias":"web1","addr":"10.0.0.9","user":"deploy","auth_type":"key","key":"/k","group":"prod","tags":["a","b"],"notes":"n","favorite":true,"confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false || v["summary"] != "saved" || v["approval"] != "approved" {
		t.Fatalf("real host_save = %v", v)
	}
	if len(ct.reqs) != 1 {
		t.Fatalf("real host_save sent %d requests", len(ct.reqs))
	}
	req := ct.reqs[0]
	if req.Op != proto.OpConfigEdit || !req.RequireApproval || req.Tool != "host_save" ||
		req.Source != proto.SourceAI || req.Host != "web1" || req.Config == nil ||
		req.Config.Action != proto.ConfigHostSave || req.Config.Host == nil ||
		req.Config.Host.AuthType != "key" || req.Config.Host.Notes == nil ||
		*req.Config.Host.Notes != "n" || req.Config.Host.Group == nil || *req.Config.Host.Group != "prod" {
		t.Fatalf("host_save request = %+v (config %+v)", req, req.Config)
	}

	// An edit names `from` (the existing alias) so the daemon leaves every
	// field the call does not carry alone.
	ct.reqs = nil
	writeValue(t, WriteOp(ctx, d, "host_save",
		json.RawMessage(`{"alias":"web1","from":"web1","notes":"changed","confirm":true,"dry_run":false}`)))
	if len(ct.reqs) != 1 || ct.reqs[0].Config.From != "web1" || ct.reqs[0].Config.Host.Addr != "" {
		t.Fatalf("edit request = %+v", ct.reqs)
	}

	// The other catalogue ops carry their own action and payload.
	ct.reqs = nil
	for _, tc := range []struct {
		op   string
		args string
		act  string
		host string
	}{
		{"host_delete", `{"alias":"web1","confirm":true,"dry_run":false}`, proto.ConfigHostDelete, "web1"},
		{"group_save", `{"name":"db","confirm":true,"dry_run":false}`, proto.ConfigGroupSave, "db"},
		{"group_save", `{"from":"db","name":"databases","confirm":true,"dry_run":false}`, proto.ConfigGroupSave, "databases"},
		{"group_delete", `{"name":"db","confirm":true,"dry_run":false}`, proto.ConfigGroupDelete, "db"},
		{"host_move_group", `{"alias":"web1","group":"db","confirm":true,"dry_run":false}`, proto.ConfigHostMoveGroup, "web1"},
		{"forward_save", `{"alias":"web1","kind":"local","listen":"127.0.0.1:8080","target":"10.0.0.5:80","confirm":true,"dry_run":false}`, proto.ConfigForwardSave, "web1"},
		{"forward_delete", `{"alias":"web1","listen":"127.0.0.1:8080","confirm":true,"dry_run":false}`, proto.ConfigForwardDelete, "web1"},
		{"cluster_save", `{"name":"prod","members":["a","b"],"confirm":true,"dry_run":false}`, proto.ConfigClusterSave, "prod"},
		{"cluster_delete", `{"name":"prod","confirm":true,"dry_run":false}`, proto.ConfigClusterDelete, "prod"},
	} {
		writeValue(t, WriteOp(ctx, d, tc.op, json.RawMessage(tc.args)))
		if len(ct.reqs) == 0 || ct.reqs[len(ct.reqs)-1].Config.Action != tc.act || ct.reqs[len(ct.reqs)-1].Host != tc.host {
			t.Fatalf("%s: request = %+v", tc.op, ct.reqs)
		}
	}

	// deny refuses even a dry run of a catalogue edit.
	installParticipation(t, "deny")
	if res := WriteOp(ctx, d, "host_delete", json.RawMessage(`{"alias":"web1"}`)); !res.IsError || !strings.Contains(res.ErrText, "deny") {
		t.Fatalf("deny refusal = %+v", res)
	}
}
