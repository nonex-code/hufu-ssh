package daemon_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// TestBatchExecPartialFailureAndAudit runs a real batch through the scheduler:
// one reachable host and one unknown alias. Both outcomes must land in the
// matrix, and both requests must reach the audit trail.
func TestBatchExecPartialFailureAndAudit(t *testing.T) {
	h := newHarness(t)
	report, err := daemon.RunExec(context.Background(), []string{"local", "ghost"},
		daemon.BatchOptions{Concurrency: 2}, func(ctx context.Context, host string) proto.Response {
			return client.Call(ctx, h.ep, proto.Request{
				Op: proto.OpExec, Host: host, Command: []string{"echo", "hi"},
			})
		})
	if err != nil {
		t.Fatal(err)
	}
	if report.OK || len(report.Results) != 2 {
		t.Fatalf("report = %+v", report)
	}
	rows := map[string]daemon.BatchResult{}
	for _, row := range report.Results {
		rows[row.Host] = row
	}
	if rows["local"].Status != daemon.BatchOK || rows["local"].Summary() != "hello" {
		t.Fatalf("local row = %+v", rows["local"])
	}
	if rows["ghost"].Status != daemon.BatchFailed || rows["ghost"].ErrorCode != proto.ErrUnknownHost {
		t.Fatalf("ghost row = %+v", rows["ghost"])
	}

	b, err := os.ReadFile(h.cfg.Defaults.AuditLog)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	log := string(b)
	if n := strings.Count(log, `"op":"exec"`); n < 2 {
		t.Fatalf("expected one audit entry per host, got %d:\n%s", n, log)
	}
	for _, host := range []string{`"host":"local"`, `"host":"ghost"`} {
		if !strings.Contains(log, host) {
			t.Fatalf("audit log missing %s:\n%s", host, log)
		}
	}
}
