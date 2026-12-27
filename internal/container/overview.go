package container

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The 概览 tab (#29) reads the two runtime surfaces this build knows and
// changes nothing:
//
//	docker info / docker system df        the daemon
//	kubectl cluster-info                 the cluster, reachable or not
//	kubectl get nodes                    how many nodes answered
//	kubectl get pods -A                  what the pods are doing
//
// Every reader here is tolerant on purpose. docker's info changed shape between
// 18.09 and 24 and podman prints YAML where docker prints "key: value" lines;
// kubectl renamed the master line to "control plane" in 1.20. A field an
// unfamiliar version does not print is left empty and the view drops that row,
// so a new runtime costs one line of the card, never the whole card. Pure: no
// IO, no daemon.

// The cluster reads. `kubectl get nodes` and `kubectl get pods -A` are the two
// lists every kubectl has printed the same way for years; cluster-info is the
// cheapest reachability question (it reads the context, then asks the API
// server) and its failure is the reason the card shows instead of three
// identical errors.
const (
	ClusterInfoCommand = "kubectl cluster-info"
	NodesCommand       = "kubectl get nodes"
	PodsAllCommand     = "kubectl get pods -A"
)

// InfoCommand builds `docker info` / `podman info`: the daemon's own facts.
func InfoCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " info", nil
}

// SystemDFCommand builds `docker system df` / `podman system df`: the disk
// usage table. Both print the same four columns, which is why one parser reads
// them (ParseDiskUsage).
func SystemDFCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " system df", nil
}

// DockerInfo is the 要点 of `docker info` or `podman info`. A field the output
// did not carry stays empty: the card leaves that row out instead of printing a
// dash the runtime never said.
type DockerInfo struct {
	ServerVersion string
	StorageDriver string
	Containers    string
	Running       string
	Paused        string
	Stopped       string
	Images        string
	CPUs          string
	MemTotal      string
	OS            string
	Cgroup        string
}

// Empty reports whether the output carried none of the fields above: a version
// whose shape this parser does not know. The card says so instead of showing an
// empty box.
func (i DockerInfo) Empty() bool {
	return i == DockerInfo{}
}

// DiskUsage is one row of `docker system df` / `podman system df`.
type DiskUsage struct {
	Type        string // as printed: Images, Containers, Local Volumes, Build Cache
	Total       string
	Active      string
	Size        string
	Reclaimable string
	Percent     string // the 48 of a "1.2GB (48%)" cell, without the parentheses
}

// ClusterInfo is `kubectl cluster-info` reduced to the one thing the card needs
// from it: whether a control plane answered, and where.
type ClusterInfo struct {
	Reachable    bool
	ControlPlane string // the URL kubectl reported
}

// NodeSummary is `kubectl get nodes` reduced to the counts and the versions the
// card shows. Ready and NotReady are zero when the listing had no STATUS column
// at all (a kubectl that renamed it): Total still counts what answered.
type NodeSummary struct {
	Total    int
	Ready    int
	NotReady int
	Versions []string // distinct kubelet versions, sorted
}

// PodSummary is `kubectl get pods -A` reduced to counts. Other holds every
// status the four counts do not name (Completed, ContainerCreating,
// ImagePullBackOff, Evicted, ...), so the parts always add up to Total.
type PodSummary struct {
	Total      int
	Running    int
	Pending    int
	Failed     int
	CrashLoop  int // CrashLoopBackOff
	Other      int
	Namespaces int
}

// ParseInfo reads `docker info` (docker) or `podman info` (podman). The two
// outputs have nothing in common beyond being text, so they get one entry point
// and two readers.
func ParseInfo(b Backend, out string) (DockerInfo, error) {
	if _, err := commandExe(b); err != nil {
		return DockerInfo{}, err
	}
	if b == BackendPodman {
		return parsePodmanInfo(out), nil
	}
	return parseDockerInfo(out), nil
}

// parseDockerInfo reads docker's "Label: value" text. The labels are matched
// exactly after trimming the blanks docker indents them with: the client block
// docker prints first has a " Version:" line of its own, so only "Server
// Version" is read and the daemon's version can never be confused with the
// client's. A label a version does not print falls through and leaves its field
// empty.
func parseDockerInfo(out string) DockerInfo {
	info := DockerInfo{}
	var cgroupDriver, cgroupVersion string
	for _, line := range strings.Split(out, "\n") {
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		switch strings.TrimSpace(label) {
		case "Server Version":
			info.ServerVersion = value
		case "Storage Driver":
			info.StorageDriver = value
		case "Containers":
			info.Containers = value
		case "Running":
			info.Running = value
		case "Paused":
			info.Paused = value
		case "Stopped":
			info.Stopped = value
		case "Images":
			info.Images = value
		case "CPUs":
			info.CPUs = value
		case "Total Memory":
			info.MemTotal = value
		case "Operating System":
			info.OS = value
		case "Cgroup Driver":
			cgroupDriver = value
		case "Cgroup Version":
			cgroupVersion = value
		}
	}
	info.Cgroup = cgroupText(cgroupDriver, cgroupVersion)
	return info
}

// parsePodmanInfo reads `podman info`, which prints YAML where docker prints
// "Label: value" lines. The fields the card shows are looked up by the path they
// sit at; the three that need building (the memory in docker's unit, the OS
// distribution, the cgroup) are assembled from their parts.
func parsePodmanInfo(out string) DockerInfo {
	vals := yamlScalars(out)
	return DockerInfo{
		ServerVersion: vals["version.Version"],
		StorageDriver: vals["store.graphDriverName"],
		Containers:    vals["store.containerStore.number"],
		Running:       vals["store.containerStore.running"],
		Paused:        vals["store.containerStore.paused"],
		Stopped:       vals["store.containerStore.stopped"],
		Images:        vals["store.imageStore.number"],
		CPUs:          vals["host.cpus"],
		MemTotal:      humanGiB(vals["host.memTotal"]),
		OS:            joinNonEmpty(vals["host.distribution.distribution"], vals["host.distribution.version"]),
		Cgroup:        cgroupText(vals["host.cgroupManager"], vals["host.cgroupVersion"]),
	}
}

// yamlScalars flattens the YAML `podman info` prints into path → scalar. A line
// ending in ":" opens a level at its indentation and "key: value" fills one; a
// "- item" line is skipped, because no field the card shows is a list. Anything
// else (a comment, a stray warning podman printed on stdout) is ignored, so a
// podman that grows a key costs nothing.
func yamlScalars(out string) map[string]string {
	vals := map[string]string{}
	var path []string
	var indents []int
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		for len(indents) > 0 && indents[len(indents)-1] >= indent {
			indents = indents[:len(indents)-1]
			path = path[:len(path)-1]
		}
		if value == "" || value == "{}" || value == "null" {
			indents = append(indents, indent)
			path = append(path, key)
			continue
		}
		vals[strings.Join(append(path, key), ".")] = strings.Trim(value, `"'`)
	}
	return vals
}

// cgroupText joins docker's two cgroup keys — driver and version — into the one
// value the card shows, with the "v" docker leaves off the version:
// "systemd v2". podman already prints its version as "v2", so a value that
// carries the prefix keeps it.
func cgroupText(driver, version string) string {
	driver = strings.TrimSpace(driver)
	version = strings.TrimSpace(version)
	if version != "" && version[0] >= '0' && version[0] <= '9' {
		version = "v" + version
	}
	return joinNonEmpty(driver, version)
}

// humanGiB turns podman's byte count for the host memory into the unit docker
// prints next to Total Memory, so the card's row reads the same whichever
// runtime answered.
func humanGiB(v string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1fGiB", float64(n)/(1<<30))
}

// joinNonEmpty joins the parts that are set, so a missing half of a pair leaves
// no dangling separator.
func joinNonEmpty(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " ")
}

// diskUsageTypes are the kind labels of the `system df` table, longest first so
// "Local Volumes" is not read as a bare "Local".
var diskUsageTypes = []string{"Local Volumes", "Build Cache", "Images", "Containers"}

// ParseDiskUsage reads the table `docker system df` and `podman system df` both
// print: one row per kind with the total, the active count, the size and what
// could be reclaimed. A line it cannot read — the header, a warning, a shape an
// older version printed — is skipped, and a row type a newer runtime adds needs
// no table change to be dropped.
func ParseDiskUsage(out string) []DiskUsage {
	var rows []DiskUsage
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed == "" {
			continue
		}
		kind := ""
		for _, t := range diskUsageTypes {
			if strings.HasPrefix(trimmed, t) {
				kind = t
				break
			}
		}
		if kind == "" {
			continue
		}
		f := strings.Fields(trimmed[len(kind):])
		// The last cell is the share of the reclaimable size when the runtime
		// prints one ("1.2GB (48%)"); docker's Build Cache row has none.
		percent := ""
		if n := len(f); n > 0 && strings.HasPrefix(f[n-1], "(") && strings.HasSuffix(f[n-1], ")") {
			percent = strings.Trim(f[n-1], "()")
			f = f[:n-1]
		}
		if len(f) < 2 {
			continue
		}
		size, reclaimable, ok := diskUsageSizes(f[2:])
		if !ok {
			continue
		}
		rows = append(rows, DiskUsage{
			Type: kind, Total: f[0], Active: f[1],
			Size: size, Reclaimable: reclaimable, Percent: percent,
		})
	}
	return rows
}

// diskUsageSizes reads the size and the reclaimable cell of a `system df` row out
// of the fields that follow the total and the active count. The cell count is not
// fixed: docker prints each size as one word ("2.5GB"), podman goes through
// go-units, which prints the unit apart ("1.234 GB"). A cell therefore takes the
// unit word following a bare number. Anything left over means the row is not the
// shape this reads, and the row is dropped: a size in the wrong cell would be a
// wrong number on the card, which is worse than a missing row.
func diskUsageSizes(f []string) (size, reclaimable string, ok bool) {
	var cells []string
	i := 0
	for i < len(f) && len(cells) < 2 {
		cell := f[i]
		i++
		if i < len(f) && isSizeUnit(f[i]) {
			cell += " " + f[i]
			i++
		}
		cells = append(cells, cell)
	}
	if len(cells) < 2 || i != len(f) {
		return "", "", false
	}
	return cells[0], cells[1], true
}

// isSizeUnit reports whether a field is a size unit printed on its own ("GB",
// "MiB", "B"). A size always carries a digit, so no other cell of this table can
// be letters only.
func isSizeUnit(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// ParseClusterInfo reads `kubectl cluster-info`. Every line of it has the shape
// "<what> is running at <url>"; the control plane line ("Kubernetes control
// plane" since 1.20, "Kubernetes master" before) is what says the cluster
// answered, and its URL is the address the card shows.
func ParseClusterInfo(out string) ClusterInfo {
	info := ClusterInfo{}
	for _, line := range strings.Split(out, "\n") {
		what, url, ok := strings.Cut(strings.TrimSpace(strings.TrimRight(line, "\r")), " is running at ")
		if !ok {
			continue
		}
		what = strings.ToLower(what)
		if !strings.Contains(what, "control plane") && !strings.Contains(what, "master") {
			continue
		}
		info.Reachable = true
		info.ControlPlane = strings.TrimSpace(url)
	}
	return info
}

// ParseNodes reads `kubectl get nodes`. The columns are found in the header
// rather than counted from the left, so a version that inserts a column still
// reads. A node is ready when its STATUS cell starts with "Ready": the cell also
// reads "Ready,SchedulingDisabled" or "NotReady", and NotReady must not count as
// ready.
func ParseNodes(out string) NodeSummary {
	sum := NodeSummary{}
	header, rows := kubectlCells(out)
	nameIdx := kubectlIndex(header, "NAME")
	if nameIdx < 0 {
		nameIdx = 0
	}
	statusIdx := kubectlIndex(header, "STATUS")
	versionIdx := kubectlIndex(header, "VERSION")
	versions := map[string]bool{}
	for _, row := range rows {
		if kubectlCell(row, nameIdx) == "" {
			continue
		}
		sum.Total++
		if statusIdx >= 0 {
			if nodeReady(kubectlCell(row, statusIdx)) {
				sum.Ready++
			} else {
				sum.NotReady++
			}
		}
		if v := kubectlCell(row, versionIdx); v != "" {
			versions[v] = true
		}
	}
	for v := range versions {
		sum.Versions = append(sum.Versions, v)
	}
	sort.Strings(sum.Versions)
	return sum
}

// nodeReady reads a node's STATUS cell: the first comma separated token is the
// readiness, and "NotReady" is not a prefix of "Ready".
func nodeReady(status string) bool {
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(status), ",", 2)[0])
	return first == "Ready"
}

// ParsePods reads `kubectl get pods -A`. Only STATUS and NAMESPACE are read,
// both by their header position; a status the four counts do not name lands in
// Other, so Running+Pending+Failed+CrashLoop+Other is always the pod count.
func ParsePods(out string) PodSummary {
	sum := PodSummary{}
	header, rows := kubectlCells(out)
	nsIdx := kubectlIndex(header, "NAMESPACE")
	statusIdx := kubectlIndex(header, "STATUS")
	namespaces := map[string]bool{}
	for _, row := range rows {
		sum.Total++
		if ns := kubectlCell(row, nsIdx); ns != "" {
			namespaces[ns] = true
		}
		switch kubectlCell(row, statusIdx) {
		case "Running":
			sum.Running++
		case "Pending":
			sum.Pending++
		case "CrashLoopBackOff":
			sum.CrashLoop++
		case "Failed":
			sum.Failed++
		default:
			sum.Other++
		}
	}
	sum.Namespaces = len(namespaces)
	return sum
}

// kubectlCells splits a `kubectl get` listing into its header columns and one
// cell slice per line under it. kubectl pads the columns with blanks and no cell
// of these listings contains a blank, so Fields is enough.
//
// This is deliberately not the GUI's parseK8sGet (internal/gui/containers_k8s.go):
// that one builds one map per row keyed by column name, because the K8s tab lets
// the user pick a resource and then draws whatever columns kubectl printed. The
// overview reads two fixed columns (STATUS, plus NAMESPACE or VERSION) and must
// stay pure, so it takes the header positions instead of a per-row map.
func kubectlCells(out string) (header []string, rows [][]string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if header == nil {
			header = f
			continue
		}
		rows = append(rows, f)
	}
	return header, rows
}

// kubectlIndex is the position of a column in a header, -1 when the listing
// does not carry it.
func kubectlIndex(header []string, name string) int {
	for i, h := range header {
		if strings.EqualFold(h, name) {
			return i
		}
	}
	return -1
}

// kubectlCell is one cell of a row, empty when the row is shorter than the
// header or the column is missing.
func kubectlCell(row []string, i int) string {
	if i < 0 || i >= len(row) {
		return ""
	}
	return row[i]
}
