package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// diffFacts is one host's collector output: the os block and the sshd banner,
// with an empty string leaving that line out (so a host can be made to report
// some fields and not others).
func diffFacts(id, versionID, kernel, arch, sshd string) string {
	var b strings.Builder
	b.WriteString(facts.Marker + "os\n")
	for _, kv := range [][2]string{{"id", id}, {"version_id", versionID}, {"kernel", kernel}, {"arch", arch}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, "%s=%s\n", kv[0], kv[1])
		}
	}
	if sshd != "" {
		fmt.Fprintf(&b, "%ssshd-ver\n%s\n", facts.Marker, sshd)
	}
	b.WriteString(facts.Marker + "end\n")
	return b.String()
}

// diffField returns the field row with that name, failing the test when the
// report does not carry it.
func diffField(t *testing.T, rep DiffReport, name string) FieldDiff {
	t.Helper()
	for _, f := range rep.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no field %q in %+v", name, rep.Fields)
	return FieldDiff{}
}

// A cluster whose hosts agree reports every field as Same, in target order,
// and tags every facts request with the diff's audit labels.
func TestDiffAllAgree(t *testing.T) {
	rec := &recorder{}
	out := diffFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")
	call := rec.call(func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: out}
	})
	rep := Diff(context.Background(), []string{"web1", "web2", "web3"}, call,
		Options{Source: proto.SourceCLI, SessionID: "task-1", Concurrency: 1})

	if !rep.OK || rep.Failed != nil {
		t.Fatalf("a clean diff is OK with no Failed: %+v", rep)
	}
	if rep.Cluster != "" {
		t.Fatalf("Diff leaves Cluster for the caller: %q", rep.Cluster)
	}
	if rep.StartedAt == "" {
		t.Fatal("StartedAt is empty")
	}
	if strings.Join(rep.Hosts, ",") != "web1,web2,web3" {
		t.Fatalf("hosts = %v, want target order", rep.Hosts)
	}
	wantNames := []string{"os.id", "os.version_id", "os.kernel", "os.arch", "sshd.version"}
	wantValues := []string{"ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1"}
	if len(rep.Fields) != len(wantNames) {
		t.Fatalf("fields = %d, want %d: %+v", len(rep.Fields), len(wantNames), rep.Fields)
	}
	for i, name := range wantNames {
		f := rep.Fields[i]
		if f.Name != name {
			t.Fatalf("field %d = %q, want %q (fixed order)", i, f.Name, name)
		}
		if !f.Same {
			t.Fatalf("field %s: Same=false, want true: %+v", name, f)
		}
		if len(f.Values) != 3 {
			t.Fatalf("field %s: values = %+v", name, f.Values)
		}
		for _, host := range rep.Hosts {
			if got := f.Values[host]; got != wantValues[i] {
				t.Fatalf("field %s host %s = %q, want %q", name, host, got, wantValues[i])
			}
		}
	}

	// One OpExec per host: the facts collector, tagged and budgeted.
	reqs := rec.requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want one per host: %+v", len(reqs), reqs)
	}
	for _, req := range reqs {
		if req.Op != proto.OpExec || req.Source != proto.SourceCLI || req.Tool != ToolDiffFacts {
			t.Fatalf("request labels = %+v", req)
		}
		if req.SessionID != "task-1-"+req.Host {
			t.Fatalf("session = %q, want task-1-%s", req.SessionID, req.Host)
		}
		if len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
			t.Fatalf("command is not the facts collector: %+v", req.Command)
		}
		if req.Timeout != 60 {
			t.Fatalf("default timeout = %d, want 60", req.Timeout)
		}
		if req.RequireApproval {
			t.Fatalf("a facts collection is read-only, not an approval step: %+v", req)
		}
	}
}

// One host differing on one field makes exactly that field not Same.
func TestDiffMismatch(t *testing.T) {
	same := diffFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")
	other := diffFacts("ubuntu", "24.04", "6.5", "x86_64", "OpenSSH_9.6p1")
	call := func(_ context.Context, req proto.Request) proto.Response {
		code := 0
		if req.Host == "web3" {
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: other}
		}
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: same}
	}
	rep := Diff(context.Background(), []string{"web1", "web2", "web3"}, call,
		Options{Source: proto.SourceCLI, SessionID: "task-1"})
	if !rep.OK || rep.Failed != nil {
		t.Fatalf("every host answered: %+v", rep)
	}
	kernel := diffField(t, rep, "os.kernel")
	if kernel.Same {
		t.Fatalf("os.kernel: Same=true with 6.8 and 6.5: %+v", kernel)
	}
	if kernel.Values["web1"] != "6.8" || kernel.Values["web3"] != "6.5" {
		t.Fatalf("os.kernel values = %+v", kernel.Values)
	}
	for _, name := range []string{"os.id", "os.version_id", "os.arch", "sshd.version"} {
		if f := diffField(t, rep, name); !f.Same {
			t.Fatalf("%s must still agree: %+v", name, f)
		}
	}
}

// A host that fails, exits non-zero or reports nothing is recorded in Failed
// and writes "" in every field; the other hosts are still compared among
// themselves, and a field nobody reported is never Same.
func TestDiffFailedAndSilentHosts(t *testing.T) {
	golden := diffFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")
	empty := diffFacts("", "", "", "", "")
	code0, code3 := 0, 3
	call := func(_ context.Context, req proto.Request) proto.Response {
		switch req.Host {
		case "a", "b":
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code0, Stdout: golden}
		case "silent":
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code0, Stdout: empty}
		case "exit3":
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code3, Stderr: "boom\n"}
		}
		return proto.Response{OK: false, Host: req.Host,
			Error: &proto.Error{Code: proto.ErrConnect, Message: "dial failed"}}
	}
	rep := Diff(context.Background(), []string{"a", "b", "down", "exit3", "silent"}, call,
		Options{Source: proto.SourceCLI, SessionID: "task-1", Concurrency: 2})

	if rep.OK {
		t.Fatalf("a diff with failed hosts is not OK: %+v", rep)
	}
	if strings.Join(rep.Hosts, ",") != "a,b,down,exit3,silent" {
		t.Fatalf("hosts = %v, want target order including the failed hosts", rep.Hosts)
	}
	if len(rep.Failed) != 2 || rep.Failed["down"] != "dial failed" {
		t.Fatalf("failed = %+v", rep.Failed)
	}
	if got := rep.Failed["exit3"]; got != "the facts collector exited 3" {
		t.Fatalf("exit3 message = %q", got)
	}
	if _, ok := rep.Failed["silent"]; ok {
		t.Fatalf("a host that answered nothing did not fail: %+v", rep.Failed)
	}
	// The hosts that answered still agree with each other; the gaps are ""
	// in Values, not a mismatch.
	id := diffField(t, rep, "os.id")
	if !id.Same || id.Values["a"] != "ubuntu" || id.Values["b"] != "ubuntu" {
		t.Fatalf("os.id = %+v", id)
	}
	for _, host := range []string{"down", "exit3", "silent"} {
		if v, ok := id.Values[host]; !ok || v != "" {
			t.Fatalf("os.id[%s] = %q (present=%v), want an empty value", host, v, ok)
		}
	}

	// Nobody reported anything: every field is Same=false (silence is not
	// agreement), the collection still succeeded.
	call = func(_ context.Context, req proto.Request) proto.Response {
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code0, Stdout: empty}
	}
	rep = Diff(context.Background(), []string{"x", "y"}, call, Options{SessionID: "task-1"})
	if !rep.OK || rep.Failed != nil {
		t.Fatalf("both hosts answered: %+v", rep)
	}
	if len(rep.Fields) != len(diffFields) {
		t.Fatalf("fields = %+v", rep.Fields)
	}
	for _, f := range rep.Fields {
		if f.Same {
			t.Fatalf("%s: Same=true when nobody reported it: %+v", f.Name, f)
		}
		if v, ok := f.Values["x"]; !ok || v != "" {
			t.Fatalf("%s values = %+v", f.Name, f.Values)
		}
	}
}

// No targets: nothing is sent, the five field names still come back with
// empty value maps, and an empty cluster has no failed host.
func TestDiffEmptyTargets(t *testing.T) {
	rec := &recorder{}
	call := rec.call(func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent with no targets: %+v", req)
		return proto.Response{}
	})
	rep := Diff(context.Background(), nil, call, Options{Source: proto.SourceCLI, SessionID: "task-1"})
	if len(rec.requests()) != 0 {
		t.Fatalf("requests = %+v, want none", rec.requests())
	}
	if !rep.OK || rep.Failed != nil {
		t.Fatalf("empty diff = %+v", rep)
	}
	if rep.Hosts == nil || len(rep.Hosts) != 0 {
		t.Fatalf("hosts = %#v, want an empty non-nil slice", rep.Hosts)
	}
	if len(rep.Fields) != len(diffFields) {
		t.Fatalf("fields = %+v, want the five names", rep.Fields)
	}
	for i, name := range diffFields {
		f := rep.Fields[i]
		if f.Name != name || f.Same || f.Values == nil || len(f.Values) != 0 {
			t.Fatalf("field %d = %+v", i, f)
		}
	}
}

// Options.Concurrency bounds how many hosts are collected at once; 0 keeps
// the default of 5.
func TestDiffConcurrencyLimit(t *testing.T) {
	out := diffFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")
	hosts := []string{"h1", "h2", "h3", "h4", "h5", "h6"}
	var (
		mu          sync.Mutex
		inFlight    int
		maxInFlight int
	)
	call := func(ctx context.Context, req proto.Request) proto.Response {
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: out}
	}
	peak := func() int {
		mu.Lock()
		defer mu.Unlock()
		return maxInFlight
	}
	reset := func() {
		mu.Lock()
		maxInFlight = 0
		mu.Unlock()
	}

	Diff(context.Background(), hosts, call, Options{SessionID: "task-1", Concurrency: 2})
	if got := peak(); got != 2 {
		t.Fatalf("with Concurrency 2 the collector saw %d hosts at once, want 2", got)
	}

	reset()
	Diff(context.Background(), hosts, call, Options{SessionID: "task-1"})
	if got := peak(); got > 5 || got < 2 {
		t.Fatalf("with the default concurrency the collector saw %d hosts at once, want 2..5", got)
	}
}

// Options.Timeout is a per-host budget: it travels to the daemon as the
// request Timeout (default 60 seconds) and a host that runs past it is failed
// with a timeout message while the rest of the diff still comes back.
func TestDiffTimeoutBudget(t *testing.T) {
	out := diffFacts("ubuntu", "24.04", "6.8", "x86_64", "OpenSSH_9.6p1")
	for _, tc := range []struct {
		timeout time.Duration
		want    int
	}{
		{0, 60},
		{7 * time.Second, 7},
		{50 * time.Millisecond, 1}, // rounded up: the daemon gets whole seconds
	} {
		rec := &recorder{}
		call := rec.call(func(req proto.Request) proto.Response {
			code := 0
			return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: out}
		})
		Diff(context.Background(), []string{"a"}, call, Options{SessionID: "task-1", Timeout: tc.timeout})
		reqs := rec.requests()
		if len(reqs) != 1 || reqs[0].Timeout != tc.want {
			t.Fatalf("Timeout %v: req.Timeout = %d, want %d", tc.timeout, reqs[0].Timeout, tc.want)
		}
	}

	// A hung host: the fake waits for the host's own deadline, the way a real
	// call blocks on the client context.
	start := time.Now()
	call := func(ctx context.Context, req proto.Request) proto.Response {
		if req.Host == "slow" {
			<-ctx.Done()
			return proto.Response{OK: false, Host: req.Host,
				Error: &proto.Error{Code: proto.ErrTimeout, Message: "context deadline exceeded"}}
		}
		code := 0
		return proto.Response{OK: true, Host: req.Host, ExitCode: &code, Stdout: out}
	}
	rep := Diff(context.Background(), []string{"slow", "fast"}, call,
		Options{SessionID: "task-1", Timeout: 50 * time.Millisecond, Concurrency: 2})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the per-host budget did not fire: took %v", elapsed)
	}
	if rep.OK {
		t.Fatalf("a timed-out host is a failure: %+v", rep)
	}
	if got := rep.Failed["slow"]; got != "timed out after 50ms" {
		t.Fatalf("slow message = %q", got)
	}
	if _, ok := rep.Failed["fast"]; ok {
		t.Fatalf("fast must not be failed: %+v", rep.Failed)
	}
	// The fast host's facts are still compared and still reported.
	if f := diffField(t, rep, "os.id"); f.Values["fast"] != "ubuntu" || f.Values["slow"] != "" {
		t.Fatalf("os.id = %+v", f)
	}
}

// The JSON shape is the published contract: the report fields in a fixed
// order, "failed" omitted when nobody failed, "cluster" omitted when unset,
// empty maps as {} and empty host lists as [].
func TestDiffJSONShape(t *testing.T) {
	rep := DiffReport{
		Cluster: "web",
		Hosts:   []string{"a", "b"},
		Fields: []FieldDiff{{
			Name:   "os.id",
			Same:   true,
			Values: map[string]string{"a": "ubuntu", "b": "ubuntu"},
		}},
		OK:         true,
		StartedAt:  "2025-01-02T03:04:05Z",
		DurationMs: 12,
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	wantOrder := []string{`"cluster":"web"`, `"hosts":["a","b"]`, `"fields":[`, `"ok":true`, `"started_at":"2025-01-02T03:04:05Z"`, `"duration_ms":12`}
	last := -1
	for _, key := range wantOrder {
		at := strings.Index(got, key)
		if at < 0 {
			t.Fatalf("JSON misses %s: %s", key, got)
		}
		if at < last {
			t.Fatalf("JSON is out of order at %s: %s", key, got)
		}
		last = at
	}
	if strings.Contains(got, `"failed"`) {
		t.Fatalf("an empty Failed must be left out: %s", got)
	}
	// FieldDiff: name, same, values.
	fieldJSON := `{"name":"os.id","same":true,"values":{"a":"ubuntu","b":"ubuntu"}}`
	if !strings.Contains(got, fieldJSON) {
		t.Fatalf("FieldDiff JSON = %s, want it to contain %s", got, fieldJSON)
	}

	// The empty shape: absent cluster/failed/started_at/duration_ms, [] for
	// hosts and {} for values.
	b, err = json.Marshal(DiffReport{
		Hosts:  []string{},
		Fields: []FieldDiff{{Name: "os.id", Values: map[string]string{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got = string(b)
	if got != `{"hosts":[],"fields":[{"name":"os.id","same":false,"values":{}}],"ok":false}` {
		t.Fatalf("empty JSON = %s", got)
	}
}
