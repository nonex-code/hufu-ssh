package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestParseFlagsAcceptsBatchSelectionAndCommand(t *testing.T) {
	f, err := parseFlags([]string{
		"--hosts", "web1, web2", "--tag=env=prod,role=web",
		"--group", "prod", "--concurrency", "3", "--fail-fast",
		"--output", "batch.json", "--", "uptime", "-p",
	}, map[string]bool{
		"hosts": true, "tag": true, "group": true, "keyword": true,
		"concurrency": true, "fail-fast": false, "output": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.pos, " ") != "uptime -p" {
		t.Fatalf("command = %v", f.pos)
	}
	if !f.seen["hosts"] || !f.seen["tag"] || !f.bool("fail-fast") {
		t.Fatalf("flags = %+v", f)
	}

	spec := batchSpecFromFlags(f)
	if strings.Join(spec.Hosts, ",") != "web1,web2" {
		t.Fatalf("hosts = %v", spec.Hosts)
	}
	if strings.Join(spec.Tags, ",") != "env=prod,role=web" {
		t.Fatalf("tags = %v", spec.Tags)
	}
	if spec.Group != "prod" {
		t.Fatalf("group = %q", spec.Group)
	}

	opts := batchOptionsFromFlags(f)
	if opts.Concurrency != 3 || !opts.FailFast {
		t.Fatalf("options = %+v", opts)
	}
}

func TestBatchOptionsDefaultToFive(t *testing.T) {
	f, err := parseFlags([]string{"--hosts", "a"}, map[string]bool{
		"hosts": true, "concurrency": true, "fail-fast": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := batchOptionsFromFlags(f)
	if opts.Concurrency != daemon.DefaultBatchConcurrency {
		t.Fatalf("default concurrency = %d", opts.Concurrency)
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" a, b ,, c ")
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("splitList = %v", got)
	}
	if len(splitList("  , ")) != 0 {
		t.Fatalf("empty list = %v", splitList("  , "))
	}
}

// TestHostsJSONIncludesTags pins the CLI `hosts` payload: the agent's JSON must
// carry the asset metadata so an AI can filter by tag.
func TestHostsJSONIncludesTags(t *testing.T) {
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := emit(proto.Response{OK: true, Hosts: []proto.HostInfo{
		{Alias: "prod", User: "deploy", Auth: "key", Tags: []string{"env=prod"}, Notes: "gateway"},
	}})
	_ = w.Close()
	os.Stdout = old
	if code != proto.ExitOK {
		t.Fatalf("exit = %d", code)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"tags":["env=prod"]`) ||
		!strings.Contains(string(out), `"notes":"gateway"`) {
		t.Fatalf("hosts JSON = %s", out)
	}
}
