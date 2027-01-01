package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// kubectlOnlyProbe is a host with kubectl and no docker/podman.
func kubectlOnlyProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendKubectl: true},
		Version:   map[container.Backend]string{},
	}
}

func dockerProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendDocker: true},
		Version:   map[container.Backend]string{},
	}
}

const guiComposeLSFixture = "NAME   STATUS      CONFIG FILES\nweb    running(2)  /srv/web/compose.yaml\nblog   exited(1)   /srv/blog/docker-compose.yml\n"

// openRowInTable opens a list row by clicking its label, the way a user does:
// a row is a list entry only, and its buttons live in the panel it opens under
// itself.
func openRowInTable(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("open row %q: %v (texts: %v)", label, err, tt.Texts())
	}
	tt.Frame()
}

// countRowLabels counts the labels showing exactly s: one open row means one
// copy of its action labels.
func countRowLabels(tt *ui.Tester, s string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == s {
			n++
		}
	}
	return n
}

// The confirmation strip's command is a pure function, so the exact argv for
// every kind can be pinned without a window or a daemon.
func TestGuiPendingCommand(t *testing.T) {
	cases := []struct {
		name string
		p    *guiPendingWrite
		want string
	}{
		{"container restart", &guiPendingWrite{kind: "container", action: "restart", name: "web"}, "docker restart 'web'"},
		{"container rm", &guiPendingWrite{kind: "container", action: "rm", name: "db"}, "docker rm 'db'"},
		{"compose down", &guiPendingWrite{kind: "compose", action: "down", name: "web"},
			"docker compose -p 'web' down 2>/dev/null || docker-compose -p 'web' down"},
		{"compose up with dir", &guiPendingWrite{kind: "compose", action: "up", name: "web", dir: "/srv/web"},
			"cd '/srv/web' && docker compose -p 'web' up -d 2>/dev/null || docker-compose -p 'web' up -d"},
		{"k8s scale", &guiPendingWrite{kind: "k8s", action: "scale", resource: "deployments", name: "web", ns: "prod", replicas: "3"},
			"kubectl scale deployments/web --replicas=3 -n 'prod'"},
		{"k8s rollout restart", &guiPendingWrite{kind: "k8s", action: "rollout_restart", resource: "deployments", name: "web", ns: "prod", kube: "/root/.kube/config"},
			"kubectl rollout restart deployments/web -n 'prod' --kubeconfig '/root/.kube/config'"},
		{"k8s delete", &guiPendingWrite{kind: "k8s", action: "delete", resource: "pods", name: "web-1"},
			"kubectl delete pods/web-1"},
	}
	for _, tc := range cases {
		got, err := guiPendingCommand(container.BackendDocker, tc.p)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	bad := []*guiPendingWrite{
		nil,
		{kind: "compose", action: "up", name: "web"},                                           // up needs dir
		{kind: "compose", action: "down", name: "web;id"},                                      // bad project
		{kind: "k8s", action: "scale", resource: "deployments", name: "web", replicas: "many"}, // bad replicas
		{kind: "k8s", action: "delete", resource: "namespaces", name: "prod"},                  // not deletable
		{kind: "k8s", action: "scale", resource: "pods", name: "web", replicas: "1"},           // not scalable
		{kind: "nope"},
	}
	for i, p := range bad {
		if _, err := guiPendingCommand(container.BackendDocker, p); err == nil {
			t.Errorf("bad case %d (%+v) must be refused", i, p)
		}
	}
}

// The tab bar carries the two new tabs and switching keeps the pane.
func TestContainerTabBarHasComposeAndK8s(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.Contains(cmd, " ps "):
			return "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n", nil
		case strings.Contains(cmd, " images "):
			return "sha256:abc\tnginx:1.25\t187MB\n", nil
		case strings.HasPrefix(cmd, "docker compose ls"):
			return guiComposeLSFixture, nil
		}
		return "", nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	for _, label := range []string{"Compose", "K8s"} {
		if !tt.HasText(label) {
			t.Fatalf("the %s tab is missing: %v", label, tt.Texts())
		}
	}
	// Compose tab: the project list from compose ls.
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	if tb.containerPane.tab != containerTabCompose {
		t.Fatalf("tab = %v", tb.containerPane.tab)
	}
	for _, want := range []string{"web", "blog", "项目目录"} {
		if !tt.HasText(want) {
			t.Fatalf("compose tab misses %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("没有发现 docker") {
		t.Fatalf("a host with docker must not show the empty state: %v", tt.Texts())
	}
	// K8s tab (no kubectl in the probe): the note, no list, no request.
	if err := tt.Click("K8s"); err != nil {
		t.Fatalf("click K8s: %v", err)
	}
	tt.Frame()
	if tb.containerPane.tab != containerTabK8s {
		t.Fatalf("tab = %v", tb.containerPane.tab)
	}
	if !tt.HasText("没有发现 kubectl") {
		t.Fatalf("the k8s empty state is missing: %v", tt.Texts())
	}
}

func TestComposeTabReadsAndWrites(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var runCmds []string
	var wrote []string
	var approvals []bool
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		runCmds = append(runCmds, cmd)
		switch {
		case strings.HasPrefix(cmd, "docker compose ls"):
			return guiComposeLSFixture, nil
		case strings.Contains(cmd, "compose") && strings.Contains(cmd, " ps "):
			return "NAME    STATUS\nweb-1   Up\n", nil
		case strings.Contains(cmd, "compose") && strings.Contains(cmd, " logs "):
			return "compose log line\n", nil
		case strings.Contains(cmd, " images "):
			return "sha256:abc\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " ps "):
			return "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n", nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	// The project list is a list of entries: the buttons live in the panel under
	// the project's own row, so the row is opened first.
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	ex := tb.containerPane.extraState()
	if len(container.ParseComposeProjects(ex.composeOut)) != 2 {
		t.Fatalf("compose ls output = %q", ex.composeOut)
	}
	if _, ok := tt.Find("ps"); ok {
		t.Fatalf("a collapsed compose row must not show its actions: %v", tt.Texts())
	}

	// A project's own directory is set before up is armed.
	ex.composeDir = "/srv/web"
	openRowInTable(t, tt, "web")

	// ps is read-only: the output lands in the panel under the row, no write.
	if err := tt.Click("ps"); err != nil {
		t.Fatalf("click ps: %v", err)
	}
	tt.Frame()
	if ex.composeDetailFor != "web · ps" || !strings.Contains(ex.composeDetail, "web-1") {
		t.Fatalf("ps detail = %q for %q", ex.composeDetail, ex.composeDetailFor)
	}
	if !tt.HasText("web-1   Up") {
		t.Fatalf("ps output not rendered: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("a read must not write: %v", wrote)
	}
	// logs is read-only too.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if !strings.Contains(ex.composeDetail, "compose log line") {
		t.Fatalf("logs detail = %q (for %q)", ex.composeDetail, ex.composeDetailFor)
	}
	if len(wrote) != 0 {
		t.Fatalf("logs must not write: %v", wrote)
	}

	// down arms the strip and sends nothing until 确认.
	if err := tt.Click("down"); err != nil {
		t.Fatalf("click down: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.kind != "compose" || p.action != "down" || p.name != "web" || p.dir != "/srv/web" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：cd '/srv/web' && docker compose -p 'web' down") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}
	// 取消 clears it.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("取消 left the pending action: %+v", tb.containerPane.pendingWrite())
	}
	// up -d → 确认 sends it with RequireApproval and re-reads compose ls.
	if err := tt.Click("up -d"); err != nil {
		t.Fatalf("click up -d: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || !strings.Contains(wrote[0], "compose -p 'web' up -d") {
		t.Fatalf("wrote = %v", wrote)
	}
	if !approvals[0] {
		t.Fatal("the compose write must carry RequireApproval")
	}
	if !strings.HasPrefix(wrote[0], "cd '/srv/web' && ") {
		t.Fatalf("up must run in the project directory: %q", wrote[0])
	}
	lsCount := 0
	for _, c := range runCmds {
		if strings.HasPrefix(c, "docker compose ls") {
			lsCount++
		}
	}
	if lsCount < 2 {
		t.Fatalf("compose ls was not re-read after the write: %v", runCmds)
	}
}

// up without a directory is refused in the strip (pure command builder), not
// sent.
func TestComposeUpWithoutDirIsRefused(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.HasPrefix(cmd, "docker compose ls"):
			return guiComposeLSFixture, nil
		case strings.Contains(cmd, " images "):
			return "sha256:abc\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " ps "):
			return "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n", nil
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
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.Click("Compose"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tb.containerPane.extraState().composeDir = ""
	tt.Frame()
	openRowInTable(t, tt, "web")
	if err := tt.Click("up -d"); err != nil {
		t.Fatalf("click up -d: %v", err)
	}
	tt.Frame()
	if !tt.HasText("needs the project directory") {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}
	if tt.HasText("确认执行：") {
		t.Fatalf("no confirm strip may show for a refused command: %v", tt.Texts())
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("a command that cannot be built must not arm the strip: %+v", tb.containerPane.pendingWrite())
	}
	if len(wrote) != 0 {
		t.Fatalf("wrote = %v", wrote)
	}
	// S1 (review follow-up): once the directory is filled in, the same click
	// arms the strip (nothing is stuck).
	tb.containerPane.extraState().composeDir = "/srv/web"
	tt.Frame()
	if err := tt.Click("up -d"); err != nil {
		t.Fatalf("click up -d (with dir): %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatal("with a directory the click must arm the confirmation")
	}
	if !tt.HasText("确认执行：cd '/srv/web' && docker compose -p 'web' up -d") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("still nothing may be written before 确认: %v", wrote)
	}
}

func TestComposeTabEmptyStates(t *testing.T) {
	// docker found, but neither `docker compose` nor `docker-compose`.
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.HasPrefix(cmd, "docker compose ls"):
			return "", errors.New("exit 127: docker: 'compose' is not a docker command")
		case strings.Contains(cmd, " images "):
			return "sha256:abc\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " ps "):
			return "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n", nil
		}
		return "", nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.Click("Compose"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("没有发现 docker compose") {
		t.Fatalf("the compose empty state is missing: %v", tt.Texts())
	}
	if tt.HasText("项目目录") {
		t.Fatalf("the empty state must not show the project controls: %v", tt.Texts())
	}

	// No docker/podman at all.
	tb2 := &terminalTab{id: 2, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb2, nothingProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		t.Fatalf("no command may run without a backend: %q", cmd)
		return "", nil
	})
	a2 := containerTabApp(tb2)
	a2.showContainer(tb2)
	tt2 := ui.NewTester(a2.view, 1000, 700)
	tt2.Frame()
	if err := tt2.Click("Compose"); err != nil {
		t.Fatal(err)
	}
	tt2.Frame()
	if !tt2.HasText("没有 docker / podman") {
		t.Fatalf("the no-backend compose note is missing: %v", tt2.Texts())
	}
}

// The K8s tab reads kubectl get, runs logs/describe read-only and arms the
// three changing verbs behind the same confirmation strip.
func TestK8sTabListsReadsAndWrites(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var runCmds []string
	var wrote []string
	var approvals []bool
	stubContainerHooks(tb, kubectlOnlyProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		runCmds = append(runCmds, cmd)
		switch {
		case strings.HasPrefix(cmd, "kubectl get pods"):
			return "NAME    READY   STATUS\nweb-1   1/1     Running\n", nil
		case strings.HasPrefix(cmd, "kubectl get deployments"):
			return "NAME   READY   UP-TO-DATE\nweb    2/2     2\n", nil
		case strings.HasPrefix(cmd, "kubectl describe"):
			return "Name: web-1\nNamespace: default\n", nil
		case strings.HasPrefix(cmd, "kubectl logs"):
			return "pod log line\n", nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.Click("K8s"); err != nil {
		t.Fatalf("click K8s: %v", err)
	}
	tt.Frame()
	ex := tb.containerPane.extraState()
	if ex.k8sResource != "pods" {
		t.Fatalf("default resource = %q", ex.k8sResource)
	}
	if !tt.HasText("web-1") {
		t.Fatalf("the pod list is missing: %v", tt.Texts())
	}
	// No -A surprise: the default list is `kubectl get pods -A`.
	if len(runCmds) == 0 || runCmds[len(runCmds)-1] != "kubectl get pods -A" {
		t.Fatalf("run commands = %v", runCmds)
	}

	// describe is read-only and needs the object name: the row opens first,
	// and its panel carries the action for that row's own object.
	openRowInTable(t, tt, "web-1")
	if err := tt.Click("describe"); err != nil {
		t.Fatalf("click describe: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Name: web-1") {
		t.Fatalf("describe output missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("describe must not write: %v", wrote)
	}
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if !tt.HasText("pod log line") {
		t.Fatalf("logs output missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("logs must not write: %v", wrote)
	}

	// Switch to deployments; the kubeconfig path travels with the command.
	ex.k8sKubeconfig = "/root/.kube/config"
	if err := tt.Click("deployments"); err != nil {
		t.Fatalf("click deployments: %v", err)
	}
	tt.Frame()
	if ex.k8sResource != "deployments" {
		t.Fatalf("resource = %q", ex.k8sResource)
	}
	if !strings.HasSuffix(runCmds[len(runCmds)-1], "--kubeconfig '/root/.kube/config'") {
		t.Fatalf("the kubeconfig path did not reach the command: %q", runCmds[len(runCmds)-1])
	}

	// scale arms the strip with the replicas input; 确认 sends it with
	// RequireApproval. The deployments row opens first, as every row does, and
	// 扩缩容 opens its input under the row: 确定 arms the command it holds.
	ex.k8sReplicas = "3"
	tt.Frame()
	openRowInTable(t, tt, "web")
	if err := tt.Click("扩缩容"); err != nil {
		t.Fatalf("click 扩缩容: %v", err)
	}
	tt.Frame()
	if p := tb.containerPane.pendingWrite(); p != nil {
		t.Fatalf("扩缩容 armed the strip before 确定: %+v", p)
	}
	if err := tt.Click("确定"); err != nil {
		t.Fatalf("click 确定: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.kind != "k8s" || p.action != "scale" || p.resource != "deployments" || p.name != "web" || p.replicas != "3" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：kubectl scale deployments/web --replicas=3 --kubeconfig '/root/.kube/config'") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || !strings.HasPrefix(wrote[0], "kubectl scale deployments/web --replicas=3") {
		t.Fatalf("wrote = %v", wrote)
	}
	if !approvals[0] {
		t.Fatal("the k8s write must carry RequireApproval")
	}
	getCount := 0
	for _, c := range runCmds {
		if strings.HasPrefix(c, "kubectl get deployments") {
			getCount++
		}
	}
	if getCount < 2 {
		t.Fatalf("the list was not re-read after the write: %v", runCmds)
	}

	// delete and rollout restart arm the strip; 取消 drops them.
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if p := tb.containerPane.pendingWrite(); p == nil || p.action != "delete" || p.resource != "deployments" {
		t.Fatalf("pending = %+v", p)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("取消 left the pending action: %+v", tb.containerPane.pendingWrite())
	}
	if err := tt.Click("滚动重启"); err != nil {
		t.Fatalf("click 滚动重启: %v", err)
	}
	tt.Frame()
	if p := tb.containerPane.pendingWrite(); p == nil || p.action != "rollout_restart" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：kubectl rollout restart deployments/web") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 1 {
		t.Fatalf("只 确认 才发过一条: %v", wrote)
	}
}

// A kubectl that fails (missing binary, bad kubeconfig) lands in the error
// line; nothing panics and no button invents data.
func TestK8sTabErrorIsShown(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, kubectlOnlyProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return "", errors.New("exit 127: kubectl: command not found")
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.Click("K8s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("kubectl: command not found") {
		t.Fatalf("the kubectl error is not shown: %v", tt.Texts())
	}
	if tb.containerPane.extraState().k8sBusy {
		t.Fatal("busy stayed on after a failed read")
	}
}

// S2 (review follow-up): an armed confirmation belongs to the tab that armed
// it; switching tabs drops it so the strip cannot act on another view.
func TestTabSwitchClearsPending(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.HasPrefix(cmd, "docker compose ls"):
			return guiComposeLSFixture, nil
		case strings.Contains(cmd, " images "):
			return "sha256:abc\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " ps "):
			return "3f8a1b2c9d0e\tweb-app\tnginx:1.25\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n", nil
		}
		return "", nil
	})
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		t.Fatalf("nothing may be written after the confirmation was dropped: %q", command)
		return "", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1000, 700)
	ctExpandRow(t, tt, "web-app")
	if err := tt.Click("重启"); err != nil {
		t.Fatalf("click 重启: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() == nil {
		t.Fatal("expected an armed confirmation")
	}
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("switching tabs kept the confirmation: %+v", tb.containerPane.pendingWrite())
	}
	if tt.HasText("确认执行：") {
		t.Fatalf("the confirm strip survived the tab switch: %v", tt.Texts())
	}
}

// S3 (review follow-up): a probe that answers while the user is already on the
// K8s (or Compose) tab fills that tab straight away instead of leaving the
// "no kubectl" note until a manual refresh.
func TestProbeCompletionRefreshesCurrentTab(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var cmds []string
	stubContainerHooks(tb, kubectlOnlyProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		cmds = append(cmds, cmd)
		return "NAME    READY   STATUS\nweb-1   1/1     Running\n", nil
	})
	a := containerTabApp(tb)
	tb.containerPane.open = true
	tb.containerPane.tab = containerTabK8s
	tb.containerPane.probed = false
	a.refreshContainers(tb)

	ex := tb.containerPane.extraState()
	if ex.k8sNote != "" {
		t.Fatalf("the k8s note must be cleared once the probe found kubectl: %q", ex.k8sNote)
	}
	if !strings.Contains(ex.k8sOut, "web-1") {
		t.Fatalf("the k8s list was not read after the probe: %q (cmds=%v)", ex.k8sOut, cmds)
	}
	if len(cmds) == 0 || cmds[0] != "kubectl get pods -A" {
		t.Fatalf("cmds = %v", cmds)
	}
}
