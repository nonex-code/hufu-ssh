package opstools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

type miscTransport struct {
	reqs []proto.Request
}

func (m *miscTransport) deps() Deps {
	return Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			m.reqs = append(m.reqs, req)
			code := 0
			switch req.Op {
			case proto.OpMonitorPurge:
				return proto.Response{OK: true, Approval: "approved"}
			default:
				return proto.Response{OK: true, Stdout: "ok\n", ExitCode: &code, Bytes: 12}
			}
		},
		Source:    proto.SourceAI,
		SessionID: "test",
		RunPrefix: "ai",
	}
}

// monitor_purge is plan-first and gated; the real call is the daemon's own
// OpMonitorPurge carrying RequireApproval.
func TestMonitorPurgeOp(t *testing.T) {
	installParticipation(t, "ask")
	mt := &miscTransport{}
	d := mt.deps()
	ctx := context.Background()

	v := writeValue(t, WriteOp(ctx, d, "monitor_purge", json.RawMessage(`{"host":"prod"}`)))
	if v["dry_run"] != true || v["host"] != "prod" {
		t.Fatalf("dry monitor_purge = %v", v)
	}
	if len(mt.reqs) != 0 {
		t.Fatalf("a dry monitor_purge sent requests: %+v", mt.reqs)
	}
	if res := WriteOp(ctx, d, "monitor_purge", json.RawMessage(`{"host":"prod","confirm":true,"dry_run":false}`)); !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}
	if len(mt.reqs) != 0 {
		t.Fatalf("an ask refusal sent requests: %+v", mt.reqs)
	}

	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "monitor_purge", json.RawMessage(`{"host":"prod","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false {
		t.Fatalf("real monitor_purge = %v", v)
	}
	if len(mt.reqs) != 1 {
		t.Fatalf("real monitor_purge sent %d requests", len(mt.reqs))
	}
	req := mt.reqs[0]
	if req.Op != proto.OpMonitorPurge || !req.RequireApproval || req.Tool != "monitor_purge" || req.Source != proto.SourceAI {
		t.Fatalf("monitor purge request = %+v", req)
	}
}

// file_mkdir / file_rename build one shell-quoted command; the real run is an
// OpExec carrying RequireApproval.
func TestFileMkdirRenameOps(t *testing.T) {
	installParticipation(t, "ask")
	mt := &miscTransport{}
	d := mt.deps()
	ctx := context.Background()

	v := writeValue(t, WriteOp(ctx, d, "file_mkdir", json.RawMessage(`{"host":"prod","path":"/srv/new dir"}`)))
	if v["command"] != "mkdir -p -- '/srv/new dir'" || v["dry_run"] != true {
		t.Fatalf("dry file_mkdir = %v", v)
	}
	v = writeValue(t, WriteOp(ctx, d, "file_rename", json.RawMessage(`{"host":"prod","from":"/srv/a b","to":"/srv/c'd"}`)))
	if v["command"] != `mv -- '/srv/a b' '/srv/c'\''d'` {
		t.Fatalf("dry file_rename command = %v", v["command"])
	}
	if len(mt.reqs) != 0 {
		t.Fatalf("dry file ops sent requests: %+v", mt.reqs)
	}
	// An empty / newline path is refused before a command is built.
	for _, bad := range []string{
		`{"host":"prod","path":""}`,
		`{"host":"prod","path":"/srv/a\nb"}`,
	} {
		if res := WriteOp(ctx, d, "file_mkdir", json.RawMessage(bad)); !res.IsError {
			t.Errorf("bad path accepted: %s", bad)
		}
	}
	if res := WriteOp(ctx, d, "file_rename", json.RawMessage(`{"host":"prod","from":"/a","to":"/a"}`)); !res.IsError {
		t.Error("rename onto itself was accepted")
	}

	installParticipation(t, "allow")
	writeValue(t, WriteOp(ctx, d, "file_mkdir", json.RawMessage(`{"host":"prod","path":"/srv/x","confirm":true,"dry_run":false}`)))
	if len(mt.reqs) != 1 {
		t.Fatalf("real file_mkdir sent %d requests", len(mt.reqs))
	}
	req := mt.reqs[0]
	if req.Op != proto.OpExec || !req.RequireApproval || req.Tool != "file_mkdir" || len(req.Command) != 1 || req.Command[0] != "mkdir -p -- '/srv/x'" {
		t.Fatalf("file_mkdir request = %+v", req)
	}
}

// batch_upload plans without sending, and on the real run sends one OpUpload
// per target, each carrying RequireApproval and the batch session id.
func TestBatchUploadOp(t *testing.T) {
	installParticipation(t, "ask")
	mt := &miscTransport{}
	d := mt.deps()
	ctx := context.Background()

	v := writeValue(t, WriteOp(ctx, d, "batch_upload",
		json.RawMessage(`{"hosts":["web1","web2"],"local":"/tmp/app.tgz","remote":"/srv/app.tgz"}`)))
	if v["dry_run"] != true || v["local"] != "/tmp/app.tgz" {
		t.Fatalf("dry batch_upload = %v", v)
	}
	if len(mt.reqs) != 0 {
		t.Fatalf("a dry batch_upload sent requests: %+v", mt.reqs)
	}

	installParticipation(t, "allow")
	v = writeValue(t, WriteOp(ctx, d, "batch_upload",
		json.RawMessage(`{"hosts":["web1","web2"],"local":"/tmp/app.tgz","remote":"/srv/app.tgz","confirm":true,"dry_run":false}`)))
	if v["dry_run"] != false {
		t.Fatalf("real batch_upload = %v", v)
	}
	if len(mt.reqs) != 2 {
		t.Fatalf("real batch_upload sent %d requests, want 2", len(mt.reqs))
	}
	sid, _ := v["session_id"].(string)
	if !strings.HasPrefix(sid, "batch-adhoc-") {
		t.Fatalf("session_id = %q", sid)
	}
	for _, req := range mt.reqs {
		if req.Op != proto.OpUpload || !req.RequireApproval || req.Tool != "batch_upload" ||
			req.Source != proto.SourceAI || req.SessionID != sid || req.Remote != "/srv/app.tgz" {
			t.Fatalf("batch upload request = %+v", req)
		}
	}
}
