package container_test

import (
	"context"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// fakeExec replays one canned stdout and counts the calls.
type fakeExec struct {
	out   string
	err   error
	calls int
	cmds  []string
}

func (f *fakeExec) run(ctx context.Context, command string) (string, error) {
	f.calls++
	f.cmds = append(f.cmds, command)
	return f.out, f.err
}

func TestProbeAllThree(t *testing.T) {
	f := &fakeExec{out: "have:docker\nhave:podman\nhave:kubectl\n"}
	res := container.Probe(context.Background(), f.run)
	if f.calls != 1 {
		t.Fatalf("probe ran %d commands, want 1", f.calls)
	}
	if f.cmds[0] != container.ProbeCommand() {
		t.Fatalf("probe ran %q", f.cmds[0])
	}
	for _, b := range container.Backends {
		if !res.Available[b] {
			t.Errorf("%s must be available: %+v", b, res)
		}
	}
	if !res.Any() {
		t.Fatal("Any must be true")
	}
	got := res.List()
	if len(got) != 3 || got[0] != container.BackendDocker || got[1] != container.BackendPodman || got[2] != container.BackendKubectl {
		t.Fatalf("List = %v", got)
	}
	// docker wins over podman even when both are present.
	if b, ok := res.Pick(); !ok || b != container.BackendDocker {
		t.Fatalf("Pick = %q, %v", b, ok)
	}
}

func TestProbePodmanOnly(t *testing.T) {
	f := &fakeExec{out: "have:podman\n"}
	res := container.Probe(context.Background(), f.run)
	if res.Available[container.BackendDocker] {
		t.Fatalf("docker must not be available: %+v", res)
	}
	b, ok := res.Pick()
	if !ok || b != container.BackendPodman {
		t.Fatalf("Pick = %q, %v, want podman", b, ok)
	}
}

func TestProbeNothing(t *testing.T) {
	f := &fakeExec{out: ""}
	res := container.Probe(context.Background(), f.run)
	if res.Any() || res.Available == nil || res.Version == nil {
		t.Fatalf("empty probe = %+v", res)
	}
	if _, ok := res.Pick(); ok {
		t.Fatal("Pick must fail when nothing is installed")
	}
	if len(res.List()) != 0 {
		t.Fatalf("List = %v", res.List())
	}
	if f.calls != 1 {
		t.Fatalf("no retry: %d calls", f.calls)
	}
}

// kubectl alone is reported by Any but never picked for ps/logs: the cluster
// path is its own subcommand and M1 does not run it.
func TestProbeKubectlOnlyIsNotPicked(t *testing.T) {
	f := &fakeExec{out: "have:kubectl\n"}
	res := container.Probe(context.Background(), f.run)
	if !res.Any() {
		t.Fatal("Any must be true with kubectl")
	}
	if _, ok := res.Pick(); ok {
		t.Fatal("kubectl must not be picked automatically")
	}
	if got := res.List(); len(got) != 1 || got[0] != container.BackendKubectl {
		t.Fatalf("List = %v", got)
	}
}

func TestParseProbeIgnoresNoise(t *testing.T) {
	// A login shell banner and a trailing newline must not confuse the parse.
	res := container.ParseProbe("Welcome to prod\r\nhave:docker\r\nsome other line\n")
	if !res.Available[container.BackendDocker] {
		t.Fatalf("docker missing: %+v", res)
	}
	if res.Available[container.BackendPodman] || res.Available[container.BackendKubectl] {
		t.Fatalf("unexpected backend: %+v", res)
	}
	// The result maps are always usable, never nil, so a caller can index them.
	empty := container.ParseProbe("")
	if empty.Available == nil || empty.Version == nil {
		t.Fatalf("ParseProbe(\"\") = %+v", empty)
	}
}

func TestProbeWithNilExec(t *testing.T) {
	res := container.Probe(context.Background(), nil)
	if res.Any() {
		t.Fatalf("nil exec = %+v", res)
	}
}
