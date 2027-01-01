package gui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// inkInside counts the pixels of a box that are not the box's own fill (its
// most frequent colour). A button whose label is really drawn has its glyphs
// as those pixels; a ButtonBase with a .Label and no text child is one flat
// fill and counts none (issue #22, #29).
func inkInside(img *image.RGBA, r ui.Rect, inset float32) int {
	x0, y0 := int(r.X+inset), int(r.Y+inset)
	x1, y1 := int(r.X+r.W-inset), int(r.Y+r.H-inset)
	b := img.Bounds()
	counts := map[color.RGBA]int{}
	total := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			counts[img.RGBAAt(x, y)]++
			total++
		}
	}
	if total == 0 {
		return 0
	}
	best := 0
	for _, n := range counts {
		if n > best {
			best = n
		}
	}
	return total - best
}

// redPixels counts the clearly red pixels of a box: the danger colour of a
// delete button, the one action that must look different from the others.
// Sub-pixel text rendering fringes a dark glyph with faint colour, so only a
// clearly warm pixel counts.
func redPixels(img *image.RGBA, r ui.Rect) int {
	b := img.Bounds()
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			c := img.RGBAAt(x, y)
			if int(c.R) > int(c.G)+110 && int(c.R) > int(c.B)+110 {
				n++
			}
		}
	}
	return n
}

// fillColor is the colour a box is filled with: the most frequent one in the
// middle of it.
func fillColor(img *image.RGBA, r ui.Rect) color.RGBA {
	b := img.Bounds()
	counts := map[color.RGBA]int{}
	for y := int(r.Y + 4); y < int(r.Y+r.H-4); y++ {
		for x := int(r.X + 3); x < int(r.X+r.W-3); x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			counts[img.RGBAAt(x, y)]++
		}
	}
	var mode color.RGBA
	best := 0
	for c, n := range counts {
		if n > best {
			mode, best = c, n
		}
	}
	return mode
}

// differsFrom counts the pixels of a box that are not the colour fill.
func differsFrom(img *image.RGBA, r ui.Rect, fill color.RGBA) int {
	b := img.Bounds()
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			if img.RGBAAt(x, y) != fill {
				n++
			}
		}
	}
	return n
}

// containersPage builds the pane on a host with podman and kubectl, on the
// given sub view, filled from canned output.
func containersPage(t *testing.T, tab containerTab, next string) (*App, *terminalTab) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerKubeProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		switch {
		case strings.HasPrefix(cmd, "kubectl get pods"):
			return "NAMESPACE   NAME    READY   STATUS             RESTARTS   AGE\n" +
				"prod        web-1   1/1     Running            0          5d\n" +
				"prod        web-2   0/1     CrashLoopBackOff   7          2d\n", nil
		case strings.HasPrefix(cmd, "kubectl get deployments"):
			return "NAMESPACE   NAME   READY   UP-TO-DATE   AVAILABLE   AGE\nprod        web    2/2     2            2           5d\n", nil
		case strings.HasPrefix(cmd, "kubectl get services"):
			return "NAMESPACE   NAME   TYPE        CLUSTER-IP   EXTERNAL-IP   PORT(S)   AGE\nprod        web    ClusterIP   10.96.0.5    <none>        80/TCP    5d\n", nil
		case strings.Contains(cmd, " logs "):
			return "line one\nline two\n", nil
		case strings.Contains(cmd, " images "):
			return "sha256:3f8a1b2c9d0e4f5a\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " compose ls"):
			return guiComposeLSFixture, nil
		case strings.Contains(cmd, " ps "):
			return guiContainerFixture, nil
		case strings.Contains(cmd, "describe"):
			return "Name: web-1\n", nil
		}
		return "", nil
	})
	tb.containerPane.hooks.probe = func(ctx context.Context, host string) (container.ProbeResult, error) {
		return dockerKubeProbe(), nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tb.containerPane.tab = tab
	switch tab {
	case containerTabCompose:
		a.refreshCompose(tb)
	case containerTabK8s:
		a.refreshK8s(tb)
	}
	if next != "" {
		a.loadContainerLogs(tb, next)
	}
	return a, tb
}

// dockerKubeProbe is a host with docker and kubectl.
func dockerKubeProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{
			container.BackendDocker:  true,
			container.BackendKubectl: true,
		},
		Version: map[container.Backend]string{},
	}
}

// #29: every button the redone pane draws shows its label. A ButtonBase with
// a .Label and no text child reports its text through Texts() and paints
// nothing, which is what issue #22 was about; the segments, the header
// buttons, the row actions and the confirmation strip are all checked here.
func TestContainersPagePaintsItsButtons(t *testing.T) {
	check := func(t *testing.T, tt *ui.Tester, labels []string) {
		t.Helper()
		tt.Frame()
		img := tt.Image()
		for _, label := range labels {
			r, ok := tt.Find(label)
			if !ok {
				t.Errorf("%q is not in the tree", label)
				continue
			}
			if r.W < 4 || r.H < 4 {
				t.Errorf("%q has no box (%.0fx%.0f)", label, r.W, r.H)
				continue
			}
			if ink := inkInside(img, r, 3); ink < 8 {
				t.Errorf("%q draws no label: its box at (%.0f,%.0f) %.0fx%.0f is a flat fill (%d ink pixels)",
					label, r.X, r.Y, r.W, r.H, ink)
			}
		}
	}

	t.Run("header, segments and row actions", func(t *testing.T) {
		a, _ := containersPage(t, containerTabList, "redis")
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		check(t, tt, []string{
			"刷新", "重新探测",
			"容器", "镜像", "Compose", "K8s", "概览", "网络", "存储卷", "配置",
			"redis",
		})
		// The row's actions are in the panel a click opens under it.
		ctExpandRow(t, tt, "redis")
		check(t, tt, []string{"启动", "停止", "重启", "删除", "更多", "日志"})
	})

	t.Run("delete is the danger color", func(t *testing.T) {
		a, _ := containersPage(t, containerTabList, "")
		tt := ui.NewTester(a.view, 1200, 900)
		ctExpandRow(t, tt, "redis")
		img := tt.Image()
		del, ok := tt.Find("删除")
		if !ok {
			t.Fatal("the row's 删除 button is missing")
		}
		if red := redPixels(img, del); red < 8 {
			t.Errorf("删除 draws no danger colour (%d red pixels in %.0fx%.0f)", red, del.W, del.H)
		}
		stop, ok := tt.Find("停止")
		if !ok {
			t.Fatal("the row's 停止 button is missing")
		}
		if red := redPixels(img, stop); red != 0 {
			t.Errorf("停止 must not be painted in the danger colour (%d red pixels)", red)
		}
	})

	t.Run("confirmation strip", func(t *testing.T) {
		a, tb := containersPage(t, containerTabList, "")
		tb.containerPane.setPendingWrite(&guiPendingWrite{kind: "container", action: "stop", name: "redis"})
		tt := ui.NewTester(a.view, 1200, 900)
		check(t, tt, []string{"确认", "取消"})
	})

	t.Run("compose row actions", func(t *testing.T) {
		a, _ := containersPage(t, containerTabCompose, "")
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		// The buttons live in the panel under the project's row now.
		openRowInTable(t, tt, "web")
		check(t, tt, []string{"ps", "日志", "up -d", "down", "重启"})
	})

	t.Run("k8s row actions", func(t *testing.T) {
		a, tb := containersPage(t, containerTabK8s, "")
		tb.containerPane.extraState().k8sResource = "deployments"
		a.refreshK8s(tb)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		openRowInTable(t, tt, "web")
		check(t, tt, []string{"pods", "deployments", "日志", "describe", "扩缩容", "滚动重启", "删除"})
	})
}

// #29: the chosen sub view is marked, not just tinted: its segment carries an
// accent line along the bottom edge while its neighbours do not. (镜像 is the
// chosen one here: it is the only segment whose label is not also a toolbar
// button's.)
func TestContainersSegmentedTabIsMarked(t *testing.T) {
	a, _ := containersPage(t, containerTabImages, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	img := tt.Image()

	underline := func(label string) int {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q is not in the tree", label)
		}
		fill := fillColor(img, r)
		// The bottom two rows of the segment, inside its rounded corners.
		bottom := ui.Rect{X: r.X + 6, Y: r.Y + r.H - 2, W: r.W - 12, H: 2}
		return differsFrom(img, bottom, fill)
	}
	if got := underline("镜像"); got < 10 {
		t.Errorf("the active segment 镜像 has no accent line at its foot (%d pixels of another colour)", got)
	}
	if got := underline("Compose"); got != 0 {
		t.Errorf("the inactive segment Compose is underlined too (%d pixels of another colour)", got)
	}
	// The active segment is filled, the inactive one is not.
	if fill := fillColor(img, mustFind(t, tt, "镜像")); fill == (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("the active segment has the plain card fill %v, so nothing marks it", fill)
	}
	if fill := fillColor(img, mustFind(t, tt, "Compose")); fill != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("the inactive segment is filled %v", fill)
	}
}

func mustFind(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is not in the tree", label)
	}
	return r
}

// #29: the note about the missing interactive exec is no longer a line of
// noise at the top of the page: it lives in the panel a row opens, where the
// actions are (the log moved there too), and it is gone entirely when there is
// no backend to list with.
func TestContainersExecNoteMovedOffThePageTop(t *testing.T) {
	const note = "容器 exec 需要交互终端，本版本不提供（一次性命令可在终端里 docker exec，或用 ssh_exec）"
	a, _ := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if tt.HasText(note) {
		t.Fatalf("the exec note is back above the table: %v", tt.Texts())
	}
	tableTop := mustBox(t, tt, "名称")

	// It is stated once the row opens, in that row's own panel.
	ctExpandRow(t, tt, "redis")
	noteRect, ok := tt.Find(note)
	if !ok {
		t.Fatalf("the exec note is not stated in the open row's panel: %v", tt.Texts())
	}
	if noteRect.Y < tableTop.Y {
		t.Errorf("the exec note is still above the table (y=%.0f, header y=%.0f)", noteRect.Y, tableTop.Y)
	}
	row := mustBox(t, tt, "redis")
	if noteRect.Y < row.Y+row.H-1 {
		t.Errorf("the exec note (y=%.0f) is not under the row it explains (y=%.0f..%.0f)",
			noteRect.Y, row.Y, row.Y+row.H)
	}
	next := mustBox(t, tt, "db")
	if noteRect.Y > next.Y {
		t.Errorf("the exec note (y=%.0f) ran past the next row (y=%.0f)", noteRect.Y, next.Y)
	}

	// A host with no container tool has no rows to open, and no note.
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, nothingProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		t.Fatalf("no command may run without a backend: %q", cmd)
		return "", nil
	})
	tb.containerPane.hooks.probe = func(ctx context.Context, host string) (container.ProbeResult, error) {
		return nothingProbe(), nil
	}
	a2 := containerTabApp(tb)
	a2.showContainer(tb)
	tt2 := ui.NewTester(a2.view, 1200, 900)
	tt2.Frame()
	if tt2.HasText(note) {
		t.Errorf("the exec note must not show on a host with nothing to run it on: %v", tt2.Texts())
	}
}

// #29: an empty list is an in-panel empty state with a next step, not a line
// of small print under a bare table header.
func TestContainersEmptyStatesArePanels(t *testing.T) {
	t.Run("no containers", func(t *testing.T) {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		run := func(cmd string, tail bool, maxBytes int64) (string, error) {
			return "", nil // ps and images answer with nothing
		}
		stubContainerHooks(tb, dockerProbe(), run)
		a := containerTabApp(tb)
		a.showContainer(tb)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		for _, want := range []string{"没有容器", "点右上『刷新』重新读取"} {
			if !tt.HasText(want) {
				t.Errorf("the empty state misses %q: %v", want, tt.Texts())
			}
		}
		if tt.HasText("名称") {
			t.Errorf("the table header must not show over an empty state: %v", tt.Texts())
		}
	})

	t.Run("no images", func(t *testing.T) {
		tb := &terminalTab{id: 2, host: "prod", forwardPane: newForwardPane()}
		stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
			return "", nil
		})
		a := containerTabApp(tb)
		a.showContainer(tb)
		tb.containerPane.tab = containerTabImages
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		for _, want := range []string{"没有镜像", "docker images"} {
			if !tt.HasText(want) {
				t.Errorf("the images empty state misses %q: %v", want, tt.Texts())
			}
		}
	})

	t.Run("no matching row", func(t *testing.T) {
		a, tb := containersPage(t, containerTabList, "")
		tb.containerPane.filter = "nope"
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		for _, want := range []string{"没有匹配的容器", "换个关键字"} {
			if !tt.HasText(want) {
				t.Errorf("the filtered empty state misses %q: %v", want, tt.Texts())
			}
		}
	})
}

// #29: the k8s table reads `kubectl get` output into rows keyed by the header,
// so every resource draws the columns that mean something for it.
func TestK8sTableParse(t *testing.T) {
	pods := parseK8sGet("NAMESPACE   NAME    READY   STATUS             RESTARTS   AGE\n" +
		"prod        web-1   1/1     Running            0          5d\n" +
		"prod        web-2   0/1     CrashLoopBackOff   7          2d\n")
	if !pods.has("NAMESPACE") || !pods.has("STATUS") || len(pods.Rows) != 2 {
		t.Fatalf("pods table = %+v", pods)
	}
	if pods.Rows[1]["NAME"] != "web-2" || pods.Rows[1]["NAMESPACE"] != "prod" || pods.Rows[1]["STATUS"] != "CrashLoopBackOff" {
		t.Fatalf("second pod row = %+v", pods.Rows[1])
	}
	// Without -A there is no NAMESPACE column.
	scoped := parseK8sGet("NAME    READY   STATUS    RESTARTS   AGE\nweb-1   1/1     Running   0          5d\n")
	if scoped.has("NAMESPACE") {
		t.Fatal("a namespace-scoped listing must not invent a NAMESPACE column")
	}
	// Daemonsets carry a two-word header (NODE SELECTOR) that must not shift
	// the columns after it: AGE still lands on AGE.
	ds := parseK8sGet("NAME   DESIRED   CURRENT   READY   UP-TO-DATE   AVAILABLE   NODE SELECTOR   AGE\n" +
		"agent  3         3         3       3            3           <none>          9d\n")
	if len(ds.Rows) != 1 || ds.Rows[0]["AGE"] != "9d" || ds.Rows[0]["READY"] != "3" {
		t.Fatalf("daemonset row = %+v", ds.Rows)
	}
	// A line without a NAME cannot be acted on and is dropped; a header with
	// no rows under it is an empty table rather than one broken row.
	junk := parseK8sGet("NAME   READY   STATUS\n\n   \n")
	if len(junk.Rows) != 0 {
		t.Fatalf("a header-only listing kept rows: %+v", junk.Rows)
	}
}

// #29: the columns are chosen per resource and the namespace column only shows
// when the listing carries namespaces or the form filters by one.
func TestK8sColumnsPerResource(t *testing.T) {
	fields := func(cols []k8sColumn) []string {
		out := make([]string, 0, len(cols))
		for _, c := range cols {
			out = append(out, c.field)
		}
		return out
	}
	cases := []struct {
		resource string
		hasNS    bool
		want     string
	}{
		{"pods", true, "NAME,NAMESPACE,READY,STATUS,AGE"},
		{"pods", false, "NAME,READY,STATUS,AGE"},
		{"deployments", true, "NAME,NAMESPACE,READY,AVAILABLE,AGE"},
		{"services", false, "NAME,TYPE,CLUSTER-IP,AGE"},
		{"statefulsets", false, "NAME,READY,AGE"},
		{"daemonsets", false, "NAME,DESIRED,READY,AGE"},
	}
	for _, tc := range cases {
		got := strings.Join(fields(k8sColumns(tc.resource, tc.hasNS)), ",")
		if got != tc.want {
			t.Errorf("%s (ns=%v): columns = %s, want %s", tc.resource, tc.hasNS, got, tc.want)
		}
	}
}

// #29: a row offers the verbs that mean something for its kind, and every
// write builds its command from the row's own object and namespace.
func TestK8sRowActionsPerResource(t *testing.T) {
	actions := func(resource string) string {
		var names []string
		for _, act := range k8sRowActions(resource) {
			names = append(names, act.action)
		}
		return strings.Join(names, ",")
	}
	want := map[string]string{
		"pods":         "logs,describe,delete",
		"services":     "describe,delete",
		"daemonsets":   "logs,describe,rollout_restart,delete",
		"deployments":  "logs,describe,scale,rollout_restart,delete",
		"statefulsets": "logs,describe,scale,rollout_restart,delete",
	}
	for resource, w := range want {
		if got := actions(resource); got != w {
			t.Errorf("%s actions = %s, want %s", resource, got, w)
		}
	}
	// 扩缩容 only where a replica count means something, and the field goes
	// with it.
	for _, resource := range []string{"pods", "services", "daemonsets"} {
		if k8sScalable(resource) {
			t.Errorf("%s must not be scalable", resource)
		}
	}
	for _, resource := range []string{"deployments", "statefulsets"} {
		if !k8sScalable(resource) {
			t.Errorf("%s must be scalable", resource)
		}
	}

	// A pending write built from a row names that row's object and namespace.
	pending := []struct {
		resource string
		row      map[string]string
		action   string
		want     string
	}{
		{"pods", map[string]string{"NAME": "web-2", "NAMESPACE": "prod"}, "delete",
			"kubectl delete pods/web-2 -n 'prod'"},
		{"deployments", map[string]string{"NAME": "web", "NAMESPACE": "staging"}, "rollout_restart",
			"kubectl rollout restart deployments/web -n 'staging'"},
	}
	for _, tc := range pending {
		ns := k8sRowNamespace(tc.row, "")
		p := &guiPendingWrite{kind: "k8s", action: tc.action, resource: tc.resource,
			name: tc.row["NAME"], ns: ns, kube: "/root/.kube/config", replicas: "3"}
		got, err := guiPendingCommand(container.BackendKubectl, p)
		if err != nil {
			t.Errorf("%s/%s: %v", tc.resource, tc.action, err)
			continue
		}
		if want := tc.want + " --kubeconfig '/root/.kube/config'"; got != want {
			t.Errorf("%s/%s: %q, want %q", tc.resource, tc.action, got, want)
		}
	}
	// The filtered namespace is the fallback when the listing has no column.
	if ns := k8sRowNamespace(map[string]string{"NAME": "web"}, " prod "); ns != "prod" {
		t.Errorf("namespace fallback = %q", ns)
	}
}

// #29: pressing a row's button acts on that row — the second pod's 删除 asks to
// delete the second pod, not the first one and not a name from a global form.
// The button lives in the panel the row opens under itself.
func TestK8sRowButtonsActOnTheirOwnRow(t *testing.T) {
	a, tb := containersPage(t, containerTabK8s, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if _, ok := tt.Find("删除"); ok {
		t.Fatalf("a collapsed row must not show 删除: %v", tt.Texts())
	}
	// Open the second pod's row: its panel is the only open one, so its 删除
	// is the only 删除 in the tree.
	openRowInTable(t, tt, "web-2")
	row, ok := tt.Find("web-2")
	if !ok {
		t.Fatalf("the second pod row is missing: %v", tt.Texts())
	}
	del, ok := tt.Find("删除")
	if !ok {
		t.Fatal("the open row's 删除 button is missing")
	}
	if del.Y <= row.Y {
		t.Fatalf("the panel is not under its row: row y=%.0f 删除 y=%.0f", row.Y, del.Y)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil {
		t.Fatal("clicking the row's 删除 armed nothing")
	}
	if p.name != "web-2" || p.resource != "pods" || p.ns != "prod" || p.action != "delete" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：kubectl delete pods/web-2 -n 'prod'") {
		t.Fatalf("the confirm strip does not name the row's object: %v", tt.Texts())
	}
	if tb.containerPane.extraState().k8sName != "web-2" {
		t.Fatalf("k8sName = %q, want the row that was pressed", tb.containerPane.extraState().k8sName)
	}
}

// #29: a deployment's AVAILABLE count is coloured against its READY ratio: the
// replicas being all there is green, short is amber.
func TestK8sAvailableColor(t *testing.T) {
	th := appTheme(ui.LightTheme())
	if got := k8sAvailableColor("2/2", "2", th); got != th.Success {
		t.Errorf("2 of 2 available = %v, want success", got)
	}
	if got := k8sAvailableColor("2/2", "1", th); got != th.Warning {
		t.Errorf("1 of 2 available = %v, want warning", got)
	}
	if got := k8sAvailableColor("2/2", "n/a", th); got != th.TextMuted {
		t.Errorf("a value that is not a count = %v, want muted", got)
	}
}

// The compose table: NAME, STATUS and CONFIG FILES into rows, with the state
// word readable as a pill.
func TestComposeTableParse(t *testing.T) {
	rows := parseComposeProjects(guiComposeLSFixture)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Name != "web" || rows[0].Status != "running(2)" || rows[0].Config != "/srv/web/compose.yaml" {
		t.Errorf("first row = %+v", rows[0])
	}
	if rows[1].Name != "blog" || rows[1].Status != "exited(1)" || rows[1].Config != "/srv/blog/docker-compose.yml" {
		t.Errorf("second row = %+v", rows[1])
	}
	// A project name that could reach a shell never becomes a row.
	bad := parseComposeProjects("NAME   STATUS   CONFIG FILES\nweb;rm    running  /srv/x/compose.yaml\n")
	if len(bad) != 0 {
		t.Errorf("an invalid project name became a row: %+v", bad)
	}
	if got := composeStateLabel("running(2)"); got != "running (2)" {
		t.Errorf("composeStateLabel = %q", got)
	}
	if got := composeStateLabel("exited(1)"); got != "exited (1)" {
		t.Errorf("composeStateLabel = %q", got)
	}

	th := appTheme(ui.LightTheme())
	if got := composeStatusColor("running(2)", th); got != th.Success {
		t.Errorf("running = %v, want success", got)
	}
	if got := composeStatusColor("exited(1)", th); got != th.TextMuted {
		t.Errorf("exited = %v, want muted", got)
	}
	if got := composeStatusColor("restarting", th); got != th.Warning {
		t.Errorf("restarting = %v, want warning", got)
	}
}

// The state pills and the state label: running green, exited grey, restarting
// or dead an attention colour.
func TestContainerStatusColor(t *testing.T) {
	th := appTheme(ui.LightTheme())
	cases := []struct {
		ct   container.Container
		want ui.Color
	}{
		{container.Container{State: "running", Status: "Up 5 minutes"}, th.Success},
		{container.Container{State: "exited", Status: "Exited (0) 3 hours ago"}, th.TextMuted},
		{container.Container{State: "restarting"}, th.Warning},
		{container.Container{State: "paused"}, th.Warning},
		{container.Container{State: "running", Status: "Up 2 hours (unhealthy)"}, th.Warning},
		{container.Container{State: "dead"}, th.Danger},
		{container.Container{}, th.Text},
	}
	for _, tc := range cases {
		if got := containerStatusColor(tc.ct, th); got != tc.want {
			t.Errorf("%+v: colour = %v, want %v", tc.ct, got, tc.want)
		}
	}
	if got := containerStateLabel(container.Container{State: "exited"}); got != "exited" {
		t.Errorf("state label = %q", got)
	}
	if got := containerStateLabel(container.Container{Status: "Up 5 minutes"}); got != "Up" {
		t.Errorf("state label without a state = %q, want the first word of the status", got)
	}
}

// The k8s state pill colours: running green, pending/creating amber,
// CrashLoopBackOff and friends red.
func TestK8sStatusColor(t *testing.T) {
	th := appTheme(ui.LightTheme())
	cases := map[string]ui.Color{
		"Running":           th.Success,
		"Completed":         th.Success,
		"Pending":           th.Warning,
		"ContainerCreating": th.Warning,
		"CrashLoopBackOff":  th.Danger,
		"ImagePullBackOff":  th.Danger,
		"Error":             th.Danger,
		"ClusterIP":         th.TextMuted,
		"":                  th.TextMuted,
	}
	for status, want := range cases {
		if got := k8sStatusColor(status, th); got != want {
			t.Errorf("%q: colour = %v, want %v", status, got, want)
		}
	}
}

// #29 (8): the page fits a 1200x900 window and a 900x600 one: nothing runs out
// of the window sideways and the row actions stay inside the page padding.
func TestContainersPageFitsTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}} {
		for _, tc := range []struct {
			tab     containerTab
			tabName string
			labels  []string
		}{
			{containerTabList, "containers", []string{"刷新", "重新探测", "筛选", "redis", "▸"}},
			{containerTabImages, "images", []string{"刷新", "nginx:1.25"}},
			{containerTabCompose, "compose", []string{"web", "项目目录", "按目录操作"}},
			{containerTabK8s, "k8s", []string{"pods", "命名空间", "kubeconfig 路径", "web"}},
		} {
			t.Run(sz.name+"/"+tc.tabName, func(t *testing.T) {
				a, tb := containersPage(t, tc.tab, "")
				if tc.tab == containerTabK8s {
					tb.containerPane.extraState().k8sResource = "deployments"
					a.refreshK8s(tb)
				}
				tt := ui.NewTester(a.view, sz.w, sz.h)
				tt.Frame()
				inside := func(labels ...string) {
					for _, label := range labels {
						r, ok := tt.Find(label)
						if !ok {
							t.Errorf("%q is not in the tree: %v", label, tt.Texts())
							continue
						}
						if r.W < 4 || r.H < 4 {
							t.Errorf("%q has no visible box at %s: %.0fx%.0f", label, sz.name, r.W, r.H)
							continue
						}
						if r.X < 0 || r.Y < 0 || r.X+r.W > float32(sz.w) || r.Y+r.H > float32(sz.h) {
							t.Errorf("%q runs out of the %s window: at (%.0f,%.0f) %.0fx%.0f",
								label, sz.name, r.X, r.Y, r.W, r.H)
						}
						// The page keeps gapWide of padding on both sides.
						if r.X+r.W > float32(sz.w)-gapWide+1 {
							t.Errorf("%q overflows the page padding: right edge %.0f in a %d wide window",
								label, r.X+r.W, sz.w)
						}
					}
				}
				inside(tc.labels...)
				// The row actions live in the panel under the row: open it and
				// check them in the window too.
				switch tc.tab {
				case containerTabCompose:
					openRowInTable(t, tt, "web")
					inside("ps", "日志", "up -d", "down", "重启")
				case containerTabK8s:
					openRowInTable(t, tt, "web")
					inside("日志", "describe", "扩缩容", "滚动重启", "删除")
				}
			})
		}
	}
}

// A backend that says no shows the note and the way out, and the K8s tab still
// works on a kubectl-only host (the compose tab says what is missing).
func TestContainersTabsOnAKubectlOnlyHost(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, kubectlOnlyProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		if strings.HasPrefix(cmd, "kubectl get pods") {
			return "NAME    READY   STATUS\nweb-1   1/1     Running\n", nil
		}
		if strings.Contains(cmd, " compose ls") {
			return "", errors.New("docker: command not found")
		}
		return "", nil
	})
	tb.containerPane.hooks.probe = func(ctx context.Context, host string) (container.ProbeResult, error) {
		return kubectlOnlyProbe(), nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("这台主机上有 kubectl") {
		t.Fatalf("the kubectl-only note is missing: %v", tt.Texts())
	}
	if err := tt.Click("K8s"); err != nil {
		t.Fatalf("click K8s: %v", err)
	}
	tt.Frame()
	if !tt.HasText("web-1") {
		t.Fatalf("the k8s table did not come up on a kubectl-only host: %v", tt.Texts())
	}
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	if !tt.HasText("没有 docker / podman") {
		t.Fatalf("the compose note is missing on a kubectl-only host: %v", tt.Texts())
	}
}
