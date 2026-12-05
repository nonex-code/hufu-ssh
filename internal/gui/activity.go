package gui

import (
	"bytes"
	"os"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// activityFilterState lives outside App so the audit page can grow its filter
// bar without touching the window's core state. It is keyed by *App because a
// test may build several apps in one process; the real app has exactly one.
type activityFilterState struct {
	filter    auditFilter
	exportMsg string
	exportErr bool
}

var activityState sync.Map

func (a *App) activityFilter() *activityFilterState {
	v, _ := activityState.LoadOrStore(a, &activityFilterState{filter: auditFilter{Result: "all"}})
	return v.(*activityFilterState)
}

// openActivity shows the AI activity log in its own window, so the start page
// can stay empty. Main thread only.
func (a *App) openActivity() {
	if a.activityWin != nil {
		a.activityWin.Focus()
		return
	}
	if a.window() == nil {
		return // headless: tests render activityView directly
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("活动日志"),
		Width:         760,
		Height:        520,
		MinWidth:      560,
		MinHeight:     360,
		DisableResize: false,
		Content:       ui.View(a.activityView),
	})
	setWindowIcon(win)
	a.activityWin = win
	win.OnClosed(func() {
		if a.activityWin == win {
			a.activityWin = nil
		}
	})
	win.Center()
	win.Focus()
}

func (a *App) closeActivity() {
	if a.activityWin != nil {
		a.activityWin.Close()
	}
}

func (a *App) activityView(c *ui.Context) {
	t := a.applyTheme(c)
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeActivity() })
	s := a.snapshot()
	st := a.activityFilter()
	entries := filterAudit(s.activity, st.filter)

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		ui.Row(c).Padding(20, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, tr("活动日志 · %d"), len(entries)).FontSize(fontPage).Bold()
			ui.Spacer(c)
			ui.Text(c, s.auditPath).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		})
		a.activityFilterBar(c, t, st)
		if st.exportMsg != "" {
			color := t.TextMuted
			if st.exportErr {
				color = t.Danger
			} else {
				color = t.Success
			}
			ui.Row(c).Padding(20, 0).Children(func() {
				ui.Text(c, st.exportMsg).FontSize(fontSmall).TextColor(color)
			})
		}
		ui.Divider(c)

		ui.Scroll(c).Grow(1).Padding(20).Gap(gapTight).Children(func() {
			if len(entries) == 0 {
				msg := tr("还没有记录。人或 AI 通过 GUI、MCP 或 CLI 操作时会出现在这里。")
				if len(s.activity) > 0 {
					msg = tr("没有符合筛选条件的记录。")
				}
				ui.Text(c, msg).FontSize(fontBody).TextColor(t.TextMuted)
				return
			}
			// Newest first: the thing you open this window for is the last call.
			for i := len(entries) - 1; i >= 0; i-- {
				e := entries[i]
				color := t.Text
				if !e.OK {
					color = t.Danger
				}
				ui.Text(c.Key(i), e.summary()).Font(mono).FontSize(fontSmall).TextColor(color)
			}
		})
	})
}

// activityFilterBar is the one-line filter row: actor, source, host, result and
// the two export buttons. Empty text fields match everything.
func (a *App) activityFilterBar(c *ui.Context, t *ui.Theme, st *activityFilterState) {
	ui.Row(c).Padding(20, 0).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c.Key("act:actor"), &st.filter.Actor).
			Placeholder(tr("actor：human/ai")).Width(130)
		ui.TextInput(c.Key("act:source"), &st.filter.Source).
			Placeholder(tr("来源：ai/cli/gui/mcp")).Width(150)
		ui.TextInput(c.Key("act:host"), &st.filter.Host).
			Placeholder(tr("主机")).Width(110)

		labels := []string{tr("全部结果"), tr("结果：成功"), tr("结果：失败"), tr("结果：拒绝")}
		keys := []string{"all", "ok", "failed", "denied"}
		chosen := labels[0]
		for i, k := range keys {
			if st.filter.Result == k {
				chosen = labels[i]
				break
			}
		}
		if ui.Select(c.Key("act:result"), &chosen, labels).Changed() {
			for i, label := range labels {
				if label == chosen {
					st.filter.Result = keys[i]
					break
				}
			}
		}
		if st.filter.Actor != "" || st.filter.Source != "" || st.filter.Host != "" || (st.filter.Result != "" && st.filter.Result != "all") {
			a.stripButton(c, t, "act:clear", "x", tr("清除筛选"), t.TextMuted, func() {
				st.filter = auditFilter{Result: "all"}
			})
		}
		ui.Spacer(c)
		a.stripButton(c, t, "act:jsonl", "download", tr("导出 JSONL"), t.TextMuted, func() {
			a.exportActivity("jsonl")
		})
		a.stripButton(c, t, "act:csv", "download", tr("导出 CSV"), t.TextMuted, func() {
			a.exportActivity("csv")
		})
	})
}

// exportActivity saves the active audit file as JSONL or CSV, filtered the
// same way the view is. The daemon owns the file, so this only reads it.
func (a *App) exportActivity(format string) {
	s := a.snapshot()
	st := a.activityFilter()
	if strings.TrimSpace(s.auditPath) == "" {
		st.exportMsg = tr("没有审计日志可导出。")
		st.exportErr = true
		a.invalidateActivity()
		return
	}
	if st.exportMsg == tr("正在导出…") {
		return
	}
	st.exportMsg = tr("正在导出…")
	st.exportErr = false
	a.invalidateActivity()

	path, filter, parent := s.auditPath, st.filter, a.activityWin
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       tr("导出审计日志"),
			DefaultPath: auditExportName(format),
			Filters: []mygo.FileFilter{
				{Name: tr("审计日志"), Extensions: []string{auditExportExt(format)}},
			},
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			a.onMain(func() {
				st.exportMsg = ""
				a.invalidateActivity()
			})
			return
		}
		entries := filterAudit(readAuditAll(path), filter)
		var buf bytes.Buffer
		if format == "csv" {
			err = exportAuditCSV(&buf, entries)
		} else {
			err = exportAuditJSONL(&buf, entries)
		}
		if err == nil {
			err = os.WriteFile(dst, buf.Bytes(), 0o600)
		}
		a.onMain(func() {
			if err != nil {
				st.exportMsg = tr("导出失败：") + err.Error()
				st.exportErr = true
			} else {
				st.exportMsg = tr("已导出：") + dst
				st.exportErr = false
			}
			a.invalidateActivity()
		})
	}()
}

func auditExportExt(format string) string {
	if format == "csv" {
		return "csv"
	}
	return "jsonl"
}

// invalidateActivity repaints the activity window if it is open.
func (a *App) invalidateActivity() {
	if a.activityWin != nil {
		a.activityWin.Invalidate()
	}
}
