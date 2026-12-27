package container

import (
	"context"
	"strings"
)

// ExecFunc runs one command on the remote host and returns its stdout. It has
// the same shape as the health collector's callback, defined here so this
// package stays independent of internal/health.
type ExecFunc func(ctx context.Context, command string) (stdout string, err error)

// ProbeResult is what one probe found. Version stays empty in M1: the probe
// only asks whether a backend exists (`command -v`), and a version query on a
// missing binary would cost a timeout for no answer.
type ProbeResult struct {
	Available map[Backend]bool
	Version   map[Backend]string
}

func emptyProbe() ProbeResult {
	return ProbeResult{Available: map[Backend]bool{}, Version: map[Backend]string{}}
}

// Probe runs ProbeCommand once. A missing binary is a normal answer, not an
// error, so an exec failure just means "nothing found": no retry, no panic.
// The result is meant to be cached in memory by the caller, never on disk.
func Probe(ctx context.Context, ex ExecFunc) ProbeResult {
	if ex == nil {
		return emptyProbe()
	}
	out, err := ex(ctx, ProbeCommand())
	if err != nil {
		return emptyProbe()
	}
	return ParseProbe(out)
}

// ParseProbe turns the probe script's output (have:docker lines) into a
// result. Unknown lines are ignored: a login shell may print a banner, a pty
// may add a CR (TrimSpace drops it) and the probe's own `true` prints nothing.
// A line must be exactly `have:<backend>`: the script echo a pty shows while
// typing contains `echo have:docker` inside a longer line, and matching that
// would report a backend the host does not have.
func ParseProbe(out string) ProbeResult {
	res := emptyProbe()
	for _, line := range strings.Split(out, "\n") {
		switch strings.TrimSpace(line) {
		case "have:" + string(BackendDocker):
			res.Available[BackendDocker] = true
		case "have:" + string(BackendPodman):
			res.Available[BackendPodman] = true
		case "have:" + string(BackendNerdctl):
			res.Available[BackendNerdctl] = true
		case "have:" + string(BackendKubectl):
			res.Available[BackendKubectl] = true
		}
	}
	return res
}

// Pick returns the first available backend in Preference order (docker, then
// podman, then nerdctl). kubectl is reported by Any but never picked
// automatically.
func (r ProbeResult) Pick() (Backend, bool) {
	for _, b := range Preference {
		if r.Available[b] {
			return b, true
		}
	}
	return "", false
}

// Any reports whether the host has docker, podman, nerdctl or kubectl at all.
func (r ProbeResult) Any() bool {
	for _, b := range Backends {
		if r.Available[b] {
			return true
		}
	}
	return false
}

// List returns the available backends in Backends order, for display.
func (r ProbeResult) List() []Backend {
	var out []Backend
	for _, b := range Backends {
		if r.Available[b] {
			out = append(out, b)
		}
	}
	return out
}
