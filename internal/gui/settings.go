package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// settingsItem is one page in the settings window's left column.
type settingsItem struct {
	key, label, hint string
}

var settingsItems = []settingsItem{
	{"language", "语言", "界面语言"},
	{"appearance", "外观", "窗口的浅色 / 深色"},
	{"terminal", "终端", "配色与字体"},
	{"shortcuts", "快捷键", "键盘操作整个界面"},
	{"policy", "命令策略", "AI 命令安全策略"},
	{"security", "安全", "主密码"},
	{"ai", "AI Copilot", "LLM 连接与策略"},
	{"mcp", "MCP", "外部工具服务器"},
	{"about", "关于", "版本、更新与开源项目"},
}

func settingsItemFor(key string) settingsItem {
	for _, it := range settingsItems {
		if it.key == key {
			return it
		}
	}
	return settingsItems[1]
}

// openSettings shows the settings page: a list of pages on the left and the
// chosen page on the right, as a tab of the main window (pages.go). Changes
// apply at once and go into gui.json; the master password is changed by the
// in-process agent. A second call only brings the open tab to the front.
func (a *App) openSettings() {
	if a.settingsTab == "" {
		a.settingsTab = "appearance"
	}
	a.resetPasswd()
	a.openPage(pageSettings)
}

func (a *App) closeSettings() {
	a.closePage(pageSettings)
}

// settingsView draws the settings page in its tab's content area.
func (a *App) settingsView(c *ui.Context) {
	t := a.applyTheme(c)
	if a.settingsTab == "" {
		a.settingsTab = "appearance"
	}

	ui.Row(c).Grow(1).FillWidth().Children(func() {
		a.settingsSidebar(c, t)
		ui.Box(c).Width(1).FillHeight().Background(t.Border)
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			it := settingsItemFor(a.settingsTab)
			ui.Row(c).Padding(24, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr(it.label)).FontSize(fontPage).Bold()
				ui.Text(c, tr(it.hint)).FontSize(fontSmall).TextColor(t.TextMuted)
			})
			ui.Divider(c)
			ui.Scroll(c).Grow(1).Padding(24).Gap(gapWide).Children(func() {
				switch a.settingsTab {
				case "language":
					a.languageSettings(c, t)
				case "terminal":
					a.terminalSettings(c, t)
				case "shortcuts":
					a.shortcutSettings(c, t)
				case "policy":
					a.policySettings(c, t)
				case "security":
					a.passwordPane(c, t)
				case "ai":
					a.aiSettings(c, t)
				case "mcp":
					a.mcpSettings(c, t)
				case "about":
					a.aboutSettings(c, t)
				default:
					a.appearanceSettings(c, t)
				}
			})
		})
	})
}

// settingsSidebar is the page list: one flat row per page, the chosen one on a
// card so it stands out without drawing a second navigation bar.
func (a *App) settingsSidebar(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Width(196).FillHeight().Padding(12, 18).Gap(2).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Padding(8, 6).Children(func() {
			logoMark(c, 20)
			ui.Text(c, tr("设置")).FontSize(fontBody).Bold()
		})
		ui.Spacer(c).Height(10)

		for _, it := range settingsItems {
			active := a.settingsTab == it.key
			row := ui.ButtonBase(c.Key("settings:page:"+it.key)).Label(tr(it.label)).
				FillWidth().Height(38).Padding(12, 0).Radius(radiusTab)
			row.Children(func() {
				color := t.TextMuted
				el := ui.Text(c, tr(it.label)).FontSize(fontBody)
				if active {
					color = t.Text
					el = el.Bold()
				}
				el.TextColor(color)
			})
			if active {
				row.Background(t.Surface).Border(1, t.Border)
			} else if row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() && !active {
				a.settingsTab = it.key
				a.invalidateSettings()
			}
		}

		ui.Spacer(c)
		ui.Text(c, strings.TrimSpace(a.opts.Version)).
			FontSize(fontMicro).TextColor(t.TextMuted).Padding(8, 0)
	})
}

func (a *App) languageSettings(c *ui.Context, t *ui.Theme) {
	p := a.prefs.normalized()
	section(c, t, tr("界面语言"))
	keys := []string{"system", "zh", "en"}
	labels := []string{tr("跟随系统"), tr("中文"), "English"}
	sel := 0
	for i, k := range keys {
		if p.Language == k {
			sel = i
		}
	}
	if ui.Segmented(c.Key("settings:language"), &sel, labels...).Changed() {
		a.prefs.Language = keys[sel]
		a.savePrefs()
	}
	ui.Text(c, tr("语言会立即应用到窗口、菜单和对话框。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
}

func (a *App) appearanceSettings(c *ui.Context, t *ui.Theme) {
	p := a.prefs.normalized()
	section(c, t, tr("窗口外观"))
	// The gallery: every theme as a card with a preview of its colors (or of
	// its background picture), its name and a hint; a click applies it at once
	// and the chosen card opens its accent border with a check.
	ui.Grid(c.Key("settings:themes")).Columns(3).Gap(10).FillWidth().Children(func() {
		for _, spec := range themeSpecs {
			a.themeCard(c, t, spec, p.Theme == spec.Key)
		}
	})
	ui.Text(c, tr("跟随系统会随系统的浅色 / 深色切换；白和黑固定不变。原生标题栏按钮也跟着变。")+
		tr("带背景图的主题在主窗口、各页面和拖出的独立窗口里都铺背景图，只有弹窗（授权、解锁、连接表单等）保持纯色；终端配色跟随主题，在带图主题下新开的终端会透出背景图。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	section(c, t, tr("快速切换"))
	ui.Text(c, tr("标签条右侧的主题按钮点一下列出全部主题（带色块预览），当前主题打勾；右键弹出同一个菜单，底部「更多主题设置…」进入这里。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
}

// themeCard is one theme of the gallery: a preview swatch, the name, and the
// hint saying whether it is light or dark and whether it carries a picture.
func (a *App) themeCard(c *ui.Context, t *ui.Theme, spec themeSpec, selected bool) {
	card := ui.ButtonBase(c.Key("theme:"+spec.Key)).Label(tr(spec.Label)).
		FillWidth().Padding(8).Radius(radiusCard).
		Border(2, t.Border).Background(t.Surface)
	if selected {
		card.BorderColor(t.Accent)
	} else if card.Hovered() {
		card.BorderColor(t.TextMuted)
	}
	card.Children(func() {
		// ButtonBase lays its children out in a row; the card stacks its
		// swatch over its name and hint in a column.
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			themeSwatch(c, spec)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
				name := ui.Text(c, tr(spec.Label)).FontSize(fontBody).TextColor(t.Text)
				if selected {
					name.Bold()
				}
				ui.Spacer(c)
				if selected {
					ui.Icon(c, icon("check")).Size(14, 14).TextColor(t.Accent)
				}
			})
			ui.Text(c, tr(spec.Hint)).FontSize(fontMicro).TextColor(t.TextMuted)
		})
	})
	if !selected && card.Clicked() {
		a.setTheme(spec.Key)
	}
}

// themeSwatch is the preview on a gallery card: the theme's page color (or
// its background picture under the scrim), with a mini card, a line of
// "text" and an accent pill on it, so the palette reads at a glance.
func themeSwatch(c *ui.Context, spec themeSpec) {
	pal := themePaletteOf(spec.Key)
	ui.Box(c.Key("theme:swatch:"+spec.Key)).FillWidth().Height(62).Radius(8).
		Background(pal.Background).Border(1, pal.Border).Clip().Children(func() {
		if spec.Key == "system" {
			// Half light, half dark: the system decides which side shows.
			ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(52).
				Background(themePaletteOf("dark").Background)
		}
		if src := themeBackground(spec.Key); src != nil {
			ui.Image(c, src).FillWidth().Height(62).Fit(ui.Cover)
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(pal.Scrim)
		}
		ui.Box(c).Absolute().Left(10).Top(12).Width(56).Height(20).Radius(5).
			Background(pal.Surface).Border(1, pal.Border)
		ui.Box(c).Absolute().Left(10).Top(40).Width(72).Height(5).Radius(2).
			Background(pal.TextMuted)
		ui.Box(c).Absolute().Left(10).Top(50).Width(38).Height(8).Radius(4).
			Background(pal.Accent)
	})
}

func (a *App) terminalSettings(c *ui.Context, t *ui.Theme) {
	p := a.prefs.normalized()
	section(c, t, tr("终端配色"))
	labels := make([]string, len(terminalPresets))
	chosen := tr(terminalPresets[0].Label)
	for i, tp := range terminalPresets {
		labels[i] = tr(tp.Label)
		if tp.Key == p.Terminal {
			chosen = labels[i]
		}
	}
	if ui.Select(c.Key("settings:terminal"), &chosen, labels).Changed() {
		for _, tp := range terminalPresets {
			if tr(tp.Label) == chosen {
				a.setTerminalTheme(tp.Key)
				break
			}
		}
	}
	look := terminalThemes(p.Terminal, p.Theme)
	palette := look.Light
	if t.Dark {
		palette = look.Dark
	}
	if palette != nil {
		palettePreview(c, palette)
	}
	if p.Terminal == "window" {
		ui.Text(c, tr("终端跟随当前主题的背景色、文字色与背景图；选了上面的预设则以预设为准。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
	}

	section(c, t, tr("字体"))
	ui.Text(c, tr("界面使用内置 Inter（中文回落到系统 UI 字体），终端使用内置 JetBrains Mono；")+
		tr("两者均以 SIL Open Font License 随程序分发。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
}

func (a *App) aboutSettings(c *ui.Context, t *ui.Theme) {
	ui.Row(c).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		logoMark(c, 40)
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, tr("虎符 hufu-ssh")).FontSize(fontCard).Bold()
			ui.Text(c, tr("虎符合一，凭据不出本机")).FontSize(fontSmall).TextColor(t.TextMuted)
		})
	})

	section(c, t, tr("版本"))
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, strings.TrimSpace(a.opts.Version)).Font(mono).FontSize(fontSmall)
		ui.Spacer(c)
		if ui.Button(c.Key("upd:check"), tr("检查更新")).
			Disabled(a.updChecking || a.updInstalling).Clicked() {
			a.checkUpdates(false)
		}
	})
	a.updateStatus(c, t)

	section(c, t, tr("自动更新"))
	if ui.Checkbox(c.Key("upd:auto"), &a.autoCheckUpdate, tr("启动时自动检查更新")).Changed() {
		a.updateToggle()
	}
	if ui.Checkbox(c.Key("upd:autoinstall"), &a.autoInstallUpdate,
		tr("发现新版本时自动下载并安装（重启后生效）")).Disabled(!a.autoCheckUpdate).Changed() {
		a.updateToggle()
	}
	ui.Text(c, tr("更新从 GitHub Releases 获取：先校验压缩包的 SHA256SUMS.txt，再替换当前可执行文件；")+
		tr("运行中的进程会在下次启动时使用新版本。")).
		FontSize(fontMicro).TextColor(t.TextMuted)

	section(c, t, tr("设计"))
	ui.Text(c, tr("窗口、CLI、MCP 和 agent 是同一个二进制；主密码只进入本机 agent，")+
		tr("服务器口令、私钥和提权口令都只存在 Argon2id + AES-256-GCM 加密的 vault 里。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	section(c, t, tr("开源项目"))
	ui.Text(c, tr("这个程序使用了下面这些开源项目；完整的版本与校验和见 go.mod / go.sum。")).
		FontSize(fontMicro).TextColor(t.TextMuted)
	for _, cr := range credits {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Link(c, cr.name, cr.url).FontSize(fontBody)
			ui.Text(c, cr.license).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Spacer(c)
			ui.Text(c, cr.use).FontSize(fontMicro).TextColor(t.TextMuted)
		})
	}
	ui.Text(c, tr("字体许可证全文随发布包分发：OFL-Inter.txt、OFL-JetBrainsMono.txt。")).
		FontSize(fontMicro).TextColor(t.TextMuted)
}

// updateStatus paints the current state of the update check in the About page.
func (a *App) updateStatus(c *ui.Context, t *ui.Theme) {
	switch {
	case a.updInstalling:
		ui.Text(c, tr("正在下载并安装更新…")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	case a.updChecking:
		ui.Text(c, tr("正在检查更新…")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	if a.updErr != "" {
		ui.Text(c, a.updErr).FontSize(fontSmall).TextColor(t.Danger)
	}
	if a.updDone {
		ui.Text(c, tr("更新已安装，重启后生效。")).FontSize(fontSmall).TextColor(t.Success)
		if ui.PrimaryButton(c.Key("upd:restart"), tr("重启并应用更新")).Clicked() {
			mygo.App.Relaunch()
		}
		return
	}
	if a.upd == nil {
		if !a.updLastCheck.IsZero() {
			ui.Text(c, tr("上次检查：")+a.updLastCheck.Local().Format("2006-01-02 15:04")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		}
		return
	}
	if !a.upd.Available {
		ui.Text(c, tr("已是最新版本（")+a.upd.Version+"）。").FontSize(fontSmall).TextColor(t.Success)
		return
	}
	ui.Text(c, tr("发现新版本 ")+a.upd.Version+tr("（当前 ")+strings.TrimSpace(a.opts.Version)+tr("）。")).
		FontSize(fontBody).TextColor(t.Accent)
	ui.Row(c).Gap(gapMid).Children(func() {
		if ui.PrimaryButton(c.Key("upd:install"), tr("下载并安装")).
			Disabled(a.updInstalling).Clicked() {
			a.installUpdate()
		}
		if ui.Button(c.Key("upd:page"), tr("打开 Release 页面")).Clicked() && a.upd.PageURL != "" {
			c.OpenURL(a.upd.PageURL)
		}
	})
}

func (a *App) policySettings(c *ui.Context, t *ui.Theme) {
	s := a.snapshot()

	section(c, t, tr("阻止列表"))
	ui.Text(c, tr("匹配的命令直接拒绝，不会弹出审批窗口。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	if s.policy != nil {
		for i, r := range s.policy.Block {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, r.Cmd+" "+r.Arg+" "+r.Path).
					FontSize(fontSmall).Grow(1)
			})
			_ = i
		}
	}
	if s.policy == nil || len(s.policy.Block) == 0 {
		ui.Text(c, tr("（空）")).FontSize(fontSmall).TextColor(t.TextMuted)
	}

	section(c, t, tr("审阅列表"))
	ui.Text(c, tr("匹配的命令会弹出审批窗口让人确认。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	if s.policy != nil {
		for _, r := range s.policy.Review {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, r.Cmd+" "+r.Arg+" "+r.Path).
					FontSize(fontSmall).Grow(1)
			})
		}
	}
	if s.policy == nil || len(s.policy.Review) == 0 {
		ui.Text(c, tr("（空）")).FontSize(fontSmall).TextColor(t.TextMuted)
	}

	section(c, t, tr("未列出的命令"))
	ui.Text(c, tr("不在以上两个列表中的命令直接放行。")).FontSize(fontSmall).TextColor(t.TextMuted)
	ui.Text(c, tr("没有配置 policy 时两个列表都是空的，等于不拦截任何命令。")).
		FontSize(fontSmall).TextColor(t.TextMuted)

	section(c, t, tr("编辑方式"))
	ui.Text(c, tr("窗口里不能编辑策略：在终端执行 hufu-ssh config edit，")+
		tr("在 defaults 下添加 policy.block 和 policy.review，保存后 vault 会重新加密。")).
		FontSize(fontSmall).TextColor(t.TextMuted)
	ui.Text(c, tr("示例：")+"{\"cmd\":\"reboot\"}, {\"cmd\":\"rm\",\"arg\":\"-rf\",\"path\":\"/\"}").
		Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
}

func (a *App) invalidateSettings() {
	a.invalidatePage(pageSettings)
}

func section(c *ui.Context, t *ui.Theme, label string) {
	ui.Text(c, label).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
}

// palettePreview shows the 16 program colors of a terminal theme.
func palettePreview(c *ui.Context, th *terminal.Theme) {
	ui.Row(c).Gap(3).Children(func() {
		for _, col := range th.Palette {
			ui.Box(c).Size(12, 12).Radius(3).Background(col)
		}
	})
}

// themeButton is the strip's theme switch (#39): a click opens a menu of every
// theme — a color swatch beside each name, the current one checked — and the
// same menu opens on a right click. The icon follows the current theme's side
// (a sun on a dark theme, a moon on a light one).
func (a *App) themeButton(c *ui.Context, t *ui.Theme) {
	cur := a.prefs.normalized().Theme
	name := "moon"
	if t.Dark {
		name = "sun"
	}
	label := fmt.Sprintf(tr("主题：%s（点击切换）"), tr(themeSpecFor(cur).Label))
	// The button opens the menu on a left click (PopoverMenuButton), and a
	// wrapper around it opens the same menu on a right click: one element
	// cannot carry both, as their panels would share a key.
	ui.Box(c.Key("strip:theme:wrap")).Children(func() {
		el := ui.ButtonBase(c.Key("strip:theme")).Label(label).Tooltip(label).
			Width(controlH).Height(controlH).Radius(radiusTab)
		el.Children(func() {
			ui.Icon(c, icon(name)).Size(iconSize, iconSize).TextColor(t.TextMuted)
		})
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		el.PopoverMenuButton(a.themeMenu)
	}).PopoverMenu(a.themeMenu)
}

// baseTheme reports whether a key is one of the three plain appearances that
// came before the gallery: 跟随系统, 白 and 黑.
func baseTheme(key string) bool {
	return key == "system" || key == "light" || key == "dark"
}

// themeMenu fills the theme button's menu: a 基础 group of the three plain
// appearances, a 主题 group of the six gallery themes, and at the bottom a way
// into the appearance page of the settings window. Choosing an item applies
// the theme at once; the current one is checked.
func (a *App) themeMenu(m *ui.Menu) {
	cur := a.prefs.normalized().Theme
	item := func(spec themeSpec, label string) {
		it := m.Item(label).Radio(cur == spec.Key).
			Tooltip(label + " · " + tr(spec.Hint)).
			Content(func(x ui.MenuItemContent) { themeMenuRow(x, spec, label) })
		if it.Chosen() && cur != spec.Key {
			a.setTheme(spec.Key)
		}
	}
	m.Item(tr("基础")).Disabled(true)
	for i, key := range appearanceKeys {
		item(themeSpecFor(key), tr(appearanceLabels[i]))
	}
	m.Separator()
	m.Item(tr("主题")).Disabled(true)
	for _, spec := range themeSpecs {
		if !baseTheme(spec.Key) {
			item(spec, tr(spec.Label))
		}
	}
	m.Separator()
	if m.Item(tr("更多主题设置…")).Chosen() {
		a.settingsTab = "appearance"
		a.openSettings()
	}
}

// themeMenuRow is what one theme's menu item shows: its color chip, its name
// and its hint on a smaller line beside it.
func themeMenuRow(x ui.MenuItemContent, spec themeSpec, label string) {
	c := x.Context
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		themeMenuSwatch(c, spec)
		ui.Text(c, label).FontSize(fontBody).TextColor(x.Text)
		ui.Text(c, tr(spec.Hint)).FontSize(fontMicro).TextColor(x.Muted)
	})
}

// themeMenuSwatch is the color chip beside a theme's name in the menu: the
// theme's page color with a pill of its accent on it. 跟随系统 is half light,
// half dark, as the system decides which side shows.
func themeMenuSwatch(c *ui.Context, spec themeSpec) {
	pal := themePaletteOf(spec.Key)
	ui.Box(c.Key("theme:menu:"+spec.Key)).Width(18).Height(18).Radius(5).
		Background(pal.Background).Border(1, pal.Border).Clip().Children(func() {
		if spec.Key == "system" {
			ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(9).
				Background(themePaletteOf("dark").Background)
		}
		ui.Box(c).Absolute().Left(4).Bottom(4).Width(10).Height(6).Radius(2).
			Background(pal.Accent)
	})
}

// --- changing preferences ----------------------------------------------------

func (a *App) setAppearance(key string) {
	a.prefs.Appearance = key
	a.prefs.Theme = key
	a.savePrefs()
}

// setTheme picks one theme of the gallery. savePrefs normalises the pair, so
// Appearance follows the theme's light/dark side (or stays system).
func (a *App) setTheme(key string) {
	a.prefs.Theme = key
	a.prefs.Appearance = themeSpecFor(key).appearance()
	a.savePrefs()
}

func (a *App) setTerminalTheme(key string) {
	a.prefs.Terminal = key
	a.savePrefs()
}

// savePrefs normalises, applies and persists the choice, then repaints every
// window. Main thread only.
func (a *App) savePrefs() {
	a.prefs = a.prefs.normalized()
	setLanguage(a.prefs.Language)
	if a.window() != nil {
		mygo.Theme.SetSource(mygo.ThemeSource(a.prefs.source()))
	}
	// The terminal follows both the app theme and the terminal palette
	// (issue #38): a live terminal repaints on either change.
	a.refreshTerminalThemes()
	a.saveGeometry()
	a.invalidate()
	a.invalidateSettings()
	a.invalidatePage(pageServers)
	a.invalidatePage(pageActivity)
	a.invalidatePage(pageOps)
	a.invalidatePage(pageCompleter)
	a.invalidatePage(pageHelp)
	// Torn-out windows carry the same theme and repaint with it.
	a.invalidateDetached()
	if a.popup != nil {
		a.popup.Invalidate()
	}
	if a.editor != nil {
		a.editor.Invalidate()
	}
	if a.hostKeyWin != nil {
		a.hostKeyWin.Invalidate()
	}
	if a.confirmWin != nil {
		a.confirmWin.Invalidate()
	}
	if a.groupWin != nil {
		a.groupWin.Invalidate()
	}
	if a.authWin != nil {
		a.authWin.Invalidate()
	}
	if a.mfaWin != nil {
		a.mfaWin.Invalidate()
	}
	if a.pickWin != nil {
		a.pickWin.Invalidate()
	}
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Invalidate()
	}
	// The help page's web view paints its own document: emptying the palette
	// block it was colored with makes the next frame it draws load the guide
	// again in the new theme's colors (helpRecolor).
	a.helpState().colored = ""
}
