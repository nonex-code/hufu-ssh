package gui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The per container operations of the 容器 tab (#12 wave 3): 创建容器 (run -d),
// 导入容器 (import), 升级 (inspect + pull + stop + rm + run), 编辑 (update and
// rename), 制作镜像 (commit) and 备份 (export).
//
// Every one of them changes the host, so every one is plan-first: a click only
// arms the page's confirmation strip with the exact command, and the write
// itself goes through runPendingWrite → hooks.write(..., true), i.e. the
// daemon's approval window and the audit trail stay on the one path every other
// remote action uses (plan-12 §4.7). The only read is 升级's `inspect`, which
// goes through hooks.run.
//
// The commands are built and validated in internal/container (container_ops.go);
// this file never concatenates a user value into a command on its own. A
// refused field leaves the strip empty and puts the reason in the pane's error
// line, so a half filled form cannot leave a stuck confirmation behind.
//
// The state lives behind containerPane.opsState() rather than in containerPane:
// the pane is embedded in terminalTab and has a size budget (perf_test.go).

// opsMode is the panel the per container card shows.
type opsMode uint8

const (
	opsModeEdit opsMode = iota
	opsModeUpgrade
	opsModeCommit
	opsModeBackup
)

// Column widths and heights of the operation forms. The name field is wide
// enough for a long container name, the small ones take a port or a size.
const (
	ctOpsNameW  float32 = 180
	ctOpsSmallW float32 = 96
	ctOpsAreaH  float32 = 52
)

// containerOpsState is the 容器 tab's own state for the per container
// operations (create, import, upgrade, edit, commit, backup). Reached through
// containerPane.opsState().
type containerOpsState struct {
	// 创建容器: a form that only arms the confirmation strip.
	create  bool
	image   string
	name    string
	ports   string
	env     string
	volumes string
	restart string
	command string

	// 导入容器: a tar that already sits on the target host.
	importOpen bool
	importPath string
	importName string

	// forName is the container whose card is open ("" = closed), mode is the
	// panel it shows. The fields below belong to that one container: opening
	// another row starts from an empty card, so nothing typed for one container
	// can be sent against another.
	forName string
	mode    opsMode

	editRestart string
	editCPUs    string
	editMemory  string
	editName    string

	upgradeOut  string
	upgradeBusy bool

	commitTag  string
	backupPath string

	// The error line of each form. A form that refuses its input says why in
	// its own card, next to the fields that were refused; the page's own
	// containerError line is for a read that failed for the whole page.
	createErr  string
	importErr  string
	rowErr     string
	editErr    string
	upgradeErr string
	commitErr  string
	backupErr  string
}

// opsChoice is one segment of a choice row: value is what reaches the runtime,
// key identifies the segment and label is what the human reads (already
// translated, so the tr() literals stay visible to the source scan of
// TestContainerLangCoversEveryTrInSource).
type opsChoice struct {
	value string
	key   string
	label string
}

// opsCreateRestart are the restart policies the 创建容器 form offers, in the
// order of ValidateRestartPolicy. The empty value is the runtime default.
func opsCreateRestart() []opsChoice {
	return []opsChoice{
		{"", "default", tr("默认")},
		{"no", "no", tr("no")},
		{"always", "always", tr("always")},
		{"on-failure", "on-failure", tr("on-failure")},
		{"unless-stopped", "unless-stopped", tr("unless-stopped")},
	}
}

// opsEditRestart are the restart policies `docker update` can set. 不改 keeps
// the flag out of the command, so an update of CPU only does not silently
// rewrite the policy.
func opsEditRestart() []opsChoice {
	all := opsCreateRestart()
	all[0] = opsChoice{"", "unchanged", tr("不改")}
	return all
}

// containerOpsBar is the operations region above the container list: the two
// entry points that are not about one existing row — 创建容器 (run -d) and
// 导入容器 (import). The card of one existing container is drawn under that
// container's own row (containerExpandPanel → containerOpsPanel), not here.
func (a *App) containerOpsBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	open := ops.create || ops.importOpen
	card := ctCard(c, t, 0).Gap(gapSmall)
	if open {
		// An open form is capped at ctFormMaxPct of the page and scrolls inside
		// itself: the 创建容器 form is taller than a 600 tall window and used to
		// push the list below it off the bottom of the window.
		card = card.MaxHeightPercent(ctFormMaxPct)
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctButton(c, t, "ct:ops:create-toggle", tr("创建容器"), ctButtonPlain,
				tr("run -d：填镜像和选项，确认后执行"), func() {
					ops.create = !ops.create
					ops.createErr = ""
				})
			ctButton(c, t, "ct:ops:import-toggle", tr("导入容器"), ctButtonPlain,
				tr("import：把主机上的 tar 恢复成镜像"), func() {
					ops.importOpen = !ops.importOpen
					ops.importErr = ""
				})
			ui.Spacer(c)
		})
		if !open {
			return
		}
		ui.Scroll(c).Grow(1).Gap(gapSmall).Children(func() {
			if ops.create {
				a.containerCreateForm(c, t, tb)
			}
			if ops.importOpen {
				a.containerImportForm(c, t, tb)
			}
		})
	})
}

// clearContainerOps drops the per container operations card and everything
// that belongs to it: the container it was opened for, the armed confirmation,
// the upgrade answer and the fields typed into it, and the error line. Folding
// the row — or opening another — takes the card with it, so nothing typed for
// one container can be sent against another.
func (cp *containerPane) clearContainerOps() {
	ops := cp.opsState()
	cp.setPendingWrite(nil)
	cp.err = ""
	ops.forName = ""
	ops.mode = opsModeEdit
	ops.upgradeOut = ""
	ops.upgradeBusy = false
	ops.editRestart, ops.editCPUs, ops.editMemory, ops.editName = "", "", "", ""
	ops.commitTag, ops.backupPath = "", ""
	ops.rowErr, ops.editErr, ops.upgradeErr, ops.commitErr, ops.backupErr = "", "", "", "", ""
}

// containerRowExtra is the way into the operations that act on one container:
// one compact button in the row's own panel that opens that container's card
// right under the row (containerExpandPanel draws containerOpsPanel while
// ops.forName is this container), lit like 日志 while the card is open. The
// card is too tall for a table row, and its fields must be reachable without
// scrolling a row sideways. (A row only exists once a backend answered, so
// there is nothing to guard here.)
func (a *App) containerRowExtra(c *ui.Context, t *ui.Theme, tb *terminalTab, ct container.Container) {
	cp := &tb.containerPane
	ops := cp.opsState()
	open := ops.forName == ct.Name
	kind := ctButtonRow
	if open {
		kind = ctButtonPrimary
	}
	ctButton(c, t, "ct:ops:more:"+ct.ID, tr("更多"), kind,
		tr("编辑 / 升级 / 制作镜像 / 备份"), func() {
			// The strip belongs to the container that armed it: opening the
			// card starts from an empty one, and closing it drops what it held.
			cp.clearContainerOps()
			if open {
				return
			}
			ops.forName = ct.Name
			ops.mode = opsModeEdit
		})
}

// containerCreateForm is the 创建容器 form: image, name, ports, environment,
// mounts, restart policy and command. Each field is one form line, so the
// values keep their shape (a mount path may hold a space, an environment value
// may hold an '=').
func (a *App) containerCreateForm(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Divider(c)
	ui.Text(c, tr("创建容器（run -d）")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("镜像名")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:image"), &ops.image).
			Placeholder(tr("例如 nginx:1.25")).Grow(1)
		ui.Text(c, tr("名字")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:name"), &ops.name).
			Placeholder(tr("留空 = 运行时随机命名")).Width(ctOpsNameW)
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Start).Children(func() {
		for _, field := range []struct {
			key         string
			label       string
			placeholder string
			value       *string
		}{
			{"ct:ops:ports", tr("端口 -p"), tr("每行一条，例如 8080:80"), &ops.ports},
			{"ct:ops:env", tr("环境变量 -e"), tr("每行一条，例如 A=1"), &ops.env},
			{"ct:ops:volumes", tr("挂载 -v"), tr("每行一条，例如 /srv/www:/usr/share/nginx/html:ro"), &ops.volumes},
		} {
			field := field
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, field.label).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.TextArea(c.Key(field.key), field.value).Height(ctOpsAreaH).FillWidth().
					Placeholder(field.placeholder)
			})
		}
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("重启策略")).FontSize(fontMicro).TextColor(t.TextMuted)
		ctSegmented(c, t, func() {
			for _, ch := range opsCreateRestart() {
				ch := ch
				active := ops.restart == ch.value
				el := ctSegment(c, t, "ct:ops:restart:"+ch.key, ch.label, active)
				if el.Clicked() && !active {
					ops.restart = ch.value
				}
			}
		})
		ui.Spacer(c)
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("启动命令")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:command"), &ops.command).
			Placeholder(tr("容器内命令，例如 nginx -g 'daemon off;'")).Grow(1)
		ctButton(c, t, "ct:ops:create-arm", tr("创建并启动"), ctButtonPrimary,
			tr("创建并后台启动：先出确认条"), func() {
				a.armCreate(tb)
			})
		ctButton(c, t, "ct:ops:create-hide", tr("收起"), ctButtonPlain, tr("收起这个表单"), func() {
			ops.create = false
		})
	})
	if ops.createErr != "" {
		// The reason the last click on 创建并启动 was refused: in this card,
		// under the fields that were refused.
		ui.Text(c, ops.createErr).FontSize(fontSmall).TextColor(t.Danger)
	}
	ui.Text(c, tr("端口 / 环境变量 / 挂载每行一条；任何一项不合法都不会生成命令，原因显示在这个表单里")).
		FontSize(fontMicro).TextColor(t.TextMuted)
}

// armCreate builds the run command from the form and arms the confirmation. A
// field internal/container refuses never reaches the strip: its own form says
// why, in the line under the fields (ops.createErr).
func (a *App) armCreate(tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	args, err := container.SplitCommandArgs(ops.command)
	if err != nil {
		ops.createErr = err.Error()
		a.invalidate()
		return
	}
	spec := container.RunSpec{
		Image:   ops.image,
		Name:    ops.name,
		Ports:   container.ParseLines(ops.ports),
		Env:     container.ParseLines(ops.env),
		Volumes: container.ParseLines(ops.volumes),
		Restart: ops.restart,
		Command: args,
	}
	a.armPendingWriteFor(tb, &guiPendingWrite{
		kind: "container", action: "run", name: ops.name,
		build: func(b container.Backend) (string, error) { return container.RunCommand(b, spec) },
	}, &ops.createErr)
}

// containerImportForm is the 导入容器 form. The tar is a file on the target
// host: an import reads its data from a file the runtime opens, not from the
// container view's stdin, so a local tar is uploaded first (文件页) and then
// named here by its host path.
func (a *App) containerImportForm(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Divider(c)
	ui.Text(c, tr("导入容器（import）")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("主机上的 tar 路径")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:import-path"), &ops.importPath).
			Placeholder(tr("例如 /srv/backup/rootfs.tar")).Grow(1)
		ui.Text(c, tr("新镜像名")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:import-name"), &ops.importName).
			Placeholder(tr("留空 = 用 tar 里的镜像名")).Width(ctOpsNameW)
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctButton(c, t, "ct:ops:import-arm", tr("导入"), ctButtonPrimary,
			tr("import：先出确认条"), func() {
				path, name := ops.importPath, ops.importName
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "container", action: "import", name: name,
					build: func(b container.Backend) (string, error) {
						return container.ImportCommand(b, path, name)
					},
				}, &ops.importErr)
			})
		ctButton(c, t, "ct:ops:import-hide", tr("收起"), ctButtonPlain, tr("收起这个表单"), func() {
			ops.importOpen = false
		})
		ui.Text(c, tr("本地文件请先在文件页上传到主机，这里填主机上的路径（import 读的是主机文件）")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
	if ops.importErr != "" {
		ui.Text(c, ops.importErr).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// containerOpsPanel is one container's card: the four operations as a
// segmented control and the fields of the chosen one. It is drawn inside the
// open row's panel, right under that row (containerExpandPanel), and the
// block's ground and hairlines set it apart from the table.
func (a *App) containerOpsPanel(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ctSegmented(c, t, func() {
		for _, m := range []struct {
			mode  opsMode
			key   string
			label string
		}{
			{opsModeEdit, "edit", tr("编辑")},
			{opsModeUpgrade, "upgrade", tr("升级")},
			{opsModeCommit, "commit", tr("制作镜像")},
			{opsModeBackup, "backup", tr("备份")},
		} {
			m := m
			active := ops.mode == m.mode
			el := ctSegment(c, t, "ct:ops:mode:"+m.key, m.label, active)
			if el.Clicked() && !active {
				// The armed command belongs to the panel that armed it, and so
				// does the refusal line of the panel being left.
				cp.setPendingWrite(nil)
				ops.rowErr, ops.editErr, ops.upgradeErr, ops.commitErr, ops.backupErr = "", "", "", "", ""
				ops.mode = m.mode
				if m.mode != opsModeUpgrade {
					ops.upgradeOut = ""
				}
				if m.mode == opsModeBackup && ops.backupPath == "" {
					ops.backupPath = "/tmp/" + ops.forName + ".tar"
				}
			}
		}
	})
	switch ops.mode {
	case opsModeEdit:
		a.containerEditPanel(c, t, tb)
	case opsModeUpgrade:
		a.containerUpgradePanel(c, t, tb)
	case opsModeCommit:
		a.containerCommitPanel(c, t, tb)
	case opsModeBackup:
		a.containerBackupPanel(c, t, tb)
	}
}

// containerEditPanel is 编辑: `docker update` (restart policy, CPU, memory) and
// `docker rename`. The ports, the environment and the mounts are not offered
// because the runtime cannot change them on an existing container.
func (a *App) containerEditPanel(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Text(c, tr("docker 不能改端口、环境变量和挂载：要改这些只能重建（用『升级』或『创建容器』）")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Text(c, tr("podman 的 update 需要 4.5 以上，更早的版本会直接报错")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("重启策略")).FontSize(fontMicro).TextColor(t.TextMuted)
		ctSegmented(c, t, func() {
			for _, ch := range opsEditRestart() {
				ch := ch
				active := ops.editRestart == ch.value
				el := ctSegment(c, t, "ct:ops:update-restart:"+ch.key, ch.label, active)
				if el.Clicked() && !active {
					ops.editRestart = ch.value
				}
			}
		})
		ui.Spacer(c)
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("CPU 上限")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:update-cpus"), &ops.editCPUs).
			Placeholder(tr("例如 1.5")).Width(ctOpsSmallW)
		ui.Text(c, tr("内存上限")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:update-memory"), &ops.editMemory).
			Placeholder(tr("例如 512m")).Width(ctOpsSmallW)
		ui.Spacer(c)
		ctButton(c, t, "ct:ops:update-arm", tr("应用更新"), ctButtonPrimary,
			tr("docker update：只改重启策略 / CPU / 内存"), func() {
				name := ops.forName
				spec := container.UpdateSpec{
					Restart: ops.editRestart, CPUs: ops.editCPUs, Memory: ops.editMemory,
				}
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "container", action: "update", name: name,
					build: func(b container.Backend) (string, error) {
						return container.UpdateCommand(b, name, spec)
					},
				}, &ops.editErr)
			})
	})
	ui.Divider(c)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("新名字")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:rename-to"), &ops.editName).
			Placeholder(tr("另外起一个名字")).Width(ctOpsNameW)
		ctButton(c, t, "ct:ops:rename-arm", tr("改名"), ctButtonPlain,
			tr("docker rename：把容器改成新名字"), func() {
				name, to := ops.forName, ops.editName
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "container", action: "rename", name: name,
					build: func(b container.Backend) (string, error) {
						return container.RenameCommand(b, name, to)
					},
				}, &ops.editErr)
			})
		ui.Spacer(c)
	})
	if ops.editErr != "" {
		// 应用更新 / 改名 refused: the reason shows in this panel, under them.
		ui.Text(c, ops.editErr).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// containerUpgradePanel is 升级: read the container back with `inspect`, build
// the recreate command from what it says, and arm the strip with the whole
// chain. A configuration the rebuild cannot restore exactly is refused in the
// panel, with the reason, and nothing is armed.
func (a *App) containerUpgradePanel(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Text(c, tr("拉新镜像并重建：先用 inspect 读回端口、环境变量、挂载、重启策略与命令，再 pull + stop + rm + run；无法安全还原的配置会明确拒绝")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctButton(c, t, "ct:ops:upgrade-read", tr("读取配置并准备重建"), ctButtonPrimary,
			tr("只读 inspect；确认条里显示全部命令"), func() {
				a.prepareUpgrade(tb)
			})
		if ops.upgradeBusy {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
	if strings.TrimSpace(ops.upgradeOut) != "" {
		for _, line := range strings.Split(strings.TrimRight(ops.upgradeOut, "\n"), "\n") {
			ui.Text(c, line).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
				SingleLine().Tooltip(line)
		}
	}
	if ops.upgradeErr != "" {
		// The inspect read failed, or the rebuild could not restore the
		// container: the reason shows in the panel that asked for it.
		ui.Text(c, ops.upgradeErr).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// prepareUpgrade reads one container back (read-only) and arms the rebuild. It
// follows the pane's own async shape: inline when there is no window (tests),
// a goroutine plus a.onMain when there is.
func (a *App) prepareUpgrade(tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	name := ops.forName
	// No guard on backend or name: a host whose probe failed still draws the
	// card, and InspectCommand refuses an empty backend or reference with a
	// reason the error line can show.
	cmd, err := container.InspectCommand(cp.backend, name)
	if err != nil {
		ops.upgradeErr = err.Error()
		a.invalidate()
		return
	}
	ops.upgradeOut = ""
	ops.upgradeErr = ""
	ops.upgradeBusy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	work := func() (container.InspectContainer, error) {
		out, err := hooks.run(context.Background(), host, cmd, false, containerExecMaxBytes)
		if err != nil {
			return container.InspectContainer{}, err
		}
		return container.ParseInspect(out)
	}
	apply := func(ins container.InspectContainer, err error) {
		ops.upgradeBusy = false
		if err != nil {
			ops.upgradeErr = err.Error()
			ops.upgradeOut = ""
			a.invalidate()
			return
		}
		ops.upgradeErr = ""
		if _, rerr := container.RebuildSpec(ins); rerr != nil {
			// A refusal is the answer: the panel says why and the strip stays
			// empty, so a 确认 can never rebuild a container this page cannot
			// describe exactly.
			cp.setPendingWrite(nil)
			ops.upgradeErr = ""
			ops.upgradeOut = rerr.Error()
			a.invalidate()
			return
		}
		ops.upgradeOut = strings.Join(container.RebuildPlan(ins), "\n")
		a.armPendingWriteFor(tb, &guiPendingWrite{
			kind: "container", action: "upgrade", name: name,
			build: func(b container.Backend) (string, error) {
				return container.UpgradeCommand(b, ins)
			},
		}, &ops.upgradeErr)
		a.invalidate()
	}
	if a.window() == nil {
		ins, werr := work()
		apply(ins, werr)
		return
	}
	go func() {
		ins, werr := work()
		a.onMain(func() { apply(ins, werr) })
	}()
}

// containerCommitPanel is 制作镜像: `commit <ref> <repo:tag>`.
func (a *App) containerCommitPanel(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Text(c, tr("docker commit：把容器当前的文件系统做成一个新镜像")).FontSize(fontMicro).
		TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("新镜像名")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:commit-tag"), &ops.commitTag).
			Placeholder(tr("例如 registry.local/web:snap1")).Grow(1)
		ctButton(c, t, "ct:ops:commit-arm", tr("提交镜像"), ctButtonPrimary,
			tr("commit：先出确认条"), func() {
				name, tag := ops.forName, ops.commitTag
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "container", action: "commit", name: name,
					build: func(b container.Backend) (string, error) {
						return container.CommitCommand(b, name, tag)
					},
				}, &ops.commitErr)
			})
	})
	if ops.commitErr != "" {
		ui.Text(c, ops.commitErr).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// containerBackupPanel is 备份: `export <ref> -o <host path>`.
func (a *App) containerBackupPanel(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ops := cp.opsState()
	ui.Text(c, tr("docker export：把整份文件系统导出成主机上的一个 tar（容器停着也能导）")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("主机上的目标路径")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:ops:backup-path"), &ops.backupPath).
			Placeholder(tr("必须是主机上的绝对路径，例如 /srv/backup/web.tar")).Grow(1)
		ctButton(c, t, "ct:ops:backup-arm", tr("导出备份"), ctButtonPrimary,
			tr("export：先出确认条"), func() {
				name, path := ops.forName, ops.backupPath
				a.armPendingWriteFor(tb, &guiPendingWrite{
					kind: "container", action: "export", name: name,
					build: func(b container.Backend) (string, error) {
						return container.ExportCommand(b, name, path)
					},
				}, &ops.backupErr)
			})
	})
	if ops.backupErr != "" {
		ui.Text(c, ops.backupErr).FontSize(fontSmall).TextColor(t.Danger)
	}
}
