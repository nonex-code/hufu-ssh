package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The three resource forms of the 容器 page — 网络 / 存储卷 / 配置 — refuse their
// input in their own card, under the fields that were refused: the page's error
// line (containerError, cp.err) is empty and nothing is armed. A fresh read
// clears the lines.
func TestResourceFormErrorsShowInTheirOwnCard(t *testing.T) {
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
	cp := &tb.containerPane
	nv := cp.netVolState()

	// 网络: a name with a space cannot be built.
	nv.netName = "app net"
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 (network): %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the network refusal went to the page's error line: %q", cp.err)
	}
	if nv.netErr == "" {
		t.Fatal("the network form did not keep its refusal")
	}
	head := mustBox(t, tt, "新建网络")
	if r := ctFormMsg(t, tt, nv.netErr); r.Y < head.Y {
		t.Errorf("the network refusal (y=%.0f) is above its own form (y=%.0f)", r.Y, head.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused network form armed the strip: %+v", cp.pendingWrite())
	}
	// Fixing the field lets the same click through and clears the line.
	nv.netName = "app-net"
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 (valid network): %v", err)
	}
	tt.Frame()
	if cp.pendingWrite() == nil || nv.netErr != "" {
		t.Fatalf("a valid network form: pending=%+v netErr=%q", cp.pendingWrite(), nv.netErr)
	}
	cp.setPendingWrite(nil)

	// 存储卷: an empty name, and a driver that is not a driver.
	if err := tt.Click("存储卷"); err != nil {
		t.Fatalf("click 存储卷: %v", err)
	}
	tt.Frame()
	nv.volName = ""
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 (volume): %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the volume refusal went to the page's error line: %q", cp.err)
	}
	if nv.volErr == "" {
		t.Fatal("the volume form did not keep its refusal")
	}
	head = mustBox(t, tt, "新建存储卷")
	if r := ctFormMsg(t, tt, nv.volErr); r.Y < head.Y {
		t.Errorf("the volume refusal (y=%.0f) is above its own form (y=%.0f)", r.Y, head.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused volume form armed the strip: %+v", cp.pendingWrite())
	}
	// 清理未使用 shares the card and its line.
	nv.volName = "app-data"
	tt.Frame()
	if err := tt.Click("清理未使用"); err != nil {
		t.Fatalf("click 清理未使用: %v", err)
	}
	tt.Frame()
	if nv.volErr != "" || cp.pendingWrite() == nil || cp.pendingWrite().action != "prune" {
		t.Fatalf("prune: volErr=%q pending=%+v", nv.volErr, cp.pendingWrite())
	}
	cp.setPendingWrite(nil)

	// 配置: a relative path is not a host path.
	if err := tt.Click("配置"); err != nil {
		t.Fatalf("click 配置: %v", err)
	}
	tt.Frame()
	nv.cfgName = "app-config"
	nv.cfgPath = ""
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click 创建 (config): %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the config refusal went to the page's error line: %q", cp.err)
	}
	if nv.cfgErr == "" {
		t.Fatal("the config form did not keep its refusal")
	}
	head = mustBox(t, tt, "新建配置")
	if r := ctFormMsg(t, tt, nv.cfgErr); r.Y < head.Y {
		t.Errorf("the config refusal (y=%.0f) is above its own form (y=%.0f)", r.Y, head.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused config form armed the strip: %+v", cp.pendingWrite())
	}
	// A read of the tab clears the lines: they are about the values typed
	// before it.
	a.refreshResources(tb)
	tt.Frame()
	if nv.cfgErr != "" || nv.netErr != "" || nv.volErr != "" {
		t.Fatalf("a refresh kept the form refusals: net=%q vol=%q cfg=%q", nv.netErr, nv.volErr, nv.cfgErr)
	}
}

// A resource row's 删除 that cannot be built says why in that row's own panel,
// under the button that asked; opening another row or a refresh drops it.
func TestResourceRowRemoveErrorShowsUnderItsRow(t *testing.T) {
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, " network ls "):
			return guiNetworksFixture, nil
		case strings.Contains(cmd, " volume ls "):
			return guiVolumesFixture, nil
		}
		return "", nil
	}
	a, tb := resourcePage(t, containerTabNetwork, dockerProbe(), run)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	cp := &tb.containerPane
	nv := cp.netVolState()

	openRowInTable(t, tt, "app-net")
	// A backend the command builder does not know: the remove command cannot
	// be built, while the table on screen is still the one already read.
	cp.backend = container.Backend("weird")
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if cp.err != "" {
		t.Fatalf("the row refusal went to the page's error line: %q", cp.err)
	}
	if nv.rowErr == "" || nv.rowErrFor != resourceRowKey(resNetwork, "app-net") {
		t.Fatalf("rowErr=%q for %q", nv.rowErr, nv.rowErrFor)
	}
	btn := mustBox(t, tt, "删除")
	if r := ctFormMsg(t, tt, nv.rowErr); r.Y < btn.Y-1 {
		t.Errorf("the row refusal (y=%.0f) is above the button that raised it (y=%.0f)", r.Y, btn.Y)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused remove armed the strip: %+v", cp.pendingWrite())
	}
	// Opening another row drops it: it belonged to the row that asked.
	msg := nv.rowErr
	openRowInTable(t, tt, "host-net")
	if nv.rowErr != "" || nv.rowErrFor != "" {
		t.Fatalf("opening another row kept the refusal: %q for %q", nv.rowErr, nv.rowErrFor)
	}
	if tt.HasText(msg) {
		t.Fatalf("the refusal is still on screen for another row: %v", tt.Texts())
	}
	// The same on the volume table, and a refresh drops it there too.
	cp.backend = container.BackendDocker
	if err := tt.Click("存储卷"); err != nil {
		t.Fatalf("click 存储卷: %v", err)
	}
	tt.Frame()
	openRowInTable(t, tt, "app-data")
	cp.backend = container.Backend("weird")
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 (volume): %v", err)
	}
	tt.Frame()
	if nv.rowErr == "" || nv.rowErrFor != resourceRowKey(resVolume, "app-data") || cp.err != "" {
		t.Fatalf("volume row: rowErr=%q for %q cp.err=%q", nv.rowErr, nv.rowErrFor, cp.err)
	}
	cp.backend = container.BackendDocker
	a.refreshResources(tb)
	tt.Frame()
	if nv.rowErr != "" || nv.rowErrFor != "" {
		t.Fatalf("a refresh kept the row refusal: %q for %q", nv.rowErr, nv.rowErrFor)
	}
}
