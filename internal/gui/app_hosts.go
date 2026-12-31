package gui

// Host assets and bulk actions: the server list loads here, and A2 grows it
// with filtering, multi-select and the bulk exec/transfer dialogs.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// bootstrapInfo asks the freshly dialed server for its host list.
//
// TODO(batch 7): the audit path is still the local file the catalogue names;
// audit_query replaces this.
func (a *App) bootstrapInfo(ctx context.Context, rc *serverClient) ([]proto.HostInfo, string) {
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := rc.Do(pingCtx, proto.Request{Op: proto.OpHosts})
	if err != nil {
		return nil, ""
	}
	audit := ""
	if cfg := rc.Config(); cfg != nil {
		audit = cfg.Defaults.AuditLog
	}
	if audit == "" {
		if p, err := appdir.AuditLogPath(); err == nil {
			audit = p
		}
	}
	// Temporary connections are the window's own: the server manager, the
	// start page's list, the batch targets and the new-tab menu all operate on
	// the catalogue, and editing or deleting a host that is not in it would be
	// wrong. They keep living in the tab strip; the AI's ssh_hosts still sees
	// them, flagged temporary.
	kept := make([]proto.HostInfo, 0, len(resp.Hosts))
	for _, h := range resp.Hosts {
		if !h.Temporary {
			kept = append(kept, h)
		}
	}
	return kept, audit
}

// hostAssets is the server manager's asset state. Main thread only, except
// while a batch worker is running: it reads the injected functions once and
// reports back through onMain.
type hostAssets struct {
	tagFilter   string
	groupFilter string
	selected    map[string]bool
	// batch points at the bulk dialog's state of the server in front: the
	// state itself lives per server (App.batchSts, a.batch). batchWin is the
	// dialog window, one window whatever server it shows.
	batch    *batchState
	batchWin *mygo.Window
	// openRow is the one row whose panel is open under it on the server
	// manager page ("srv:row:<alias>", "srv:grphdr:<group>",
	// "srv:grpempty:<group>"; "" for none): the list lists entries only and a
	// click opens what belongs to one (#533 原则 2).
	openRow string
	// delAlias and delGroup are the one destructive click waiting for its
	// second one (#513): the server whose 删除 was pressed (its confirmation
	// is drawn in that row's panel) and the group whose 解散分组 was pressed
	// (drawn in the group header's panel). "" for none.
	delAlias string
	delGroup string

	// Tests replace these; nil means the real agent/client.
	execFn   func(ctx context.Context, host, command string) proto.Response
	uploadFn func(ctx context.Context, host, local, remote string, filter daemon.FileFilter) (int64, error)
	// saveBatchFn replaces the native save dialog in tests.
	saveBatchFn func() (string, error)
	// batchDone signals a finished worker to a test; nil in production, where
	// the window repaints through onMain instead.
	batchDone func()
}

// batchState is the bulk dialog: exec and transfer share the layout and the
// target selection, so they share the state too.
type batchState struct {
	mode        string // exec | transfer
	command     string
	local       string
	remote      string
	include     string // directory transfer suffix allow-list
	exclude     string // directory transfer suffix deny-list
	concurrency int
	failFast    bool
	running     bool
	cancelling  bool // a cancel was requested, the worker is winding down
	err         string
	saved       string
	cancel      context.CancelFunc
	report      daemon.BatchReport
	// gen is this state's own generation: a new dialog (openBatch), closing it
	// (closeBatch) or unpairing the server bumps it, and a worker drops its
	// answer when the generation it started under is gone. It is per server
	// (per state) on purpose: opening a dialog on another server must not
	// invalidate a run of this one.
	gen int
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

// batch returns the bulk dialog's state of the server in front: the dialog's
// fields, the run in flight and its report are that server's (batchSts, keyed
// by registry entry id). A run started on one server keeps its own state even
// after the window switches away.
func (a *App) batch() *batchState {
	id := a.curServerID()
	if a.batchSts == nil {
		a.batchSts = map[string]*batchState{}
	}
	st := a.batchSts[id]
	if st == nil {
		st = &batchState{}
		a.batchSts[id] = st
	}
	a.hostsUI.batch = st
	return st
}

// openBatch opens the bulk dialog in exec or transfer mode. It is a no-op head
// first when there is no window; tests render batchView directly.
func (a *App) openBatch(mode string) {
	// A new dialog owns a new generation of this server's state: whatever a
	// previous worker of this server is still doing must not write into it
	// when it finishes.
	st := a.batch()
	if st.cancel != nil {
		st.cancel()
	}
	gen := st.gen + 1
	*st = batchState{mode: mode, concurrency: daemon.DefaultBatchConcurrency, gen: gen}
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
	st := a.batch()
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.gen++
	st.running = false
	st.cancelling = false
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Close()
		a.hostsUI.batchWin = nil
	}
}

// closeHostsUI drops the server manager's transient state on lock. A locked
// vault must not keep a selection: after unlocking, the same aliases can mean
// different hosts and a batch would silently target machines the user did not
// tick this time. Every server's bulk dialog state goes with it.
func (a *App) closeHostsUI() {
	for _, st := range a.batchSts {
		if st != nil && st.cancel != nil {
			st.cancel()
		}
	}
	a.closeBatch()
	a.batchSts = nil
	a.hostsUI.batch = nil
	a.clearSelection()
	a.hostsUI.tagFilter, a.hostsUI.groupFilter = "", ""
}

// cancelBatch stops a running bulk run. The dialog stays open so the partial
// matrix is readable; the worker reports back through onMain exactly like a
// completed run.
func (a *App) cancelBatch() {
	st := a.batch()
	if !st.running || st.cancelling {
		return
	}
	st.cancelling = true
	if st.cancel != nil {
		st.cancel()
	}
	a.invalidateBatch()
}

func (a *App) invalidateBatch() {
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Invalidate()
	}
	a.invalidateServers()
}

// exportBatchReport saves the last matrix where the operator picks. It is
// asynchronous because the native save dialog must run off the UI thread.
func (a *App) exportBatchReport() {
	st := a.batch()
	if len(st.report.Results) == 0 {
		return
	}
	report := st.report
	save := a.hostsUI.saveBatchFn
	win := a.hostsUI.batchWin
	gen := st.gen
	go func() {
		var (
			path string
			err  error
		)
		if save != nil {
			path, err = save()
		} else {
			path, err = a.saveDialog(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       tr("导出批量结果"),
				DefaultPath: "batch-report.json",
				Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
			})
		}
		if err != nil || path == "" {
			return
		}
		err = daemon.WriteBatchReport(path, report)
		a.onMain(func() {
			if st.gen != gen {
				return
			}
			if err != nil {
				st.err = tr("导出失败：") + err.Error()
			} else {
				st.saved = path
			}
			a.invalidateBatch()
		})
	}()
}

// startBatch validates the dialog, then runs the selection off the main thread.
func (a *App) startBatch() {
	st := a.batch()
	if st.running {
		return
	}
	if st.concurrency <= 0 {
		st.concurrency = daemon.DefaultBatchConcurrency
	}
	targets := a.selectedAliases()
	mode := st.mode
	command, local, remote := st.command, st.local, st.remote
	filter := daemon.FileFilter{
		Include: config.ParseTags(st.include),
		Exclude: config.ParseTags(st.exclude),
	}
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
	st.saved = ""
	st.report = daemon.BatchReport{}
	st.running = true
	st.cancelling = false
	opts := daemon.BatchOptions{Concurrency: st.concurrency, FailFast: st.failFast}
	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	gen := st.gen
	// The run travels on the connection of the server in front when it was
	// started (its targets are that server's hosts): switching the window to
	// another server while it runs neither re-routes its requests nor loses its
	// matrix.
	rc := a.serverClientFor(a.curServerID())
	a.invalidateBatch()

	go func() {
		var (
			report daemon.BatchReport
			err    error
		)
		if mode == "transfer" {
			report, err = a.runBatchTransferSync(ctx, rc, targets, local, remote, filter, opts)
		} else {
			report, err = a.runBatchExecSync(ctx, rc, targets, command, opts)
		}
		a.onMain(func() {
			if st.gen != gen {
				return // the dialog was closed or reopened; this run is stale
			}
			st.running = false
			st.cancelling = false
			st.cancel = nil
			if err != nil {
				st.err = err.Error()
			} else {
				st.report = report
			}
			a.invalidateBatch()
			a.invalidate()
			if done := a.hostsUI.batchDone; done != nil {
				done()
			}
		})
	}()
}

func (a *App) runBatchExecSync(ctx context.Context, rc *serverClient, targets []string, command string, opts daemon.BatchOptions) (daemon.BatchReport, error) {
	call := a.hostsUI.execFn
	report, err := daemon.RunExec(ctx, targets, opts, func(ctx context.Context, host string) proto.Response {
		if call != nil {
			return call(ctx, host, command)
		}
		return callOn(ctx, rc, proto.Request{
			Op:      proto.OpExec,
			Source:  proto.SourceGUI,
			Host:    host,
			Command: []string{command},
		})
	})
	report.Command = command
	return report, err
}

func (a *App) runBatchTransferSync(ctx context.Context, rc *serverClient, targets []string, local, remote string, filter daemon.FileFilter, opts daemon.BatchOptions) (daemon.BatchReport, error) {
	report, err := daemon.RunTasks(ctx, targets, opts, func(ctx context.Context, host string) daemon.BatchResult {
		n, uerr := a.uploadToHostOn(ctx, rc, host, local, remote, filter)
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

// uploadToHost copies one local file (or directory) to one host of the server
// in front.
func (a *App) uploadToHost(ctx context.Context, host, local, remote string, filter daemon.FileFilter) (int64, error) {
	return a.uploadToHostOn(ctx, a.client(), host, local, remote, filter)
}

// uploadToHostOn copies to one host of the server behind rc: a bulk transfer
// carries the connection it was started on.
func (a *App) uploadToHostOn(ctx context.Context, rc *serverClient, host, local, remote string, filter daemon.FileFilter) (int64, error) {
	if a.hostsUI.uploadFn != nil {
		return a.hostsUI.uploadFn(ctx, host, local, remote, filter)
	}
	if rc == nil {
		return 0, errNotReady()
	}
	// A single file goes through the host-keyed upload op; a directory needs the
	// session-carried upload_dir, so one session is opened for the transfer and
	// closed with it (the bulk dialog has no terminal tab of its own).
	if fi, serr := os.Stat(local); serr == nil && fi.IsDir() {
		return a.uploadDirOnServer(ctx, rc, host, local, remote)
	}
	f := newFsClient(rc, host, "")
	return f.Upload(ctx, local, remote, agent.Transfer{Resume: true, Retries: 2, Filter: filter})
}

// uploadDirOnServer copies one local directory tree to host over a short-lived
// session: upload_dir rides the session's SFTP channel like the file panel does.
func (a *App) uploadDirOnServer(ctx context.Context, rc *serverClient, host, local, remote string) (int64, error) {
	sh, err := a.openSession(ctx, rc, host, 80, 24)
	if err != nil {
		return 0, err
	}
	defer func() { _ = sh.Close() }()
	f := newFsClient(rc, host, sh.SessionID())
	_, n, err := f.UploadDir(ctx, local, remote, agent.Transfer{})
	return n, err
}

// batchSummaryLine is the localized counterpart of BatchReport.SummaryLine: the
// daemon stays language-free, the window renders the same counts in the current
// language.
func batchSummaryLine(r daemon.BatchReport) string {
	ok, failed, skipped := 0, 0, 0
	for _, row := range r.Results {
		switch row.Status {
		case daemon.BatchOK:
			ok++
		case daemon.BatchSkipped, daemon.BatchCancelled:
			skipped++
		default:
			failed++
		}
	}
	return fmt.Sprintf(tr("%d 台：%d 成功，%d 失败，%d 跳过"), len(r.Results), ok, failed, skipped)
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
	st := a.batch()
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		// Esc cancels a running bulk run (the modal hides the manager, so there
		// is no other way out of a long one) and closes the dialog otherwise.
		if st.running {
			a.cancelBatch()
			return
		}
		a.closeBatch()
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
				if st.cancelling {
					ui.Text(c, tr("正在取消…")).FontSize(fontSmall).TextColor(t.Danger)
				}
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
				ui.Row(c).FillWidth().Gap(gapMid).Children(func() {
					a.fieldGrow(c, t, tr("包含后缀"), func() ui.Element {
						return ui.TextInput(c.Key("batch:include"), &st.include).
							Placeholder(tr("可空，例如：tar.gz, log"))
					})
					a.fieldGrow(c, t, tr("排除后缀"), func() ui.Element {
						return ui.TextInput(c.Key("batch:exclude"), &st.exclude).
							Placeholder(tr("可空，例如：tmp, lock"))
					})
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
			if st.running {
				// A long batch must be stoppable from the dialog: the modal window
				// hides the manager, so closing it is not an option while running.
				if ui.Button(c.Key("batch:cancel"), tr("取消")).Disabled(st.cancelling).Clicked() {
					a.cancelBatch()
				}
			} else {
				if ui.PrimaryButton(c.Key("batch:start"), primary).Clicked() {
					a.startBatch()
				}
				if ui.Button(c.Key("batch:close"), tr("关闭")).Clicked() {
					a.closeBatch()
				}
			}
			ui.Spacer(c)
			if st.saved != "" {
				ui.Text(c, tr("已导出到 ")+st.saved).FontSize(fontSmall).TextColor(t.Success)
			}
			if len(st.report.Results) > 0 {
				ui.Text(c, batchSummaryLine(st.report)).FontSize(fontSmall).TextColor(t.TextMuted)
				if ui.Button(c.Key("batch:export"), tr("导出结果")).Clicked() {
					a.exportBatchReport()
				}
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
	// The header must read as a header: brighter than the data rows and bold,
	// otherwise the matrix looks like an undifferentiated wall of text.
	color := ui.Color(t.TextMuted)
	if header {
		color = ui.Color(t.Text)
	}
	a.matrixRowStyle(c, t, host, status, code, dur, summary, color, header)
}

func (a *App) matrixRowColor(c *ui.Context, t *ui.Theme, host, status, code, dur, summary string, color ui.Color) {
	a.matrixRowStyle(c, t, host, status, code, dur, summary, color, false)
}

func (a *App) matrixRowStyle(c *ui.Context, t *ui.Theme, host, status, code, dur, summary string, color ui.Color, header bool) {
	style := func(e ui.Element) {
		if header {
			e.Bold()
		}
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		style(ui.Text(c, host).FontSize(fontSmall).TextColor(color).Width(120).SingleLine())
		style(ui.Text(c, status).FontSize(fontSmall).TextColor(color).Width(64))
		style(ui.Text(c, code).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Width(48))
		style(ui.Text(c, dur).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Width(64))
		style(ui.Text(c, summary).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).SingleLine())
	})
}
