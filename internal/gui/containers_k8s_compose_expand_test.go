package gui

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The K8s table lists objects only: a row is an entry with a chevron, the panel
// opened under it carries its 日志 / describe / changing verbs, and logs and
// describe are read only when their button is pressed — the output appears
// under that same row, never in a card at the bottom of the page.
func TestK8sRowOpensItsPanelUnderItself(t *testing.T) {
	a, tb := containersPage(t, containerTabK8s, "")
	ex := tb.containerPane.extraState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Collapsed by default: no action button, no output, no open chevron.
	for _, gone := range []string{"日志", "describe", "删除"} {
		if countRowLabels(tt, gone) != 0 {
			t.Fatalf("a collapsed k8s row must not show %q: %v", gone, tt.Texts())
		}
	}
	if ex.k8sDetailFor != "" || tt.HasText("line one") || tt.HasText("Name: web-1") {
		t.Fatalf("a collapsed table must not show a view: %q %v", ex.k8sDetailFor, tt.Texts())
	}
	if countRowLabels(tt, "▸") == 0 || countRowLabels(tt, "▾") != 0 {
		t.Fatalf("collapsed rows must show ▸ only: %v", tt.Texts())
	}

	// A click on a pod's row opens its panel between that row and the next.
	openRowInTable(t, tt, "web-1")
	if ex.k8sDetailFor != "pods · prod/web-1" {
		t.Fatalf("open row = %q, want pods · prod/web-1 with its view closed", ex.k8sDetailFor)
	}
	row, _ := tt.Find("web-1")
	next, ok := tt.Find("web-2")
	if !ok {
		t.Fatalf("the second pod row is missing: %v", tt.Texts())
	}
	for _, want := range []string{"日志", "describe", "删除"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("the open panel misses %q: %v", want, tt.Texts())
		}
		if !(row.Y < r.Y && r.Y < next.Y) {
			t.Fatalf("%q at y=%.0f is not between the row (y=%.0f) and the next one (y=%.0f)",
				want, r.Y, row.Y, next.Y)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > 1200 || r.Y+r.H > 900 {
			t.Fatalf("%q runs out of the window: %+v", want, r)
		}
	}
	if countRowLabels(tt, "▾") == 0 {
		t.Fatal("the open row must show ▾")
	}

	// 日志 reads on demand: nothing was read before the press, and the output
	// sits under the same row and above the next one.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if ex.k8sDetailFor != "pods · prod/web-1 · logs" {
		t.Fatalf("state after 日志 = %q", ex.k8sDetailFor)
	}
	if !tt.HasText("输出 · pods · web-1 · logs") {
		t.Fatalf("the view has no heading: %v", tt.Texts())
	}
	line, ok := tt.Find("line one")
	if !ok {
		t.Fatalf("the log output is missing: %v", tt.Texts())
	}
	row, _ = tt.Find("web-1")
	next, _ = tt.Find("web-2")
	if !(row.Y < line.Y && line.Y < next.Y) {
		t.Fatalf("the log is not under its row: row y=%.0f log y=%.0f next y=%.0f",
			row.Y, line.Y, next.Y)
	}
	if line.X < 0 || line.X+line.W > 1200 || line.Y+line.H > 900 {
		t.Fatalf("the log runs out of the window: %+v", line)
	}

	// A second press on 日志 closes the view again; the row stays open.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志 again: %v", err)
	}
	tt.Frame()
	if ex.k8sDetailFor != "pods · prod/web-1" || tt.HasText("line one") {
		t.Fatalf("a second 日志 press must close the view: %q %v", ex.k8sDetailFor, tt.Texts())
	}
	if countRowLabels(tt, "▾") == 0 || countRowLabels(tt, "删除") == 0 {
		t.Fatalf("closing the view must keep the row open: %v", tt.Texts())
	}

	// describe opens its own view.
	if err := tt.Click("describe"); err != nil {
		t.Fatalf("click describe: %v", err)
	}
	tt.Frame()
	if ex.k8sDetailFor != "pods · prod/web-1 · describe" || !tt.HasText("Name: web-1") {
		t.Fatalf("describe view = %q %v", ex.k8sDetailFor, tt.Texts())
	}

	// A refresh re-reads the list: the view closes, the row stays open.
	a.refreshK8s(tb)
	tt.Frame()
	if ex.k8sDetailFor != "pods · prod/web-1" || tt.HasText("Name: web-1") {
		t.Fatalf("a refresh must close the view: %q %v", ex.k8sDetailFor, tt.Texts())
	}
}

// One row at a time is open: opening another row closes the row before it and
// its logs / describe view, a second click on the open row closes it, and
// switching the resource kind closes everything.
func TestK8sRowsExpandOneAtATime(t *testing.T) {
	a, tb := containersPage(t, containerTabK8s, "")
	ex := tb.containerPane.extraState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	openRowInTable(t, tt, "web-1")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if !tt.HasText("line one") {
		t.Fatalf("the log output is missing: %v", tt.Texts())
	}

	// The second row opens; the first row and its log go with it.
	openRowInTable(t, tt, "web-2")
	if ex.k8sDetailFor != "pods · prod/web-2" {
		t.Fatalf("open row = %q, want web-2 with no view", ex.k8sDetailFor)
	}
	if tt.HasText("line one") || tt.HasText("输出 · ") {
		t.Fatalf("the first row's view stayed open: %v", tt.Texts())
	}
	row2, _ := tt.Find("web-2")
	del, ok := tt.Find("删除")
	if !ok || del.Y <= row2.Y {
		t.Fatalf("the second row has no panel under it: row y=%.0f 删除 y=%.0f (ok=%v)", row2.Y, del.Y, ok)
	}

	// A second click on the open row collapses it.
	openRowInTable(t, tt, "web-2")
	if ex.k8sDetailFor != "" || countRowLabels(tt, "删除") != 0 || countRowLabels(tt, "日志") != 0 {
		t.Fatalf("the row did not collapse: %q %v", ex.k8sDetailFor, tt.Texts())
	}

	// Switching the resource kind drops the open row and its view, and the
	// new kind agrees on the list after the read.
	openRowInTable(t, tt, "web-1")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if err := tt.Click("deployments"); err != nil {
		t.Fatalf("click deployments: %v", err)
	}
	tt.Frame()
	if ex.k8sResource != "deployments" {
		t.Fatalf("resource = %q", ex.k8sResource)
	}
	if ex.k8sDetailFor != "" || tt.HasText("line one") {
		t.Fatalf("switching the resource kept a row or its view: %q %v", ex.k8sDetailFor, tt.Texts())
	}
}

// The Compose table follows the same rule: rows are projects only, ps and logs
// read on demand into the panel under the project's own row, and a second
// press closes that view.
func TestComposeRowOpensItsPanelUnderItself(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	ex := tb.containerPane.extraState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	// Collapsed by default: no action button, no output.
	for _, gone := range []string{"ps", "日志", "up -d", "down", "重启"} {
		if countRowLabels(tt, gone) != 0 {
			t.Fatalf("a collapsed compose row must not show %q: %v", gone, tt.Texts())
		}
	}
	if ex.composeDetailFor != "" || ex.composeDetail != "" {
		t.Fatalf("a collapsed table must not have a view: %q %q", ex.composeDetailFor, ex.composeDetail)
	}
	if countRowLabels(tt, "▸") == 0 || countRowLabels(tt, "▾") != 0 {
		t.Fatalf("collapsed rows must show ▸ only: %v", tt.Texts())
	}

	// A click on the web row opens its panel between it and blog.
	openRowInTable(t, tt, "web")
	if ex.composeDetailFor != "web" {
		t.Fatalf("open row = %q", ex.composeDetailFor)
	}
	row, _ := tt.Find("web")
	next, ok := tt.Find("blog")
	if !ok {
		t.Fatalf("the second compose row is missing: %v", tt.Texts())
	}
	for _, want := range []string{"ps", "日志", "up -d", "down", "重启"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("the open panel misses %q: %v", want, tt.Texts())
		}
		if !(row.Y < r.Y && r.Y < next.Y) {
			t.Fatalf("%q at y=%.0f is not between the row (y=%.0f) and the next one (y=%.0f)",
				want, r.Y, row.Y, next.Y)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > 1200 || r.Y+r.H > 900 {
			t.Fatalf("%q runs out of the window: %+v", want, r)
		}
	}

	// ps reads on demand and its output sits under the same row.
	if err := tt.Click("ps"); err != nil {
		t.Fatalf("click ps: %v", err)
	}
	tt.Frame()
	if ex.composeDetailFor != "web · ps" {
		t.Fatalf("state after ps = %q", ex.composeDetailFor)
	}
	if !tt.HasText("输出 · web · ps") || !tt.HasText("redis") {
		t.Fatalf("the ps output is missing: %v", tt.Texts())
	}
	// 日志 switches the view to the log tail, under the same row.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if ex.composeDetailFor != "web · logs" {
		t.Fatalf("state after 日志 = %q", ex.composeDetailFor)
	}
	line, ok := tt.Find("line one")
	if !ok {
		t.Fatalf("the log output is missing: %v", tt.Texts())
	}
	row, _ = tt.Find("web")
	next, _ = tt.Find("blog")
	if !(row.Y < line.Y && line.Y < next.Y) {
		t.Fatalf("the log is not under its row: row y=%.0f log y=%.0f next y=%.0f",
			row.Y, line.Y, next.Y)
	}

	// A second press on 日志 closes the view; the row stays open.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志 again: %v", err)
	}
	tt.Frame()
	if ex.composeDetailFor != "web" || tt.HasText("line one") {
		t.Fatalf("a second 日志 press must close the view: %q %v", ex.composeDetailFor, tt.Texts())
	}
	if countRowLabels(tt, "▾") == 0 || countRowLabels(tt, "down") == 0 {
		t.Fatalf("closing the view must keep the row open: %v", tt.Texts())
	}

	// Opening the other project closes the web row; a second click on it
	// closes that one too.
	openRowInTable(t, tt, "blog")
	if ex.composeDetailFor != "blog" {
		t.Fatalf("open row = %q, want blog", ex.composeDetailFor)
	}
	blog, _ := tt.Find("blog")
	ps, ok := tt.Find("ps")
	if !ok || ps.Y <= blog.Y {
		t.Fatalf("blog has no panel under it: row y=%.0f ps y=%.0f (ok=%v)", blog.Y, ps.Y, ok)
	}
	openRowInTable(t, tt, "blog")
	if ex.composeDetailFor != "" || countRowLabels(tt, "ps") != 0 || countRowLabels(tt, "down") != 0 {
		t.Fatalf("the row did not collapse: %q %v", ex.composeDetailFor, tt.Texts())
	}

	// A refresh (compose ls re-read) closes the view but keeps the row open.
	openRowInTable(t, tt, "web")
	if err := tt.Click("ps"); err != nil {
		t.Fatalf("click ps: %v", err)
	}
	tt.Frame()
	a.refreshCompose(tb)
	tt.Frame()
	if ex.composeDetailFor != "web" || ex.composeDetail != "" {
		t.Fatalf("a refresh must close the view only: %q %q", ex.composeDetailFor, ex.composeDetail)
	}
}

// The write buttons of an open row still arm the same confirmation strip at the
// bottom of the page (the strip did not move), and 取消 leaves it clear.
func TestComposeAndK8sWritesStayPlanFirstFromThePanel(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	openRowInTable(t, tt, "web")
	tb.containerPane.extraState().composeDir = "/srv/web"
	tt.Frame()
	if err := tt.Click("down"); err != nil {
		t.Fatalf("click down: %v", err)
	}
	tt.Frame()
	if p := tb.containerPane.pendingWrite(); p == nil || p.kind != "compose" || p.action != "down" || p.name != "web" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：cd '/srv/web' && docker compose -p 'web' down") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatalf("取消 left the pending write: %+v", tb.containerPane.pendingWrite())
	}

	a2, tb2 := containersPage(t, containerTabK8s, "")
	tt2 := ui.NewTester(a2.view, 1200, 900)
	tt2.Frame()
	tb2.containerPane.extraState().k8sResource = "deployments"
	a2.refreshK8s(tb2)
	tt2.Frame()
	openRowInTable(t, tt2, "web")
	if err := tt2.Click("滚动重启"); err != nil {
		t.Fatalf("click 滚动重启: %v", err)
	}
	tt2.Frame()
	if p := tb2.containerPane.pendingWrite(); p == nil || p.kind != "k8s" || p.action != "rollout_restart" || p.name != "web" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt2.HasText("确认执行：kubectl rollout restart deployments/web") {
		t.Fatalf("the confirm strip is missing: %v", tt2.Texts())
	}
}

// #506 P1-1④: the 副本数 input of 扩缩容 sat in the form at the top of the page
// while the 扩缩容 button was in the row's panel. The input now opens under the
// row that was pressed, one row at a time, and 确定 arms the same scale write.
func TestK8sScaleInputOpensUnderItsRow(t *testing.T) {
	a, tb := containersPage(t, containerTabK8s, "")
	ex := tb.containerPane.extraState()
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	ex.k8sResource = "deployments"
	a.refreshK8s(tb)
	tt.Frame()

	// Nothing of 副本数 is on the page while every row is folded.
	if _, ok := tt.Find("副本数"); ok {
		t.Fatalf("副本数 is on the page while every row is folded: %v", tt.Texts())
	}
	top := mustFind(t, tt, "kubeconfig 路径")

	openRowInTable(t, tt, "web")
	if err := tt.Click("扩缩容"); err != nil {
		t.Fatalf("click 扩缩容: %v", err)
	}
	tt.Frame()
	if p := tb.containerPane.pendingWrite(); p != nil {
		t.Fatalf("扩缩容 armed the strip before 确定: %+v", p)
	}
	if ex.k8sDetailFor != "deployments · prod/web · "+k8sScaleView {
		t.Fatalf("open state = %q, want the scale form under the row", ex.k8sDetailFor)
	}
	row := mustFind(t, tt, "web")
	label := mustFind(t, tt, "副本数")
	if label.Y <= row.Y {
		t.Errorf("the 副本数 input (y=%.0f) is not under its row (y=%.0f)", label.Y, row.Y)
	}
	if label.Y <= top.Y {
		t.Errorf("the 副本数 input (y=%.0f) is still up in the page's form (y=%.0f)", label.Y, top.Y)
	}
	btns := mustFind(t, tt, "确定")
	if btns.Y <= row.Y {
		t.Errorf("确定 (y=%.0f) is not inside the panel under the row (y=%.0f)", btns.Y, row.Y)
	}

	// 取消 folds the form and keeps the row open, arming nothing.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if ex.k8sDetailFor != "deployments · prod/web" {
		t.Fatalf("after 取消: %q, want the row open with the form folded", ex.k8sDetailFor)
	}
	if _, ok := tt.Find("副本数"); ok {
		t.Fatalf("取消 left the input open: %v", tt.Texts())
	}

	// A second press on 扩缩容 opens it again; 确定 arms the scale command.
	if err := tt.Click("扩缩容"); err != nil {
		t.Fatalf("click 扩缩容 again: %v", err)
	}
	tt.Frame()
	ex.k8sReplicas = "3"
	if err := tt.Click("确定"); err != nil {
		t.Fatalf("click 确定: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil || p.kind != "k8s" || p.action != "scale" || p.name != "web" || p.replicas != "3" {
		t.Fatalf("pending = %+v", p)
	}
	if !tt.HasText("确认执行：kubectl scale deployments/web --replicas=3") {
		t.Fatalf("the confirm strip is missing: %v", tt.Texts())
	}
	if ex.k8sDetailFor != "deployments · prod/web" {
		t.Fatalf("after 确定: %q, want the form folded and the row open", ex.k8sDetailFor)
	}

	// A replica count that is not a number builds no command: the form keeps
	// its input and states the reason in the row's own panel, not at the top of
	// the page (#516 P1-5⑯).
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if err := tt.Click("扩缩容"); err != nil {
		t.Fatalf("click 扩缩容 again: %v", err)
	}
	tt.Frame()
	ex.k8sReplicas = "many"
	if err := tt.Click("确定"); err != nil {
		t.Fatalf("click 确定: %v", err)
	}
	tt.Frame()
	const badReplicas = "replicas must be a number"
	if ex.k8sDetail != badReplicas {
		t.Fatalf("the reason = %q, want %q in the row's own panel", ex.k8sDetail, badReplicas)
	}
	if got := tb.containerPane.err; got != "" {
		t.Fatalf("the reason is still the page-level error: %q", got)
	}
	if ex.k8sDetailFor != "deployments · prod/web · "+k8sScaleView {
		t.Fatalf("after a refused 确定: %q, want the form still open", ex.k8sDetailFor)
	}
	errRect := mustFind(t, tt, badReplicas)
	labelRect := mustFind(t, tt, "副本数")
	if errRect.Y <= labelRect.Y {
		t.Errorf("the reason (y=%.0f) is not under the input (y=%.0f)", errRect.Y, labelRect.Y)
	}
	if errRect.Y <= row.Y {
		t.Errorf("the reason (y=%.0f) is not inside the row's panel (row y=%.0f)", errRect.Y, row.Y)
	}
}

// #516 P1-5⑯: a 日志 / describe read that failed said so in one line at the top of
// the page. It is stated in the row's own output block now, where the output
// would have gone.
func TestK8sReadFailureStaysInItsRow(t *testing.T) {
	a, tb := containersPage(t, containerTabK8s, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	tb.containerPane.hooks.run = func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
		return "", errors.New("exit 1: forbidden")
	}

	openRowInTable(t, tt, "web-1")
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click 日志: %v", err)
	}
	tt.Frame()
	if got := tb.containerPane.err; got != "" {
		t.Fatalf("the read failure is still the page-level error: %q", got)
	}
	const want = "读取失败：exit 1: forbidden"
	if !tt.HasText(want) {
		t.Fatalf("the failure is not on screen: %v", tt.Texts())
	}
	errRect := mustFind(t, tt, want)
	row := mustFind(t, tt, "web-1")
	next := mustFind(t, tt, "web-2")
	if !(row.Y < errRect.Y && errRect.Y < next.Y) {
		t.Errorf("the failure (y=%.0f) is not inside its own row's panel (row y=%.0f, next y=%.0f)",
			errRect.Y, row.Y, next.Y)
	}
}
