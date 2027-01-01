package gui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

func nothingProbe() container.ProbeResult {
	return container.ProbeResult{Available: map[container.Backend]bool{}, Version: map[container.Backend]string{}}
}

func podmanProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendPodman: true},
		Version:   map[container.Backend]string{},
	}
}

// stubContainerHooks makes the pane answer from canned data: no daemon, no
// host. It replaces the two seams the pane has for exactly this.
func stubContainerHooks(tb *terminalTab, probe container.ProbeResult, run func(cmd string, tail bool, maxBytes int64) (string, error)) {
	tb.containerPane.hooks = &containerHooks{
		probe: func(ctx context.Context, host string) (container.ProbeResult, error) {
			if host == "" {
				return nothingProbe(), nil
			}
			return probe, nil
		},
		run: func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
			return run(command, tail, maxBytes)
		},
	}
}

func containerTabApp(tb *terminalTab) *App {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

const (
	guiContainerFixture = "a1b2c3d4e5f6a7b8\tredis\tredis:7\tUp 5 minutes\t0.0.0.0:6379->6379/tcp\t2024-05-02 09:00:00 +0800 CST\n" +
		"9a8b7c6d5e4f3a2b\tdb\tpostgres:16\tExited (0) 3 hours ago\t\t2024-04-30 08:00:00 +0000 UTC\n"
	guiImageFixture = "3f8a1b2c9d0e\tnginx:1.25\t187MB\n"
)

func containerFakeRun(t *testing.T) func(cmd string, tail bool, maxBytes int64) (string, error) {
	t.Helper()
	return func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		case strings.Contains(cmd, " images "):
			return guiImageFixture, nil
		case strings.Contains(cmd, " logs "):
			return "line one\nline two\n", nil
		}
		t.Fatalf("unexpected command: %q", cmd)
		return "", nil
	}
}

// A4: the container pane is shown, and every other pane's switch closes it.
func TestContainerPaneMutualExclusion(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, podmanProbe(), containerFakeRun(t))
	a := containerTabApp(tb)
	tb.containerPane.open = true

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("容器 · prod") {
		t.Fatalf("container pane title missing: %v", tt.Texts())
	}
	for _, other := range []string{"文件传输", "主机概览"} {
		if tt.HasText(other) {
			t.Fatalf("another pane leaked into the container view (%q): %v", other, tt.Texts())
		}
	}

	for name, show := range map[string]func(*terminalTab){
		"monitor":  a.showMonitor,
		"forward":  a.showForward,
		"files":    a.showFiles,
		"terminal": a.showTerminal,
	} {
		tb.containerPane.open = true
		show(tb)
		if tb.containerPane.open {
			t.Fatalf("show%s left the container pane open", name)
		}
	}
	tb.containerPane.open = true
	a.showTerminal(tb)
	if tb.mode() != modeTerminal {
		t.Fatalf("mode = %v after showTerminal, want terminal", tb.mode())
	}

	// showContainer closes the other panes itself.
	tb.monitorPane.open = true
	a.showContainer(tb)
	if !tb.containerPane.open || tb.monitorPane.open || tb.forwardPane.open || tb.filesPane.open {
		t.Fatalf("showContainer left another pane open: %+v", tb)
	}
	if tb.mode() != modeContainer {
		t.Fatalf("mode = %v, want container", tb.mode())
	}

	// showContainer → showFiles (the toggleFiles path) → click 容器 again.
	tb.containerPane.open = true
	a.showFiles(tb)
	if tb.containerPane.open {
		t.Fatal("showFiles left the container pane open")
	}
	tt.Frame()
	if err := tt.Click("容器"); err != nil {
		t.Fatalf("click 容器: %v", err)
	}
	tt.Frame()
	if !tb.containerPane.open || tb.mode() != modeContainer {
		t.Fatalf("clicking 容器 did not return to the container pane (mode %v)", tb.mode())
	}

	// mode() order: monitor is checked before container.
	tb.monitorPane.open = true
	tb.containerPane.open = true
	if tb.mode() != modeMonitor {
		t.Fatalf("mode = %v, want monitor to win over container", tb.mode())
	}
}

// A5: a host with no backend shows the message, no table header, no error
// dialog, and does not probe again on its own.
func TestContainerPaneNoBackend(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	probes := 0
	tb.containerPane.hooks = &containerHooks{
		probe: func(ctx context.Context, host string) (container.ProbeResult, error) {
			probes++
			return nothingProbe(), nil
		},
		run: func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
			t.Fatalf("no command may run when no backend exists: %q", command)
			return "", nil
		},
	}
	a := containerTabApp(tb)

	a.showContainer(tb)
	if tb.containerPane.busy {
		t.Fatal("the pane stayed busy after an empty probe")
	}
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("没有发现 docker") {
		t.Fatalf("the no-backend message is missing: %v", tt.Texts())
	}
	if !tt.HasText("重新探测") {
		t.Fatalf("the reprobe hint is missing: %v", tt.Texts())
	}
	if tt.HasText("名称") || tt.HasText("镜像\t") {
		t.Fatalf("the list header must not show without a backend: %v", tt.Texts())
	}
	if tb.containerPane.err != "" {
		t.Fatalf("no backend must not be an error: %q", tb.containerPane.err)
	}

	// Re-entering the pane (or refreshing) must not probe again.
	before := probes
	a.showContainer(tb)
	a.refreshContainers(tb)
	if probes != before {
		t.Fatalf("the pane probed again on its own (%d → %d)", before, probes)
	}
	if tb.containerPane.busy {
		t.Fatal("the pane stayed busy after a second refresh")
	}
}

// A5 continued: with only podman present the backend falls to podman and the
// table shows what ParseList made of the podman output.
func TestContainerPanePodmanList(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var commands []string
	run := containerFakeRun(t)
	stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		commands = append(commands, cmd)
		if tail && !strings.Contains(cmd, " logs ") {
			t.Fatalf("only a log read may set Tail, got it for %q", cmd)
		}
		return run(cmd, tail, maxBytes)
	})
	a := containerTabApp(tb)

	a.showContainer(tb)
	cp := &tb.containerPane
	if cp.busy {
		t.Fatal("busy stayed on")
	}
	if cp.backend != container.BackendPodman {
		t.Fatalf("backend = %q, want podman", cp.backend)
	}
	if len(cp.containers) != 2 || cp.containers[0].Name != "redis" || cp.containers[1].State != "exited" {
		t.Fatalf("containers = %+v", cp.containers)
	}
	if len(cp.images) != 1 || cp.images[0].RepoTag != "nginx:1.25" {
		t.Fatalf("images = %+v", cp.images)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %v (want probe once via probeFn, then ps + images)", commands)
	}
	wantList, _ := container.ListCommand(container.BackendPodman, true)
	if commands[0] != wantList {
		t.Fatalf("list command = %q, want %q", commands[0], wantList)
	}

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	for _, want := range []string{"容器 · prod", "backend: podman", "名称", "redis", "postgres:16"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the container pane: %v", want, tt.Texts())
		}
	}

	// The images tab shows the image list.
	if err := tt.Click("镜像"); err != nil {
		t.Fatalf("click 镜像: %v", err)
	}
	tt.Frame()
	if !tt.HasText("nginx:1.25") || !tt.HasText("187MB") {
		t.Fatalf("the image list is missing: %v", tt.Texts())
	}

	// Clicking a row opens its panel; the log is one more click (日志) inside it.
	tb.containerPane.tab = containerTabList
	tt.Frame()
	if err := tt.Click("redis"); err != nil {
		t.Fatalf("click redis: %v", err)
	}
	tt.Frame()
	if tt.HasText("line one") {
		t.Fatalf("the log opened without 日志 being pressed: %v", tt.Texts())
	}
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if tb.containerPane.logsName != "redis" || !strings.Contains(tb.containerPane.logs, "line one") {
		t.Fatalf("logs = %q for %q", tb.containerPane.logs, tb.containerPane.logsName)
	}
	if !tt.HasText("日志 · redis") || !tt.HasText("line two") {
		t.Fatalf("the log view is missing: %v", tt.Texts())
	}
	if tb.containerPane.busy || tb.containerPane.logsBusy {
		t.Fatal("a busy flag stayed on")
	}
}

// The filter narrows the table without re-probing.
func TestContainerFilter(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, podmanProbe(), containerFakeRun(t))
	a := containerTabApp(tb)
	a.showContainer(tb)

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	tb.containerPane.filter = "postgres"
	tt.Frame()
	if !tt.HasText("postgres:16") {
		t.Fatalf("the matching row is missing: %v", tt.Texts())
	}
	if tt.HasText("redis:7") {
		t.Fatalf("the filter did not hide the other row: %v", tt.Texts())
	}
	tb.containerPane.filter = "nope"
	tt.Frame()
	if !tt.HasText("没有匹配的容器") {
		t.Fatalf("the empty filter state is missing: %v", tt.Texts())
	}
	if !containerMatches(container.Container{Name: "Web-App", Image: "nginx:1.25"}, "web") {
		t.Fatal("the filter must be case-insensitive on the name")
	}
	if !containerMatches(container.Container{Name: "db", Image: "postgres:16"}, "") {
		t.Fatal("an empty filter keeps every row")
	}
}

// A failed probe is an error, not "no docker", and is retried on the next
// refresh (probed stays false).
func TestContainerProbeErrorIsRetried(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	probes := 0
	tb.containerPane.hooks = &containerHooks{
		probe: func(ctx context.Context, host string) (container.ProbeResult, error) {
			probes++
			return container.ProbeResult{}, context.DeadlineExceeded
		},
		run: func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
			t.Fatalf("no command may run after a failed probe: %q", command)
			return "", nil
		},
	}
	a := containerTabApp(tb)

	a.showContainer(tb)
	cp := &tb.containerPane
	if cp.busy {
		t.Fatal("busy stayed on after a failed probe")
	}
	if !strings.Contains(cp.err, "deadline exceeded") {
		t.Fatalf("err = %q", cp.err)
	}
	if cp.probed {
		t.Fatal("a failed probe must not count as probed")
	}
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if !tt.HasText("deadline exceeded") {
		t.Fatalf("the probe error is not shown: %v", tt.Texts())
	}
	a.refreshContainers(tb)
	if probes != 2 {
		t.Fatalf("probes = %d, want a retry on refresh", probes)
	}
}

// The 重新探测 button asks again after a backend was installed.
func TestContainerReprobe(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	probes := 0
	run := containerFakeRun(t)
	tb.containerPane.hooks = &containerHooks{
		probe: func(ctx context.Context, host string) (container.ProbeResult, error) {
			probes++
			if probes == 1 {
				return nothingProbe(), nil
			}
			return podmanProbe(), nil
		},
		run: func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
			return run(command, tail, maxBytes)
		},
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	if tb.containerPane.note == "" {
		t.Fatal("the first probe should have found nothing")
	}

	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.Click("重新探测"); err != nil {
		t.Fatalf("click 重新探测: %v", err)
	}
	tt.Frame()
	if tb.containerPane.note != "" || tb.containerPane.backend != container.BackendPodman {
		t.Fatalf("after reprobe: note=%q backend=%q", tb.containerPane.note, tb.containerPane.backend)
	}
	if !tt.HasText("redis") {
		t.Fatalf("the list did not appear after the reprobe: %v", tt.Texts())
	}
}

// A container name is rendered as a button labelled with the name, so the
// click target is the name and not the whole row.
func TestContainerLogCommandIsBuiltByThePackage(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var logsCmd string
	var logsTail bool
	var logsMax int64
	run := containerFakeRun(t)
	stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		if strings.Contains(cmd, " logs ") {
			logsCmd, logsTail, logsMax = cmd, tail, maxBytes
		}
		return run(cmd, tail, maxBytes)
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	a.loadContainerLogs(tb, "x'; rm -rf / #")
	want, _ := container.LogsCommand(container.BackendPodman, "x'; rm -rf / #", container.DefaultTail)
	if logsCmd != want {
		t.Fatalf("logs command = %q, want %q", logsCmd, want)
	}
	if !strings.Contains(logsCmd, `'\''`) {
		t.Fatalf("the name was not escaped: %q", logsCmd)
	}
	// B1: a log that hits the byte cap keeps its end, not its head.
	if !logsTail {
		t.Fatal("the log read must set Tail")
	}
	if logsMax != containerLogMaxBytes {
		t.Fatalf("log max_bytes = %d, want %d", logsMax, containerLogMaxBytes)
	}
}

func TestContainerLangEntries(t *testing.T) {
	for _, zh := range []string{
		"容器", "容器 · ", "镜像", "筛选", "容器名或镜像", "端口", "创建", "大小",
		"读取中…", "已发现：", "重新探测", "日志 · ", "没有日志", "没有容器", "没有镜像",
		"没有匹配的容器", "查看最近日志", "点击展开操作", "这台主机上没有发现 docker / podman / nerdctl / kubectl",
		"这台主机上有 kubectl，但容器页只支持 docker / podman / nerdctl；集群请在 K8s 页查看",
		"运行时",
		"在目标主机上安装后点『重新探测』",
		"启动", "重启", "确认", "确认执行：%s",
		"容器 exec 需要交互终端，本版本不提供（一次性命令可在终端里 docker exec，或用 ssh_exec）",
	} {
		if enCatalog[zh] == "" {
			t.Fatalf("missing English text for %q", zh)
		}
	}
}

func TestContainerNoBackendTextDistinguishesKubectl(t *testing.T) {
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	setLanguage("zh")

	empty := containerNoBackendText(nothingProbe())
	if !strings.Contains(empty, "没有发现 docker") {
		t.Fatalf("empty note = %q", empty)
	}
	kubectl := containerNoBackendText(container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendKubectl: true},
		Version:   map[container.Backend]string{},
	})
	if !strings.Contains(kubectl, "kubectl") || strings.Contains(kubectl, "没有发现") {
		t.Fatalf("kubectl note = %q", kubectl)
	}
}

// The reverse of TestContainerLangEntries: every tr("…") literal in the
// containers*.go sources (and every label the row-action menus pass to tr())
// needs an English entry, so a new string cannot ship without one (S1: "没有镜像"
// was missed by the hand-written list). Pure ASCII keys read the same in both
// languages, so they are skipped.
func TestContainerLangCoversEveryTrInSource(t *testing.T) {
	files, err := filepath.Glob("containers*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v (%v)", err, files)
	}
	keys := map[string]bool{}
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	scanned := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		scanned++
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			keys[m[1]] = true
		}
	}
	if scanned == 0 || len(keys) == 0 {
		t.Fatal("no source or no tr() literal found; the scan is broken")
	}
	// Labels reached through tr(act.label) are literals in the action menus.
	for _, menu := range [][]containerRowAction{containerRowActions(), composeRowActions(), k8sWriteActions()} {
		for _, a := range menu {
			keys[a.label] = true
		}
	}
	for _, extra := range []string{"日志", "describe"} {
		keys[extra] = true
	}
	for k := range keys {
		ascii := true
		for _, r := range k {
			if r > 0x7f {
				ascii = false
				break
			}
		}
		if ascii {
			continue
		}
		if enCatalog[k] == "" {
			t.Errorf("missing English text for tr(%q)", k)
		}
	}
}

// Images now list --no-trunc ids (sha256:...); the pane shows the familiar
// 12 character form without the algorithm prefix.
func TestShortID(t *testing.T) {
	if got := shortID("sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a"); got != "3f8a1b2c9d0e" {
		t.Fatalf("shortID(sha256) = %q", got)
	}
	if got := shortID("3f8a1b2c9d0e"); got != "3f8a1b2c9d0e" {
		t.Fatalf("shortID(short) = %q", got)
	}
	if got := shortID("abc"); got != "abc" {
		t.Fatalf("shortID(3) = %q", got)
	}
}

// #264 item 5: the 容器 mode button uses a container icon of its own, not the
// server one it shared before.
func TestContainerModeButtonUsesOwnIcon(t *testing.T) {
	if _, ok := iconSet["cube"]; !ok {
		t.Fatal("the cube icon is missing from icons.go")
	}
	src, err := os.ReadFile("terminal.go")
	if err != nil {
		t.Fatalf("read terminal.go: %v", err)
	}
	if !strings.Contains(string(src), `modeButton(c, t, "cube", tr("容器")`) {
		t.Fatal("the container modeButton must use the cube icon")
	}
}

// #264 item 1: the container pane drives start/stop/restart/rm. A click only
// asks for the in-pane confirmation; the write carries RequireApproval so the
// daemon's approval window asks too, and the list refreshes afterwards.
func TestContainerWriteButtonFlow(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	run := containerFakeRun(t)
	var wrote []string
	var approvals []bool
	stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		if strings.Contains(cmd, " ps ") {
			return "a1b2c3d4e5f6a7b8\tredis\tredis:7\tUp 5 minutes\t0.0.0.0:6379->6379/tcp\t2024-05-02 09:00:00 +0800 CST\n", nil
		}
		return run(cmd, tail, maxBytes)
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "redis\n", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()

	// The actions live in the panel a click opens under the row.
	ctExpandRow(t, tt, "redis")
	for _, label := range []string{"启动", "停止", "重启", "删除"} {
		if !tt.HasText(label) {
			t.Fatalf("the row action %q is missing: %v", label, tt.Texts())
		}
	}
	// The exec limitation is stated in the pane instead of a fake button.
	if !tt.HasText("容器 exec 需要交互终端") {
		t.Fatalf("the exec note is missing: %v", tt.Texts())
	}
	if tt.HasText("进入容器") || tt.HasText("exec 进容器") {
		t.Fatalf("there must be no fake exec button: %v", tt.Texts())
	}

	// Clicking an action only arms the confirmation.
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "restart" || p.name != "redis" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：podman restart 'redis'") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}

	// 取消 clears it and sends nothing.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("取消 left the pending action: %+v", tb.containerPane.pendingWrite())
	}
	if len(wrote) != 0 {
		t.Fatalf("取消 sent something: %v", wrote)
	}

	// 重启 → 确认 sends the command with RequireApproval and refreshes.
	before := tb.containerPane.gen
	if err := tt.Click("重启"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "podman restart 'redis'" {
		t.Fatalf("wrote = %v", wrote)
	}
	if !approvals[0] {
		t.Fatal("the GUI write must carry RequireApproval")
	}
	if tb.containerPane.pendingWrite() != nil || tb.containerPane.busy {
		t.Fatalf("after the write: pending=%+v busy=%v", tb.containerPane.pendingWrite(), tb.containerPane.busy)
	}
	if tb.containerPane.gen == before {
		t.Fatal("the list was not refreshed after the write")
	}
	if tb.containerPane.err != "" {
		t.Fatalf("err = %q", tb.containerPane.err)
	}
}

// A denied approval is shown in the pane and leaves the list alone.
func TestContainerWriteButtonDenied(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return "a1b2c3d4e5f6a7b8\tredis\tredis:7\tUp 5 minutes\t\t2024-05-02 09:00:00 +0800 CST\n", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		if command != "podman rm 'redis'" {
			t.Fatalf("command = %q", command)
		}
		if strings.Contains(command, " -f") {
			t.Fatalf("rm must not force: %q", command)
		}
		return "denied", "", context.Canceled
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tb.containerPane.setPendingWrite(&guiPendingWrite{kind: "container", action: "rm", name: "redis"})
	a.runPendingWrite(tb)

	cp := &tb.containerPane
	if cp.busy {
		t.Fatal("busy stayed on after a denied write")
	}
	if !strings.Contains(cp.err, "context canceled") {
		t.Fatalf("err = %q", cp.err)
	}
}

// The four row actions are exactly internal/container's WriteActions.
func TestContainerRowActionsMatchWriteActions(t *testing.T) {
	got := containerRowActions()
	if len(got) != len(container.WriteActions) {
		t.Fatalf("row actions = %v", got)
	}
	for i, a := range container.WriteActions {
		if got[i].action != a {
			t.Fatalf("row action %d = %q, want %q", i, got[i].action, a)
		}
	}
}
