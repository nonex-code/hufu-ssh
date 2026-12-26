package completer

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openTestStore opens a store under a temp dir with a frozen clock.
func openTestStore(t *testing.T) (*FileStore, time.Time) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "complete"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	t.Cleanup(func() { _ = st.Close() })
	return st, now
}

// addRec appends one line the way the completer would.
func addRec(t *testing.T, st *FileStore, host, text string, at time.Time) Record {
	t.Helper()
	rec := Record{ID: newID(at.UnixMilli()), Text: text, K: normKey(text, isClientForTest), T: at.UnixMilli(), H: host}
	if err := st.Append(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// TestStoreRoundTripAndPrefixComplete: what is appended is read back and
// completes by prefix.
func TestStoreRoundTripAndPrefixComplete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	if err := st.Append(Record{Text: "kubectl get pods -n prod", K: "kubectl get", T: now.UnixMilli(), H: "prod"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// A second store over the same directory reads the line back.
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	cands := st2.Complete("prod", "kub")
	if len(cands) != 1 || cands[0].Text != "kubectl get pods -n prod" ||
		cands[0].Insert != "ectl get pods -n prod" || cands[0].Source != "host" {
		t.Fatalf("Complete = %+v", cands)
	}
	if got := st2.Complete("other", "kub"); len(got) != 0 {
		for _, c := range got {
			if c.Source != "global" {
				t.Fatalf("another host saw the line as its own: %+v", c)
			}
		}
	}
	if got := st2.TopKeys("prod", 5); len(got) != 1 || got[0].Key != "kubectl get" || got[0].Uses != 1 {
		t.Fatalf("TopKeys = %+v", got)
	}
}

// TestStorePausedWritesNothing is acceptance §6 #7: with paused set, Append
// leaves the file (size, mtime) exactly as it was.
func TestStorePausedWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	st.now = func() time.Time { return now }
	st.Append(Record{Text: "ls -l", K: "ls", T: now.UnixMilli(), H: "prod"})
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	path := st.historyPath("prod")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if err := st.Append(Record{Text: "rm -rf /tmp/x", K: "rm", T: now.UnixMilli(), H: "prod"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("paused store wrote: %d -> %d bytes, mtime %v -> %v",
			before.Size(), after.Size(), before.ModTime(), after.ModTime())
	}
	if got := st.Complete("prod", "rm"); len(got) != 0 {
		t.Fatalf("paused line reached the index: %+v", got)
	}
	// prefs.json holds the switch.
	if p := st.Prefs(); !p.Paused {
		t.Fatal("paused is not in the preferences")
	}
}

// TestStoreTornTailIsDroppedNotFatal is acceptance §6 #8: a half-written last
// line does not stop the earlier lines from loading, and the next append
// rewrites the file instead of writing behind the garbage.
func TestStoreTornTailIsDroppedNotFatal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	path := st.historyPath("prod")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	good, _ := json.Marshal(Record{ID: "a1", T: now.UnixMilli(), Text: "ls -la", K: "ls", H: "prod"})
	torn := append(append([]byte{}, good...), '\n')
	torn = append(torn, []byte(`{"id":"坏`)...)
	if err := os.WriteFile(path, torn, 0o600); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	st2.now = func() time.Time { return now }
	cands := st2.Complete("prod", "ls")
	if len(cands) != 1 || cands[0].Text != "ls -la" {
		t.Fatalf("earlier line lost: %+v", cands)
	}
	// The next append compacts: the torn line does not swallow it.
	if err := st2.Append(Record{Text: "pwd", K: "pwd", T: now.UnixMilli(), H: "prod"}); err != nil {
		t.Fatal(err)
	}
	st3, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	st3.now = func() time.Time { return now }
	if got := st3.Complete("prod", "pw"); len(got) != 1 {
		t.Fatalf("line written after the torn tail is unreadable: %+v", got)
	}
	if got := st3.Complete("prod", "ls"); len(got) != 1 {
		t.Fatalf("the good line was lost on compaction: %+v", got)
	}
}

// TestStoreRetentionDropsOldRows: rows older than retention are not offered,
// and Close rewrites the file without them.
func TestStoreRetentionDropsOldRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	old := now.Add(-120 * 24 * time.Hour)
	st.Append(Record{ID: "old", Text: "oldcmd --x", K: "oldcmd", T: old.UnixMilli(), H: "prod"})
	st.Append(Record{ID: "new", Text: "newcmd --x", K: "newcmd", T: now.UnixMilli(), H: "prod"})

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st2.now = func() time.Time { return now }
	defer st2.Close()
	if got := st2.Complete("prod", "old"); len(got) != 0 {
		t.Fatalf("expired row offered: %+v", got)
	}
	if got := st2.Complete("prod", "new"); len(got) != 1 {
		t.Fatalf("fresh row missing: %+v", got)
	}
	// old expired at load and new was deleted: all rows are gone, so Close
	// rewrites the file empty.
	if err := st2.Delete("new"); err != nil {
		t.Fatal(err)
	}
	if err := st2.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(st2.historyPath("prod"))
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.TrimSpace(string(data))) != 0 {
		t.Fatalf("compaction left rows: %q", data)
	}
}

// TestStoreClearHostAndDelete: clearing empties the file, deleting removes one.
func TestStoreClearHostAndDelete(t *testing.T) {
	st, now := openTestStore(t)
	addRec(t, st, "prod", "ls -l", now)
	r := addRec(t, st, "prod", "git status", now)
	if err := st.Delete(r.ID); err != nil {
		t.Fatal(err)
	}
	if got := st.Complete("prod", "git"); len(got) != 0 {
		t.Fatalf("deleted record offered: %+v", got)
	}
	if got := st.Complete("prod", "ls"); len(got) != 1 {
		t.Fatalf("other record lost: %+v", got)
	}
	if err := st.ClearHost("prod"); err != nil {
		t.Fatal(err)
	}
	if got := st.Complete("prod", "ls"); len(got) != 0 {
		t.Fatalf("cleared host still has records: %+v", got)
	}
	if fi, err := os.Stat(st.historyPath("prod")); err != nil || fi.Size() != 0 {
		t.Fatalf("cleared file: %v %v", fi, err)
	}
}

// TestStoreFreshDirectoryStaysUncreated: zero preset — an untouched store
// writes nothing at all.
func TestStoreFreshDirectoryStaysUncreated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Complete("prod", "ls"); len(got) != 0 {
		t.Fatalf("fresh store offered %+v", got)
	}
	if got := st.TopKeys("prod", 10); len(got) != 0 {
		t.Fatalf("fresh store ranked %+v", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a fresh store created %s (err %v)", dir, err)
	}
}

// TestStorePrefsAndPrefsFile: preferences live in prefs.json and survive a
// reload; abbreviations are cleaned of empty entries.
func TestStorePrefsAndPrefsFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAbbr([]Abbr{{K: "kl", V: "kubectl logs"}, {K: "", V: "x"}, {K: " ", V: "y"}}); err != nil {
		t.Fatal(err)
	}
	p := st.Prefs()
	p.RetentionDays = 30
	p.Pinned = []string{"kubectl get"}
	p.Hidden = []string{"rm"}
	if err := st.SetPrefs(p); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	got := st2.Prefs()
	if got.RetentionDays != 30 || len(got.Abbr) != 1 || got.Abbr[0].K != "kl" {
		t.Fatalf("prefs not persisted: %+v", got)
	}
	if len(got.Pinned) != 1 || len(got.Hidden) != 1 || !got.Sanitize {
		t.Fatalf("prefs lost fields: %+v", got)
	}
	data, err := os.ReadFile(filepath.Join(dir, "prefs.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"abbr"`) {
		t.Fatalf("prefs.json = %s", data)
	}
}

// TestStoreLoadsHundredThousandRows is acceptance §6 #9 without wall-clock
// assertions: 100k rows load and rank correctly (the timing is logged, and
// TestBenchmarkLoadHundredThousandRows measures it when asked).
func TestStoreLoadsHundredThousandRows(t *testing.T) {
	if testing.Short() {
		t.Skip("100k rows: skipped in -short")
	}
	dir := filepath.Join(t.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	path := st.historyPath("prod")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	const rows = 100000
	ts := now.UnixMilli()
	for i := 0; i < rows; i++ {
		fmt.Fprintf(w, `{"id":"r%d","t":%d,"text":"kubectl get pods -n ns%d","k":"kubectl get","h":"prod"}`+"\n", i, ts, i%50)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	st2.now = func() time.Time { return now }
	start := time.Now()
	top := st2.TopKeys("prod", 10)
	elapsed := time.Since(start)
	if len(top) != 1 || top[0].Key != "kubectl get" || top[0].Uses != rows {
		t.Fatalf("TopKeys = %+v", top)
	}
	cands := st2.Complete("prod", "kubectl get pods -n ns4")
	if len(cands) == 0 {
		t.Fatal("prefix complete found nothing in 100k rows")
	}
	t.Logf("100k rows: load + TopKeys(10) in %v", elapsed)
}

// BenchmarkStoreLoadHundredThousandRows measures what TestStoreLoads... only
// asserts: loading 100k rows and ranking TopKeys(10) (acceptance §6 #9:
// load < 1s, TopKeys < 50ms when run by hand).
func BenchmarkStoreLoadHundredThousandRows(b *testing.B) {
	dir := filepath.Join(b.TempDir(), "complete")
	st, err := Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	path := st.historyPath("prod")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		b.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	ts := now.UnixMilli()
	for i := 0; i < 100000; i++ {
		fmt.Fprintf(w, `{"id":"r%d","t":%d,"text":"kubectl get pods -n ns%d","k":"kubectl get","h":"prod"}`+"\n", i, ts, i%50)
	}
	w.Flush()
	f.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st2, err := Open(dir)
		if err != nil {
			b.Fatal(err)
		}
		st2.now = func() time.Time { return now }
		top := st2.TopKeys("prod", 10)
		if len(top) != 1 || top[0].Uses != 100000 {
			b.Fatalf("TopKeys = %+v", top)
		}
		_ = st2.Close()
	}
}

// TestFrecencyPrefersRecentCommands: an often-used old command loses to a
// recent one of the same count.
func TestFrecencyPrefersRecentCommands(t *testing.T) {
	st, now := openTestStore(t)
	old := now.Add(-30 * 24 * time.Hour)
	addRec(t, st, "prod", "oldcmd -x", old)
	addRec(t, st, "prod", "newcmd -x", now)
	if got := st.TopKeys("prod", 2); len(got) != 2 || got[0].Key != "newcmd" {
		t.Fatalf("TopKeys order = %+v", got)
	}
	// Three uses six weeks ago still weigh less than one use today.
	addRec(t, st, "prod", "oldcmd -x", old)
	addRec(t, st, "prod", "oldcmd -x", old)
	if got := st.TopKeys("prod", 2); got[0].Key != "newcmd" {
		t.Fatalf("frecency did not decay: %+v", got)
	}
}

// TestStoreHidesAndPins: hidden keys never show, pinned ones sort first.
func TestStoreHidesAndPins(t *testing.T) {
	st, now := openTestStore(t)
	for i := 0; i < 5; i++ {
		addRec(t, st, "prod", "kubectl get pods", now)
	}
	addRec(t, st, "prod", "kubectl get deploy", now)
	p := st.Prefs()
	p.Hidden = []string{"kubectl get pods"}
	p.Pinned = []string{"kubectl"}
	if err := st.SetPrefs(p); err != nil {
		t.Fatal(err)
	}
	got := st.Complete("prod", "kubectl")
	if len(got) != 1 || got[0].Text != "kubectl get deploy" {
		t.Fatalf("hidden/pinned: %+v", got)
	}
	p.Hidden = nil
	// "kubectl get deploy" is pinned via its first word and sorts before the
	// five-times-used, unpinned... which is pinned too (same first word), so
	// check the reverse: pinning a whole command puts it first.
	p.Pinned = []string{"kubectl get deploy"}
	if err := st.SetPrefs(p); err != nil {
		t.Fatal(err)
	}
	got = st.Complete("prod", "kubectl")
	if len(got) != 2 || got[0].Text != "kubectl get deploy" {
		t.Fatalf("pinned first: %+v", got)
	}
}
