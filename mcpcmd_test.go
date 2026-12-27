package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// applyParticipationEnv is the MCP process's only way to learn the configured
// AI participation (it never opens the vault): HUFU_AI_PARTICIPATION is
// allow/ask/deny, case-insensitive; unset keeps the default ask and an unknown
// value is refused with a log line and leaves the installed mode alone.
func TestApplyParticipationEnv(t *testing.T) {
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
	reset := func() {
		if err := opstools.SetAIParticipation(""); err != nil {
			t.Fatalf("reset: %v", err)
		}
	}

	cases := []struct {
		raw  string
		want string
	}{
		{"allow", "allow"},
		{"ask", "ask"},
		{"deny", "deny"},
		{"ALLOW", "allow"},
		{"  deny  ", "deny"},
		{"Ask", "ask"},
		{"", "ask"},       // unset: the default stays
		{"always", "ask"}, // invalid: refused, default kept
		{"yes please", "ask"},
	}
	for _, c := range cases {
		reset()
		var logs []string
		got := applyParticipationEnv(c.raw, func(format string, args ...any) {
			logs = append(logs, format)
		})
		if got != c.want {
			t.Errorf("applyParticipationEnv(%q) = %q, want %q", c.raw, got, c.want)
		}
		if inForce := opstools.AIParticipation(); inForce != c.want {
			t.Errorf("applyParticipationEnv(%q): installed = %q, want %q", c.raw, inForce, c.want)
		}
		if c.raw == "always" && len(logs) == 0 {
			t.Error("an invalid HUFU_AI_PARTICIPATION was silently ignored")
		}
		if c.raw == "" && len(logs) != 0 {
			t.Errorf("unset HUFU_AI_PARTICIPATION logged %v, want nothing", logs)
		}
	}

	// An invalid value never replaces a valid one that is already installed.
	reset()
	applyParticipationEnv("allow", nil)
	if got := applyParticipationEnv("bogus", nil); got != "allow" {
		t.Fatalf("invalid value changed the installed mode to %q, want allow", got)
	}
	if got := opstools.AIParticipation(); got != "allow" {
		t.Fatalf("after invalid value: installed = %q, want allow", got)
	}
}

// mcpCallTool drives one tools/call through a fresh MCP server against ep and
// returns the text body and the isError flag.
func mcpCallTool(t *testing.T, ep ipc.Endpoint, name string, args map[string]any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + string(raw) + `}}` + "\n"
	var out bytes.Buffer
	srv := mcp.New(mcp.Config{Endpoint: ep})
	if err := srv.Serve(context.Background(), strings.NewReader(call), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &line); err != nil {
		t.Fatalf("reply is not JSON: %v (%q)", err, out.String())
	}
	if e, ok := line["error"]; ok {
		t.Fatalf("JSON-RPC error: %v", e)
	}
	result, _ := line["result"].(map[string]any)
	isErr, _ := result["isError"].(bool)
	var text string
	if content, ok := result["content"].([]any); ok {
		for _, c := range content {
			if m, ok := c.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					text = s
				}
			}
		}
	}
	return text, isErr
}

// The MCP path under the env three-state: HUFU_AI_PARTICIPATION -> shared gate
// -> runbook_run. allow lets dry_run=false run (changing steps carry
// RequireApproval), ask refuses dry_run=false and allows the dry run, deny
// refuses both; unset stays at the default ask and an unknown value is ignored
// (so it behaves like ask). A refused call sends nothing to the host.
func TestMCPRunbookRunFollowsParticipationEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })

	rb := writeTestRunbook(t, `{"schema":1,"id":"aitest","steps":[`+
		`{"facts":["os"]},`+
		`{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)

	cases := []struct {
		name      string
		env       string
		dryRun    bool
		wantErr   bool
		wantInMsg string
	}{
		{"allow: real run executes", "allow", false, false, ""},
		{"allow: dry run executes", "allow", true, false, ""},
		{"ask: real run refused", "ask", false, true, "ask"},
		{"ask: dry run allowed", "ask", true, false, ""},
		{"deny: real run refused", "deny", false, true, "deny"},
		{"deny: dry run refused", "deny", true, true, "deny"},
		{"unset: defaults to ask (real run refused)", "", false, true, "ask"},
		{"unset: defaults to ask (dry run allowed)", "", true, false, ""},
		{"unknown value: behaves like ask (real run refused)", "sometimes", false, true, "ask"},
		{"unknown value: behaves like ask (dry run allowed)", "sometimes", true, false, ""},
	}
	// One fake agent answers every case: a Windows named pipe cannot be
	// re-created within the same clock tick, and the per-case request count is
	// taken from this recorder anyway.
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		if len(req.Command) > 0 && strings.Contains(req.Command[0], "## hufu-facts:") {
			return okHandler(factsGolden)(req)
		}
		return okHandler("guard verdict\n")(req)
	})

	for _, c := range cases {
		if err := opstools.SetAIParticipation(""); err != nil {
			t.Fatal(err)
		}
		applyParticipationEnv(c.env, nil)

		before := len(requests())
		text, isErr := mcpCallTool(t, ep, "runbook_run", map[string]any{
			"host": "web1", "runbook": rb, "dry_run": c.dryRun,
		})
		if isErr != c.wantErr {
			t.Errorf("%s: isError = %v, want %v (%s)", c.name, isErr, c.wantErr, text)
		}
		if c.wantInMsg != "" && !strings.Contains(text, c.wantInMsg) {
			t.Errorf("%s: refusal does not explain the mode %q: %s", c.name, c.wantInMsg, text)
		}
		reqs := requests()[before:]
		if c.wantErr {
			if len(reqs) != 0 {
				t.Errorf("%s: a refused call sent %d requests: %+v", c.name, len(reqs), reqs)
			}
			continue
		}
		// An executed call is tagged mcp; when it is the real run (dry_run=false
		// under allow) the changing step carries RequireApproval.
		approvals := 0
		for _, r := range reqs {
			if r.Source != proto.SourceMCP {
				t.Errorf("%s: request source = %q, want mcp", c.name, r.Source)
			}
			if r.RequireApproval {
				approvals++
			}
		}
		if !c.dryRun && approvals == 0 {
			t.Errorf("%s: the real run asked for no approval: %+v", c.name, reqs)
		}
		if c.dryRun && approvals != 0 {
			t.Errorf("%s: the dry run asked for approval: %+v", c.name, reqs)
		}
	}
}
