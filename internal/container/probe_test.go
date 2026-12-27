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

func TestProbeAllFour(t *testing.T) {
	f := &fakeExec{out: "have:docker\nhave:podman\nhave:nerdctl\nhave:kubectl\n"}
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
	if len(got) != len(container.Backends) {
		t.Fatalf("List = %v", got)
	}
	for i, b := range container.Backends {
		if got[i] != b {
			t.Fatalf("List = %v, want Backends order %v", got, container.Backends)
		}
	}
	// docker wins over podman and nerdctl even when all three are present.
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

// nerdctl alone is picked (it is a container runtime), unlike kubectl.
func TestProbeNerdctlOnlyIsPicked(t *testing.T) {
	f := &fakeExec{out: "have:nerdctl\n"}
	res := container.Probe(context.Background(), f.run)
	if !res.Any() {
		t.Fatal("Any must be true with nerdctl")
	}
	b, ok := res.Pick()
	if !ok || b != container.BackendNerdctl {
		t.Fatalf("Pick = %q, %v, want nerdctl", b, ok)
	}
	if got := res.List(); len(got) != 1 || got[0] != container.BackendNerdctl {
		t.Fatalf("List = %v", got)
	}
}

// The preference order is docker, then podman, then nerdctl: each one is
// picked exactly when the ones before it are missing.
func TestPickFollowsPreferenceOrder(t *testing.T) {
	cases := []struct {
		have []container.Backend
		want container.Backend
	}{
		{[]container.Backend{container.BackendNerdctl}, container.BackendNerdctl},
		{[]container.Backend{container.BackendPodman, container.BackendNerdctl}, container.BackendPodman},
		{[]container.Backend{container.BackendDocker, container.BackendNerdctl}, container.BackendDocker},
		{[]container.Backend{container.BackendDocker, container.BackendPodman, container.BackendNerdctl}, container.BackendDocker},
	}
	for _, tc := range cases {
		out := ""
		for _, b := range tc.have {
			out += "have:" + string(b) + "\n"
		}
		b, ok := container.ParseProbe(out).Pick()
		if !ok || b != tc.want {
			t.Errorf("have %v → Pick = %q, %v, want %q", tc.have, b, ok, tc.want)
		}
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
	// A login shell banner, a CRLF line ending, an ANSI coloured banner and a
	// trailing prompt must not confuse the parse, and every runtime in the
	// answer is read.
	res := container.ParseProbe("Welcome to prod\r\n" +
		"\x1b[1;32mLast login: Mon May  5 10:00:00 2025\x1b[0m\r\n" +
		"have:docker\r\n" +
		"have:nerdctl\n" +
		"some other line\n" +
		"\x1b[?2004h$ ")
	if !res.Available[container.BackendDocker] {
		t.Fatalf("docker missing: %+v", res)
	}
	if !res.Available[container.BackendNerdctl] {
		t.Fatalf("nerdctl missing: %+v", res)
	}
	if res.Available[container.BackendPodman] || res.Available[container.BackendKubectl] {
		t.Fatalf("unexpected backend: %+v", res)
	}
	// A pty that echoes the probe script does not report a backend the host
	// does not have: only a line that is exactly `have:<backend>` counts.
	echoed := container.ParseProbe("command -v docker >/dev/null 2>&1 && echo have:docker; true\n")
	if echoed.Any() {
		t.Fatalf("the echoed script was read as an answer: %+v", echoed)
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
