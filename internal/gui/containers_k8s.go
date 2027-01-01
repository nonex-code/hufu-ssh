package gui

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The K8s tab (#340, redone in #29): read-only `kubectl get` for pods /
// deployments / services (plus statefulsets and daemonsets), kubectl logs and
// kubectl describe, and the three changing verbs scale / rollout restart /
// delete — all reached per object from the table row, not from a global form.
// The changing ones go through the same confirmation strip as the container
// rows and then carry RequireApproval. The resource allowlists and the DNS-1123
// name checks live in internal/container, and the kubeconfig is a path only —
// it is passed to the remote kubectl, never read or stored here.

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
	// A refresh re-reads the list: the logs / describe view under an open row
	// belongs to the list that was read before, so it closes here (the row
	// itself stays open if it is still in the answer).
	k8sCloseView(ex)
	if !k8sAvailable(cp) {
		ex.k8sOut = ""
		ex.k8sErr = ""
		ex.k8sDetailFor = ""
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
		cp.lastRefresh = time.Now()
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

// k8sTable is `kubectl get` output parsed into rows: the header names in order
// and one map per object keyed by header, so the table can show the columns
// that mean something for the resource and a row action can name its object.
type k8sTable struct {
	Header []string
	Rows   []map[string]string
}

// has reports whether the output carries a column: with -A every row has a
// NAMESPACE, with -n it does not.
func (k k8sTable) has(col string) bool {
	for _, h := range k.Header {
		if h == col {
			return true
		}
	}
	return false
}

// parseK8sGet reads `kubectl get <kind> [-A]` into a table. The header is
// upper-cased; "NODE SELECTOR" (daemonsets) is glued into one column so the
// fields of a row line up with the header. Rows without a NAME are dropped: an
// object without a name cannot be acted on. Pure, so the headless tests can
// pin the reading of every resource.
func parseK8sGet(out string) k8sTable {
	t := k8sTable{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.ReplaceAll(line, "NODE SELECTOR", "NODESELECTOR"))
		if len(fields) == 0 {
			continue
		}
		if t.Header == nil {
			for _, f := range fields {
				t.Header = append(t.Header, strings.ToUpper(f))
			}
			continue
		}
		row := map[string]string{}
		for i, name := range t.Header {
			if i < len(fields) {
				row[name] = fields[i]
			}
		}
		if row["NAME"] == "" {
			continue
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

// --- the open row -----------------------------------------------------------------
//
// The K8s table lists objects only: a click on a row opens its panel right under
// it (the actions of that object, and logs / describe on demand), a second click
// closes it, and one row at a time is open. The tab keeps that state in the two
// existing containerExtra fields (containerExtra lives in containers.go, shared
// with the other container tabs, so this table adds no field to it):
//
//	k8sDetailFor == ""                      every row is collapsed
//	k8sDetailFor == rowKey                  this row is open, no view shown
//	k8sDetailFor == rowKey + " · logs"      this row is open, kubectl logs shown
//	k8sDetailFor == rowKey + " · describe"  this row is open, kubectl describe shown
//	k8sDetailFor == rowKey + " · " + k8sScaleView  this row is open with the 扩缩容 form
//	k8sDetail    == the text of that view.

// k8sScaleView is the pseudo view of an open row showing the 扩缩容 form: the
// replicas count and its 确定 / 取消 live under the row whose 扩缩容 was
// pressed, not at the top of the page (#506 P1-1④). A count that builds no
// command states the reason in the same panel: the form keeps ex.k8sDetail for
// that while its view is k8sScaleView.
const k8sScaleView = "scale-form"

// k8sRowErrView is the pseudo view of an open row whose last action built no
// command (a replicas count that is not a number, say): the reason is stated
// under the row, not at the top of the page (#516 P1-5⑯).
const k8sRowErrView = "row-err"

// k8sRowKey names one object row: the resource, then the namespace followed by
// the name. The resource is one of the fixed switch values and names and
// namespaces are DNS-1123 labels, so neither part holds " · " or "/": the row
// key and the " · <action>" suffix cannot blur into each other.
func k8sRowKey(resource, name, namespace string) string {
	return resource + " · " + strings.TrimSpace(namespace) + "/" + name
}

// k8sOpenState reads the open row and its on-demand view (logs, describe or
// the 扩缩容 form; empty when the view is closed) out of the tab's state.
func k8sOpenState(ex *containerExtra) (key, view string) {
	s := ex.k8sDetailFor
	for _, act := range []string{"logs", "describe", k8sScaleView, k8sRowErrView} {
		if strings.HasSuffix(s, " · "+act) {
			return strings.TrimSuffix(s, " · "+act), act
		}
	}
	return s, ""
}

// k8sCloseView hides the on-demand view under the open row and drops its text;
// the open row itself stays open. A refresh runs it, so an old log cannot sit
// under a list that was just re-read.
func k8sCloseView(ex *containerExtra) {
	key, _ := k8sOpenState(ex)
	ex.k8sDetail = ""
	ex.k8sDetailFor = key
}

// k8sDetailTitle is the heading of the on-demand view under an open row.
func k8sDetailTitle(resource, name, action string) string {
	return resource + " · " + name + " · " + action
}

// runK8sRead runs kubectl logs or describe for one object of the table and
// shows the output in the panel under that object's open row. Read-only.
func (a *App) runK8sRead(tb *terminalTab, action, name, namespace string) {
	cp := &tb.containerPane
	ex := cp.extraState()
	var (
		cmd string
		err error
	)
	switch action {
	case "logs":
		cmd, err = container.K8sLogsCommand(name, namespace, "", 0, ex.k8sKubeconfig)
	default:
		cmd, err = container.K8sDescribeCommand(ex.k8sResource, name, namespace, ex.k8sKubeconfig)
	}
	if err != nil {
		// A read that cannot even be built says so in the row's own output
		// block (k8sRowReadFailed), not in a line at the top of the page.
		k8sRowReadFailed(ex, name, namespace, action, err)
		a.invalidate()
		return
	}
	ex.k8sDetail = ""
	// The view belongs to its open row: the row key plus the action, so the row
	// stays open while the view under it can close and open again.
	ex.k8sDetailFor = k8sRowKey(ex.k8sResource, name, namespace) + " · " + action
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
			k8sRowReadFailed(ex, name, namespace, action, err)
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

// k8sRowReadFailed states a failed 日志 / describe read of one object in that
// row's own output block: the block the output would have gone to, with the
// runtime's reason in it (#516 P1-5⑯).
func k8sRowReadFailed(ex *containerExtra, name, namespace, action string, err error) {
	ex.k8sDetail = tr("读取失败：") + err.Error()
	ex.k8sDetailFor = k8sRowKey(ex.k8sResource, name, namespace) + " · " + action
}

// k8sWriteActions is the changing menu on the K8s tab.
func k8sWriteActions() []containerRowAction {
	return []containerRowAction{
		{"scale", "扩缩容"},
		{"rollout_restart", "滚动重启"},
		{"delete", "删除"},
	}
}

// k8sScalable reports whether a resource kind takes a replica count; only
// those rows offer 扩缩容 and only they show the 副本数 field.
func k8sScalable(resource string) bool {
	switch resource {
	case "deployments", "statefulsets":
		return true
	}
	return false
}

// k8sRowActions is the per-object menu of a table row: the reads on every
// kind, and the changing verbs only where they mean something (a pod is not
// scaled and a service has no log), so no row offers a button that can only
// fail.
func k8sRowActions(resource string) []containerRowAction {
	reads := []containerRowAction{{"logs", "日志"}, {"describe", "describe"}}
	switch resource {
	case "pods":
		return []containerRowAction{{"logs", "日志"}, {"describe", "describe"}, {"delete", "删除"}}
	case "services":
		return []containerRowAction{{"describe", "describe"}, {"delete", "删除"}}
	case "daemonsets":
		return []containerRowAction{
			{"logs", "日志"}, {"describe", "describe"},
			{"rollout_restart", "滚动重启"}, {"delete", "删除"},
		}
	}
	return append(reads, k8sWriteActions()...)
}

// k8sColumn is one column of the object table: the kubectl column it reads,
// the header above it, its fixed width (0 with grow takes the rest) and
// whether its value is drawn as a state pill.
type k8sColumn struct {
	field  string
	header string
	width  float32
	grow   bool
	badge  bool
}

// Column widths of the object table. The fixed columns plus the gaps come to
// 344..488px by kind, so at the 780 minimum the name column still gets plenty
// of room (it used to collapse to zero and take the object names off the
// screen). The last column is the 22 DIP chevron that opens a row's panel.
const (
	ctNsW       = 84
	ctReadyW    = 56
	ctK8sStateW = 124
	ctIPW       = 92
	ctAgeW      = 40
)

// k8sColumns is the table layout for one resource: only the columns that mean
// something for that kind, so a pod does not show a service's columns and a
// service does not show a pod's READY.
func k8sColumns(resource string, hasNS bool) []k8sColumn {
	cols := []k8sColumn{{field: "NAME", header: tr("名称"), grow: true}}
	if hasNS {
		cols = append(cols, k8sColumn{field: "NAMESPACE", header: tr("命名空间"), width: ctNsW})
	}
	switch resource {
	case "pods":
		cols = append(cols,
			k8sColumn{field: "READY", header: tr("就绪"), width: ctReadyW},
			k8sColumn{field: "STATUS", header: tr("状态"), width: ctK8sStateW, badge: true},
		)
	case "deployments":
		cols = append(cols,
			k8sColumn{field: "READY", header: tr("就绪"), width: ctReadyW},
			k8sColumn{field: "AVAILABLE", header: tr("可用"), width: ctK8sStateW, badge: true},
		)
	case "statefulsets":
		cols = append(cols, k8sColumn{field: "READY", header: tr("就绪"), width: ctReadyW})
	case "daemonsets":
		cols = append(cols,
			k8sColumn{field: "DESIRED", header: tr("期望"), width: ctReadyW},
			k8sColumn{field: "READY", header: tr("就绪"), width: ctK8sStateW, badge: true},
		)
	case "services":
		cols = append(cols,
			k8sColumn{field: "TYPE", header: tr("服务类型"), width: ctK8sStateW, badge: true},
			k8sColumn{field: "CLUSTER-IP", header: tr("集群 IP"), width: ctIPW},
		)
	}
	return append(cols, k8sColumn{field: "AGE", header: tr("年龄"), width: ctAgeW})
}

// k8sStatusColor colours a state pill: Running / Active / Completed green,
// Pending / ContainerCreating / Terminating amber, CrashLoopBackOff / Error /
// ImagePullBackOff red, anything else (a count, a type) in the muted colour.
func k8sStatusColor(status string, t *ui.Theme) ui.Color {
	s := strings.ToLower(strings.TrimSpace(status))
	switch {
	case s == "":
		return t.TextMuted
	case strings.Contains(s, "crashloop"), strings.Contains(s, "error"), strings.Contains(s, "fail"),
		strings.Contains(s, "evicted"), strings.Contains(s, "oom"), strings.Contains(s, "imagepull"),
		strings.Contains(s, "unknown"):
		return t.Danger
	case strings.Contains(s, "pending"), strings.Contains(s, "terminating"), strings.Contains(s, "creating"),
		strings.Contains(s, "init"), strings.Contains(s, "notready"), strings.Contains(s, "unhealthy"),
		strings.Contains(s, "progress"):
		return t.Warning
	case strings.Contains(s, "running"), strings.Contains(s, "completed"), s == "active",
		s == "ready", s == "bound":
		return t.Success
	}
	return t.TextMuted
}

// containerK8sView renders the K8s tab: the resource switch as segmented tabs,
// the namespace and kubeconfig as a labelled form row, and the objects as a
// table whose rows carry their own reads and writes.
func (a *App) containerK8sView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.k8sResource == "" {
		ex.k8sResource = k8sResourceChoices[0]
	}
	if ex.k8sNote != "" {
		ctCard(c, t, 1).Children(func() {
			ctEmptyState(c, t, "server", ex.k8sNote,
				tr("在目标主机上装好 kubectl 后点右上『重新探测』"))
		})
		return
	}
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ctSegmented(c, t, func() {
				for _, res := range k8sResourceChoices {
					res := res
					active := res == ex.k8sResource
					el := ctSegment(c, t, "ct:k8s:res:"+res, res, active)
					if el.Clicked() && !active {
						ex.k8sResource = res
						// Another kind: no row of the old table is open any more.
						ex.k8sDetailFor = ""
						ex.k8sDetail = ""
						a.refreshK8s(tb)
					}
				}
			})
			ui.Spacer(c)
			if ex.k8sBusy {
				ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("命名空间")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:k8s:ns"), &ex.k8sNamespace).
				Placeholder(tr("留空 = 全部命名空间")).Width(ctNsW + 40)
			ui.Text(c, tr("kubeconfig 路径")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:k8s:kubeconfig"), &ex.k8sKubeconfig).
				Placeholder(tr("留空 = 远端默认")).Grow(1)
		})
		if ex.k8sErr != "" {
			ui.Text(c, ex.k8sErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		tab := parseK8sGet(ex.k8sOut)
		ui.Divider(c)
		if len(tab.Rows) == 0 {
			ctEmptyState(c, t, "server", tr("这里还没有读取到对象"),
				tr("点上方资源类型或页头『刷新』读取"))
			return
		}
		cols := k8sColumns(ex.k8sResource, tab.has("NAMESPACE") || strings.TrimSpace(ex.k8sNamespace) != "")
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			for _, col := range cols {
				ctColHeader(c, t, col.header, col.width, col.grow)
			}
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Scroll(c).Grow(1).Children(func() {
			for i, row := range tab.Rows {
				a.k8sRow(c, t, tb, ex, cols, row)
				if i < len(tab.Rows)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}

// k8sRow is one object of the table: its cells and the chevron that opens the
// row's panel. While the row is open, the panel under it carries the object's
// own actions (日志 / describe / the changing verbs the kind allows) and, once
// 日志 or describe was pressed, its output. The writes carry the row's own name
// and namespace, so a write always acts on the row it was pressed on.
func (a *App) k8sRow(c *ui.Context, t *ui.Theme, tb *terminalTab, ex *containerExtra, cols []k8sColumn, row map[string]string) {
	name := row["NAME"]
	ns := k8sRowNamespace(row, ex.k8sNamespace)
	key := k8sRowKey(ex.k8sResource, name, ns)
	openKey, view := k8sOpenState(ex)
	open := openKey == key
	clicked := panelsRow(c, t, "ct:k8s:row:"+key, open, func() {
		for _, col := range cols {
			val := row[col.field]
			if col.badge {
				color := k8sStatusColor(val, t)
				if col.field == "AVAILABLE" {
					color = k8sAvailableColor(row["READY"], val, t)
				}
				if col.grow {
					ui.Row(c).Grow(1).AlignItems(ui.Center).Children(func() {
						ctBadge(c, t, val, color, 0)
					})
				} else {
					ctBadge(c, t, val, color, col.width)
				}
				continue
			}
			val = k8sCellText(val)
			el := ui.Text(c, val).FontSize(fontSmall).SingleLine()
			switch col.field {
			case "NAME":
				el = el.Font(mono).TextColor(t.Text)
			case "AGE", "NAMESPACE", "CLUSTER-IP":
				el = el.Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
			}
			// A column that had to cut its value says the whole of it on
			// hover: the object name is the one thing on this table a human
			// cannot do without.
			if val != "" && val != "—" {
				el = el.Tooltip(val)
			}
			if col.grow {
				el = el.Grow(1)
			} else {
				el = el.Width(col.width)
			}
		}
	})
	if clicked {
		// One row open at a time: opening this one closes the row before it
		// and its logs / describe view.
		ex.k8sDetail = ""
		if open {
			ex.k8sDetailFor = ""
		} else {
			ex.k8sDetailFor = key
		}
		open = !open
		view = ""
		a.invalidate()
	}
	if !open {
		return
	}
	panelsExpand(c, t, func() {
		panelsActions(c, func() {
			for _, act := range k8sRowActions(ex.k8sResource) {
				act := act
				kind := ctButtonRow
				if act.action == "delete" {
					kind = ctButtonRowDanger
				}
				shown := view == act.action
				ctButton(c, t, "ct:k8s:"+ex.k8sResource+":"+name+":"+act.action, tr(act.label), kind, tr(act.label), func() {
					ex.k8sName = name
					switch act.action {
					case "logs", "describe":
						if shown {
							// A second press closes the view; the row stays open.
							ex.k8sDetail = ""
							ex.k8sDetailFor = key
							a.invalidate()
							return
						}
						a.runK8sRead(tb, act.action, name, ns)
					case "scale":
						// The replicas count is typed under this row, not at the
						// top of the page: a second press folds the form again.
						ex.k8sDetail = ""
						if shown {
							ex.k8sDetailFor = key
						} else {
							ex.k8sDetailFor = key + " · " + k8sScaleView
						}
						a.invalidate()
					default:
						// A write that builds no command says why under the row it
						// acts on; one that armed shows the strip instead.
						a.armPendingWriteFor(tb, &guiPendingWrite{
							kind: "k8s", action: act.action, name: name, resource: ex.k8sResource,
							ns: ns, kube: ex.k8sKubeconfig, replicas: ex.k8sReplicas,
						}, &ex.k8sDetail)
						if ex.k8sDetail != "" {
							ex.k8sDetailFor = key + " · " + k8sRowErrView
							a.invalidate()
						}
					}
				})
			}
		})
		switch view {
		case k8sScaleView:
			a.k8sScaleForm(c, t, tb, ex, name, ns, ex.k8sResource)
		case k8sRowErrView:
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
				ui.Text(c, ex.k8sDetail).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
			})
		case "":
		default:
			panelsDetail(c, t, tr("输出 · ")+k8sDetailTitle(ex.k8sResource, name, view),
				strings.Join(containerTextLines(ex.k8sDetail, containerLogLines), "\n"))
		}
	})
}

// k8sScaleForm is the 扩缩容 input of one row: the replicas count and the two
// ways out of it, drawn in the open row's panel under its buttons (#506
// P1-1④). 确定 arms the same k8s scale write the button used to arm, so the
// confirmation strip still spells the command out before anything runs.
func (a *App) k8sScaleForm(c *ui.Context, t *ui.Theme, tb *terminalTab, ex *containerExtra, name, ns, resource string) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("副本数")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:k8s:replicas"), &ex.k8sReplicas).Placeholder("3").Width(60).
			Tooltip(tr("按这里的副本数扩缩容这一行"))
		ctButton(c, t, "ct:k8s:"+resource+":"+name+":scale:go", tr("确定"), ctButtonPrimary,
			tr("按这里的副本数执行扩缩容"), func() {
				ex.k8sName = name
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "k8s", action: "scale", name: name, resource: resource,
					ns: ns, kube: ex.k8sKubeconfig, replicas: ex.k8sReplicas,
				}, &ex.k8sDetail)
				// A count that builds no command keeps the form open, and the
				// reason is the line this form draws above its buttons.
				if ex.k8sDetail == "" {
					ex.k8sDetailFor = k8sRowKey(resource, name, ns)
				}
				a.invalidate()
			})
		ctButton(c, t, "ct:k8s:"+resource+":"+name+":scale:cancel", tr("取消"), ctButtonPlain,
			tr("收起输入框，不执行"), func() {
				ex.k8sDetail = ""
				ex.k8sDetailFor = k8sRowKey(resource, name, ns)
				a.invalidate()
			})
	})
	// The form's own reason, under the input it is about (#516 P1-5⑯).
	if ex.k8sDetail != "" {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, ex.k8sDetail).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
		})
	}
}

// k8sAvailableColor colors a deployment's AVAILABLE count against the READY
// ratio beside it: every replica available is green, fewer is amber, and a
// value that is not a count falls back to the plain state colour.
func k8sAvailableColor(ready, available string, t *ui.Theme) ui.Color {
	n, err := strconv.Atoi(strings.TrimSpace(available))
	if err != nil {
		return k8sStatusColor(available, t)
	}
	want := 0
	if i := strings.Index(ready, "/"); i > 0 {
		want, _ = strconv.Atoi(strings.TrimSpace(ready[i+1:]))
	}
	if want == 0 {
		return k8sStatusColor(available, t)
	}
	if n >= want {
		return t.Success
	}
	return t.Warning
}

// k8sRowNamespace is the namespace a row belongs to: the NAMESPACE column of
// an -A listing, or the namespace the list was filtered to. Empty means the
// command leaves -n out (kubectl's own default).
func k8sRowNamespace(row map[string]string, fallback string) string {
	if ns := strings.TrimSpace(row["NAMESPACE"]); ns != "" {
		return ns
	}
	return strings.TrimSpace(fallback)
}

// k8sCellText is what a missing column reads as.
func k8sCellText(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}
