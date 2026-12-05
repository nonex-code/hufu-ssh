package gui

// Host assets and bulk actions: the server list loads here, and A2 grows it
// with filtering, multi-select and the bulk exec/transfer dialogs.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// bootstrapInfo asks the freshly started agent for its host list and works out
// where its audit log lives.
func (a *App) bootstrapInfo(ctx context.Context, ag *agent.Agent) ([]proto.HostInfo, string) {
	select {
	case <-ag.Ready():
	case <-time.After(5 * time.Second):
		return nil, ""
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp := client.Call(pingCtx, a.opts.Endpoint, proto.Request{Op: proto.OpHosts, Source: proto.SourceGUI})

	audit := ag.Config().Defaults.AuditLog
	if audit == "" {
		if p, err := appdir.AuditLogPath(); err == nil {
			audit = p
		}
	}
	return resp.Hosts, audit
}

// hostAssets is the server manager's asset state. Main thread only, except
// while a batch worker is running: it reads the injected functions once and
// reports back through onMain.
type hostAssets struct {
	tagFilter   string
	groupFilter string
	selected    map[string]bool
	batch       batchState
	batchWin    *mygo.Window

	// Tests replace these; nil means the real agent/client.
	execFn   func(ctx context.Context, host, command string) proto.Response
	uploadFn func(ctx context.Context, host, local, remote string) (int64, error)
}

// batchState is the bulk dialog: exec and transfer share the layout and the
// target selection, so they share the state too.
type batchState struct {
	mode        string // exec | transfer
	command     string
	local       string
	remote      string
	concurrency int
	failFast    bool
	running     bool
	err         string
	report      daemon.BatchReport
}

func (a *App) selection() map[string]bool {
	if a.hostsUI.selected == nil {
		a.hostsUI.selected = map[string]bool{}
	}
	return a.hostsUI.selected
}

func (a *App) isSelected(alias string) bool { return a.selection()[alias] }

// hostCheckState is the per-row checkbox: on or off, never mixed.
func (a *App) hostCheckState(alias string) ui.CheckState {
	if a.isSelected(alias) {
		return ui.CheckOn
	}
	return ui.CheckOff
}

// groupCheckState is the section header's tri-state: every row on, every row
// off, or mixed while only some are selected.
func (a *App) groupCheckState(hosts []proto.HostInfo) ui.CheckState {
	if len(hosts) == 0 {
		return ui.CheckOff
	}
	n := 0
	for _, h := range hosts {
		if a.isSelected(h.Alias) {
			n++
		}
	}
	switch n {
	case 0:
		return ui.CheckOff
	case len(hosts):
		return ui.CheckOn
	default:
		return ui.CheckMixed
	}
}

// selectionCheckbox draws the manager's own box: CheckboxBase has no look, so
// the check mark (or the dash while mixed) is composed from theme tokens here.
func (a *App) selectionCheckbox(c *ui.Context, t *ui.Theme, key, label string, state *ui.CheckState) ui.Element {
	cb := ui.CheckboxStateBase(c.Key(key), state).Label(label).Tooltip(label).
		Width(18).Height(18)
	cb.Children(func() {
		switch *state {
		case ui.CheckOn:
			ui.Icon(c, icon("check")).Size(12, 12).TextColor(t.Accent)
		case ui.CheckMixed:
			ui.Box(c).Width(9).Height(2).Radius(1).Background(t.Accent)
		default:
			ui.Box(c).Width(12).Height(12).Border(1, t.Border).Radius(3)
		}
	})
	return cb
}

func (a *App) toggleHostSelected(alias string) {
	sel := a.selection()
	if sel[alias] {
		delete(sel, alias)
	} else {
		sel[alias] = true
	}
}

func (a *App) setHostSelected(alias string, on bool) {
	sel := a.selection()
	if on {
		sel[alias] = true
		return
	}
	delete(sel, alias)
}

func (a *App) clearSelection() { a.hostsUI.selected = map[string]bool{} }

// groupAllSelected reports whether every host in the section is selected.
func (a *App) groupAllSelected(hosts []proto.HostInfo) bool {
	if len(hosts) == 0 {
		return false
	}
	for _, h := range hosts {
		if !a.isSelected(h.Alias) {
			return false
		}
	}
	return true
}

// setGroupSelected is the group header's one-click select: every server in the
// section, across whatever name the group has.
func (a *App) setGroupSelected(hosts []proto.HostInfo, on bool) {
	for _, h := range hosts {
		a.setHostSelected(h.Alias, on)
	}
}

// selectMatching adds every host the filter matches to the selection. It is the
// "select by tag/group" action; aliases are a set, so selecting an overlapping
// group twice cannot duplicate a target.
func (a *App) selectMatching(hosts []proto.HostInfo, filter config.HostFilter) int {
	added := 0
	for _, h := range hosts {
		if filter.Match(protoHostMeta(h)) {
			if !a.isSelected(h.Alias) {
				a.setHostSelected(h.Alias, true)
				added++
			}
		}
	}
	return added
}

func (a *App) selectTagged(hosts []proto.HostInfo) int {
	tags := config.ParseTags(a.hostsUI.tagFilter)
	if len(tags) == 0 {
		return 0
	}
	return a.selectMatching(hosts, config.HostFilter{Tags: tags})
}

func (a *App) selectGrouped(hosts []proto.HostInfo) int {
	group := strings.TrimSpace(a.hostsUI.groupFilter)
	if group == "" {
		return 0
	}
	return a.selectMatching(hosts, config.HostFilter{Group: group})
}

// selectedAliases returns the selection in catalogue order, dropping aliases
// that no longer exist (deleted from another window, say). The map is a set,
// so a host selected from two different filters appears once.
func (a *App) selectedAliases() []string {
	sel := a.hostsUI.selected
	if len(sel) == 0 {
		return nil
	}
	hosts := a.snapshot().hosts
	out := make([]string, 0, len(sel))
	for _, h := range favoriteOrder(hosts, a.bookmarkOrder()) {
		if sel[h.Alias] {
			out = append(out, h.Alias)
		}
	}
	return out
}

func (a *App) selectedCount() int { return len(a.selectedAliases()) }

func protoHostMeta(h proto.HostInfo) config.HostMeta {
	return config.HostMeta{
		Alias: h.Alias,
		Addr:  h.Addr,
		User:  h.User,
		Group: h.Group,
		Notes: h.Notes,
		Tags:  h.Tags,
	}
}

// --- bulk actions ------------------------------------------------------------

// openBatch opens the bulk dialog in exec or transfer mode. It is a no-op head
// first when there is no window; tests render batchView directly.
func (a *App) openBatch(mode string) {
	a.hostsUI.batch = batchState{mode: mode, concurrency: daemon.DefaultBatchConcurrency}
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Close()
		a.hostsUI.batchWin = nil
	}
	if a.window() == nil {
		return
	}
	title := tr("批量执行")
	if mode == "transfer" {
		title = tr("批量传输")
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         title,
		Width:         760,
		Height:        640,
		MinWidth:      560,
		MinHeight:     460,
		DisableResize: false,
		Content:       ui.View(a.batchView),
	})
	setWindowIcon(win)
	a.hostsUI.batchWin = win
	win.OnClosed(func() {
		if a.hostsUI.batchWin == win {
			a.hostsUI.batchWin = nil
		}
	})
	win.Center()
	win.Focus()
}

func (a *App) closeBatch() {
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Close()
		a.hostsUI.batchWin = nil
	}
}

func (a *App) invalidateBatch() {
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Invalidate()
	}
	a.invalidateServers()
}

// startBatch validates the dialog, then runs the selection off the main thread.
func (a *App) startBatch() {
	st := &a.hostsUI.batch
	if st.running {
		return
	}
	if st.concurrency <= 0 {
		st.concurrency = daemon.DefaultBatchConcurrency
	}
	targets := a.selectedAliases()
	mode := st.mode
	command, local, remote := st.command, st.local, st.remote
	switch {
	case len(targets) == 0:
		st.err = tr("还没有选择主机：先勾选服务器，或按标签/分组全选。")
		a.invalidateBatch()
		return
	case mode == "transfer" && (strings.TrimSpace(local) == "" || strings.TrimSpace(remote) == ""):
		st.err = tr("批量传输需要本地路径和远端目录。")
		a.invalidateBatch()
		return
	case mode != "transfer" && strings.TrimSpace(command) == "":
		st.err = tr("命令不能为空。")
		a.invalidateBatch()
		return
	}
	st.err = ""
	st.report = daemon.BatchReport{}
	st.running = true
	opts := daemon.BatchOptions{Concurrency: st.concurrency, FailFast: st.failFast}
	a.invalidateBatch()

	go func() {
		var (
			report daemon.BatchReport
			err    error
		)
		if mode == "transfer" {
			report, err = a.runBatchTransferSync(context.Background(), targets, local, remote, opts)
		} else {
			report, err = a.runBatchExecSync(context.Background(), targets, command, opts)
		}
		a.onMain(func() {
			st.running = false
			if err != nil {
				st.err = err.Error()
			} else {
				st.report = report
			}
			a.invalidateBatch()
			a.invalidate()
		})
	}()
}

func (a *App) runBatchExecSync(ctx context.Context, targets []string, command string, opts daemon.BatchOptions) (daemon.BatchReport, error) {
	call := a.hostsUI.execFn
	ep := a.opts.Endpoint
	report, err := daemon.RunExec(ctx, targets, opts, func(ctx context.Context, host string) proto.Response {
		if call != nil {
			return call(ctx, host, command)
		}
		return client.Call(ctx, ep, proto.Request{
			Op:      proto.OpExec,
			Host:    host,
			Command: []string{command},
		})
	})
	report.Command = command
	return report, err
}

func (a *App) runBatchTransferSync(ctx context.Context, targets []string, local, remote string, opts daemon.BatchOptions) (daemon.BatchReport, error) {
	report, err := daemon.RunTasks(ctx, targets, opts, func(ctx context.Context, host string) daemon.BatchResult {
		n, uerr := a.uploadToHost(ctx, host, local, remote)
		row := daemon.BatchResult{Host: host, Status: daemon.BatchOK, Bytes: n}
		if uerr != nil {
			row.Status = daemon.BatchFailed
			row.ErrorCode = proto.ErrTransfer
			row.Error = uerr.Error()
		}
		return row
	})
	report.Op = proto.OpUpload
	report.Command = local + " → " + remote
	return report, err
}

func (a *App) uploadToHost(ctx context.Context, host, local, remote string) (int64, error) {
	if a.hostsUI.uploadFn != nil {
		return a.hostsUI.uploadFn(ctx, host, local, remote)
	}
	ag := a.agentRef()
	if ag == nil {
		return 0, errors.New(tr("agent 未就绪"))
	}
	f, err := ag.OpenFiles(ctx, host)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Upload(ctx, local, remote, daemon.Transfer{Resume: true, Retries: 2})
}

func batchStatusLabel(status string) string {
	switch status {
	case daemon.BatchOK:
		return tr("成功")
	case daemon.BatchFailed:
		return tr("失败")
	case daemon.BatchSkipped:
		return tr("跳过")
	case daemon.BatchCancelled:
		return tr("已取消")
	}
	return status
}

// --- the dialog --------------------------------------------------------------

func (a *App) batchView(c *ui.Context) {
	t := a.applyTheme(c)
	st := &a.hostsUI.batch
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !st.running {
			a.closeBatch()
		}
	})

	transfer := st.mode == "transfer"
	title := tr("批量执行")
	primary := tr("开始执行")
	if transfer {
		title = tr("批量传输")
		primary = tr("开始上传")
	}
	targets := a.selectedAliases()

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		ui.Row(c).Padding(20, 16).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fontPage).Bold()
			ui.Textf(c, tr("目标主机 · %d"), len(targets)).FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Spacer(c)
			if st.running {
				ui.Text(c, tr("执行中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
		ui.Divider(c)

		ui.Scroll(c).Grow(1).Padding(gapWide, gapWide, gapMid, gapWide).Gap(gapMid).Children(func() {
			ui.Text(c, tr("执行前确认目标清单")).FontSize(fontSmall).TextColor(t.TextMuted)
			if len(targets) == 0 {
				ui.Text(c, tr("还没有选择主机：先勾选服务器，或按标签/分组全选。")).
					FontSize(fontBody).TextColor(t.Danger)
			} else {
				ui.Column(c).Gap(2).Children(func() {
					for _, h := range a.selectedHostInfos() {
						ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
							ui.Text(c, h.Alias).FontSize(fontBody).Bold()
							ui.Text(c, h.User+"@"+h.Addr).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted)
							if len(h.Tags) > 0 {
								ui.Text(c, strings.Join(h.Tags, " ")).FontSize(fontMicro).TextColor(t.Accent)
							}
							if h.Group != "" {
								ui.Text(c, h.Group).FontSize(fontMicro).TextColor(t.TextMuted)
							}
						})
					}
				})
			}

			if transfer {
				a.field(c, t, tr("本地路径"), func() ui.Element {
					return ui.TextInput(c.Key("batch:local"), &st.local).Placeholder("/tmp/app.tar.gz")
				})
				a.field(c, t, tr("远端目录"), func() ui.Element {
					return ui.TextInput(c.Key("batch:remote"), &st.remote).Placeholder("/srv/app")
				})
			} else {
				a.field(c, t, tr("命令"), func() ui.Element {
					return ui.TextInput(c.Key("batch:command"), &st.command).Placeholder("uptime")
				})
			}

			conc := float64(st.concurrency)
			ui.Row(c).Gap(gapMid).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(140).Gap(4).Children(func() {
					ui.Text(c, tr("并发上限")).FontSize(fontSmall).TextColor(t.TextMuted)
					if ui.NumberInput(c.Key("batch:conc"), &conc, 1, 32, 1).Changed() {
						st.concurrency = int(conc)
					}
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, tr("失败策略")).FontSize(fontSmall).TextColor(t.TextMuted)
					ui.Checkbox(c.Key("batch:failfast"), &st.failFast, tr("失败即停（fail-fast）"))
				})
			})

			if st.err != "" {
				ui.Text(c, st.err).FontSize(fontBody).TextColor(t.Danger)
			}
			if len(st.report.Results) > 0 {
				a.batchMatrix(c, t, st.report)
			}
		})

		ui.Divider(c)
		ui.Row(c).Padding(20, 12).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			if ui.PrimaryButton(c.Key("batch:start"), primary).Disabled(st.running).Clicked() {
				a.startBatch()
			}
			if ui.Button(c.Key("batch:close"), tr("关闭")).Disabled(st.running).Clicked() {
				a.closeBatch()
			}
			ui.Spacer(c)
			if len(st.report.Results) > 0 {
				ui.Text(c, st.report.SummaryLine()).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
	})
}

func (a *App) selectedHostInfos() []proto.HostInfo {
	sel := a.hostsUI.selected
	hosts := a.snapshot().hosts
	out := make([]proto.HostInfo, 0, len(sel))
	for _, h := range favoriteOrder(hosts, a.bookmarkOrder()) {
		if sel[h.Alias] {
			out = append(out, h)
		}
	}
	return out
}

// batchMatrix is the per-host result table: host, status, exit code, duration
// and the first line of output.
func (a *App) batchMatrix(c *ui.Context, t *ui.Theme, report daemon.BatchReport) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Text(c, tr("结果矩阵")).FontSize(fontSmall).TextColor(t.TextMuted)
		a.matrixRow(c, t, tr("主机"), tr("状态"), tr("退出码"), tr("耗时"), tr("输出摘要"), true)
		for _, row := range report.Results {
			code := "-"
			if row.ExitCode != nil {
				code = fmt.Sprintf("%d", *row.ExitCode)
			}
			status := batchStatusLabel(row.Status)
			color := t.Text
			switch row.Status {
			case daemon.BatchOK:
				color = t.Success
			case daemon.BatchFailed:
				color = t.Danger
			case daemon.BatchSkipped, daemon.BatchCancelled:
				color = t.TextMuted
			}
			a.matrixRowColor(c, t, row.Host, status, code,
				fmt.Sprintf("%dms", row.DurationMs), row.Summary(), color)
		}
	})
}

func (a *App) matrixRow(c *ui.Context, t *ui.Theme, host, status, code, dur, summary string, header bool) {
	a.matrixRowColor(c, t, host, status, code, dur, summary, t.TextMuted)
}

func (a *App) matrixRowColor(c *ui.Context, t *ui.Theme, host, status, code, dur, summary string, color ui.Color) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, host).FontSize(fontSmall).Width(120).SingleLine()
		ui.Text(c, status).FontSize(fontSmall).TextColor(color).Width(64)
		ui.Text(c, code).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Width(48)
		ui.Text(c, dur).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Width(64)
		ui.Text(c, summary).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).SingleLine()
	})
}
