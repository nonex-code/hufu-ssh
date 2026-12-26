package health

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// diskCounter is the raw /proc/diskstats triple the deep sample compares
// between two rounds. Sectors are 512 bytes.
type diskCounter struct {
	readSectors, writeSectors, ioMs int64
}

// ParseDeep turns a DeepCommand round into a Deep sample. Missing blocks are
// named in Unsupported, never reported as zero. now stamps the sample.
func ParseDeep(out string, now time.Time) Deep {
	sections := splitSections(out)
	d := Deep{At: now}
	d.TopCPU = parseProcList(sections["deep:ps"], 5)
	d.TopMem = parseProcList(sections["deep:mem"], 5)
	if len(d.TopCPU) == 0 {
		d.Unsupported = append(d.Unsupported, "ps")
	}
	if line := firstLine(sections["deep:file"]); line != "" {
		if f := strings.Fields(line); len(f) > 0 {
			d.OpenFiles = atoi(f[0])
		}
	} else {
		d.Unsupported = append(d.Unsupported, "file")
	}
	if counters := parseDiskstats(sections["deep:diskstats"]); len(counters) > 0 {
		d.counters = counters
	} else {
		d.Unsupported = append(d.Unsupported, "diskstats")
	}
	if osName := firstLine(sections["deep:unsupported"]); osName != "" {
		d.Unsupported = append(d.Unsupported, "os:"+osName)
	}
	return d
}

// parseProcList reads `ps -eo pid,comm,pcpu,pmem` rows, skipping headers and
// duplicates (a host where --sort is not supported prints a second header).
func parseProcList(lines []string, limit int) []Proc {
	var out []Proc
	seen := map[int]bool{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, Proc{
			PID:    pid,
			Comm:   strings.Join(f[1:len(f)-2], " "),
			CPUPct: round1(atof(f[len(f)-2])),
			MemPct: round1(atof(f[len(f)-1])),
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// parseDiskstats reads /proc/diskstats for whole disks only (partitions and
// loop/ram devices are skipped).
func parseDiskstats(lines []string) map[string]diskCounter {
	out := map[string]diskCounter{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		name := f[2]
		if !isWholeDisk(name) {
			continue
		}
		out[name] = diskCounter{
			readSectors:  atoi64(f[5]),
			writeSectors: atoi64(f[9]),
			ioMs:         atoi64(f[12]),
		}
	}
	return out
}

// isWholeDisk filters out partitions so the IO table does not show sda1 next
// to sda.
func isWholeDisk(name string) bool {
	for _, skip := range []string{"loop", "ram", "sr", "dm-", "md"} {
		if strings.HasPrefix(name, skip) {
			return false
		}
	}
	if strings.HasPrefix(name, "nvme") || strings.HasPrefix(name, "mmcblk") {
		return !strings.Contains(name, "p")
	}
	if len(name) < 3 || len(name) > 4 {
		return false
	}
	last := name[len(name)-1]
	return last >= 'a' && last <= 'z'
}

// fillRates subtracts the previous deep round's counters. A counter that went
// backwards (device reset) is skipped: unknown, not zero.
func (d *Deep) fillRates(prev *Deep) {
	if d == nil || prev == nil || len(prev.counters) == 0 {
		return
	}
	dt := d.At.Sub(prev.At).Seconds()
	if dt <= 0 {
		return
	}
	names := make([]string, 0, len(d.counters))
	for name := range d.counters {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cur := d.counters[name]
		p, ok := prev.counters[name]
		if !ok {
			continue
		}
		rs := cur.readSectors - p.readSectors
		ws := cur.writeSectors - p.writeSectors
		io := cur.ioMs - p.ioMs
		if rs < 0 || ws < 0 || io < 0 {
			continue
		}
		util := round1(100 * float64(io) / (dt * 1000))
		if util > 100 {
			util = 100
		}
		d.DiskIO = append(d.DiskIO, DiskIO{
			Dev:      name,
			ReadBps:  round1(float64(rs) * 512 / dt),
			WriteBps: round1(float64(ws) * 512 / dt),
			UtilPct:  util,
		})
	}
	sort.SliceStable(d.DiskIO, func(i, j int) bool {
		return d.DiskIO[i].ReadBps+d.DiskIO[i].WriteBps > d.DiskIO[j].ReadBps+d.DiskIO[j].WriteBps
	})
}

// DeepCollect sends DeepCommand and parses it. The previous round's counters
// are kept so disk throughput is a difference; the first round reports no
// DiskIO instead of zeros. It reuses the collector's timeout and breaker.
func (c *Collector) DeepCollect(ctx context.Context) (Deep, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	out, err := c.Exec(runCtx, DeepCommand)
	cancel()
	if err != nil {
		return Deep{}, err
	}
	d := ParseDeep(out, c.now())
	c.mu.Lock()
	prev := c.prevDeep
	c.prevDeep = &d
	c.mu.Unlock()
	d.fillRates(prev)
	return d, nil
}
