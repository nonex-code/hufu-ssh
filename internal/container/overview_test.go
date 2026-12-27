package container

import (
	"strings"
	"testing"
)

// The samples below are the real output shapes, kept verbatim in the parts the
// parsers read: docker 24 and docker 18.09 `info`, podman 4.6 `info`, and the
// two `system df` tables. The 概览 card is only as good as its tolerance of
// these, so each shape gets its own case.

// dockerInfo2407 is `docker info` on a docker 24 host: a client block first
// (with a " Version:" of its own), then the server block.
const dockerInfo2407 = `Client: Docker Engine - Community
 Version:    24.0.7
 Context:    default
 Debug Mode: false
 Plugins:
  buildx: Docker Buildx (Docker Inc.)
    Version:  v0.11.2
    Path:     /usr/libexec/docker/cli-plugins/docker-buildx
  compose: Docker Compose (Docker Inc.)
    Version:  v2.19.1
    Path:     /usr/libexec/docker/cli-plugins/docker-compose

Server:
 Containers: 5
  Running: 2
  Paused: 1
  Stopped: 2
 Images: 12
 Server Version: 24.0.7
 Storage Driver: overlay2
  Backing Filesystem: extfs
  Supports d_type: true
  Using metacopy: false
  Native Overlay Diff: true
  userxattr: false
 Logging Driver: json-file
 Cgroup Driver: systemd
 Cgroup Version: 2
 Plugins:
  Volume: local
  Network: bridge host ipv4 ipv6 macvlan null overlay
  Log: awslogs fluentd gcplogs gelf journald json-file local logentries splunk syslog
 Swarm: inactive
 Runtimes: io.containerd.runc.v2 runc
 Default Runtime: runc
 Init Binary: docker-init
 containerd version: 091922f03c276353cb3f92682e5bdb9d5b0682aa
 runc version: v1.1.9-0-gccaecfc
 init version: de40ad0
 Security Options:
  apparmor
  seccomp
   Profile: builtin
  cgroupns
 Kernel Version: 5.15.0-91-generic
 Operating System: Ubuntu 22.04.3 LTS
 OSType: linux
 Architecture: x86_64
 CPUs: 4
 Total Memory: 7.672GiB
 Name: prod
 ID: 4A3F:7B2C:1D5E:9A0B:3C6D:8E1F:2A4B:5C7D:6E8F:0A1B:2C3D:4E5F
 Docker Root Dir: /var/lib/docker
 Debug Mode: false
 Experimental: false
 Insecure Registries:
  127.0.0.0/8
 Live Restore Enabled: false
`

// dockerInfo1809 is an old `docker info`: no Cgroup Version key at all, and no
// "Client:" block (an 18.09 daemon reached with -H prints only the server
// half).
const dockerInfo1809 = `
Containers: 1
 Running: 1
 Paused: 0
 Stopped: 0
Images: 3
Server Version: 18.09.9
Storage Driver: overlay2
 Backing Filesystem: extfs
 Supports d_type: true
 Native Overlay Diff: true
Logging Driver: json-file
Cgroup Driver: cgroupfs
Plugins:
 Volume: local
 Network: bridge host macvlan null overlay
Swarm: inactive
Runtimes: runc
Default Runtime: runc
Kernel Version: 3.10.0-1160.el7.x86_64
Operating System: CentOS Linux 7 (Core)
OSType: linux
Architecture: x86_64
CPUs: 2
Total Memory: 3.703GiB
Name: legacy
Docker Root Dir: /var/lib/docker
`

// podmanInfo46 is `podman info` on a podman 4.6 host: YAML, with the facts the
// card needs nested under host, store and version.
const podmanInfo46 = `host:
  arch: amd64
  buildahVersion: 1.31.3
  cgroupControllers:
  - cpuset
  - cpu
  - memory
  cgroupManager: systemd
  cgroupVersion: v2
  conmon:
    package: conmon-2.1.7-1.fc38.x86_64
    path: /usr/bin/conmon
    version: conmon version 2.1.7
  cpuUtilization:
    idlePercent: 98.21
    systemPercent: 0.66
    userPercent: 1.13
  cpus: 8
  databaseBackend: boltdb
  distribution:
    distribution: fedora
    version: "38"
  eventLogger: journald
  hostname: prod
  idMappings:
    gidmap: null
    uidmap: null
  kernel: 6.3.8-200.fc38.x86_64
  linkmode: dynamic
  logDriver: journald
  memFree: 4511367168
  memTotal: 16525824000
  networkBackend: netavark
  ociRuntime:
    name: crun
    package: crun-1.8.5-1.fc38.x86_64
    path: /usr/bin/crun
    version: |-
      crun version 1.8.5
      commit: 1.8.5
  os: linux
  remoteSocket:
    exists: true
    path: /run/user/1000/podman/podman.sock
  rootless: true
  slirp4netns:
    executable: /usr/bin/slirp4netns
    package: slirp4netns-1.2.1-1.fc38.x86_64
    version: slirp4netns version 1.2.1
  swapFree: 0
  swapTotal: 0
  uptime: 39h 41m 4.00s
store:
  configFile: /home/user/.config/containers/storage.conf
  containerStore:
    number: 3
    paused: 0
    running: 1
    stopped: 2
  graphDriverName: overlay
  graphOptions: {}
  imageStore:
    number: 5
  runRoot: /run/user/1000/containers
  volumePath: /home/user/.local/share/containers/storage/volumes
version:
  APIVersion: 4.6.1
  Built: 1691481732
  BuiltTime: Fri Aug  8 12:02:12 2023
  GitCommit: ""
  GoVersion: go1.20.6
  OsArch: linux/amd64
  Version: 4.6.1
`

const dockerSystemDF = `TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE
Images          12        3         2.5GB     1.2GB (48%)
Containers      5         2         120.5MB   60.2MB (50%)
Local Volumes   3         1         200.3MB   200.3MB (100%)
Build Cache     40        0         1.5GB     1.5GB
`

// podmanSystemDF has no Build Cache row and prints 0B for what nothing can be
// reclaimed from.
const podmanSystemDF = `TYPE           TOTAL   ACTIVE  SIZE      RECLAIMABLE
Images         5       1       1.234GB   1.1GB (89%)
Containers     3       1       12.3MB    0B (0%)
Local Volumes  2       1       100MB     100MB (100%)
`

// podmanSystemDFSpaced is the same table with the unit printed apart from the
// number, which is what podman's go-units human sizes do ("%.*g %s"). The reader
// has to take this shape as well: a size landing in the wrong cell would be a
// wrong number on the card, which is worse than a missing row.
const podmanSystemDFSpaced = `TYPE           TOTAL   ACTIVE  SIZE       RECLAIMABLE
Images         5       1       1.234 GB   1.1 GB (89%)
Containers     3       1       12.3 MB    0 B (0%)
Local Volumes  2       1       100 MB     100 MB (100%)
`

func TestParseDockerInfo(t *testing.T) {
	info, err := ParseInfo(BackendDocker, dockerInfo2407)
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	want := DockerInfo{
		ServerVersion: "24.0.7", // the server's, not the client's 24.0.7 above it
		StorageDriver: "overlay2",
		Containers:    "5",
		Running:       "2",
		Paused:        "1",
		Stopped:       "2",
		Images:        "12",
		CPUs:          "4",
		MemTotal:      "7.672GiB",
		OS:            "Ubuntu 22.04.3 LTS",
		Cgroup:        "systemd v2",
	}
	if info != want {
		t.Fatalf("docker 24 info =\n%+v\nwant\n%+v", info, want)
	}
	if info.Empty() {
		t.Fatal("a parsed info must not report itself empty")
	}
}

// A client version that differs from the daemon's must not be read as the
// server version: the client block comes first and has a Version of its own, and
// it is the only Version in this output.
func TestParseDockerInfoIgnoresClientVersion(t *testing.T) {
	out := `Client: Docker Engine - Community
 Version:    27.1.1
 Context:    default
 Debug Mode: false

Server:
 Containers: 5
  Running: 2
 Storage Driver: overlay2
`
	info, err := ParseInfo(BackendDocker, out)
	if err != nil {
		t.Fatal(err)
	}
	if info.ServerVersion != "" {
		t.Fatalf("ServerVersion = %q, want empty: the only Version line is the client's", info.ServerVersion)
	}
	if info.StorageDriver != "overlay2" || info.Containers != "5" || info.Running != "2" {
		t.Fatalf("info = %+v", info)
	}
}

// 18.09 has no Cgroup Version key: the driver alone is what the card can say,
// and the missing keys leave their fields empty instead of failing the read.
func TestParseDockerInfoLegacyVersion(t *testing.T) {
	info, err := ParseInfo(BackendDocker, dockerInfo1809)
	if err != nil {
		t.Fatal(err)
	}
	if info.ServerVersion != "18.09.9" || info.StorageDriver != "overlay2" {
		t.Fatalf("legacy info = %+v", info)
	}
	if info.Cgroup != "cgroupfs" {
		t.Fatalf("Cgroup = %q, want the driver alone", info.Cgroup)
	}
	if info.OS != "CentOS Linux 7 (Core)" || info.CPUs != "2" || info.MemTotal != "3.703GiB" {
		t.Fatalf("legacy info = %+v", info)
	}
}

func TestParsePodmanInfo(t *testing.T) {
	info, err := ParseInfo(BackendPodman, podmanInfo46)
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	want := DockerInfo{
		ServerVersion: "4.6.1",
		StorageDriver: "overlay",
		Containers:    "3",
		Running:       "1",
		Paused:        "0",
		Stopped:       "2",
		Images:        "5",
		CPUs:          "8",
		MemTotal:      "15.4GiB", // 16525824000 bytes, in docker's unit
		OS:            "fedora 38",
		Cgroup:        "systemd v2",
	}
	if info != want {
		t.Fatalf("podman info =\n%+v\nwant\n%+v", info, want)
	}
}

// A podman whose YAML moved every field this parser reads leaves an empty
// DockerInfo, which is what lets the card say "nothing parsed" instead of
// showing an empty grid.
func TestParsePodmanInfoUnknownShape(t *testing.T) {
	info, err := ParseInfo(BackendPodman, "{\"host\":{},\"store\":{}}\n")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Empty() {
		t.Fatalf("unknown shape = %+v, want empty", info)
	}
}

// ParseInfo refuses a backend that has no `info` at all, the way ParseList
// refuses kubectl.
func TestParseInfoRejectsKubectl(t *testing.T) {
	if _, err := ParseInfo(BackendKubectl, "anything"); err == nil {
		t.Fatal("kubectl has no info command; ParseInfo must refuse it")
	}
}

func TestParseDiskUsage(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want []DiskUsage
	}{
		{"docker", dockerSystemDF, []DiskUsage{
			{Type: "Images", Total: "12", Active: "3", Size: "2.5GB", Reclaimable: "1.2GB", Percent: "48%"},
			{Type: "Containers", Total: "5", Active: "2", Size: "120.5MB", Reclaimable: "60.2MB", Percent: "50%"},
			{Type: "Local Volumes", Total: "3", Active: "1", Size: "200.3MB", Reclaimable: "200.3MB", Percent: "100%"},
			// No percentage on the build cache row (docker 20.10+).
			{Type: "Build Cache", Total: "40", Active: "0", Size: "1.5GB", Reclaimable: "1.5GB"},
		}},
		{"podman", podmanSystemDF, []DiskUsage{
			{Type: "Images", Total: "5", Active: "1", Size: "1.234GB", Reclaimable: "1.1GB", Percent: "89%"},
			{Type: "Containers", Total: "3", Active: "1", Size: "12.3MB", Reclaimable: "0B", Percent: "0%"},
			{Type: "Local Volumes", Total: "2", Active: "1", Size: "100MB", Reclaimable: "100MB", Percent: "100%"},
		}},
		// The unit printed apart from the number: every size cell is two fields,
		// so a fixed cell count would shift every column after it.
		{"podman with a spaced unit", podmanSystemDFSpaced, []DiskUsage{
			{Type: "Images", Total: "5", Active: "1", Size: "1.234 GB", Reclaimable: "1.1 GB", Percent: "89%"},
			{Type: "Containers", Total: "3", Active: "1", Size: "12.3 MB", Reclaimable: "0 B", Percent: "0%"},
			{Type: "Local Volumes", Total: "2", Active: "1", Size: "100 MB", Reclaimable: "100 MB", Percent: "100%"},
		}},
	}
	for _, tc := range cases {
		got := ParseDiskUsage(tc.out)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: %d rows, want %d: %+v", tc.name, len(got), len(tc.want), got)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s row %d = %+v, want %+v", tc.name, i, got[i], tc.want[i])
			}
		}
	}
}

// A table this reader does not know (a warning line, a truncated row, an empty
// output) yields no rows instead of a half-filled one, and a row with more cells
// than the table has is dropped rather than read as a size in the wrong column.
func TestParseDiskUsageSkipsWhatItCannotRead(t *testing.T) {
	out := "WARNING: No swap limit support\n" +
		"TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE\n" +
		"Images          12        3\n" +
		"Build Cache     40        0         1.5 GB    1.5 GB      0      7\n" +
		"Containers      5         2         120.5MB   60.2MB (50%)\n"
	rows := ParseDiskUsage(out)
	if len(rows) != 1 || rows[0].Type != "Containers" {
		t.Fatalf("rows = %+v, want only the Containers row", rows)
	}
	if rows[0].Size != "120.5MB" || rows[0].Reclaimable != "60.2MB" || rows[0].Percent != "50%" {
		t.Fatalf("the one readable row = %+v", rows[0])
	}
	if got := ParseDiskUsage(""); len(got) != 0 {
		t.Fatalf("empty output = %+v", got)
	}
}

func TestParseClusterInfo(t *testing.T) {
	out := `Kubernetes control plane is running at https://10.0.0.11:6443
CoreDNS is running at https://10.0.0.11:6443/api/v1/namespaces/kube-system/services/kube-dns:dns/proxy
metrics-server is running at https://10.0.0.11:6443/api/v1/namespaces/kube-system/services/https:metrics-server:/proxy

To further debug and diagnose cluster problems, use 'kubectl cluster-info dump'.
`
	info := ParseClusterInfo(out)
	if !info.Reachable {
		t.Fatal("the control plane line was not read")
	}
	if info.ControlPlane != "https://10.0.0.11:6443" {
		t.Fatalf("ControlPlane = %q", info.ControlPlane)
	}
	// An addon line must not be mistaken for the control plane.
	old := ParseClusterInfo("Kubernetes master is running at https://old:6443\n")
	if !old.Reachable || old.ControlPlane != "https://old:6443" {
		t.Fatalf("pre-1.20 output = %+v", old)
	}
	if got := ParseClusterInfo(""); got.Reachable || got.ControlPlane != "" {
		t.Fatalf("empty output = %+v", got)
	}
}

// kubectlGetNodes237 is `kubectl get nodes` with the columns kubectl 1.20+ and
// 1.28 print, including a node that takes no new pods.
const kubectlGetNodes237 = `NAME      STATUS                     ROLES           AGE   VERSION
node-1    Ready                      control-plane   30d   v1.28.3
node-2    Ready,SchedulingDisabled   worker          30d   v1.28.3
node-3    NotReady                   worker          2d    v1.27.2
`

func TestParseNodes(t *testing.T) {
	sum := ParseNodes(kubectlGetNodes237)
	if sum.Total != 3 || sum.Ready != 2 || sum.NotReady != 1 {
		t.Fatalf("nodes = %+v", sum)
	}
	if strings.Join(sum.Versions, ",") != "v1.27.2,v1.28.3" {
		t.Fatalf("versions = %v, want them distinct and sorted", sum.Versions)
	}
}

// A listing with no STATUS column still counts the nodes: readiness unknown is
// not the same as "not ready".
func TestParseNodesWithoutStatusColumn(t *testing.T) {
	sum := ParseNodes("NAME     VERSION\nnode-1   v1.28.3\n")
	if sum.Total != 1 || sum.Ready != 0 || sum.NotReady != 0 {
		t.Fatalf("nodes = %+v", sum)
	}
	if sum.Versions[0] != "v1.28.3" {
		t.Fatalf("versions = %v", sum.Versions)
	}
}

// kubectlGetPodsAll covers every status the card counts plus the ones it lumps
// into "other".
const kubectlGetPodsAll = `NAMESPACE     NAME                       READY   STATUS             RESTARTS      AGE
default       web-6f7c8d9b4b-2xk9p      1/1     Running            0             3d
default       web-6f7c8d9b4b-9qk2m      1/1     Running            0             3d
default       job-import-x8k2l           0/1     Completed          0             2h
kube-system   coredns-5d78c9869d-4x2vz   1/1     Running            0             30d
kube-system   metrics-server-7b8c9f8b7   0/1     Pending            0             12m
payments      checkout-79f8b6c9d-4pzqn   0/1     CrashLoopBackOff   42 (2m ago)   25m
payments      checkout-79f8b6c9d-7xlbv   0/1     Failed             0             26m
payments      redis-0                    1/1     Running            0             9d
`

func TestParsePods(t *testing.T) {
	sum := ParsePods(kubectlGetPodsAll)
	if sum.Total != 8 {
		t.Fatalf("total = %d", sum.Total)
	}
	if sum.Running != 4 || sum.Pending != 1 || sum.Failed != 1 || sum.CrashLoop != 1 {
		t.Fatalf("pods = %+v", sum)
	}
	if sum.Other != 1 { // the Completed job
		t.Fatalf("other = %d, want the one Completed pod", sum.Other)
	}
	if sum.Namespaces != 3 {
		t.Fatalf("namespaces = %d, want default, kube-system and payments", sum.Namespaces)
	}
	// The counts must add up, or the card would contradict itself.
	if sum.Running+sum.Pending+sum.Failed+sum.CrashLoop+sum.Other != sum.Total {
		t.Fatalf("the counts do not add up: %+v", sum)
	}
}

// An empty listing (a namespace with no pods) is zero, not a panic; and a row
// shorter than the header is skipped rather than counted as another pod.
func TestParsePodsEdgeCases(t *testing.T) {
	if got := ParsePods(""); got.Total != 0 || got.Namespaces != 0 {
		t.Fatalf("empty = %+v", got)
	}
	sum := ParsePods("NAMESPACE   NAME   STATUS\nns   only-pod   Running\n")
	if sum.Total != 1 || sum.Running != 1 || sum.Namespaces != 1 {
		t.Fatalf("short listing = %+v", sum)
	}
}

func TestCgroupText(t *testing.T) {
	cases := map[[2]string]string{
		{"systemd", "2"}:     "systemd v2",
		{"systemd", "v2"}:    "systemd v2",
		{"cgroupfs", ""}:     "cgroupfs",
		{"", "1"}:            "v1",
		{"", ""}:             "",
		{" systemd", " 2  "}: "systemd v2",
	}
	for in, want := range cases {
		if got := cgroupText(in[0], in[1]); got != want {
			t.Errorf("cgroupText(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestHumanGiB(t *testing.T) {
	if got := humanGiB("16525824000"); got != "15.4GiB" {
		t.Fatalf("humanGiB(bytes) = %q", got)
	}
	for _, bad := range []string{"", "0", "-1", "lots"} {
		if got := humanGiB(bad); got != "" {
			t.Fatalf("humanGiB(%q) = %q, want empty", bad, got)
		}
	}
}

// The command builders: read-only, one argv per runtime, and the cluster reads
// spelled the way kubectl wants them.
func TestOverviewCommands(t *testing.T) {
	cases := []struct {
		backend Backend
		info    string
		df      string
	}{
		{BackendDocker, "docker info", "docker system df"},
		{BackendPodman, "podman info", "podman system df"},
	}
	for _, tc := range cases {
		got, err := InfoCommand(tc.backend)
		if err != nil || got != tc.info {
			t.Errorf("InfoCommand(%s) = %q, %v", tc.backend, got, err)
		}
		got, err = SystemDFCommand(tc.backend)
		if err != nil || got != tc.df {
			t.Errorf("SystemDFCommand(%s) = %q, %v", tc.backend, got, err)
		}
	}
	if _, err := InfoCommand(BackendKubectl); err == nil {
		t.Error("InfoCommand must refuse kubectl")
	}
	if _, err := SystemDFCommand(BackendKubectl); err == nil {
		t.Error("SystemDFCommand must refuse kubectl")
	}
	if ClusterInfoCommand != "kubectl cluster-info" || NodesCommand != "kubectl get nodes" ||
		PodsAllCommand != "kubectl get pods -A" {
		t.Fatalf("cluster commands = %q, %q, %q", ClusterInfoCommand, NodesCommand, PodsAllCommand)
	}
}
