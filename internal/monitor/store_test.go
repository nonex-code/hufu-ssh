package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

func sampleAt(t time.Time, cpu float64) health.Sample {
	return health.Sample{
		Time: t, OS: "linux", CPUPct: cpu, Cores: 4, Load1: 0.5, Load5: 0.4, Load15: 0.3,
		MemTotalKB: 1000, MemUsedKB: 500, MemPct: 50, DiskPct: 40, InodePct: 10, Procs: 100,
		Net: []health.NetIface{{Name: "eth0", RxBytes: int64(cpu * 1000), TxBytes: int64(cpu * 2000)}},
		TCP: &health.TCPCounts{Established: 3, TimeWait: 1, Listen: 2},
	}
}

func TestOpenCreatesHostDirUnderRoot(t *testing.T) {
	root := t.TempDir()
	st, err := Open(root, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(st.Dir()) != "web-1" {
		t.Fatalf("dir = %s", st.Dir())
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), metaFile)); err != nil {
		t.Fatalf("meta.json missing: %v", err)
	}
	// Shard names are raw-YYYY-MM-DD.<pid>.jsonl.gz.
	day := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	if err := st.Append(sampleAt(day, 10)); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(st.Dir(), "raw-2025-03-04."+itoa(os.Getpid())+".jsonl.gz")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("shard %s missing: %v", want, err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestSanitizeHostKey(t *testing.T) {
	cases := map[string]string{
		"web-1":     "web-1",
		"Prod.DB":   "prod.db",
		"user@host": "user%40host",
		"a/b":       "a%2Fb",
		"..":        "host",
		".":         "host",
		"web.":      "web",
		"web...":    "web",
		"":          "host",
		"CON":       "host-con",
		"nul.txt":   "host-nul.txt",
		"COM1":      "host-com1",
		"   ":       "%20%20%20",
		"主机":        "%E4%B8%BB%E6%9C%BA",
	}
	for in, want := range cases {
		if got := SanitizeHostKey(in); got != want {
			t.Fatalf("SanitizeHostKey(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("a", 100)
	if got := SanitizeHostKey(long); len(got) != 64 {
		t.Fatalf("long key = %d bytes, want 64", len(got))
	}
}

func TestAppendAndReadRangeUnion(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := st.Append(sampleAt(base.Add(time.Duration(i)*15*time.Second), float64(10+i))); err != nil {
			t.Fatal(err)
		}
	}
	// A second day lands in a second shard.
	if err := st.Append(sampleAt(base.Add(24*time.Hour), 99)); err != nil {
		t.Fatal(err)
	}
	got, err := st.ReadRange(time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("samples = %d", len(got))
	}
	if got[0].CPUPct != 10 || got[2].CPUPct != 12 || got[3].CPUPct != 99 {
		t.Fatalf("order = %v", got)
	}
	// Restricting the range filters without interpolating.
	got, err = st.ReadRange(base.Add(15*time.Second), base.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CPUPct != 11 || got[1].CPUPct != 12 {
		t.Fatalf("range = %+v", got)
	}
}

func TestTwoWritersMerge(t *testing.T) {
	root := t.TempDir()
	a, err := Open(root, "web")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(root, "web")
	if err != nil {
		t.Fatal(err)
	}
	a.pid, b.pid = 1001, 1002
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	// Both writers write the same instant (same ts) and each writes its own.
	for i := 0; i < 2; i++ {
		at := base.Add(time.Duration(i) * 15 * time.Second)
		if err := a.Append(sampleAt(at, 10)); err != nil {
			t.Fatal(err)
		}
		if err := b.Append(sampleAt(at, 20)); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Append(sampleAt(base.Add(30*time.Second), 30)); err != nil {
		t.Fatal(err)
	}
	got, err := a.ReadRange(time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("merged samples = %d, want 3 (no duplicate timestamps): %+v", len(got), got)
	}
	if got[0].CPUPct != 20 || got[1].CPUPct != 20 || got[2].CPUPct != 30 {
		t.Fatalf("the later writer must win at the same ts: %+v", got)
	}
}

func TestTruncatedGzipTailDoesNotPanic(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if err := st.Append(sampleAt(base.Add(time.Duration(i)*15*time.Second), float64(i))); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := st.shards()
	if err != nil || len(paths) != 1 {
		t.Fatalf("shards = %v err=%v", paths, err)
	}
	info, err := os.Stat(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash in the middle of the last append: cut into the
	// compressed member, not just its trailer.
	if err := os.Truncate(paths[0], info.Size()-30); err != nil {
		t.Fatal(err)
	}
	got, err := st.ReadRange(time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("a truncated tail must still yield the whole lines before it")
	}
	if len(got) >= 5 {
		t.Fatalf("the truncated line must not be read: %d samples", len(got))
	}
	for i, s := range got {
		if s.CPUPct != float64(i) {
			t.Fatalf("sample %d = %v", i, s.CPUPct)
		}
	}
}

// A cancelled caller stops the scan instead of parsing a year of shards for
// nobody.
func TestReadRangeContextCancelled(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := st.Append(sampleAt(base.Add(time.Duration(i)*15*time.Second), float64(i))); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := st.ReadRangeContext(ctx, time.Time{}, time.Time{}); err == nil {
		t.Fatal("a cancelled read must report ctx.Err()")
	}
	if _, err := st.CoverageContext(ctx); err == nil {
		t.Fatal("a cancelled coverage read must report ctx.Err()")
	}
	// A live context still answers.
	if got, err := st.ReadRangeContext(context.Background(), time.Time{}, time.Time{}); err != nil || len(got) != 3 {
		t.Fatalf("live read = %d samples, err=%v", len(got), err)
	}
}

func TestPurgeAndSize(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := st.Append(sampleAt(base.Add(time.Duration(i)*time.Second), float64(i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.OpenRun(Run{Start: base, App: "agent"}); err != nil {
		t.Fatal(err)
	}
	if st.Size() <= 0 {
		t.Fatal("size must count the files")
	}
	if err := st.Purge(); err != nil {
		t.Fatal(err)
	}
	got, _ := st.ReadRange(time.Time{}, time.Time{})
	if len(got) != 0 {
		t.Fatalf("purge left %d samples", len(got))
	}
	if len(st.ReadRuns()) != 0 {
		t.Fatal("purge must remove runs.jsonl too")
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), metaFile)); err != nil {
		t.Fatalf("purge must keep meta.json: %v", err)
	}
}

func TestOpenRunCloseRun(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)
	id, err := st.OpenRun(Run{Start: start, App: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.ReadRuns(); len(got) != 1 || !got[0].End.IsZero() {
		t.Fatalf("open run = %+v", got)
	}
	if err := st.CloseRun(id, start.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got := st.ReadRuns()
	if len(got) != 1 || !got[0].End.Equal(start.Add(5*time.Minute)) {
		t.Fatalf("closed run = %+v", got)
	}
	// Closing an unknown run is a no-op, not an error.
	if err := st.CloseRun("nope", start); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageGapsFromRuns(t *testing.T) {
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	day := func(h, m int) time.Time { return time.Date(2025, 3, 4, h, m, 0, 0, time.UTC) }
	// runs.jsonl: 10:00-10:05 and 11:00-11:10, written by hand the way a
	// previous process left them.
	lines := `{"id":"a","start":"2025-03-04T10:00:00Z","end":"2025-03-04T10:05:00Z","pid":1,"app":"agent"}
{"id":"b","start":"2025-03-04T11:00:00Z","end":"2025-03-04T11:10:00Z","pid":2,"app":"agent"}
`
	if err := os.WriteFile(filepath.Join(st.Dir(), runsFile), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	// Samples inside the runs only, one a minute so the only gap is the one
	// the client was not running.
	for _, at := range []time.Time{
		day(10, 0), day(10, 1), day(10, 2), day(10, 3), day(10, 4), day(10, 5),
		day(11, 0), day(11, 1), day(11, 2), day(11, 3), day(11, 4), day(11, 5),
	} {
		if err := st.Append(sampleAt(at, 5)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ReadRange(day(9, 0), day(12, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 12 {
		t.Fatalf("samples = %d", len(got))
	}
	cov, err := st.Coverage()
	if err != nil {
		t.Fatal(err)
	}
	if cov.Points != 12 || !cov.First.Equal(day(10, 0)) || !cov.Last.Equal(day(11, 5)) {
		t.Fatalf("coverage = %+v", cov)
	}
	if cov.Bytes <= 0 {
		t.Fatalf("bytes = %d", cov.Bytes)
	}
	want := Gap{From: day(10, 5), To: day(11, 0)}
	found := false
	for _, g := range cov.Gaps {
		if g.From.Equal(want.From) && g.To.Equal(want.To) {
			found = true
		}
	}
	if !found {
		t.Fatalf("Coverage().Gaps = %+v, want the 10:05→11:00 gap between the runs", cov.Gaps)
	}
	// The series has no point inside the gap.
	series := Aggregate(got, day(9, 0), day(12, 0), time.Minute)
	for _, s := range series {
		for _, p := range s.Points {
			if p.At.After(day(10, 6)) && p.At.Before(day(10, 59)) {
				t.Fatalf("series %s interpolated a point at %v", s.Field, p.At)
			}
		}
	}
}

func TestStateThreeWayAndCoverageEmpty(t *testing.T) {
	now := time.Date(2025, 3, 4, 12, 0, 0, 0, time.UTC)
	if got := State(nil, now); got != StateNotRunning {
		t.Fatalf("no runs = %q", got)
	}
	old := Run{Start: now.Add(-time.Hour), End: now.Add(-30 * time.Minute)}
	if got := State([]Run{old}, now); got != StateNotRunning {
		t.Fatalf("old run = %q", got)
	}
	live := Run{Start: now.Add(-time.Hour), End: now.Add(-10 * time.Second)}
	if got := State([]Run{live}, now); got != StateOK {
		t.Fatalf("just-closed run = %q", got)
	}
	open := Run{Start: now.Add(-time.Hour)}
	if got := State([]Run{open}, now); got != StateOK {
		t.Fatalf("open run = %q", got)
	}

	// An empty store answers not_running, not an error.
	st, err := Open(t.TempDir(), "web")
	if err != nil {
		t.Fatal(err)
	}
	cov, err := st.Coverage()
	if err != nil {
		t.Fatal(err)
	}
	if cov.State != StateNotRunning || cov.Points != 0 {
		t.Fatalf("empty coverage = %+v", cov)
	}
}
