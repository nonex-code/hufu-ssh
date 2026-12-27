package container

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strings"
)

// 网络 / 存储卷 / 配置: the three resources the container pane lists, creates and
// removes besides containers and images. Like the rest of this package
// everything here is pure — no IO, no daemon — so the pane's plan-first writes
// build and validate their command before anything is armed, and a headless
// test can pin the exact argv.
//
// podman covers network and volume with the same sub-commands docker has
// (`podman network ls|create|rm`, `podman volume ls|create|rm|prune|inspect`),
// so one builder serves both. `config` does not: it is a docker swarm object
// (a config lives in the swarm's raft log, not on the node), podman has no
// such resource and a docker host that never ran `docker swarm init` answers
// every config command with "This node is not a swarm manager". Both cases are
// ordinary answers on a normal host, so the pane shows them as a note instead
// of an error — see IsSwarmUnavailable and ConfigSupported.

// Network is one row of `network ls`.
type Network struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Driver string `json:"driver"`
}

// Volume is one row of `volume ls`.
type Volume struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
}

// Config is one row of `docker config ls`.
type Config struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
}

// VolumeDetail is the summary `volume inspect` answers with. The JSON docker
// and podman print carries far more (labels, options, status); the pane shows
// what says where the data actually is.
type VolumeDetail struct {
	Name       string
	Driver     string
	Scope      string
	Mountpoint string
	CreatedAt  string
}

// The --format templates. As in container.go the fields are tab separated (a
// value with a space stays one field) and single quoted at use, so the shell
// never sees the braces.
//
// Only placeholders both runtimes implement are used: podman's network
// formatter has no .Scope (docker's has), so the network list carries
// ID/Name/Driver only, and the volume list leaves out .Mountpoint — inspect
// answers that question in full.
const (
	networkFormat = `{{.ID}}\t{{.Name}}\t{{.Driver}}`
	volumeFormat  = `{{.Name}}\t{{.Driver}}`
	configFormat  = `{{.ID}}\t{{.Name}}\t{{.CreatedAt}}`
)

// resourceNameMax bounds a network / volume / config name.
const resourceNameMax = 128

// resourceNameRe is the shape a resource name this pane creates may have: a
// letter or digit first (a leading '-' would parse as a flag), then letters,
// digits, '_', '.' and '-'. docker accepts a wider name, but anything outside
// this set is refused instead of quoted, so a name can never carry a shell
// metacharacter into the argv.
var resourceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// driverRe is a network / volume driver: the built-in ones are lower case
// words (bridge, host, none, overlay, macvlan, local) and a plugin's name is a
// package path, so '.' and '_' are allowed and nothing else.
var driverRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// ValidateResourceName checks a network, volume or config name before it is
// used in a command or offered as a row action.
func ValidateResourceName(what, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("container: a %s name is required", what)
	}
	if len(name) > resourceNameMax {
		return fmt.Errorf("container: %s name %q is longer than %d characters", what, name, resourceNameMax)
	}
	if strings.ContainsAny(name, "\x00\r\n") {
		return fmt.Errorf("container: %s name must be one line (no newline or NUL)", what)
	}
	if !resourceNameRe.MatchString(name) {
		return fmt.Errorf("container: refusing %s name %q: letters, digits, '_', '.' and '-', starting with a letter or digit", what, name)
	}
	return nil
}

// ValidateDriver checks the optional driver flag of `network create` and
// `volume create`. An empty value means "the runtime's default".
func ValidateDriver(driver string) error {
	driver = strings.TrimSpace(driver)
	if driver == "" {
		return nil
	}
	if len(driver) > 64 {
		return fmt.Errorf("container: driver %q is longer than 64 characters", driver)
	}
	if !driverRe.MatchString(driver) {
		return fmt.Errorf("container: refusing driver %q: lower case letters, digits, '_', '.' and '-' only", driver)
	}
	return nil
}

// ValidateSubnet checks the optional --subnet of `network create`. It has to
// be a CIDR: docker refuses anything else anyway, and checking here keeps a
// half-typed subnet from arming a confirmation strip.
func ValidateSubnet(subnet string) error {
	subnet = strings.TrimSpace(subnet)
	if subnet == "" {
		return nil
	}
	if len(subnet) > 64 {
		return fmt.Errorf("container: subnet %q is longer than 64 characters", subnet)
	}
	if strings.ContainsAny(subnet, "\x00\r\n") {
		return fmt.Errorf("container: subnet must be one address range (no newline or NUL)")
	}
	if _, _, err := net.ParseCIDR(subnet); err != nil {
		return fmt.Errorf("container: subnet %q is not a CIDR address range (want e.g. 172.30.0.0/24)", subnet)
	}
	return nil
}

// ValidateHostPath checks a path the remote command opens itself. `docker
// config create` reads the config's content from a file on the host: hufu-ssh
// names the file and never carries its content, so a newline or NUL (which
// would end the quoting's protection or split the command) is refused here and
// the string only ever reaches argv.
func ValidateHostPath(what, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("container: a %s path is required", what)
	}
	if len(path) > 4096 {
		return fmt.Errorf("container: %s path is longer than 4096 characters", what)
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return fmt.Errorf("container: %s path must be one path (no newline or NUL)", what)
	}
	return nil
}

// ConfigSupported reports whether a backend has the swarm `config` commands.
// Only docker does: a config is a swarm object, podman has no equivalent, and
// kubectl is not a container runtime.
func ConfigSupported(b Backend) bool { return b == BackendDocker }

// swarmUnavailablePhrases are the answers docker gives when `docker config` is
// used on a host that is not a swarm manager. They are matched case
// insensitively against the whole failure text, because the phrase sits in the
// daemon's sentence, not at its start.
var swarmUnavailablePhrases = []string{
	"not a swarm manager",
	"not part of a swarm",
	"swarm mode is not active",
	"swarm mode is disabled",
}

// IsSwarmUnavailable reports whether a failed config command failed only
// because this host is not a swarm manager. That is the normal state of a
// single host docker install and the pane answers it with a note, not with the
// red error line.
func IsSwarmUnavailable(out string) bool {
	lower := strings.ToLower(out)
	for _, p := range swarmUnavailablePhrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// NetworksCommand builds `network ls` with the tab separated format
// (read-only).
func NetworksCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " network ls --format '" + networkFormat + "'", nil
}

// VolumesCommand builds `volume ls` with the tab separated format (read-only).
func VolumesCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " volume ls --format '" + volumeFormat + "'", nil
}

// ConfigsCommand builds `docker config ls` (read-only). A backend without
// config objects is refused here; the pane checks ConfigSupported first and
// shows its own note, so this error is the second line of defence.
func ConfigsCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if !ConfigSupported(b) {
		return "", fmt.Errorf("container: backend %s has no `config` command (a docker config is a swarm resource)", string(b))
	}
	return exe + " config ls --format '" + configFormat + "'", nil
}

// NetworkCreateCommand builds `network create [--driver '<d>'] [--subnet
// '<cidr>'] '<name>'`. The flags come before the name, the way docker
// documents them.
func NetworkCreateCommand(b Backend, name, driver, subnet string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if err := ValidateResourceName("network", name); err != nil {
		return "", err
	}
	if err := ValidateDriver(driver); err != nil {
		return "", err
	}
	if err := ValidateSubnet(subnet); err != nil {
		return "", err
	}
	cmd := exe + " network create"
	if d := strings.TrimSpace(driver); d != "" {
		cmd += " --driver " + Quote(d)
	}
	if s := strings.TrimSpace(subnet); s != "" {
		cmd += " --subnet " + Quote(s)
	}
	return cmd + " " + Quote(name), nil
}

// VolumeCreateCommand builds `volume create [--driver '<d>'] '<name>'`.
func VolumeCreateCommand(b Backend, name, driver string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if err := ValidateResourceName("volume", name); err != nil {
		return "", err
	}
	if err := ValidateDriver(driver); err != nil {
		return "", err
	}
	cmd := exe + " volume create"
	if d := strings.TrimSpace(driver); d != "" {
		cmd += " --driver " + Quote(d)
	}
	return cmd + " " + Quote(name), nil
}

// ConfigCreateCommand builds `docker config create '<name>' '<host path>'`: the
// content comes from that file on the host, so hufu-ssh never reads it.
func ConfigCreateCommand(b Backend, name, path string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if !ConfigSupported(b) {
		return "", fmt.Errorf("container: backend %s has no `config` command (a docker config is a swarm resource)", string(b))
	}
	name = strings.TrimSpace(name)
	if err := ValidateResourceName("config", name); err != nil {
		return "", err
	}
	path = strings.TrimSpace(path)
	if err := ValidateHostPath("config file", path); err != nil {
		return "", err
	}
	return exe + " config create " + Quote(name) + " " + Quote(path), nil
}

// NetworkRemoveCommand, VolumeRemoveCommand and ConfigRemoveCommand build the
// three `rm` verbs. None of them carries -f: a network with attached
// containers is refused by the runtime, so removing one is always
// disconnect-then-rm, never one silent call.
func NetworkRemoveCommand(b Backend, name string) (string, error) {
	return resourceRemoveCommand(b, "network", "network", name)
}

func VolumeRemoveCommand(b Backend, name string) (string, error) {
	return resourceRemoveCommand(b, "volume", "volume", name)
}

func ConfigRemoveCommand(b Backend, name string) (string, error) {
	if !ConfigSupported(b) {
		return "", fmt.Errorf("container: backend %s has no `config` command (a docker config is a swarm resource)", string(b))
	}
	return resourceRemoveCommand(b, "config", "config", name)
}

// resourceRemoveCommand is the shared `rm` builder: <exe> <object> rm '<name>'.
func resourceRemoveCommand(b Backend, object, what, name string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if err := ValidateResourceName(what, name); err != nil {
		return "", err
	}
	return exe + " " + object + " rm " + Quote(name), nil
}

// VolumePruneCommand builds `volume prune -f`, which deletes every volume no
// container uses. -f is there because the pane's confirmation strip is the
// question docker would otherwise ask on the terminal, which a one-shot exec
// has no way to answer.
func VolumePruneCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " volume prune -f", nil
}

// VolumeInspectCommand builds `volume inspect '<name>'` (read-only).
func VolumeInspectCommand(b Backend, name string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if err := ValidateResourceName("volume", name); err != nil {
		return "", err
	}
	return exe + " volume inspect " + Quote(name), nil
}

// ParseNetworks splits the tab separated output of NetworksCommand. Same rule
// as ParseList: a line with the wrong number of fields is an error that
// carries the raw text, so a version whose formatter answers differently is
// visible instead of silently empty. A row whose name this pane cannot act on
// (and a header row, should a version print one) is skipped.
func ParseNetworks(out string) ([]Network, error) {
	var rows []Network
	for n, line := range splitLines(out) {
		f, err := fields(line, 3, fmt.Sprintf("network list line %d", n+1))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(f[1])
		if strings.EqualFold(name, "NAME") || ValidateResourceName("network", name) != nil {
			continue
		}
		rows = append(rows, Network{ID: strings.TrimSpace(f[0]), Name: name, Driver: strings.TrimSpace(f[2])})
	}
	return rows, nil
}

// ParseVolumes splits the tab separated output of VolumesCommand.
func ParseVolumes(out string) ([]Volume, error) {
	var rows []Volume
	for n, line := range splitLines(out) {
		f, err := fields(line, 2, fmt.Sprintf("volume list line %d", n+1))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(f[0])
		if strings.EqualFold(name, "NAME") || ValidateResourceName("volume", name) != nil {
			continue
		}
		rows = append(rows, Volume{Name: name, Driver: strings.TrimSpace(f[1])})
	}
	return rows, nil
}

// ParseConfigs splits the tab separated output of ConfigsCommand.
func ParseConfigs(out string) ([]Config, error) {
	var rows []Config
	for n, line := range splitLines(out) {
		f, err := fields(line, 3, fmt.Sprintf("config list line %d", n+1))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(f[1])
		if strings.EqualFold(name, "NAME") || ValidateResourceName("config", name) != nil {
			continue
		}
		rows = append(rows, Config{
			ID:        strings.TrimSpace(f[0]),
			Name:      name,
			CreatedAt: strings.TrimSpace(f[2]),
		})
	}
	return rows, nil
}

// ParseVolumeInspect reads the JSON `volume inspect` prints. Both runtimes
// print a one element array of an object; a run that prints nothing, an empty
// array or a body that is not JSON is an error, so the pane can say why the
// summary is missing instead of drawing an empty card.
func ParseVolumeInspect(out string) (VolumeDetail, error) {
	var list []struct {
		Name       string `json:"Name"`
		Driver     string `json:"Driver"`
		Scope      string `json:"Scope"`
		Mountpoint string `json:"Mountpoint"`
		CreatedAt  string `json:"CreatedAt"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &list); err != nil {
		return VolumeDetail{}, fmt.Errorf("container: volume inspect output is not JSON: %v", err)
	}
	if len(list) == 0 {
		return VolumeDetail{}, fmt.Errorf("container: volume inspect answered with no volume")
	}
	v := list[0]
	return VolumeDetail{
		Name:       strings.TrimSpace(v.Name),
		Driver:     strings.TrimSpace(v.Driver),
		Scope:      strings.TrimSpace(v.Scope),
		Mountpoint: strings.TrimSpace(v.Mountpoint),
		CreatedAt:  strings.TrimSpace(v.CreatedAt),
	}, nil
}
