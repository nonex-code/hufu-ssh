package container

import (
	"encoding/json"
	"strings"
	"testing"
)

// opsInspectJSON is a plain nginx style container: a published port, an
// environment, a bind mount and a named volume, a restart policy, an entrypoint
// of one argument and a command. It is the fixture every rebuild test starts
// from, and each refusal test flips exactly one field of it.
const opsInspectJSON = `[{
  "Id": "a1b2c3d4e5f6a7b8",
  "Name": "/web",
  "Config": {
    "Image": "nginx:1.25",
    "Env": ["A=1", "PATH=/usr/bin"],
    "Cmd": ["nginx", "-g", "daemon off;"],
    "Entrypoint": ["/docker-entrypoint.sh"],
    "User": "",
    "WorkingDir": "/srv",
    "Labels": {}
  },
  "HostConfig": {
    "PortBindings": {"80/tcp": [{"HostIp": "0.0.0.0", "HostPort": "8080"}], "53/udp": null},
    "RestartPolicy": {"Name": "unless-stopped", "MaximumRetryCount": 0},
    "Binds": ["/srv/a:/data"],
    "Mounts": [{"Type": "bind", "Source": "/srv/a", "Target": "/data"}],
    "NetworkMode": "bridge",
    "IpcMode": "private",
    "LogConfig": {"Type": "json-file"},
    "MemorySwap": -1,
    "ShmSize": 67108864
  },
  "Mounts": [
    {"Type": "bind", "Source": "/srv/a", "Destination": "/data", "RW": false},
    {"Type": "volume", "Name": "appdata", "Source": "/var/lib/docker/volumes/appdata/_data", "Destination": "/var/lib/app", "RW": true}
  ]
}]`

func opsInspect(t *testing.T) InspectContainer {
	t.Helper()
	ins, err := ParseInspect(opsInspectJSON)
	if err != nil {
		t.Fatalf("ParseInspect: %v", err)
	}
	return ins
}

func TestParseInspectAcceptsArrayAndObject(t *testing.T) {
	ins := opsInspect(t)
	if ins.ContainerName() != "web" {
		t.Fatalf("name = %q", ins.ContainerName())
	}
	if ins.Config.Image != "nginx:1.25" || len(ins.Mounts) != 2 {
		t.Fatalf("inspect = %+v", ins)
	}
	// A bare object (a runtime that prints one) parses too.
	one, err := ParseInspect(strings.TrimSuffix(strings.TrimPrefix(opsInspectJSON, "["), "]"))
	if err != nil || one.ContainerName() != "web" {
		t.Fatalf("object form: %v %+v", err, one)
	}
	for _, bad := range []string{"", "  ", "not json", "[]"} {
		if _, err := ParseInspect(bad); err == nil {
			t.Errorf("ParseInspect(%q) must fail", bad)
		}
	}
}

func TestRunCommandBuildsEveryField(t *testing.T) {
	got, err := RunCommand(BackendDocker, RunSpec{
		Image:   "nginx:1.25",
		Name:    "web",
		Ports:   []string{"8080:80", "127.0.0.1:8443:443/tcp"},
		Env:     []string{"A=1", "B=x y"},
		Volumes: []string{"/srv/www:/usr/share/nginx/html:ro", "data:/data"},
		Restart: "on-failure:3",
		Command: []string{"nginx", "-g", "daemon off;"},
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	want := "docker run -d --name 'web' -p '8080:80' -p '127.0.0.1:8443:443/tcp' " +
		"-e 'A=1' -e 'B=x y' -v '/srv/www:/usr/share/nginx/html:ro' -v 'data:/data' " +
		"--restart 'on-failure:3' 'nginx:1.25' 'nginx' '-g' 'daemon off;'"
	if got != want {
		t.Fatalf("RunCommand = %q\nwant %q", got, want)
	}
	// The bare minimum: image only, no flag at all.
	got, err = RunCommand(BackendPodman, RunSpec{Image: "redis:7"})
	if err != nil || got != "podman run -d 'redis:7'" {
		t.Fatalf("minimal RunCommand = %q (%v)", got, err)
	}
}

// A value that tries to end its own quoting stays inside the quotes it was
// given: the escaped single quote is what stops a second command.
func TestRunCommandQuotesHostileValues(t *testing.T) {
	got, err := RunCommand(BackendDocker, RunSpec{
		Image:   "nginx:1.25",
		Name:    "web",
		Env:     []string{"A=x'; rm -rf / #"},
		Volumes: []string{"/srv/$(id):/data"},
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if !strings.Contains(got, `-e 'A=x'\''; rm -rf / #'`) {
		t.Fatalf("the environment value was not escaped: %q", got)
	}
	if !strings.Contains(got, `-v '/srv/$(id):/data'`) {
		t.Fatalf("the mount was not quoted: %q", got)
	}
	if strings.Contains(got, "rm -rf / #") && !strings.Contains(got, `'\''`) {
		t.Fatalf("a hostile value escaped its quoting: %q", got)
	}
}

func TestRunCommandRefusesBadFields(t *testing.T) {
	cases := []struct {
		name string
		spec RunSpec
		want string
	}{
		{"no image", RunSpec{Name: "web"}, "image reference"},
		{"image with a shell", RunSpec{Image: "nginx; rm -rf /"}, "refusing image reference"},
		{"image with a newline", RunSpec{Image: "nginx\nsh"}, "no newline"},
		{"bad name", RunSpec{Image: "nginx", Name: "-rf"}, "refusing"},
		{"bad port", RunSpec{Image: "nginx", Ports: []string{"8080:"}}, "端口"},
		{"port out of range", RunSpec{Image: "nginx", Ports: []string{"70000:80"}}, "65535"},
		{"port proto", RunSpec{Image: "nginx", Ports: []string{"8080:80/icmp"}}, "协议"},
		{"port ipv6", RunSpec{Image: "nginx", Ports: []string{"::1:8080:80"}}, "IPv4"},
		{"port range mismatch", RunSpec{Image: "nginx", Ports: []string{"8000-8009:80-81"}}, "数量不同"},
		{"env without =", RunSpec{Image: "nginx", Env: []string{"A"}}, "名字=值"},
		{"env bad key", RunSpec{Image: "nginx", Env: []string{"1A=1"}}, "环境变量名"},
		{"env injection", RunSpec{Image: "nginx", Env: []string{"A=1\nrm -rf /"}}, "换行"},
		{"mount one part", RunSpec{Image: "nginx", Volumes: []string{"/data"}}, "源:目标"},
		{"mount relative target", RunSpec{Image: "nginx", Volumes: []string{"/srv:data"}}, "以 / 开头"},
		{"mount bad mode", RunSpec{Image: "nginx", Volumes: []string{"/srv:/data:rwx"}}, "不认识"},
		{"restart unknown", RunSpec{Image: "nginx", Restart: "sometimes"}, "重启策略"},
		{"restart count on always", RunSpec{Image: "nginx", Restart: "always:3"}, "on-failure"},
		{"command newline", RunSpec{Image: "nginx", Command: []string{"a\nb"}}, "换行"},
		{"bad user", RunSpec{Image: "nginx", User: "a b"}, "用户"},
		{"relative workdir", RunSpec{Image: "nginx", Workdir: "srv"}, "以 / 开头"},
	}
	for _, tc := range cases {
		if _, err := RunCommand(BackendDocker, tc.spec); err == nil {
			t.Errorf("%s: RunCommand must refuse", tc.name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not say %q", tc.name, err.Error(), tc.want)
		}
	}
}

func TestPortMapValidation(t *testing.T) {
	ok := []string{"80", "8080:80", "127.0.0.1:8080:80", "8000-8010:9000-9010", "53:53/udp", "0.0.0.0:9090:9090/tcp"}
	for _, spec := range ok {
		if err := ValidatePortMap(spec); err != nil {
			t.Errorf("ValidatePortMap(%q) = %v, want ok", spec, err)
		}
	}
	bad := []string{"", "0:80", "-1:80", "8080:", "a:80", "1.2.3.4.5:8080:80", "300.0.0.1:8080:80", "80/tcp/udp", "8000-8010:9000-9005"}
	for _, spec := range bad {
		if err := ValidatePortMap(spec); err == nil {
			t.Errorf("ValidatePortMap(%q) must fail", spec)
		}
	}
}

func TestSplitCommandArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"nginx -g 'daemon off;'", []string{"nginx", "-g", "daemon off;"}},
		{`sh -c "echo a && echo b"`, []string{"sh", "-c", "echo a && echo b"}},
		{"a\\ b c", []string{"a b", "c"}},
		{"'' x", []string{"", "x"}},
	}
	for _, tc := range cases {
		got, err := SplitCommandArgs(tc.in)
		if err != nil {
			t.Fatalf("SplitCommandArgs(%q): %v", tc.in, err)
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("SplitCommandArgs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := SplitCommandArgs("sh -c 'unclosed"); err == nil {
		t.Error("an unbalanced quote must be refused")
	}
}

func TestSingleVerbCommands(t *testing.T) {
	cases := []struct {
		name string
		got  func(t *testing.T) (string, error)
		want string
	}{
		{"import with a name", func(t *testing.T) (string, error) {
			return ImportCommand(BackendDocker, "/tmp/rootfs.tar", "web")
		}, "docker import '/tmp/rootfs.tar' 'web'"},
		{"import without a name", func(t *testing.T) (string, error) {
			return ImportCommand(BackendPodman, "/tmp/rootfs.tar", "")
		}, "podman import '/tmp/rootfs.tar'"},
		{"commit", func(t *testing.T) (string, error) {
			return CommitCommand(BackendDocker, "web", "registry.local/web:snap1")
		}, "docker commit 'web' 'registry.local/web:snap1'"},
		{"export", func(t *testing.T) (string, error) {
			return ExportCommand(BackendDocker, "web", "/srv/backup/web.tar")
		}, "docker export 'web' -o '/srv/backup/web.tar'"},
		{"update all three", func(t *testing.T) (string, error) {
			return UpdateCommand(BackendDocker, "web", UpdateSpec{Restart: "always", CPUs: "1.5", Memory: "512m"})
		}, "docker update --restart 'always' --cpus '1.5' --memory '512m' 'web'"},
		{"update restart only", func(t *testing.T) (string, error) {
			return UpdateCommand(BackendPodman, "web", UpdateSpec{Restart: "no"})
		}, "podman update --restart 'no' 'web'"},
		{"rename", func(t *testing.T) (string, error) {
			return RenameCommand(BackendDocker, "web", "web-old")
		}, "docker rename 'web' 'web-old'"},
		{"inspect", func(t *testing.T) (string, error) {
			return InspectCommand(BackendPodman, "web")
		}, "podman inspect 'web'"},
	}
	for _, tc := range cases {
		got, err := tc.got(t)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}

	bad := []struct {
		name string
		got  func() (string, error)
	}{
		{"import relative path", func() (string, error) { return ImportCommand(BackendDocker, "rootfs.tar", "") }},
		{"import injection", func() (string, error) { return ImportCommand(BackendDocker, "/tmp/x.tar'\nrm -rf /", "") }},
		{"import bad name", func() (string, error) { return ImportCommand(BackendDocker, "/tmp/x.tar", "a b") }},
		{"commit bad tag", func() (string, error) { return CommitCommand(BackendDocker, "web", "web; id") }},
		{"commit bad ref", func() (string, error) { return CommitCommand(BackendDocker, "", "web:1") }},
		{"export relative", func() (string, error) { return ExportCommand(BackendDocker, "web", "backup.tar") }},
		{"export no path", func() (string, error) { return ExportCommand(BackendDocker, "web", " ") }},
		{"update nothing", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{}) }},
		{"update bad cpus", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{CPUs: "many"}) }},
		{"update zero cpus", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{CPUs: "0"}) }},
		{"update bad memory", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{Memory: "lots"}) }},
		{"update memory unit only", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{Memory: "m"}) }},
		{"update bad restart", func() (string, error) { return UpdateCommand(BackendDocker, "web", UpdateSpec{Restart: "often"}) }},
		{"rename to itself", func() (string, error) { return RenameCommand(BackendDocker, "web", "web") }},
		{"rename to a flag", func() (string, error) { return RenameCommand(BackendDocker, "web", "--all") }},
		{"inspect without a ref", func() (string, error) { return InspectCommand(BackendDocker, "  ") }},
		{"kubectl is not a container backend", func() (string, error) { return InspectCommand(BackendKubectl, "web") }},
	}
	for _, tc := range bad {
		if got, err := tc.got(); err == nil {
			t.Errorf("%s: must be refused, got %q", tc.name, got)
		}
	}
}

func TestRebuildSpecReadsTheContainerBack(t *testing.T) {
	spec, err := RebuildSpec(opsInspect(t))
	if err != nil {
		t.Fatalf("RebuildSpec: %v", err)
	}
	if spec.Name != "web" || spec.Image != "nginx:1.25" {
		t.Fatalf("spec = %+v", spec)
	}
	if strings.Join(spec.Ports, ",") != "8080:80/tcp" {
		t.Errorf("ports = %v, want the published port only", spec.Ports)
	}
	if strings.Join(spec.Env, ",") != "A=1,PATH=/usr/bin" {
		t.Errorf("env = %v", spec.Env)
	}
	if strings.Join(spec.Volumes, ",") != "/srv/a:/data:ro,appdata:/var/lib/app" {
		t.Errorf("volumes = %v", spec.Volumes)
	}
	if spec.Restart != "unless-stopped" || spec.Entrypoint != "/docker-entrypoint.sh" {
		t.Errorf("restart = %q entrypoint = %q", spec.Restart, spec.Entrypoint)
	}
	if spec.Workdir != "/srv" || strings.Join(spec.Command, " ") != "nginx -g daemon off;" {
		t.Errorf("workdir = %q command = %v", spec.Workdir, spec.Command)
	}
}

// Everything a rebuild can replay is replayed instead of dropped, and each of
// these fields is read from where the runtime actually puts it.
func TestRebuildSpecRestoresTheRestOfTheConfig(t *testing.T) {
	ins := opsInspect(t)
	ins.Config.StopSignal = "SIGQUIT"
	timeout := 20
	ins.Config.StopTimeout = &timeout
	ins.Config.Hostname = "web01"
	ins.Config.Domainname = "example.local"
	ins.Config.Labels = map[string]string{"maintainer": "team", "com.example.app": "web"}
	ins.Mounts[0].Propagation = "rshared"

	spec, err := RebuildSpec(ins)
	if err != nil {
		t.Fatalf("RebuildSpec: %v", err)
	}
	if spec.StopSignal != "SIGQUIT" || spec.StopTimeout != 20 {
		t.Errorf("stop signal/timeout = %q / %d", spec.StopSignal, spec.StopTimeout)
	}
	if spec.Hostname != "web01" || spec.Domainname != "example.local" {
		t.Errorf("hostname/domain = %q / %q", spec.Hostname, spec.Domainname)
	}
	if strings.Join(spec.Labels, ",") != "com.example.app=web,maintainer=team" {
		t.Errorf("labels = %v (want them sorted)", spec.Labels)
	}
	if strings.Join(spec.Volumes, ",") != "/srv/a:/data:ro,rshared,appdata:/var/lib/app" {
		t.Errorf("volumes = %v", spec.Volumes)
	}

	cmd, err := UpgradeCommand(BackendDocker, ins)
	if err != nil {
		t.Fatalf("UpgradeCommand: %v", err)
	}
	for _, want := range []string{
		"--name 'web' --hostname 'web01' --domainname 'example.local' -p '8080:80/tcp'",
		"-v '/srv/a:/data:ro,rshared'",
		"--label 'com.example.app=web' --label 'maintainer=team' --restart 'unless-stopped'",
		"--workdir '/srv' --stop-signal 'SIGQUIT' --stop-timeout '20' 'nginx:1.25'",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("the rebuilt command does not carry %q:\n%s", want, cmd)
		}
	}

	// A healthcheck of NONE is how the runtime writes "none": not a refusal.
	none := opsInspect(t)
	none.Config.Healthcheck = &InspectHealthcheck{Test: []string{"NONE"}}
	if _, err := RebuildSpec(none); err != nil {
		t.Fatalf("an inherited HEALTHCHECK NONE must not refuse the rebuild: %v", err)
	}
}

// The hostname docker derives itself is not replayed: it would pin the old
// container id as the new container's name, and on --network host the flag
// conflicts with the network mode.
func TestRebuildSkipsTheDerivedHostname(t *testing.T) {
	// The first 12 characters of the id: docker's own default.
	ins := opsInspect(t)
	ins.Config.Hostname = "a1b2c3d4e5f6"
	spec, err := RebuildSpec(ins)
	if err != nil {
		t.Fatalf("RebuildSpec: %v", err)
	}
	if spec.Hostname != "" {
		t.Errorf("the derived hostname was replayed: %q", spec.Hostname)
	}
	// --network host: docker writes the host's own name in there, and --hostname
	// is a conflicting option there.
	ins = opsInspect(t)
	ins.HostConfig.NetworkMode = "host"
	ins.Config.Hostname = "prod-host"
	spec, err = RebuildSpec(ins)
	if err != nil {
		t.Fatalf("RebuildSpec (host network): %v", err)
	}
	if spec.Hostname != "" {
		t.Errorf("a host network container replayed a hostname: %q", spec.Hostname)
	}
	// No hostname at all: nothing to say.
	ins = opsInspect(t)
	if spec, err = RebuildSpec(ins); err != nil || spec.Hostname != "" {
		t.Fatalf("plain container hostname = %q (%v)", spec.Hostname, err)
	}
}

// The rebuild-only flags are built and validated like every other field: a
// value that could read as a flag or carry a newline never reaches the command.
func TestRunCommandRebuildOnlyFlags(t *testing.T) {
	got, err := RunCommand(BackendDocker, RunSpec{
		Image:       "nginx:1.25",
		Name:        "web",
		Hostname:    "web01",
		Domainname:  "example.local",
		Labels:      []string{"com.example.app=web"},
		StopSignal:  "SIGQUIT",
		StopTimeout: 30,
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	want := "docker run -d --name 'web' --hostname 'web01' --domainname 'example.local' " +
		"--label 'com.example.app=web' --stop-signal 'SIGQUIT' --stop-timeout '30' 'nginx:1.25'"
	if got != want {
		t.Fatalf("RunCommand = %q\nwant %q", got, want)
	}
	bad := []struct {
		name string
		spec RunSpec
	}{
		{"signal as a flag", RunSpec{Image: "nginx", StopSignal: "-SIGKILL"}},
		{"signal with a shell", RunSpec{Image: "nginx", StopSignal: "SIGKILL; id"}},
		{"timeout too long", RunSpec{Image: "nginx", StopTimeout: 9999}},
		{"label without a value", RunSpec{Image: "nginx", Labels: []string{"justakey"}}},
		{"label with a newline", RunSpec{Image: "nginx", Labels: []string{"a=b\nc"}}},
		{"hostname with a slash", RunSpec{Image: "nginx", Hostname: "a/b"}},
		{"domainname as a flag", RunSpec{Image: "nginx", Domainname: "-x"}},
	}
	for _, tc := range bad {
		if out, err := RunCommand(BackendDocker, tc.spec); err == nil {
			t.Errorf("%s: must be refused, got %q", tc.name, out)
		}
	}
}

// Every configuration the rebuild cannot reproduce exactly is a refusal with a
// reason, never a silently dropped flag.
func TestRebuildSpecRefusesWhatItCannotRestore(t *testing.T) {
	cases := []struct {
		name  string
		patch func(*InspectContainer)
		want  string
	}{
		{"compose managed", func(ins *InspectContainer) {
			ins.Config.Labels = map[string]string{"com.docker.compose.project": "web"}
		}, "compose"},
		{"podman compose", func(ins *InspectContainer) {
			ins.Config.Labels = map[string]string{"io.podman.compose.project": "blog"}
		}, "compose"},
		{"privileged", func(ins *InspectContainer) { ins.HostConfig.Privileged = true }, "privileged"},
		{"cap add", func(ins *InspectContainer) { ins.HostConfig.CapAdd = []string{"NET_ADMIN"} }, "cap-add"},
		{"device", func(ins *InspectContainer) { ins.HostConfig.Devices = []json.RawMessage{json.RawMessage(`{}`)} }, "device"},
		{"security opt", func(ins *InspectContainer) { ins.HostConfig.SecurityOpt = []string{"seccomp=unconfined"} }, "security-opt"},
		{"sysctl", func(ins *InspectContainer) { ins.HostConfig.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"} }, "sysctl"},
		{"ulimit", func(ins *InspectContainer) { ins.HostConfig.Ulimits = []json.RawMessage{json.RawMessage(`{}`)} }, "ulimit"},
		{"tmpfs", func(ins *InspectContainer) { ins.HostConfig.Tmpfs = map[string]string{"/tmp": ""} }, "tmpfs"},
		{"add host", func(ins *InspectContainer) { ins.HostConfig.ExtraHosts = []string{"a:1.2.3.4"} }, "add-host"},
		{"dns", func(ins *InspectContainer) { ins.HostConfig.DNS = []string{"1.1.1.1"} }, "dns"},
		{"link", func(ins *InspectContainer) { ins.HostConfig.Links = []string{"db:db"} }, "link"},
		{"volumes from", func(ins *InspectContainer) { ins.HostConfig.VolumesFrom = []string{"db"} }, "volumes-from"},
		{"group add", func(ins *InspectContainer) { ins.HostConfig.GroupAdd = []string{"1000"} }, "group-add"},
		{"pid host", func(ins *InspectContainer) { ins.HostConfig.PidMode = "host" }, "--pid"},
		{"ipc host", func(ins *InspectContainer) { ins.HostConfig.IpcMode = "host" }, "--ipc"},
		{"uts host", func(ins *InspectContainer) { ins.HostConfig.UTSMode = "host" }, "--uts"},
		{"userns", func(ins *InspectContainer) { ins.HostConfig.UsernsMode = "host" }, "userns"},
		{"cgroup parent", func(ins *InspectContainer) { ins.HostConfig.CgroupParent = "docker.slice" }, "cgroup"},
		{"runtime", func(ins *InspectContainer) { ins.HostConfig.Runtime = "kata" }, "runtime"},
		{"read only rootfs", func(ins *InspectContainer) { ins.HostConfig.ReadonlyRootfs = true }, "read-only"},
		{"auto remove", func(ins *InspectContainer) { ins.HostConfig.AutoRemove = true }, "--rm"},
		{"init", func(ins *InspectContainer) { yes := true; ins.HostConfig.Init = &yes }, "--init"},
		// StopSignal / StopTimeout / Hostname / Domainname / Healthcheck are
		// Config fields: a check read from HostConfig would be an empty string
		// on every real host (the bug this case list now guards against).
		{"healthcheck", func(ins *InspectContainer) {
			ins.Config.Healthcheck = &InspectHealthcheck{Test: []string{"CMD-SHELL", "curl -f http://localhost/ || exit 1"}}
		}, "健康检查"},
		{"bad hostname", func(ins *InspectContainer) { ins.Config.Hostname = "bad host" }, "主机名"},
		{"bad label key", func(ins *InspectContainer) { ins.Config.Labels = map[string]string{"bad key": "v"} }, "标签名"},
		{"label with a newline", func(ins *InspectContainer) { ins.Config.Labels = map[string]string{"a": "x\ny"} }, "换行"},
		{"shm size", func(ins *InspectContainer) { ins.HostConfig.ShmSize = 1024 }, "shm-size"},
		{"log driver", func(ins *InspectContainer) { ins.HostConfig.LogConfig.Type = "fluentd" }, "log-driver"},
		{"memory", func(ins *InspectContainer) { ins.HostConfig.Memory = 536870912 }, "资源限额"},
		{"cpus", func(ins *InspectContainer) { ins.HostConfig.NanoCPUs = 1500000000 }, "资源限额"},
		{"pids limit", func(ins *InspectContainer) { n := int64(100); ins.HostConfig.PidsLimit = &n }, "资源限额"},
		{"custom network", func(ins *InspectContainer) { ins.HostConfig.NetworkMode = "web_default" }, "自定义网络"},
		{"two part entrypoint", func(ins *InspectContainer) {
			ins.Config.Entrypoint = []string{"/usr/bin/env", "tini"}
		}, "入口点"},
		{"image id", func(ins *InspectContainer) {
			ins.Config.Image = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a"
		}, "镜像 ID"},
		// RebuildSpec names its own missing image in Chinese before
		// ValidateImageRef is ever called; that message still stands.
		{"no image", func(ins *InspectContainer) { ins.Config.Image = "" }, "读不到镜像名"},
		{"bad name", func(ins *InspectContainer) { ins.Name = "/-web" }, "refusing"},
		{"tmpfs mount", func(ins *InspectContainer) {
			ins.Mounts = append(ins.Mounts, InspectMount{Type: "tmpfs", Destination: "/run"})
		}, "挂载类型"},
		{"bind without a source", func(ins *InspectContainer) {
			ins.Mounts = []InspectMount{{Type: "bind", Destination: "/data"}}
		}, "读不到源"},
		{"mounts unreadable", func(ins *InspectContainer) {
			ins.Mounts = nil
			ins.HostConfig.Binds = []string{"/srv/a:/data"}
		}, "读不到挂载明细"},
		{"ipv6 binding", func(ins *InspectContainer) {
			ins.HostConfig.PortBindings = map[string][]InspectPortBinding{
				"80/tcp": {{HostIP: "fe80::1", HostPort: "8080"}},
			}
		}, "IPv6"},
		{"bad env", func(ins *InspectContainer) { ins.Config.Env = []string{"A"} }, "名字=值"},
		{"command with a newline", func(ins *InspectContainer) { ins.Config.Cmd = []string{"a\nb"} }, "换行"},
		{"bad restart policy", func(ins *InspectContainer) {
			ins.HostConfig.RestartPolicy = InspectRestartPolicy{Name: "sometimes"}
		}, "重启策略"},
	}
	for _, tc := range cases {
		ins := opsInspect(t)
		tc.patch(&ins)
		spec, err := RebuildSpec(ins)
		if err == nil {
			t.Errorf("%s: must be refused, got %+v", tc.name, spec)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not say %q", tc.name, err.Error(), tc.want)
		}
		if !strings.Contains(err.Error(), "无法安全重建") {
			t.Errorf("%s: the refusal does not name the container: %q", tc.name, err.Error())
		}
	}
	// A refusal is a refusal: no command either.
	if got, err := UpgradeCommand(BackendDocker, InspectContainer{}); err == nil {
		t.Fatalf("an empty inspect must not build an upgrade: %q", got)
	}
}

func TestUpgradeCommandIsOneChain(t *testing.T) {
	got, err := UpgradeCommand(BackendDocker, opsInspect(t))
	if err != nil {
		t.Fatalf("UpgradeCommand: %v", err)
	}
	want := "docker pull 'nginx:1.25' && docker stop 'web' && docker rm 'web' && " +
		"docker run -d --name 'web' -p '8080:80/tcp' -e 'A=1' -e 'PATH=/usr/bin' " +
		"-v '/srv/a:/data:ro' -v 'appdata:/var/lib/app' --restart 'unless-stopped' " +
		"--entrypoint '/docker-entrypoint.sh' --workdir '/srv' 'nginx:1.25' " +
		"'nginx' '-g' 'daemon off;'"
	if got != want {
		t.Fatalf("UpgradeCommand =\n%q\nwant\n%q", got, want)
	}
	// The pull must come first and the run last: a failed pull may not remove
	// the old container, and the old container must be gone before the new one
	// takes its published port.
	if !strings.HasPrefix(got, "docker pull") || !strings.Contains(got, "&& docker rm 'web' && docker run") {
		t.Fatalf("the chain is in the wrong order: %q", got)
	}
	podman, err := UpgradeCommand(BackendPodman, opsInspect(t))
	if err != nil || !strings.HasPrefix(podman, "podman pull 'nginx:1.25' && podman stop 'web'") {
		t.Fatalf("podman upgrade = %q (%v)", podman, err)
	}
}

func TestRebuildPlanNamesWhatItRestores(t *testing.T) {
	lines := RebuildPlan(opsInspect(t))
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"先 pull 镜像",
		"rm 之后 run 失败",
		"端口：8080:80/tcp",
		"环境变量：2 条",
		"挂载：/srv/a:/data:ro",
		"重启策略：unless-stopped",
		"入口点：/docker-entrypoint.sh",
		"命令：nginx -g daemon off;",
		"工作目录：/srv",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the plan does not mention %q:\n%s", want, joined)
		}
	}
	// A container the rebuild refuses plans nothing: the plan is the refusal.
	empty := InspectContainer{}
	if lines := RebuildPlan(empty); len(lines) != 1 || !strings.Contains(lines[0], "无法安全重建") {
		t.Fatalf("plan for an empty inspect = %v", lines)
	}
}

func TestRestartPolicyShapes(t *testing.T) {
	ok := []string{"", "no", "always", "unless-stopped", "on-failure", "on-failure:3"}
	for _, p := range ok {
		if err := ValidateRestartPolicy(p); err != nil {
			t.Errorf("ValidateRestartPolicy(%q) = %v", p, err)
		}
	}
	// The policy is passed to the runtime as typed, so its spelling is not
	// normalised: an upper case policy is refused rather than guessed at.
	bad := []string{"sometimes", "always:2", "on-failure:x", "ON-FAILURE"}
	for _, p := range bad {
		if err := ValidateRestartPolicy(p); err == nil {
			t.Errorf("ValidateRestartPolicy(%q) must fail", p)
		}
	}
}

func TestParseLines(t *testing.T) {
	got := ParseLines("A=1\n\n  B=2  \r\n")
	if strings.Join(got, "|") != "A=1|B=2" {
		t.Fatalf("ParseLines = %q", got)
	}
	if ParseLines("") != nil {
		t.Fatal("an empty field has no items")
	}
}

// The 容器 tab checks an image reference with image.go's ValidateImageRef —
// the single implementation both tabs share — so a '+' is allowed here exactly
// as it is there (Quote keeps it one word), and the hostile shapes are refused
// by that one list.
func TestOpsShareImageRefCheck(t *testing.T) {
	cmd, err := RunCommand(BackendDocker, RunSpec{Image: "nginx:1.25+patched", Name: "web"})
	if err != nil {
		t.Fatalf("a '+' is quoted, not refused: %v", err)
	}
	if !strings.Contains(cmd, "nginx:1.25+patched") {
		t.Errorf("the image is missing from the run command: %q", cmd)
	}
	for _, ref := range []string{"", "   ", "nginx; rm -rf /", "-rf", "nginx 1.25", "nginx\nsh", "nginx\x00:1"} {
		if _, err := RunCommand(BackendDocker, RunSpec{Image: ref, Name: "web"}); err == nil {
			t.Errorf("RunCommand must refuse image %q", ref)
		}
	}
}

// The 容器 tab's host path check is ValidateHostFilePath, named apart from
// resources.go's ValidateHostPath (what, path) so both live in this package and
// neither shadows the other.
func TestValidateHostFilePathIsTheOpsCheck(t *testing.T) {
	if err := ValidateHostFilePath("/tmp/rootfs.tar"); err != nil {
		t.Errorf("an absolute host path must pass: %v", err)
	}
	for _, p := range []string{"", "   ", "rootfs.tar", "/tmp/a\nb", "/tmp/a\x00b"} {
		if err := ValidateHostFilePath(p); err == nil {
			t.Errorf("ValidateHostFilePath(%q) must fail", p)
		}
	}
	// resources.go's two argument check still names what it is checking.
	if err := ValidateHostPath("config file", "a\nb"); err == nil {
		t.Error("ValidateHostPath must keep refusing a newline")
	}
}
