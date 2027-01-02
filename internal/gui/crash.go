package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/version"
)

// Crash records.
//
// On Windows the window has no console: a panic used to end the process with
// nothing left behind, so "the app sometimes vanishes while I use the terminal"
// could not be diagnosed at all. Every crash is now appended to
// ~/.hufu-ssh/crash.log with when, the build, where it happened, the panic
// value and the whole goroutine stack — and the paths a panic most plausibly
// comes from (a frame's view, the callbacks mygo runs for us) are wrapped so
// one bad frame costs a frame, not the process.
//
// SetCrashOutput in main.go covers what CANNOT be recovered: a fatal error such
// as "concurrent map writes" or a panic in a goroutine nobody recovers.

// crashMu serialises appends: a panic may come from any goroutine, and two at
// once must not interleave their records.
var crashMu sync.Mutex

// crashFile is where records go: crashLogPath, overridden by a test so it
// never writes into the user's real ~/.hufu-ssh.
var crashFile = crashLogPath

// crashLogPath is where the crash records go: crash.log in the app's directory
// (~/.hufu-ssh on a normal install), falling back to the system temp directory
// when the home directory cannot be found.
func crashLogPath() string {
	if dir, err := appdir.Dir(); err == nil && dir != "" {
		return filepath.Join(dir, "crash.log")
	}
	return filepath.Join(os.TempDir(), "hufu-ssh-crash.log")
}

// RecordCrash appends one crash record to the crash log: when, the build, where
// it happened, the panic value and the goroutine stack (pass debug.Stack(), or
// nil to take it here). It never panics itself — a failure while logging must
// not take the window down twice — and returns the path it wrote to.
//
// main.go calls it from its own recover; the view and callback wrappers in this
// package call it too.
func RecordCrash(where string, r any, stack []byte) string {
	path := crashFile()
	if len(stack) == 0 {
		stack = debug.Stack()
	}
	rec := fmt.Sprintf("=== hufu-ssh crash %s (version %s, pid %d) ===\nwhere: %s\npanic: %v\n%s\n",
		time.Now().Format(time.RFC3339), strings.TrimSpace(version.Value), os.Getpid(),
		where, r, strings.TrimRight(string(stack), "\n"))
	crashMu.Lock()
	defer crashMu.Unlock()
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o700)
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(rec + "\n")
		_ = f.Close()
	}
	return path
}

// CrashLogPath is the file every crash record goes to: crash.log in the app's
// directory (~/.hufu-ssh on a normal install). main.go points the runtime's own
// fatal-error output at it too.
func CrashLogPath() string { return crashLogPath() }

// EnableFatalCrashOutput points the runtime's own crash output at the crash log:
// that is what catches what cannot be recovered — a fatal error such as
// "concurrent map writes", or a panic in a goroutine nobody recovers. Best
// effort: when the file cannot be opened the runtime keeps writing to stderr.
func EnableFatalCrashOutput() {
	path := crashFile()
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	// SetCrashOutput duplicates the descriptor: the file may be closed at once.
	defer f.Close()
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}

// guardView runs one frame's build with a recover around it: a panic inside the
// view is recorded and the frame draws a short line instead of taking the
// process with it. It reports whether the frame panicked.
func guardView(c *ui.Context, where string, draw func()) (crashed bool) {
	defer func() {
		if r := recover(); r != nil {
			crashed = true
			RecordCrash(where, r, debug.Stack())
		}
	}()
	draw()
	return false
}

// crashFrameView is what the window draws for a frame whose view panicked: one
// line saying so and where the record is. It depends on nothing but the
// context, so it cannot panic the same way the view just did.
func crashFrameView(c *ui.Context, where string) {
	muted := ui.Color{R: 0x88, G: 0x88, B: 0x88, A: 255}
	if t := c.Theme(); t != nil {
		muted = t.TextMuted
	}
	ui.Column(c).Fill().Padding(24).Gap(8).Children(func() {
		ui.Text(c, tr("界面绘制出错（已记入崩溃日志）")).FontSize(fontPage).Bold()
		ui.Text(c, where+" · "+crashFile()).FontSize(fontSmall).TextColor(muted)
		ui.Text(c, tr("程序仍在运行；重新打开窗口或重启后若仍出现，请把上面的 crash.log 发给开发者。")).
			FontSize(fontSmall)
	})
}

// guardedView wraps a view function for mygo: a panic in it is recorded and the
// frame falls back to crashFrameView.
func guardedView(where string, view func(*ui.Context)) func(*ui.Context) {
	return func(c *ui.Context) {
		if guardView(c, where, func() { view(c) }) {
			crashFrameView(c, where)
		}
	}
}

// crashLogAge is how old the crash log may be at startup for the start page to
// say the last run ended badly: a record from a week ago is history, not news.
const crashLogAge = 24 * time.Hour

// noteCrashAtStart remembers whether a crash record from before this launch is
// there, so the start page can say so once.
func (a *App) noteCrashAtStart() {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := os.Stat(crashFile())
	if err != nil || st.IsDir() {
		a.crashAtStart = time.Time{}
		return
	}
	if age := time.Since(st.ModTime()); age < 0 || age > crashLogAge {
		a.crashAtStart = time.Time{}
		return
	}
	a.crashAtStart = st.ModTime()
}

// crashNotice is the line the start page shows when the previous run left a
// crash record; empty when it did not.
func (a *App) crashNotice() string {
	a.mu.Lock()
	at := a.crashAtStart
	a.mu.Unlock()
	if at.IsZero() {
		return ""
	}
	return tr("上次异常退出（") + at.Local().Format("01-02 15:04") + tr("），详情见 ") + crashFile()
}
