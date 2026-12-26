// Package container holds the domain types and the command builders of the
// built-in container view (issue #12, M1 = read-only). Everything here is
// pure: no IO, no daemon, no dependency on internal/health or internal/facts.
// The commands run over the ordinary proto.OpExec path, so policy, approval,
// audit and the byte cap stay on the one path every other remote action uses.
package container

import (
	"fmt"
	"strconv"
	"strings"
)

// Backend is a container runtime reachable as a CLI on the remote host.
type Backend string

const (
	BackendDocker  Backend = "docker"
	BackendPodman  Backend = "podman"
	BackendKubectl Backend = "kubectl"
)

// Backends is every backend the probe looks for, in the order the probe
// script reports them (and the order the panel lists them).
var Backends = []Backend{BackendDocker, BackendPodman, BackendKubectl}

// Preference is the order a backend is picked in when the caller did not name
// one. kubectl is deliberately not in it: `kubectl get pods -A` needs a
// kubeconfig and would fail with a confusing message on a host that merely
// has the binary installed. Cluster commands are their own subcommand later.
var Preference = []Backend{BackendDocker, BackendPodman}

// Container is one row of the list output.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Ports   string `json:"ports"`
	Created string `json:"created"`
}

// Image is one row of the image list output.
type Image struct {
	ID      string `json:"id"`
	RepoTag string `json:"repo_tag"`
	Size    string `json:"size"`
}

// The --format templates. Fields are tab separated so a value that contains a
// space (Status, Ports) stays one field. Single quotes keep the braces away
// from the shell: {{.ID}} is a docker template placeholder, not a variable.
//
// The list template deliberately has no {{.State}}: docker 18.09 (and older)
// has no State field on the ps formatter and fails the whole command with
// "Template parsing error: ... can't evaluate field State in type
// *formatter.containerContext" (#17 D-1, verified on a real 18.09 host).
// Every version has Status, so the state is derived from its first word by
// ParseList instead of asking docker for a field some versions do not have.
const (
	listFormat  = `{{.ID}}\t{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}\t{{.CreatedAt}}`
	imageFormat = `{{.ID}}\t{{.Repository}}:{{.Tag}}\t{{.Size}}`
)

// DefaultTail and MaxTail bound the line count of LogsCommand.
const (
	DefaultTail = 200
	MaxTail     = 5000
)

// ParseBackend reads a backend name from a flag, a tool argument or a config
// value. Case and surrounding blanks are ignored.
func ParseBackend(s string) (Backend, error) {
	switch Backend(strings.ToLower(strings.TrimSpace(s))) {
	case BackendDocker:
		return BackendDocker, nil
	case BackendPodman:
		return BackendPodman, nil
	case BackendKubectl:
		return BackendKubectl, nil
	}
	return "", fmt.Errorf("container: unknown backend %q (want docker, podman or kubectl)", s)
}

// commandExe maps a backend to the executable name, refusing the ones M1 does
// not run commands for.
func commandExe(b Backend) (string, error) {
	switch b {
	case BackendDocker, BackendPodman:
		return string(b), nil
	case BackendKubectl:
		// M1 is docker/podman only; a k8s command needs the cluster path and
		// the kubeconfig rules that come with it, and neither is in this phase.
		return "", fmt.Errorf("container: backend kubectl is not supported yet")
	}
	return "", fmt.Errorf("container: unknown backend %q", string(b))
}

// Quote wraps a value in single quotes for the remote shell, escaping each
// inner single quote the POSIX way (close the quote, an escaped quote, reopen
// it) so a value cannot end its own quoting. Wrapping without that escape is
// not enough: the ref "x'; rm -rf / #" would close the quote and run as a
// second command. This is the same rule internal/health uses for service
// names. (The literal sequence is kept out of this comment because gofmt
// rewrites two adjacent single quotes in a doc comment into a curly quote.)
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ListCommand builds `docker ps` / `podman ps` with the tab separated format.
// all includes stopped containers (-a).
func ListCommand(b Backend, all bool) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	cmd := exe + " ps"
	if all {
		cmd += " -a"
	}
	return cmd + " --no-trunc --format '" + listFormat + "'", nil
}

// NormalizeTail clamps a requested line count to DefaultTail..MaxTail.
func NormalizeTail(n int) int {
	if n <= 0 {
		return DefaultTail
	}
	if n > MaxTail {
		return MaxTail
	}
	return n
}

// LogsCommand builds the last N lines of one container's log. The reference
// is single-quoted and escaped, so a hostile container name cannot inject a
// second command.
func LogsCommand(b Backend, ref string, lines int) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("container: a container name or id is required")
	}
	return exe + " logs --tail " + strconv.Itoa(NormalizeTail(lines)) + " -- " + Quote(ref), nil
}

// ImagesCommand builds the local image list of the host. --no-trunc keeps the
// full id (sha256:...) the way ListCommand keeps the full container id; the
// short 12 character id is only a display choice docker makes on its own
// (#17 D-10).
func ImagesCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " images --no-trunc --format '" + imageFormat + "'", nil
}

// ProbeCommand is the one static script that tells which backend exists. It
// deliberately has no shell variable (a `for b in ... "$b"` loop would be
// flagged dynamic by shellast and force an approval on every probe) and ends
// with `true` so a host with none of the three still exits 0. `command -v`
// is a shell builtin: it costs no process start, unlike running each tool
// with --version and waiting for a timeout when the path does not exist.
func ProbeCommand() string {
	return "command -v docker >/dev/null 2>&1 && echo have:docker; " +
		"command -v podman >/dev/null 2>&1 && echo have:podman; " +
		"command -v kubectl >/dev/null 2>&1 && echo have:kubectl; true"
}
