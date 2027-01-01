package gui

import (
	"context"
	"strings"
	"time"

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
		ex.composeDetail = ""
		ex.composeDetailFor = ""
		ex.composeNote = tr("这台主机上没有 docker / podman / nerdctl：无法管理 compose 项目")
		a.invalidate()
		return
	}
	// A refresh re-reads the project list: the ps / logs view under an open row
	// belongs to the list read before, so it closes here (the row itself stays
	// open if the project is still there).
	composeCloseView(ex)
	ex.composeErr = ""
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
		cp.lastRefresh = time.Now()
		if err != nil {
			// The compose plugin and the standalone binary both failed: on a
			// host without docker-compose that is the normal answer.
			ex.composeOut = ""
			ex.composeDetail = ""
			ex.composeDetailFor = ""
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

// --- the open row -----------------------------------------------------------------
//
// The Compose table lists projects only: a click on a row opens its panel right
// under it (ps / logs on demand and the three changing verbs), a second click
// closes it, and one row at a time is open. That state lives in the existing
// containerExtra fields (containerExtra is defined in containers.go, shared
// with the other container tabs, so this table adds no field to it):
//
//	composeDetailFor == ""               every row is collapsed
//	composeDetailFor == project          this row is open, no view shown
//	composeDetailFor == project + " · ps"     this row is open, compose ps shown
//	composeDetailFor == project + " · logs"   this row is open, compose logs shown
//	composeDetail == the text of that view.

// composeOpenState reads the open project row and its on-demand view (ps or
// logs; empty when the view is closed) out of the tab's state. Project names
// are validated (lower case letters, digits, '-' and '_'), so they never hold
// " · " and the suffix cannot be mistaken for a name.
func composeOpenState(ex *containerExtra) (project, view string) {
	s := ex.composeDetailFor
	for _, act := range []string{"ps", "logs"} {
		if strings.HasSuffix(s, " · "+act) {
			return strings.TrimSuffix(s, " · "+act), act
		}
	}
	return s, ""
}

// composeCloseView hides the on-demand view under the open row and drops its
// text; the open row stays open.
func composeCloseView(ex *containerExtra) {
	project, _ := composeOpenState(ex)
	ex.composeDetail = ""
	ex.composeDetailFor = project
}

// runComposeRead runs ps or logs for one project and shows the output in the
// panel under that project's open row. Read-only: never asks for approval.
func (a *App) runComposeRead(tb *terminalTab, action, project string) {
	cp := &tb.containerPane
	ex := cp.extraState()
	cmd, err := container.ComposeCommand(cp.backend, action, project, ex.composeDir, 0)
	if err != nil {
		// The read of this one project was refused: the reason belongs to
		// that project's panel under its row.
		ex.composeErr = err.Error()
		a.invalidate()
		return
	}
	ex.composeErr = ""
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
			ex.composeErr = err.Error()
			a.invalidate()
			return
		}
		ex.composeErr = ""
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

// composeProject is one row of `compose ls`: the project's name, its state and
// the directory (or directories) holding its compose file.
type composeProject struct {
	Name   string
	Status string
	Config string
}

// parseComposeProjects reads `compose ls` into rows: NAME, STATUS and the
// CONFIG FILES column. The name is the one internal/container validates, so a
// row that cannot be acted on never reaches the table. Pure, so the headless
// tests can pin the columns.
func parseComposeProjects(out string) []composeProject {
	var rows []composeProject
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.EqualFold(f[0], "NAME") {
			continue
		}
		if container.ValidateComposeProject(f[0]) != nil {
			continue
		}
		row := composeProject{Name: f[0]}
		if len(f) > 1 {
			row.Status = f[1]
		}
		if len(f) > 2 {
			// The config files come last and may hold more than one path.
			row.Config = strings.Join(f[2:], " ")
		}
		rows = append(rows, row)
	}
	return rows
}

// composeStatusColor colours a project's state pill: running green, exited
// grey, restarting/paused amber.
func composeStatusColor(status string, t *ui.Theme) ui.Color {
	s := strings.ToLower(strings.TrimSpace(status))
	switch {
	case strings.Contains(s, "running"):
		return t.Success
	case strings.Contains(s, "restarting"), strings.Contains(s, "paused"), strings.Contains(s, "created"):
		return t.Warning
	case strings.Contains(s, "exited"), strings.Contains(s, "dead"):
		return t.TextMuted
	}
	return t.Text
}

// composeStateLabel is the word on the state pill: `compose ls` writes the
// state with its container count in brackets (running(2)), and the pill keeps
// the word with the count beside it.
func composeStateLabel(status string) string {
	s := strings.TrimSpace(status)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "("); i > 0 {
		return s[:i] + " " + s[i:]
	}
	return s
}

// containerComposeView renders the Compose tab: the create bar above and the
// project table below it. A project row opens its own panel under itself, which
// is where ps / logs and the changing verbs live.
func (a *App) containerComposeView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	if ex.composeNote != "" {
		ctCard(c, t, 1).Children(func() {
			ctEmptyState(c, t, "folder", ex.composeNote,
				tr("在目标主机上装好 docker compose 后点右上『重新探测』"))
		})
		return
	}
	projects := parseComposeProjects(ex.composeOut)
	a.composeCreateBar(c, t, tb)
	if composeCreateTakesPage(c, cp) {
		return
	}
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("Compose 项目")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			ui.Spacer(c)
			if ex.composeBusy {
				ui.Text(c, tr("读取中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
		if len(projects) == 0 {
			ctEmptyState(c, t, "folder", tr("没有 compose 项目"),
				tr("点右上『刷新』重新读取；项目列表来自 docker compose ls"))
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("项目"), ctNameW, false)
			ctColHeader(c, t, tr("状态"), ctComposeStateW, false)
			ctColHeader(c, t, tr("配置目录"), ctConfigW, true)
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, pr := range projects {
				a.composeRow(c, t, tb, pr, ex)
				if i < len(projects)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}

// composeCreateTakesPage reports whether the open 新建编排 form is the page for
// this frame: in a window shorter than ctShortFormH the form (capped at
// ctFormMaxPct and scrolling inside itself) leaves no room for the project table,
// so the table steps aside while the form is open.
func composeCreateTakesPage(c *ui.Context, cp *containerPane) bool {
	if !cp.composeCreateState().open {
		return false
	}
	_, h := c.Size()
	return h < ctShortFormH
}

// Column widths of the compose table. The config directory takes what is left
// and the last column is the 22 DIP chevron that opens a row's panel, so the
// header lines up with the rows.
const (
	ctComposeStateW = 110
	ctConfigW       = 200
)

// composeRow is one project of the table: its name, the state pill, the config
// directory and the chevron that opens the row's panel. The panel under it
// carries ps / logs (the output appears on demand, a second press closes it)
// and up -d / down / restart. The name and the directory carry the whole of
// what they cut on hover, as the container table's cells do.
func (a *App) composeRow(c *ui.Context, t *ui.Theme, tb *terminalTab, pr composeProject, ex *containerExtra) {
	openKey, view := composeOpenState(ex)
	open := openKey == pr.Name
	clicked := panelsRow(c, t, "ct:compose:row:"+pr.Name, open, func() {
		ui.Text(c, pr.Name).Width(ctNameW).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(pr.Name)
		ui.Row(c).Width(ctComposeStateW).AlignItems(ui.Center).Children(func() {
			ctBadge(c, t, composeStateLabel(pr.Status), composeStatusColor(pr.Status, t), ctComposeStateW)
		})
		cfg := pr.Config
		if cfg == "" {
			cfg = "—"
		}
		ui.Text(c, cfg).Grow(1).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().
			Tooltip(pr.Config)
	})
	if clicked {
		// One row open at a time: opening this one closes the row before it
		// and its ps / logs view. The error line belongs to the row it was
		// raised for.
		ex.composeDetail = ""
		ex.composeErr = ""
		if open {
			ex.composeDetailFor = ""
		} else {
			ex.composeDetailFor = pr.Name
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
			for _, act := range composeRowActions() {
				act := act
				kind := ctButtonRow
				if act.action == "down" {
					kind = ctButtonRowDanger
				}
				shown := view == act.action
				ctButton(c, t, "ct:compose:"+pr.Name+":"+act.action, tr(act.label), kind, tr(act.label), func() {
					if composeWriteAction(act.action) {
						a.armPendingWriteFor(tb, &guiPendingWrite{
							kind: "compose", action: act.action, name: pr.Name, dir: ex.composeDir,
						}, &ex.composeErr)
						return
					}
					if shown {
						// A second press closes the view; the row stays open.
						ex.composeDetail = ""
						ex.composeDetailFor = pr.Name
						a.invalidate()
						return
					}
					a.runComposeRead(tb, act.action, pr.Name)
				})
			}
		})
		if ex.composeErr != "" {
			// A refused read or write of this project says why here, in its
			// own panel.
			ui.Text(c, ex.composeErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		if view != "" {
			panelsDetail(c, t, tr("输出 · ")+pr.Name+" · "+view,
				strings.Join(containerTextLines(ex.composeDetail, containerLogLines), "\n"))
		}
	})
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
