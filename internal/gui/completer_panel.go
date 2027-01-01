package gui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
)

// completerUI carries the completer panel's edit state: the preferences being
// edited (saved as they change) and the abbreviation form. Main thread only,
// like the settings window it is modelled on.
type completerUI struct {
	loaded bool
	prefs  completer.Prefs
	abbrK  string
	abbrV  string

	// abbrMsg and dataMsg are the feedback of the two sections: what the
	// abbreviation table or the data block just did is stated inside the
	// section whose button was pressed, never in a fixed line at the top of
	// the page (#507 P1-2⑧).
	abbrMsg string
	dataMsg string

	// The two destructive presses ask once more, in place (#510 P2-4):
	// abbrDel is the abbreviation key waiting for its second click ("" for
	// none), clearArmed says 清空 was pressed once.
	abbrDel    string
	clearArmed bool
}

// openCompleterPanel shows the completion management page: the host's most
// used commands, the abbreviation table and the data switches (pause, scrub,
// retention, clear). It is a tab of the main window like settings (pages.go).
func (a *App) openCompleterPanel() {
	a.completerUI.loaded = false
	a.openPage(pageCompleter)
}

func (a *App) closeCompleterPanel() {
	a.closePage(pageCompleter)
}

func (a *App) completerPanelView(c *ui.Context) {
	t := a.applyTheme(c)

	ui.Column(c).Grow(1).FillWidth().Background(t.Background).Children(func() {
		ui.Row(c).Padding(24, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("命令补全")).FontSize(fontPage).Bold()
			ui.Text(c, tr("来自本机历史，零预置；Ctrl+1…8 或点击接受，回车永远交给 shell")).FontSize(fontSmall).TextColor(t.TextMuted)
		})
		ui.Divider(c)
		st := a.completeStore()
		if st == nil {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tr("命令补全未启用：存储目录不可用。")).FontSize(fontBody).TextColor(t.TextMuted)
			})
			return
		}
		if !a.completerUI.loaded {
			a.completerUI.prefs = st.Prefs()
			a.completerUI.loaded = true
		}
		ui.Scroll(c).Grow(1).Padding(24).Gap(gapWide).Children(func() {
			a.completerTopKeys(c, t, st)
			a.completerAbbrPane(c, t, st)
			a.completerDataPane(c, t, st)
		})
	})
}

// completerPanelHost is the host the page is about: the tab in front, or
// nothing when no session is open.
func (a *App) completerPanelHost() string {
	if tb := a.activeTerminal(); tb != nil && !tb.isLocal() {
		return tb.host
	}
	return ""
}

// completerTopKeys shows the most used commands of the host on screen.
func (a *App) completerTopKeys(c *ui.Context, t *ui.Theme, st *completer.FileStore) {
	section(c, t, tr("最常用命令"))
	host := a.completerPanelHost()
	if host == "" {
		ui.Text(c, tr("先打开一个会话，这里显示该主机最常用的命令。")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	keys := st.TopKeys(host, 10)
	if len(keys) == 0 {
		ui.Text(c, tr("这台主机还没有记录到命令。在终端里执行命令后回到这里即可看到。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	ui.Text(c, tr("主机 ")+host).FontSize(fontSmall).TextColor(t.TextMuted)
	for _, k := range keys {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, k.Key).FontSize(fontBody).Grow(1)
			ui.Text(c, strconv.Itoa(k.Uses)+tr(" 次")).FontSize(fontSmall).TextColor(t.TextMuted)
		})
	}
}

// completerAbbrPane is the abbreviation table: keys typed at a token boundary
// expand to what stands on the right when the space after them is typed. 删除
// asks once more in its own row, and both 删除 and 添加 state their answer in
// this section.
func (a *App) completerAbbrPane(c *ui.Context, t *ui.Theme, st *completer.FileStore) {
	section(c, t, tr("缩写"))
	ui.Text(c, tr("在行首或空白后输入左边的键并敲空格，自动展开成右边的内容。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	for i, ab := range a.completerUI.prefs.Abbr {
		i, ab := i, ab
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, ab.K+" → "+ab.V).FontSize(fontSmall).Grow(1)
			if a.completerUI.abbrDel == ab.K {
				// The second confirmation sits in the row it deletes.
				ui.Text(c, tr("确认删除？")).FontSize(fontMicro).TextColor(t.Warning)
				if ui.PrimaryButton(c.Key("complete:abbr:del:yes:"+ab.K), tr("确认删除")).Clicked() {
					a.completerDeleteAbbr(st, ab.K)
				}
				if ui.Button(c.Key("complete:abbr:del:no:"+ab.K), tr("取消")).Clicked() {
					a.completerUI.abbrDel = ""
					a.invalidateCompleterPanel()
				}
				return
			}
			if ui.Button(c.Key(fmt.Sprintf("complete:abbr:del:%d", i)), tr("删除")).Clicked() {
				a.completerUI.abbrDel = ab.K
				a.completerUI.abbrMsg = ""
				a.invalidateCompleterPanel()
			}
		})
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c.Key("complete:abbr:k"), &a.completerUI.abbrK).Placeholder("kl").Width(140)
		ui.Text(c, "→").FontSize(fontSmall).TextColor(t.TextMuted)
		ui.TextInput(c.Key("complete:abbr:v"), &a.completerUI.abbrV).Placeholder("kubectl logs").Grow(1)
		if ui.PrimaryButton(c.Key("complete:abbr:add"), tr("添加")).Clicked() {
			k := strings.TrimSpace(a.completerUI.abbrK)
			v := strings.TrimSpace(a.completerUI.abbrV)
			if k != "" && v != "" && !strings.ContainsAny(k, " \t") {
				a.completerUI.prefs.Abbr = append(a.completerUI.prefs.Abbr, completer.Abbr{K: k, V: v})
				a.completerUI.abbrK, a.completerUI.abbrV = "", ""
				a.completerSavePrefs(st, &a.completerUI.abbrMsg, tr("已添加缩写"))
			} else {
				a.completerUI.abbrMsg = tr("缩写键不能为空或含空格，右边也不能为空")
				a.invalidateCompleterPanel()
			}
		}
	})
	// What the table just did is stated in the table, under the row pressed.
	if a.completerUI.abbrMsg != "" {
		ui.Text(c, a.completerUI.abbrMsg).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
	}
}

// completerDeleteAbbr drops one abbreviation of the table once its second
// confirmation was pressed.
func (a *App) completerDeleteAbbr(st *completer.FileStore, key string) {
	out := make([]completer.Abbr, 0, len(a.completerUI.prefs.Abbr))
	for _, ab := range a.completerUI.prefs.Abbr {
		if ab.K != key {
			out = append(out, ab)
		}
	}
	a.completerUI.prefs.Abbr = out
	a.completerUI.abbrDel = ""
	a.completerSavePrefs(st, &a.completerUI.abbrMsg, tr("已删除缩写"))
}

// completerDataPane holds the data switches: pause recording, the scrub
// setting, retention and clearing this host's history.
func (a *App) completerDataPane(c *ui.Context, t *ui.Theme, st *completer.FileStore) {
	section(c, t, tr("数据"))

	changed := false
	if ui.Checkbox(c.Key("complete:paused"), &a.completerUI.prefs.Paused,
		tr("暂停记录（新命令不再写入磁盘）")).Changed() {
		changed = true
	}
	if ui.Checkbox(c.Key("complete:sanitize"), &a.completerUI.prefs.Sanitize,
		tr("落盘前脱敏（token、password= 之类的样式）")).Changed() {
		changed = true
	}
	days := float64(a.completerUI.prefs.RetentionDays)
	if ui.NumberInput(c.Key("complete:retention"), &days, 1, 3650, 1).Changed() {
		a.completerUI.prefs.RetentionDays = int(days)
		changed = true
	}
	if changed {
		a.completerSavePrefs(st, &a.completerUI.dataMsg, tr("已保存"))
	}
	ui.Text(c, tr("保留天数：超过天数的记录在下次整理时删除。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	host := a.completerPanelHost()
	if host != "" {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("清空 ")+host+tr(" 的历史记录")).FontSize(fontSmall).Grow(1)
			if a.completerUI.clearArmed {
				// 清空 deletes this host's whole history: a second press, in
				// this row, is what actually does it (#510 P2-4).
				ui.Text(c, tr("确认清空？")).FontSize(fontMicro).TextColor(t.Warning)
				if ui.PrimaryButton(c.Key("complete:clear:yes"), tr("确认清空")).Clicked() {
					a.completerClearHistory(st, host)
				}
				if ui.Button(c.Key("complete:clear:no"), tr("取消")).Clicked() {
					a.completerUI.clearArmed = false
					a.invalidateCompleterPanel()
				}
				return
			}
			if ui.Button(c.Key("complete:clear"), tr("清空")).Clicked() {
				a.completerUI.clearArmed = true
				a.completerUI.dataMsg = ""
				a.invalidateCompleterPanel()
			}
		})
	}
	// What 清空 just did is stated in this section, under the row pressed.
	if a.completerUI.dataMsg != "" {
		ui.Text(c, a.completerUI.dataMsg).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
	}
	ui.Text(c, tr("历史保存在 ~/.hufu-ssh/complete/，仅本机；删除文件即清空全部记录。")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Text(c, tr("候选还会参考远端 shell 自己的历史（~/.bash_history、~/.zsh_history、$HISTFILE）：只用于提示，不写入本机记录。")).
		FontSize(fontMicro).TextColor(t.TextMuted)
}

// completerClearHistory drops this host's recorded lines once 清空 was confirmed.
func (a *App) completerClearHistory(st *completer.FileStore, host string) {
	a.completerUI.clearArmed = false
	if err := st.ClearHost(host); err != nil {
		a.completerUI.dataMsg = tr("清空失败：") + err.Error()
	} else {
		a.completerUI.dataMsg = tr("已清空 ") + host
	}
	a.invalidateCompleterPanel()
}

// completerSavePrefs writes the edited preferences and redraws the panel. The
// feedback lands in the section whose button was pressed (card points at its
// own message field), so nothing is stated away from the click.
func (a *App) completerSavePrefs(st *completer.FileStore, card *string, msg string) {
	if err := st.SetPrefs(a.completerUI.prefs); err != nil {
		a.completerUI.abbrMsg, a.completerUI.dataMsg = "", ""
		*card = tr("保存失败：") + err.Error()
	} else {
		a.completerUI.abbrMsg, a.completerUI.dataMsg = "", ""
		*card = msg
		// Stored value is normalised; keep the panel in step with it.
		a.completerUI.prefs = st.Prefs()
	}
	a.invalidateCompleterPanel()
}

func (a *App) invalidateCompleterPanel() {
	a.invalidatePage(pageCompleter)
}
