package gui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The Compose tab (#340): the `compose ls` project list plus ps / logs (read)
// and up -d / down / restart (plan-first: arm the confirmation strip, then the
// write carries RequireApproval like the container row buttons). A host with no
// docker/podman or with neither `docker compose` nor `docker-compose` gets a
// note instead of an error.

// refreshCompose reads the compose project list for the Compose tab.
func (a *App) refreshCompose(tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.composeBusy {
		return
	}
	if cp.backend == "" {
		ex.composeOut = ""
		ex.composeNote = tr("这台主机上没有 docker / podman：无法管理 compose 项目")
		a.invalidate()
		return
	}
	cmd, err := container.ComposeLSCommand(cp.backend)
	if err != nil {
		ex.composeNote = err.Error()
		a.invalidate()
		return
	}
	ex.composeBusy = true
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	apply := func(out string, err error) {
		ex.composeBusy = false
		if err != nil {
			// The compose plugin and the standalone binary both failed: on a
			// host without docker-compose that is the normal answer.
			ex.composeOut = ""
			ex.composeNote = tr("没有发现 docker compose（docker-compose）：无法管理 compose 项目") + " — " + err.Error()
			a.invalidate()
			return
		}
		ex.composeNote = ""
		ex.composeOut = out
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

// runComposeRead runs ps or logs for one project and shows the output in the
// detail area. Read-only: never asks for approval.
func (a *App) runComposeRead(tb *terminalTab, action, project string) {
	cp := &tb.containerPane
	ex := cp.extraState()
	cmd, err := container.ComposeCommand(cp.backend, action, project, ex.composeDir, 0)
	if err != nil {
		cp.err = err.Error()
		a.invalidate()
		return
	}
	ex.composeDetail = ""
	ex.composeDetailFor = project + " · " + action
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
		ex.composeDetail = out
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

// composeRowActions is the per-project menu: ps and logs read, up/down/restart
// arm the confirmation strip.
func composeRowActions() []containerRowAction {
	return []containerRowAction{
		{"ps", "ps"},
		{"logs", "日志"},
		{"up", "up -d"},
		{"down", "down"},
		{"restart", "重启"},
	}
}

func composeWriteAction(action string) bool {
	for _, a := range container.ComposeWriteActions {
		if a == action {
			return true
		}
	}
	return false
}

// containerComposeView renders the Compose tab.
func (a *App) containerComposeView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.composeNote != "" {
		ui.Text(c, ex.composeNote).FontSize(fontSmall).TextColor(t.TextMuted)
		a.containerConfirm(c, t, tb)
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("项目目录")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:compose:dir"), &ex.composeDir).
			Placeholder(tr("含 compose 文件的目录（up 需要，其它动作可选）")).Grow(1)
		if ex.composeBusy {
			ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
	projects := container.ParseComposeProjects(ex.composeOut)
	if len(projects) == 0 {
		ui.Text(c, tr("没有 compose 项目")).FontSize(fontSmall).TextColor(t.TextMuted)
		a.containerConfirm(c, t, tb)
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("项目")).Width(ctNameW).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("操作")).FontSize(fontMicro).TextColor(t.TextMuted)
	})
	ui.Scroll(c).Grow(1).Children(func() {
		for _, pr := range projects {
			pr := pr
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, pr).Width(ctNameW).Font(mono).FontSize(fontSmall).SingleLine()
				for _, act := range composeRowActions() {
					act := act
					b := ui.ButtonBase(c.Key("ct:compose:"+pr+":"+act.action)).Label(tr(act.label)).
						Tooltip(tr(act.label)).Height(controlH-8).Padding(6, 2).Radius(radiusTab)
					buttonText(c, b, tr(act.label), t.Text)
					if b.Hovered() {
						b.Background(t.SurfaceHover)
					}
					if b.Clicked() {
						if composeWriteAction(act.action) {
							a.armPendingWrite(tb, &guiPendingWrite{
								kind: "compose", action: act.action, name: pr, dir: ex.composeDir,
							})
						} else {
							a.runComposeRead(tb, act.action, pr)
						}
					}
				}
			})
		}
	})
	a.containerConfirm(c, t, tb)
	if ex.composeDetailFor != "" {
		section(c, t, tr("输出 · ")+ex.composeDetailFor)
		ui.Scroll(c).Grow(1).Children(func() {
			for _, line := range containerTextLines(ex.composeDetail, containerLogLines) {
				ui.Text(c, line).Font(mono).FontSize(fontSmall).SingleLine()
			}
		})
	}
}

// containerTextLines splits command output for the mono text areas: the last
// max lines, so a long log shows its end.
func containerTextLines(out string, max int) []string {
	if strings.TrimSpace(out) == "" {
		return []string{tr("没有输出")}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if max > 0 && len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	return lines
}
