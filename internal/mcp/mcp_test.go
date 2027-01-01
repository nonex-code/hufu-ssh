package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// --- a fake agent on the other end of the socket -----------------------------

// testEndpointSeq disambiguates the test endpoint names: two endpoints built
// within the same clock tick would collide on a Windows pipe name.
var testEndpointSeq atomic.Uint64

func testEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	unique := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), testEndpointSeq.Add(1))
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(`\\.\pipe\hufu-ssh-mcptest-` + unique)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

type fakeAgent struct {
	ep       ipc.Endpoint
	requests []proto.Request
}

func startFakeAgent(t *testing.T, handler func(proto.Request) proto.Response) *fakeAgent {
	t.Helper()
	fa := &fakeAgent{ep: testEndpoint(t)}
	ln, err := fa.ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var req proto.Request
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				fa.requests = append(fa.requests, req)
				_ = json.NewEncoder(c).Encode(handler(req))
			}(conn)
		}
	}()
	return fa
}

// run feeds input to the MCP server and returns the decoded output lines.
func run(t *testing.T, cfg mcp.Config, input string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	srv := mcp.New(cfg)
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad JSON line %q: %v", line, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func textOf(t *testing.T, resp map[string]any) string {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", resp)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("no content in %v", result)
	}
	first := content[0].(map[string]any)
	return first["text"].(string)
}

func isError(t *testing.T, resp map[string]any) bool {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", resp)
	}
	b, _ := result["isError"].(bool)
	return b
}

// --- protocol ----------------------------------------------------------------

func TestInitialize(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"x"}}}
`)
	if len(lines) != 1 {
		t.Fatalf("expected 1 response, got %d", len(lines))
	}
	result := lines[0]["result"].(map[string]any)
	if result["protocolVersion"] != "2025-03-26" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != "hufu-ssh" {
		t.Fatalf("serverInfo = %v", info)
	}
	caps := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("tools capability missing: %v", caps)
	}
}

func TestInitializeUnknownVersionFallsBack(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`+"\n")
	result := lines[0]["result"].(map[string]any)
	if result["protocolVersion"] == "1999-01-01" {
		t.Fatal("must not echo an unsupported protocol version")
	}
}

func TestNotificationsProduceNoOutput(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"ping"}
`)
	if len(lines) != 1 {
		t.Fatalf("expected only the ping reply, got %d lines", len(lines))
	}
	if lines[0]["id"].(float64) != 2 {
		t.Fatalf("unexpected reply %v", lines[0])
	}
}

func TestParseError(t *testing.T) {
	lines := run(t, mcp.Config{}, "{not json}\n")
	if len(lines) != 1 {
		t.Fatalf("expected one error, got %d", len(lines))
	}
	errObj := lines[0]["error"].(map[string]any)
	if errObj["code"].(float64) != -32700 {
		t.Fatalf("code = %v", errObj["code"])
	}
}

// The default tools/list is the five top-level tools of the 方案 B contract;
// the other 43 operations are in the hufu_op catalog (tools_op_test.go).
func TestToolsList(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	result := lines[0]["result"].(map[string]any)
	tools := result["tools"].([]any)
	want := map[string]bool{
		"ssh_hosts": false, "ssh_exec": false, "ssh_transfer": false,
		"ssh_ping": false, "hufu_op": false,
	}
	if len(tools) != len(want) {
		t.Fatalf("tools/list returned %d tools, want %d", len(tools), len(want))
	}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		if _, ok := want[name]; !ok {
			t.Fatalf("unexpected tool %q", name)
		}
		want[name] = true
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" {
			t.Fatalf("%s: bad schema %v", name, schema)
		}
		if tool["description"] == "" {
			t.Fatalf("%s: empty description", name)
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("missing tool %q", name)
		}
	}
}

// --flat-tools advertises the legacy flat list: 113 tools, ssh_upload and
// ssh_download separate and the other 108 top-level instead of hufu_op.
func TestToolsListFlat(t *testing.T) {
	lines := run(t, mcp.Config{FlatTools: true}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	tools := lines[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 113 {
		t.Fatalf("flat tools/list returned %d tools, want 113", len(tools))
	}
	names := map[string]bool{}
	for _, raw := range tools {
		name := raw.(map[string]any)["name"].(string)
		if names[name] {
			t.Fatalf("duplicate tool %q", name)
		}
		names[name] = true
	}
	for _, name := range []string{
		"ssh_hosts", "ssh_exec", "ssh_upload", "ssh_download", "ssh_ping",
		"ssh_health", "ssh_sample", "monitor_history",
		// Safe wrappers share the AI engine's registry (16 tools).
		"ssh_safe_rm", "ssh_safe_write", "ssh_safe_rsync",
		"ssh_safe_dd", "ssh_safe_mkfs", "ssh_safe_mount",
		"ssh_safe_chmod", "ssh_safe_chown", "ssh_safe_kill",
		"ssh_safe_service", "ssh_safe_firewall", "ssh_safe_system",
		"ssh_safe_account", "ssh_safe_package", "ssh_safe_cron",
		"ssh_safe_config_set",
		// Operations platform.
		"facts_get", "check_run",
		"runbook_list", "runbook_show", "runbook_run",
		// Containers: M1 read-only trio, M2 write tools and ssh_k8s_get.
		"ssh_container_list", "ssh_container_logs", "ssh_container_images",
		"ssh_container_start", "ssh_container_stop",
		"ssh_container_restart", "ssh_container_rm",
		"ssh_k8s_get", "ssh_k8s_logs", "ssh_k8s_describe",
		"ssh_k8s_scale", "ssh_k8s_rollout_restart", "ssh_k8s_delete",
		// docker-compose.
		"ssh_compose_ls", "ssh_compose_ps", "ssh_compose_logs",
		"ssh_compose_up", "ssh_compose_down", "ssh_compose_restart",
	} {
		if !names[name] {
			t.Fatalf("flat list is missing %q", name)
		}
	}
	for _, name := range []string{"ssh_transfer", "hufu_op"} {
		if names[name] {
			t.Fatalf("the flat list must not carry %q", name)
		}
	}
}

// --- tools -------------------------------------------------------------------

func TestExecForwardsToAgent(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{
			OK: true, Action: req.Op, Host: req.Host, ExitCode: &code,
			Stdout: "up 3 days\n", StdoutBytes: 11,
		}
	})

	call := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"prod","command":"uptime","elevate":true,"timeout_s":15}}}`
	lines := run(t, mcp.Config{Endpoint: fa.ep}, call+"\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 reply, got %d", len(lines))
	}
	if isError(t, lines[0]) {
		t.Fatalf("unexpected error: %v", lines[0])
	}

	text := textOf(t, lines[0])
	var body map[string]any
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("tool text is not JSON: %q", text)
	}
	if body["stdout"] != "up 3 days\n" {
		t.Fatalf("stdout = %v", body["stdout"])
	}

	if len(fa.requests) != 1 {
		t.Fatalf("expected 1 forwarded request, got %d", len(fa.requests))
	}
	got := fa.requests[0]
	if got.Op != proto.OpExec || got.Host != "prod" || got.Timeout != 15 || !got.Elevate {
		t.Fatalf("forwarded request = %+v", got)
	}
	if len(got.Command) != 1 || got.Command[0] != "uptime" {
		t.Fatalf("command = %v", got.Command)
	}
}

func TestExecRemoteFailureIsNotToolError(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		code := 2
		return proto.Response{OK: false, Host: req.Host, ExitCode: &code, Stderr: "nope\n"}
	})
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"h","command":"false"}}}`
	lines := run(t, mcp.Config{Endpoint: fa.ep}, call+"\n")
	if isError(t, lines[0]) {
		t.Fatal("a non-zero remote exit code must not be reported as a tool error")
	}
}

func TestPolicyDenialIsToolError(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK:    false,
			Host:  req.Host,
			Error: &proto.Error{Code: proto.ErrBlocked, Message: "deny rule"},
		}
	})
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"h","command":"reboot"}}}`
	lines := run(t, mcp.Config{Endpoint: fa.ep}, call+"\n")
	if !isError(t, lines[0]) {
		t.Fatal("policy denial must set isError")
	}
	if !strings.Contains(textOf(t, lines[0]), "blocked") {
		t.Fatalf("text = %q", textOf(t, lines[0]))
	}
}

func TestListHostsHidesAddressByDefault(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: true,
			Hosts: []proto.HostInfo{
				{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22", Auth: "key", Elevate: "sudo"},
			},
		}
	})

	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_hosts","arguments":{}}}`
	text := textOf(t, run(t, mcp.Config{Endpoint: fa.ep}, call+"\n")[0])
	if strings.Contains(text, "10.0.0.5") {
		t.Fatalf("address leaked by default: %s", text)
	}
	if !strings.Contains(text, `"elevate":"sudo"`) {
		t.Fatalf("elevate flag missing: %s", text)
	}

	text = textOf(t, run(t, mcp.Config{Endpoint: fa.ep, ExposeAddr: true}, call+"\n")[0])
	if !strings.Contains(text, "10.0.0.5") {
		t.Fatalf("--expose-addr did not include the address: %s", text)
	}
}

// ssh_transfer merges ssh_upload and ssh_download: direction picks the
// handler, and the arguments are forwarded untouched. This is the default
// surface; the flat surface is checked next to it.
func TestTransferForwardsBothDirections(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Bytes: 42, Sha256: "abc"}
	})

	lines := run(t, mcp.Config{Endpoint: fa.ep}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_transfer","arguments":{"host":"h","direction":"upload","local":"/tmp/a","remote":"/srv/a","mkdir":true,"verify":true}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ssh_transfer","arguments":{"host":"h","direction":"download","remote":"/var/log/x","local":"/tmp/x"}}}
`)
	if len(lines) != 2 {
		t.Fatalf("expected 2 replies, got %d", len(lines))
	}
	if isError(t, lines[0]) || isError(t, lines[1]) {
		t.Fatalf("unexpected error: %v", lines)
	}
	if fa.requests[0].Op != proto.OpUpload || !fa.requests[0].Mkdir || !fa.requests[0].Verify {
		t.Fatalf("upload request = %+v", fa.requests[0])
	}
	if fa.requests[0].Local != "/tmp/a" || fa.requests[0].Remote != "/srv/a" {
		t.Fatalf("upload paths = %q -> %q", fa.requests[0].Local, fa.requests[0].Remote)
	}
	if fa.requests[1].Op != proto.OpDownload || fa.requests[1].Remote != "/var/log/x" || fa.requests[1].Local != "/tmp/x" {
		t.Fatalf("download request = %+v", fa.requests[1])
	}

	// A missing or unknown direction is a usage error and reaches no agent.
	lines = run(t, mcp.Config{Endpoint: fa.ep}, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ssh_transfer","arguments":{"host":"h","local":"/tmp/a","remote":"/srv/a"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ssh_transfer","arguments":{"host":"h","direction":"sideways","local":"/tmp/a","remote":"/srv/a"}}}
`)
	for i, line := range lines {
		if !isError(t, line) {
			t.Fatalf("reply %d must be a usage error: %v", i, line)
		}
		if !strings.Contains(textOf(t, line), "direction") {
			t.Fatalf("reply %d does not mention direction: %s", i, textOf(t, line))
		}
	}
	if len(fa.requests) != 2 {
		t.Fatalf("a bad direction reached the agent: %+v", fa.requests)
	}
}

// The flat surface keeps ssh_upload and ssh_download as separate tools.
func TestFlatUploadAndDownloadForwardPaths(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, Bytes: 42, Sha256: "abc"}
	})

	lines := run(t, mcp.Config{Endpoint: fa.ep, FlatTools: true}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_upload","arguments":{"host":"h","local":"/tmp/a","remote":"/srv/a","mkdir":true,"verify":true}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ssh_download","arguments":{"host":"h","remote":"/var/log/x","local":"/tmp/x"}}}
`)
	if len(lines) != 2 {
		t.Fatalf("expected 2 replies, got %d", len(lines))
	}
	if fa.requests[0].Op != proto.OpUpload || !fa.requests[0].Mkdir || !fa.requests[0].Verify {
		t.Fatalf("upload request = %+v", fa.requests[0])
	}
	if fa.requests[1].Op != proto.OpDownload || fa.requests[1].Remote != "/var/log/x" {
		t.Fatalf("download request = %+v", fa.requests[1])
	}
}

func TestDaemonDownIsActionable(t *testing.T) {
	ep := testEndpoint(t) // nothing listening
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"h","command":"id"}}}`
	lines := run(t, mcp.Config{Endpoint: ep}, call+"\n")
	if !isError(t, lines[0]) {
		t.Fatal("expected a tool error")
	}
	text := textOf(t, lines[0])
	if !strings.Contains(text, "unlock") {
		t.Fatalf("message should tell the agent to ask the user: %q", text)
	}
}

func TestUnknownToolIsInvalidParams(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_reboot","arguments":{}}}`+"\n")
	if len(lines) != 1 || lines[0]["error"] == nil {
		t.Fatalf("expected a JSON-RPC error, got %v", lines)
	}
	errObj := lines[0]["error"].(map[string]any)
	if errObj["code"].(float64) != -32602 {
		t.Fatalf("code = %v", errObj["code"])
	}
}

func TestMissingArgumentsAreUsageErrors(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"h"}}}`+"\n")
	if !isError(t, lines[0]) {
		t.Fatal("expected isError for missing command")
	}
}

func TestListHostsIncludesTagsAndNotes(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{
			OK: true,
			Hosts: []proto.HostInfo{
				{Alias: "prod", User: "deploy", Auth: "key",
					Tags: []string{"env=prod", "role=web"}, Notes: "public gateway"},
				{Alias: "box", User: "u", Auth: "key"},
			},
		}
	})
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_hosts","arguments":{}}}`
	text := textOf(t, run(t, mcp.Config{Endpoint: fa.ep}, call+"\n")[0])
	if !strings.Contains(text, `"tags":["env=prod","role=web"]`) {
		t.Fatalf("tags missing from hosts output: %s", text)
	}
	if !strings.Contains(text, `"notes":"public gateway"`) {
		t.Fatalf("notes missing from hosts output: %s", text)
	}
}

// Transfer tool schemas must describe exactly what the handler forwards. Retry
// and resume are daemon behaviour (a verified-prefix resume and a bounded
// retry); proto.Request is a shared contract with no such fields, so declaring
// them as arguments would promise something the wire cannot carry.
func TestTransferToolSchemasMatchTheWire(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	tools := lines[0]["result"].(map[string]any)["tools"].([]any)
	want := map[string][]string{
		"ssh_transfer": {"host", "direction", "local", "remote", "mkdir", "mode", "verify"},
	}
	seen := 0
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		expected, ok := want[name]
		if !ok {
			continue
		}
		seen++
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if len(props) != len(expected) {
			t.Fatalf("%s declares %d properties, want %d: %v", name, len(props), len(expected), props)
		}
		for _, key := range expected {
			if _, ok := props[key]; !ok {
				t.Fatalf("%s is missing the %q argument: %v", name, key, props)
			}
		}
		for _, key := range []string{"resume", "retry"} {
			if _, ok := props[key]; ok {
				t.Fatalf("%s declares %q, which proto.Request cannot carry", name, key)
			}
		}
		if dir, _ := props["direction"].(map[string]any); dir["type"] != "string" {
			t.Fatalf("%s direction schema = %v", name, props["direction"])
		}
		if enum, _ := props["direction"].(map[string]any)["enum"].([]any); len(enum) != 2 || enum[0] != "upload" || enum[1] != "download" {
			t.Fatalf("%s direction enum = %v, want upload/download", name, props["direction"])
		}
		desc := strings.ToLower(tool["description"].(string))
		for _, phrase := range []string{"retr", "prefix"} {
			if !strings.Contains(desc, phrase) {
				t.Fatalf("%s description does not mention %q: %s", name, phrase, desc)
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("found %d transfer tools, want %d", seen, len(want))
	}

	// The flat surface still declares the two separate tools.
	lines = run(t, mcp.Config{FlatTools: true}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	tools = lines[0]["result"].(map[string]any)["tools"].([]any)
	flatWant := map[string][]string{
		"ssh_upload":   {"host", "local", "remote", "mkdir", "mode", "verify"},
		"ssh_download": {"host", "remote", "local", "mode", "verify"},
	}
	flatSeen := 0
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		expected, ok := flatWant[name]
		if !ok {
			if name == "ssh_transfer" {
				t.Fatal("the flat surface must not carry ssh_transfer")
			}
			continue
		}
		flatSeen++
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if len(props) != len(expected) {
			t.Fatalf("%s declares %d properties, want %d: %v", name, len(props), len(expected), props)
		}
		for _, key := range expected {
			if _, ok := props[key]; !ok {
				t.Fatalf("%s is missing the %q argument: %v", name, key, props)
			}
		}
	}
	if flatSeen != len(flatWant) {
		t.Fatalf("found %d flat transfer tools, want %d", flatSeen, len(flatWant))
	}
}
