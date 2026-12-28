package gui

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// inkIn counts how many pixels inside r are not the page background. It tells
// a drawn label from a name only assistive technology sees: a ButtonBase with
// a .Label but no text child reports its text through Find and Texts, yet
// paints nothing (issue #22).
func inkIn(img *image.RGBA, r ui.Rect) int {
	b := img.Bounds()
	bg := img.RGBAAt(b.Dx()-1, b.Dy()-1)
	x0, y0 := int(r.X), int(r.Y)
	x1, y1 := int(r.X+r.W), int(r.Y+r.H)
	ink := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			if img.RGBAAt(x, y) != bg {
				ink++
			}
		}
	}
	return ink
}

// TestPaneLabelsAreDrawn is the #22 regression: the band right under the pane
// title, and the other clickable rows of the monitor and container panes, must
// paint their text. They used to be ButtonBase + Label only, so the strip sat
// there empty of pixels while still taking its height and still taking clicks.
func TestPaneLabelsAreDrawn(t *testing.T) {
	check := func(t *testing.T, tt *ui.Tester, page string, labels []string) {
		t.Helper()
		tt.Frame()
		for _, label := range labels {
			r, ok := tt.Find(label)
			if !ok {
				t.Errorf("%s: %q is not in the tree", page, label)
				continue
			}
			if ink := inkIn(tt.Image(), r); ink == 0 {
				t.Errorf("%s: %q takes %.0fx%.0f at (%.0f,%.0f) but draws no pixel — a blank band (#22)",
					page, label, r.W, r.H, r.X, r.Y)
			}
		}
	}

	t.Run("monitor", func(t *testing.T) {
		tt := ui.NewTester(healthShotApp().view, 1200, 900)
		check(t, tt, "monitor", []string{
			// the range bar: the row under the 主机概览 title
			"实时", "1h", "24h", "7d", "全部",
			// the foldable group titles and the disk sort header further down
			"资源 ▾", "存储 ▾",
		})
	})

	t.Run("container", func(t *testing.T) {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		run := containerFakeRun(t)
		stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
			return run(cmd, tail, maxBytes)
		})
		a := containerTabApp(tb)
		a.showContainer(tb)
		tt := ui.NewTester(a.view, 1200, 900)
		check(t, tt, "container", []string{
			// the 容器 / 镜像 / Compose / K8s tab bar: the row under the 容器 · prod title
			"容器", "镜像", "Compose", "K8s",
			// the header actions and the container name column
			"刷新", "重新探测", "redis",
		})
		// The row's actions are drawn by the panel a click opens under the row
		// (the table itself lists entries only, containers.go).
		ctExpandRow(t, tt, "redis")
		check(t, tt, "container row panel", []string{"启动", "删除"})
	})

	// The Compose tab (issue #12) draws its row actions the same way, so they
	// get the same check.
	t.Run("container compose tab", func(t *testing.T) {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		stubContainerHooks(tb, dockerProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
			switch {
			case strings.HasPrefix(cmd, "docker compose ls"):
				return guiComposeLSFixture, nil
			}
			return "", nil
		})
		a := containerTabApp(tb)
		a.showContainer(tb)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if err := tt.Click("Compose"); err != nil {
			t.Fatalf("click Compose: %v", err)
		}
		tt.Frame()
		// The project row opens its panel: ps / logs / up / down live there.
		openRowInTable(t, tt, "web")
		check(t, tt, "compose", []string{"web", "日志", "up -d", "down"})
	})

	// The confirmation strip: 确认 / 取消, and the defensive branch where the
	// command cannot be built and only 取消 is offered.
	t.Run("container confirm strip", func(t *testing.T) {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		run := containerFakeRun(t)
		stubContainerHooks(tb, podmanProbe(), func(cmd string, tail bool, maxBytes int64) (string, error) {
			return run(cmd, tail, maxBytes)
		})
		a := containerTabApp(tb)
		a.showContainer(tb)
		tt := ui.NewTester(a.view, 1200, 900)

		tb.containerPane.setPendingWrite(&guiPendingWrite{kind: "container", action: "stop", name: "redis"})
		check(t, tt, "confirm strip", []string{"确认", "取消"})

		// A scale whose replicas do not parse leaves the strip with the error
		// and the one way out.
		tb.containerPane.setPendingWrite(&guiPendingWrite{kind: "k8s", action: "scale", name: "web", replicas: "abc"})
		check(t, tt, "confirm strip without a command", []string{"取消"})
	})
}
