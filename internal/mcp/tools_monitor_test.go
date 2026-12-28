package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestMonitorToolDefs(t *testing.T) {
	defs := monitorToolDefs()
	if len(defs) != 1 || defs[0].Name != "monitor_history" {
		t.Fatalf("defs = %+v", defs)
	}
	d := defs[0]
	// The acceptance wording the model must see: data exists only while
	// hufu-ssh runs and the host has a live session, so a gap is normal.
	if !strings.Contains(d.Description, "数据仅在 hufu-ssh 运行且该主机有活跃会话期间记录；空档是正常的") {
		t.Fatalf("description is missing the recording caveat: %q", d.Description)
	}
	schema, ok := d.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("schema = %T", d.InputSchema)
	}
	required, _ := schema["required"].([]string)
	if len(required) != 1 || required[0] != "host" {
		t.Fatalf("required = %v", required)
	}
	// The definitions still reach the client: in the flat list by name and in
	// the default surface through hufu_op's catalog (tools_op.go).
	names := map[string]bool{}
	for _, tool := range flatToolDefs() {
		names[tool.Name] = true
	}
	for _, want := range []string{"ssh_health", "ssh_sample", "monitor_history"} {
		if !names[want] {
			t.Fatalf("flatToolDefs is missing %q", want)
		}
	}
	catalog := map[string]string{}
	for _, e := range opDirectory() {
		catalog[e.Name] = e.Group
	}
	if catalog["ssh_health"] != "health" || catalog["ssh_sample"] != "health" {
		t.Fatalf("hufu_op catalog health group = %v", catalog)
	}
	if catalog["monitor_history"] != "monitor" {
		t.Fatalf("hufu_op catalog monitor group = %q, want monitor", catalog["monitor_history"])
	}
}

func TestCallMonitorTool(t *testing.T) {
	ts := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	hist := proto.MonitorHistory{
		Host: "prod", Range: "6h", From: ts, To: ts.Add(6 * time.Hour), StepS: 60,
		Series: []monitor.Series{{Field: "cpu", Points: []monitor.Point{{At: ts, Vals: map[string]float64{"cpu": 12.5}, N: 1}}}},
		Coverage: monitor.Coverage{
			First: ts, Last: ts.Add(time.Hour), Points: 10, Bytes: 2048,
			Gaps:  []monitor.Gap{{From: ts.Add(10 * time.Minute), To: ts.Add(20 * time.Minute)}},
			State: monitor.StateOK,
		},
		Points: 10,
	}
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Monitor: &hist}
	})
	s := New(Config{Endpoint: ep})

	content, rerr, handled := s.callMonitorTool(context.Background(), "monitor_history",
		json.RawMessage(`{"host":"prod","since":"6h","step":"1m"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	body, err := healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true {
		t.Fatalf("body = %v", body)
	}
	raw, err := json.Marshal(body["monitor"])
	if err != nil {
		t.Fatal(err)
	}
	var got monitor.History
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Host != "prod" || len(got.Series) != 1 || got.Coverage.State != monitor.StateOK {
		t.Fatalf("history = %+v", got)
	}
	if len(got.Series[0].Points) != 1 || got.Series[0].Points[0].Vals["cpu"] != 12.5 {
		t.Fatalf("series = %+v", got.Series[0])
	}

	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	req := reqs[0]
	if req.Op != proto.OpMonitorHistory || req.Host != "prod" || req.Tool != "monitor_history" || req.Source != proto.SourceMCP {
		t.Fatalf("request = %+v", req)
	}
	if req.StepS != 60 {
		t.Fatalf("step_s = %d", req.StepS)
	}
	// since 6h is resolved to seconds relative to now.
	if req.SinceS < time.Now().Add(-7*time.Hour).Unix() || req.SinceS > time.Now().Add(-5*time.Hour).Unix() {
		t.Fatalf("since_s = %d", req.SinceS)
	}
}

func TestCallMonitorToolDefaultsAndErrors(t *testing.T) {
	ep, requests := startHealthAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, Monitor: &proto.MonitorHistory{
			Host: req.Host, Range: req.Range, Coverage: monitor.Coverage{State: monitor.StateNotRunning},
		}}
	})
	s := New(Config{Endpoint: ep})
	content, rerr, handled := s.callMonitorTool(context.Background(), "monitor_history", json.RawMessage(`{"host":"prod"}`))
	if rerr != nil || !handled {
		t.Fatalf("handled=%v err=%+v", handled, rerr)
	}
	body, err := healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true {
		t.Fatalf("body = %v", body)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Range != "1h" {
		t.Fatalf("default range request = %+v", reqs)
	}

	if _, _, handled := s.callMonitorTool(context.Background(), "ssh_exec", json.RawMessage(`{}`)); handled {
		t.Fatal("another tool must not be handled here")
	}

	content, _, _ = s.callMonitorTool(context.Background(), "monitor_history", json.RawMessage(`{"host":"prod","step":"nope"}`))
	body, err = healthToolJSON(content)
	if err != nil {
		t.Fatal(err)
	}
	if body["ok"] != false {
		t.Fatalf("a bad step must fail: %v", body)
	}
}
