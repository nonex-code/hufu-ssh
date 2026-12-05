package ai

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestExportMarkdownAndJSON(t *testing.T) {
	s := &Session{messages: []SessionMessage{
		{Role: "user", Text: "check disk", Done: true},
		{Role: "tool", ToolCalls: []SessionToolCall{{Name: "ssh_disk", Args: `{"host":"prod"}`, Result: "ok", Duration: 1200 * time.Millisecond}}},
		{Role: "ai", Text: "disk is fine", Done: true},
	}}
	md := string(s.ExportMarkdown("Disk check"))
	for _, want := range []string{"# Disk check", "## 用户", "ssh_disk", `{"host":"prod"}`, "1.2s", "disk is fine"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	b, err := s.ExportJSONBytes("Disk check")
	if err != nil {
		t.Fatal(err)
	}
	var doc ExportJSON
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Messages) != 3 || doc.Messages[1].ToolCalls[0].DurationMS != 1200 || !strings.Contains(string(b), "ssh_disk") {
		t.Fatalf("json = %s", b)
	}
}

func TestLastExecSummary(t *testing.T) {
	s := &Session{messages: []SessionMessage{
		{Role: "tool", ToolCalls: []SessionToolCall{{Name: "ssh_exec", Result: "exit 0", Duration: 2 * time.Second}}},
	}}
	got := s.LastExecSummary()
	if !strings.Contains(got, "成功") || !strings.Contains(got, "2s") || !strings.Contains(got, "exit 0") {
		t.Fatalf("summary = %q", got)
	}
}
