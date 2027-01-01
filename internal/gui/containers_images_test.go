package gui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
)

// imageTab is the 镜像 tab on a docker host: the reads answer from canned
// output, the writes are recorded instead of sent. Every test of this file
// works on it, so a case that forgot to stub a seam shows up as a recorded
// command instead of a silent no-op.
type imageTab struct {
	app      *App
	tb       *terminalTab
	tt       *ui.Tester
	runs     []string
	writes   []string
	approved []bool
	images   string
	search   string
	searchIn error
	writeErr error
}

const imageTabFixture = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c\tnignx:1.25\t187MB\n"

func newImageTab(t *testing.T) *imageTab {
	t.Helper()
	h := &imageTab{images: "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c\tnginx:1.25\t187MB\n"}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		h.runs = append(h.runs, cmd)
		switch {
		case strings.Contains(cmd, " search "):
			return h.search, h.searchIn
		case strings.Contains(cmd, " images "):
			return h.images, nil
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		h.writes = append(h.writes, command)
		h.approved = append(h.approved, requireApproval)
		return "approved", "", h.writeErr
	}
	h.tb = tb
	h.app = containerTabApp(tb)
	h.app.showContainer(tb)
	tb.containerPane.tab = containerTabImages
	h.tt = ui.NewTester(h.app.view, 1200, 900)
	h.tt.Frame()
	return h
}

func (h *imageTab) st() *imagesState { return h.tb.containerPane.imagesState() }

func (h *imageTab) click(t *testing.T, label string) {
	t.Helper()
	if err := h.tt.Click(label); err != nil {
		t.Fatalf("click %q: %v (texts: %v)", label, err, h.tt.Texts())
	}
	h.tt.Frame()
}

// expand opens a row by clicking its label, the way a user does: a row is a
// list entry only, and its buttons live in the panel it opens under itself.
func (h *imageTab) expand(t *testing.T, label string) {
	t.Helper()
	h.click(t, label)
}

// countTexts counts the labels showing exactly s: "only one row is open" is
// checked with it (one 删除 label per open row).
func (h *imageTab) countTexts(s string) int {
	n := 0
	for _, text := range h.tt.Texts() {
		if text == s {
			n++
		}
	}
	return n
}

// imageTabCount counts the image list reads: a write has to re-read the list
// it changed.
func (h *imageTab) imageListReads() int {
	n := 0
	for _, c := range h.runs {
		if strings.Contains(c, " images ") {
			n++
		}
	}
	return n
}

// The pull goes through the confirmation strip: the exact command is on screen
// before anything is sent, 取消 sends nothing, 确认 sends it with
// RequireApproval and the image list is read again.
func TestImagesTabPullIsPlanFirst(t *testing.T) {
	h := newImageTab(t)
	h.st().pullRef = "nginx:1.25"
	h.tt.Frame()

	readsBefore := h.imageListReads()
	h.click(t, "开始拉取")
	if p := h.tb.containerPane.pendingWrite(); p == nil || p.kind != "image" {
		t.Fatalf("pending = %+v", p)
	}
	if !h.tt.HasText("确认执行：docker pull 'nginx:1.25'") {
		t.Fatalf("the confirm strip is missing: %v", h.tt.Texts())
	}
	if len(h.writes) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", h.writes)
	}
	h.click(t, "取消")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatal("取消 left the pending write")
	}

	h.click(t, "开始拉取")
	h.click(t, "确认")
	if len(h.writes) != 1 || h.writes[0] != "docker pull 'nginx:1.25'" {
		t.Fatalf("writes = %v", h.writes)
	}
	if !h.approved[0] {
		t.Fatal("the pull must carry RequireApproval")
	}
	if h.imageListReads() <= readsBefore {
		t.Fatalf("the image list was not re-read after the write: %v", h.runs)
	}
}

// A reference that is not an image reference is refused before the strip is
// armed: the reason is stated in the form that asked (not at the top of the
// page) and no command exists to confirm.
func TestImagesTabRefusesAHostileReference(t *testing.T) {
	h := newImageTab(t)
	h.st().pullRef = "nginx; rm -rf /"
	h.tt.Frame()
	h.click(t, "开始拉取")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a refused command must not arm the strip: %+v", h.tb.containerPane.pendingWrite())
	}
	if !strings.Contains(h.st().formErr, "refusing") {
		t.Fatalf("formErr = %q", h.st().formErr)
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("the refusal is still the page-level error: %q", h.tb.containerPane.err)
	}
	r, ok := h.tt.Find(h.st().formErr)
	if !ok {
		t.Fatalf("the reason is not on screen: %v", h.tt.Texts())
	}
	btn := mustFind(t, h.tt, "开始拉取")
	if r.Y <= btn.Y {
		t.Errorf("the reason (y=%.0f) is not under the button that asked (y=%.0f)", r.Y, btn.Y)
	}
	if h.tt.HasText("确认执行：") {
		t.Fatalf("no confirm strip may show: %v", h.tt.Texts())
	}
	if len(h.writes) != 0 {
		t.Fatalf("writes = %v", h.writes)
	}
}

// The search is a read: it runs through the read seam, never asks for
// approval, and its table shows name, description, stars and the official
// badge.
func TestImagesTabSearchIsReadOnly(t *testing.T) {
	h := newImageTab(t)
	h.search = "nginx\tOfficial build of Nginx.\t20137\ttrue\n" +
		"bitnami/nginx\tBitnami container image for NGINX Open Source.\t78\tfalse\n"
	h.st().tool = imagesToolSearch
	h.st().searchTerm = "nginx"
	h.tt.Frame()
	h.click(t, "开始搜索")

	want, err := container.SearchImageCommand(container.BackendDocker, "nginx")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.runs) == 0 || h.runs[len(h.runs)-1] != want {
		t.Fatalf("search command = %v, want %q", h.runs, want)
	}
	if len(h.writes) != 0 {
		t.Fatalf("a search must not write: %v", h.writes)
	}
	for _, text := range []string{"搜索结果", "nginx", "Official build of Nginx.", "20137", "官方", "bitnami/nginx"} {
		if !h.tt.HasText(text) {
			t.Fatalf("the result table misses %q: %v", text, h.tt.Texts())
		}
	}
	if rows := h.st().searchRows; len(rows) != 2 || rows[1].Official {
		t.Fatalf("rows = %+v", rows)
	}
	// Clearing the results takes the search card away again and the local list
	// comes back.
	h.click(t, "清空结果")
	if h.st().searched || h.tt.HasText("搜索结果") {
		t.Fatalf("the results survived 清空结果: %v", h.tt.Texts())
	}
	if !h.tt.HasText("本地镜像") || !h.tt.HasText("nginx:1.25") {
		t.Fatalf("the local list did not come back: %v", h.tt.Texts())
	}
}

// A failed search says why on the page instead of showing an empty table, and
// the tab stays usable.
func TestImagesTabSearchFailureIsExplained(t *testing.T) {
	h := newImageTab(t)
	h.searchIn = errors.New("exit 1: Get \"https://index.docker.io/v1/search?q=nginx\": dial tcp: i/o timeout")
	h.st().tool = imagesToolSearch
	h.st().searchTerm = "nginx"
	h.tt.Frame()
	h.click(t, "开始搜索")
	if !h.tt.HasText("dial tcp: i/o timeout") {
		t.Fatalf("the reason is missing: %v", h.tt.Texts())
	}
	if h.tt.HasText("20137") {
		t.Fatalf("a failed search must not show rows: %v", h.tt.Texts())
	}
	if h.st().searchBusy {
		t.Fatal("busy stayed on after a failed search")
	}
	if len(h.writes) != 0 {
		t.Fatalf("writes = %v", h.writes)
	}
}

// A row of the search table can be pulled straight away, still plan-first.
func TestImagesSearchRowPulls(t *testing.T) {
	h := newImageTab(t)
	h.search = "registry.local:5000/team/app\tOur app\t5\ttrue\n"
	h.st().tool = imagesToolSearch
	h.st().searchTerm = "app"
	h.tt.Frame()
	h.click(t, "开始搜索")
	// A row is a list entry only: its 拉取镜像 button is in the panel the row
	// opens under itself.
	if _, ok := h.tt.Find("拉取镜像"); ok {
		t.Fatalf("a collapsed search row offered its action: %v", h.tt.Texts())
	}
	h.expand(t, "registry.local:5000/team/app")
	h.click(t, "拉取镜像")
	if !h.tt.HasText("确认执行：docker pull 'registry.local:5000/team/app'") {
		t.Fatalf("the strip does not show the row's pull: %v", h.tt.Texts())
	}
	if len(h.writes) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", h.writes)
	}
}

// Every per image action arms the strip with the exact command: push, update
// (a pull of the same reference), save, tag and rmi with and without -f. 导出
// and 标签 type their target in the panel under the row, so they take one more
// click: 导出/标签 opens the input, 确定 arms the command it holds.
func TestImagesRowActionsArmTheirCommands(t *testing.T) {
	cases := []struct {
		button string
		setup  func(st *imagesState)
		inputs bool
		want   string
	}{
		{"推送", nil, false, "docker push 'nginx:1.25'"},
		{"更新", nil, false, "docker pull 'nginx:1.25'"},
		{"导出", func(st *imagesState) { st.savePath = "/root/nginx.tar" }, true,
			"docker save -o '/root/nginx.tar' 'nginx:1.25'"},
		{"标签", func(st *imagesState) { st.tagDst = "registry:5000/team/nginx:1.25" }, true,
			"docker tag 'nginx:1.25' 'registry:5000/team/nginx:1.25'"},
		{"删除", nil, false, "docker rmi 'nginx:1.25'"},
		{"删除", func(st *imagesState) { st.forceRm = true }, false, "docker rmi -f 'nginx:1.25'"},
	}
	for _, tc := range cases {
		h := newImageTab(t)
		if tc.setup != nil {
			tc.setup(h.st())
		}
		h.tt.Frame()
		h.expand(t, "nginx:1.25")
		h.click(t, tc.button)
		if tc.inputs {
			// The button opened the input under the row; nothing is armed yet.
			if h.tb.containerPane.pendingWrite() != nil {
				t.Fatalf("%s: armed the strip before 确定: %+v", tc.button, h.tb.containerPane.pendingWrite())
			}
			h.click(t, "确定")
		}
		if p := h.tb.containerPane.pendingWrite(); p == nil || p.kind != "image" {
			t.Fatalf("%s: pending = %+v", tc.button, p)
		}
		if !h.tt.HasText("确认执行：" + tc.want) {
			t.Fatalf("%s: the strip does not show %q: %v", tc.button, tc.want, h.tt.Texts())
		}
		if len(h.writes) != 0 {
			t.Fatalf("%s: nothing may be sent before 确认: %v", tc.button, h.writes)
		}
		h.click(t, "确认")
		if len(h.writes) != 1 || h.writes[0] != tc.want {
			t.Fatalf("%s: writes = %v, want %q", tc.button, h.writes, tc.want)
		}
		if !h.approved[0] {
			t.Fatalf("%s: the write must carry RequireApproval", tc.button)
		}
	}
}

// 导出 and 标签 without their target say what is missing instead of arming a
// command that could only fail on the host: the input stays where it is and
// the reason is stated in the row's own panel, under the input.
func TestImagesRowTargetsAreRequired(t *testing.T) {
	h := newImageTab(t)
	st := h.st()
	st.savePath = ""
	h.tt.Frame()
	h.expand(t, "nginx:1.25")
	h.click(t, "导出")
	h.click(t, "确定")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatalf("save without a path armed the strip: %+v", h.tb.containerPane.pendingWrite())
	}
	if !strings.Contains(st.rowErr, "path on the host is required") {
		t.Fatalf("rowErr = %q", st.rowErr)
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("the refusal is still the page-level error: %q", h.tb.containerPane.err)
	}
	// The reason is drawn in the row's panel, under the input it is about.
	r, ok := h.tt.Find(st.rowErr)
	if !ok {
		t.Fatalf("the reason is not on screen: %v", h.tt.Texts())
	}
	label := mustFind(t, h.tt, "导出路径")
	row := mustFind(t, h.tt, "nginx:1.25")
	if r.Y <= label.Y {
		t.Errorf("the reason (y=%.0f) is not under the input (y=%.0f)", r.Y, label.Y)
	}
	if r.Y <= row.Y || r.Y >= 900 {
		t.Errorf("the reason (y=%.0f) is not inside the row's panel (row y=%.0f)", r.Y, row.Y)
	}
	if st.rowForm != "save" {
		t.Fatalf("rowForm = %q, the input closed although nothing was armed", st.rowForm)
	}
	h.click(t, "标签")
	h.click(t, "确定")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatalf("tag without a target armed the strip: %+v", h.tb.containerPane.pendingWrite())
	}
	if !strings.Contains(st.rowErr, "image reference is required") {
		t.Fatalf("rowErr = %q", st.rowErr)
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("the refusal is still the page-level error: %q", h.tb.containerPane.err)
	}
	if len(h.writes) != 0 {
		t.Fatalf("writes = %v", h.writes)
	}
}

// A dangling image (repo:tag <none>:<none>) can only be deleted, and the delete
// acts on its id instead of the meaningless tag.
func TestImagesDanglingRowOnlyDeletes(t *testing.T) {
	h := newImageTab(t)
	h.images = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c\t<none>:<none>\t0B\n"
	h.tb.containerPane.busy = false
	h.app.refreshContainers(h.tb)
	h.tt.Frame()
	// Default: nothing is open, so no row offers an action at all.
	if _, ok := h.tt.Find("删除"); ok {
		t.Fatalf("a collapsed image row offered an action: %v", h.tt.Texts())
	}
	h.expand(t, "<none>:<none>")
	if h.tt.HasText("推送") {
		t.Fatalf("a dangling image must not offer 推送: %v", h.tt.Texts())
	}
	h.click(t, "删除")
	if !h.tt.HasText("确认执行：docker rmi '3f8a1b2c9d0e'") {
		t.Fatalf("the delete does not act on the id: %v", h.tt.Texts())
	}
}

// Import of a tar that is already on the host: load -i, plan-first.
func TestImagesImportHostFile(t *testing.T) {
	h := newImageTab(t)
	h.st().tool = imagesToolImport
	h.st().loadPath = "/root/nginx.tar"
	h.tt.Frame()
	h.click(t, "开始导入")
	if !h.tt.HasText("确认执行：docker load -i '/root/nginx.tar'") {
		t.Fatalf("the strip does not show the load: %v", h.tt.Texts())
	}
	if len(h.writes) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", h.writes)
	}
	h.click(t, "确认")
	if len(h.writes) != 1 || h.writes[0] != "docker load -i '/root/nginx.tar'" {
		t.Fatalf("writes = %v", h.writes)
	}
	if !h.approved[0] {
		t.Fatal("the load must carry RequireApproval")
	}
}

// Import of a local tar: the plan line names the upload and the load command
// before the click, the file travels through the repository's upload path, and
// the load itself is still an approved write.
func TestImagesImportLocalFileUploadsFirst(t *testing.T) {
	h := newImageTab(t)
	local := filepath.Join(t.TempDir(), "nginx-export.tar")
	if err := os.WriteFile(local, []byte("tar bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	var uploads []string
	h.app.hostsUI.uploadFn = func(_ context.Context, host, from, to string, filter daemon.FileFilter) (int64, error) {
		uploads = append(uploads, host+"|"+from+"|"+to)
		return 9, nil
	}
	st := h.st()
	st.tool = imagesToolImport
	st.importLocal = local
	st.importHost = "/tmp/nginx-export.tar"
	h.tt.Frame()
	if !h.tt.HasText("先上传：") || !h.tt.HasText("docker load -i '/tmp/nginx-export.tar'") {
		t.Fatalf("the plan line is missing: %v", h.tt.Texts())
	}
	h.click(t, "上传并导入")
	if len(uploads) != 1 || uploads[0] != "prod|"+local+"|/tmp/nginx-export.tar" {
		t.Fatalf("uploads = %v", uploads)
	}
	if len(h.writes) != 1 || h.writes[0] != "docker load -i '/tmp/nginx-export.tar'" {
		t.Fatalf("writes = %v", h.writes)
	}
	if !h.approved[0] {
		t.Fatal("the load after an upload must still carry RequireApproval")
	}
	if !strings.Contains(st.uploadNote, "已上传 9 字节") {
		t.Fatalf("uploadNote = %q", st.uploadNote)
	}
	if st.uploadBusy {
		t.Fatal("uploadBusy stayed on")
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("err = %q", h.tb.containerPane.err)
	}
	if !h.tt.HasText("已上传 9 字节到 /tmp/nginx-export.tar") {
		t.Fatalf("the upload result is not on the page: %v", h.tt.Texts())
	}
}

// Without a host target the upload lands in /tmp under the file's own name, and
// the plan line says so before the click.
func TestImagesImportDerivesTheHostTarget(t *testing.T) {
	h := newImageTab(t)
	local := filepath.Join(t.TempDir(), "app-image.tar")
	if err := os.WriteFile(local, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var uploads []string
	h.app.hostsUI.uploadFn = func(_ context.Context, host, from, to string, filter daemon.FileFilter) (int64, error) {
		uploads = append(uploads, to)
		return 1, nil
	}
	st := h.st()
	st.tool = imagesToolImport
	st.importLocal = local
	st.importHost = ""
	h.tt.Frame()
	if !h.tt.HasText("/tmp/app-image.tar") {
		t.Fatalf("the derived target is not shown: %v", h.tt.Texts())
	}
	h.click(t, "上传并导入")
	if len(uploads) != 1 || uploads[0] != "/tmp/app-image.tar" {
		t.Fatalf("uploads = %v", uploads)
	}
	if len(h.writes) != 1 || h.writes[0] != "docker load -i '/tmp/app-image.tar'" {
		t.Fatalf("writes = %v", h.writes)
	}
}

// A local path that is not a file is refused before anything is uploaded.
func TestImagesImportMissingLocalFile(t *testing.T) {
	h := newImageTab(t)
	h.app.hostsUI.uploadFn = func(context.Context, string, string, string, daemon.FileFilter) (int64, error) {
		t.Fatal("a missing local file must not be uploaded")
		return 0, nil
	}
	st := h.st()
	st.tool = imagesToolImport
	st.importLocal = filepath.Join(t.TempDir(), "nope.tar")
	h.tt.Frame()
	h.click(t, "上传并导入")
	if !strings.Contains(st.importErr, "没有找到本地文件") {
		t.Fatalf("importErr = %q", st.importErr)
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("the import error is still the page-level one: %q", h.tb.containerPane.err)
	}
	// The reason is stated in the import form itself, not at the top of the page.
	errRect, ok := h.tt.Find(st.importErr)
	if !ok {
		t.Fatalf("the reason is not on screen: %v", h.tt.Texts())
	}
	btn := mustFind(t, h.tt, "上传并导入")
	if errRect.Y <= btn.Y {
		t.Errorf("the reason (y=%.0f) is not under the button (y=%.0f)", errRect.Y, btn.Y)
	}
	if len(h.writes) != 0 {
		t.Fatalf("writes = %v", h.writes)
	}
}

// Build: the tag and the context are required, -f only when a Dockerfile is
// named.
func TestImagesBuildCommand(t *testing.T) {
	h := newImageTab(t)
	st := h.st()
	st.tool = imagesToolBuild
	st.buildTag = "app:dev"
	st.buildCtx = "/srv/app"
	h.tt.Frame()
	h.click(t, "开始构建")
	if !h.tt.HasText("确认执行：docker build -t 'app:dev' '/srv/app'") {
		t.Fatalf("the strip does not show the build: %v", h.tt.Texts())
	}
	h.click(t, "取消")

	st.buildFile = "/srv/app/Dockerfile.dev"
	h.tt.Frame()
	h.click(t, "开始构建")
	if !h.tt.HasText("确认执行：docker build -t 'app:dev' -f '/srv/app/Dockerfile.dev' '/srv/app'") {
		t.Fatalf("the Dockerfile did not reach the command: %v", h.tt.Texts())
	}
	h.click(t, "取消")

	// No context: refused, nothing armed.
	h.tb.containerPane.pendingWrite()
	st.buildCtx = ""
	h.tt.Frame()
	h.click(t, "开始构建")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatal("a build without a context must not arm the strip")
	}
	if !strings.Contains(st.formErr, "path on the host is required") {
		t.Fatalf("formErr = %q", st.formErr)
	}
	if h.tb.containerPane.err != "" {
		t.Fatalf("the refusal is still the page-level error: %q", h.tb.containerPane.err)
	}
	if len(h.writes) != 0 {
		t.Fatalf("writes = %v", h.writes)
	}
}

// Both prunes go through the strip, and -a is only there when it was ticked.
func TestImagesPruneCommands(t *testing.T) {
	h := newImageTab(t)
	st := h.st()
	st.tool = imagesToolPrune
	h.tt.Frame()
	h.click(t, "清理构建缓存")
	if !h.tt.HasText("确认执行：docker builder prune -f") {
		t.Fatalf("the strip does not show the build cache prune: %v", h.tt.Texts())
	}
	h.click(t, "取消")

	h.click(t, "清理镜像")
	if !h.tt.HasText("确认执行：docker image prune -f") {
		t.Fatalf("the strip does not show the image prune: %v", h.tt.Texts())
	}
	h.click(t, "取消")

	st.pruneAll = true
	h.tt.Frame()
	h.click(t, "清理镜像")
	if !h.tt.HasText("确认执行：docker image prune -f -a") {
		t.Fatalf("the -a did not reach the command: %v", h.tt.Texts())
	}
	h.click(t, "确认")
	if len(h.writes) != 1 || h.writes[0] != "docker image prune -f -a" {
		t.Fatalf("writes = %v", h.writes)
	}
	if !h.approved[0] {
		t.Fatal("a prune must carry RequireApproval")
	}
}

// Switching tool drops an armed confirmation: the strip belongs to a command
// whose form just left the screen.
func TestImagesToolSwitchDropsThePendingWrite(t *testing.T) {
	h := newImageTab(t)
	h.st().pullRef = "nginx:1.25"
	h.tt.Frame()
	h.click(t, "开始拉取")
	if h.tb.containerPane.pendingWrite() == nil {
		t.Fatal("expected an armed confirmation")
	}
	h.click(t, "搜索")
	if h.tb.containerPane.pendingWrite() != nil {
		t.Fatalf("switching tool kept the confirmation: %+v", h.tb.containerPane.pendingWrite())
	}
	if h.st().tool != imagesToolSearch {
		t.Fatalf("tool = %v", h.st().tool)
	}
}

// The tab uses the backend the page runs on: on a podman host the same buttons
// build podman commands.
func TestImagesTabUsesThePodmanBackend(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	runs := 0
	stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.Contains(cmd, " images "):
			runs++
			return "3f8a1b2c9d0e\talpine:3.19\t7MB\n", nil
		}
		return "", nil
	})
	var wrote []string
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tb.containerPane.tab = containerTabImages
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	tb.containerPane.imagesState().pullRef = "alpine:3.19"
	tt.Frame()
	if err := tt.Click("开始拉取"); err != nil {
		t.Fatalf("click 开始拉取: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认执行：podman pull 'alpine:3.19'") {
		t.Fatalf("the command is not the podman one: %v", tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "podman pull 'alpine:3.19'" {
		t.Fatalf("wrote = %v", wrote)
	}
}

// At 900x600 the tab still fits the window with the search results open, and
// the local list is one click away again.
func TestImagesTabFitsWithSearchResults(t *testing.T) {
	h := newImageTab(t)
	h.tt.SetSize(900, 600)
	h.search = "alpine\tA minimal Docker image based on Alpine Linux\t11234\ttrue\n"
	h.st().tool = imagesToolSearch
	h.st().searchTerm = "alpine"
	h.tt.Frame()
	h.click(t, "开始搜索")
	if !h.tt.HasText("搜索结果 · alpine") {
		t.Fatalf("the search card is missing: %v", h.tt.Texts())
	}
	checkInside := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			r, ok := h.tt.Find(label)
			if !ok {
				t.Fatalf("%q is not in the tree: %v", label, h.tt.Texts())
			}
			if r.X < 0 || r.Y < 0 || r.X+r.W > 900 || r.Y+r.H > 600 {
				t.Fatalf("%q runs out of the window at 900x600: %+v", label, r)
			}
		}
	}
	// A search row opens its own panel too, and the panel stays in the window.
	h.expand(t, "alpine")
	checkInside("拉取镜像")
	h.click(t, "拉取镜像")
	if !h.tt.HasText("确认执行：docker pull 'alpine'") {
		t.Fatalf("the search row's pull is missing: %v", h.tt.Texts())
	}
	h.click(t, "取消")

	checkInside("alpine", "清空结果", "刷新")
	h.click(t, "清空结果")
	checkInside("本地镜像", "nginx:1.25")
	// And the local list's panel fits at 900x600 as well.
	h.expand(t, "nginx:1.25")
	checkInside("删除", "推送", "更新", "导出", "标签")
}

// #506 P1-1③: 导出 and 标签 asked for their target in the tool card at the top
// of the page while their buttons sat in the row's panel — the input was
// nowhere near the press. It now opens inside the row's own panel, right under
// the button, one row at a time.
func TestImagesRowInputsOpenUnderTheirRow(t *testing.T) {
	h := newImageTab(t)
	h.images = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c\tnginx:1.25\t187MB\n" +
		"sha256:4a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d\tredis:7\t120MB\n"
	h.tb.containerPane.busy = false
	h.app.refreshContainers(h.tb)
	h.tt.Frame()

	// While every row is folded the page says nothing about either target.
	for _, gone := range []string{"导出路径", "新标签"} {
		if _, ok := h.tt.Find(gone); ok {
			t.Fatalf("%q is on the page while every row is folded: %v", gone, h.tt.Texts())
		}
	}

	h.expand(t, "nginx:1.25")
	h.click(t, "导出")
	label := mustFind(t, h.tt, "导出路径")
	btn := mustFind(t, h.tt, "导出")
	row := mustFind(t, h.tt, "nginx:1.25")
	next := mustFind(t, h.tt, "redis:7")
	head := mustFind(t, h.tt, "本地镜像")
	if head.Y > row.Y {
		t.Fatalf("the table heading is not above the row: heading y=%.0f row y=%.0f", head.Y, row.Y)
	}
	if label.Y <= btn.Y {
		t.Errorf("the 导出路径 input (y=%.0f) is not under the 导出 button (y=%.0f)", label.Y, btn.Y)
	}
	if label.Y >= next.Y {
		t.Errorf("the 导出路径 input (y=%.0f) ran past the next row (y=%.0f)", label.Y, next.Y)
	}
	if label.Y <= head.Y {
		t.Errorf("the 导出路径 input (y=%.0f) is still up in the tool card (y=%.0f)", label.Y, head.Y)
	}

	// 取消 folds the input again and arms nothing.
	h.click(t, "取消")
	if _, ok := h.tt.Find("导出路径"); ok {
		t.Fatalf("取消 left the input open: %v", h.tt.Texts())
	}
	if p := h.tb.containerPane.pendingWrite(); p != nil {
		t.Fatalf("取消 armed the strip: %+v", p)
	}

	// 标签 opens its own input in the same place.
	h.click(t, "标签")
	tag := mustFind(t, h.tt, "新标签")
	row = mustFind(t, h.tt, "nginx:1.25")
	next = mustFind(t, h.tt, "redis:7")
	if !(row.Y < tag.Y && tag.Y < next.Y) {
		t.Errorf("the 新标签 input (y=%.0f) is not inside its row's panel (row y=%.0f, next y=%.0f)",
			tag.Y, row.Y, next.Y)
	}

	// One row at a time: opening the other row closes this one and its input.
	h.expand(t, "redis:7")
	if _, ok := h.tt.Find("新标签"); ok {
		t.Fatalf("the first row's input stayed open after the second row opened: %v", h.tt.Texts())
	}
	if h.st().rowForm != "" {
		t.Fatalf("rowForm = %q after another row opened", h.st().rowForm)
	}
}

// Every label of the tab's menus and its tool switch has an English text: the
// source scan of TestContainerLangCoversEveryTrInSource cannot see a label that
// reaches tr() through a struct field.
func TestImagesLangEntries(t *testing.T) {
	for _, ch := range imageToolChoices() {
		if enCatalog[ch.label] == "" {
			t.Errorf("missing English text for tr(%q)", ch.label)
		}
	}
	for _, act := range imageRowActions() {
		if enCatalog[act.label] == "" {
			t.Errorf("missing English text for tr(%q)", act.label)
		}
	}
}

// The whole tab in English: no Chinese may reach the window through a label
// that tr() did not translate (the source scan only checks that a translation
// exists, not that the view asks for it).
func TestImagesTabInEnglishHasNoChinese(t *testing.T) {
	h := newImageTab(t)
	// readyApp pins the language to zh, so the switch comes after the app.
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	h.tt.Frame()
	h.search = "nginx\tOfficial build of Nginx.\t20137\ttrue\n"
	st := h.st()
	st.searchTerm = "nginx"
	st.loadPath = "/root/nginx.tar"
	st.importLocal = "/tmp/x.tar"
	st.importHost = "/tmp/x.tar"
	st.buildTag = "app:dev"
	st.buildCtx = "/srv/app"
	st.savePath = "/root/nginx.tar"
	st.tagDst = "registry:5000/team/nginx:1.25"
	for _, ch := range imageToolChoices() {
		st.tool = ch.tool
		h.tt.Frame()
		for _, text := range imageTabChinese(h.tt.Texts()) {
			t.Fatalf("tool %s leaked Chinese: %q", ch.key, text)
		}
	}
	// The search table and its failure line are its own texts.
	st.tool = imagesToolSearch
	h.tt.Frame()
	if err := h.tt.Click("Search now"); err != nil {
		t.Fatalf("click Search now: %v", err)
	}
	h.tt.Frame()
	h.searchIn = errors.New("exit 1: dial tcp: i/o timeout")
	if err := h.tt.Click("Search now"); err != nil {
		t.Fatalf("click Search now: %v", err)
	}
	h.tt.Frame()
	for _, text := range imageTabChinese(h.tt.Texts()) {
		t.Fatalf("the failed search leaked Chinese: %q", text)
	}
}

// imageTabChinese is the Chinese left in the rendered texts, leaving out the
// product name in the title bar: 虎符 hufu-ssh is a brand, not a UI string.
func imageTabChinese(texts []string) []string {
	var out []string
	for _, text := range texts {
		if !containsHan(text) || strings.Contains(text, "虎符") {
			continue
		}
		out = append(out, text)
	}
	return out
}

// One search at a time: with a search still in flight a second click must not
// start another one, so a late answer cannot overwrite a newer one.
func TestImagesSearchIgnoresAClickWhileBusy(t *testing.T) {
	h := newImageTab(t)
	h.search = "nginx\tOfficial build of Nginx.\t20137\ttrue\n"
	st := h.st()
	st.tool = imagesToolSearch
	st.searchTerm = "nginx"
	h.tt.Frame()

	// A search is in flight: the click is dropped and no command is sent.
	st.searchBusy = true
	before := len(h.runs)
	h.tt.Frame()
	if err := h.tt.Click("开始搜索"); err != nil {
		t.Fatalf("click 开始搜索: %v", err)
	}
	h.tt.Frame()
	if len(h.runs) != before {
		t.Fatalf("a click while busy started another read: %v", h.runs[before:])
	}
	if !h.tt.HasText("搜索中…") {
		t.Fatalf("the busy state is not shown: %v", h.tt.Texts())
	}

	// Once it is back, the same click works.
	st.searchBusy = false
	h.tt.Frame()
	if err := h.tt.Click("开始搜索"); err != nil {
		t.Fatalf("click 开始搜索 (idle): %v", err)
	}
	h.tt.Frame()
	if len(h.runs) != before+1 {
		t.Fatalf("the search did not run after the busy state cleared: %v", h.runs[before:])
	}
	if len(st.searchRows) != 1 {
		t.Fatalf("searchRows = %+v", st.searchRows)
	}
}

// TestImagesRowExpandsOneAtATime: a row is a list entry only. Clicking it opens
// its actions in a panel right under it, clicking it again closes it, and
// opening another row closes the one before it.
func TestImagesRowExpandsOneAtATime(t *testing.T) {
	h := newImageTab(t)
	h.images = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c\tnginx:1.25\t187MB\n" +
		"sha256:4a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d\tredis:7\t52MB\n"
	h.tb.containerPane.busy = false
	h.app.refreshContainers(h.tb)
	h.tt.Frame()

	// Default: nothing is open, so no row offers a button.
	for _, label := range []string{"推送", "更新", "导出", "标签", "删除"} {
		if _, ok := h.tt.Find(label); ok {
			t.Fatalf("a collapsed row offered %q: %v", label, h.tt.Texts())
		}
	}
	if h.countTexts("▸") != 2 || h.countTexts("▾") != 0 {
		t.Fatalf("the collapsed rows do not show ▸: %v", h.tt.Texts())
	}

	// Open the first row: its actions appear under it, inside the window.
	h.expand(t, "nginx:1.25")
	if h.countTexts("▸") != 1 || h.countTexts("▾") != 1 {
		t.Fatalf("the open row does not show ▾: %v", h.tt.Texts())
	}
	row, ok := h.tt.Find("nginx:1.25")
	if !ok {
		t.Fatalf("the first row is missing: %v", h.tt.Texts())
	}
	for _, label := range []string{"推送", "更新", "导出", "标签", "删除"} {
		b, ok := h.tt.Find(label)
		if !ok {
			t.Fatalf("the open row offered no %q: %v", label, h.tt.Texts())
		}
		if b.Y < row.Y+row.H-0.5 {
			t.Fatalf("%q is not under its row: button %+v, row %+v", label, b, row)
		}
		if b.X < 0 || b.Y < 0 || b.X+b.W > 1200 || b.Y+b.H > 900 {
			t.Fatalf("%q runs out of the window: %+v", label, b)
		}
	}

	// Opening the other row closes the first: one set of buttons, under the
	// second row.
	h.expand(t, "redis:7")
	// A button's label shows twice (the button and the text inside it), so
	// one open row counts two.
	if n := h.countTexts("删除"); n != 2 {
		t.Fatalf("not exactly one row is open (%d 删除 labels, want 2): %v", n, h.tt.Texts())
	}
	second, ok := h.tt.Find("redis:7")
	if !ok {
		t.Fatalf("the second row is missing: %v", h.tt.Texts())
	}
	del, ok := h.tt.Find("删除")
	if !ok {
		t.Fatalf("the second row's panel is missing: %v", h.tt.Texts())
	}
	if del.Y < second.Y+second.H-0.5 {
		t.Fatalf("the open panel %+v is not under the second row %+v", del, second)
	}
	if push, ok := h.tt.Find("推送"); !ok || push.Y < second.Y {
		t.Fatalf("the first row's panel is still open: %+v", push)
	}

	// Clicking the open row again closes it.
	h.expand(t, "redis:7")
	if _, ok := h.tt.Find("删除"); ok {
		t.Fatalf("the panel stayed open after its row was clicked again: %v", h.tt.Texts())
	}
	if h.countTexts("▸") != 2 || h.countTexts("▾") != 0 {
		t.Fatalf("the closed rows do not show ▸: %v", h.tt.Texts())
	}
}

// TestImagesSearchRowExpands: the search table works the same way: a row is a
// list entry, and its 拉取镜像 button is in the panel the row opens.
func TestImagesSearchRowExpands(t *testing.T) {
	h := newImageTab(t)
	h.search = "nginx\tOfficial build of Nginx.\t20137\ttrue\n" +
		"bitnami/nginx\tBitnami container image for NGINX Open Source.\t78\tfalse\n"
	st := h.st()
	st.tool = imagesToolSearch
	st.searchTerm = "nginx"
	h.tt.Frame()
	h.click(t, "开始搜索")

	if _, ok := h.tt.Find("拉取镜像"); ok {
		t.Fatalf("a collapsed search row offered 拉取镜像: %v", h.tt.Texts())
	}
	h.expand(t, "bitnami/nginx")
	// Two labels per button: the button's own and the text inside it.
	if n := h.countTexts("拉取镜像"); n != 2 {
		t.Fatalf("the open search row shows %d 拉取镜像 labels, want 2: %v", n, h.tt.Texts())
	}
	row, ok := h.tt.Find("bitnami/nginx")
	if !ok {
		t.Fatalf("the second search row is missing: %v", h.tt.Texts())
	}
	pull, ok := h.tt.Find("拉取镜像")
	if !ok {
		t.Fatalf("the search row's panel is missing: %v", h.tt.Texts())
	}
	if pull.Y < row.Y+row.H-0.5 {
		t.Fatalf("the panel %+v is not under its search row %+v", pull, row)
	}
	// Opening the other row closes this one.
	h.expand(t, "nginx")
	if n := h.countTexts("拉取镜像"); n != 2 {
		t.Fatalf("two search rows are open at once (%d labels, want 2): %v", n, h.tt.Texts())
	}
	first, _ := h.tt.Find("nginx")
	pull, _ = h.tt.Find("拉取镜像")
	if pull.Y < first.Y+first.H-0.5 {
		t.Fatalf("the panel %+v is not under the first search row %+v", pull, first)
	}
	// A second click collapses it, and a new search closes whatever was open.
	h.expand(t, "nginx")
	if _, ok := h.tt.Find("拉取镜像"); ok {
		t.Fatalf("the search panel stayed open after its row was clicked again: %v", h.tt.Texts())
	}
	h.expand(t, "nginx")
	h.click(t, "开始搜索")
	if _, ok := h.tt.Find("拉取镜像"); ok {
		t.Fatalf("a new search left a row open: %v", h.tt.Texts())
	}
	if st.expanded != "" {
		t.Fatalf("a new search left expanded = %q", st.expanded)
	}
}
