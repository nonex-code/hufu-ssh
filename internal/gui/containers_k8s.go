package gui

import (
	"context"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The K8s tab (#340): read-only `kubectl get` for pods / deployments / services
// (plus statefulsets and daemonsets), kubectl logs and kubectl describe, and
// the three changing verbs scale / rollout restart / delete. The changing ones
// go through the same confirmation strip as the container rows and then carry
// RequireApproval. The resource allowlists and the DNS-1123 name checks live in
// internal/container, and the kubeconfig is a path only — it is passed to the
// remote kubectl, never read or stored here.

// k8sResourceChoices is the resource switch on the K8s tab.
var k8sResourceChoices = []string{"pods", "deployments", "services", "statefulsets", "daemonsets"}

// k8sAvailable reports whether the probe found kubectl on this host. The list
// comes from the same probe the container tab ran (all three candidates),
// so a kubectl-only host still gets a working K8s tab.
func k8sAvailable(cp *containerPane) bool {
	for _, b := range cp.backendList {
		if b == container.BackendKubectl {
			return true
		}
	}
	return false
}

// refreshK8s reads the object list for the selected resource.
func (a *App) refreshK8s(tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.k8sBusy {
		return
	}
	if ex.k8sResource == "" {
		ex.k8sResource = k8sResourceChoices[0]
	}
	if !k8sAvailable(cp) {
		ex.k8sOut = ""
		ex.k8sErr = ""
		ex.k8sNote = tr("没有发现 kubectl：无法读取集群（安装后点『重新探测』）")
		a.invalidate()
		return
	}
	cmd, err := container.K8sGetCommand(ex.k8sResource, ex.k8sNamespace, "", ex.k8sKubeconfig)
	if err != nil {
		ex.k8sErr = err.Error()
		a.invalidate()
		return
	}
	ex.k8sBusy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()
	apply := func(out string, err error) {
		ex.k8sBusy = false
		if err != nil {
			ex.k8sOut = ""
			ex.k8sErr = err.Error()
			a.invalidate()
			return
		}
		ex.k8sErr = ""
		ex.k8sNote = ""
		ex.k8sOut = out
		a.invalidate()
	}
	work := func() (string, error) {
		return hooks.run(context.Background(), host, cmd, false, containerExecMaxBytes)
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		out, err := work()
		a.onMain(func() { apply(out, err) })
	}()
}

// runK8sRead runs kubectl logs or describe for the name in the input and shows
// the output in the detail area. Read-only.
func (a *App) runK8sRead(tb *terminalTab, action string) {
	cp := &tb.containerPane
	ex := cp.extraState()
	var (
		cmd string
		err error
	)
	switch action {
	case "logs":
		cmd, err = container.K8sLogsCommand(ex.k8sName, ex.k8sNamespace, "", 0, ex.k8sKubeconfig)
	default:
		cmd, err = container.K8sDescribeCommand(ex.k8sResource, ex.k8sName, ex.k8sNamespace, ex.k8sKubeconfig)
	}
	if err != nil {
		cp.err = err.Error()
		a.invalidate()
		return
	}
	ex.k8sDetail = ""
	ex.k8sDetailFor = ex.k8sResource + " · " + ex.k8sName + " · " + action
	host := tb.host
	hooks := a.containerHooks(tb)
	tail := action == "logs"
	maxBytes := int64(containerExecMaxBytes)
	if tail {
		maxBytes = containerLogMaxBytes
	}
	a.invalidate()
	apply := func(out string, err error) {
		if err != nil {
			cp.err = err.Error()
			a.invalidate()
			return
		}
		cp.err = ""
		ex.k8sDetail = out
		a.invalidate()
	}
	work := func() (string, error) {
		return hooks.run(context.Background(), host, cmd, tail, maxBytes)
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		out, err := work()
		a.onMain(func() { apply(out, err) })
	}()
}

// k8sWriteActions is the changing menu on the K8s tab.
func k8sWriteActions() []containerRowAction {
	return []containerRowAction{
		{"scale", "扩缩容"},
		{"rollout_restart", "滚动重启"},
		{"delete", "删除"},
	}
}

// containerK8sView renders the K8s tab.
func (a *App) containerK8sView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.k8sResource == "" {
		ex.k8sResource = k8sResourceChoices[0]
	}
	if ex.k8sNote != "" {
		ui.Text(c, ex.k8sNote).FontSize(fontSmall).TextColor(t.TextMuted)
		a.containerConfirm(c, t, tb)
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		for _, res := range k8sResourceChoices {
			res := res
			el := ui.ButtonBase(c.Key("ct:k8s:res:"+res)).Label(res).Tooltip(res).
				Height(controlH).Padding(8, 4).Radius(radiusTab)
			color := t.TextMuted
			if res == ex.k8sResource {
				color = t.Text
			}
			buttonText(c, el, res, color)
			if res == ex.k8sResource {
				el.Background(t.SurfacePressed)
			} else if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			if el.Clicked() && res != ex.k8sResource {
				ex.k8sResource = res
				a.refreshK8s(tb)
			}
		}
		ui.Spacer(c)
		if ex.k8sBusy {
			ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("命名空间")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:k8s:ns"), &ex.k8sNamespace).Placeholder(tr("留空 = 全部命名空间")).Width(150)
		ui.Text(c, tr("kubeconfig 路径")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:k8s:kubeconfig"), &ex.k8sKubeconfig).Placeholder(tr("留空 = 远端默认")).Grow(1)
	})
	if ex.k8sErr != "" {
		ui.Text(c, ex.k8sErr).FontSize(fontSmall).TextColor(t.Danger)
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("对象名")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:k8s:name"), &ex.k8sName).Placeholder(tr("例如 web-1")).Width(150)
		ui.Text(c, tr("副本数")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:k8s:replicas"), &ex.k8sReplicas).Placeholder("3").Width(60)
		for _, act := range append([]containerRowAction{{"logs", "日志"}, {"describe", "describe"}}, k8sWriteActions()...) {
			act := act
			el := ui.ButtonBase(c.Key("ct:k8s:do:"+act.action)).Label(tr(act.label)).Tooltip(tr(act.label)).
				Height(controlH).Padding(8, 4).Radius(radiusTab)
			buttonText(c, el, tr(act.label), t.Text)
			if el.Hovered() {
				el.Background(t.SurfaceHover)
			}
			if el.Clicked() {
				switch act.action {
				case "logs", "describe":
					a.runK8sRead(tb, act.action)
				default:
					a.armPendingWrite(tb, &guiPendingWrite{
						kind: "k8s", action: act.action, name: ex.k8sName, resource: ex.k8sResource,
						ns: ex.k8sNamespace, kube: ex.k8sKubeconfig, replicas: ex.k8sReplicas,
					})
				}
			}
		}
	})
	a.containerConfirm(c, t, tb)
	if ex.k8sOut == "" && ex.k8sErr == "" {
		ui.Text(c, tr("这里还没有读取到对象；点上方资源名或页头『刷新』读取")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		for _, line := range containerTextLines(ex.k8sOut, containerLogLines) {
			ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
		}
	})
	if ex.k8sDetailFor != "" {
		section(c, t, tr("输出 · ")+ex.k8sDetailFor)
		ui.Scroll(c).Grow(1).Children(func() {
			for _, line := range containerTextLines(ex.k8sDetail, containerLogLines) {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
			}
		})
	}
}
