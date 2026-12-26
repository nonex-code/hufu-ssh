package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// TestMCPCallableIsAnExternalHostTool pins the taxonomy for bridged tools: the
// Go adapter presents an MCP server's capability, so the tool is external and
// sourced from MCP, and invoking it may execute remotely and reach the network.
func TestMCPCallableIsAnExternalHostTool(t *testing.T) {
	meta := (&mcpCallable{}).Meta()
	if meta.Kind != extension.ToolKindExternal || meta.Source != extension.HostMCP {
		t.Fatalf("meta = %+v, want an external tool sourced from MCP", meta)
	}
	got := admission.NewEffectSet(meta.Effects...)
	want := admission.NewEffectSet(admission.EffectExec, admission.EffectNetwork)
	if got != want {
		t.Fatalf("effects = %v, want %v", meta.Effects, want.Effects())
	}
	if meta.Provided != admission.AllEffects() {
		t.Fatalf("Provided = %v, want the full set: the bridge has no sandbox to confirm", meta.Provided)
	}
}

func TestPipeClientInitializeListAndCall(t *testing.T) {
	toServerR, toServerW := io.Pipe()
	fromServerR, fromServerW := io.Pipe()
	defer toServerW.Close()
	defer fromServerW.Close()

	go func() {
		sc := bufio.NewScanner(toServerR)
		enc := json.NewEncoder(fromServerW)
		for sc.Scan() {
			var req rpcRequest
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": protocolVersion}})
			case "tools/list":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []map[string]any{{
					"name": "echo", "description": "echo", "inputSchema": map[string]any{"type": "object"},
				}}}})
			case "tools/call":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "hello"}}}})
			}
		}
	}()

	c := newPipeClient(toServerW, fromServerR)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools=%+v err=%v", tools, err)
	}
	out, err := c.Call(ctx, "echo", json.RawMessage(`{"x":1}`))
	if err != nil || out != "hello" {
		t.Fatalf("call=%q err=%v", out, err)
	}
}

type fakeClient struct {
	mu   sync.Mutex
	last string
}

func (f *fakeClient) Initialize(context.Context) error          { return nil }
func (f *fakeClient) ListTools(context.Context) ([]Tool, error) { return nil, nil }
func (f *fakeClient) Call(_ context.Context, name string, args json.RawMessage) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = name + ":" + string(args)
	return "ok", nil
}
func (f *fakeClient) Close() error { return nil }

func TestManagerPermissionAndAudit(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/audit.jsonl"
	m := NewManager(config.MCPConfig{MaxBytes: 10}, func(_, _ string) string { return "allow" }, nil)
	m.SetAuditPath(path)
	m.clients["srv"] = &fakeClient{}
	m.tools["srv"] = []Tool{{Name: "echo"}}
	m.order = []string{"srv"}

	out, err := m.Call(context.Background(), "srv", "echo", json.RawMessage(`{"x":1}`))
	if err != nil || out != "ok" {
		t.Fatalf("call=%q err=%v", out, err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), `"server":"srv"`) || !strings.Contains(string(b), `"tool":"echo"`) {
		t.Fatalf("audit = %s, %v", b, err)
	}

	m.perm = func(_, _ string) string { return "deny" }
	if _, err := m.Call(context.Background(), "srv", "echo", nil); err == nil {
		t.Fatal("deny was ignored")
	}
	m.perm = func(_, _ string) string { return "approval" }
	if _, err := m.Call(context.Background(), "srv", "echo", nil); err == nil {
		t.Fatal("approval without a UI was ignored")
	}
	m.approve = func(_, _ string, _ json.RawMessage) bool { return true }
	if _, err := m.Call(context.Background(), "srv", "echo", nil); err != nil {
		t.Fatalf("approved call failed: %v", err)
	}
	m.approve = func(_, _ string, _ json.RawMessage) bool { return false }
	if _, err := m.Call(context.Background(), "srv", "echo", nil); err == nil {
		t.Fatal("denied approval was ignored")
	}
}

func TestSplitNamespacedName(t *testing.T) {
	s, tool, ok := SplitName("jira.search")
	if !ok || s != "jira" || tool != "search" {
		t.Fatalf("got %q %q %v", s, tool, ok)
	}
	for _, bad := range []string{"", "jira", ".x", "x."} {
		if _, _, ok := SplitName(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestHTTPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": protocolVersion}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		default:
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "http-ok"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	c, err := newHTTP(config.MCPServer{URL: srv.URL, Timeout: config.Duration(5 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools=%+v err=%v", tools, err)
	}
	out, err := c.Call(ctx, "echo", nil)
	if err != nil || out != "http-ok" {
		t.Fatalf("call=%q err=%v", out, err)
	}
}

func TestManagerTruncatesAndBrokenServer(t *testing.T) {
	m := NewManager(config.MCPConfig{MaxBytes: 5}, nil, nil)
	m.clients["s"] = &longClient{}
	m.tools["s"] = []Tool{{Name: "x"}}
	m.order = []string{"s"}
	m.SetAuditPath(t.TempDir() + "/a.jsonl")
	out, err := m.Call(context.Background(), "s", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "12345\n…（结果已截断）" {
		t.Fatalf("out = %q", out)
	}

	ext := NewExtension(config.MCPConfig{Servers: []config.MCPServer{{Name: "bad", Enabled: true, Command: "definitely-not-a-real-command"}}}, nil, nil)
	if ext == nil || len(ext.Callables()) != 0 {
		t.Fatal("broken server should leave an empty extension")
	}
	_ = ext.Release()
}

type longClient struct{}

func (longClient) Initialize(context.Context) error          { return nil }
func (longClient) ListTools(context.Context) ([]Tool, error) { return nil, nil }
func (longClient) Call(context.Context, string, json.RawMessage) (string, error) {
	return "1234567890", nil
}
func (longClient) Close() error { return nil }

func TestResolveRefAndNamespaceCollision(t *testing.T) {
	t.Setenv("MY_TOKEN", "secret")
	if got, err := resolveRef("env:MY_TOKEN"); err != nil || got != "secret" {
		t.Fatalf("env = %q, %v", got, err)
	}
	if got, err := resolveRef("literal"); err != nil || got != "literal" {
		t.Fatalf("literal = %q, %v", got, err)
	}
	if NamespacedName("a", "tool") == NamespacedName("b", "tool") {
		t.Fatal("namespaced names collided")
	}
}
