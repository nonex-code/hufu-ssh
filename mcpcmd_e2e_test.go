package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// runMCPCmd drives cmdMCP in-process: input goes to its stdin and whatever it
// writes to stdout (the MCP protocol channel) comes back as the string.
func runMCPCmd(t *testing.T, args []string, input string) (int, string) {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() {
		os.Stdin, os.Stdout = origIn, origOut
		_ = inR.Close()
		_ = outR.Close()
	}()
	go func() {
		_, _ = io.WriteString(inW, input)
		_ = inW.Close()
	}()
	done := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(outR)
		done <- b
	}()
	code := cmdMCP(args)
	_ = outW.Close()
	return code, string(<-done)
}

// mcpReplyOf pulls the text body and isError flag out of one MCP reply line.
func mcpReplyOf(t *testing.T, out string) (string, bool) {
	t.Helper()
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &line); err != nil {
		t.Fatalf("reply is not JSON: %v (%q)", err, out)
	}
	if e, ok := line["error"]; ok {
		t.Fatalf("JSON-RPC error: %v", e)
	}
	result, _ := line["result"].(map[string]any)
	isErr, _ := result["isError"].(bool)
	var text string
	if content, ok := result["content"].([]any); ok {
		for _, ct := range content {
			if m, ok := ct.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					text = s
				}
			}
		}
	}
	return text, isErr
}

// End to end through cmdMCP itself: it must read HUFU_AI_PARTICIPATION from the
// environment before serving, so the same tools/call behaves per env state
// (allow runs dry_run=false with approvals; ask refuses it and allows the dry
// run; deny refuses both; unset and unknown stay at the default ask).
func TestMCPCmdReadsParticipationEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })

	rb := writeTestRunbook(t, `{"schema":1,"id":"aitest","steps":[`+
		`{"facts":["os"]},`+
		`{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)
	// One fake agent for the whole test (a Windows pipe cannot be re-created in
	// the same clock tick); each call's requests are counted from this recorder.
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		if len(req.Command) > 0 && strings.Contains(req.Command[0], "## hufu-facts:") {
			return okHandler(factsGolden)(req)
		}
		return okHandler("guard verdict\n")(req)
	})

	cases := []struct {
		name      string
		env       string
		dryRun    bool
		wantErr   bool
		wantInMsg string
	}{
		{"allow: real run executes", "allow", false, false, ""},
		{"ask: real run refused", "ask", false, true, "ask"},
		{"ask: dry run allowed", "ask", true, false, ""},
		{"deny: dry run refused", "deny", true, true, "deny"},
		{"unset: defaults to ask", "", false, true, "ask"},
		{"unknown value: ignored, stays ask", "sometimes", false, true, "ask"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := opstools.SetAIParticipation(""); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HUFU_AI_PARTICIPATION", c.env)
			args, _ := json.Marshal(map[string]any{"host": "web1", "runbook": rb, "dry_run": c.dryRun})
			call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"runbook_run","arguments":` + string(args) + `}}` + "\n"

			before := len(requests())
			code, out := runMCPCmd(t, []string{"--endpoint", ep.Addr}, call)
			if code != 0 {
				t.Fatalf("cmdMCP exit = %d, out = %q", code, out)
			}
			text, isErr := mcpReplyOf(t, out)
			if isErr != c.wantErr {
				t.Errorf("isError = %v, want %v (%s)", isErr, c.wantErr, text)
			}
			if c.wantInMsg != "" && !strings.Contains(text, c.wantInMsg) {
				t.Errorf("refusal does not explain the mode %q: %s", c.wantInMsg, text)
			}
			reqs := requests()[before:]
			if c.wantErr {
				if len(reqs) != 0 {
					t.Errorf("a refused call sent %d requests: %+v", len(reqs), reqs)
				}
				return
			}
			approvals := 0
			for _, r := range reqs {
				if r.RequireApproval {
					approvals++
				}
			}
			if !c.dryRun && approvals == 0 {
				t.Errorf("the real run asked for no approval: %+v", reqs)
			}
			if c.dryRun && approvals != 0 {
				t.Errorf("the dry run asked for approval: %+v", reqs)
			}
		})
	}
}
