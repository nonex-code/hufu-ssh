package health

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const sectionPrefix = "## hufu:"

// Parse turns the collector's output into a normalized sample. now stamps the
// sample; the parser itself never looks at the clock.
func Parse(out string, now time.Time) Result {
	sections := splitSections(out)
	osName := strings.ToLower(firstLine(sections["os"]))
	s := Sample{Time: now, OS: osName}
	s.Users = atoi(firstLine(sections["users"]))
	s.Disks = mergeInodes(parseDF(sections["df"]), parseDFI(sections["dfi"]))
	s.DiskPct, s.InodePct = busiestPcts(s.Disks)

	switch osName {
	case "linux":
		parseLinux(&s, sections)
		if s.MemTotalKB == 0 {
			s.Services = parseServices(sections["services"])
			s.Raw = clipRaw(out)
			return Result{Sample: s, Status: StatusPartial, Reason: "the host answered, but /proc memory counters are not readable"}
		}
		return Result{Sample: s, Status: StatusOK}

	case "darwin":
		parseDarwin(&s, sections, now)
		s.Unsupported = append(s.Unsupported, "netdev", "tcp", "procs", "failedunits", "vmstat")
		if s.MemTotalKB == 0 {
			s.Services = parseServices(sections["services"])
			s.Raw = clipRaw(out)
			return Result{Sample: s, Status: StatusPartial, Reason: "the host answered, but vm_stat could not be parsed"}
		}
		return Result{Sample: s, Status: StatusOK}

	default:
		s.UptimeS = parseUptimeText(firstLine(sections["uptime"]))
		s.Unsupported = append(s.Unsupported, "netdev", "tcp", "procs", "failedunits", "vmstat")
		s.Raw = clipRaw(out)
		reason := fmt.Sprintf("host OS %q is not Linux or Darwin; only disk usage is available", osName)
		if osName == "" {
			reason = "could not identify the host OS (uname -s returned nothing)"
		}
		return Result{Sample: s, Status: StatusUnsupported, Reason: reason}
	}
}

func splitSections(out string) map[string][]string {
	m := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, sectionPrefix) {
			cur = strings.TrimSpace(line[len(sectionPrefix):])
			if _, ok := m[cur]; !ok {
				m[cur] = nil
			}
			continue
		}
		if cur == "" || strings.TrimSpace(line) == "" {
			continue
		}
		m[cur] = append(m[cur], line)
	}
	return m
}

func firstLine(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[0])
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func atof(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

func atoi64(s string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return v
}

func parseLinux(s *Sample, sections map[string][]string) {
	if uptime := strings.Fields(firstLine(sections["uptime"])); len(uptime) > 0 {
		if v, err := strconv.ParseFloat(uptime[0], 64); err == nil {
			s.UptimeS = int64(v)
		}
	}
	parseLoad(s, sections["load"])
	s.Cores = atoi(firstLine(sections["cores"]))

	// CPU: the two /proc/stat reads bracket a 200ms window. The breakdown
	// (user/sys/iowait/steal) uses the same two reads, so it is a mean over
	// the same 200ms and adds up to CPUPct (minus nice/irq, folded in).
	prevCPU, okPrev := parseCPULine(firstLine(sections["cpu"]))
	nextCPU, okNext := parseCPULine(firstLine(sections["cpu2"]))
	if okPrev && okNext {
		if total := nextCPU.total - prevCPU.total; total > 0 {
			s.CPUPct = round1(100 * (1 - (nextCPU.idle-prevCPU.idle)/total))
			part := func(d float64) float64 { return round1(100 * d / total) }
			s.CPUUser = part(nextCPU.user - prevCPU.user)
			s.CPUSys = part(nextCPU.sys - prevCPU.sys)
			s.CPUIowait = part(nextCPU.iowait - prevCPU.iowait)
			s.CPUSteal = part(nextCPU.steal - prevCPU.steal)
		}
	}

	mem := memInfo(sections["meminfo"])
	s.MemTotalKB, s.MemUsedKB, s.MemAvailKB = mem.total, mem.used, mem.avail
	s.MemCachedKB, s.MemBuffersKB, s.MemSlabKB = mem.cached, mem.buffers, mem.slab
	s.MemPct = pctOf(s.MemUsedKB, s.MemTotalKB)
	s.SwapTotalKB, s.SwapUsedKB = mem.swapTotal, mem.swapTotal-mem.swapFree
	s.SwapPct = pctOf(s.SwapUsedKB, s.SwapTotalKB)

	s.Services = parseServices(sections["services"])
	parseExtras(s, sections)
}

// parseExtras reads the monitoring blocks added after the original health
// set: interfaces, TCP sockets, process count, failed units and OOM kills.
// Every block that the host cannot answer is named in Unsupported instead of
// silently reading as zero.
func parseExtras(s *Sample, sections map[string][]string) {
	s.Net = parseNet(sections["netdev"])
	if tcp, ok := parseTCP(sections["tcp"]); ok {
		s.TCP = &tcp
	} else {
		s.Unsupported = append(s.Unsupported, "tcp")
	}
	if n := atoi(firstLine(sections["procs"])); n > 0 {
		s.Procs = n
	} else {
		s.Unsupported = append(s.Unsupported, "procs")
	}
	if line := firstLine(sections["failedunits"]); line == "unsupported" || line == "" {
		s.Unsupported = append(s.Unsupported, "failedunits")
	} else {
		s.FailedUnits = atoi(line)
	}
	if line := firstLine(sections["vmstat"]); line == "" {
		s.Unsupported = append(s.Unsupported, "vmstat")
	} else if f := strings.Fields(line); len(f) >= 2 && f[0] == "oom_kill" {
		s.OOMKill = atoi64(f[1])
	} else {
		s.Unsupported = append(s.Unsupported, "vmstat")
	}
}

// parseNet reads the "name rx tx rxerr txerr rxdrops txdrops" block.
func parseNet(lines []string) []NetIface {
	var out []NetIface
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 7 {
			continue
		}
		name := f[0]
		if name == "" || strings.ContainsAny(name, "/\\ ") {
			continue
		}
		out = append(out, NetIface{
			Name: name, RxBytes: atoi64(f[1]), TxBytes: atoi64(f[2]),
			RxErr: atoi64(f[3]), TxErr: atoi64(f[4]),
			RxDrops: atoi64(f[5]), TxDrops: atoi64(f[6]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var (
	ssEstabRe = regexp.MustCompile(`estab (\d+)`)
	ssTwRe    = regexp.MustCompile(`timewait (\d+)`)
)

// parseTCP counts sockets per state. /proc/net/tcp and /proc/net/tcp6 rows
// carry the state as a two-digit hex code (01 established, 06 timewait, 0A
// listen); `ss -s` is the fallback when /proc is not readable, and it only
// knows established and timewait. ok is false when neither answered, so the
// caller reports the block as unsupported rather than 0.
//
// A host with no TCP sockets still prints the two-line header of /proc/net/tcp
// and /proc/net/tcp6 (`sl local_address rem_address st ...`). That header is an
// answer -- zero connections -- so it counts as seen; only a host that printed
// nothing at all (no ss, no /proc) is unsupported. (issue #17 D-4)
func parseTCP(lines []string) (TCPCounts, bool) {
	var c TCPCounts
	seen := false
	header := false
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		// The /proc/net/tcp header: "sl local_address rem_address st ...".
		if f[0] == "sl" && strings.HasPrefix(f[1], "local_address") {
			header = true
			continue
		}
		// The sl column is "0:" (index and a colon).
		if _, err := strconv.Atoi(strings.TrimSuffix(f[0], ":")); err != nil {
			continue // header or ss output
		}
		if len(f[3]) != 2 {
			continue
		}
		if _, err := strconv.ParseUint(f[3], 16, 16); err != nil {
			continue
		}
		seen = true
		switch strings.ToUpper(f[3]) {
		case "01":
			c.Established++
		case "06":
			c.TimeWait++
		case "0A":
			c.Listen++
		}
	}
	if seen {
		return c, true
	}
	if header {
		// /proc/net/tcp answered and holds no rows: no connections.
		return TCPCounts{}, true
	}
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "TCP:") {
			continue
		}
		if m := ssEstabRe.FindStringSubmatch(trim); len(m) == 2 {
			c.Established = atoi(m[1])
			seen = true
		}
		if m := ssTwRe.FindStringSubmatch(trim); len(m) == 2 {
			c.TimeWait = atoi(m[1])
			seen = true
		}
		break
	}
	return c, seen
}

func parseDarwin(s *Sample, sections map[string][]string, now time.Time) {
	boot := firstLine(sections["uptime"])
	if m := bootSecRe.FindStringSubmatch(boot); len(m) == 2 {
		if sec := atoi64(m[1]); sec > 0 && now.Unix() > sec {
			s.UptimeS = now.Unix() - sec
		}
	}
	parseLoad(s, []string{strings.Trim(firstLine(sections["load"]), "{} ")})
	s.Cores = atoi(firstLine(sections["cores"]))

	if m := idleRe.FindStringSubmatch(firstLine(sections["cpu"])); len(m) == 2 {
		idle := atof(m[1])
		if idle >= 0 && idle <= 100 {
			s.CPUPct = round1(100 - idle)
		}
	}

	mem := darwinMemory(sections["meminfo"])
	s.MemTotalKB, s.MemUsedKB, s.MemAvailKB = mem.total, mem.used, mem.avail
	s.MemPct = pctOf(s.MemUsedKB, s.MemTotalKB)
	s.SwapTotalKB, s.SwapUsedKB = darwinSwap(firstLine(sections["swapinfo"]))
	s.SwapPct = pctOf(s.SwapUsedKB, s.SwapTotalKB)
}

// parseLoad reads the three load averages. Linux's /proc/loadavg keeps them at
// the front; Darwin's vm.loadavg is "{ 1.2 3.4 5.6 }" and is unwrapped by the
// caller.
func parseLoad(s *Sample, lines []string) {
	f := strings.Fields(firstLine(lines))
	if len(f) < 3 {
		return
	}
	s.Load1 = round2(atof(f[0]))
	s.Load5 = round2(atof(f[1]))
	s.Load15 = round2(atof(f[2]))
}

// cpuTick is one /proc/stat cpu line split into the parts the monitor shows.
type cpuTick struct {
	total, idle, user, sys, iowait, steal float64
}

// parseCPULine reads the aggregate "cpu " line of /proc/stat. Column order:
// user nice system idle iowait irq softirq steal guest guest_nice. nice is
// folded into user, irq/softirq into sys, so user+sys+iowait+steal never
// exceeds 100% and the rest is idle.
func parseCPULine(line string) (cpuTick, bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return cpuTick{}, false
	}
	vals := make([]float64, 0, len(f)-1)
	for _, raw := range f[1:] {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return cpuTick{}, false
		}
		vals = append(vals, v)
	}
	at := func(i int) float64 {
		if i < len(vals) {
			return vals[i]
		}
		return 0
	}
	var t cpuTick
	for _, v := range vals {
		t.total += v
	}
	t.user = at(0) + at(1)
	t.sys = at(2) + at(5) + at(6)
	t.idle = at(3) + at(4)
	t.iowait = at(4)
	t.steal = at(7)
	return t, t.total > 0
}

// memSnapshot is the memory block of a sample.
type memSnapshot struct {
	total, used, avail    int64
	cached, buffers, slab int64
	swapTotal, swapFree   int64
}

// memInfo parses /proc/meminfo. Values are in kB.
func memInfo(lines []string) memSnapshot {
	values := map[string]int64{}
	for _, line := range lines {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		values[strings.TrimSpace(key)] = atoi64(f[0])
	}
	var m memSnapshot
	m.total = values["MemTotal"]
	m.swapTotal = values["SwapTotal"]
	m.swapFree = values["SwapFree"]
	m.cached = values["Cached"]
	m.buffers = values["Buffers"]
	m.slab = values["Slab"]
	m.avail = values["MemAvailable"]
	if m.avail == 0 {
		m.avail = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	if m.total > 0 {
		m.used = m.total - m.avail
		if m.used < 0 {
			m.used = 0
		}
	}
	return m
}

var (
	bootSecRe = regexp.MustCompile(`sec = (\d+)`)
	idleRe    = regexp.MustCompile(`([\d.]+)% idle`)
	pagesize  = regexp.MustCompile(`page size of (\d+) bytes`)
)

// darwinMemory parses `sysctl -n hw.memsize` followed by vm_stat. Pages are
// converted with the page size vm_stat prints in its header.
func darwinMemory(lines []string) memSnapshot {
	var m memSnapshot
	if len(lines) == 0 {
		return m
	}
	bytes := atoi64(firstLine(lines))
	if bytes > 0 {
		m.total = bytes / 1024
	}
	pageSize := int64(4096)
	for _, line := range lines[1:] {
		if pg := pagesize.FindStringSubmatch(line); len(pg) == 2 {
			pageSize = atoi64(pg[1])
			if pageSize <= 0 {
				pageSize = 4096
			}
			continue
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		pages := atoi64(strings.TrimSuffix(strings.TrimSpace(rest), "."))
		switch strings.TrimSpace(key) {
		case "Pages active", "Pages wired down", "Pages occupied by compressor":
			m.used += pages * pageSize / 1024
		case "Pages free":
			m.avail += pages * pageSize / 1024
		}
	}
	if m.total > 0 && m.used > m.total {
		m.used = m.total
	}
	if m.avail == 0 && m.total > m.used {
		m.avail = m.total - m.used
	}
	return m
}

var swapRe = regexp.MustCompile(`(total|used|free) = ([\d.]+)([MG])`)

// darwinSwap parses `vm.swapusage`: "total = 2048.00M  used = 0.00M ...".
func darwinSwap(line string) (totalKB, usedKB int64) {
	for _, m := range swapRe.FindAllStringSubmatch(line, -1) {
		v := atof(m[2])
		kb := int64(v * 1024)
		if m[3] == "G" {
			kb = int64(v * 1024 * 1024)
		}
		switch m[1] {
		case "total":
			totalKB = kb
		case "used":
			usedKB = kb
		}
	}
	return totalKB, usedKB
}

// parseUptimeText is the fallback for platforms whose collector prints `uptime`
// rather than a number of seconds. "up 3 days, 2:11" becomes seconds when the
// shape is recognisable, else 0.
func parseUptimeText(line string) int64 {
	uptimeTextRe := regexp.MustCompile(`up\s+(?:(\d+)\s+days?,\s*)?(?:(\d+):(\d+)|(\d+)\s+min)`)
	m := uptimeTextRe.FindStringSubmatch(line)
	if len(m) == 0 {
		return 0
	}
	days := atoi64(m[1])
	var hours, mins int64
	if m[2] != "" {
		hours, mins = atoi64(m[2]), atoi64(m[3])
	} else {
		mins = atoi64(m[4])
	}
	return days*86400 + hours*3600 + mins*60
}

// parseServices reads the "name=state" block. An empty state means the
// collector could not ask systemd about the unit (no systemctl, no systemd),
// which is unknown rather than a state of its own.
func parseServices(lines []string) []Service {
	out := make([]Service, 0, len(lines))
	for _, line := range lines {
		name, state, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || name == "" {
			continue
		}
		state = strings.TrimSpace(state)
		if state == "" {
			state = "unknown"
		}
		out = append(out, Service{Name: name, State: state})
	}
	return out
}

// parseDF reads `df -kP`: Filesystem 1024-blocks Used Available Capacity Mounted.
func parseDF(lines []string) []Disk {
	var out []Disk
	seen := map[string]bool{}
	for i, line := range lines {
		if i == 0 {
			continue // the header
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		mount := strings.Join(f[5:], " ")
		if seen[mount] || skipMount(f[0], mount) {
			continue
		}
		total := atoi64(f[1])
		if total <= 0 {
			continue
		}
		seen[mount] = true
		used := atoi64(f[2])
		avail := atoi64(f[3])
		out = append(out, Disk{
			Mount: mount, TotalKB: total, UsedKB: used, AvailKB: avail,
			Pct: pctOf(used, total),
		})
	}
	return out
}

// parseDFI reads `df -iP`: Filesystem Inodes IUsed IFree IUse% Mounted.
//
// Not every mount has an inode table. WSL's drvfs and 9p mounts print a
// placeholder row instead of an answer:
//
//	drivers  999 -999001  1000000  -  /usr/lib/wsl/drivers
//	C:\      999 -999001  1000000  -  /mnt/c
//
// A negative or overflowing IUsed, or an IUse% that is not a percentage ("-"),
// therefore means "this mount cannot answer" rather than a number: the row is
// dropped, so the disk keeps its byte counters and reports no inode usage
// instead of inodes_used=-999001 / inode_pct=-100000. (issue #17 D-3)
func parseDFI(lines []string) map[string]Disk {
	out := map[string]Disk{}
	for i, line := range lines {
		if i == 0 {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		inodes := atoi64(f[1])
		if inodes <= 0 {
			continue
		}
		used := atoi64(f[2])
		if used < 0 || used > inodes || !strings.HasSuffix(f[4], "%") {
			continue
		}
		mount := strings.Join(f[5:], " ")
		out[mount] = Disk{
			Mount: mount, Inodes: inodes, InodesUsed: used,
			InodePct: pctOf(used, inodes),
		}
	}
	return out
}

// mergeInodes folds the inode counts into the matching disk entries.
func mergeInodes(disks []Disk, inodes map[string]Disk) []Disk {
	for i := range disks {
		if in, ok := inodes[disks[i].Mount]; ok {
			disks[i].Inodes = in.Inodes
			disks[i].InodesUsed = in.InodesUsed
			disks[i].InodePct = in.InodePct
		}
	}
	return disks
}

func busiestPcts(disks []Disk) (diskPct, inodePct float64) {
	for _, d := range disks {
		if d.Pct > diskPct {
			diskPct = d.Pct
		}
		if d.Inodes > 0 && d.InodePct > inodePct {
			inodePct = d.InodePct
		}
	}
	return diskPct, inodePct
}

// skipMount drops the pseudo filesystems a health panel does not care about.
func skipMount(fs, mount string) bool {
	switch fs {
	case "devfs", "udev", "shm", "none":
		return true
	}
	for _, prefix := range []string{"/dev", "/sys", "/proc", "/run", "/System/Volumes", "/private/var/vm"} {
		if mount == prefix || strings.HasPrefix(mount, prefix+"/") {
			return true
		}
	}
	// Docker's overlay2 merged directories are views of the host filesystem and
	// repeat its numbers verbatim (four of them on a host with four containers);
	// only the merged directories are dropped, so a real /var/lib/docker mount
	// still counts. (issue #17 D-8)
	if strings.Contains(mount, "/overlay2/") && strings.HasSuffix(mount, "/merged") {
		return true
	}
	// The single files the container runtime bind-mounts into a container. Each
	// is a file on the host filesystem, so df reports the host's numbers again
	// under a path that is not a disk. (issue #17 D-8)
	switch mount {
	case "/etc/hosts", "/etc/hostname", "/etc/resolv.conf":
		return true
	}
	return false
}

// clipRaw bounds the raw output kept for an unparseable host.
func clipRaw(out string) string {
	out = strings.TrimRight(out, "\n")
	const max = 4096
	if len(out) > max {
		return out[:max] + "\n...[truncated]"
	}
	return out
}
