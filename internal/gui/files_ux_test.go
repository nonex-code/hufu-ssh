package gui

import (
	"image/color"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// filesUXLocal is the local folder the UX tests list: the platform's form of
// /tmp/work, so the pane's filepath joining (parentOf, joinPath) produces the
// same paths the stub listing uses.
func filesUXLocal() string {
	return filepath.Join(string(filepath.Separator), "tmp", "work")
}

// lpath joins names under filesUXLocal with the local separator.
func lpath(parts ...string) string {
	p := filesUXLocal()
	for _, s := range parts {
		p = joinPath(p, s, false)
	}
	return p
}

// filesUXApp is the file panel as issue #35 draws it: local on the left with a
// folder and two files, remote on the right with a folder, a script, a text
// file and an archive. fp.files stays nil so nothing touches a session; the
// tests that queue transfers set it to a zero *agent.Files (the queue only
// stores the pointer, no worker runs headless).
func filesUXApp() *App {
	a := filesApp(
		agent.FileEntry{Name: "bin", Path: "/srv/app/bin", Dir: true, Mode: "drwxr-xr-x"},
		agent.FileEntry{Name: "run.sh", Path: "/srv/app/run.sh", Size: 2048, Mode: "-rwxr-xr-x"},
		agent.FileEntry{Name: "README.md", Path: "/srv/app/README.md", Size: 1024, Mode: "-rw-r--r--"},
		agent.FileEntry{Name: "release.tar.gz", Path: "/srv/app/release.tar.gz", Size: 10485760, Mode: "-rw-r--r--"},
	)
	fp := &a.tabs[0].filesPane
	root := filesUXLocal()
	fp.local.root, fp.local.addr = root, root
	fp.local.children = map[string][]agent.FileEntry{
		root: {
			{Name: "upload.txt", Path: lpath("upload.txt"), Size: 512, Mode: "-rw-r--r--"},
			{Name: "notes.md", Path: lpath("notes.md"), Size: 120, Mode: "-rw-r--r--"},
			{Name: "proj", Path: lpath("proj"), Dir: true, Mode: "drwxr-xr-x"},
		},
	}
	fp.local.expanded = map[string]bool{root: true}
	return a
}

func countLabel(tt *ui.Tester, want string) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == want {
			n++
		}
	}
	return n
}

func absF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// TestFilesPaneHasTwoToolbarsAndColumnHeaders is the layout of issue #35: two
// panes side by side, each with its own toolbar (back, forward, up, refresh,
// new folder, rename, delete), an editable address bar and a table with
// column headers; the two transfers sit between them and the queue along the
// bottom.
func TestFilesPaneHasTwoToolbarsAndColumnHeaders(t *testing.T) {
	a := filesUXApp()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Each pane carries the table's column headers.
	for _, col := range []string{"名称", "大小", "权限", "修改时间"} {
		if n := countLabel(tt, col); n != 2 {
			t.Fatalf("column header %q appears %d times, want one per pane: %v", col, n, tt.Texts())
		}
	}
	// Both panes have every toolbar action. Text buttons name themselves and
	// paint a text child, so each shows up twice per pane.
	for _, label := range []string{"后退", "前进", "上一级", "刷新"} {
		if n := countLabel(tt, label); n != 2 {
			t.Fatalf("toolbar icon %q appears %d times, want one per pane: %v", label, n, tt.Texts())
		}
	}
	for _, label := range []string{"新建文件夹", "重命名", "删除"} {
		if n := countLabel(tt, label); n < 2 {
			t.Fatalf("toolbar action %q appears %d times, want it in both panes: %v", label, n, tt.Texts())
		}
	}
	if !tt.HasText("展开或折叠 bin") {
		t.Fatalf("the folder chevron is gone: %v", tt.Texts())
	}
	if !tt.HasText("3 项") || !tt.HasText("4 项") {
		t.Fatalf("the pane title should count its entries: %v", tt.Texts())
	}

	// Geometry: local | transfers | remote, and the queue under both panes.
	local, ok1 := tt.Find("本地")
	remote, ok2 := tt.Find("远端 · demo")
	up, ok3 := tt.Find("上传 →")
	down, ok4 := tt.Find("← 下载")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("missing pane or transfer labels: %v", tt.Texts())
	}
	if !(local.X < up.X && up.X < remote.X) {
		t.Fatalf("the transfers must sit between the panes: local %.0f, upload %.0f, remote %.0f",
			local.X, up.X, remote.X)
	}
	if down.Y <= up.Y {
		t.Fatalf("download (%.0f) should be under upload (%.0f)", down.Y, up.Y)
	}
	queue, ok := tt.Find("传输队列")
	if !ok {
		t.Fatalf("no transfer queue: %v", tt.Texts())
	}
	row, ok := tt.Find("run.sh")
	if !ok {
		t.Fatalf("no remote row: %v", tt.Texts())
	}
	if queue.Y <= row.Y {
		t.Fatalf("the queue (y %.0f) must be under the panes (row at y %.0f)", queue.Y, row.Y)
	}
	// Headers sit above the rows they describe.
	head, ok := tt.Find("名称")
	if !ok || head.Y >= row.Y {
		t.Fatalf("the column header (y %.0f) must be above the rows (y %.0f)", head.Y, row.Y)
	}
}

// TestFilesTransfersFollowTheSelection checks the middle column's two buttons:
// disabled with nothing selected, and each queueing the selected entries into
// the other pane's folder.
func TestFilesTransfersFollowTheSelection(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	fp := &a.tabs[0].filesPane
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if a.q.active() != 0 {
		t.Fatalf("nothing should be queued yet: %v", a.q.snapshot(10))
	}
	// With nothing selected the upload button is disabled: pressing it queues
	// nothing.
	_ = tt.Click("上传 →")
	tt.Frame()
	if len(a.q.snapshot(10)) != 0 {
		t.Fatalf("a disabled upload queued %+v", a.q.snapshot(10))
	}

	// A local file goes to the remote folder.
	if err := tt.Click("upload.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("上传 →"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	jobs := a.q.snapshot(10)
	if len(jobs) != 1 || !jobs[0].up || jobs[0].local != lpath("upload.txt") || jobs[0].remote != "/srv/app/upload.txt" {
		t.Fatalf("upload job = %+v", jobs)
	}
	if !tt.HasText("传输队列") || !tt.HasText("排队") {
		t.Fatalf("the queued job is not in the queue: %v", tt.Texts())
	}

	// A remote file downloads into the local folder.
	if err := tt.Click("run.sh"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("← 下载"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	jobs = a.q.snapshot(10)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d: %+v", len(jobs), jobs)
	}
	j := jobs[1]
	if j.up || j.remote != "/srv/app/run.sh" || j.local != lpath("run.sh") {
		t.Fatalf("download job = %+v", j)
	}

	// Nothing selected on the remote side: download is disabled again.
	fp.remote.clear()
	tt.Frame()
	_ = tt.Click("← 下载")
	tt.Frame()
	if len(a.q.snapshot(10)) != 2 {
		t.Fatalf("a disabled download queued a job: %+v", a.q.snapshot(10))
	}
}

func TestFilesSelectionClickCtrlShiftAndSelectAll(t *testing.T) {
	a := filesUXApp()
	fp := &a.tabs[0].filesPane
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// A plain click selects one row.
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.local.count() != 1 || !fp.local.sel[lpath("notes.md")] {
		t.Fatalf("plain click: selection = %v", fp.local.sel)
	}

	// Ctrl-click adds a second row.
	if err := tt.ClickWith(ui.Ctrl, "upload.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.local.count() != 2 {
		t.Fatalf("ctrl-click: selection = %v", fp.local.sel)
	}

	// A plain click narrows it back and sets the anchor; Shift-click then
	// takes the range from that anchor, in the order the pane draws the rows
	// (folders first: proj, notes.md, upload.txt).
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ClickWith(ui.Shift, "upload.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.local.count() != 2 || !fp.local.sel[lpath("notes.md")] || !fp.local.sel[lpath("upload.txt")] {
		t.Fatalf("shift-click range: selection = %v", fp.local.sel)
	}
	if err := tt.ClickWith(ui.Shift, "proj"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.local.count() != 2 || !fp.local.sel[lpath("proj")] || !fp.local.sel[lpath("notes.md")] {
		t.Fatalf("a second shift-click ranges from the same anchor: selection = %v", fp.local.sel)
	}

	// Ctrl+A selects everything the clicked pane shows and leaves the other.
	if err := tt.Click("upload.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Frame()
	if fp.local.count() != 3 {
		t.Fatalf("Ctrl+A: selection = %v", fp.local.sel)
	}
	if fp.remote.count() != 0 {
		t.Fatalf("Ctrl+A touched the other pane: %v", fp.remote.sel)
	}
}

// TestFilesDoubleClickEntersFolder checks that a double click opens a folder:
// the pane lists it and the address bar follows, while a single click only
// selects; back returns to the folder it came from.
func TestFilesDoubleClickEntersFolder(t *testing.T) {
	// No session: the remote listing of a folder that is not loaded yet does
	// not fire a goroutine, so entering stays in this frame.
	a := filesUXApp()
	fp := &a.tabs[0].filesPane
	// The pane got to /srv/app from somewhere, so its history has a step back.
	fp.remote.hist = []string{"/srv/app"}
	fp.remote.histIdx = 0
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if err := tt.Click("bin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.remote.root != "/srv/app" {
		t.Fatalf("a single click entered the folder: root = %q", fp.remote.root)
	}
	if err := tt.Click("bin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.remote.root != "/srv/app/bin" || fp.remote.addr != "/srv/app/bin" {
		t.Fatalf("double click: root = %q, addr = %q", fp.remote.root, fp.remote.addr)
	}
	if fp.remote.err != "" {
		t.Fatalf("entering reported an error: %q", fp.remote.err)
	}
	// The new folder is empty and says so.
	if !tt.HasText("空目录") {
		t.Fatalf("the entered folder is not drawn: %v", tt.Texts())
	}

	// Back in the remote pane returns to the folder it came from. The remote
	// toolbar mirrors the local one, so its back button is the same offset
	// from the pane's left edge.
	back, ok := tt.Find("后退")
	local, _ := tt.Find("本地")
	remote, _ := tt.Find("远端 · demo")
	if !ok {
		t.Fatalf("no back button: %v", tt.Texts())
	}
	tt.ClickAt(back.X+(remote.X-local.X)+back.W/2, back.Y+back.H/2)
	tt.Frame()
	if fp.remote.root != "/srv/app" {
		t.Fatalf("back: root = %q", fp.remote.root)
	}
}

func TestFilesContextMenuOffersRealActions(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	var copied []string
	a.copyText = func(s string) { copied = append(copied, s) }
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// A remote file: download, rename, delete, copy, refresh — and nothing it
	// cannot do.
	if err := tt.RightClick("run.sh"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"下载", "重命名", "删除", "新建文件夹…", "复制名称", "复制路径", "刷新"} {
		if !slices.Contains(menu, want) {
			t.Fatalf("the remote file menu has no %q: %v", want, menu)
		}
	}
	for _, absent := range []string{"上传到远端", "进入目录"} {
		if slices.Contains(menu, absent) {
			t.Fatalf("the remote file menu offers %q: %v", absent, menu)
		}
	}
	if err := tt.ChooseMenuItem("复制路径"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 1 || copied[0] != "/srv/app/run.sh" {
		t.Fatalf("copy path = %v", copied)
	}
	tt.Frame()

	// A remote folder: enter, expand, set as target, download the folder.
	if err := tt.RightClick("bin"); err != nil {
		t.Fatal(err)
	}
	menu = tt.Menu()
	for _, want := range []string{"进入目录", "展开", "设为上传/下载目标", "下载", "重命名", "删除", "复制路径"} {
		if !slices.Contains(menu, want) {
			t.Fatalf("the remote folder menu has no %q: %v", want, menu)
		}
	}
	if err := tt.ChooseMenuItem("复制路径"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 2 || copied[1] != "/srv/app/bin" {
		t.Fatalf("copy path = %v", copied)
	}
	tt.Frame()

	// A local file uploads instead of downloading.
	if err := tt.RightClick("upload.txt"); err != nil {
		t.Fatal(err)
	}
	menu = tt.Menu()
	if !slices.Contains(menu, "上传到远端") || slices.Contains(menu, "下载") {
		t.Fatalf("the local file menu = %v", menu)
	}
	// Choosing 上传到远端 queues the upload.
	if err := tt.ChooseMenuItem("上传到远端"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	jobs := a.q.snapshot(10)
	if len(jobs) != 1 || !jobs[0].up || jobs[0].local != lpath("upload.txt") {
		t.Fatalf("upload from the menu = %+v", jobs)
	}
}

// TestFilesQueueShowsProgressAndCancels is the queue along the bottom: a row
// per job with its state, byte count and progress, a cancel button while it
// runs, clear-finished, and the fold toggle.
func TestFilesQueueShowsProgressAndCancels(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if !tt.HasText("传输队列") || !tt.HasText("暂无传输任务") {
		t.Fatalf("the empty queue is not shown: %v", tt.Texts())
	}

	a.q.add(&transferJob{up: true, local: lpath("upload.txt"), remote: "/srv/app/upload.txt"})
	a.q.add(&transferJob{up: false, remote: "/srv/app/release.tar.gz", local: lpath("release.tar.gz")})
	a.q.add(&transferJob{up: true, local: lpath("notes.md"), remote: "/srv/app/notes.md"})
	jobs := a.q.snapshot(10)
	jobs[0].state = "done"
	jobs[0].done, jobs[0].total = 512, 512
	jobs[1].state = "running"
	jobs[1].done, jobs[1].total = 4<<20, 10<<20
	jobs[1].started = time.Now().Add(-2 * time.Second)
	jobs[2].state = "failed"
	jobs[2].err = "permission denied"
	tt.Frame()

	for _, want := range []string{
		"传输队列", "1 个进行中",
		"512 B / 512 B", "4.0 MB / 10.0 MB", "MB/s", "permission denied",
		"完成", "进行中", "失败", "清空已完成",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the queue has no %q: %v", want, tt.Texts())
		}
	}
	if !tt.HasText("取消 release.tar.gz") {
		t.Fatalf("the running job has no cancel button: %v", tt.Texts())
	}
	// The finished job has no cancel button.
	if tt.HasText("取消 upload.txt") {
		t.Fatalf("a finished job offers cancel: %v", tt.Texts())
	}

	// Cancel the running one: it is canceled and stops counting as active.
	if err := tt.Click("取消 release.tar.gz"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if jobs[1].state != "canceled" {
		t.Fatalf("state after cancel = %q", jobs[1].state)
	}
	if !tt.HasText("已取消") {
		t.Fatalf("the canceled state is not drawn: %v", tt.Texts())
	}
	if a.q.active() != 0 {
		t.Fatalf("active = %d after cancelling the only running job", a.q.active())
	}

	// Clear finished drops every ended job and brings the empty hint back.
	if err := tt.Click("清空已完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(a.q.snapshot(10)); got != 0 {
		t.Fatalf("%d jobs left after clearing", got)
	}
	if !tt.HasText("暂无传输任务") {
		t.Fatalf("the empty hint did not come back: %v", tt.Texts())
	}

	// A queued job folds away with the queue, leaving only the title line.
	a.q.add(&transferJob{up: true, local: lpath("upload.txt"), remote: "/srv/app/upload.txt"})
	tt.Frame()
	if !tt.HasText("排队") {
		t.Fatalf("the queued job is not drawn: %v", tt.Texts())
	}
	if err := tt.Click("传输队列"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.filesUI.folded {
		t.Fatal("the queue did not fold")
	}
	if !tt.HasText("传输队列") {
		t.Fatalf("the folded queue lost its title line: %v", tt.Texts())
	}
	if tt.HasText("排队") {
		t.Fatalf("the folded queue still draws its rows: %v", tt.Texts())
	}
	// Unfold: the row is back.
	if err := tt.Click("传输队列"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.filesUI.folded || !tt.HasText("排队") {
		t.Fatalf("the queue did not unfold: folded=%v texts=%v", a.filesUI.folded, tt.Texts())
	}
}

// TestFilesDragHighlightsTargetRowAndDropsIntoIt is dragging a remote file onto
// a local folder row: the row lights up while the pointer is over it, other
// rows do not, and releasing queues the download into that folder.
func TestFilesDragHighlightsTargetRowAndDropsIntoIt(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	src, ok := tt.Find("run.sh")
	dst, ok2 := tt.Find("proj")       // a local folder: a drop target
	other, ok3 := tt.Find("notes.md") // a local file: not a drop target
	if !ok || !ok2 || !ok3 {
		t.Fatalf("rows missing: %v", tt.Texts())
	}
	// The row's background shows in the empty tail of the name cell.
	pick := func(r ui.Rect) color.RGBA { return tt.Image().RGBAAt(int(r.X+r.W-6), int(r.Y+r.H/2)) }
	beforeDst, beforeOther := pick(dst), pick(other)

	// Press the remote row and drag to the local folder, without releasing.
	tt.Press(src.X+src.W/2, src.Y+src.H/2)
	for k := 1; k <= 4; k++ {
		f := float32(k) / 4
		tt.Move(src.X+src.W/2+(dst.X+dst.W/2-(src.X+src.W/2))*f,
			src.Y+src.H/2+(dst.Y+dst.H/2-(src.Y+src.H/2))*f)
	}
	tt.Frame()
	hoverDst, hoverOther := pick(dst), pick(other)
	if hoverDst == beforeDst {
		t.Fatalf("the folder row under the drag did not light up (still %v)", beforeDst)
	}
	if hoverOther != beforeOther {
		t.Fatalf("a file row lit up under the drag: %v -> %v", beforeOther, hoverOther)
	}

	// Release on the folder: the job lands in that folder, not the pane's root.
	tt.Release(dst.X+dst.W/2, dst.Y+dst.H/2)
	tt.Frame()
	jobs := a.q.snapshot(10)
	if len(jobs) != 1 {
		t.Fatalf("drop queued %d jobs: %+v", len(jobs), jobs)
	}
	j := jobs[0]
	if j.up || j.remote != "/srv/app/run.sh" || j.local != lpath("proj", "run.sh") {
		t.Fatalf("drop job = %+v", j)
	}
}

// TestFilesDropFromDesktopUploads checks files dragged in from the desktop:
// dropped on the remote pane they upload to the remote folder.
func TestFilesDropFromDesktopUploads(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	row, ok := tt.Find("README.md")
	if !ok {
		t.Fatalf("no remote row: %v", tt.Texts())
	}
	if !tt.DropFiles(row.X+row.W/2, row.Y+row.H/2, "/tmp/from-desktop.txt") {
		t.Fatal("the remote pane did not take the dropped files")
	}
	tt.Frame()
	jobs := a.q.snapshot(10)
	if len(jobs) != 1 || !jobs[0].up || jobs[0].local != "/tmp/from-desktop.txt" || jobs[0].remote != "/srv/app/from-desktop.txt" {
		t.Fatalf("desktop drop = %+v", jobs)
	}
}

// TestFilesKeysActOnTheClickedPane: F2 renames and Ctrl+A selects in the pane
// the last click landed in, not the other one.
func TestFilesKeysActOnTheClickedPane(t *testing.T) {
	a := filesUXApp()
	fp := &a.tabs[0].filesPane
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// A click in the remote pane makes it the pane the keys act on.
	if err := tt.Click("run.sh"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Frame()
	if fp.remote.count() != 4 {
		t.Fatalf("Ctrl+A in the remote pane: %v", fp.remote.sel)
	}
	if fp.local.count() != 0 {
		t.Fatalf("Ctrl+A touched the local pane: %v", fp.local.sel)
	}

	// Delete with nothing selected is a no-op rather than a dialog.
	fp.remote.clear()
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	if fp.remote.renaming != "" || fp.remote.creating {
		t.Fatal("Delete with no selection changed the pane")
	}

	// F2 starts the inline rename of the clicked row.
	if err := tt.Click("README.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	if fp.remote.renaming != "/srv/app/README.md" || fp.remote.renameText != "README.md" {
		t.Fatalf("F2: renaming=%q text=%q", fp.remote.renaming, fp.remote.renameText)
	}
	if fp.local.renaming != "" {
		t.Fatalf("F2 renamed in the other pane: %q", fp.local.renaming)
	}

	// A click in the local pane moves the keys there: F2 renames a local row.
	fp.remote.renaming = ""
	tt.Frame()
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	if fp.local.renaming != lpath("notes.md") {
		t.Fatalf("F2 on the local pane: renaming=%q", fp.local.renaming)
	}
}

// TestFilesToolbarButtonsAct checks the editing actions in a pane's toolbar:
// new folder opens the inline row, rename starts on the selected entry, and
// both stay off when they cannot apply.
func TestFilesToolbarButtonsAct(t *testing.T) {
	a := filesUXApp()
	fp := &a.tabs[0].filesPane
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// No selection: rename is disabled and pressing it does nothing.
	_ = tt.Click("重命名")
	tt.Frame()
	if fp.local.renaming != "" {
		t.Fatalf("rename with no selection: %q", fp.local.renaming)
	}

	// New folder opens the inline name row (of the local pane, the first).
	if err := tt.Click("新建文件夹"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !fp.local.creating {
		t.Fatal("the new-folder row did not open")
	}
	if fp.remote.creating {
		t.Fatal("the other pane started creating too")
	}

	// Select one entry: rename is enabled and starts on it.
	fp.local.creating = false
	tt.Frame()
	if err := tt.Click("upload.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.local.renaming != lpath("upload.txt") || fp.local.renameText != "upload.txt" {
		t.Fatalf("rename: %q %q", fp.local.renaming, fp.local.renameText)
	}
}

// TestFilesPanePaintsItsControls is the pixel check: the new toolbar words,
// the transfer buttons, the column headers and the queue title really paint
// pixels (a ButtonBase with only a .Label would take space and draw nothing,
// issue #22).
func TestFilesPanePaintsItsControls(t *testing.T) {
	a := filesUXApp()
	a.tabs[0].filesPane.files = &agent.Files{}
	a.q.add(&transferJob{up: true, local: lpath("upload.txt"), remote: "/srv/app/upload.txt"})
	jobs := a.q.snapshot(10)
	jobs[0].state = "done"
	jobs[0].done, jobs[0].total = 512, 512
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	for _, label := range []string{
		"上传 →", "← 下载",
		"新建文件夹", "重命名", "删除",
		"名称", "大小", "权限", "修改时间",
		"本地", "远端 · demo", "选中后点中间按钮，或把文件拖到另一侧",
		"传输队列", "清空已完成", "完成",
	} {
		r, ok := tt.Find(label)
		if !ok {
			t.Errorf("%q is not in the tree: %v", label, tt.Texts())
			continue
		}
		if ink := inkIn(tt.Image(), r); ink == 0 {
			t.Errorf("%q takes %.0fx%.0f at (%.0f,%.0f) but draws no pixel",
				label, r.W, r.H, r.X, r.Y)
		}
	}
}

// TestFilesPaneFitsBothWindowSizes checks 1200×900 and 900×600: every control
// and column is inside the window, the panes stay side by side, and the
// columns of one row do not overlap.
func TestFilesPaneFitsBothWindowSizes(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			a := filesUXApp()
			a.tabs[0].filesPane.files = &agent.Files{}
			a.q.add(&transferJob{up: true, local: lpath("upload.txt"), remote: "/srv/app/upload.txt"})
			a.q.add(&transferJob{up: false, remote: "/srv/app/run.sh", local: lpath("run.sh")})
			jobs := a.q.snapshot(10)
			jobs[0].state = "running"
			jobs[0].done, jobs[0].total = 256, 512
			jobs[0].started = time.Now().Add(-time.Second)
			jobs[1].state = "done"
			jobs[1].done, jobs[1].total = 2048, 2048
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()

			for _, label := range []string{
				"本地", "远端 · demo", "上传 →", "← 下载", "新建文件夹", "重命名", "删除",
				"名称", "大小", "权限", "修改时间",
				"release.tar.gz", "run.sh", "10.0 MB",
				"传输队列", "清空已完成", "取消 upload.txt", "进行中", "完成",
			} {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("%s: %q is not in the tree: %v", sz.name, label, tt.Texts())
				}
				if r.W <= 0 || r.H <= 0 {
					t.Fatalf("%s: %q is %.0fx%.0f", sz.name, label, r.W, r.H)
				}
				if r.X < 0 || r.Y < 0 || r.X+r.W > float32(sz.w) || r.Y+r.H > float32(sz.h) {
					t.Fatalf("%s: %q at (%.0f,%.0f) %.0fx%.0f spills out of the window",
						sz.name, label, r.X, r.Y, r.W, r.H)
				}
			}

			local, _ := tt.Find("本地")
			remote, _ := tt.Find("远端 · demo")
			up, _ := tt.Find("上传 →")
			if !(local.X < up.X && up.X < remote.X) {
				t.Fatalf("%s: panes and transfers overlap: local %.0f, up %.0f, remote %.0f",
					sz.name, local.X, up.X, remote.X)
			}

			// The local row notes.md: name, size and permissions on one line,
			// left to right, without overlapping.
			name, ok1 := tt.Find("notes.md")
			size, ok2 := tt.Find("120 B")
			mode, ok3 := tt.Find("rw-r--r--")
			if !ok1 || !ok2 || !ok3 {
				t.Fatalf("%s: a local row is missing a cell: %v", sz.name, tt.Texts())
			}
			if absF(name.Y-size.Y) > 6 || absF(size.Y-mode.Y) > 6 {
				t.Fatalf("%s: the cells of one row are not on one line: name %.0f, size %.0f, mode %.0f",
					sz.name, name.Y, size.Y, mode.Y)
			}
			if !(name.X < size.X && size.X+size.W <= mode.X) {
				t.Fatalf("%s: name %.0f..%.0f, size %.0f..%.0f, mode %.0f..%.0f overlap",
					sz.name, name.X, name.X+name.W, size.X, size.X+size.W, mode.X, mode.X+mode.W)
			}

			// The queue is under the rows and inside the window.
			q, _ := tt.Find("传输队列")
			row, _ := tt.Find("run.sh")
			if q.Y <= row.Y || q.Y+q.H > float32(sz.h) {
				t.Fatalf("%s: the queue at y %.0f (row at %.0f) is misplaced", sz.name, q.Y, row.Y)
			}
		})
	}
}

// TestFilesEmptyAndErrorStates checks the wording of the empty and failed
// panes: an empty folder, a pane with no root yet, and an error line.
func TestFilesEmptyAndErrorStates(t *testing.T) {
	a := filesApp()
	fp := &a.tabs[0].filesPane
	fp.local.children["/tmp/work"] = nil
	fp.remote.children["/srv/app"] = nil
	fp.remote.err = "permission denied: /srv/app"
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()

	if !tt.HasText("空目录") || !tt.HasText("把这里的文件拖到另一侧即可下载") {
		t.Fatalf("the empty local pane is not explained: %v", tt.Texts())
	}
	if !tt.HasText("把文件拖到这里即可上传") {
		t.Fatalf("the empty remote pane has no upload hint: %v", tt.Texts())
	}
	if !tt.HasText("permission denied: /srv/app") {
		t.Fatalf("the error line is missing: %v", tt.Texts())
	}

	// A pane with no root yet (the panel opened without a session) says so
	// instead of showing an empty table.
	fp.remote.children = map[string][]agent.FileEntry{}
	fp.remote.root, fp.remote.addr = "", ""
	tt.Frame()
	if !tt.HasText("还没有目录") {
		t.Fatalf("a pane without a root has no state: %v", tt.Texts())
	}
}

// TestFilesKeysStayOutOfTheAddressBar: a window shortcut takes the key before
// the focused field sees it, so F2, Delete and Ctrl+A stay off while the
// address bar has the keyboard — Ctrl+A there selects the path text, not
// every file in the folder.
func TestFilesKeysStayOutOfTheAddressBar(t *testing.T) {
	a := filesUXApp()
	fp := &a.tabs[0].filesPane
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if err := tt.Click("路径"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Frame()
	if fp.local.count() != 0 {
		t.Fatalf("Ctrl+A in the address bar selected files: %v", fp.local.sel)
	}
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	if fp.local.renaming != "" {
		t.Fatalf("F2 in the address bar started a rename: %q", fp.local.renaming)
	}

	// An open inline editor keeps them off too.
	fp.local.creating = true
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Frame()
	if fp.local.count() != 0 {
		t.Fatalf("Ctrl+A with the new-folder row open selected files: %v", fp.local.sel)
	}
}

// TestTransferQueueCancelAndClearFinished is the queue logic behind the cancel
// and clear-finished buttons: a queued job is canceled without ever running, a
// running one is marked too (its context being cancelled by the worker), a
// finished job is left alone, and clearing drops only the ended jobs.
func TestTransferQueueCancelAndClearFinished(t *testing.T) {
	q := newTransferQueue()
	q.add(&transferJob{local: "queued"})
	q.add(&transferJob{local: "running"})
	q.add(&transferJob{local: "done"})
	jobs := q.snapshot(10)
	jobs[1].state = "running"
	jobs[2].state = "done"

	q.cancelJob(jobs[0].id)
	if jobs[0].state != "canceled" {
		t.Fatalf("a queued job after cancel = %q", jobs[0].state)
	}
	q.cancelJob(jobs[1].id)
	if jobs[1].state != "canceled" {
		t.Fatalf("a running job after cancel = %q", jobs[1].state)
	}
	q.cancelJob(jobs[2].id)
	if jobs[2].state != "done" {
		t.Fatalf("cancelling a finished job changed it to %q", jobs[2].state)
	}
	if got := q.active(); got != 0 {
		t.Fatalf("active = %d after cancelling the unfinished jobs", got)
	}

	q.clearFinished()
	if got := len(q.snapshot(10)); got != 0 {
		t.Fatalf("%d jobs left after clearing the finished ones", got)
	}

	// A running job is not "finished": clearing keeps it.
	q.add(&transferJob{local: "again"})
	live := q.snapshot(10)[0]
	live.state = "running"
	q.clearFinished()
	left := q.snapshot(10)
	if len(left) != 1 || left[0].local != "again" {
		t.Fatalf("clearFinished dropped a running job: %+v", left)
	}
}
