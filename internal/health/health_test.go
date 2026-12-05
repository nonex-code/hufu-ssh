package health

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// linuxOutput is a recorded Linux collection round.
const linuxOutput = `# __hufu_health__
## hufu:os
Linux
## hufu:uptime
308123.45 1234567.89
## hufu:load
0.42 0.38 0.35 2/345 6789
## hufu:cores
8
## hufu:cpu
cpu  1000 50 500 8000 100 20 10 0 0 0
## hufu:cpu2
cpu  1100 55 550 8500 110 22 11 0 0 0
## hufu:meminfo
MemTotal:       15884 kB
MemFree:         9876 kB
MemAvailable:    9900 kB
Buffers:          100 kB
Cached:          1700 kB
SwapTotal:       2047 kB
SwapFree:        2047 kB
## hufu:df
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/sda1          10240000  4718592   5521408      46% /
/dev/sdb1         1900000000 1258291200 641907200     67% /data
## hufu:dfi
Filesystem      Inodes  IUsed   IFree IUse% Mounted on
/dev/sda1       655360  98304  557056   15% /
/dev/sdb1      122068992 12206899 109862093  10% /data
## hufu:services
sshd=active
ssh=inactive
## hufu:users
2
## hufu:end
`

// darwinOutput is a recorded macOS collection round.
const darwinOutput = `# __hufu_health__
## hufu:os
Darwin
## hufu:uptime
{ sec = 1700000000, usec = 123456 } Thu Nov 14 22:13:20 2023
## hufu:load
{ 1.75 2.00 2.25 }
## hufu:cores
10
## hufu:cpu
CPU usage: 5.26% user, 10.52% sys, 84.21% idle
## hufu:meminfo
17179869184
Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               12000.
Pages active:                            400000.
Pages inactive:                          100000.
Pages wired down:                        150000.
Pages occupied by compressor:             50000.
## hufu:swapinfo
total = 2048.00M  used = 512.00M  free = 1536.00M
## hufu:df
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/disk3s1s1   971350180 12000000 800000000     2% /
## hufu:dfi
Filesystem     Inodes  IUsed   IFree IUse% Mounted on
/dev/disk3s1s1 488245288 500000 487745288    1% /
## hufu:users
1
## hufu:end
`

func TestParseLinux(t *testing.T) {
	now := time.Unix(1700000000, 0)
	res := Parse(linuxOutput, now)
	if res.Status != StatusOK {
		t.Fatalf("status = %q (%s)", res.Status, res.Reason)
	}
	s := res.Sample
	if !s.IsLinux() || s.Cores != 8 {
		t.Fatalf("os = %q cores = %d", s.OS, s.Cores)
	}
	if s.CPUPct < 23 || s.CPUPct > 24 {
		t.Fatalf("cpu = %v, want about 23.7", s.CPUPct)
	}
	if s.Load1 != 0.42 || s.Load15 != 0.35 {
		t.Fatalf("load = %v/%v/%v", s.Load1, s.Load5, s.Load15)
	}
	if s.UptimeS != 308123 {
		t.Fatalf("uptime = %d", s.UptimeS)
	}
	if s.MemTotalKB != 15884 || s.MemUsedKB != 5984 || s.MemPct != 37.7 {
		t.Fatalf("mem = total %d used %d pct %v", s.MemTotalKB, s.MemUsedKB, s.MemPct)
	}
	if s.SwapTotalKB != 2047 || s.SwapUsedKB != 0 || s.SwapPct != 0 {
		t.Fatalf("swap = %d/%d %v", s.SwapUsedKB, s.SwapTotalKB, s.SwapPct)
	}
	if len(s.Disks) != 2 || s.Disks[1].Mount != "/data" || s.Disks[1].Pct != 66.2 {
		t.Fatalf("disks = %+v", s.Disks)
	}
	if s.Disks[0].Inodes != 655360 || s.Disks[0].InodePct != 15 {
		t.Fatalf("inodes = %+v", s.Disks[0])
	}
	if s.DiskPct != 66.2 || s.InodePct != 15 {
		t.Fatalf("aggregate disk/inode = %v/%v", s.DiskPct, s.InodePct)
	}
	if s.Users != 2 {
		t.Fatalf("users = %d", s.Users)
	}
	if st, _ := s.ServiceState("sshd"); st != "active" {
		t.Fatalf("sshd = %q", st)
	}
	if st, _ := s.ServiceState("ssh"); st != "inactive" {
		t.Fatalf("ssh = %q", st)
	}
}

func TestParseDarwin(t *testing.T) {
	now := time.Unix(1700003600, 0)
	res := Parse(darwinOutput, now)
	if res.Status != StatusOK {
		t.Fatalf("status = %q (%s)", res.Status, res.Reason)
	}
	s := res.Sample
	if s.OS != "darwin" || s.Cores != 10 {
		t.Fatalf("os = %q cores = %d", s.OS, s.Cores)
	}
	if s.CPUPct != 15.8 {
		t.Fatalf("cpu = %v", s.CPUPct)
	}
	if s.Load1 != 1.75 || s.Load5 != 2 || s.Load15 != 2.25 {
		t.Fatalf("load = %+v", s)
	}
	if s.UptimeS != 3600 {
		t.Fatalf("uptime = %d", s.UptimeS)
	}
	// 17179869184 bytes = 16777216 kB.
	if s.MemTotalKB != 16777216 {
		t.Fatalf("mem total = %d", s.MemTotalKB)
	}
	// 600000 pages * 16 KiB = 9,600,000 KiB used.
	if s.MemUsedKB != 9600000 {
		t.Fatalf("mem used = %d", s.MemUsedKB)
	}
	if s.SwapTotalKB != 2048*1024 || s.SwapUsedKB != 512*1024 || s.SwapPct != 25 {
		t.Fatalf("swap = %d/%d %v", s.SwapUsedKB, s.SwapTotalKB, s.SwapPct)
	}
	if s.DiskPct != 1.2 {
		t.Fatalf("disk = %v", s.DiskPct)
	}
}

func TestParseUnsupportedHost(t *testing.T) {
	out := `## hufu:os
FreeBSD
## hufu:uptime
 3:12PM  up 3 days,  2:11, 1 user, load averages: 0.10 0.20 0.30
## hufu:df
Filesystem 1024-blocks Used Available Capacity Mounted on
/dev/ada0p2 1000000 400000 600000 40% /
## hufu:users
1
`
	res := Parse(out, time.Now())
	if res.Status != StatusUnsupported {
		t.Fatalf("status = %q", res.Status)
	}
	if !strings.Contains(res.Reason, "freebsd") {
		t.Fatalf("reason = %q", res.Reason)
	}
	if res.Sample.OS != "freebsd" || res.Sample.DiskPct != 40 {
		t.Fatalf("sample = %+v", res.Sample)
	}
	if res.Sample.UptimeS != 3*86400+2*3600+11*60 {
		t.Fatalf("uptime = %d", res.Sample.UptimeS)
	}
	if res.Sample.Raw == "" {
		t.Fatal("an unsupported host must keep its raw output")
	}
}

func TestParseUnknownOS(t *testing.T) {
	res := Parse("no markers here\n", time.Now())
	if res.Status != StatusUnsupported || res.Sample.OS != "" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Reason, "could not identify") {
		t.Fatalf("reason = %q", res.Reason)
	}
}

func TestParseLinuxPartial(t *testing.T) {
	out := `## hufu:os
Linux
## hufu:cores
4
## hufu:df
Filesystem 1024-blocks Used Available Capacity Mounted on
/dev/sda1 1000 500 500 50% /
`
	res := Parse(out, time.Now())
	if res.Status != StatusPartial {
		t.Fatalf("status = %q", res.Status)
	}
	if res.Sample.Cores != 4 || res.Sample.DiskPct != 50 {
		t.Fatalf("sample = %+v", res.Sample)
	}
}

func TestParseSkipsPseudoFilesystems(t *testing.T) {
	out := `## hufu:os
Linux
## hufu:df
Filesystem 1024-blocks Used Available Capacity Mounted on
tmpfs 1000 500 500 50% /run
/dev/sda1 1000 100 900 10% /
`
	res := Parse(out, time.Now())
	if len(res.Sample.Disks) != 1 || res.Sample.Disks[0].Mount != "/" {
		t.Fatalf("disks = %+v", res.Sample.Disks)
	}
}

func TestRingBoundsAndOrder(t *testing.T) {
	r := NewRing(3)
	for i := 1; i <= 5; i++ {
		r.Add(Sample{UptimeS: int64(i)})
	}
	got := r.Samples()
	if len(got) != 3 || got[0].UptimeS != 3 || got[2].UptimeS != 5 {
		t.Fatalf("ring = %+v", got)
	}
	if r.Len() != 3 || r.Cap() != 3 {
		t.Fatalf("len/cap = %d/%d", r.Len(), r.Cap())
	}
}

func TestDeltasSincePrevAndStart(t *testing.T) {
	base := time.Unix(1700000000, 0)
	samples := []Sample{
		{Time: base, CPUPct: 10, Load1: 1, MemPct: 20, DiskPct: 30, UptimeS: 100},
		{Time: base.Add(15 * time.Second), CPUPct: 15, Load1: 1.5, MemPct: 25, DiskPct: 31, UptimeS: 115},
		{Time: base.Add(30 * time.Second), CPUPct: 40, Load1: 2.5, MemPct: 30, DiskPct: 32, UptimeS: 130},
	}
	deltas := Deltas(samples)
	byField := map[string]Delta{}
	for _, d := range deltas {
		byField[d.Field] = d
	}
	cpu := byField["cpu"]
	if cpu.Current != 40 || cpu.Prev != 15 || cpu.SincePrev != 25 || cpu.SinceStart != 30 {
		t.Fatalf("cpu delta = %+v", cpu)
	}
	if byField["uptime"].SinceStart != 30 {
		t.Fatalf("uptime delta = %+v", byField["uptime"])
	}
}

func TestDeltasWithOneSample(t *testing.T) {
	deltas := Deltas([]Sample{{CPUPct: 42}})
	for _, d := range deltas {
		if d.SincePrev != 0 || d.SinceStart != 0 {
			t.Fatalf("one sample must have no deltas: %+v", d)
		}
	}
	if Deltas(nil) != nil {
		t.Fatal("no samples must produce no deltas")
	}
}

func TestTopChanges(t *testing.T) {
	deltas := []Delta{
		{Field: "cpu", SincePrev: 2},
		{Field: "mem", SincePrev: -40},
		{Field: "disk", SincePrev: 0.5},
		{Field: "load1", SincePrev: 10},
	}
	top := TopChanges(deltas, 3)
	if len(top) != 3 || top[0].Field != "mem" || top[1].Field != "load1" || top[2].Field != "cpu" {
		t.Fatalf("top = %+v", top)
	}
}

func TestBuildSnapshot(t *testing.T) {
	base := time.Unix(1700000000, 0)
	samples := []Sample{{Time: base, CPUPct: 10}, {Time: base.Add(time.Second), CPUPct: 20}}
	snap := BuildSnapshot("prod", "s1", samples, DefaultThresholds(), StateConnected, StatusOK, "", "daemon session sampler", 15*time.Second)
	if snap.Host != "prod" || snap.SessionID != "s1" || snap.Current == nil || snap.Current.CPUPct != 20 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Total != 2 || snap.IntervalS != 15 || len(snap.Deltas) == 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !snap.TS.Equal(base.Add(time.Second)) {
		t.Fatalf("ts = %v", snap.TS)
	}
}

func TestNoSessionSnapshot(t *testing.T) {
	now := time.Unix(1700000000, 0)
	snap := NoSessionSnapshot("prod", "s9", now, DefaultThresholds())
	if snap.ConnectionState != StateNoSession || snap.Status != StatusNoSession {
		t.Fatalf("snapshot = %+v", snap)
	}
	for _, want := range []string{"s9", "prod", "connect"} {
		if !strings.Contains(snap.Reason, want) {
			t.Fatalf("reason %q missing %q", snap.Reason, want)
		}
	}
	if !snap.TS.Equal(now) {
		t.Fatalf("ts = %v", snap.TS)
	}
}

func TestThresholdLevel(t *testing.T) {
	th := DefaultThresholds()
	if th.Level(79.9) != LevelOK || th.Level(80) != LevelWarn || th.Level(90) != LevelCrit {
		t.Fatalf("levels = %s/%s/%s", th.Level(79.9), th.Level(80), th.Level(90))
	}
}

// fixedExec is a fake ExecFunc.
type fixedExec struct {
	calls int32
	out   string
	err   error
	delay time.Duration
}

func (f *fixedExec) exec(ctx context.Context, _ string) (string, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return f.out, f.err
}

func TestCollectorSuccess(t *testing.T) {
	exec := &fixedExec{out: linuxOutput}
	c := NewCollector("prod", exec.exec)
	c.Ring = NewRing(2)
	res, err := c.Collect(context.Background())
	if err != nil || res.Status != StatusOK {
		t.Fatalf("collect = %+v, %v", res, err)
	}
	if c.Ring.Len() != 1 {
		t.Fatalf("ring = %d", c.Ring.Len())
	}
}

func TestCollectorRetriesThenSucceeds(t *testing.T) {
	var calls int32
	c := NewCollector("prod", func(context.Context, string) (string, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return "", errors.New("transient")
		}
		return linuxOutput, nil
	})
	if _, err := c.Collect(context.Background()); err != nil {
		t.Fatalf("collect: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestCollectorTimeout(t *testing.T) {
	exec := &fixedExec{out: linuxOutput, delay: 200 * time.Millisecond}
	c := NewCollector("prod", exec.exec)
	c.Timeout = 20 * time.Millisecond
	c.Retries = 0
	start := time.Now()
	if _, err := c.Collect(context.Background()); err == nil {
		t.Fatal("expected a timeout")
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestCollectorCircuitBreaker(t *testing.T) {
	exec := &fixedExec{err: errors.New("down")}
	c := NewCollector("prod", exec.exec)
	c.Retries = 0
	c.MaxFailed = 2
	c.ResetAfter = time.Hour
	for i := 0; i < 2; i++ {
		if _, err := c.Collect(context.Background()); err == nil {
			t.Fatal("expected failure")
		}
	}
	if _, err := c.Collect(context.Background()); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("third call = %v, want ErrCircuitOpen", err)
	}
	if got := atomic.LoadInt32(&exec.calls); got != 2 {
		t.Fatalf("the open breaker still called the host: %d", got)
	}
}

func TestCollectorBreakerClosesAfterReset(t *testing.T) {
	now := time.Unix(1700000000, 0)
	exec := &fixedExec{err: errors.New("down")}
	c := NewCollector("prod", exec.exec)
	c.Retries = 0
	c.MaxFailed = 1
	c.ResetAfter = time.Minute
	c.Now = func() time.Time { return now }
	if _, err := c.Collect(context.Background()); err == nil {
		t.Fatal("expected failure")
	}
	now = now.Add(2 * time.Minute)
	exec.err = nil
	exec.out = linuxOutput
	if _, err := c.Collect(context.Background()); err != nil {
		t.Fatalf("collect after reset: %v", err)
	}
}

func TestCollectorCallerCancelDoesNotCount(t *testing.T) {
	exec := &fixedExec{delay: time.Second}
	c := NewCollector("prod", exec.exec)
	c.Timeout = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Collect(ctx); err == nil {
		t.Fatal("expected a cancellation")
	}
	if c.Failures() != 0 {
		t.Fatalf("a cancelled collection counted as failure: %d", c.Failures())
	}
}

func TestAlerterFiresRecoversAndCoolsDown(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := NewAlerter(5*time.Minute, []string{"sshd"})
	a.Now = func() time.Time { return now }

	hot := Sample{
		Time: now, MemTotalKB: 1000, MemUsedKB: 950, MemPct: 95,
		Disks:    []Disk{{Mount: "/", Pct: 95}},
		Services: []Service{{Name: "sshd", State: "inactive"}},
	}
	fresh := a.Evaluate(hot, StateConnected, "daemon session sampler")
	if len(fresh) != 3 {
		t.Fatalf("expected three alerts, got %+v", fresh)
	}
	for _, al := range fresh {
		if !al.Fresh {
			t.Fatalf("first evaluation must be fresh: %+v", al)
		}
		if al.At != now || al.Source == "" || al.ConnectionState != StateConnected {
			t.Fatalf("alert lacks provenance: %+v", al)
		}
	}

	// Still hot, inside the cooldown: carried, not fresh.
	now = now.Add(time.Second)
	again := a.Evaluate(hot, StateConnected, "daemon session sampler")
	for _, al := range again {
		if al.Fresh {
			t.Fatalf("cooldown did not suppress %+v", al)
		}
	}
	if len(a.Active()) != 3 {
		t.Fatalf("active = %+v", a.Active())
	}

	// Recovery.
	cold := Sample{Time: now, MemTotalKB: 1000, MemUsedKB: 100, MemPct: 10,
		Disks: []Disk{{Mount: "/", Pct: 10}}, Services: []Service{{Name: "sshd", State: "active"}}}
	now = now.Add(time.Second)
	recovered := a.Evaluate(cold, StateConnected, "daemon session sampler")
	if len(recovered) != 3 {
		t.Fatalf("expected three recoveries, got %+v", recovered)
	}
	for _, al := range recovered {
		if !al.Cleared || !al.Fresh {
			t.Fatalf("recovery not flagged: %+v", al)
		}
	}
	if len(a.Active()) != 0 {
		t.Fatalf("active after recovery = %+v", a.Active())
	}

	// Flapping inside the cooldown: no second notification.
	now = now.Add(time.Second)
	fresh = a.Evaluate(hot, StateConnected, "daemon session sampler")
	for _, al := range fresh {
		if al.Fresh {
			t.Fatalf("cooldown did not survive a recovery: %+v", al)
		}
	}
}

func TestAlerterConnectionLost(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := NewAlerter(time.Minute, nil)
	a.Now = func() time.Time { return now }
	lost := a.ConnectionLost(now, "daemon session sampler")
	if len(lost) != 1 || lost[0].Kind != AlertConnection || !lost[0].Fresh {
		t.Fatalf("lost = %+v", lost)
	}
	if next := a.ConnectionLost(now, "daemon session sampler"); len(next) != 0 {
		t.Fatalf("a second report inside the cooldown produced %+v", next)
	}
}

func TestEncodeSnapshotBounded(t *testing.T) {
	base := time.Unix(1700000000, 0)
	samples := make([]Sample, 40)
	for i := range samples {
		samples[i] = Sample{Time: base.Add(time.Duration(i) * time.Second), Raw: strings.Repeat("x", 2000)}
	}
	snap := BuildSnapshot("prod", "s1", samples, DefaultThresholds(), StateConnected, StatusUnsupported, "raw", "test", 15*time.Second)
	b, err := EncodeSnapshot(snap, 4096)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(b) > 4096 {
		t.Fatalf("encoded %d bytes", len(b))
	}
	var back Snapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("truncated output is not JSON: %v", err)
	}
	if back.Host != "prod" {
		t.Fatalf("snapshot lost its host: %+v", back)
	}
}

func TestEncodeSnapshotSmallIsComplete(t *testing.T) {
	snap := BuildSnapshot("prod", "s1", []Sample{{}}, DefaultThresholds(), StateConnected, StatusOK, "", "test", 15*time.Second)
	b, err := EncodeSnapshot(snap, MaxToolBytes)
	if err != nil {
		t.Fatal(err)
	}
	var back Snapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Current == nil || len(back.Samples) != 1 {
		t.Fatalf("complete snapshot was trimmed: %+v", back)
	}
}

func TestRedactSnapshot(t *testing.T) {
	snap := Snapshot{
		Reason:  "auth failed with hunter2",
		Current: &Sample{Raw: "password=hunter2"},
		Samples: []Sample{{Raw: "hunter2 again"}},
		Alerts:  []Alert{{Message: "secret hunter2"}},
	}
	RedactSnapshot(&snap, []string{"hunter2"})
	for _, text := range []string{snap.Reason, snap.Current.Raw, snap.Samples[0].Raw, snap.Alerts[0].Message} {
		if strings.Contains(text, "hunter2") {
			t.Fatalf("secret left in %q", text)
		}
	}
	if !strings.Contains(snap.Current.Raw, "***") {
		t.Fatalf("redaction marker missing: %q", snap.Current.Raw)
	}
}

func TestSamplesCSV(t *testing.T) {
	base := time.Unix(1700000000, 0)
	b, err := SamplesCSV([]Sample{{Time: base, OS: "linux", CPUPct: 12.5, Cores: 4, MemPct: 40}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0][0] != "ts" || rows[1][2] != "12.5" || rows[1][1] != "linux" {
		t.Fatalf("csv = %v", rows)
	}
}
