package container

import (
	"strings"
	"testing"
)

// A `network ls --format` answer: dockers and podman print the same three
// tab separated fields.
const (
	networksFixture = "1a2b3c4d5e6f\tapp-net\tbridge\n" +
		"9f8e7d6c5b4a\thost-net\thost\n" +
		"ffeeddccbbaa\tweave-net\tweave\n"
	volumesFixture = "app-data\tlocal\n" +
		"pgdata\tlocal\n"
	configsFixture = "cfg111\tapp-config\t2024-05-02 09:00:00 +0000 UTC\n" +
		"cfg222\ttls-cert\t2024-04-30 08:00:00 +0000 UTC\n"
	// Both runtimes answer `volume inspect` with a one element JSON array.
	volumeInspectFixture = `[{"CreatedAt":"2024-05-02T09:00:00Z","Driver":"local",` +
		`"Labels":null,"Mountpoint":"/var/lib/docker/volumes/app-data/_data",` +
		`"Name":"app-data","Options":null,"Scope":"local"}]`
)

func TestResourceListCommands(t *testing.T) {
	cases := []struct {
		name string
		fn   func(Backend) (string, error)
		want string
	}{
		{"networks docker", NetworksCommand, `docker network ls --format '{{.ID}}\t{{.Name}}\t{{.Driver}}'`},
		{"networks podman", NetworksCommand, ""},
		{"volumes docker", VolumesCommand, `docker volume ls --format '{{.Name}}\t{{.Driver}}'`},
		{"configs docker", ConfigsCommand, `docker config ls --format '{{.ID}}\t{{.Name}}\t{{.CreatedAt}}'`},
	}
	for _, tc := range cases {
		backend := BackendDocker
		if tc.name == "networks podman" {
			backend = BackendPodman
			tc.want = `podman network ls --format '{{.ID}}\t{{.Name}}\t{{.Driver}}'`
		}
		got, err := tc.fn(backend)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// podman has no config: the list builder refuses it instead of running a
	// command that can only print "unrecognized command".
	if _, err := ConfigsCommand(BackendPodman); err == nil {
		t.Fatal("podman config ls must be refused")
	}
	// kubectl is not a container runtime.
	if _, err := NetworksCommand(BackendKubectl); err == nil {
		t.Fatal("kubectl network ls must be refused")
	}
}

func TestNetworkCreateCommand(t *testing.T) {
	got, err := NetworkCreateCommand(BackendDocker, "app-net", "bridge", "172.30.0.0/24")
	if err != nil {
		t.Fatalf("full: %v", err)
	}
	if want := `docker network create --driver 'bridge' --subnet '172.30.0.0/24' 'app-net'`; got != want {
		t.Fatalf("full: got %q, want %q", got, want)
	}
	got, err = NetworkCreateCommand(BackendPodman, "app-net", "", "")
	if err != nil {
		t.Fatalf("bare: %v", err)
	}
	if want := `podman network create 'app-net'`; got != want {
		t.Fatalf("bare: got %q, want %q", got, want)
	}
	got, err = NetworkCreateCommand(BackendDocker, " app-net ", "", "fd00::/64")
	if err != nil {
		t.Fatalf("ipv6: %v", err)
	}
	if want := `docker network create --subnet 'fd00::/64' 'app-net'`; got != want {
		t.Fatalf("ipv6: got %q, want %q", got, want)
	}

	bad := []struct{ name, driver, subnet string }{
		{"", "", ""},                      // no name
		{"app net", "", ""},               // space
		{"-appnet", "", ""},               // would parse as a flag
		{"app-net;rm -rf /", "", ""},      // shell metacharacters
		{"app-net", "br idge", ""},        // bad driver
		{"app-net", "bridge\nhost", ""},   // newline inside the driver
		{"app-net", "", "172.30.0.0"},     // not a CIDR
		{"app-net", "", "172.30.0.0/99x"}, // not a CIDR
		{strings.Repeat("a", 129), "", ""},
	}
	for i, tc := range bad {
		if _, err := NetworkCreateCommand(BackendDocker, tc.name, tc.driver, tc.subnet); err == nil {
			t.Errorf("bad case %d (%+v) must be refused", i, tc)
		}
	}
}

func TestVolumeAndConfigCreateCommands(t *testing.T) {
	got, err := VolumeCreateCommand(BackendDocker, "app-data", "local")
	if err != nil {
		t.Fatalf("volume: %v", err)
	}
	if want := `docker volume create --driver 'local' 'app-data'`; got != want {
		t.Fatalf("volume: got %q, want %q", got, want)
	}
	if _, err := VolumeCreateCommand(BackendDocker, "app-data", "Local"); err == nil {
		t.Fatal("an upper case driver name must be refused")
	}

	got, err = ConfigCreateCommand(BackendDocker, "app-config", "/etc/nginx/nginx.conf")
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if want := `docker config create 'app-config' '/etc/nginx/nginx.conf'`; got != want {
		t.Fatalf("config: got %q, want %q", got, want)
	}
	// A path with a single quote is quoted POSIX style, never left to end its
	// own quoting.
	got, err = ConfigCreateCommand(BackendDocker, "app-config", "/srv/it's/nginx.conf")
	if err != nil {
		t.Fatalf("config quote: %v", err)
	}
	if !strings.Contains(got, `'/srv/it'\''s/nginx.conf'`) {
		t.Fatalf("config quote: %q is not POSIX quoted", got)
	}

	// config belongs to swarm: podman has no such object.
	if _, err := ConfigCreateCommand(BackendPodman, "app-config", "/etc/x.conf"); err == nil {
		t.Fatal("podman config create must be refused")
	}
	// No path, a newline in the path, and a hostile name are all refused
	// before a command exists.
	for _, tc := range []struct{ name, path string }{
		{"app-config", ""},
		{"app-config", "/etc/x.conf\nrm -rf /"},
		{"app-config\x00", "/etc/x.conf"},
		{"app config", "/etc/x.conf"},
	} {
		if _, err := ConfigCreateCommand(BackendDocker, tc.name, tc.path); err == nil {
			t.Errorf("config %+v must be refused", tc)
		}
	}
}

func TestResourceRemovePruneAndInspectCommands(t *testing.T) {
	cases := []struct {
		name string
		got  string
		err  error
		want string
	}{
		{"network rm", "", nil, `docker network rm 'app-net'`},
		{"volume rm", "", nil, `docker volume rm 'app-data'`},
		{"config rm", "", nil, `docker config rm 'app-config'`},
		{"volume prune", "", nil, `docker volume prune -f`},
		{"volume inspect", "", nil, `docker volume inspect 'app-data'`},
	}
	cases[0].got, cases[0].err = NetworkRemoveCommand(BackendDocker, "app-net")
	cases[1].got, cases[1].err = VolumeRemoveCommand(BackendDocker, "app-data")
	cases[2].got, cases[2].err = ConfigRemoveCommand(BackendDocker, "app-config")
	cases[3].got, cases[3].err = VolumePruneCommand(BackendDocker)
	cases[4].got, cases[4].err = VolumeInspectCommand(BackendDocker, "app-data")
	for _, tc := range cases {
		if tc.err != nil {
			t.Errorf("%s: %v", tc.name, tc.err)
			continue
		}
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
		// No -f on a remove: a network or volume in use is refused by the
		// runtime instead of being torn out silently.
		if strings.Contains(tc.got, " rm -f ") {
			t.Errorf("%s: must not force: %q", tc.name, tc.got)
		}
	}
	// podman answers the same five verbs.
	if got, err := VolumePruneCommand(BackendPodman); err != nil || got != "podman volume prune -f" {
		t.Fatalf("podman prune = %q, %v", got, err)
	}
	if _, err := ConfigRemoveCommand(BackendPodman, "app-config"); err == nil {
		t.Fatal("podman config rm must be refused")
	}
	// A hostile reference never reaches the argv.
	for _, ref := range []string{"", "app'; rm -rf /", "-app-net", "app net"} {
		if _, err := NetworkRemoveCommand(BackendDocker, ref); err == nil {
			t.Errorf("network rm %q must be refused", ref)
		}
		if _, err := VolumeInspectCommand(BackendDocker, ref); err == nil {
			t.Errorf("volume inspect %q must be refused", ref)
		}
	}
}

func TestParseResourceLists(t *testing.T) {
	nets, err := ParseNetworks(networksFixture)
	if err != nil {
		t.Fatalf("networks: %v", err)
	}
	if len(nets) != 3 || nets[0].Name != "app-net" || nets[0].ID != "1a2b3c4d5e6f" || nets[0].Driver != "bridge" {
		t.Fatalf("networks = %+v", nets)
	}
	vols, err := ParseVolumes(volumesFixture)
	if err != nil {
		t.Fatalf("volumes: %v", err)
	}
	if len(vols) != 2 || vols[1].Name != "pgdata" || vols[1].Driver != "local" {
		t.Fatalf("volumes = %+v", vols)
	}
	cfgs, err := ParseConfigs(configsFixture)
	if err != nil {
		t.Fatalf("configs: %v", err)
	}
	if len(cfgs) != 2 || cfgs[0].Name != "app-config" || cfgs[0].CreatedAt != "2024-05-02 09:00:00 +0000 UTC" {
		t.Fatalf("configs = %+v", cfgs)
	}

	// An empty answer is an empty list, not an error.
	for _, out := range []string{"", "\n", "  \n"} {
		if rows, err := ParseNetworks(out); err != nil || len(rows) != 0 {
			t.Fatalf("ParseNetworks(%q) = %+v, %v", out, rows, err)
		}
	}
	// A header row (a version that prints one anyway) is not a row, and a name
	// the pane could not act on is skipped rather than offered as a button.
	nets, err = ParseNetworks("ID\tNAME\tDRIVER\n1a\tok-net\tbridge\n2b\tbad net\tbridge\n")
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	if len(nets) != 1 || nets[0].Name != "ok-net" {
		t.Fatalf("header rows = %+v", nets)
	}
	// A short line is an error that carries what arrived.
	if _, err := ParseNetworks("1a2b\tapp-net\n"); err == nil {
		t.Fatal("a line with two fields must be refused")
	}
	if _, err := ParseVolumes("app-data\tlocal\textra\n"); err == nil {
		t.Fatal("a line with three fields must be refused")
	}
	if _, err := ParseConfigs("only-one-field\n"); err == nil {
		t.Fatal("a one field config row must be refused")
	}
}

func TestParseVolumeInspect(t *testing.T) {
	d, err := ParseVolumeInspect(volumeInspectFixture)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if d.Name != "app-data" || d.Driver != "local" || d.Scope != "local" ||
		d.Mountpoint != "/var/lib/docker/volumes/app-data/_data" || d.CreatedAt != "2024-05-02T09:00:00Z" {
		t.Fatalf("detail = %+v", d)
	}
	// podman prints the same shape with its own mountpoint.
	podman := `[{"Name":"pgdata","Driver":"local","Mountpoint":"/var/lib/containers/storage/volumes/pgdata/_data","CreatedAt":"2024-05-01T10:00:00Z","Scope":"local"}]`
	d, err = ParseVolumeInspect(podman)
	if err != nil {
		t.Fatalf("podman: %v", err)
	}
	if d.Mountpoint != "/var/lib/containers/storage/volumes/pgdata/_data" {
		t.Fatalf("podman detail = %+v", d)
	}
	for _, bad := range []string{"", "[]", "Error: no such volume", "[{"} {
		if _, err := ParseVolumeInspect(bad); err == nil {
			t.Errorf("ParseVolumeInspect(%q) must fail", bad)
		}
	}
}

func TestIsSwarmUnavailable(t *testing.T) {
	// The message a single host docker answers `docker config ls` with.
	real := `exit 1: Error response from daemon: This node is not a swarm manager. ` +
		`Use "docker swarm init" or "docker swarm join" to connect this node to swarm and try again.`
	if !IsSwarmUnavailable(real) {
		t.Fatalf("the real docker message must be recognised: %q", real)
	}
	if !IsSwarmUnavailable("Error: this node is not part of a swarm") {
		t.Fatal("podman/docker wording must be recognised")
	}
	if !IsSwarmUnavailable("Swarm mode is not active") {
		t.Fatal("the case insensitive wording must be recognised")
	}
	// A real failure is not folded into the note.
	for _, other := range []string{
		"",
		"exit 127: docker: command not found",
		"exit 1: permission denied while trying to connect to the Docker daemon socket",
	} {
		if IsSwarmUnavailable(other) {
			t.Errorf("%q must not read as an unavailable swarm", other)
		}
	}
	if !ConfigSupported(BackendDocker) || ConfigSupported(BackendPodman) || ConfigSupported(BackendKubectl) {
		t.Fatal("config is a docker only resource")
	}
}
