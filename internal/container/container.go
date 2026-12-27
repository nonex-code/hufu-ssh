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
	BackendNerdctl Backend = "nerdctl"
	BackendKubectl Backend = "kubectl"
)

// Backends is every backend the probe looks for, in the order the probe
// script reports them (and the order the panel lists them).
//
// podman and nerdctl are supported the way docker is: their ps / images /
// logs / start / stop / restart / rm take the same arguments, and the two
// templates below are the docker ones. What could not be checked against a
// real install of either is marked where it matters (the ps template's field
// names, `nerdctl images`' {{.Size}} text, and nerdctl's compose prefix); a
// wrong template fails the whole command instead of printing a partial list,
// so a difference shows up as an error line in the pane, never as invented
// rows.
//
// podman is rootless by default: `podman ps` lists the containers of the SSH
// user only, so on a host whose containers run under another account the list
// is empty where `docker ps` would show them. That is podman's model, not a
// pane bug: no command here is wrapped in sudo, because sudo cannot ask its
// own question over one OpExec.
var Backends = []Backend{BackendDocker, BackendPodman, BackendNerdctl, BackendKubectl}

// Preference is the order a backend is picked in when the caller did not name
// one: docker wins, then podman, then nerdctl (a containerd CLI: on a host
// that also runs docker or podman the list should show what the human most
// likely uses). kubectl is deliberately not in it: `kubectl get pods -A`
// needs a kubeconfig and would fail with a confusing message on a host that
// merely has the binary installed. Cluster commands are their own subcommand
// (k8s.go).
var Preference = []Backend{BackendDocker, BackendPodman, BackendNerdctl}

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
//
// podman prints the same columns from the same placeholders (it implements the
// docker formatter deliberately). nerdctl does too, but that could not be run
// against a real nerdctl here: {{.Names}} and {{.CreatedAt}} are the two field
// names taken on trust from its docker compatibility. A field nerdctl does not
// have fails the whole template ("can't evaluate field"), which surfaces as
// the pane's error line — never as a silently short list.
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
	case BackendNerdctl:
		return BackendNerdctl, nil
	case BackendKubectl:
		return BackendKubectl, nil
	}
	return "", fmt.Errorf("container: unknown backend %q (want docker, podman, nerdctl or kubectl)", s)
}

// commandExe maps a backend to the executable name it is run as, refusing the
// ones no command is built for.
func commandExe(b Backend) (string, error) {
	switch b {
	case BackendDocker, BackendPodman, BackendNerdctl:
		return string(b), nil
	case BackendKubectl:
		// kubectl is not a container runtime: a k8s command needs the cluster
		// path and the kubeconfig rules that come with it (k8s.go), so no
		// `<exe> ps` line is ever built for it.
		return "", fmt.Errorf("container: backend kubectl is not supported yet")
	}
	return "", fmt.Errorf("container: unknown backend %q", string(b))
}

// Runnable reports whether this phase builds commands for b, i.e. whether b
// is a runtime whose CLI takes the ps / images / logs / write arguments above.
// It exists so a caller outside this package (the GUI's runtime picker) does
// not have to repeat the list commandExe keeps, and cannot drift from it.
func Runnable(b Backend) bool {
	_, err := commandExe(b)
	return err == nil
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

// ListCommand builds `<runtime> ps` (docker, podman or nerdctl) with the tab
// separated format. all includes stopped containers (-a).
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
//
// podman reads the same template. nerdctl's {{.Size}} could not be checked
// against a real install: it is shown as it comes, never converted, so a
// different unit (bytes instead of "187MB") shows as that text rather than a
// wrong number.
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
// with `true` so a host with none of them still exits 0. `command -v` is a
// shell builtin: it costs no process start, unlike running each tool with
// --version and waiting for a timeout when the path does not exist.
//
// One line per entry of Backends, in that order: kubectl is probed too, even
// though it is never picked automatically, because the pane says "you have
// kubectl but nothing to list containers with" instead of "no container tool
// at all".
func ProbeCommand() string {
	return "command -v docker >/dev/null 2>&1 && echo have:docker; " +
		"command -v podman >/dev/null 2>&1 && echo have:podman; " +
		"command -v nerdctl >/dev/null 2>&1 && echo have:nerdctl; " +
		"command -v kubectl >/dev/null 2>&1 && echo have:kubectl; true"
}
