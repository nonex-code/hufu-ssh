package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// The file panel's layout (issue #35), modelled on Xshell's SFTP pane: two
// panes — local on the left, remote on the right — each with its own toolbar,
// editable address bar and a table with column headers, the two transfers
// between them, and the transfer queue along the bottom. The logic behind the
// buttons (upload, download, drops, create, rename, delete, the tree and its
// history) stays in files.go and queue.go; this file is the look and the
// pointer/keyboard plumbing.

// filesUIState is the file panel's view state kept from frame to frame: the
// pane the keyboard acts on, whether the transfer queue is folded, and a
// handle on each pane's address field so the panel's keys know when the field
// has the keyboard. It lives on the App (filesUI) and not on terminalTab,
// whose size is pinned at its 1024-byte baseline with filePane as a value
// field.
type filesUIState struct {
	active  side // the pane the last click landed in
	touched bool // active holds a click rather than the zero value
	folded  bool // the transfer queue is folded to its title line
	inputs  map[*terminalTab]*filesInputs
}

// filesInputs are the handles of one tab's two address fields.
type filesInputs struct {
	local  ui.Handle
	remote ui.Handle
}

// filesInputs returns the handles for tb's address fields, creating them on
// first use. Main thread only.
func (a *App) filesInputs(tb *terminalTab) *filesInputs {
	if a.filesUI.inputs == nil {
		a.filesUI.inputs = map[*terminalTab]*filesInputs{}
	}
	in := a.filesUI.inputs[tb]
	if in == nil {
		in = &filesInputs{}
		a.filesUI.inputs[tb] = in
	}
	return in
}

// activeSide is the pane the toolbar keys and the pane menus act on.
func (a *App) activeSide() side {
	if a.filesUI.touched {
		return a.filesUI.active
	}
	return sideLocal
}

// touchSide records a click in one pane so F2, Delete and Ctrl+A know where
// they apply.
func (a *App) touchSide(s side) {
	a.filesUI.active = s
	a.filesUI.touched = true
}

// The file table's fixed columns. The name takes whatever is left of the row,
// so the two panes line up like a file manager's columns and 900 px still
// shows all four.
const (
	filesColSize float32 = 60
	filesColMode float32 = 66
	filesColTime float32 = 68
	filesMidW    float32 = 104
)

func (a *App) filesView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	fp := &tb.filesPane

	ui.Column(c).Grow(1).FillWidth().Padding(8).Gap(gapSmall).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("文件传输")).FontSize(fontCard).Bold()
			if fp.busy != "" {
				ui.Text(c, fp.busy).FontSize(fontMicro).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			ui.Text(c, tr("选中后点中间按钮，或把文件拖到另一侧")).FontSize(fontMicro).TextColor(t.TextMuted)
		})

		ui.Row(c).Grow(1).FillWidth().Gap(gapSmall).Children(func() {
			a.dirPaneView(c, t, tb, sideLocal)
			a.filesMiddle(c, t, tb)
			a.dirPaneView(c, t, tb, sideRemote)
		})

		a.filesQueueView(c, t, tb)
	})

	a.filesKeys(c, tb)
}

// filesKeys binds F2 (rename), Delete (delete) and Ctrl+A (select all) for
// the file panel, acting on the pane the last click landed in. A window
// shortcut claims the key before the focused control sees it, so these stay
// off while an inline editor is open or an address field has the keyboard:
// a Delete typed into the address bar must edit the path, not delete a file.
// F5 refreshes both panes and Esc leaves the panel through shortcuts.go and
// views.go.
func (a *App) filesKeys(c *ui.Context, tb *terminalTab) {
	fp := &tb.filesPane
	if fp.local.renaming != "" || fp.remote.renaming != "" || fp.local.creating || fp.remote.creating {
		return
	}
	in := a.filesInputs(tb)
	if c.Focused(in.local) || c.Focused(in.remote) {
		return
	}
	c.OnWindowShortcut(0, ui.KeyF2, func() { a.filesRename(tb) })
	c.OnWindowShortcut(0, ui.KeyDelete, func() { a.filesDelete(tb) })
	c.OnWindowShortcut(ui.Ctrl, ui.KeyA, func() { a.filesSelectAll(tb) })
}

// filesMiddle is the column between the panes: the two transfers that move a
// selection across, disabled while that side has nothing selected.
func (a *App) filesMiddle(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	fp := &tb.filesPane
	ui.Column(c.Key("f:mid")).Width(filesMidW).Shrink(0).FillHeight().
		Gap(gapSmall).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		up := ui.Button(c.Key("f:up"), tr("上传 →")).Height(34).Width(92).
			Disabled(fp.local.count() == 0).Tooltip(tr("上传所选到远端目录"))
		if up.Clicked() {
			a.touchSide(sideLocal)
			a.upload(tb)
		}
		down := ui.Button(c.Key("f:down"), tr("← 下载")).Height(34).Width(92).
			Disabled(fp.remote.count() == 0 || onlyParent(&fp.remote)).Tooltip(tr("下载所选到本地目录"))
		if down.Clicked() {
			a.touchSide(sideRemote)
			a.download(tb)
		}
		ui.Text(c, tr("或拖到另一侧")).FontSize(fontMicro).TextColor(t.TextMuted).TextAlign(ui.Center)
	})
}

func (a *App) dirPaneView(c *ui.Context, t *ui.Theme, tb *terminalTab, s side) {
	fp := &tb.filesPane
	p := fp.pane(s)
	p.ensure()
	prefix := fp.prefix(s)
	remote := s == sideRemote
	title := tr("本地")
	if remote {
		title = tr("远端 · ") + tb.host
	}

	card := ui.Column(c.Key(prefix+"pane")).Grow(1).FillHeight().Gap(gapTight).
		Background(t.Surface).Border(1, t.Border).Radius(radiusCard).Padding(8)

	// Dropping the other pane's selection here moves files into this pane's
	// target folder; files dragged in from the desktop upload to the remote
	// directory.
	over := false
	if d, ok := ui.DragOver[dragSelection](card); ok && d.from != s {
		over = true
	}
	if remote && card.FileDragOver() {
		over = true
	}
	if d, ok := ui.Drop[dragSelection](card); ok && d.from != s {
		a.dropSelection(tb, s, d)
	}
	if remote {
		if dropped := card.DroppedFiles(); len(dropped) > 0 {
			a.dropLocalFiles(tb, dropped)
		}
	}
	if over {
		card.Background(t.SurfaceHover).BorderColor(t.Accent)
	}

	card.Children(func() {
		// Which side this is, and how much is in it.
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fontBody).Bold().TextColor(t.Text)
			ui.Spacer(c)
			ui.Text(c, paneCountText(p)).FontSize(fontMicro).TextColor(t.TextMuted)
		})

		a.paneToolbar(c, t, tb, s)

		// The editable address bar: Enter jumps to the path.
		in := a.filesInputs(tb)
		ui.Row(c).FillWidth().Children(func() {
			addr := ui.TextInput(c.Key(prefix+"addr"), &p.addr).
				Font(mono).FontSize(fontMicro).Height(24).Grow(1).
				Label(tr("路径")).Tooltip(tr("路径栏：输入路径后回车跳转"))
			if remote {
				addr = addr.Ref(&in.remote)
			} else {
				addr = addr.Ref(&in.local)
			}
			if addr.Submitted() {
				a.touchSide(s)
				a.loadDir(tb, s, strings.TrimSpace(p.addr))
			}
		})

		a.dirHeader(c, t)
		a.dirList(c, t, tb, s)

		if p.err != "" {
			ui.Text(c, p.err).FontSize(fontMicro).TextColor(t.Danger).
				SingleLine().Tooltip(p.err)
		}
	})
}

// paneCountText is the line in a pane's title: how many entries the folder
// holds, and how many of them are selected.
func paneCountText(p *dirPane) string {
	n := len(p.children[p.root])
	text := fmt.Sprintf(tr("%d 项"), n)
	if m := p.count(); m > 0 {
		text += fmt.Sprintf(tr(" · 已选 %d 项"), m)
	}
	return text
}

// paneToolbar is one pane's row of actions: back, forward, up and refresh
// first, then the editing actions — new folder, rename, delete.
func (a *App) paneToolbar(c *ui.Context, t *ui.Theme, tb *terminalTab, s side) {
	fp := &tb.filesPane
	p := fp.pane(s)
	prefix := fp.prefix(s)
	remote := s == sideRemote

	ui.Row(c).FillWidth().Gap(gapTight).AlignItems(ui.Center).Children(func() {
		a.navButton(c, t, prefix+"back", "chevron-left", tr("后退"), p.canBack(), func() {
			a.touchSide(s)
			a.paneBack(tb, s)
		})
		a.navButton(c, t, prefix+"fwd", "chevron-right", tr("前进"), p.canForward(), func() {
			a.touchSide(s)
			a.paneForward(tb, s)
		})
		a.navButton(c, t, prefix+"up", "arrow-up", tr("上一级"), p.root != "", func() {
			a.touchSide(s)
			a.navigate(tb, s, parentOf(p.root, remote), true)
		})
		a.navButton(c, t, prefix+"refresh", "refresh", tr("刷新"), true, func() {
			a.touchSide(s)
			a.refreshTree(tb, s)
		})
		ui.Spacer(c)
		a.textButton(c, t, prefix+"mkdir", tr("新建文件夹"), t.Text, p.root != "", func() {
			a.touchSide(s)
			p.creating, p.newName = true, ""
			a.invalidate()
		})
		a.textButton(c, t, prefix+"rename", tr("重命名"), t.Text, p.count() == 1, func() {
			a.touchSide(s)
			a.filesRenameSide(tb, s)
		})
		// The destructive action is the window's own danger button, the same
		// look as 停止 in a forward row or 删除 in a table row (audit P2-3).
		ctButtonOn(c, t, prefix+"delete", tr("删除"), ctButtonRowDanger, tr("删除选中的条目"), p.count() > 0, func() {
			a.touchSide(s)
			a.paneDelete(tb, s)
		})
	})
	// 删除 asks once more under this pane's toolbar (#513), not in a window.
	if p.delAsk {
		if targets := p.selected(); len(targets) > 0 {
			inlineConfirmBar(c, t, prefix+"delete",
				tr("删除 ")+paneDeleteNote(targets),
				tr("目录会连同内容一起删除，不能撤销。"),
				tr("确认删除"),
				func() { a.paneDeleteNow(tb, s) },
				func() {
					p.delAsk = false
					a.invalidate()
				})
		}
	}
}

// dirHeader is the table's column header: name, size, permissions, modified.
// It shares the row's column widths, so every cell sits under its heading.
func (a *App) dirHeader(c *ui.Context, t *ui.Theme) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(4, 3).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Box(c).Width(14).Shrink(0)
		ui.Box(c).Width(13).Shrink(0)
		ui.Text(c, tr("名称")).FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).SingleLine()
		ui.Text(c, tr("大小")).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(filesColSize).Shrink(0).TextAlign(ui.End).SingleLine()
		ui.Text(c, tr("权限")).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(filesColMode).Shrink(0).SingleLine()
		ui.Text(c, tr("修改时间")).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(filesColTime).Shrink(0).SingleLine()
	})
}

// dirList is the scrollable list of one pane: the new-folder row while it is
// being typed, the tree of folders, or the empty state.
func (a *App) dirList(c *ui.Context, t *ui.Theme, tb *terminalTab, s side) {
	fp := &tb.filesPane
	p := fp.pane(s)
	remote := s == sideRemote

	scroll := ui.Scroll(c.Key(fp.prefix(s) + "list")).Grow(1).FillWidth().Gap(1)
	scroll.ContextMenu(func(m *ui.Menu) {
		if m.Item(tr("新建文件夹…")).Chosen() {
			a.touchSide(s)
			p.creating, p.newName = true, ""
			a.invalidate()
		}
		if m.Item(tr("全选")).Chosen() {
			a.selectAllIn(tb, s)
		}
		if m.Item(tr("刷新")).Chosen() {
			a.refreshTree(tb, s)
		}
	})
	scroll.Children(func() {
		if p.creating {
			ui.Row(c).Gap(gapTight).Padding(4, 2).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(14).Shrink(0)
				ui.Box(c).Width(13).Shrink(0)
				in := ui.TextInput(c.Key(fp.prefix(s)+"newname"), &p.newName).
					Placeholder(tr("新文件夹名")).Height(22).Grow(1).AutoFocus()
				if in.Submitted() {
					a.touchSide(s)
					a.paneCreate(tb, s, p.newName)
				}
			})
		}
		switch {
		case p.root == "":
			a.paneEmpty(c, t, "folder", tr("还没有目录"), tr("在地址栏输入路径后回车，或点刷新"))
			return
		case p.loading[p.root] && len(p.children[p.root]) == 0:
			a.paneEmpty(c, t, "refresh", tr("加载中…"), "")
			return
		}
		var walk func(dir string, depth int)
		walk = func(dir string, depth int) {
			if p.loading[dir] && len(p.children[dir]) > 0 {
				ui.Text(c, tr("加载中…")).FontSize(fontMicro).TextColor(t.TextMuted).
					Margin(float32(depth)*12+16, 0)
			}
			for _, e := range sortedEntries(p.children[dir]) {
				a.dirRow(c, t, tb, s, e, depth)
				if e.Dir && p.expanded[e.Path] {
					walk(e.Path, depth+1)
				}
			}
		}
		walk(p.root, 0)
		if len(p.children[p.root]) == 0 && !p.loading[p.root] {
			hint := tr("把这里的文件拖到另一侧即可下载")
			if remote {
				hint = tr("把文件拖到这里即可上传")
			}
			a.paneEmpty(c, t, "folder", tr("空目录"), hint)
		}
	})
}

// paneEmpty is a pane's empty or loading state: an icon over a line saying
// what is missing and a quieter line for the next step.
func (a *App) paneEmpty(c *ui.Context, t *ui.Theme, name, title, hint string) {
	ui.Column(c).FillWidth().Gap(4).AlignItems(ui.Center).Padding(0, 22).Children(func() {
		ui.Icon(c, icon(name)).Size(22, 22).TextColor(t.TextMuted.Alpha(0.55))
		ui.Text(c, title).FontSize(fontSmall).TextColor(t.TextMuted)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontMicro).TextColor(t.TextMuted.Alpha(0.8)).
				TextAlign(ui.Center)
		}
	})
}

// navButton is one of the small flat icon controls of a pane's toolbar.
func (a *App) navButton(c *ui.Context, t *ui.Theme, key, name, label string, enabled bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Width(22).Height(22).Radius(4)
	el.Children(func() {
		color := t.Text
		if !enabled {
			color = t.TextMuted.Alpha(0.4)
		}
		ui.Icon(c, icon(name)).Size(13, 13).TextColor(color)
	})
	if !enabled {
		return
	}
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		on()
	}
}

// textButton is a flat text control in a pane's toolbar. The words are painted
// through buttonText (a ButtonBase draws only its children), so the action is
// legible without hovering; a disabled one fades to the muted color.
//
// It is the toolbar's flat control, not an inline button of a panel: the four
// states of ctButton are for the actions inside panels (audit P2-3 boundary).
// A destructive toolbar action still uses the one danger look —
// ctButtonOn(…, ctButtonRowDanger, …), as 删除 in the file pane does.
func (a *App) textButton(c *ui.Context, t *ui.Theme, key, label string, color ui.Color, enabled bool, on func()) {
	el := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(label).
		Height(22).Padding(6, 2).Radius(5)
	if !enabled {
		color = t.TextMuted.Alpha(0.45)
	}
	buttonText(c, el, label, color)
	if !enabled {
		return
	}
	if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() {
		on()
	}
}

// dirRow is one entry of the table: chevron for a folder, an icon by kind, the
// name, then the size, permissions and modified time in their columns.
func (a *App) dirRow(c *ui.Context, t *ui.Theme, tb *terminalTab, s side, e agent.FileEntry, depth int) {
	fp := &tb.filesPane
	p := fp.pane(s)
	prefix := fp.prefix(s)
	remote := s == sideRemote

	var name ui.Element
	row := ui.Row(c.Key(prefix+e.Path)).FillWidth().Gap(gapSmall).AlignItems(ui.Center).
		Padding(4, 3).Radius(6)

	// A row drags itself, or the whole selection when it is part of one.
	paths := []string{e.Path}
	if p.sel[e.Path] {
		paths = p.selected()
	}

	// Drop targets: a folder row takes the other pane's selection, and a
	// remote folder row takes files dragged in from the desktop.
	drop := false
	if sel, ok := ui.Drop[dragSelection](row); ok && sel.from != s && e.Dir {
		a.dropSelectionInto(tb, s, e.Path, sel)
	}
	if remote && e.Dir {
		if files := row.DroppedFiles(); len(files) > 0 {
			a.dropLocalFilesInto(tb, e.Path, files)
		}
		if row.FileDragOver() {
			drop = true
		}
	}
	if over, ok := ui.DragOver[dragSelection](row); ok && over.from != s && e.Dir {
		drop = true
	}

	row.Children(func() {
		if depth > 0 {
			ui.Box(c).Width(float32(depth) * 12).Shrink(0)
		}
		if e.Dir {
			btn := ui.ButtonBase(c.Key(prefix + "expand:" + e.Path)).
				Label(tr("展开或折叠 ") + e.Name).Tooltip(tr("展开或折叠")).
				Width(panelsChevronW).Height(14).Radius(3)
			btn.Children(func() {
				// The same 22-DIP ▸/▾ marker the tables use; the tree's own
				// disclosure, so a folder opens the way a table row does.
				panelsChevron(c, t, p.expanded[e.Path])
			})
			if btn.Hovered() {
				btn.Background(t.SurfacePressed)
			}
			if btn.Clicked() {
				a.touchSide(s)
				a.toggleDir(tb, s, e.Path, !p.expanded[e.Path])
			}
		} else {
			ui.Box(c).Width(14).Shrink(0)
		}

		// The icon by kind, then the name in the kind's color.
		iconName := "file"
		if e.Dir {
			iconName = "folder"
		}
		ui.Icon(c, icon(iconName)).Size(13, 13).TextColor(fileColor(e, t)).Shrink(0)

		if p.renaming == e.Path {
			in := ui.TextInput(c.Key(prefix+"rename"), &p.renameText).
				Height(22).Grow(1).AutoFocus()
			name = in
			if in.Submitted() {
				a.paneRenameTo(tb, s, e.Path, p.renameText)
			}
		} else {
			name = ui.Text(c, e.Name).FontSize(fontBody).TextColor(fileColor(e, t)).
				SingleLine().Tooltip(e.Name)
			if e.Dir {
				name.Bold()
			}
			name.Grow(1)
			// The name is selectable text, so it takes the press itself: a
			// drag from the words has to start on the text too, or a file
			// could only be dragged by its icon and margins.
			name.Drag(dragSelection{from: s, paths: paths})
		}

		// 大小: right-aligned and monospaced; a folder has none.
		size := "—"
		if !e.Dir {
			size = humanSize(e.Size)
		}
		ui.Text(c, size).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(filesColSize).Shrink(0).TextAlign(ui.End).SingleLine()

		// 权限
		if mode := modeText(e); mode != "" {
			ui.Text(c, mode).Font(mono).FontSize(fontMicro).TextColor(modeColor(e, t)).
				Width(filesColMode).Shrink(0).SingleLine()
		} else {
			ui.Box(c).Width(filesColMode).Shrink(0)
		}

		// 修改时间
		ui.Text(c, modTimeText(e.ModTime)).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).
			Width(filesColTime).Shrink(0).SingleLine()
	})

	switch {
	case drop:
		row.Background(t.Accent.Alpha(0.16))
	case p.sel[e.Path]:
		row.Background(t.SurfacePressed)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}

	// Text is selectable, so it takes the pointer itself: the row's own
	// Clicked never fires for a press on the name. Ask both.
	clicked, mods := false, ui.Modifiers(0)
	if row.Clicked() {
		clicked, mods = true, row.ClickModifiers()
	}
	if name.Clicked() {
		clicked, mods = true, name.ClickModifiers()
	}
	if clicked {
		a.touchSide(s)
		switch {
		case mods&ui.Shift != 0:
			p.rangeTo(e.Path)
		case mods&(ui.Ctrl|ui.Super) != 0:
			p.toggle(e.Path)
		default:
			p.single(e.Path)
		}
	}
	// Double-clicking a folder enters it, as Xshell does: the pane lists it
	// and the address bar follows. The chevron still expands the tree in
	// place. Double-clicking a file transfers it to the other side's folder.
	if row.DoubleClicked() || name.DoubleClicked() {
		a.touchSide(s)
		switch {
		case e.Dir:
			a.navigate(tb, s, e.Path, true)
		case remote:
			p.single(e.Path)
			a.download(tb)
		default:
			p.single(e.Path)
			a.upload(tb)
		}
	}

	row.ContextMenu(func(m *ui.Menu) {
		if e.Dir {
			if m.Item(tr("进入目录")).Chosen() {
				a.navigate(tb, s, e.Path, true)
			}
			label := tr("展开")
			if p.expanded[e.Path] {
				label = tr("折叠")
			}
			if m.Item(label).Chosen() {
				a.toggleDir(tb, s, e.Path, !p.expanded[e.Path])
			}
			if m.Item(tr("设为上传/下载目标")).Chosen() {
				p.single(e.Path)
				a.touchSide(s)
				a.invalidate()
			}
		}
		if remote {
			if m.Item(tr("下载")).Chosen() {
				p.single(e.Path)
				a.touchSide(s)
				a.download(tb)
			}
		} else if m.Item(tr("上传到远端")).Chosen() {
			p.single(e.Path)
			a.touchSide(s)
			a.upload(tb)
		}
		if m.Item(tr("重命名")).Chosen() {
			a.filesRenameSide(tb, s)
		}
		if m.Item(tr("删除")).Chosen() {
			p.single(e.Path)
			a.touchSide(s)
			a.paneDelete(tb, s)
		}
		m.Separator()
		if m.Item(tr("新建文件夹…")).Chosen() {
			a.touchSide(s)
			p.creating, p.newName = true, ""
			a.invalidate()
		}
		if m.Item(tr("复制名称")).Chosen() {
			a.copyText(e.Name)
		}
		if m.Item(tr("复制路径")).Chosen() {
			a.copyText(e.Path)
		}
		if m.Item(tr("刷新")).Chosen() {
			a.refreshTree(tb, s)
		}
	})

	// A row drags itself, or the whole selection when it is part of one.
	row.Drag(dragSelection{from: s, paths: paths})
}

// --- keyboard actions on the active pane -----------------------------------------------------------------

// filesRename starts the inline rename on the active pane (F2).
func (a *App) filesRename(tb *terminalTab) { a.filesRenameSide(tb, a.activeSide()) }

// filesRenameSide starts the inline rename of the entry the pane acts on.
func (a *App) filesRenameSide(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	e, ok := p.focusedEntry(s == sideRemote)
	if !ok {
		return
	}
	p.single(e.Path)
	p.renaming, p.renameText = e.Path, e.Name
	a.touchSide(s)
	a.invalidate()
}

// filesDelete deletes the active pane's selection (Delete), through the same
// confirmation the delete button uses.
func (a *App) filesDelete(tb *terminalTab) {
	s := a.activeSide()
	if tb.filesPane.pane(s).count() == 0 {
		return
	}
	a.paneDelete(tb, s)
}

// filesSelectAll selects every entry the active pane shows (Ctrl+A).
func (a *App) filesSelectAll(tb *terminalTab) { a.selectAllIn(tb, a.activeSide()) }

// selectAllIn selects every entry the pane shows in its tree, top to bottom.
func (a *App) selectAllIn(tb *terminalTab, s side) {
	p := tb.filesPane.pane(s)
	vis := visibleEntries(p)
	if len(vis) == 0 {
		return
	}
	p.sel = make(map[string]bool, len(vis))
	for _, e := range vis {
		p.sel[e.Path] = true
	}
	// A new selection drops the delete confirmation armed on the old one (#513).
	p.delAsk = false
	if p.focus == "" {
		p.focus = vis[0].Path
	}
	a.touchSide(s)
	a.invalidate()
}

// visibleEntries is what a pane shows, in the order the rows are drawn: the
// root's children, folders first by name, with the open folders' children
// after each.
func visibleEntries(p *dirPane) []agent.FileEntry {
	var out []agent.FileEntry
	var walk func(dir string)
	walk = func(dir string) {
		for _, e := range sortedEntries(p.children[dir]) {
			out = append(out, e)
			if e.Dir && p.expanded[e.Path] {
				walk(e.Path)
			}
		}
	}
	if p.root != "" {
		walk(p.root)
	}
	return out
}

// sortedEntries is a listing in display order: folders first, then by name.
func sortedEntries(list []agent.FileEntry) []agent.FileEntry {
	out := make([]agent.FileEntry, len(list))
	copy(out, list)
	sortEntries(out)
	return out
}

// rangeTo is Shift+click: it selects every row between the last clicked one
// (the anchor) and path, in the order the pane draws them, replacing what was
// selected before. The anchor stays where it was, so a second Shift+click
// ranges from the same start.
func (p *dirPane) rangeTo(path string) {
	vis := visibleEntries(p)
	from, to := -1, -1
	for i, e := range vis {
		if e.Path == p.focus {
			from = i
		}
		if e.Path == path {
			to = i
		}
	}
	if from < 0 || to < 0 {
		p.single(path)
		return
	}
	if from > to {
		from, to = to, from
	}
	p.sel = make(map[string]bool, to-from+1)
	for i := from; i <= to; i++ {
		p.sel[vis[i].Path] = true
	}
	// A new selection drops the delete confirmation armed on the old one (#513).
	p.delAsk = false
}

// focusedEntry is the entry a keyboard action applies to: the last clicked
// row, or the only selected entry when nothing was clicked.
func (p *dirPane) focusedEntry(remote bool) (agent.FileEntry, bool) {
	if p.focus != "" {
		if e, ok := p.entry(p.focus, remote); ok {
			return e, true
		}
	}
	if len(p.sel) == 1 {
		for path := range p.sel {
			if e, ok := p.entry(path, remote); ok {
				return e, true
			}
		}
	}
	return agent.FileEntry{}, false
}

// modTimeText is the modified column: minute resolution for this year, the
// date alone for older files, and a dash when there is no timestamp.
func modTimeText(tm time.Time) string {
	if tm.IsZero() {
		return "—"
	}
	if tm.Year() == time.Now().Year() {
		return tm.Format("01-02 15:04")
	}
	return tm.Format("2006-01-02")
}
