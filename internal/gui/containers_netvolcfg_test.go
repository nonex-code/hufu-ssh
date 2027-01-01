package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// What the three resource commands answer on a normal host.
const (
	guiNetworksFixture = "1a2b3c4d5e6f\tapp-net\tbridge\n" +
		"9f8e7d6c5b4a\thost-net\thost\n"
	guiVolumesFixture = "app-data\tlocal\npgdata\tlocal\n"
	guiConfigsFixture = "cfg111\tapp-config\t2024-05-02 09:00:00 +0000 UTC\n"
	guiVolumeInspect  = `[{"CreatedAt":"2024-05-02T09:00:00Z","Driver":"local",` +
		`"Mountpoint":"/var/lib/docker/volumes/app-data/_data","Name":"app-data","Scope":"local"}]`
)

// resourcePage builds the pane on the given sub view, its reads answered from
// run. The container list and images stay empty: these tabs do not use them.
func resourcePage(t *testing.T, tab containerTab, probe container.ProbeResult, run func(cmd string) (string, error)) (*App, *terminalTab) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, probe, func(cmd string, tail bool, maxBytes int64) (string, error) {
		return run(cmd)
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tb.containerPane.tab = tab
	a.refreshResources(tb)
	return a, tb
}

// The three tabs exist in the tab bar, and each reads its own list into its
// own table.
func TestResourceTabsListTheirResources(t *testing.T) {
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, " network ls "):
			return guiNetworksFixture, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		case strings.Contains(cmd, " config ls "):
			return guiConfigsFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, label := range []string{"网络", "存储卷", "配置"} {
		if !tt.HasText(label) {
			t.Fatalf("the %s tab is missing: %v", label, tt.Texts())
		}
	}
	if !tt.HasText("app-net") || !tt.HasText("host-net") || !tt.HasText("bridge") {
		t.Fatalf("the network table is empty: %v", tt.Texts())
	}
	if !tt.HasText("新建网络") {
		t.Fatalf("the create form is missing: %v", tt.Texts())
	}

	if err := tt.Click("存储卷"); err != nil {
		t.Fatalf("click 存储卷: %v", err)
	}
	tt.Frame()
	if tb.containerPane.tab != containerTabVolume {
		t.Fatalf("tab = %v", tb.containerPane.tab)
	}
	for _, want := range []string{"app-data", "pgdata", "清理未使用", "新建存储卷"} {
		if !tt.HasText(want) {
			t.Fatalf("the volume tab misses %q: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("配置"); err != nil {
		t.Fatalf("click 配置: %v", err)
	}
	tt.Frame()
	if tb.containerPane.tab != containerTabConfig {
		t.Fatalf("tab = %v", tb.containerPane.tab)
	}
	if !tt.HasText("app-config") || !tt.HasText("新建配置") {
		t.Fatalf("the config table is empty: %v", tt.Texts())
	}
}

// A row's 删除 only arms the confirmation strip; 确认 is what sends it, with
// RequireApproval, and the list is read again afterwards.
func TestNetworkDeleteIsPlanFirst(t *testing.T) {
	var runCmds []string
	var wrote []string
	var approvals []bool
	run := func(cmd string) (string, error) {
		runCmds = append(runCmds, cmd)
		switch {
		case strings.Contains(cmd, " network ls "):
			return guiNetworksFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "", nil
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// A row is a list entry only: nothing to press until the row is open.
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a collapsed network row offered 删除: %v", tt.Texts())
	}
	// Open the second row (host-net), not the first one, and press its 删除.
	if err := tt.Click("host-net"); err != nil {
		t.Fatalf("click the second network row: %v", err)
	}
	tt.Frame()
	row, ok := tt.Find("host-net")
	if !ok {
		t.Fatalf("the second network row is missing: %v", tt.Texts())
	}
	del, ok := tt.Find("删除")
	if !ok {
		t.Fatalf("no 删除 button in the open row's panel: %v", tt.Texts())
	}
	if del.Y < row.Y+row.H-0.5 {
		t.Fatalf("the panel's 删除 %+v is not under its row %+v", del, row)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.kind != "resource" || p.action != "rm" || p.name != "host-net" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：docker network rm 'host-net'") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}
	// 取消 drops it.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("取消 left the pending action: %+v", tb.containerPane.pendingWrite())
	}

	// 删除 again, then 确认 sends exactly that one command.
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "docker network rm 'host-net'" {
		t.Fatalf("wrote = %v", wrote)
	}
	if !approvals[0] {
		t.Fatal("the resource write must carry RequireApproval")
	}
	lsCount := 0
	for _, c := range runCmds {
		if strings.Contains(c, " network ls ") {
			lsCount++
		}
	}
	if lsCount < 2 {
		t.Fatalf("the network list was not re-read after the write: %v", runCmds)
	}
}

// The create form builds its command from the fields and arms the strip; an
// invalid value never arms it and says why in the page's error line.
func TestNetworkCreateForm(t *testing.T) {
	var wrote []string
	run := func(cmd string) (string, error) {
		if strings.Contains(cmd, " network ls ") {
			return guiNetworksFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "", "", nil
	}
	nv := tb.containerPane.netVolState()
	nv.netName = "app-net"
	nv.netDriver = "bridge"
	nv.netSubnet = "172.30.0.0/24"
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "create" || p.name != "app-net" {
		t.Fatalf("pending = %+v", p)
	}
	want := "确认执行：docker network create --driver 'bridge' --subnet '172.30.0.0/24' 'app-net'"
	if !tt.HasText(want) {
		t.Fatalf("the confirm strip is missing %q: %v", want, tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "docker network create --driver 'bridge' --subnet '172.30.0.0/24' 'app-net'" {
		t.Fatalf("wrote = %v", wrote)
	}

	// A name with a space cannot be built: the strip stays clear and the
	// reason is on screen.
	nv.netName = "app net"
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 (bad name): %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("an invalid name armed the strip: %+v", tb.containerPane.pendingWrite())
	}
	if !tt.HasText("refusing network name") {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}
	if tt.HasText("确认执行：") {
		t.Fatalf("no confirm strip may show for a refused command: %v", tt.Texts())
	}
	if len(wrote) != 1 {
		t.Fatalf("a refused form must not write: %v", wrote)
	}
}

// The volume tab: a name opens the inspect summary, 清理未使用 arms the prune
// and a row's 删除 arms that volume's removal.
func TestVolumeInspectPruneAndDelete(t *testing.T) {
	var wrote []string
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, " volume inspect "):
			return guiVolumeInspect, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabVolume, dockerProbe(), run)
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "", "", nil
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Nothing is open at first: a row is a list entry only.
	nv := tb.containerPane.netVolState()
	for _, label := range []string{"删除", "查看详情"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("a collapsed volume row offered %q: %v", label, tt.Texts())
		}
	}
	if tt.HasText("卷详情 · ") {
		t.Fatalf("a collapsed row showed the inspect summary: %v", tt.Texts())
	}

	// The row opens its own panel; 查看详情 brings the inspect summary into it.
	if err := tt.Click("app-data"); err != nil {
		t.Fatalf("click the app-data row: %v", err)
	}
	tt.Frame()
	if err := tt.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情: %v", err)
	}
	tt.Frame()
	if nv.volSel != "app-data" {
		t.Fatalf("volSel = %q", nv.volSel)
	}
	if !tt.HasText("卷详情 · app-data") || !tt.HasText("挂载点") ||
		!tt.HasText("/var/lib/docker/volumes/app-data/_data") {
		t.Fatalf("the inspect summary is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("an inspect must not write: %v", wrote)
	}
	// The summary sits under its own row and above the next one.
	row, ok := tt.Find("app-data")
	title, ok2 := tt.Find("卷详情 · app-data")
	next, ok3 := tt.Find("pgdata")
	if !ok || !ok2 || !ok3 {
		t.Fatalf("the row, the summary or the next row is missing: %v", tt.Texts())
	}
	if !(title.Y > row.Y && title.Y < next.Y) {
		t.Fatalf("the summary (y=%.1f) is not between its row (y=%.1f) and the next row (y=%.1f)",
			title.Y, row.Y, next.Y)
	}
	// A second press on 查看详情 closes the summary and keeps the panel.
	if err := tt.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情 again: %v", err)
	}
	tt.Frame()
	if nv.volSel != "" || tt.HasText("卷详情 · ") {
		t.Fatalf("the summary stayed after 查看详情 was pressed again: volSel=%q %v", nv.volSel, tt.Texts())
	}
	if _, ok := tt.Find("删除"); !ok {
		t.Fatalf("closing the summary closed the panel too: %v", tt.Texts())
	}

	// 清理未使用 arms `volume prune -f` behind the strip.
	if err := tt.Click("清理未使用"); err != nil {
		t.Fatalf("click 清理未使用: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "prune" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：docker volume prune -f") {
		t.Fatalf("the prune strip is missing: %v", tt.Texts())
	}
	if len(wrote) != 0 {
		t.Fatalf("nothing may be sent before 确认: %v", wrote)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()

	// Opening the other row closes the first (and its summary), and 删除 in the
	// open panel names that row's volume.
	if err := tt.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情 again (reopen the summary): %v", err)
	}
	tt.Frame()
	if nv.volSel != "app-data" {
		t.Fatalf("volSel = %q after reopening the summary", nv.volSel)
	}
	if err := tt.Click("pgdata"); err != nil {
		t.Fatalf("click the pgdata row: %v", err)
	}
	tt.Frame()
	if nv.volSel != "" || tt.HasText("卷详情 · ") {
		t.Fatalf("opening another row kept the summary: volSel=%q %v", nv.volSel, tt.Texts())
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	p = tb.containerPane.pendingWrite()
	if p == nil || p.action != "rm" || p.name != "pgdata" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：docker volume rm 'pgdata'") {
		t.Fatalf("the strip does not name the row's volume: %v", tt.Texts())
	}
}

// docker config is a swarm object: a host that is not a swarm manager answers
// with a note, and podman has no config command at all — neither is an error,
// and neither the form nor a read is offered in that case.
func TestConfigTabSwarmAndPodmanNotes(t *testing.T) {
	// docker, not a swarm manager.
	var cmds []string
	swarmErr := errors.New(`exit 1: Error response from daemon: This node is not a swarm manager. ` +
		`Use "docker swarm init" or "docker swarm join" to connect this node to swarm and try again.`)
	run := func(cmd string) (string, error) {
		cmds = append(cmds, cmd)
		if strings.Contains(cmd, " config ls ") {
			return "", swarmErr
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabConfig, dockerProbe(), run)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("没有启用 swarm manager") {
		t.Fatalf("the swarm note is missing: %v", tt.Texts())
	}
	nv := tb.containerPane.netVolState()
	if nv.cfg.err != "" || nv.cfg.note == "" {
		t.Fatalf("a non-swarm host must be a note, not an error: %+v", nv.cfg)
	}
	if tt.HasText("新建配置") {
		t.Fatalf("the config form cannot work without a swarm: %v", tt.Texts())
	}

	// podman: no `config` command, and nothing is even sent.
	cmds = nil
	runPodman := func(cmd string) (string, error) {
		cmds = append(cmds, cmd)
		if strings.Contains(cmd, "config") {
			t.Fatalf("no config command may run on podman: %q", cmd)
		}
		return "", nil
	}
	a2, tb2 := resourcePage(t, containerTabConfig, podmanProbe(), runPodman)
	tt2 := ui.NewTester(a2.view, 1200, 900)
	tt2.Frame()
	if !tt2.HasText("podman 没有 config 命令") {
		t.Fatalf("the podman note is missing: %v", tt2.Texts())
	}
	if tt2.HasText("新建配置") {
		t.Fatalf("podman must not offer the config form: %v", tt2.Texts())
	}
	if tb2.containerPane.netVolState().cfg.err != "" {
		t.Fatalf("podman is not an error: %+v", tb2.containerPane.netVolState().cfg)
	}
}

// On a swarm manager the config tab lists, creates and removes with the same
// plan-first path as the other two.
func TestConfigTabOnSwarmManager(t *testing.T) {
	var wrote []string
	run := func(cmd string) (string, error) {
		if strings.Contains(cmd, " config ls ") {
			return guiConfigsFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabConfig, dockerProbe(), run)
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "", "", nil
	}
	nv := tb.containerPane.netVolState()
	nv.cfgName = "app-config"
	nv.cfgPath = "/etc/nginx/nginx.conf"
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("app-config") {
		t.Fatalf("the config list is missing: %v", tt.Texts())
	}
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认执行：docker config create 'app-config' '/etc/nginx/nginx.conf'") {
		t.Fatalf("the create strip is missing: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	// The config row is a list entry only: open it to get its 删除.
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a collapsed config row offered 删除: %v", tt.Texts())
	}
	if err := tt.Click("app-config"); err != nil {
		t.Fatalf("click the config row: %v", err)
	}
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.action != "rm" || p.name != "app-config" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：docker config rm 'app-config'") {
		t.Fatalf("the remove strip is missing: %v", tt.Texts())
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || wrote[0] != "docker config rm 'app-config'" {
		t.Fatalf("wrote = %v", wrote)
	}
}

// A host without docker / podman gets a note on each of the three tabs, not an
// error and not a command that could only fail.
func TestResourceTabsWithoutBackend(t *testing.T) {
	cases := []struct {
		tab  containerTab
		want string
	}{
		{containerTabNetwork, "无法管理网络"},
		{containerTabVolume, "无法管理存储卷"},
		{containerTabConfig, "无法管理配置"},
	}
	for _, tc := range cases {
		run := func(cmd string) (string, error) {
			t.Fatalf("no command may run without a backend: %q", cmd)
			return "", nil
		}
		a, _ := resourcePage(t, tc.tab, nothingProbe(), run)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if !tt.HasText(tc.want) {
			t.Fatalf("tab %v: the no-backend note is missing: %v", tc.tab, tt.Texts())
		}
	}
}

// refreshResources reads the list of whichever resource tab is current: it is
// the one entry point containers.go calls on 刷新, when the tab is opened, when
// the probe answers with a backend and after a write of kind "resource"
// settles, so a wrong dispatch would leave a tab showing the other tab's list.
func TestRefreshResourcesFollowsTheCurrentTab(t *testing.T) {
	var cmds []string
	run := func(cmd string) (string, error) {
		cmds = append(cmds, cmd)
		switch {
		case strings.Contains(cmd, " network ls "):
			return guiNetworksFixture, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		case strings.Contains(cmd, " config ls "):
			return guiConfigsFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	nv := tb.containerPane.netVolState()
	cases := []struct {
		tab  containerTab
		want string
		out  func() string
	}{
		{containerTabNetwork, " network ls ", func() string { return nv.net.out }},
		{containerTabVolume, " volume ls ", func() string { return nv.vol.out }},
		{containerTabConfig, " config ls ", func() string { return nv.cfg.out }},
	}
	for _, tc := range cases {
		cmds = nil
		nv.net.out, nv.vol.out, nv.cfg.out = "", "", ""
		tb.containerPane.tab = tc.tab
		a.refreshResources(tb)
		if len(cmds) != 1 || !strings.Contains(cmds[0], tc.want) {
			t.Fatalf("tab %v read %v, want one command with %q", tc.tab, cmds, tc.want)
		}
		if tc.out() == "" {
			t.Fatalf("tab %v: the answer did not land in its own list", tc.tab)
		}
	}
}

// lastCommand is the last command that was run, "" when none was.
func lastCommand(cmds []string) string {
	if len(cmds) == 0 {
		return ""
	}
	return cmds[len(cmds)-1]
}

// The probe answering with a backend reads the resource tab that is open then
// and there (containers.go schedules it from refreshContainers): a tab opened
// before the probe answered has to fill itself in without a manual 刷新, which
// is what installing docker on the host produces. The test drives the real
// path — refreshContainers, whose probe answers "no backend" and then docker —
// so removing that scheduling from containers.go turns this red.
func TestProbeAnswerReadsTheResourceTab(t *testing.T) {
	var cmds []string
	run := func(cmd string) (string, error) {
		cmds = append(cmds, cmd)
		if strings.Contains(cmd, " network ls ") {
			return guiNetworksFixture, nil
		}
		return "", nil
	}
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	// What the probe answers changes between the two reads: docker was
	// installed on the host in between.
	probe := nothingProbe()
	stubContainerHooks(tb, probe, func(cmd string, tail bool, maxBytes int64) (string, error) {
		return run(cmd)
	})
	tb.containerPane.hooks.probe = func(ctx context.Context, host string) (container.ProbeResult, error) {
		return probe, nil
	}
	a := containerTabApp(tb)
	tb.containerPane.open = true
	tb.containerPane.tab = containerTabNetwork
	tb.containerPane.probed = false
	a.refreshContainers(tb)
	nv := tb.containerPane.netVolState()
	if nv.net.out != "" {
		t.Fatalf("a host without docker answered with a list: %q", nv.net.out)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("无法管理网络") {
		t.Fatalf("the no-backend note is missing: %v", tt.Texts())
	}

	probe = dockerProbe()
	cmds = nil
	a.reprobeContainers(tb)
	if last := lastCommand(cmds); last == "" || !strings.Contains(last, " network ls ") {
		t.Fatalf("the probe answered with docker but the tab was not read: %v", cmds)
	}
	if !strings.Contains(nv.net.out, "app-net") {
		t.Fatalf("the network list did not land in the tab: %q", nv.net.out)
	}
	tt.Frame()
	if !tt.HasText("app-net") || tt.HasText("无法管理网络") {
		t.Fatalf("the page still shows the no-backend state: %v", tt.Texts())
	}
}

// Clicking volume A and then volume B must not show A's inspect answer under
// B's name: the answer of a read whose volume is no longer open is dropped.
func TestVolumeInspectDropsALateAnswer(t *testing.T) {
	var tb *terminalTab
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, " volume inspect "):
			// The user picks the other volume while this read is in flight.
			tb.containerPane.netVolState().volSel = "pgdata"
			return guiVolumeInspect, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		}
		return "", nil
	}
	a, page := resourcePage(t, containerTabVolume, dockerProbe(), run)
	tb = page
	a.loadVolumeInspect(tb, "app-data")
	nv := tb.containerPane.netVolState()
	if nv.volSel != "pgdata" {
		t.Fatalf("volSel = %q, want the volume picked last", nv.volSel)
	}
	if nv.volDetail.Name != "" || nv.volDetailErr != "" {
		t.Fatalf("a late answer for app-data landed under pgdata: %+v / %q", nv.volDetail, nv.volDetailErr)
	}
}

// countLabel counts the labels showing exactly s. A button's label shows twice
// (the button's own and the text inside it), so one button counts two.
func countExactLabel(tt *ui.Tester, s string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == s {
			n++
		}
	}
	return n
}

// TestResourceRowsExpandOneAtATime: the network table lists entries only — no
// 操作 column, no buttons in a row. A row opens its 删除 panel right under it,
// one row at a time, and clicking it again closes it.
func TestResourceRowsExpandOneAtATime(t *testing.T) {
	run := func(cmd string) (string, error) {
		if strings.Contains(cmd, " network ls ") {
			return guiNetworksFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Default: collapsed, so no row offers a button.
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a collapsed network row offered 删除: %v", tt.Texts())
	}
	if _, ok := tt.Find("操作"); ok {
		t.Fatalf("the table still offers an 操作 column: %v", tt.Texts())
	}
	if n := countExactLabel(tt, "▸"); n != 2 {
		t.Fatalf("collapsed rows show %d ▸, want 2: %v", n, tt.Texts())
	}
	if _, ok := tt.Find("▾"); ok {
		t.Fatalf("a collapsed row shows ▾: %v", tt.Texts())
	}

	// Open host-net: its 删除 appears right under it, inside the window.
	if err := tt.Click("host-net"); err != nil {
		t.Fatalf("click host-net: %v", err)
	}
	tt.Frame()
	row, ok := tt.Find("host-net")
	if !ok {
		t.Fatalf("the host-net row is missing: %v", tt.Texts())
	}
	del, ok := tt.Find("删除")
	if !ok {
		t.Fatalf("the open row offered no 删除: %v", tt.Texts())
	}
	if del.Y < row.Y+row.H-0.5 {
		t.Fatalf("the 删除 button %+v is not under its row %+v", del, row)
	}
	if del.X < 0 || del.Y < 0 || del.X+del.W > 1200 || del.Y+del.H > 900 {
		t.Fatalf("the panel's 删除 runs out of the window: %+v", del)
	}
	if _, ok := tt.Find("▾"); !ok {
		t.Fatalf("the open row does not show ▾: %v", tt.Texts())
	}

	// Opening the other row closes this one: one panel, under app-net and
	// above host-net.
	if err := tt.Click("app-net"); err != nil {
		t.Fatalf("click app-net: %v", err)
	}
	tt.Frame()
	appRow, ok := tt.Find("app-net")
	if !ok {
		t.Fatalf("the app-net row is missing: %v", tt.Texts())
	}
	hostRow, ok := tt.Find("host-net")
	if !ok {
		t.Fatalf("the host-net row is missing: %v", tt.Texts())
	}
	if n := countExactLabel(tt, "删除"); n != 2 {
		t.Fatalf("two rows are open at once (%d 删除 labels, want 2): %v", n, tt.Texts())
	}
	del, ok = tt.Find("删除")
	if !ok {
		t.Fatalf("the second row's panel is missing: %v", tt.Texts())
	}
	if del.Y < appRow.Y+appRow.H-0.5 || del.Y >= hostRow.Y {
		t.Fatalf("the panel %+v is not between app-net (%+v) and host-net (%+v)", del, appRow, hostRow)
	}
	if n := countExactLabel(tt, "▾"); n != 1 {
		t.Fatalf("two chevrons point down: %v", tt.Texts())
	}

	// Clicking the open row again closes it.
	if err := tt.Click("app-net"); err != nil {
		t.Fatalf("click app-net again: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("the panel stayed open after its row was clicked again: %v", tt.Texts())
	}
	if n := countExactLabel(tt, "▸"); n != 2 {
		t.Fatalf("the closed rows show %d ▸, want 2: %v", n, tt.Texts())
	}
	if tb.containerPane.netVolState().netOpen != "" {
		t.Fatalf("netOpen = %q after closing", tb.containerPane.netVolState().netOpen)
	}
}

// TestConfigRowExpands: the config table lists entries only and a row opens its
// 删除 under itself, the same way.
func TestConfigRowExpands(t *testing.T) {
	run := func(cmd string) (string, error) {
		if strings.Contains(cmd, " config ls ") {
			return guiConfigsFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabConfig, dockerProbe(), run)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a collapsed config row offered 删除: %v", tt.Texts())
	}
	row, ok := tt.Find("app-config")
	if !ok {
		t.Fatalf("the config row is missing: %v", tt.Texts())
	}
	if err := tt.Click("app-config"); err != nil {
		t.Fatalf("click app-config: %v", err)
	}
	tt.Frame()
	del, ok := tt.Find("删除")
	if !ok {
		t.Fatalf("the open config row offered no 删除: %v", tt.Texts())
	}
	if del.Y < row.Y+row.H-0.5 || del.X+del.W > 1200 || del.Y+del.H > 900 {
		t.Fatalf("the panel's 删除 %+v is not under its row %+v inside the window", del, row)
	}
	if err := tt.Click("app-config"); err != nil {
		t.Fatalf("click app-config again: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("the panel stayed open: %v", tt.Texts())
	}
	if tb.containerPane.netVolState().cfgOpen != "" {
		t.Fatalf("cfgOpen = %q after closing", tb.containerPane.netVolState().cfgOpen)
	}
}

// TestVolumePanelFitsAt900x600: with a row open and its inspect summary shown
// the panel stays inside a 900x600 window (the summary scrolls in its own box).
func TestVolumePanelFitsAt900x600(t *testing.T) {
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, " volume inspect "):
			return guiVolumeInspect, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		}
		return "", nil
	}
	a, _ := resourcePage(t, containerTabVolume, dockerProbe(), run)
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()
	if err := tt.Click("app-data"); err != nil {
		t.Fatalf("click app-data: %v", err)
	}
	tt.Frame()
	if err := tt.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情: %v", err)
	}
	tt.Frame()
	for _, label := range []string{"app-data", "查看详情", "删除", "卷详情 · app-data", "卷详情 · app-data"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q is not in the tree: %v", label, tt.Texts())
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > 900 || r.Y+r.H > 600 {
			t.Fatalf("%q runs out of a 900x600 window: %+v", label, r)
		}
	}
}
