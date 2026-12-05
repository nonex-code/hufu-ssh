package daemon

import (
	"io"
	"log"
	"net"
	"path/filepath"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// F5.1.4: the audit labels must come from the real dispatch path, not from a
// test that fills proto.Request by hand. This drives Server.handle exactly as
// an IPC connection does.
func TestServerHandleWritesAuditLabels(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "audit.log")
	s, err := New(Options{
		Config:    cfg,
		VaultPath: filepath.Join(dir, "vault"),
		AuditPath: auditPath,
		Logger:    log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	cases := []struct {
		name string
		req  proto.Request
		want auditEntry
	}{
		{
			name: "ai tool call",
			req: proto.Request{
				Op: proto.OpExec, Host: "missing", Command: []string{"uptime"},
				Source: proto.SourceAI, Tool: "ssh_exec", SessionID: "chat-9",
			},
			want: auditEntry{Op: proto.OpExec, Actor: "ai", Source: proto.SourceAI,
				Tool: "ssh_exec", SessionID: "chat-9", Host: "missing", ErrorCode: proto.ErrUnknownHost},
		},
		{
			name: "mcp failure",
			req: proto.Request{
				Op: proto.OpPing, Host: "missing", Source: proto.SourceMCP, SessionID: "mcp-1",
			},
			want: auditEntry{Op: proto.OpPing, Actor: "ai", Source: proto.SourceMCP,
				Tool: "ssh_ping", SessionID: "mcp-1", Host: "missing", ErrorCode: proto.ErrUnknownHost},
		},
		{
			name: "gui human",
			req:  proto.Request{Op: proto.OpHosts, Source: proto.SourceGUI},
			want: auditEntry{Op: proto.OpHosts, Actor: "human", Source: proto.SourceGUI},
		},
		{
			name: "cli default",
			req:  proto.Request{Op: proto.OpHosts},
			want: auditEntry{Op: proto.OpHosts, Actor: "human", Source: proto.SourceCLI},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(readAuditEntries(t, auditPath))
			server, client := net.Pipe()
			_ = s.handle(server, tc.req)
			_ = server.Close()
			_ = client.Close()

			entries := readAuditEntries(t, auditPath)
			if len(entries) != before+1 {
				t.Fatalf("entries = %d, want %d", len(entries), before+1)
			}
			got := entries[len(entries)-1]
			if got.Op != tc.want.Op || got.Actor != tc.want.Actor || got.Source != tc.want.Source ||
				got.Tool != tc.want.Tool || got.SessionID != tc.want.SessionID || got.Host != tc.want.Host {
				t.Fatalf("entry = %+v, want %+v", got, tc.want)
			}
			if tc.want.ErrorCode != "" && got.ErrorCode != tc.want.ErrorCode {
				t.Fatalf("error_code = %q, want %q", got.ErrorCode, tc.want.ErrorCode)
			}
			if tc.want.ErrorCode != "" && got.OK {
				t.Fatalf("failed request audited as ok: %+v", got)
			}
		})
	}
}
