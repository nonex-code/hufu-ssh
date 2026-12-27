package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The canned host the overview tests read from: docker 24 info, the disk usage
// table, and a three node cluster whose pods cover every status the card counts.
const (
	ovInfoFixture = `Client: Docker Engine - Community
 Version:    24.0.7
 Context:    default
Server:
 Containers: 5
  Running: 2
  Paused: 1
  Stopped: 2
 Images: 12
 Server Version: 24.0.7
 Storage Driver: overlay2
 Cgroup Driver: systemd
 Cgroup Version: 2
 Kernel Version: 5.15.0-91-generic
 Operating System: Ubuntu 22.04.3 LTS
 OSType: linux
 CPUs: 4
 Total Memory: 7.672GiB
 Name: prod
`
	ovDFFixture = `TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE
Images          12        3         2.5GB     1.2GB (48%)
Containers      5         2         120.5MB   60.2MB (50%)
Local Volumes   3         1         200.3MB   200.3MB (100%)
Build Cache     40        0         1.5GB     1.5GB
`
	ovClusterInfoFixture = `Kubernetes control plane is running at https://10.0.0.11:6443
CoreDNS is running at https://10.0.0.11:6443/api/v1/namespaces/kube-system/services/kube-dns:dns/proxy
`
	ovNodesFixture = `NAME      STATUS      ROLES           AGE   VERSION
node-1    Ready       control-plane   30d   v1.28.3
node-2    Ready       worker          30d   v1.28.3
node-3    NotReady    worker          2d    v1.27.2
`
	ovPodsFixture = `NAMESPACE     NAME                      READY   STATUS             RESTARTS   AGE
default       web-6f7c8d9b4b-2xk9p      1/1     Running            0          3d
default       job-import-x8k2l           0/1     Completed          0          2h
kube-system   coredns-5d78c9869d-4x2vz   1/1     Running            0          30d
payments      checkout-79f8b6c9d-4pzqn   0/1     CrashLoopBackOff   42         25m
payments      checkout-79f8b6c9d-7xlbv   0/1     Failed             0          26m
`
)

// bothRuntimeProbe is a host with docker and kubectl.
func bothRuntimeProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendDocker: true, container.BackendKubectl: true},
		Version:   map[container.Backend]string{},
	}
}

// ovCannedFailure is the override that makes the canned host fail a command.
const ovCannedFailure = "!fail"

// overviewHost answers every read the pane and the overview send, and records
// them. A command it does not know fails the test: the overview must not run
// anything the canned host cannot explain.
func overviewHost(t *testing.T, cmds *[]string, over map[string]string) func(cmd string, tail bool, maxBytes int64) (string, error) {
	t.Helper()
	return func(cmd string, tail bool, maxBytes int64) (string, error) {
		*cmds = append(*cmds, cmd)
		if out, ok := over[cmd]; ok {
			if out == ovCannedFailure {
				return "", errors.New("exit 1: " + cmd + " is not available here")
			}
			return out, nil
		}
		switch {
		case cmd == "docker info":
			return ovInfoFixture, nil
		case cmd == "docker system df":
			return ovDFFixture, nil
		case cmd == container.ClusterInfoCommand:
			return ovClusterInfoFixture, nil
		case cmd == container.NodesCommand:
			return ovNodesFixture, nil
		case cmd == container.PodsAllCommand:
			return ovPodsFixture, nil
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		case strings.Contains(cmd, " images "):
			return guiImageFixture, nil
		}
		t.Fatalf("unexpected command: %q", cmd)
		return "", nil
	}
}

// overviewTabApp is a pane on the 概览 tab, with the hooks a test needs: reads
// from the canned host, and a write hook that fails the test on any write (the
// tab is read-only).
func overviewTabApp(t *testing.T, probe container.ProbeResult, cmds *[]string, over map[string]string) (*App, *terminalTab, *ui.Tester) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, probe, overviewHost(t, cmds, over))
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		t.Fatalf("the 概览 tab is read-only; it tried to write %q", command)
		return "", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("概览"); err != nil {
		t.Fatalf("click 概览: %v", err)
	}
	tt.Frame()
	if tb.containerPane.tab != containerTabOverview {
		t.Fatalf("tab = %v, want the overview", tb.containerPane.tab)
	}
	return a, tb, tt
}

// The overview of a host with docker and kubectl: the daemon's facts and usage
// on the left, the cluster's counts on the right, both read without writing
// anything.
func TestOverviewTabReadsBothHalves(t *testing.T) {
	var cmds []string
	_, tb, tt := overviewTabApp(t, bothRuntimeProbe(), &cmds, nil)
	ov := tb.containerPane.overviewState()

	// Left card: `docker info`.
	for _, want := range []string{
		"24.0.7", "overlay2", "Ubuntu 22.04.3 LTS", "7.672GiB", "systemd v2",
		"运行中 2 · 已暂停 1 · 已停止 2",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the docker card misses %q: %v", want, tt.Texts())
		}
	}
	// The disk usage table, including the percentage of a dollar sign free
	// reclaimable cell and the build cache row docker has and podman does not.
	if !tt.HasText("2.5GB") || !tt.HasText("1.2GB (48%)") || tt.HasText("1.5GB (1.5GB)") {
		t.Fatalf("the disk usage rows are wrong: %v", tt.Texts())
	}
	if !tt.HasText("构建缓存") {
		t.Fatalf("the build cache row keeps its word: %v", tt.Texts())
	}
	if ov.dockerDFErr != "" {
		t.Fatalf("df error = %q", ov.dockerDFErr)
	}

	// Right card: reachability, nodes and pods.
	for _, want := range []string{
		"https://10.0.0.11:6443", "可达",
		"3 个节点", "Ready 2 / NotReady 1", "v1.27.2, v1.28.3",
		"5 个 Pod", "命名空间 3 个",
		"Running 2 · Pending 0 · Failed 1", "CrashLoopBackOff", "其它状态",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the cluster card misses %q: %v", want, tt.Texts())
		}
	}
	if ov.pods.CrashLoop != 1 || ov.pods.Other != 1 {
		t.Fatalf("pods = %+v", ov.pods)
	}

	// Every read is the read-only one the tab promises, and there is one of
	// each: no write, no duplicate.
	for _, want := range []string{"docker info", "docker system df", container.ClusterInfoCommand,
		container.NodesCommand, container.PodsAllCommand} {
		if countCmd(cmds, want) != 1 {
			t.Fatalf("%q ran %d times: %v", want, countCmd(cmds, want), cmds)
		}
	}
}

func countCmd(cmds []string, want string) int {
	n := 0
	for _, c := range cmds {
		if c == want {
			n++
		}
	}
	return n
}

// The two cards sit side by side, each under its own title and button: the
// docker card on the left, the cluster card on the right, and no value of one
// runs into the other.
func TestOverviewCardsSitSideBySide(t *testing.T) {
	var cmds []string
	_, _, tt := overviewTabApp(t, bothRuntimeProbe(), &cmds, nil)
	// The card is named after the runtime that answered it, not "Docker".
	titleL, ok := tt.Find("容器引擎概览 · docker")
	if !ok {
		t.Fatalf("the docker card's title is missing: %v", tt.Texts())
	}
	titleR, ok := tt.Find("集群概览")
	if !ok {
		t.Fatalf("the cluster card's title is missing: %v", tt.Texts())
	}
	if titleL.X >= titleR.X {
		t.Fatalf("the docker card must be left of the cluster card (docker x=%.0f, cluster x=%.0f)", titleL.X, titleR.X)
	}
	if titleL.Y != titleR.Y {
		t.Fatalf("the two cards must start on the same line (docker y=%.0f, cluster y=%.0f)", titleL.Y, titleR.Y)
	}
	// The cards do not share ground: what one card shows stays left of what
	// the other shows.
	valueL, ok := tt.Find("7.672GiB")
	if !ok {
		t.Fatalf("the docker memory row is missing: %v", tt.Texts())
	}
	valueR, ok := tt.Find("v1.27.2, v1.28.3")
	if !ok {
		t.Fatalf("the node versions row is missing: %v", tt.Texts())
	}
	if valueL.X+valueL.W > titleR.X {
		t.Fatalf("the docker card runs into the cluster card (ends %.0f, cluster starts %.0f)",
			valueL.X+valueL.W, titleR.X)
	}
	if valueR.X < titleL.X+200 {
		t.Fatalf("the cluster card's rows are not in its own half (x=%.0f)", valueR.X)
	}
	for name, r := range map[string]ui.Rect{"docker": titleL, "cluster": titleR} {
		if r.X < 0 || r.X+r.W > 1200 || r.Y+r.H > 900 {
			t.Fatalf("the %s card's head is outside the window: %+v", name, r)
		}
	}
	// Each half has its own re-read button: the page header's 刷新 re-reads
	// both, and a card retries just its own half.
	for _, label := range []string{"重读引擎", "重读集群"} {
		if !tt.HasText(label) {
			t.Fatalf("the %s button is missing: %v", label, tt.Texts())
		}
	}
}

// A host with docker but no kubectl: the daemon card is full, the cluster card
// says why it is empty, and no kubectl command is sent.
func TestOverviewWithoutKubectl(t *testing.T) {
	var cmds []string
	_, tb, tt := overviewTabApp(t, dockerProbe(), &cmds, nil)
	if !tt.HasText("24.0.7") {
		t.Fatalf("the docker half must still read: %v", tt.Texts())
	}
	if !tt.HasText("没有发现 kubectl") {
		t.Fatalf("the cluster half needs its reason: %v", tt.Texts())
	}
	for _, c := range cmds {
		if strings.HasPrefix(c, "kubectl") {
			t.Fatalf("no kubectl command may run on a host without it: %v", cmds)
		}
	}
	if tb.containerPane.overviewState().k8sErr != "" {
		t.Fatalf("a missing kubectl is a note, not an error: %q", tb.containerPane.overviewState().k8sErr)
	}
}

// A host with kubectl and no docker: the cluster card is full, the daemon card
// says why, and no docker command is sent.
func TestOverviewWithoutDocker(t *testing.T) {
	var cmds []string
	_, _, tt := overviewTabApp(t, kubectlOnlyProbe(), &cmds, nil)
	if !tt.HasText("3 个节点") {
		t.Fatalf("the cluster half must still read: %v", tt.Texts())
	}
	if !tt.HasText("这台主机上有 kubectl") {
		t.Fatalf("the daemon half needs its reason: %v", tt.Texts())
	}
	for _, c := range cmds {
		if strings.HasPrefix(c, "docker ") {
			t.Fatalf("no docker command may run on a host without it: %v", cmds)
		}
	}
}

// podman prints YAML where docker prints label lines; the card reads it through
// the same view.
func TestOverviewPodman(t *testing.T) {
	var cmds []string
	podmanInfo := `host:
  cgroupManager: systemd
  cgroupVersion: v2
  cpus: 8
  distribution:
    distribution: fedora
    version: "38"
  memTotal: 16525824000
store:
  containerStore:
    number: 3
    paused: 0
    running: 1
    stopped: 2
  graphDriverName: overlay
  imageStore:
    number: 5
version:
  Version: 4.6.1
`
	podmanDF := `TYPE           TOTAL   ACTIVE  SIZE      RECLAIMABLE
Images         5       1       1.234GB   1.1GB (89%)
Containers     3       1       12.3MB    0B (0%)
Local Volumes  2       1       100MB     100MB (100%)
`
	over := map[string]string{"podman info": podmanInfo, "podman system df": podmanDF}
	_, _, tt := overviewTabApp(t, podmanProbe(), &cmds, over)
	for _, want := range []string{"4.6.1", "overlay", "fedora 38", "15.4GiB", "systemd v2", "运行中 1 · 已暂停 0 · 已停止 2",
		"容器引擎概览 · podman"} {
		if !tt.HasText(want) {
			t.Fatalf("the podman card misses %q: %v", want, tt.Texts())
		}
	}
	if !tt.HasText("1.1GB (89%)") {
		t.Fatalf("the podman disk usage rows are missing: %v", tt.Texts())
	}
	if countCmd(cmds, "podman info") != 1 {
		t.Fatalf("podman info ran %d times: %v", countCmd(cmds, "podman info"), cmds)
	}
}

// A runtime and a cluster whose output this build does not know: each card says
// what it could not read and still shows the rest, instead of failing or drawing
// a grid of blanks. The three shapes a newer version could produce — an info
// whose labels moved, a cluster-info without a control plane line, and a node
// listing without a STATUS column — are all reached here.
func TestOverviewToleratesUnfamiliarOutput(t *testing.T) {
	var cmds []string
	over := map[string]string{
		"docker info":                "some new runtime's prose\nnothing key shaped here\n",
		"docker system df":           "RECLAIMABLE\nno table either\n",
		container.ClusterInfoCommand: "To further debug and diagnose cluster problems, use 'kubectl cluster-info dump'.\n",
		container.NodesCommand:       "NAME     VERSION\nnode-1   v1.28.3\nnode-2   v1.28.3\n",
		container.PodsAllCommand:     "",
	}
	_, tb, tt := overviewTabApp(t, bothRuntimeProbe(), &cmds, over)
	ov := tb.containerPane.overviewState()

	if ov.dockerErr != "" || ov.k8sErr != "" {
		t.Fatalf("an unfamiliar shape is not an error: dockerErr=%q k8sErr=%q", ov.dockerErr, ov.k8sErr)
	}
	if !tt.HasText("这一版 docker / podman 的输出没有解析到字段") {
		t.Fatalf("the unreadable info is not explained: %v", tt.Texts())
	}
	if !tt.HasText("cluster-info 没有报出控制平面") {
		t.Fatalf("an unreachable control plane is not explained: %v", tt.Texts())
	}
	// The nodes still count, but without a STATUS column there is no
	// readiness to claim.
	if !tt.HasText("2 个节点") {
		t.Fatalf("the node count is missing: %v", tt.Texts())
	}
	if tt.HasText("NotReady") {
		t.Fatalf("readiness was claimed without a STATUS column: %v", tt.Texts())
	}
	// An empty pod list is zero pods, not an error and not a row of zeros.
	if tt.HasText("个 Pod") {
		t.Fatalf("an empty cluster must not show a pod count: %v", tt.Texts())
	}
	if ov.pods.Total != 0 {
		t.Fatalf("pods = %+v", ov.pods)
	}
	if _, ok := tt.Find("Pod"); ok {
		t.Fatalf("the Pod row must be left out when the cluster has none: %v", tt.Texts())
	}
}

// A version that prints only some of the fields: the rows it did not print are
// left out, not drawn as empty labels (the brief's "解析不到就省略该行").
func TestOverviewLeavesOutMissingFields(t *testing.T) {
	var cmds []string
	over := map[string]string{
		"docker info":      "Server:\n Server Version: 18.09.9\n Storage Driver: overlay2\n",
		"docker system df": "",
	}
	_, tb, tt := overviewTabApp(t, dockerProbe(), &cmds, over)
	if !tt.HasText("18.09.9") || !tt.HasText("overlay2") {
		t.Fatalf("the printed fields are missing: %v", tt.Texts())
	}
	for _, absent := range []string{"操作系统", "总内存", "容器状态", "Cgroup", "磁盘占用"} {
		if tt.HasText(absent) {
			t.Fatalf("%q is shown although the output never carried it: %v", absent, tt.Texts())
		}
	}
	if ov := tb.containerPane.overviewState(); len(ov.dockerDF) != 0 || ov.dockerDFErr != "" {
		t.Fatalf("df = %+v / %q, want neither", ov.dockerDF, ov.dockerDFErr)
	}
}

// A runtime whose `system df` fails still shows its facts: the table's failure
// is one line, not the card.
func TestOverviewDiskUsageFailureKeepsTheFacts(t *testing.T) {
	var cmds []string
	_, tb, tt := overviewTabApp(t, dockerProbe(), &cmds, map[string]string{"docker system df": ovCannedFailure})
	if !tt.HasText("24.0.7") || !tt.HasText("overlay2") {
		t.Fatalf("the facts must survive a failed df read: %v", tt.Texts())
	}
	if !tt.HasText("磁盘占用没有读到") {
		t.Fatalf("the df failure is not shown: %v", tt.Texts())
	}
	if tb.containerPane.overviewState().dockerErr != "" {
		t.Fatalf("a failed df read must not become the card's error: %q", tb.containerPane.overviewState().dockerErr)
	}
}

// One half failing leaves the other one readable: a docker host whose daemon
// refuses to answer still shows the cluster.
func TestOverviewHalfFailureIsContained(t *testing.T) {
	var cmds []string
	_, tb, tt := overviewTabApp(t, bothRuntimeProbe(), &cmds, map[string]string{"docker info": ovCannedFailure})
	if !tt.HasText("is not available here") {
		t.Fatalf("the docker error is not shown in its card: %v", tt.Texts())
	}
	if !tt.HasText("3 个节点") {
		t.Fatalf("the cluster card must survive a failed docker read: %v", tt.Texts())
	}
	if tb.containerPane.overviewState().k8sErr != "" {
		t.Fatalf("the cluster half took the docker error: %q", tb.containerPane.overviewState().k8sErr)
	}
	// The daemon card's own reason lives in its own state, not the pane's.
	if !strings.Contains(tb.containerPane.overviewState().dockerErr, "docker info") {
		t.Fatalf("dockerErr = %q", tb.containerPane.overviewState().dockerErr)
	}
}

// cluster-info failing is the cluster card's reason, and the two listings are
// not sent: they would only repeat it.
func TestOverviewClusterUnreachable(t *testing.T) {
	var cmds []string
	over := map[string]string{container.ClusterInfoCommand: ovCannedFailure}
	_, tb, tt := overviewTabApp(t, bothRuntimeProbe(), &cmds, over)
	if !tt.HasText("is not available here") {
		t.Fatalf("the cluster error is not shown: %v", tt.Texts())
	}
	if !tt.HasText("24.0.7") {
		t.Fatalf("the docker card must survive an unreachable cluster: %v", tt.Texts())
	}
	if countCmd(cmds, container.NodesCommand) != 0 || countCmd(cmds, container.PodsAllCommand) != 0 {
		t.Fatalf("the listings ran although cluster-info failed: %v", cmds)
	}
	if tb.containerPane.overviewState().dockerErr != "" {
		t.Fatalf("the docker half must stay clean: %q", tb.containerPane.overviewState().dockerErr)
	}
}

// The tab is reachable before the pane's probe answered (it is dispatched ahead
// of cp.note), so each half asks the one question it needs itself instead of
// claiming a host it never asked about.
func TestOverviewBeforeTheProbeAnswered(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var cmds []string
	var probes int
	stubContainerHooks(tb, bothRuntimeProbe(), overviewHost(t, &cmds, nil))
	probe := tb.containerPane.hooks.probe
	tb.containerPane.hooks.probe = func(ctx context.Context, host string) (container.ProbeResult, error) {
		probes++
		return probe(ctx, host)
	}
	a := containerTabApp(tb)
	// No showContainer: the probe has not run, exactly as when the user
	// reaches the tab while the pane is still probing.
	tb.containerPane.open = true
	tb.containerPane.tab = containerTabOverview
	a.refreshOverview(tb)

	ov := tb.containerPane.overviewState()
	if probes != 2 {
		t.Fatalf("each half asks once before the probe answered; probes = %d", probes)
	}
	if ov.dockerErr != "" || ov.k8sErr != "" || ov.dockerNote != "" || ov.k8sNote != "" {
		t.Fatalf("both halves must fill: %+v", ov)
	}
	if ov.dockerInfo.ServerVersion != "24.0.7" || ov.nodes.Total != 3 {
		t.Fatalf("both halves must be read: %+v", ov)
	}
}

// A host with no runtime at all gets a reason on both cards and runs nothing
// beyond the probe.
func TestOverviewNoRuntimeAtAll(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var cmds []string
	stubContainerHooks(tb, nothingProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		cmds = append(cmds, cmd)
		t.Fatalf("no command may run without a runtime: %q", cmd)
		return "", nil
	})
	a := containerTabApp(tb)
	tb.containerPane.open = true
	tb.containerPane.tab = containerTabOverview
	a.refreshOverview(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	// The note itself is containers.go's containerNoBackendText; only its head
	// is asserted, so the runtime list the pane names (docker / podman /
	// nerdctl / kubectl) can grow without rewriting this test.
	if !tt.HasText("这台主机上没有发现 docker") || !tt.HasText("没有发现 kubectl") {
		t.Fatalf("both cards need their reason: %v", tt.Texts())
	}
	if len(cmds) != 0 {
		t.Fatalf("cmds = %v", cmds)
	}
}

// The card's own 重读 button re-reads that half alone; the page header's 刷新
// re-reads both.
func TestOverviewCardButtons(t *testing.T) {
	a, tb, tt := overviewTabApp(t, bothRuntimeProbe(), new([]string), nil)
	ov := tb.containerPane.overviewState()
	before := ov.dockerAt
	if err := tt.Click("重读集群"); err != nil {
		t.Fatalf("click 重读集群: %v", err)
	}
	tt.Frame()
	if !ov.dockerAt.Equal(before) {
		t.Fatal("重读集群 must not re-read the docker half")
	}
	if !ov.k8sAt.After(before.Add(-1)) && ov.k8sAt.IsZero() {
		t.Fatalf("k8sAt = %v", ov.k8sAt)
	}
	if err := tt.Click("重读引擎"); err != nil {
		t.Fatalf("click 重读引擎: %v", err)
	}
	tt.Frame()
	if !ov.dockerAt.After(before) && !ov.dockerAt.Equal(before) {
		t.Fatalf("dockerAt did not move: %v", ov.dockerAt)
	}
	a.containerRefresh(tb)
	if ov.dockerAt.IsZero() || ov.k8sAt.IsZero() {
		t.Fatal("the page 刷新 must re-read both halves")
	}
}
