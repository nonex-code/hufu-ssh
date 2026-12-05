package mcp_test

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// F4.4.2: MCP traffic must be tagged source=mcp so it follows ai.policy instead
// of the human approval policy that client.Call falls back to.
func TestMCPToolsTagRequestsAsMCP(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code, Bytes: 1}
	})

	calls := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"h","command":"echo hi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ssh_upload","arguments":{"host":"h","local":"/tmp/a","remote":"/tmp/b"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ssh_download","arguments":{"host":"h","remote":"/tmp/a","local":"/tmp/b"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ssh_ping","arguments":{"host":"h"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ssh_list_hosts","arguments":{}}}`,
	}
	var input string
	for _, c := range calls {
		input += c + "\n"
	}
	run(t, mcp.Config{Endpoint: fa.ep}, input)

	if len(fa.requests) != len(calls) {
		t.Fatalf("forwarded %d requests, want %d", len(fa.requests), len(calls))
	}
	for i, req := range fa.requests {
		if req.Source != proto.SourceMCP {
			t.Fatalf("call %d sent source=%q, want %q (MCP traffic must follow ai.policy)", i, req.Source, proto.SourceMCP)
		}
		if req.SessionID == "" || req.Tool == "" {
			t.Fatalf("call %d missing audit labels: %+v", i, req)
		}
	}
}
