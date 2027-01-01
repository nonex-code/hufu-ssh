package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// ctFormMsg finds the label whose text contains sub (a form's error line is a
// whole sentence, not an exact label) and returns its box.
func ctFormMsg(t *testing.T, tt *ui.Tester, sub string) ui.Rect {
	t.Helper()
	for _, txt := range tt.Texts() {
		if !strings.Contains(txt, sub) {
			continue
		}
		if r, ok := tt.Find(txt); ok {
			return r
		}
	}
	t.Fatalf("no text containing %q is on screen: %v", sub, tt.Texts())
	return ui.Rect{}
}

// A refusal of one form belongs to that form: it is drawn in the form's own
// card, under the fields that were refused, and the page's top error line
// (containerError) stays empty — that line is for a read that failed for the
// whole page.
func TestCreateAndImportErrorsShowInTheirOwnForm(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1400, 1000)
	tt.Frame()
	cp := &tb.containerPane
	ops := cp.opsState()

	if err := tt.Click("创建容器"); err != nil {
		t.Fatalf("click 创建容器: %v", err)
	}
	tt.Frame()
	ops.image = "nginx; rm -rf /"
	tt.Frame()
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatalf("click 创建并启动: %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the refusal went to the page's error line: %q", cp.err)
	}
	if !strings.Contains(ops.createErr, "refusing image reference") {
		t.Fatalf("createErr = %q", ops.createErr)
	}
	head := mustBox(t, tt, "创建容器（run -d）")
	errBox := ctFormMsg(t, tt, "refusing image reference")
	if errBox.Y < head.Y {
		t.Fatalf("the refusal (y=%.0f) is above the create form (y=%.0f): it is still a page-top error",
			errBox.Y, head.Y)
	}
	// A refused form arms nothing, and fixing the field lets it through.
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused field armed the strip: %+v", cp.pendingWrite())
	}
	ops.image = "nginx:1.25"
	tt.Frame()
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if cp.pendingWrite() == nil || ops.createErr != "" {
		t.Fatalf("a valid form: pending=%+v createErr=%q", cp.pendingWrite(), ops.createErr)
	}
	cp.setPendingWrite(nil)
	// Closing and reopening the form drops its line too.
	ops.createErr = "stale"
	if err := tt.Click("创建容器"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("创建容器"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ops.createErr != "" {
		t.Fatalf("reopening the create form kept its old error: %q", ops.createErr)
	}

	// The import form says why in its own card as well.
	if err := tt.Click("导入容器"); err != nil {
		t.Fatalf("click 导入容器: %v", err)
	}
	tt.Frame()
	ops.importPath = "rootfs.tar"
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatalf("click 导入: %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the import refusal went to the page's error line: %q", cp.err)
	}
	if !strings.Contains(ops.importErr, "要以 / 开头") {
		t.Fatalf("importErr = %q", ops.importErr)
	}
	head = mustBox(t, tt, "导入容器（import）")
	errBox = ctFormMsg(t, tt, "要以 / 开头")
	if errBox.Y < head.Y {
		t.Fatalf("the import refusal (y=%.0f) is above its form (y=%.0f)", errBox.Y, head.Y)
	}
}

// One container's card (更多) draws four panels; each one refuses its input in
// its own panel, and switching panels drops the line of the one left behind.
func TestOpsCardPanelsShowTheirOwnError(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 1400)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click 更多: %v", err)
	}
	tt.Frame()
	cp := &tb.containerPane
	ops := cp.opsState()

	// 编辑: a CPU value that is not a number.
	ops.editCPUs = "lots"
	tt.Frame()
	if err := tt.Click("应用更新"); err != nil {
		t.Fatalf("click 应用更新: %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the update refusal went to the page's error line: %q", cp.err)
	}
	if ops.editErr == "" {
		t.Fatal("a bad CPU value was not refused in the 编辑 panel")
	}
	btn := mustBox(t, tt, "应用更新")
	if r := ctFormMsg(t, tt, ops.editErr); r.Y < btn.Y-1 {
		t.Errorf("the 编辑 refusal (y=%.0f) is above its own button (y=%.0f)", r.Y, btn.Y)
	}

	// 改名 with a name the runtime refuses.
	ops.editName = "bad;name"
	tt.Frame()
	if err := tt.Click("改名"); err != nil {
		t.Fatalf("click 改名: %v", err)
	}
	tt.Frame()
	if ops.editErr == "" || cp.err != "" {
		t.Fatalf("rename: editErr=%q cp.err=%q", ops.editErr, cp.err)
	}

	// 升级: with no backend the inspect cannot even be built.
	if err := tt.Click("升级"); err != nil {
		t.Fatalf("click 升级: %v", err)
	}
	tt.Frame()
	if ops.editErr != "" {
		t.Fatalf("switching panels kept the 编辑 refusal: %q", ops.editErr)
	}
	cp.backend = ""
	tt.Frame()
	if err := tt.Click("读取配置并准备重建"); err != nil {
		t.Fatalf("click 读取配置并准备重建: %v", err)
	}
	tt.Frame()
	if ops.upgradeErr == "" || cp.err != "" {
		t.Fatalf("upgrade: upgradeErr=%q cp.err=%q", ops.upgradeErr, cp.err)
	}
	if r := ctFormMsg(t, tt, ops.upgradeErr); r.Y < mustBox(t, tt, "读取配置并准备重建").Y-1 {
		t.Errorf("the 升级 refusal (y=%.0f) is above its own button", r.Y)
	}
	cp.backend = container.BackendDocker

	// 制作镜像: an empty tag.
	if err := tt.Click("制作镜像"); err != nil {
		t.Fatalf("click 制作镜像: %v", err)
	}
	tt.Frame()
	ops.commitTag = ""
	tt.Frame()
	if err := tt.Click("提交镜像"); err != nil {
		t.Fatalf("click 提交镜像: %v", err)
	}
	tt.Frame()
	if ops.commitErr == "" || cp.err != "" {
		t.Fatalf("commit: commitErr=%q cp.err=%q", ops.commitErr, cp.err)
	}
	if r := ctFormMsg(t, tt, ops.commitErr); r.Y < mustBox(t, tt, "提交镜像").Y-1 {
		t.Errorf("the 制作镜像 refusal (y=%.0f) is above its own button", r.Y)
	}

	// 备份: a path that is not absolute.
	if err := tt.Click("备份"); err != nil {
		t.Fatalf("click 备份: %v", err)
	}
	tt.Frame()
	ops.backupPath = "rel.tar"
	tt.Frame()
	if err := tt.Click("导出备份"); err != nil {
		t.Fatalf("click 导出备份: %v", err)
	}
	tt.Frame()
	if ops.backupErr == "" || cp.err != "" {
		t.Fatalf("backup: backupErr=%q cp.err=%q", ops.backupErr, cp.err)
	}
	if r := ctFormMsg(t, tt, ops.backupErr); r.Y < mustBox(t, tt, "导出备份").Y-1 {
		t.Errorf("the 备份 refusal (y=%.0f) is above its own button", r.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused form armed the strip: %+v", cp.pendingWrite())
	}

	// Folding the row drops the card with its error line.
	ctExpandRow(t, tt, "redis")
	if ops.backupErr != "" {
		t.Fatalf("folding the row kept the card's error: %q", ops.backupErr)
	}
}

// A row action, the log read and a compose project's read or write all say
// why in their own block — under the row or inside that project's panel — and
// never in the page's top error line.
func TestRowLogAndComposeErrorsShowInTheirOwnBlock(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 1000)
	ctExpandRow(t, tt, "redis")
	cp := &tb.containerPane
	ops := cp.opsState()

	// A row action with no backend to build its command: the row's panel says so.
	cp.backend = ""
	tt.Frame()
	if err := tt.Click("启动"); err != nil {
		t.Fatalf("click 启动: %v", err)
	}
	tt.Frame()
	if ops.rowErr == "" || cp.err != "" {
		t.Fatalf("row action: rowErr=%q cp.err=%q", ops.rowErr, cp.err)
	}
	if r := ctFormMsg(t, tt, ops.rowErr); r.Y < mustBox(t, tt, "启动").Y-1 {
		t.Errorf("the row refusal (y=%.0f) is above the action row", r.Y)
	}

	// The page's top error line is still there for a whole-page read failure:
	// a refresh whose list command fails shows at the top, above the table.
	cp.backend = container.BackendDocker
	tt.Frame()
	cp.hooks.run = func(ctx context.Context, host, cmd string, tail bool, maxBytes int64) (string, error) {
		if strings.Contains(cmd, " ps ") {
			return "", errors.New("docker ps: daemon not running")
		}
		return "", nil
	}
	a.refreshContainers(tb)
	tt.Frame()
	if cp.err == "" {
		t.Fatal("a failed list read did not reach the page's error line")
	}
	errBox := ctFormMsg(t, tt, "daemon not running")
	tableTop := mustBox(t, tt, "容器列表")
	if errBox.Y > tableTop.Y {
		t.Errorf("the page error (y=%.0f) is below the table (y=%.0f): it is not the page-level line",
			errBox.Y, tableTop.Y)
	}
}

// A failed log read shows in the log block of the row that asked for it, not
// in the page's top error line; closing the log or folding the row drops it.
func TestLogReadErrorShowsInTheLogBlock(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		case strings.Contains(cmd, " logs "):
			return "", errors.New("docker logs: permission denied")
		}
		return "", nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 1000)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	cp := &tb.containerPane
	if cp.err != "" {
		t.Fatalf("a log read failure went to the page's error line: %q", cp.err)
	}
	if cp.extraState().logsErr == "" {
		t.Fatal("the log read failure was not kept")
	}
	title := mustBox(t, tt, "日志 · redis")
	if r := ctFormMsg(t, tt, "permission denied"); r.Y < title.Y-1 {
		t.Errorf("the log error (y=%.0f) is above its own log block (y=%.0f)", r.Y, title.Y)
	}
	// 日志 again closes the block and its error with it.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志 again: %v", err)
	}
	tt.Frame()
	if cp.extraState().logsErr != "" {
		t.Fatalf("closing the log kept its error: %q", cp.extraState().logsErr)
	}
	if strings.Contains(strings.Join(tt.Texts(), "|"), "permission denied") {
		t.Fatalf("the log error stayed on screen after the log closed: %v", tt.Texts())
	}
}

// A compose project's refused read or write shows in that project's panel
// under its row, not in the page's top error line.
func TestComposeErrorsShowInTheProjectsPanel(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var failPs bool
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.HasPrefix(cmd, "docker compose ls"):
			return guiComposeLSFixture, nil
		case strings.Contains(cmd, " ps ") && failPs:
			return "", errors.New("docker compose ps: project not found")
		}
		return "", nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 1000)
	tt.Frame()
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	openRowInTable(t, tt, "web")
	cp := &tb.containerPane
	ex := cp.extraState()

	// A write with no project directory cannot be built.
	ex.composeDir = ""
	tt.Frame()
	if err := tt.Click("up -d"); err != nil {
		t.Fatalf("click up -d: %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the compose refusal went to the page's error line: %q", cp.err)
	}
	if !strings.Contains(ex.composeErr, "needs the project directory") {
		t.Fatalf("composeErr = %q", ex.composeErr)
	}
	btn := mustBox(t, tt, "up -d")
	if r := ctFormMsg(t, tt, "needs the project directory"); r.Y < btn.Y-1 {
		t.Errorf("the compose refusal (y=%.0f) is above its own button (y=%.0f)", r.Y, btn.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused project armed the strip: %+v", cp.pendingWrite())
	}

	// A read that fails on the host says so in the same panel.
	ex.composeDir = "/srv/web"
	failPs = true
	tt.Frame()
	if err := tt.Click("ps"); err != nil {
		t.Fatalf("click ps: %v", err)
	}
	tt.Frame()
	if ex.composeErr == "" || cp.err != "" {
		t.Fatalf("compose read: composeErr=%q cp.err=%q", ex.composeErr, cp.err)
	}
	if r := ctFormMsg(t, tt, ex.composeErr); r.Y < mustBox(t, tt, "ps").Y-1 {
		t.Errorf("the compose read error (y=%.0f) is above its own button", r.Y)
	}
}
