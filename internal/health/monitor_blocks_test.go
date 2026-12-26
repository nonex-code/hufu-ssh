package health

import (
	"context"
	"encoding/csv"
	"strings"
	"testing"
	"time"
)

// linuxMonitorOutput is a Linux round that answers the monitoring blocks the
// original health set did not ask for.
const linuxMonitorOutput = `# __hufu_health__
## hufu:os
Linux
## hufu:uptime
1000.00 2000.00
## hufu:load
0.50 0.40 0.30 1/100 42
## hufu:cores
4
## hufu:cpu
cpu  1000 100 500 8000 100 50 50 0 0 0
## hufu:cpu2
cpu  1300 120 600 8100 150 70 70 10 0 0
## hufu:meminfo
MemTotal:       1000000 kB
MemFree:         100000 kB
MemAvailable:    500000 kB
Buffers:          50000 kB
Cached:          200000 kB
SwapCached:           0 kB
Slab:             40000 kB
SwapTotal:       100000 kB
SwapFree:         50000 kB
## hufu:df
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/sda1          1000000   500000    500000      50% /
## hufu:dfi
Filesystem      Inodes  IUsed   IFree IUse% Mounted on
/dev/sda1        100000  10000   90000   10% /
## hufu:services
sshd=active
## hufu:netdev
eth0 1000000 2000000 1 2 3 4
lo 500 500 0 0 0 0
## hufu:tcp
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0035 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1
   1: 0100007F:1F90 0100007F:C350 01 00000000:00000000 00:00000000 00000000     0        0 2 1
   2: 0100007F:1F90 0100007F:C351 01 00000000:00000000 00:00000000 00000000     0        0 3 1
   3: 0100007F:1F90 0100007F:C352 06 00000000:00000000 00:00000000 00000000     0        0 4 1
## hufu:procs
213
## hufu:failedunits
2
## hufu:vmstat
oom_kill 3
## hufu:users
1
## hufu:end
`

func TestParseMonitorBlocks(t *testing.T) {
	now := time.Unix(1700000000, 0)
	res := Parse(linuxMonitorOutput, now)
	if res.Status != StatusOK {
		t.Fatalf("status = %q (%s)", res.Status, res.Reason)
	}
	s := res.Sample

	// CPU breakdown: deltas of the two /proc/stat reads. Total delta is
	// (1300+120+600+8100+150+70+70+10) - (1000+100+500+8000+100+50+50+0) = 620
	// and idle grew by (8100+150)-(8000+100) = 150, so 100*(1-150/620) = 75.8.
	if s.CPUPct != 75.8 {
		t.Fatalf("cpu pct = %v, want 75.8", s.CPUPct)
	}
	if s.CPUUser <= 0 || s.CPUSys <= 0 || s.CPUIowait <= 0 || s.CPUSteal <= 0 {
		t.Fatalf("cpu breakdown = %+v", s)
	}
	if s.CPUUser+s.CPUSys+s.CPUIowait+s.CPUSteal > 100 {
		t.Fatalf("cpu parts exceed 100%%: %+v", s)
	}

	// Memory details.
	if s.MemCachedKB != 200000 || s.MemBuffersKB != 50000 || s.MemSlabKB != 40000 {
		t.Fatalf("mem detail = cached %d buffers %d slab %d", s.MemCachedKB, s.MemBuffersKB, s.MemSlabKB)
	}

	// Network: cumulative counters, no rate yet (RateFrom runs in the collector).
	if len(s.Net) != 2 || s.Net[0].Name != "eth0" || s.Net[1].Name != "lo" {
		t.Fatalf("net = %+v", s.Net)
	}
	if s.Net[0].RxBytes != 1000000 || s.Net[0].TxBytes != 2000000 || s.Net[0].RxErr != 1 || s.Net[0].TxDrops != 4 {
		t.Fatalf("eth0 = %+v", s.Net[0])
	}
	if _, _, ok := s.NetRate(); ok {
		t.Fatal("a single sample must not report a rate")
	}

	// TCP counts from /proc/net/tcp states.
	if s.TCP == nil || s.TCP.Listen != 1 || s.TCP.Established != 2 || s.TCP.TimeWait != 1 {
		t.Fatalf("tcp = %+v", s.TCP)
	}
	if s.Procs != 213 || s.FailedUnits != 2 || s.OOMKill != 3 {
		t.Fatalf("procs=%d failed=%d oom=%d", s.Procs, s.FailedUnits, s.OOMKill)
	}
	if len(s.Unsupported) != 0 {
		t.Fatalf("unsupported = %v", s.Unsupported)
	}
}

func TestParseMonitorBlocksMissingAreUnsupported(t *testing.T) {
	// A host that answers the original health blocks only: the new metrics
	// must be named as unsupported, not read as zero.
	out := `## hufu:os
Linux
## hufu:uptime
10.0 20.0
## hufu:load
0.1 0.1 0.1 1/1 1
## hufu:cores
1
## hufu:meminfo
MemTotal:       1000 kB
MemAvailable:    500 kB
## hufu:users
0
## hufu:end
`
	res := Parse(out, time.Unix(1700000000, 0))
	if res.Status != StatusOK {
		t.Fatalf("missing monitoring blocks must not change the status: %q", res.Status)
	}
	s := res.Sample
	if s.TCP != nil {
		t.Fatalf("tcp must be nil when the host did not answer: %+v", s.TCP)
	}
	if len(s.Net) != 0 || s.Procs != 0 || s.FailedUnits != 0 || s.OOMKill != 0 {
		t.Fatalf("absent blocks must stay zero: %+v", s)
	}
	for _, block := range []string{"tcp", "procs", "failedunits", "vmstat"} {
		if s.Supports(block) {
			t.Fatalf("%q must be listed as unsupported: %v", block, s.Unsupported)
		}
	}
}

func TestParseFailedUnitsNoSystemctl(t *testing.T) {
	out := linuxMonitorOutput + "\n"
	out = strings.Replace(out, "## hufu:failedunits\n2\n", "## hufu:failedunits\nunsupported\n", 1)
	s := Parse(out, time.Unix(1700000000, 0)).Sample
	if s.Supports("failedunits") {
		t.Fatalf("failedunits must be unsupported without systemctl: %v", s.Unsupported)
	}
	if s.FailedUnits != 0 {
		t.Fatalf("failed units = %d", s.FailedUnits)
	}
}

func TestParseTCPFromSSSummary(t *testing.T) {
	lines := []string{
		"Total: 12",
		"TCP:   9 (estab 4, closed 2, orphaned 0, timewait 1)",
	}
	c, ok := parseTCP(lines)
	if !ok || c.Established != 4 || c.TimeWait != 1 {
		t.Fatalf("ss summary = %+v ok=%v", c, ok)
	}
	if _, ok := parseTCP([]string{"Total: 0"}); ok {
		t.Fatal("no tcp source must report unsupported")
	}
}

func TestRateFromNeedsTwoSamples(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	a := Sample{Time: t0, Net: []NetIface{{Name: "eth0", RxBytes: 1000, TxBytes: 2000}}}
	b := Sample{Time: t0.Add(10 * time.Second), Net: []NetIface{{Name: "eth0", RxBytes: 11000, TxBytes: 12000}}}

	first := a
	first.RateFrom(nil)
	if first.Net[0].HasRate {
		t.Fatal("the first sample has no previous one to subtract")
	}
	second := b
	second.RateFrom(&a)
	if !second.Net[0].HasRate || second.Net[0].RxBps != 1000 || second.Net[0].TxBps != 1000 {
		t.Fatalf("rate = %+v", second.Net[0])
	}
	if rx, tx, ok := second.NetRate(); !ok || rx != 1000 || tx != 1000 {
		t.Fatalf("net rate = %v/%v ok=%v", rx, tx, ok)
	}

	// An interface reset (counter went backwards) is unknown, not zero.
	reset := Sample{Time: t0.Add(20 * time.Second), Net: []NetIface{{Name: "eth0", RxBytes: 10, TxBytes: 20}}}
	reset.RateFrom(&b)
	if reset.Net[0].HasRate {
		t.Fatalf("a reset counter must not produce a rate: %+v", reset.Net[0])
	}
}

func TestCollectorFillsRateOnSecondRound(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	now := t0
	rounds := 0
	col := NewCollector("h", func(_ context.Context, command string) (string, error) {
		rounds++
		out := linuxMonitorOutput
		if rounds > 1 {
			out = strings.Replace(out, "eth0 1000000 2000000", "eth0 1010000 2005000", 1)
		}
		return out, nil
	})
	col.Now = func() time.Time { return now }
	col.Ring = NewRing(10)

	if _, err := col.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	if _, err := col.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	samples := col.Ring.Samples()
	if len(samples) != 2 {
		t.Fatalf("samples = %d", len(samples))
	}
	if samples[0].Net[0].HasRate {
		t.Fatal("the first sample must not carry a rate")
	}
	eth0 := samples[1].Net[0]
	if !eth0.HasRate || eth0.RxBps != 1000 || eth0.TxBps != 500 {
		t.Fatalf("second sample rate = %+v", eth0)
	}
}

func TestParseDeepAndDiskDelta(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	out := `## hufu:deep:ps
    PID COMMAND         %CPU %MEM
   1234 nginx            2.1  0.5
   5678 firefox         55.0 12.3
## hufu:deep:mem
    PID COMMAND         %CPU %MEM
   5678 firefox         55.0 12.3
   4321 java            10.0 40.0
## hufu:deep:diskstats
   8       0 sda 100 0 2000 50 100 0 4000 80 0 130 100
   8       1 sda1 100 0 2000 50 100 0 4000 80 0 130 100
 259       0 nvme0n1 10 0 100 5 10 0 200 6 0 11 9
## hufu:deep:file
  1234      0       65536
## hufu:deep:end
`
	d := ParseDeep(out, t0)
	if len(d.TopCPU) != 2 || d.TopCPU[0].PID != 1234 || d.TopCPU[1].Comm != "firefox" || d.TopCPU[1].CPUPct != 55 {
		t.Fatalf("top cpu = %+v", d.TopCPU)
	}
	if len(d.TopMem) != 2 || d.TopMem[1].MemPct != 40 {
		t.Fatalf("top mem = %+v", d.TopMem)
	}
	if d.OpenFiles != 1234 {
		t.Fatalf("open files = %d", d.OpenFiles)
	}
	if len(d.Unsupported) != 0 {
		t.Fatalf("unsupported = %v", d.Unsupported)
	}
	if len(d.counters) != 2 {
		t.Fatalf("whole disks = %+v", d.counters)
	}
	if _, ok := d.counters["sda1"]; ok {
		t.Fatal("a partition must not be counted as a disk")
	}

	// The next round, 10s later: sda read 200 sectors (+102400 bytes) and
	// wrote 400 (+204800 bytes), busy 100ms of the 10s.
	later := ParseDeep(strings.Replace(out,
		"   8       0 sda 100 0 2000 50 100 0 4000 80 0 130 100",
		"   8       0 sda 100 0 2200 50 100 0 4400 80 0 230 100", 1), t0.Add(10*time.Second))
	later.fillRates(&d)
	var io DiskIO
	found := false
	for _, got := range later.DiskIO {
		if got.Dev == "sda" {
			io, found = got, true
		}
	}
	if !found {
		t.Fatalf("disk io = %+v", later.DiskIO)
	}
	if io.ReadBps != 10240 || io.WriteBps != 20480 || io.UtilPct != 1 {
		t.Fatalf("disk io = %+v", io)
	}
}

func TestParseDeepUnsupportedHost(t *testing.T) {
	d := ParseDeep("## hufu:deep:unsupported\nDarwin\n## hufu:deep:end\n", time.Unix(1700000000, 0))
	if len(d.TopCPU) != 0 || d.OpenFiles != 0 || len(d.DiskIO) != 0 {
		t.Fatalf("deep = %+v", d)
	}
	if len(d.Unsupported) != 4 {
		t.Fatalf("unsupported = %v", d.Unsupported)
	}
}

func TestSamplesCSVKeepsHeaderAndAppendsColumns(t *testing.T) {
	base := time.Unix(1700000000, 0)
	tcp := TCPCounts{Established: 3, TimeWait: 2, Listen: 1}
	s := Sample{
		Time: base, OS: "linux", CPUPct: 12.5, Cores: 4, MemPct: 40,
		CPUUser: 5, CPUSys: 2, MemCachedKB: 100, Procs: 9, FailedUnits: 1, OOMKill: 2, TCP: &tcp,
		Net: []NetIface{{Name: "eth0", RxBytes: 10, TxBytes: 10, RxBps: 100, TxBps: 200, HasRate: true}},
	}
	b, err := SamplesCSV([]Sample{s})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := []string{
		"ts", "os", "cpu_pct", "cores", "load1", "load5", "load15",
		"mem_pct", "mem_used_kb", "mem_total_kb", "swap_pct",
		"disk_pct", "inode_pct", "uptime_s", "users",
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	for i, want := range wantPrefix {
		if rows[0][i] != want {
			t.Fatalf("column %d = %q, want %q (the first 15 columns are the original contract)", i, rows[0][i], want)
		}
	}
	col := map[string]string{}
	for i, name := range rows[0] {
		col[name] = rows[1][i]
	}
	for name, want := range map[string]string{
		"cpu_user": "5.0", "mem_cached_kb": "100", "net_rx_bps": "100.0",
		"tcp_established": "3", "procs": "9", "failed_units": "1", "oom_kill": "2",
	} {
		if col[name] != want {
			t.Fatalf("%s = %q, want %q", name, col[name], want)
		}
	}

	// Without a rate or TCP counts, the cells stay empty instead of 0.
	b, err = SamplesCSV([]Sample{{Time: base, OS: "linux"}})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ = csv.NewReader(strings.NewReader(string(b))).ReadAll()
	col = map[string]string{}
	for i, name := range rows[0] {
		col[name] = rows[1][i]
	}
	if col["net_rx_bps"] != "" || col["tcp_established"] != "" {
		t.Fatalf("absent values must be blank: %v", col)
	}
}
