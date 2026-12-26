package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The transfer queue at the bottom of the file panel (issue #35): one row per
// upload or download with its direction, a progress bar, the bytes moved and
// the total, a speed, its state, and a cancel button while it is still going.
// The title line folds the queue away and clears what has finished.

func (a *App) filesQueueView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	if a.q == nil {
		return
	}
	jobs := a.q.snapshot(40)
	active := a.q.active()
	finished := 0
	for _, j := range jobs {
		switch j.state {
		case "done", "failed", "canceled":
			finished++
		}
	}

	ui.Column(c.Key("f:queue")).FillWidth().Shrink(0).Gap(gapTight).
		Background(t.Surface).Border(1, t.Border).Radius(radiusCard).Padding(8, 6).
		Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				fold := ui.ButtonBase(c.Key("f:queue:fold")).
					Label(tr("展开或折叠传输队列")).Tooltip(tr("展开或折叠传输队列")).
					Height(22).Padding(4, 2).Radius(5)
				chev := "chevron-down"
				if a.filesUI.folded {
					chev = "chevron-right"
				}
				fold.Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icon(chev)).Size(11, 11).TextColor(t.TextMuted)
						ui.Text(c, tr("传输队列")).FontSize(fontSmall).Bold().TextColor(t.Text)
						if active > 0 {
							ui.Textf(c, tr("%d 个进行中"), active).FontSize(fontMicro).TextColor(t.Accent)
						}
					})
				})
				if fold.Hovered() {
					fold.Background(t.SurfaceHover)
				}
				if fold.Clicked() {
					a.filesUI.folded = !a.filesUI.folded
					a.invalidate()
				}
				ui.Spacer(c)
				if finished > 0 {
					clr := ui.ButtonBase(c.Key("f:queue:clear")).
						Label(tr("清空已完成")).Tooltip(tr("清空已完成")).
						Height(22).Padding(6, 2).Radius(5)
					buttonText(c, clr, tr("清空已完成"), t.TextMuted)
					if clr.Hovered() {
						clr.Background(t.SurfaceHover)
					}
					if clr.Clicked() {
						a.q.clearFinished()
						a.invalidate()
					}
				}
			})
			if a.filesUI.folded {
				return
			}
			if len(jobs) == 0 {
				ui.Text(c, tr("暂无传输任务：选中文件后点中间的上传或下载，也可以把文件拖到另一侧")).
					FontSize(fontMicro).TextColor(t.TextMuted)
				return
			}
			for _, j := range jobs {
				a.queueJobRow(c, t, j)
			}
		})
}

// queueJobRow draws one job: direction, name, progress, bytes, speed, state
// and its cancel button.
func (a *App) queueJobRow(c *ui.Context, t *ui.Theme, j *transferJob) {
	arrow := "↑"
	name, path := baseOf(j.local, false), j.local
	if !j.up {
		arrow = "↓"
		name, path = baseOf(j.remote, true), j.remote
	}
	if j.dir {
		name += "/"
		path += "/"
	}

	color := t.TextMuted
	switch j.state {
	case "running":
		color = t.Accent
	case "done":
		color = t.Success
	case "failed":
		color = t.Danger
	}

	ui.Row(c.Key(fmt.Sprintf("f:q:%d", j.id))).FillWidth().Gap(gapSmall).
		AlignItems(ui.Center).Children(func() {
		ui.Text(c, arrow).FontSize(fontSmall).Bold().TextColor(t.Accent).Width(12).Shrink(0)
		ui.Text(c, name).Font(mono).FontSize(fontMicro).TextColor(t.Text).
			Grow(1).SingleLine().Tooltip(path)

		// A known total fills the bar; a running job without one shows the
		// bar's activity sweep.
		val := float64(0)
		switch {
		case j.state == "done":
			val = 1
		case j.total > 0:
			val = float64(j.done) / float64(j.total)
		case j.state == "running":
			val = -1
		}
		ui.Progress(c, val).Width(96).Shrink(0)

		// 已传 / 总大小; a failed job shows why instead.
		bytes, bytesColor := queueBytes(j), t.TextMuted
		bytesTip := ""
		if j.state == "failed" && j.err != "" {
			bytes, bytesColor, bytesTip = j.err, t.Danger, j.err
		}
		bytesText := ui.Text(c, bytes).Font(mono).FontSize(fontMicro).TextColor(bytesColor).
			Width(122).Shrink(0).TextAlign(ui.End).SingleLine()
		if bytesTip != "" {
			bytesText.Tooltip(bytesTip)
		}

		ui.Text(c, queueSpeed(j)).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(62).Shrink(0).TextAlign(ui.End).SingleLine()

		state := ui.Text(c, queueState(j)).FontSize(fontMicro).TextColor(color).
			Width(44).Shrink(0).SingleLine()
		if j.err != "" {
			state.Tooltip(j.err)
		}

		if j.state == "queued" || j.state == "running" {
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("f:q:cancel:%d", j.id))).
				Label(tr("取消 ")+strings.TrimSuffix(name, "/")).
				Tooltip(tr("取消传输")).Height(20).Padding(4, 1).Radius(4)
			buttonText(c, btn, tr("取消"), t.TextMuted)
			if btn.Hovered() {
				btn.Background(t.SurfaceHover)
			}
			if btn.Clicked() {
				a.q.cancelJob(j.id)
				a.invalidate()
			}
		}
	})
}

// queueState is a job's state in words.
func queueState(j *transferJob) string {
	switch j.state {
	case "queued":
		return tr("排队")
	case "running":
		return tr("进行中")
	case "done":
		return tr("完成")
	case "failed":
		return tr("失败")
	case "canceled":
		return tr("已取消")
	}
	return j.state
}

// queueBytes is the job's byte count: moved over the total once a total is
// known, the bytes moved so far while it runs, and a dash before that.
func queueBytes(j *transferJob) string {
	switch {
	case j.total > 0:
		return humanSize(j.done) + " / " + humanSize(j.total)
	case j.state == "running":
		return humanSize(j.done) + " / …"
	case j.state == "done":
		return humanSize(j.total)
	}
	return "—"
}

// queueSpeed is the average speed since the job started running.
func queueSpeed(j *transferJob) string {
	if j.state != "running" || j.started.IsZero() {
		return ""
	}
	el := time.Since(j.started).Seconds()
	if el < 0.05 {
		return ""
	}
	return humanSize(int64(float64(j.done)/el)) + "/s"
}
