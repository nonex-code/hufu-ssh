package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The crash record (crash.go): what a vanished window leaves behind.
//
// crashFile is pointed at a temp file for every test here, so nothing is ever
// written into the user's real ~/.hufu-ssh.

func withTempCrashFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "crash.log")
	old := crashFile
	crashFile = func() string { return path }
	t.Cleanup(func() { crashFile = old })
	return path
}

// TestRecordCrashWritesTheStack: a record holds when, the build, where, the
// panic value and the goroutine stack; a second crash appends after the first.
func TestRecordCrashWritesTheStack(t *testing.T) {
	path := withTempCrashFile(t)
	got := RecordCrash("test view", "boom: nil map", nil)
	if got != path {
		t.Fatalf("RecordCrash wrote to %q, want %q", got, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the crash log: %v", err)
	}
	rec := string(raw)
	for _, want := range []string{
		"=== hufu-ssh crash ",
		"where: test view",
		"panic: boom: nil map",
		"goroutine ",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("the crash record is missing %q:\n%s", want, rec)
		}
	}
	// A stack frame of the panic is in it.
	if !strings.Contains(rec, "RecordCrash") {
		t.Errorf("the record carries no stack:\n%s", rec)
	}

	// A second crash appends; the first is still there.
	RecordCrash("second", "again", []byte("goroutine 1 [running]:\nmain.main()\n"))
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the crash log again: %v", err)
	}
	rec = string(raw)
	if n := strings.Count(rec, "=== hufu-ssh crash "); n != 2 {
		t.Errorf("two crashes gave %d records:\n%s", n, rec)
	}
	if !strings.Contains(rec, "where: second") || !strings.Contains(rec, "panic: again") {
		t.Errorf("the second record is not in the log:\n%s", rec)
	}
}

// TestGuardedViewRecordsAPanicAndKeepsTheFrame: a view that panics is recorded,
// the frame still draws (the fallback line) and nothing panics out of it.
func TestGuardedViewRecordsAPanicAndKeepsTheFrame(t *testing.T) {
	path := withTempCrashFile(t)
	view := guardedView("panicking view", func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			ui.Text(c, "before the crash")
			panic("view exploded")
		})
	})
	// The tester builds the view the way mygo does: a panic here would fail the
	// test (it would be an unrecovered panic in the frame).
	tt := ui.NewTester(view, 800, 400)
	tt.Frame()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no crash record was written: %v", err)
	}
	rec := string(raw)
	for _, want := range []string{"where: panicking view", "panic: view exploded", "goroutine "} {
		if !strings.Contains(rec, want) {
			t.Errorf("the crash record is missing %q:\n%s", want, rec)
		}
	}
	// The frame drew the fallback line instead of dying.
	if !tt.HasText("界面绘制出错") {
		t.Fatalf("the frame did not fall back to the crash line: %v", tt.Texts())
	}
	if !tt.HasText("panicking view") {
		t.Fatalf("the fallback line does not say where the crash was: %v", tt.Texts())
	}

	// The next frame of a fixed view draws normally again (nothing sticky).
	good := guardedView("good view", func(c *ui.Context) {
		ui.Text(c, "fine now")
	})
	tt2 := ui.NewTester(good, 400, 200)
	tt2.Frame()
	if !tt2.HasText("fine now") || tt2.HasText("界面绘制出错") {
		t.Fatalf("a healthy view drew the crash line: %v", tt2.Texts())
	}
}

// TestOnMainRecordsAPanic: the callbacks the window hands to the agent and the
// dial run through onMain; a panic in one is recorded and does not leave it.
func TestOnMainRecordsAPanic(t *testing.T) {
	path := withTempCrashFile(t)
	a := readyApp(demoHosts...)
	ran := false
	a.onMain(func() {
		ran = true
		panic("callback exploded")
	})
	if !ran {
		t.Fatal("onMain did not run the callback")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no crash record from onMain: %v", err)
	}
	rec := string(raw)
	for _, want := range []string{"where: onMain", "panic: callback exploded", "goroutine "} {
		if !strings.Contains(rec, want) {
			t.Errorf("the crash record is missing %q:\n%s", want, rec)
		}
	}
	// The app still works afterwards: the next callback runs.
	again := false
	a.onMain(func() { again = true })
	if !again {
		t.Fatal("a crash in one callback stopped the next one")
	}
}

// TestCrashNoticeOnTheStartPage: a crash record from the last run is said once
// on the start page, and a record that is days old is not news any more.
func TestCrashNoticeOnTheStartPage(t *testing.T) {
	path := withTempCrashFile(t)
	a := readyApp(demoHosts...)
	if got := a.crashNotice(); got != "" {
		t.Fatalf("no crash log, yet a notice: %q", got)
	}
	RecordCrash("view", "boom", []byte("goroutine 1 [running]:\n"))
	a.noteCrashAtStart()
	notice := a.crashNotice()
	if !strings.Contains(notice, path) {
		t.Fatalf("the notice does not name the log: %q", notice)
	}
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("上次异常退出") {
		t.Fatalf("the start page does not say the last run crashed: %v", tt.Texts())
	}

	// A record older than a day is history.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("age the crash log: %v", err)
	}
	b := readyApp(demoHosts...)
	b.noteCrashAtStart()
	if got := b.crashNotice(); got != "" {
		t.Fatalf("a two-day-old crash log still shows a notice: %q", got)
	}
}

// TestCrashLogPathIsInTheAppDirectory: the record lives beside the vault
// (~/.hufu-ssh/crash.log on a normal install).
func TestCrashLogPathIsInTheAppDirectory(t *testing.T) {
	old := crashFile
	crashFile = crashLogPath
	t.Cleanup(func() { crashFile = old })
	if got := CrashLogPath(); !strings.HasSuffix(got, "crash.log") {
		t.Fatalf("CrashLogPath = %q, want a crash.log", got)
	}
	if CrashLogPath() != crashFile() {
		t.Fatalf("CrashLogPath (%q) and the writer's path (%q) differ", CrashLogPath(), crashFile())
	}
}
