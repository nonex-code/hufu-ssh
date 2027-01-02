package gui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The layout work of this wave is measured, not eyeballed: every check below
// renders the pane at the two sizes the page has to survive (1200x900 and the
// 900x600 window) and at the 780 minimum width, then reads the rectangles the
// renderer laid out. The container and k8s tables used to collapse their name
// column to zero at 780, the compose table used to lose every row at 600 tall,
// and an open form pushed the list off the bottom of the window.

// probeTabs is the pane's eight sub views in the order the tab bar draws them.
var probeTabs = []struct {
	tab  containerTab
	name string
}{
	{containerTabList, "containers"},
	{containerTabOverview, "overview"},
	{containerTabImages, "images"},
	{containerTabCompose, "compose"},
	{containerTabK8s, "k8s"},
	{containerTabNetwork, "network"},
	{containerTabVolume, "volumes"},
	{containerTabConfig, "config"},
}

// layoutProbe is one text the page draws with its box, in reading order.
type layoutProbe struct {
	text string
	r    ui.Rect
}

// layoutProbes is every text of the last frame with its rectangle. The window
// chrome above the pane (the title bar and the session tab strip) is left out:
// it belongs to views.go, not to this pane.
func layoutProbes(t *testing.T, tt *ui.Tester) []layoutProbe {
	t.Helper()
	seen := map[string]bool{}
	var out []layoutProbe
	// The chrome above the pane is left out: the title bar, the tab row and the
	// connection status band (views.go: tabStrip, statusBand). 120 is the title
	// bar plus the tab row when no band is drawn.
	cut := float32(120)
	if r, ok := tt.Find(tr("连接状态带")); ok {
		cut = r.Y + r.H + 1
	}
	for _, s := range tt.Texts() {
		if seen[s] {
			continue
		}
		seen[s] = true
		r, ok := tt.Find(s)
		if !ok || r.Y < cut {
			continue
		}
		out = append(out, layoutProbe{text: s, r: r})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].r.Y != out[j].r.Y {
			return out[i].r.Y < out[j].r.Y
		}
		return out[i].r.X < out[j].r.X
	})
	return out
}

// checkPageInsideWindow fails when any text of the pane is drawn outside the
// window or past the page padding, and when a text is cut down to nothing.
func checkPageInsideWindow(t *testing.T, tt *ui.Tester, w, h int) {
	t.Helper()
	tt.Frame()
	for _, p := range layoutProbes(t, tt) {
		if p.r.W < 2 || p.r.H < 2 {
			t.Errorf("%q has no visible box at %dx%d: %.0fx%.0f at (%.0f,%.0f)",
				p.text, w, h, p.r.W, p.r.H, p.r.X, p.r.Y)
			continue
		}
		if p.r.X < 0 || p.r.Y < 0 || p.r.X+p.r.W > float32(w) || p.r.Y+p.r.H > float32(h) {
			t.Errorf("%q runs out of the %dx%d window: (%.0f,%.0f) %.0fx%.0f",
				p.text, w, h, p.r.X, p.r.Y, p.r.W, p.r.H)
			continue
		}
		if p.r.X+p.r.W > float32(w)-gapWide+1 {
			t.Errorf("%q overflows the page padding at %dx%d: right edge %.0f",
				p.text, w, h, p.r.X+p.r.W)
		}
	}
}

// mustBox is the rectangle of one label, or a failure naming what was drawn
// instead.
func mustBox(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is not in the tree: %v", label, tt.Texts())
	}
	return r
}

// The eight segments of the sub view switch fit at the 780 minimum in both
// languages: each segment is inside the page padding and two neighbours never
// overlap. An English label is half again as wide ("Containers", "Compose"),
// so the bar is measured rather than assumed. Only the labels that resolve to
// the bar's own row are compared: 容器 / Containers is also the pane switcher in
// the session tab strip, and Images / Status are table column titles.
func TestContainerTabBarFitsAtMinWidth(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lang   string
		labels []string
		last   string
	}{
		{"zh", "zh", []string{"容器", "概览", "镜像", "Compose", "K8s", "网络", "存储卷", "配置"}, "配置"},
		{"en", "en", []string{"Containers", "Overview", "Images", "Compose", "K8s", "Network", "Volumes", "Configs"}, "Configs"},
	} {
		for _, w := range []int{1200, 900, 780} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, w), func(t *testing.T) {
				old := currentLanguage()
				t.Cleanup(func() { setLanguage(old) })
				a, _ := containersPage(t, containerTabList, "")
				setLanguage(tc.lang)
				tt := ui.NewTester(a.view, w, 600)
				tt.Frame()
				// K8s is the one label only the bar draws, so it names the row.
				barY := mustBox(t, tt, "K8s").Y
				var prev ui.Rect
				checked := 0
				for i, label := range tc.labels {
					r := mustBox(t, tt, label)
					if r.Y != barY {
						continue
					}
					if r.W < 4 || r.H < 4 {
						t.Errorf("segment %q has no visible box: %.0fx%.0f", label, r.W, r.H)
					}
					if r.X+r.W > float32(w)-gapWide+1 {
						t.Errorf("segment %q runs past the page padding: %.0f in a %d wide window",
							label, r.X+r.W, w)
					}
					if checked > 0 && r.X < prev.X+prev.W {
						t.Errorf("segment %q at %.0f overlaps the one before it, which ends at %.0f",
							label, r.X, prev.X+prev.W)
					}
					prev, checked = r, checked+1
					_ = i
				}
				if checked < 4 {
					t.Fatalf("only %d of the 8 segments were on the bar row at y=%.0f: %v",
						checked, barY, tt.Texts())
				}
				// The last segment is the one the bar's width is read from: it
				// has to be inside the window, not clipped at its right edge.
				last := mustBox(t, tt, tc.last)
				if last.Y != barY {
					t.Fatalf("%q is not on the bar row (y=%.0f, bar at %.0f)", tc.last, last.Y, barY)
				}
				if last.X+last.W > float32(w)-gapWide+1 {
					t.Errorf("the bar overflows: %q ends at %.0f in a %d wide window",
						tc.last, last.X+last.W, w)
				}
			})
		}
	}
}

// The container table: the header columns line up with the cells under them,
// the fold column is the width of its chevron in header and row alike, the
// image column keeps a width of its own at 780, and the actions a row opens
// stay inside the page padding at every width.
func TestContainerTableLineUpAtEveryWidth(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"780x600", 780, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			a, _ := containersPage(t, containerTabList, "")
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()

			ports := mustBox(t, tt, "端口")
			portsCell := mustBox(t, tt, "0.0.0.0:6379->6379/tcp")
			if portsCell.X != ports.X || portsCell.W != ports.W {
				t.Errorf("端口 column: header at %.0f..%.0f, cell at %.0f..%.0f",
					ports.X, ports.X+ports.W, portsCell.X, portsCell.X+portsCell.W)
			}
			created := mustBox(t, tt, "创建")
			createdCell := mustBox(t, tt, "2024-05-02")
			if createdCell.X != created.X || createdCell.W != created.W {
				t.Errorf("创建 column: header at %.0f..%.0f, cell at %.0f..%.0f",
					created.X, created.X+created.W, createdCell.X, createdCell.X+createdCell.W)
			}
			// No 操作 column: the row ends in the fold column, whose chevron
			// takes the width the header leaves empty for it.
			if _, ok := tt.Find("操作"); ok {
				t.Errorf("the table still carries an 操作 column")
			}
			chev := mustBox(t, tt, "▸")
			if chev.W != panelsChevronW {
				t.Errorf("the fold column is %.0f wide, want %.0f", chev.W, float32(panelsChevronW))
			}
			img := mustBox(t, tt, "redis:7")
			if img.W < 20 {
				t.Errorf("the image column collapsed: redis:7 is %.0f wide", img.W)
			}
			if img.X+img.W > chev.X {
				t.Errorf("the image cell runs into the fold column: %.0f vs %.0f", img.X+img.W, chev.X)
			}

			// The actions live in the panel a click opens under the row, and
			// they fit the page at this width.
			ctExpandRow(t, tt, "redis")
			for _, label := range containerRowLabels {
				r := mustBox(t, tt, label)
				if r.W < 20 {
					t.Errorf("%q is squeezed to %.0fpx wide", label, r.W)
				}
				if r.X+r.W > float32(sz.w)-gapWide+1 {
					t.Errorf("%q ends at %.0f, past the page padding of a %d wide window",
						label, r.X+r.W, sz.w)
				}
			}
			checkPageInsideWindow(t, tt, sz.w, sz.h)
		})
	}
}

// The same table in English: the labels are wider (Restart, Delete, More), so
// the panel's action row has to hold them inside the page.
func TestContainerTableFitsInEnglish(t *testing.T) {
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	for _, sz := range []struct {
		name string
		w, h int
	}{{"900x600", 900, 600}, {"780x600", 780, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			a, _ := containersPage(t, containerTabList, "")
			setLanguage("en")
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()
			if _, ok := tt.Find("Actions"); ok {
				t.Errorf("the table still carries an Actions column")
			}
			ctExpandRow(t, tt, "redis")
			for _, label := range []string{"Start", "Stop", "Restart", "Delete", "More", "Logs"} {
				r := mustBox(t, tt, label)
				if r.W < 20 {
					t.Errorf("%q is squeezed to %.0fpx wide", label, r.W)
				}
				if r.X+r.W > float32(sz.w)-gapWide+1 {
					t.Errorf("%q ends at %.0f, past the page padding of a %d wide window",
						label, r.X+r.W, sz.w)
				}
			}
			if img := mustBox(t, tt, "redis:7"); img.W < 20 {
				t.Errorf("the image column collapsed: redis:7 is %.0f wide", img.W)
			}
			checkPageInsideWindow(t, tt, sz.w, sz.h)
		})
	}
}

// The k8s table on a 780 wide window: the object name is the column that must
// survive (it was 0px wide, so no object could be found), the header lines up
// with the cells, and the panel an open row draws under itself keeps every verb
// of the row inside the window for pods, deployments and services.
func TestK8sTableKeepsTheObjectNameAtMinWidth(t *testing.T) {
	for _, tc := range []struct {
		resource string
		name     string
		actions  []string
	}{
		{"pods", "web-1", []string{"日志", "describe", "删除"}},
		{"deployments", "web", []string{"日志", "describe", "扩缩容", "滚动重启", "删除"}},
		{"services", "web", []string{"describe", "删除"}},
	} {
		for _, sz := range []struct {
			name string
			w, h int
		}{{"900x600", 900, 600}, {"780x600", 780, 600}} {
			t.Run(tc.resource+"/"+sz.name, func(t *testing.T) {
				a, tb := containersPage(t, containerTabK8s, "")
				tb.containerPane.extraState().k8sResource = tc.resource
				a.refreshK8s(tb)
				tt := ui.NewTester(a.view, sz.w, sz.h)
				tt.Frame()
				name := mustBox(t, tt, tc.name)
				if name.W < 20 {
					t.Errorf("the 名称 column collapsed: %q is %.0f wide", tc.name, name.W)
				}
				header := mustBox(t, tt, "名称")
				if header.X != name.X {
					t.Errorf("名称 header at %.0f, cell at %.0f", header.X, name.X)
				}
				// No 操作 column any more: the row is an entry with a chevron,
				// and the verbs appear in the panel under it once it is opened.
				if _, ok := tt.Find("操作"); ok {
					t.Fatalf("the table still carries a 操作 column: %v", tt.Texts())
				}
				for _, label := range tc.actions {
					if _, ok := tt.Find(label); ok {
						t.Errorf("%q is drawn in the collapsed row: %v", label, tt.Texts())
					}
				}
				openRowInTable(t, tt, tc.name)
				row := mustBox(t, tt, tc.name)
				for _, label := range tc.actions {
					r := mustBox(t, tt, label)
					if r.W < 20 {
						t.Errorf("%q is squeezed to %.0fpx wide", label, r.W)
					}
					if r.Y <= row.Y {
						t.Errorf("%q at y=%.0f is not under its row (row y=%.0f)", label, r.Y, row.Y)
					}
					if r.X < 0 || r.X+r.W > float32(sz.w) || r.Y+r.H > float32(sz.h) {
						t.Errorf("%q runs out of the %s window: at (%.0f,%.0f) %.0fx%.0f",
							label, sz.name, r.X, r.Y, r.W, r.H)
					}
				}
				checkPageInsideWindow(t, tt, sz.w, sz.h)
			})
		}
	}
}

// Every one of the eight sub views fits both windows: nothing is drawn outside
// the window, past the page padding, or clipped to no box at all.
func TestEveryContainerTabFitsTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"780x600", 780, 600}} {
		for _, tc := range probeTabs {
			t.Run(sz.name+"/"+tc.name, func(t *testing.T) {
				a, _ := zhProbePage(t, tc.tab)
				tt := ui.NewTester(a.view, sz.w, sz.h)
				checkPageInsideWindow(t, tt, sz.w, sz.h)
			})
		}
	}
}

// zhProbePage builds one sub view with every list filled, in Chinese (the
// probe helpers of this file pin nothing: the tables are read back through the
// canned output of containerLayoutRun).
func zhProbePage(t *testing.T, tab containerTab) (*App, *terminalTab) {
	t.Helper()
	old := currentLanguage()
	setLanguage("zh")
	t.Cleanup(func() { setLanguage(old) })
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerKubeProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return containerLayoutRun(cmd), nil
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
	case containerTabOverview:
		a.refreshOverview(tb)
	case containerTabNetwork, containerTabVolume, containerTabConfig:
		a.refreshResources(tb)
	}
	return a, tb
}

// containerLayoutRun answers the reads of the pane with one row per table, so
// every sub view has something to lay out.
func containerLayoutRun(cmd string) string {
	switch {
	case strings.HasPrefix(cmd, "kubectl get pods"):
		return "NAMESPACE   NAME    READY   STATUS             RESTARTS   AGE\n" +
			"prod        web-1   1/1     Running            0          5d\n" +
			"prod        web-2   0/1     CrashLoopBackOff   7          2d\n"
	case strings.HasPrefix(cmd, "kubectl get deployments"), strings.HasPrefix(cmd, "kubectl get services"),
		strings.HasPrefix(cmd, "kubectl get nodes"), strings.HasPrefix(cmd, "kubectl get pods -A"),
		strings.HasPrefix(cmd, "kubectl cluster-info"), strings.HasPrefix(cmd, "kubectl get statefulsets"),
		strings.HasPrefix(cmd, "kubectl get daemonsets"):
		return "NAMESPACE   NAME   READY   UP-TO-DATE   AVAILABLE   AGE\nprod        web    2/2     2            2           5d\n"
	case strings.Contains(cmd, " info"):
		return "Server Version: 24.0.5\nStorage Driver: overlay2\nContainers: 12\n Running: 10\n Paused: 0\n Stopped: 2\nImages: 33\nCPUs: 4\nTotal Memory: 15.6GiB\nOperating System: Ubuntu 22.04\n"
	case strings.Contains(cmd, "system df"):
		return "TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE\nImages          33        12        4.2GB     2.1GB (50%)\n"
	case strings.Contains(cmd, " logs "):
		return "line one\nline two\n"
	case strings.Contains(cmd, " images "):
		return "sha256:3f8a1b2c9d0e4f5a\tnginx:1.25\t187MB\n"
	case strings.Contains(cmd, " compose ls"):
		return guiComposeLSFixture
	case strings.Contains(cmd, " network ls "):
		return guiNetworksFixture
	case strings.Contains(cmd, " volume ls "):
		return guiVolumesFixture
	case strings.Contains(cmd, " config ls "):
		return guiConfigsFixture
	case strings.Contains(cmd, " ps "):
		return guiContainerFixture
	}
	return ""
}

// At 900x600 the Compose tab used to show its two form cards and 24px of table:
// no project row at all. The card merge leaves the table rows on screen with the
// 按目录操作 field still on the page.
func TestComposeTabShowsItsProjectsAtShortWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			a, _ := containersPage(t, containerTabCompose, "")
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()
			for _, project := range []string{"web", "blog"} {
				r := mustBox(t, tt, project)
				if r.H < 14 {
					t.Errorf("project %q has %.0fpx of height at %s: the table is squeezed away", project, r.H, sz.name)
				}
				if r.Y+r.H > float32(sz.h) {
					t.Errorf("project %q is below the window at %s: %.0f", project, sz.name, r.Y+r.H)
				}
			}
			// The directory field and its label are still there, in the same
			// card as 新建编排.
			for _, label := range []string{"新建编排", "按目录操作", "项目目录"} {
				mustBox(t, tt, label)
			}
			checkPageInsideWindow(t, tt, sz.w, sz.h)
		})
	}
}

// At 900x600 an open row's log is drawn inside the panel under the row, in its
// own capped box: the log used to be a card at the foot of the page that took a
// fixed 150px, and the rows must stay on screen either way.
func TestContainerListKeepsItsRowsWhileTheLogIsOpen(t *testing.T) {
	a, _ := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 900, 600)
	ctExpandRow(t, tt, "redis")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	row := mustBox(t, tt, "redis")
	if row.H < 14 {
		t.Errorf("the container row is %.0fpx tall with a log open at 900x600", row.H)
	}
	if row.Y+row.H > 600 {
		t.Errorf("the container row is below the window: %.0f", row.Y+row.H)
	}
	for _, want := range []string{"日志 · redis", "line one"} {
		r := mustBox(t, tt, want)
		if r.Y+r.H > 600 {
			t.Errorf("%q is below the window: %.0f", want, r.Y+r.H)
		}
		if r.Y < row.Y+row.H-1 {
			t.Errorf("%q (y=%.0f) is not under the row it belongs to (y=%.0f..%.0f)", want, r.Y, row.Y, row.Y+row.H)
		}
	}
}

// The confirmation strip shows the whole command: a kubeconfig path does not
// fit one line at 780, so the command wraps inside the strip (and the buttons
// stay beside it, inside the window).
func TestConfirmStripWrapsALongCommandAtMinWidth(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerKubeProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return containerLayoutRun(cmd), nil
	})
	a := containerTabApp(tb)
	a.showContainer(tb)
	tb.containerPane.tab = containerTabK8s
	a.refreshK8s(tb)
	cp := &tb.containerPane
	cp.extraState().k8sResource = "deployments"
	kube := "/home/ops/.kube/config-prod-eu-central-1-cluster"
	cp.setPendingWrite(&guiPendingWrite{kind: "k8s", action: "rollout_restart", resource: "deployments",
		name: "web-frontend", ns: "prod", kube: kube})
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}, {"780x600", 780, 600}} {
		t.Run(sz.name, func(t *testing.T) {
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()
			text := fmt.Sprintf("确认执行：kubectl rollout restart deployments/web-frontend -n 'prod' --kubeconfig '%s'", kube)
			txt := mustBox(t, tt, text)
			yes := mustBox(t, tt, "确认")
			no := mustBox(t, tt, "取消")
			if txt.X+txt.W > no.X {
				t.Errorf("the command runs into the buttons: text ends at %.0f, 取消 starts at %.0f",
					txt.X+txt.W, no.X)
			}
			if txt.H > 3*16+6 {
				t.Errorf("the command is %.0f tall: more than the three lines it may wrap to", txt.H)
			}
			// Below 1200 the command does not fit one line: it has to wrap
			// rather than be cut off, or the human cannot read what is run.
			if sz.w < 1200 && txt.H < 24 {
				t.Errorf("the command is %.0f tall at %s: it was cut to one line instead of wrapping",
					txt.H, sz.name)
			}
			if no.X+no.W > float32(sz.w)-gapWide+1 || yes.X+yes.W > no.X {
				t.Errorf("the buttons overflow the strip: 确认 %.0f..%.0f, 取消 %.0f..%.0f",
					yes.X, yes.X+yes.W, no.X, no.X+no.W)
			}
		})
	}
}

// An open form must not push the page out of the window. 创建容器 is ~330px
// tall: in a 900 tall window the list stays below it, and in a 600 tall one the
// form takes the page alone (capped and scrolling inside itself) instead of
// leaving a list that is drawn past the bottom edge.
func TestOpenFormStaysInsideTheWindow(t *testing.T) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1200x900", 1200, 900}, {"900x600", 900, 600}} {
		t.Run("create/"+sz.name, func(t *testing.T) {
			a, _ := containersPage(t, containerTabList, "")
			tt := ui.NewTester(a.view, sz.w, sz.h)
			tt.Frame()
			if err := tt.Click("创建容器"); err != nil {
				t.Fatalf("click 创建容器: %v", err)
			}
			tt.Frame()
			for _, label := range []string{"创建容器（run -d）", "镜像名", "收起"} {
				r := mustBox(t, tt, label)
				if r.Y+r.H > float32(sz.h) {
					t.Errorf("%q is below the window: %.0f", label, r.Y+r.H)
				}
			}
			// No text of the pane may be drawn past the bottom edge.
			for _, p := range layoutProbes(t, tt) {
				if p.r.Y+p.r.H > float32(sz.h) {
					t.Errorf("%q is drawn past the bottom of the window: %.0f", p.text, p.r.Y+p.r.H)
				}
			}
		})
	}
	t.Run("compose create/900x600", func(t *testing.T) {
		a, _ := containersPage(t, containerTabCompose, "")
		tt := ui.NewTester(a.view, 900, 600)
		tt.Frame()
		if err := tt.Click("新建项目"); err != nil {
			t.Fatalf("click 新建项目: %v", err)
		}
		tt.Frame()
		for _, label := range []string{"新建编排", "项目目录", "收起"} {
			r := mustBox(t, tt, label)
			if r.Y+r.H > 600 {
				t.Errorf("%q is below the window: %.0f", label, r.Y+r.H)
			}
		}
		for _, p := range layoutProbes(t, tt) {
			if p.r.Y+p.r.H > 600 {
				t.Errorf("%q is drawn past the bottom of the window: %.0f", p.text, p.r.Y+p.r.H)
			}
		}
	})
}

// The list card carries a head like the 网络 / 存储卷 / 配置 cards do: a title and
// a one line summary of what is in the table.
func TestContainerListHeadSummarisesTheList(t *testing.T) {
	a, _ := containersPage(t, containerTabList, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{"容器列表", "共 2 个 · 运行中 1 个"} {
		if !tt.HasText(want) {
			t.Errorf("the list head misses %q: %v", want, tt.Texts())
		}
	}
	// The head sits above the filter and the column titles.
	if mustBox(t, tt, "容器列表").Y > mustBox(t, tt, "筛选").Y {
		t.Error("the list head must be the first line of the card")
	}
	// A host with no containers says so without a summary line.
	tb := &terminalTab{id: 2, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
		return "", nil
	})
	a2 := containerTabApp(tb)
	a2.showContainer(tb)
	tt2 := ui.NewTester(a2.view, 1200, 900)
	tt2.Frame()
	if !tt2.HasText("容器列表") || tt2.HasText("共 0 个") {
		t.Fatalf("an empty list must keep its title and drop the summary: %v", tt2.Texts())
	}
}

// Every sub view's read stamps the page header: 更新于 used to be the container
// list's clock, so 刷新 on the Compose / K8s / resource tabs looked like it did
// nothing.
func TestHeaderTimestampFollowsTheTabItself(t *testing.T) {
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, tc := range []struct {
		name string
		tab  containerTab
		read func(a *App, tb *terminalTab)
	}{
		{"compose", containerTabCompose, func(a *App, tb *terminalTab) { a.refreshCompose(tb) }},
		{"k8s", containerTabK8s, func(a *App, tb *terminalTab) { a.refreshK8s(tb) }},
		{"network", containerTabNetwork, func(a *App, tb *terminalTab) { a.refreshResources(tb) }},
		{"overview", containerTabOverview, func(a *App, tb *terminalTab) { a.refreshOverview(tb) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tb := zhProbePage(t, tc.tab)
			cp := &tb.containerPane
			cp.lastRefresh = old
			tc.read(a, tb)
			if !cp.lastRefresh.After(old) {
				t.Fatalf("the %s read left 更新于 at %v: the header still shows another tab's clock",
					tc.name, cp.lastRefresh)
			}
		})
	}
}

// The page header says 执行中… while a confirmed write runs and 读取中… only for
// a read: cp.busy covers both, and calling a write a read made the header name
// the wrong thing. A read is said once, in the header, not again in the list
// card's head.
func TestHeaderSaysApplyingWhileAWriteRuns(t *testing.T) {
	a, tb := containersPage(t, containerTabList, "")
	cp := &tb.containerPane
	cp.busy = true
	cp.extraState().writeBusy = true
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("执行中…") {
		t.Fatalf("a write in flight is not named: %v", tt.Texts())
	}
	if tt.HasText("读取中…") {
		t.Fatalf("a write in flight must not be called a read: %v", tt.Texts())
	}
	cp.extraState().writeBusy = false
	tt.Frame()
	if tt.HasText("执行中…") {
		t.Fatalf("the write state outlived the write: %v", tt.Texts())
	}
	n := 0
	for _, s := range tt.Texts() {
		if s == "读取中…" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("a read of the list says 读取中… %d times, want once: %v", n, tt.Texts())
	}
}

// A resource card says 读取中… once: the head of the card says it, the body
// does not repeat the same line a second time.
func TestResourceTabsSayReadingOnce(t *testing.T) {
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), func(cmd string) (string, error) {
		return guiNetworksFixture, nil
	})
	nv := tb.containerPane.netVolState()
	nv.net.busy = true
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	n := 0
	for _, s := range tt.Texts() {
		if s == "读取中…" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the card says 读取中… %d times, want once: %v", n, tt.Texts())
	}
}
