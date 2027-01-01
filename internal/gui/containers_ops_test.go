package gui

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// opsInspectRedis is what `docker inspect redis` answers for the first row of
// guiContainerFixture: a published port, no environment, a bare command.
const opsInspectRedis = `[{"Id":"a1b2c3d4e5f6","Name":"/redis",
 "Config":{"Image":"redis:7","Env":[],"Cmd":["redis-server"],"Entrypoint":[],
           "User":"","WorkingDir":"","Labels":{}},
 "HostConfig":{"PortBindings":{"6379/tcp":[{"HostIp":"0.0.0.0","HostPort":"6379"}]},
               "RestartPolicy":{"Name":"","MaximumRetryCount":0},
               "NetworkMode":"bridge","IpcMode":"private","LogConfig":{"Type":"json-file"},
               "ShmSize":67108864,"MemorySwap":-1},
 "Mounts":[]}]`

// opsInspectCompose is the same container as compose created it: the rebuild has
// to refuse it and point at the Compose tab.
const opsInspectCompose = `[{"Id":"a1b2c3d4e5f6","Name":"/redis",
 "Config":{"Image":"redis:7","Cmd":["redis-server"],
           "Labels":{"com.docker.compose.project":"web","com.docker.compose.service":"redis"}},
 "HostConfig":{"RestartPolicy":{"Name":""},"NetworkMode":"web_default"},
 "Mounts":[]}]`

// opsRecorder is what the pane sent: the read commands it ran and every write,
// with the approval flag each write carried.
type opsRecorder struct {
	run     []string
	wrote   []string
	approve []bool
}

func (r *opsRecorder) ran(prefix string) int {
	n := 0
	for _, c := range r.run {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// opsPage builds the container list on a host with one backend, filled from
// canned output, and records every command the pane sends.
func opsPage(t *testing.T, backend container.Backend, inspect string) (*App, *terminalTab, *opsRecorder) {
	t.Helper()
	rec := &opsRecorder{}
	probe := container.ProbeResult{
		Available: map[container.Backend]bool{backend: true},
		Version:   map[container.Backend]string{},
	}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, probe, func(cmd string, tail bool, maxBytes int64) (string, error) {
		rec.run = append(rec.run, cmd)
		switch {
		case strings.Contains(cmd, " inspect "):
			return inspect, nil
		case strings.Contains(cmd, " images "):
			return guiImageFixture, nil
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		rec.wrote = append(rec.wrote, command)
		rec.approve = append(rec.approve, requireApproval)
		return "approved", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	return a, tb, rec
}

// TestCreateContainerIsPlanFirst drives the whole 创建容器 form: the click only
// arms the strip with the exact `run -d` line, and 确认 is what sends it.
func TestCreateContainerIsPlanFirst(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("创建容器"); err != nil {
		t.Fatalf("click 创建容器: %v", err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	if !ops.create {
		t.Fatal("the create form did not open")
	}
	ops.image = "nginx:1.25"
	ops.name = "web"
	ops.ports = "8080:80\n127.0.0.1:8443:443/tcp\n"
	ops.env = "A=1\nB=x y\n"
	ops.volumes = "/srv/www:/usr/share/nginx/html:ro"
	ops.command = "nginx -g 'daemon off;'"
	tt.Frame()
	if err := tt.Click("unless-stopped"); err != nil {
		t.Fatalf("click the restart policy: %v", err)
	}
	tt.Frame()
	if ops.restart != "unless-stopped" {
		t.Fatalf("restart = %q", ops.restart)
	}
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatalf("click 创建: %v", err)
	}
	tt.Frame()
	want := "docker run -d --name 'web' -p '8080:80' -p '127.0.0.1:8443:443/tcp' " +
		"-e 'A=1' -e 'B=x y' -v '/srv/www:/usr/share/nginx/html:ro' --restart 'unless-stopped' " +
		"'nginx:1.25' 'nginx' '-g' 'daemon off;'"
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "run" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：" + want) {
		t.Fatalf("the strip does not show the exact command:\n%v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", rec.wrote)
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(rec.wrote) != 1 || rec.wrote[0] != want {
		t.Fatalf("wrote = %v\nwant %q", rec.wrote, want)
	}
	if !rec.approve[0] {
		t.Fatal("a create must carry RequireApproval")
	}
	if rec.ran("docker ps") < 2 {
		t.Fatalf("the list was not re-read after the create: %v", rec.run)
	}
}

// A field internal/container refuses builds no command at all: the reason lands
// in the pane's error line and no confirmation is armed.
func TestCreateContainerRefusesBadFields(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("创建容器"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	ops.image = "nginx; rm -rf /"
	tt.Frame()
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatalf("click 创建: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a refused field must not arm the strip: %+v", tb.containerPane.pendingWrite())
	}
	// The image reference check is image.go's ValidateImageRef — the one both
	// tabs share — so its wording is that one's (English).
	if !tt.HasText("refusing image reference") {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("wrote = %v", rec.wrote)
	}

	// A bad port mapping is refused the same way, and the page says which one.
	ops.image = "nginx:1.25"
	ops.ports = "8080:80\n70000:80"
	tb.containerPane.err = ""
	tt.Frame()
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a bad port must not arm the strip: %+v", tb.containerPane.pendingWrite())
	}
	if !tt.HasText("65535") {
		t.Fatalf("the port refusal is not shown: %v", tt.Texts())
	}

	// Fixing the field lets the same click through: nothing stays stuck.
	ops.ports = "8080:80"
	tt.Frame()
	if err := tt.Click("创建并启动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatalf("a valid form must arm the strip: %v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("wrote = %v", rec.wrote)
	}
}

// TestImportContainerIsPlanFirst: import names a tar that already sits on the
// target host, and the command only runs after 确认.
func TestImportContainerIsPlanFirst(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendPodman, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("导入容器"); err != nil {
		t.Fatalf("click 导入容器: %v", err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	ops.importPath = "/srv/backup/rootfs.tar"
	ops.importName = "web-snap"
	tt.Frame()
	if !tt.HasText("本地文件请先在文件页上传到主机") {
		t.Fatalf("the local file limit is not stated: %v", tt.Texts())
	}
	if err := tt.Click("导入"); err != nil {
		t.Fatalf("click 导入: %v", err)
	}
	tt.Frame()
	want := "podman import '/srv/backup/rootfs.tar' 'web-snap'"
	if !tt.HasText("确认执行：" + want) {
		t.Fatalf("the strip does not show %q: %v", want, tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 1 || rec.wrote[0] != want || !rec.approve[0] {
		t.Fatalf("wrote = %v approve = %v", rec.wrote, rec.approve)
	}

	// A relative path is refused before anything is armed.
	ops.importPath = "rootfs.tar"
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a relative path must not arm: %+v", tb.containerPane.pendingWrite())
	}
	if !tt.HasText("要以 / 开头") {
		t.Fatalf("the path refusal is not shown: %v", tt.Texts())
	}
}

// TestUpgradeRebuildsFromInspect: the panel reads the container back, shows
// what it read, and arms the whole pull + stop + rm + run chain as one command.
func TestUpgradeRebuildsFromInspect(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click 更多: %v", err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	if ops.forName != "redis" || ops.mode != opsModeEdit {
		t.Fatalf("the row opened %q in mode %v", ops.forName, ops.mode)
	}
	if err := tt.Click("升级"); err != nil {
		t.Fatalf("click 升级: %v", err)
	}
	tt.Frame()
	if ops.mode != opsModeUpgrade {
		t.Fatalf("mode = %v", ops.mode)
	}
	if err := tt.Click("读取配置并准备重建"); err != nil {
		t.Fatalf("click 读取配置: %v", err)
	}
	tt.Frame()
	if rec.ran("docker inspect") != 1 {
		t.Fatalf("the panel did not read the container back: %v", rec.run)
	}
	if strings.TrimSpace(ops.upgradeOut) == "" || !strings.Contains(ops.upgradeOut, "端口：6379:6379/tcp") {
		t.Fatalf("the plan does not say what it restores: %q", ops.upgradeOut)
	}
	want := "docker pull 'redis:7' && docker stop 'redis' && docker rm 'redis' && " +
		"docker run -d --name 'redis' -p '6379:6379/tcp' 'redis:7' 'redis-server'"
	if !tt.HasText("确认执行：" + want) {
		t.Fatalf("the strip does not show the whole chain:\n%v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", rec.wrote)
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 1 || rec.wrote[0] != want || !rec.approve[0] {
		t.Fatalf("wrote = %v approve = %v", rec.wrote, rec.approve)
	}
	if rec.ran("docker ps") < 2 {
		t.Fatalf("the list was not re-read after the upgrade: %v", rec.run)
	}
}

// TestUpgradeRefusesWhatItCannotRestore: a compose managed container is refused
// in the panel with a reason that points at the Compose tab, and nothing is
// armed.
func TestUpgradeRefusesWhatItCannotRestore(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectCompose)
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("升级"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("读取配置并准备重建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	if !strings.Contains(ops.upgradeOut, "compose") || !strings.Contains(ops.upgradeOut, "Compose") {
		t.Fatalf("the refusal does not explain itself: %q", ops.upgradeOut)
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a refused rebuild must not arm the strip: %+v", tb.containerPane.pendingWrite())
	}
	if tt.HasText("确认执行：") {
		t.Fatalf("no confirmation may show for a refused rebuild: %v", tt.Texts())
	}
	if !tt.HasText("无法安全重建") {
		t.Fatalf("the refusal is not drawn in the panel: %v", tt.Texts())
	}
	if len(rec.wrote) != 0 {
		t.Fatalf("wrote = %v", rec.wrote)
	}
}

// TestEditUpdatesAndRenames: `docker update` and `docker rename` are separate
// plan-first actions, and the panel says the runtime cannot change the ports,
// the environment or the mounts.
func TestEditUpdatesAndRenames(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("docker 不能改端口、环境变量和挂载") {
		t.Fatalf("the panel does not state the runtime's limit: %v", tt.Texts())
	}
	// Nothing filled in: `docker update` with no flag is refused.
	if err := tt.Click("应用更新"); err != nil {
		t.Fatalf("click 应用更新: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("an empty update must not arm: %+v", tb.containerPane.pendingWrite())
	}
	if !tt.HasText("至少要改一项") {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}

	ops := tb.containerPane.opsState()
	ops.editCPUs = "1.5"
	ops.editMemory = "512m"
	tt.Frame()
	if err := tt.Click("always"); err != nil {
		t.Fatalf("click the restart policy: %v", err)
	}
	tt.Frame()
	if ops.editRestart != "always" {
		t.Fatalf("editRestart = %q", ops.editRestart)
	}
	if err := tt.Click("应用更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := "docker update --restart 'always' --cpus '1.5' --memory '512m' 'redis'"
	if !tt.HasText("确认执行：" + want) {
		t.Fatalf("the strip does not show %q: %v", want, tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 1 || rec.wrote[0] != want || !rec.approve[0] {
		t.Fatalf("wrote = %v approve = %v", rec.wrote, rec.approve)
	}

	// Rename is its own command, with the name checked like any other reference.
	ops.editName = "redis-old"
	tt.Frame()
	if err := tt.Click("改名"); err != nil {
		t.Fatalf("click 改名: %v", err)
	}
	tt.Frame()
	wantRename := "docker rename 'redis' 'redis-old'"
	if !tt.HasText("确认执行：" + wantRename) {
		t.Fatalf("the strip does not show %q: %v", wantRename, tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 2 || rec.wrote[1] != wantRename {
		t.Fatalf("wrote = %v", rec.wrote)
	}
	// A name that is not a reference is refused, not sent.
	ops.editName = "--all"
	tt.Frame()
	if err := tt.Click("改名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 2 {
		t.Fatalf("a refused rename was sent: %v", rec.wrote)
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a refused rename must not arm: %+v", tb.containerPane.pendingWrite())
	}
}

// TestCommitAndBackup: 制作镜像 and 备份 are one command each, plan-first, and the
// backup path starts from a host path a human can edit.
func TestCommitAndBackup(t *testing.T) {
	a, tb, rec := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("制作镜像"); err != nil {
		t.Fatalf("click 制作镜像: %v", err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	ops.commitTag = "registry.local/redis:snap1"
	tt.Frame()
	if err := tt.Click("提交镜像"); err != nil {
		t.Fatalf("click 提交镜像: %v", err)
	}
	tt.Frame()
	wantCommit := "docker commit 'redis' 'registry.local/redis:snap1'"
	if !tt.HasText("确认执行：" + wantCommit) {
		t.Fatalf("the strip does not show %q: %v", wantCommit, tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 1 || rec.wrote[0] != wantCommit || !rec.approve[0] {
		t.Fatalf("wrote = %v approve = %v", rec.wrote, rec.approve)
	}

	// 备份 asks for a host path and offers one to edit.
	if err := tt.Click("备份"); err != nil {
		t.Fatalf("click 备份: %v", err)
	}
	tt.Frame()
	if ops.backupPath != "/tmp/redis.tar" {
		t.Fatalf("backupPath = %q, want a starting path on the host", ops.backupPath)
	}
	ops.backupPath = "/srv/backup/redis.tar"
	tt.Frame()
	if err := tt.Click("导出备份"); err != nil {
		t.Fatalf("click 导出备份: %v", err)
	}
	tt.Frame()
	wantExport := "docker export 'redis' -o '/srv/backup/redis.tar'"
	if !tt.HasText("确认执行：" + wantExport) {
		t.Fatalf("the strip does not show %q: %v", wantExport, tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rec.wrote) != 2 || rec.wrote[1] != wantExport || !rec.approve[1] {
		t.Fatalf("wrote = %v approve = %v", rec.wrote, rec.approve)
	}
}

// Switching to another container's card drops what the previous one typed and
// any armed confirmation: 确认 can never act on the row that was left behind.
// The 更多 that opens a card is part of the row's own open panel, so getting to
// the second container's card is: open its row, then 更多.
func TestOpsCardBelongsToItsRow(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 900)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	ops.editCPUs = "2"
	tt.Frame()
	if err := tt.Click("应用更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatal("expected an armed update")
	}
	// The second row's own panel: opening it folds the first and brings the
	// second row's 更多 with it.
	ctExpandRow(t, tt, "db")
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click the second row's 更多: %v", err)
	}
	tt.Frame()
	if ops.forName != "db" {
		t.Fatalf("the second row's card did not open: forName = %q", ops.forName)
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("the armed update survived the card that armed it: %+v", tb.containerPane.pendingWrite())
	}
	if ops.editCPUs != "" {
		t.Fatalf("the previous container's field leaked into the new card: %q", ops.editCPUs)
	}
}

// The pane's operations are drawn: the bar above the list (创建容器, 导入容器)
// and, under a row that pressed 更多, that container's own card — between the
// row and the one below it, never at the top of the page.
func TestContainerOpsViewIsDrawn(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 1400)
	tt.Frame()
	for _, label := range []string{"创建容器", "导入容器"} {
		if !tt.HasText(label) {
			t.Fatalf("%q is missing: %v", label, tt.Texts())
		}
	}
	// No container's card is drawn before its row asked for it.
	for _, label := range []string{"应用更新", "读取配置并准备重建", "提交镜像", "导出备份"} {
		if ctShows(tt, label) {
			t.Fatalf("%q is drawn before 更多 was pressed: %v", label, tt.Texts())
		}
	}
	// 更多 belongs to a row: it is drawn once the row's panel is open.
	ctExpandRow(t, tt, "redis")
	if !tt.HasText("更多") {
		t.Fatalf("更多 is missing from the open row: %v", tt.Texts())
	}
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	if ops.forName != "redis" {
		t.Fatalf("更多 did not open the container's card: forName = %q", ops.forName)
	}
	// The four operations and the panel of the chosen one are drawn under the
	// redis row and above the db row — not at the top of the page.
	row := mustBox(t, tt, "redis")
	next := mustBox(t, tt, "db")
	for _, label := range []string{"编辑", "升级", "制作镜像", "备份", "应用更新", "改名"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q is missing from the card: %v", label, tt.Texts())
		}
		if r.Y < row.Y+row.H-1 {
			t.Errorf("%q (y=%.0f) is not under the row it belongs to (y=%.0f..%.0f)", label, r.Y, row.Y, row.Y+row.H)
		}
		if r.Y > next.Y {
			t.Errorf("%q (y=%.0f) ran past the next row (y=%.0f)", label, r.Y, next.Y)
		}
	}
	// 更多 is lit while its card is open, as 日志 is while its log is open: the
	// accent fill of a primary button (刷新), not the plain fill it has closed.
	// The pointer is moved off the buttons first so neither is in its hover
	// shade.
	tt.Move(2, 2)
	tt.Frame()
	pal := themePaletteOf("light")
	more := mustBox(t, tt, "更多")
	refresh := mustBox(t, tt, "刷新")
	img := tt.Image()
	lit := img.RGBAAt(int(more.X+3), int(more.Y+more.H/2))
	primary := img.RGBAAt(int(refresh.X+3), int(refresh.Y+refresh.H/2))
	start := mustBox(t, tt, "启动")
	plain := img.RGBAAt(int(start.X+3), int(start.Y+start.H/2))
	if lit.R != primary.R || lit.G != primary.G || lit.B != primary.B ||
		(lit.R == plain.R && lit.G == plain.G && lit.B == plain.B) {
		t.Errorf("更多 is not lit while its card is open: it is filled (%d,%d,%d), the accent button is (%d,%d,%d), a plain one (%d,%d,%d)",
			lit.R, lit.G, lit.B, primary.R, primary.G, primary.B, plain.R, plain.G, plain.B)
	}
	if lit.R != pal.Accent.R || lit.G != pal.Accent.G || lit.B != pal.Accent.B {
		t.Errorf("更多 is filled (%d,%d,%d), want the theme accent (%d,%d,%d)",
			lit.R, lit.G, lit.B, pal.Accent.R, pal.Accent.G, pal.Accent.B)
	}
	for _, label := range []string{"应用更新", "改名", "更多"} {
		r, ok := tt.Find(label)
		if !ok || r.W < 4 || r.H < 4 {
			t.Fatalf("%q has no visible box: %v %+v", label, ok, r)
		}
		if inkInside(img, r, 1) == 0 {
			t.Errorf("%q is drawn without its label", label)
		}
	}
	// Every panel draws its own action, and only its own.
	for _, tc := range []struct{ segment, label string }{
		{"升级", "读取配置并准备重建"},
		{"制作镜像", "提交镜像"},
		{"备份", "导出备份"},
		{"编辑", "应用更新"},
	} {
		if err := tt.Click(tc.segment); err != nil {
			t.Fatalf("click %s: %v", tc.segment, err)
		}
		tt.Frame()
		if !tt.HasText(tc.label) {
			t.Fatalf("the %s panel misses %q: %v", tc.segment, tc.label, tt.Texts())
		}
	}
	// 更多 again closes the card and drops what it armed.
	ops.editCPUs = "2"
	tt.Frame()
	if err := tt.Click("应用更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatal("expected an armed update")
	}
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click 更多 again: %v", err)
	}
	tt.Frame()
	if ops.forName != "" || tb.containerPane.pendingWrite() != nil || ops.editCPUs != "" {
		t.Fatalf("更多 again left the card open: forName=%q pending=%v cpus=%q",
			ops.forName, tb.containerPane.pendingWrite(), ops.editCPUs)
	}
	if tt.HasText("应用更新") {
		t.Fatalf("the card is still drawn: %v", tt.Texts())
	}
}

// TestContainerOpsCardClosesWithItsRow: folding the row takes its operations
// card with it — the container it was opened for, the fields typed into it and
// the command it armed all go, so 确认 can never fire for a row that is closed
// anymore and a reopened card starts empty.
func TestContainerOpsCardClosesWithItsRow(t *testing.T) {
	a, tb, _ := opsPage(t, container.BackendDocker, opsInspectRedis)
	tt := ui.NewTester(a.view, 1200, 1400)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ops := tb.containerPane.opsState()
	ops.editCPUs, ops.editName = "2", "web2"
	ops.commitTag, ops.backupPath, ops.upgradeOut = "img:1", "/tmp/x.tar", "plan"
	tt.Frame()
	if err := tt.Click("应用更新"); err != nil {
		t.Fatalf("click 应用更新: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatal("expected an armed update")
	}

	// Folding the row clears the card with everything that belonged to it.
	ctExpandRow(t, tt, "redis")
	if ops.forName != "" || ops.editCPUs != "" || ops.editName != "" || ops.commitTag != "" ||
		ops.backupPath != "" || ops.upgradeOut != "" {
		t.Fatalf("the folded row kept its card: forName=%q cpus=%q name=%q tag=%q path=%q out=%q",
			ops.forName, ops.editCPUs, ops.editName, ops.commitTag, ops.backupPath, ops.upgradeOut)
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("the armed command survived the folded row: %+v", tb.containerPane.pendingWrite())
	}
	if tt.HasText("应用更新") || tt.HasText("读取配置并准备重建") {
		t.Fatalf("the card is still drawn after the row folded: %v", tt.Texts())
	}
	// Reopening starts from an empty card.
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ops.forName != "redis" || ops.mode != opsModeEdit || ops.editCPUs != "" {
		t.Fatalf("the reopened card = forName %q mode %v cpus %q", ops.forName, ops.mode, ops.editCPUs)
	}
}

// No backend, no operations: the bar is there, but a row cannot ask for a card
// that would build a command for a runtime the host does not have.
func TestContainerOpsNeedABackend(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, nothingProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		t.Fatalf("no command may run without a backend: %q", cmd)
		return "", nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if tt.HasText("更多") {
		t.Fatalf("a host without a runtime must not offer the per row card: %v", tt.Texts())
	}
}

// The English catalogue covers every text of the new panels.
func TestContainerOpsLangEntries(t *testing.T) {
	for _, zh := range []string{
		"创建容器", "导入容器", "操作 · ", "创建容器（run -d）", "镜像名", "名字", "端口 -p",
		"环境变量 -e", "挂载 -v", "重启策略", "默认", "启动命令", "创建并启动", "收起", "导入",
		"编辑", "升级", "制作镜像", "备份", "更多", "不改", "应用更新", "改名",
		"读取配置并准备重建", "提交镜像", "导出备份", "主机上的 tar 路径", "主机上的目标路径",
		"docker 不能改端口、环境变量和挂载：要改这些只能重建（用『升级』或『创建容器』）",
	} {
		if enCatalog[zh] == "" {
			t.Errorf("missing English text for %q", zh)
		}
	}
}
