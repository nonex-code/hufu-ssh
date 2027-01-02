package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// fakeCopilotLLM is a streaming OpenAI-compatible endpoint: the first call
// answers with a tool call to ssh_hosts, the call after the tool result
// answers with the reply text.
func fakeCopilotLLM(t *testing.T, reply string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sawTool := false
		for _, m := range body.Messages {
			if m.Role == "tool" {
				sawTool = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		var lines []string
		if !sawTool {
			lines = []string{
				`data: {"choices":[{"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ssh_hosts","arguments":"{}"}}]}}]}`,
				``,
				`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				``,
				`data: [DONE]`,
				``,
			}
		} else {
			lines = []string{
				`data: {"choices":[{"delta":{"role":"assistant","content":"` + reply + `"}}]}`,
				``,
				`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
				``,
				`data: [DONE]`,
				``,
			}
		}
		for _, l := range lines {
			fmt.Fprintln(w, l)
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// copilotTestEndpoint is an endpoint unique to this test process.
func copilotTestEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	if runtime.GOOS == "windows" {
		return ipc.FromAddr(`\.\pipe\hufu-ssh-copilot-test-` + unique)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// startCopilotServer boots a server whose config carries the given ai section
// and waits until its endpoint answers.
func startCopilotServer(t *testing.T, aiSection string) (*Server, ipc.Endpoint, string) {
	t.Helper()
	dir := t.TempDir()
	cfgJSON := `{"hosts":{"web1":{"user":"root","addr":"10.0.0.5:22","auth":{"type":"key","key":"/tmp/id"}}}, "ai":{` + aiSection + `}}`
	cfg, err := config.Parse([]byte(cfgJSON), dir)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ep := copilotTestEndpoint(t)
	auditPath := filepath.Join(dir, "audit.log")
	s, err := New(Options{
		Config:    cfg,
		Endpoint:  ep,
		VaultPath: filepath.Join(dir, "vault"),
		AuditPath: auditPath,
		Logger:    log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		s.Shutdown()
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		dctx, dcancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		conn, derr := ep.Dial(dctx)
		dcancel()
		if derr == nil {
			_ = conn.Close()
			return s, ep, dir
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server endpoint %s never came up", ep)
	return nil, ep, dir
}

// auditRowsOf reads the audit trail as generic objects.
func auditRowsOf(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// TestCopilotSendTurnWithTool is the whole point of W7-E: a turn whose model
// asks for a tool, the tool running against this server's own endpoint and
// landing in the audit trail as source=ai, the conversation stored 0600, and
// the model key nowhere in any output.
func TestCopilotSendTurnWithTool(t *testing.T) {
	const secretKey = "sk-secret-key-123"
	llm := fakeCopilotLLM(t, "all done")
	s, ep, dir := startCopilotServer(t, `"enabled":true,"endpoint":"`+llm.URL+`","api_key":"`+secretKey+`"`)

	resp := client.Call(context.Background(), ep, proto.Request{
		Op: proto.OpCopilotSend, Source: proto.SourceCLI, SessionID: "conv-test",
		Args: json.RawMessage(`{"text":"list the hosts"}`),
	})
	if !resp.OK || resp.Copilot == nil {
		t.Fatalf("copilot_send failed: %+v", resp.Error)
	}
	turn := resp.Copilot
	if !strings.HasPrefix(turn.ConversationID, "conv-") {
		t.Fatalf("conversation id = %q, want a server-minted conv- id", turn.ConversationID)
	}
	if !strings.Contains(turn.Reply, "all done") {
		t.Fatalf("reply = %q", turn.Reply)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "ssh_hosts" {
		t.Fatalf("tool calls = %+v, want one ssh_hosts", turn.ToolCalls)
	}
	if turn.ToolCalls[0].IsError || !strings.Contains(turn.ToolCalls[0].Result, "web1") {
		t.Fatalf("tool result = %+v, want the daemon's ok reply", turn.ToolCalls[0])
	}

	// The tool call went through the server's own path: it is audited with
	// source=ai and tool=ssh_hosts, and the turn itself with copilot_send.
	rows := auditRowsOf(t, filepath.Join(dir, "audit.log"))
	var sawTool, sawSend bool
	for _, r := range rows {
		if r["tool"] == "ssh_hosts" && r["source"] == proto.SourceAI {
			sawTool = true
		}
		if r["op"] == proto.OpCopilotSend {
			sawSend = true
		}
	}
	if !sawTool {
		t.Errorf("no audit row for the tool call with source=ai: %v", rows)
	}
	if !sawSend {
		t.Errorf("no audit row for copilot_send: %v", rows)
	}

	// The conversation is stored under <dataDir>/ai-sessions, 0600.
	path := filepath.Join(dir, "ai-sessions", turn.ConversationID+".json")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("conversation not stored: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("conversation file mode = %o, want 0600", fi.Mode().Perm())
	}
	if dfi, derr := os.Stat(filepath.Dir(path)); derr == nil && runtime.GOOS != "windows" {
		if dfi.Mode().Perm() != 0o700 {
			t.Errorf("ai-sessions dir mode = %o, want 0700", dfi.Mode().Perm())
		}
	}
	var stored copilotSession
	body, _ := os.ReadFile(path)
	if err := json.Unmarshal(body, &stored); err != nil {
		t.Fatalf("stored session unreadable: %v", err)
	}
	if stored.ID != turn.ConversationID || len(stored.Transcript) == 0 || len(stored.Messages) == 0 {
		t.Fatalf("stored session = id %q, %d transcript, %d messages", stored.ID, len(stored.Transcript), len(stored.Messages))
	}
	if stored.Messages[0].Role != "user" || stored.Messages[0].Text != "list the hosts" {
		t.Fatalf("stored digest = %+v", stored.Messages[0])
	}
	if _, err := os.Stat(filepath.Join(dir, "ai-sessions", "index.json")); err != nil {
		t.Errorf("history index not written: %v", err)
	}

	// The model key never leaves the vault: not in the audit trail, not in the
	// stored conversation, not in the reply.
	replyJSON, _ := json.Marshal(resp)
	for name, blob := range map[string][]byte{
		"reply":     replyJSON,
		"session":   body,
		"audit.log": mustRead(t, filepath.Join(dir, "audit.log")),
	} {
		if strings.Contains(string(blob), secretKey) {
			t.Errorf("%s carries the api key", name)
		}
	}
	_ = s
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

// TestCopilotSendContinuesConversation: a second turn with the conversation id
// resumes the stored transcript instead of starting over.
func TestCopilotSendContinuesConversation(t *testing.T) {
	llm := fakeCopilotLLM(t, "second reply")
	_, ep, dir := startCopilotServer(t, `"enabled":true,"endpoint":"`+llm.URL+`","api_key":"{{SECRET_tj5np2qc}}"`)

	first := client.Call(context.Background(), ep, proto.Request{
		Op: proto.OpCopilotSend, Source: proto.SourceCLI,
		Args: json.RawMessage(`{"text":"first question"}`),
	})
	if !first.OK || first.Copilot == nil {
		t.Fatalf("first turn failed: %+v", first.Error)
	}
	convID := first.Copilot.ConversationID
	path := filepath.Join(dir, "ai-sessions", convID+".json")
	var before copilotSession
	if err := json.Unmarshal(mustRead(t, path), &before); err != nil {
		t.Fatal(err)
	}

	second := client.Call(context.Background(), ep, proto.Request{
		Op: proto.OpCopilotSend, Source: proto.SourceCLI,
		Args: json.RawMessage(`{"conversation_id":"` + convID + `","text":"second question"}`),
	})
	if !second.OK || second.Copilot == nil {
		t.Fatalf("second turn failed: %+v", second.Error)
	}
	if second.Copilot.ConversationID != convID {
		t.Fatalf("conversation id changed: %q -> %q", convID, second.Copilot.ConversationID)
	}
	var after copilotSession
	if err := json.Unmarshal(mustRead(t, path), &after); err != nil {
		t.Fatal(err)
	}
	if len(after.Transcript) <= len(before.Transcript) {
		t.Fatalf("transcript did not grow: %d -> %d", len(before.Transcript), len(after.Transcript))
	}
	if !strings.Contains(second.Copilot.Reply, "second reply") {
		t.Fatalf("second reply = %q", second.Copilot.Reply)
	}
}

// TestCopilotSendHumanOnly: a machine device may not drive the Copilot loop —
// the capability table refuses it before the handler runs.
func TestCopilotSendHumanOnly(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"hosts":{}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{
		Config:    cfg,
		VaultPath: filepath.Join(dir, "vault"),
		AuditPath: filepath.Join(dir, "audit.log"),
		Logger:    log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	mcp := wire.DeviceIdentity{ID: "d-1", Kind: "mcp", Caps: []string{"read", "exec", "audit"}}
	if perr := s.muxGate(mcp, proto.OpCopilotSend); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("mcp device: %+v, want ErrBlocked", perr)
	}
	machineAI := wire.DeviceIdentity{ID: "d-2", Kind: "ai", Caps: []string{"read"}}
	if perr := s.muxGate(machineAI, proto.OpCopilotSend); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("ai device: %+v, want ErrBlocked", perr)
	}
	human := wire.DeviceIdentity{ID: "d-3", Kind: "desktop", Caps: []string{"read"}}
	if perr := s.muxGate(human, proto.OpCopilotSend); perr != nil {
		t.Fatalf("desktop: %+v, want allowed", perr)
	}
}

// TestCopilotSendErrors covers the refusals before any model call: missing or
// empty text, a conversation id that is not one, no model configured, and the
// Copilot switched off by ai.policy.participation.
func TestCopilotSendErrors(t *testing.T) {
	llm := fakeCopilotLLM(t, "ok")
	_, ep, _ := startCopilotServer(t, `"enabled":true,"endpoint":"`+llm.URL+`","api_key":"{{SECRET_7zz0e6jd}}"`)

	cases := []struct {
		name     string
		args     json.RawMessage
		wantCode string
	}{
		{"no args", nil, proto.ErrUsage},
		{"empty text", json.RawMessage(`{"text":"   "}`), proto.ErrUsage},
		{"bad conversation id", json.RawMessage(`{"text":"hi","conversation_id":"../escape"}`), proto.ErrUsage},
	}
	for _, c := range cases {
		resp := client.Call(context.Background(), ep, proto.Request{
			Op: proto.OpCopilotSend, Source: proto.SourceCLI, Args: c.args,
		})
		if resp.OK || resp.Error == nil || resp.Error.Code != c.wantCode {
			t.Errorf("%s: got ok=%v err=%+v, want %s", c.name, resp.OK, resp.Error, c.wantCode)
		}
	}

	_, epNoModel, _ := startCopilotServer(t, ``)
	resp := client.Call(context.Background(), epNoModel, proto.Request{
		Op: proto.OpCopilotSend, Source: proto.SourceCLI, Args: json.RawMessage(`{"text":"hi"}`),
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrConfig {
		t.Errorf("no model configured: got ok=%v err=%+v, want config", resp.OK, resp.Error)
	}

	_, epDeny, _ := startCopilotServer(t, `"enabled":true,"endpoint":"`+llm.URL+`","api_key":"{{SECRET_7zz0e6jd}}","policy":{"participation":"deny"}`)
	resp = client.Call(context.Background(), epDeny, proto.Request{
		Op: proto.OpCopilotSend, Source: proto.SourceCLI, Args: json.RawMessage(`{"text":"hi"}`),
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Errorf("participation deny: got ok=%v err=%+v, want blocked", resp.OK, resp.Error)
	}
}
