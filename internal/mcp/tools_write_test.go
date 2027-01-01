package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The changing operations that used to be AI-only are now in the hufu_op
// catalog, in the groups the test counts below expect (system / firewall /
// container / image / compose).
func TestWriteOpsInCatalog(t *testing.T) {
	s := New(Config{})

	text, isErr := callOpArgs(t, s, `{"op":"list","args":{"group":"system"}}`)
	if isErr {
		t.Fatalf("list system failed: %s", text)
	}
	var listed struct {
		Count int       `json:"count"`
		Ops   []opEntry `json:"ops"`
	}
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		t.Fatalf("list is not JSON: %v", err)
	}
	if listed.Count != 12 {
		t.Fatalf("system group has %d ops, want 12", listed.Count)
	}
	names := map[string]bool{}
	for _, e := range listed.Ops {
		names[e.Name] = true
	}
	for _, want := range []string{
		"ssh_service_start", "ssh_service_stop", "ssh_service_restart", "ssh_service_reload",
		"ssh_service_enable", "ssh_service_disable",
		"ssh_timer_start", "ssh_timer_stop", "ssh_timer_enable", "ssh_timer_disable", "ssh_timer_trigger",
		"ssh_crontab_write",
	} {
		if !names[want] {
			t.Errorf("system group is missing %q", want)
		}
	}

	for group, want := range map[string]int{"firewall": 1, "image": 8, "script": 5, "cluster": 6, "host": 5, "forward": 2, "completer": 4, "settings": 2, "ai": 2} {
		text, isErr := callOpArgs(t, s, `{"op":"list","args":{"group":"`+group+`"}}`)
		if isErr {
			t.Fatalf("list %s failed: %s", group, text)
		}
		var body struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal([]byte(text), &body); err != nil {
			t.Fatalf("list %s is not JSON: %v", group, err)
		}
		if body.Count != want {
			t.Errorf("group %q has %d ops, want %d", group, body.Count, want)
		}
	}

	// help returns the shared definition unchanged, schema included.
	text, isErr = callOpArgs(t, s, `{"op":"help","args":{"name":"ssh_firewall_write"}}`)
	if isErr {
		t.Fatalf("help ssh_firewall_write failed: %s", text)
	}
	var help struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"input_schema"`
	}
	if err := json.Unmarshal([]byte(text), &help); err != nil {
		t.Fatalf("help is not JSON: %v", err)
	}
	desc, schema, _ := opstools.WriteSpec("ssh_firewall_write")
	if help.Name != "ssh_firewall_write" || help.Description != desc {
		t.Fatalf("help returned a different definition: %+v", help)
	}
	props, _ := help.InputSchema["properties"].(map[string]any)
	wantProps, _ := schema["properties"].(map[string]any)
	if len(props) != len(wantProps) {
		t.Fatalf("help schema has %d properties, the shared spec has %d", len(props), len(wantProps))
	}
}

// Through hufu_op the shared write op is plan-first: a call without confirm
// answers the plan and sends nothing; a real run is refused under the default
// ask before any request goes out; under allow it goes out with RequireApproval.
func TestWriteOpViaHufuOpIsPlanFirstAndGated(t *testing.T) {
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
	if err := opstools.SetAIParticipation("ask"); err != nil {
		t.Fatalf("participation: %v", err)
	}

	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return mcpExecOK("ok\n")
	})
	s := New(Config{Endpoint: ep})

	text, isErr := callOpArgs(t, s, `{"op":"ssh_service_restart","args":{"host":"prod","unit":"nginx.service"}}`)
	if isErr {
		t.Fatalf("dry restart failed: %s", text)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("dry restart is not JSON: %v (%s)", err, text)
	}
	if out["dry_run"] != true || out["command"] != "systemctl restart 'nginx.service'" || out["tool"] != "ssh_service_restart" {
		t.Fatalf("dry restart = %v", out)
	}
	if len(requests()) != 0 {
		t.Fatalf("a dry run sent requests: %+v", requests())
	}

	// ask refuses the real run and sends nothing.
	text, isErr = callOpArgs(t, s, `{"op":"ssh_service_restart","args":{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}}`)
	if !isErr || !strings.Contains(text, "ask") {
		t.Fatalf("ask refusal = isErr %v: %s", isErr, text)
	}
	if len(requests()) != 0 {
		t.Fatalf("ask refusal sent requests: %+v", requests())
	}

	// allow: the real run goes out as an OpExec carrying RequireApproval, with
	// the MCP source label and the tool name in the audit trail.
	if err := opstools.SetAIParticipation("allow"); err != nil {
		t.Fatalf("participation: %v", err)
	}
	text, isErr = callOpArgs(t, s, `{"op":"ssh_service_restart","args":{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}}`)
	if isErr {
		t.Fatalf("real restart failed: %s", text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("real restart sent %d requests, want 1", len(reqs))
	}
	req := reqs[0]
	if !req.RequireApproval || req.Tool != "ssh_service_restart" || req.Source != proto.SourceMCP ||
		len(req.Command) != 1 || req.Command[0] != "systemctl restart 'nginx.service'" {
		t.Fatalf("real restart request = %+v", req)
	}
}
