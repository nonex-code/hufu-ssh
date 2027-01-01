package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
)

// The 镜像 tab: the image list is read by refreshContainers (docker images /
// podman images), and this file adds what a human actually does with it —
// pull, search, import (a tar on the host, or a local one uploaded first),
// build, and the two prunes, plus the per image verbs push / save / update /
// tag / rmi.
//
// Every command is built by internal/container's pure functions, which
// validate the value and quote it; every changing one is plan-first: it arms
// the page's confirmation strip with a closure over guiPendingWrite.build, so
// the exact argv is on screen before anything happens, and the write itself
// still goes out through hooks.write(..., true) with RequireApproval. Reads
// (the search) go through hooks.run and never ask for approval.
//
// One tool at a time sits above the list (ctSegment switch): the five forms
// would push the table out of a 900x600 window stacked on top of each other.

// imagesTool is the tool the toolbar shows.
type imagesTool uint8

const (
	imagesToolPull imagesTool = iota
	imagesToolSearch
	imagesToolImport
	imagesToolBuild
	imagesToolPrune
)

// imagesState is the 镜像 tab's own state. It is allocated on first use and
// reached through containerPane.imagesState(), so the pane itself stays inside
// its size budget (perf_test.go).
type imagesState struct {
	tool imagesTool

	// pull / 更新
	pullRef string

	// search (read-only)
	searchTerm string
	searchFor  string
	searchRows []container.ImageSearchResult
	searchErr  string
	searchBusy bool
	searched   bool

	// import: a tar already on the host (loadPath), or a local tar uploaded
	// to importHost first (derived from the file name when left empty)
	loadPath    string
	importLocal string
	importHost  string
	uploadBusy  bool
	uploadNote  string

	// build
	buildTag  string
	buildFile string
	buildCtx  string

	// the targets the row actions 导出 and 标签 use
	savePath string
	tagDst   string

	// formErr is the tool card's own error line: a form that armed nothing
	// says why under its own row of inputs (#516 P1-5⑯).
	formErr string
	// rowErr is the open row's own error line: an action of that row that
	// built no command says why in the row's panel, under its buttons.
	rowErr string

	// importErr is the import form's own error line (#516 P1-5⑯): what 开始导入
	// / 上传并导入 refused is stated in the form card, not at the top of the
	// page.
	importErr string

	// rowForm is the input the open row is showing under its own actions:
	// "save" for 导出路径, "tag" for 新标签, "" for none. It sits in the
	// open row's panel, never at the top of the page (#506 P1-1③).
	rowForm string

	// 清理 and 删除 options: the -f of rmi and the -a of image prune are
	// explicit switches, and the confirmation strip spells both out
	pruneAll bool
	forceRm  bool

	// expanded is the one row whose panel is open ("img:<ref>" in the local
	// list, "search:<name>" in the search table; "" for none): a row is a
	// list entry only, and its buttons live in the panel it opens under itself.
	expanded string
}

// imagesToolChoice is one segment of the toolbar switch: the tool, its key and
// the Chinese label tr() translates.
type imagesToolChoice struct {
	tool  imagesTool
	key   string
	label string
}

// imageToolChoices is the toolbar's switch, in the order it draws.
func imageToolChoices() []imagesToolChoice {
	return []imagesToolChoice{
		{imagesToolPull, "pull", "拉取"},
		{imagesToolSearch, "search", "搜索"},
		{imagesToolImport, "import", "导入"},
		{imagesToolBuild, "build", "构建"},
		{imagesToolPrune, "prune", "清理"},
	}
}

// imageRowActions is the per image menu, in the order the row draws it. rmi
// carries the -f only when the human ticked the switch, and the strip shows
// which of the two it is.
func imageRowActions() []containerRowAction {
	return []containerRowAction{
		{"push", "推送"},
		{"update", "更新"},
		{"save", "导出"},
		{"tag", "标签"},
		{"rmi", "删除"},
	}
}

// armImageWrite arms the page's confirmation strip with a command this tab
// built. Every changing action of the tab goes through here; the reason a
// builder refused lands in errOut — the tool form's own line (formErr) or the
// open row's (rowErr), never in a page-level error at the top (#516 P1-5⑯).
func (a *App) armImageWrite(tb *terminalTab, errOut *string, build func(container.Backend) (string, error)) {
	a.armPendingWriteFor(tb, &guiPendingWrite{kind: "image", build: build}, errOut)
}

// armImagePull arms `pull <ref>`: the 拉取 button and the 更新 of one image are
// the same command, which is what an update means in docker and podman.
func (a *App) armImagePull(tb *terminalTab, errOut *string, ref string) {
	ref = strings.TrimSpace(ref)
	a.armImageWrite(tb, errOut, func(b container.Backend) (string, error) {
		return container.PullImageCommand(b, ref)
	})
}

// imageRowWrite arms the action of one image row. The targets 导出 and 标签
// need (a path, a new tag) are read once, here, so an edit of the form after
// the click cannot change the command the human confirmed. A reason the
// builder gives is stated in the row's own panel (st.rowErr).
func (a *App) imageRowWrite(tb *terminalTab, st *imagesState, ref, action string) {
	ref = strings.TrimSpace(ref)
	errOut := &st.rowErr
	switch action {
	case "push":
		a.armImageWrite(tb, errOut, func(b container.Backend) (string, error) {
			return container.PushImageCommand(b, ref)
		})
	case "update":
		a.armImagePull(tb, errOut, ref)
	case "save":
		path := strings.TrimSpace(st.savePath)
		a.armImageWrite(tb, errOut, func(b container.Backend) (string, error) {
			return container.SaveImageCommand(b, ref, path)
		})
	case "tag":
		dst := strings.TrimSpace(st.tagDst)
		a.armImageWrite(tb, errOut, func(b container.Backend) (string, error) {
			return container.TagImageCommand(b, ref, dst)
		})
	case "rmi":
		force := st.forceRm
		a.armImageWrite(tb, errOut, func(b container.Backend) (string, error) {
			return container.RemoveImageCommand(b, ref, force)
		})
	}
}

// searchImages runs the registry search: read-only, so it goes through
// hooks.run and never asks for approval. A failed search (no network, a
// registry the runtime cannot reach, an old runtime without --format) is kept
// in the tab and shown where the results would be, with the runtime's own
// words.
func (a *App) searchImages(tb *terminalTab) {
	cp := &tb.containerPane
	st := cp.imagesState()
	// One search at a time: a second click while a search is in flight would
	// let the older answer overwrite the newer one. refreshCompose and
	// refreshK8s guard their reads the same way.
	if st.searchBusy {
		return
	}
	term := strings.TrimSpace(st.searchTerm)
	cmd, err := container.SearchImageCommand(cp.backend, term)
	if err != nil {
		// A search that cannot even be built is stated where the answer would
		// be (imageSearchTable), like a search that failed on the host.
		st.searched = true
		st.searchFor = term
		st.searchRows = nil
		st.searchErr = err.Error()
		a.invalidate()
		return
	}
	st.searchBusy = true
	st.searched = true
	st.searchFor = term
	st.searchErr = ""
	st.formErr = ""
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	apply := func(out string, err error) {
		st.searchBusy = false
		if err != nil {
			st.searchRows = nil
			st.searchErr = err.Error()
			a.invalidate()
			return
		}
		st.searchErr = ""
		st.searchRows = container.ParseImageSearch(out)
		// A new answer is a new table: no row of the old one stays open.
		st.expanded = ""
		st.rowForm = ""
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

// imageUploadTarget is where a local tar lands on the host: the path the form
// names, or /tmp/<file name> when it is left empty. The derived path is shown
// before the upload, so it is never a surprise.
func imageUploadTarget(local, host string) string {
	if h := strings.TrimSpace(host); h != "" {
		return h
	}
	base := filepath.Base(strings.TrimSpace(local))
	if base == "" || base == "." || base == "/" || base == string(filepath.Separator) {
		return ""
	}
	return "/tmp/" + base
}

// importResult is what one local import came back with: how much the upload
// moved, and whether the upload and the load each failed. Both are reported
// apart, because an upload that moved half a file and then failed to load it is
// a different situation from a tar that never arrived.
type importResult struct {
	bytes     int64
	uploadErr error
	loadErr   error
}

// importLocalImage uploads a local tar to the host and then loads it. The
// upload uses the repository's one transfer path (a.uploadToHost, the seam the
// file panel uploads through) and the load is the ordinary confirmed write, so
// it still carries RequireApproval. The plan line above the button shows the
// upload target and the exact load command before the click.
func (a *App) importLocalImage(tb *terminalTab) {
	cp := &tb.containerPane
	st := cp.imagesState()
	local := strings.TrimSpace(st.importLocal)
	if local == "" {
		st.importErr = tr("先填本地文件路径")
		a.invalidate()
		return
	}
	if fi, err := os.Stat(local); err != nil {
		st.importErr = tr("没有找到本地文件：") + local
		a.invalidate()
		return
	} else if fi.IsDir() {
		st.importErr = tr("这是一个目录，需要选择 tar 文件：") + local
		a.invalidate()
		return
	}
	remote := imageUploadTarget(local, st.importHost)
	cmd, err := container.LoadImageCommand(cp.backend, remote)
	if err != nil {
		st.importErr = err.Error()
		a.invalidate()
		return
	}
	if st.uploadBusy {
		return
	}
	st.uploadBusy = true
	st.uploadNote = ""
	st.importErr = ""
	host := tb.host
	hooks := a.containerHooks(tb)
	a.invalidate()

	work := func() importResult {
		res := importResult{}
		n, uerr := a.uploadToHost(context.Background(), host, local, remote, daemon.FileFilter{})
		res.bytes = n
		if uerr != nil {
			res.uploadErr = uerr
			return res
		}
		_, _, res.loadErr = hooks.write(context.Background(), host, cmd, true)
		return res
	}
	apply := func(res importResult) {
		st.uploadBusy = false
		if res.uploadErr != nil {
			st.uploadNote = ""
			st.importErr = res.uploadErr.Error()
			a.invalidate()
			return
		}
		st.uploadNote = fmt.Sprintf(tr("已上传 %d 字节到 %s"), res.bytes, remote)
		if res.loadErr != nil {
			st.importErr = res.loadErr.Error()
			a.invalidate()
			return
		}
		st.importErr = ""
		a.refreshContainers(tb)
		a.invalidate()
	}
	if a.window() == nil {
		apply(work())
		return
	}
	go func() {
		res := work()
		a.onMain(func() { apply(res) })
	}()
}

// imageActionRef is the reference a row action uses: the repo:tag docker
// lists, or — for a dangling image, whose repo:tag is <none>:<none> — the id.
// usable says whether it can be pushed, saved, tagged or pulled at all; a
// dangling image can only be deleted.
func imageActionRef(img container.Image) (ref string, usable bool) {
	tag := strings.TrimSpace(img.RepoTag)
	if tag == "" || strings.Contains(tag, "<none>") {
		return shortID(img.ID), false
	}
	return tag, true
}

// Column widths of the image table and of the search table.
const (
	ctImgStarsW    = 52
	ctImgOfficialW = 60
	ctImgPullW     = 56
	ctSearchNameW  = 220
)

// containerImagesView renders the 镜像 tab: the tool card, then the table card —
// the local image list, or the answer of the last search while there is one.
// The two never share the page: at 900x600 a search table above the list would
// push the list out of the window, and the search is one click from being
// cleared anyway.
func (a *App) containerImagesView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	st := cp.imagesState()
	a.imageToolCard(c, t, tb, cp, st)
	a.imageTableCard(c, t, tb, cp, st)
}

// imageToolCard is the form card: the tool switch and the form of the tool that
// is on screen. The targets of the row actions (导出路径, 新标签) are not here:
// they belong to the row they act on and open under it (imageRowForm).
func (a *App) imageToolCard(c *ui.Context, t *ui.Theme, tb *terminalTab, cp *containerPane, st *imagesState) {
	ctCard(c, t, 0).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ctSegmented(c, t, func() {
				for _, ch := range imageToolChoices() {
					ch := ch
					active := ch.tool == st.tool
					el := ctSegment(c, t, "ct:img:tool:"+ch.key, tr(ch.label), active)
					if el.Clicked() && !active {
						// The strip belongs to the command it shows; a form
						// that leaves the screen takes its arming with it.
						cp.setPendingWrite(nil)
						st.tool = ch.tool
						st.formErr = ""
						st.importErr = ""
						st.rowErr = ""
					}
				}
			})
			ui.Spacer(c)
			if st.uploadBusy {
				ui.Text(c, tr("上传中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			if st.searchBusy {
				ui.Text(c, tr("搜索中…")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		})
		switch st.tool {
		case imagesToolPull:
			a.imagePullForm(c, t, tb, st)
		case imagesToolSearch:
			a.imageSearchForm(c, t, tb, st)
		case imagesToolImport:
			a.imageImportForm(c, t, tb, cp, st)
		case imagesToolBuild:
			a.imageBuildForm(c, t, tb, st)
		case imagesToolPrune:
			a.imagePruneForm(c, t, tb, st)
		}
		// A form whose button built no command says why under its own inputs
		// (#516 P1-5⑯).
		if st.formErr != "" {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
				ui.Text(c, st.formErr).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
			})
		}
	})
}

func (a *App) imagePullForm(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("镜像引用")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:pull"), &st.pullRef).
			Placeholder(tr("例如 nginx:1.25 或 registry:5000/team/app:v2")).Grow(1)
		ctButton(c, t, "ct:img:pull:go", tr("开始拉取"), ctButtonPrimary, tr("先在下方的确认条显示完整命令"), func() {
			a.armImagePull(tb, &st.formErr, st.pullRef)
		})
	})
}

func (a *App) imageSearchForm(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("关键词")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:search"), &st.searchTerm).
			Placeholder(tr("例如 nginx 或 library/alpine")).Grow(1)
		ctButton(c, t, "ct:img:search:go", tr("开始搜索"), ctButtonPrimary, tr("在镜像仓库里搜索（只读，不改主机）"), func() {
			a.searchImages(tb)
		})
	})
}

// imageImportForm is the two ways a tar reaches the host: a file that is
// already there, or a local file uploaded first.
func (a *App) imageImportForm(c *ui.Context, t *ui.Theme, tb *terminalTab, cp *containerPane, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("主机文件")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:loadpath"), &st.loadPath).
			Placeholder(tr("主机上已有的 tar，例如 /root/nginx.tar")).Grow(1)
		ctButton(c, t, "ct:img:load:go", tr("开始导入"), ctButtonPrimary, tr("load -i <主机文件>"), func() {
			path := strings.TrimSpace(st.loadPath)
			a.armImageWrite(tb, &st.formErr, func(b container.Backend) (string, error) {
				return container.LoadImageCommand(b, path)
			})
		})
	})
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("本地文件")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:importlocal"), &st.importLocal).
			Placeholder(tr("本机的 tar 路径，先上传到主机")).Grow(1)
		ui.Text(c, tr("主机目标")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:importhost"), &st.importHost).
			Placeholder(tr("留空 = /tmp/<文件名>")).Width(ctSearchNameW)
		ctButton(c, t, "ct:img:import:go", tr("上传并导入"), ctButtonPlain,
			tr("先把本地文件上传到主机，再执行 load -i"), func() {
				a.importLocalImage(tb)
			})
	})
	if local := strings.TrimSpace(st.importLocal); local != "" {
		remote := imageUploadTarget(local, st.importHost)
		plan := tr("先上传：") + local + " → " + remote
		if cmd, err := container.LoadImageCommand(cp.backend, remote); err == nil {
			plan += tr("，然后执行：") + cmd
		}
		ui.Text(c, plan).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
	}
	if st.uploadNote != "" {
		ui.Text(c, st.uploadNote).FontSize(fontMicro).TextColor(t.Success).SingleLine()
	}
	// A refused import says why inside this form, under its two buttons.
	if st.importErr != "" {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, st.importErr).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
		})
	}
}

func (a *App) imageBuildForm(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("标签")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:buildtag"), &st.buildTag).
			Placeholder(tr("例如 app:dev")).Width(150)
		ui.Text(c, "Dockerfile").FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:buildfile"), &st.buildFile).
			Placeholder(tr("留空 = 上下文里的 Dockerfile")).Width(200)
		ui.Text(c, tr("上下文")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key("ct:img:buildctx"), &st.buildCtx).
			Placeholder(tr("主机上的目录，例如 /srv/app")).Grow(1)
		ctButton(c, t, "ct:img:build:go", tr("开始构建"), ctButtonPrimary, tr("build -t <标签> <上下文>"), func() {
			tag, file, dir := strings.TrimSpace(st.buildTag), strings.TrimSpace(st.buildFile), strings.TrimSpace(st.buildCtx)
			a.armImageWrite(tb, &st.formErr, func(b container.Backend) (string, error) {
				return container.BuildImageCommand(b, tag, file, dir)
			})
		})
	})
}

func (a *App) imagePruneForm(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("构建缓存")).FontSize(fontMicro).TextColor(t.TextMuted)
		ctButton(c, t, "ct:img:prune:builder", tr("清理构建缓存"), ctButtonPlain, tr("builder prune -f"), func() {
			a.armImageWrite(tb, &st.formErr, func(b container.Backend) (string, error) {
				return container.BuilderPruneCommand(b)
			})
		})
		ui.Spacer(c)
		ui.Checkbox(c.Key("ct:img:prune:all"), &st.pruneAll, tr("含全部未使用镜像（-a）"))
		ctButton(c, t, "ct:img:prune:images", tr("清理镜像"), ctButtonRowDanger, tr("image prune -f [-a]"), func() {
			all := st.pruneAll
			a.armImageWrite(tb, &st.formErr, func(b container.Backend) (string, error) {
				return container.ImagePruneCommand(b, all)
			})
		})
	})
}

// imageSearchTable is the registry answer: name, description, stars and whether
// the image is the official one, each row able to pull that image. A failed
// search shows the runtime's reason where the table would be, and 清空结果 goes
// back to the local list.
func (a *App) imageSearchTable(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState) {
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		title := tr("搜索结果")
		if st.searchFor != "" {
			title += " · " + st.searchFor
		}
		ui.Text(c, title).FontSize(fontSmall).Bold().TextColor(t.TextMuted).SingleLine()
		ui.Spacer(c)
		if st.searchErr == "" {
			ui.Text(c, fmt.Sprintf(tr("%d 条"), len(st.searchRows))).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ctButton(c, t, "ct:img:search:clear", tr("清空结果"), ctButtonPlain, tr("清空结果，回到本地镜像"), func() {
			st.searched = false
			st.searchRows = nil
			st.searchErr = ""
			st.searchFor = ""
			st.expanded = ""
			st.rowForm = ""
		})
	})
	if st.searchErr != "" {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
			ui.Text(c, st.searchErr).FontSize(fontSmall).TextColor(t.Danger)
		})
		ui.Text(c, tr("搜索失败常见原因：主机连不上镜像仓库、运行时太旧不支持 --format、公司代理未配置")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		return
	}
	if len(st.searchRows) == 0 {
		ctEmptyState(c, t, "cube", tr("没有搜到镜像"), tr("换个关键词再试"))
		return
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ctColHeader(c, t, tr("名称"), ctSearchNameW, false)
		ctColHeader(c, t, tr("描述"), 0, true)
		ctColHeader(c, t, tr("星标"), ctImgStarsW, false)
		ctColHeader(c, t, tr("官方"), ctImgOfficialW, false)
		ctColHeader(c, t, "", panelsChevronW, false)
	})
	ui.Divider(c)
	ui.Scroll(c).Grow(1).Children(func() {
		for i, row := range st.searchRows {
			row := row
			key := "search:" + row.Name
			open := st.expanded == key
			clicked := panelsRow(c, t, "ct:img:searchrow:"+row.Name, open, func() {
				ui.Text(c, row.Name).Width(ctSearchNameW).Font(mono).FontSize(fontSmall).SingleLine()
				desc := row.Description
				if desc == "" {
					desc = "—"
				}
				ui.Text(c, desc).Grow(1).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
				ui.Text(c, row.Stars).Width(ctImgStarsW).Font(mono).FontSize(fontMicro).
					TextColor(t.TextMuted).SingleLine()
				ui.Row(c).Width(ctImgOfficialW).AlignItems(ui.Center).Children(func() {
					if row.Official {
						ctBadge(c, t, tr("官方"), t.Success, ctImgOfficialW)
					} else {
						ui.Text(c, "—").FontSize(fontMicro).TextColor(t.TextMuted)
					}
				})
			})
			if clicked {
				st.expanded = ""
				if !open {
					st.expanded = key
				}
				open = !open
				a.invalidate()
			}
			if open {
				panelsExpand(c, t, func() {
					panelsActions(c, func() {
						ctButton(c, t, "ct:img:search:pull:"+row.Name, tr("拉取镜像"), ctButtonRow,
							tr("拉取这个镜像"), func() {
								a.armImagePull(tb, &st.rowErr, row.Name)
							})
					})
				})
			}
			if i < len(st.searchRows)-1 {
				ui.Divider(c)
			}
		}
	})
}

// imageTableCard is the table card: the local images, or the open search's
// answer instead of them.
func (a *App) imageTableCard(c *ui.Context, t *ui.Theme, tb *terminalTab, cp *containerPane, st *imagesState) {
	ctCard(c, t, 1).Gap(gapSmall).Children(func() {
		if st.searched {
			a.imageSearchTable(c, t, tb, st)
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("本地镜像")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			ui.Spacer(c)
			ui.Checkbox(c.Key("ct:img:forcerm"), &st.forceRm, tr("删除时加 -f（强制）")).
				Tooltip(tr("确认条会显示实际的 rmi 命令"))
		})
		if len(cp.images) == 0 {
			ctEmptyState(c, t, "cube", tr("没有镜像"),
				tr("点右上『刷新』重新读取；列表来自 docker images / podman images"))
			return
		}
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ctColHeader(c, t, tr("镜像"), 0, true)
			ctColHeader(c, t, tr("大小"), 90, false)
			ctColHeader(c, t, "ID", 140, false)
			ctColHeader(c, t, "", panelsChevronW, false)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Children(func() {
			for i, img := range cp.images {
				a.imageRow(c, t, tb, st, img)
				if i < len(cp.images)-1 {
					ui.Divider(c)
				}
			}
		})
	})
}

// imageRow is one image: its repo:tag, size, id and the chevron; clicking the
// row opens the five image actions in a panel right under it, one row at a
// time. 推送, 更新, 导出 and 标签 need a real reference, so a dangling image (a
// <none>:<none> row) offers only 删除, which acts on its id.
func (a *App) imageRow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState, img container.Image) {
	ref, usable := imageActionRef(img)
	key := "img:" + ref
	open := st.expanded == key
	clicked := panelsRow(c, t, "ct:img:row:"+ref, open, func() {
		ui.Text(c, img.RepoTag).Grow(1).Font(mono).FontSize(fontSmall).SingleLine().Tooltip(img.RepoTag)
		ui.Text(c, img.Size).Width(90).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, shortID(img.ID)).Width(140).Font(mono).FontSize(fontMicro).
			TextColor(t.TextMuted).SingleLine()
	})
	if clicked {
		st.expanded = ""
		st.rowForm = ""
		st.rowErr = ""
		if !open {
			st.expanded = key
		}
		open = !open
		a.invalidate()
	}
	if !open {
		return
	}
	panelsExpand(c, t, func() {
		panelsActions(c, func() {
			for _, act := range imageRowActions() {
				act := act
				if !usable && act.action != "rmi" {
					continue
				}
				kind := ctButtonRow
				tip := tr(act.label)
				if act.action == "rmi" {
					kind = ctButtonRowDanger
				}
				switch act.action {
				case "save":
					// 导出 写的是主机上的文件：the input sits in the panel
					// under this row, and the strip shows the exact command.
					tip = tr("在行下填写导出路径后点『确定』；文件留在主机，可用文件面板下载")
				case "tag":
					tip = tr("在行下填写新标签后点『确定』")
				}
				ctButton(c, t, "ct:img:"+ref+":"+act.action, tr(act.label), kind, tip, func() {
					// 导出 and 标签 need a target of their own: the input opens
					// in this row's panel, under the button that was pressed.
					if act.action == "save" || act.action == "tag" {
						if st.rowForm == act.action {
							st.rowForm = ""
						} else {
							st.rowForm = act.action
						}
						a.invalidate()
						return
					}
					a.imageRowWrite(tb, st, ref, act.action)
				})
			}
		})
		if st.rowForm != "" {
			a.imageRowForm(c, t, tb, st, ref, st.rowForm)
		}
		// A reason the row's action built no command is stated in this panel,
		// under its buttons (#516 P1-5⑯).
		if st.rowErr != "" {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
				ui.Text(c, st.rowErr).FontSize(fontSmall).TextColor(t.Danger).Grow(1).Shrink(1)
			})
		}
	})
}

// imageRowForm is the one input 导出 / 标签 need, drawn inside the open row's
// panel right under the button that opened it (#506 P1-1③): what the human
// types is read where it is used, and 确定 runs the action the button named
// through imageRowWrite, so the confirmation strip still shows the command.
func (a *App) imageRowForm(c *ui.Context, t *ui.Theme, tb *terminalTab, st *imagesState, ref, action string) {
	label, key, placeholder := tr("导出路径"), "ct:img:savepath", tr("主机上的文件，例如 /root/nginx.tar")
	target := &st.savePath
	if action == "tag" {
		label, key, placeholder = tr("新标签"), "ct:img:tagdst", tr("例如 registry:5000/team/nginx:1.25")
		target = &st.tagDst
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key(key), target).Placeholder(placeholder).Grow(1)
		ctButton(c, t, "ct:img:"+ref+":"+action+":go", tr("确定"), ctButtonPrimary,
			tr("用这里的输入执行这一条动作"), func() {
				a.imageRowWrite(tb, st, ref, action)
				// A target that builds no command leaves the input where it is
				// and says why in the row's own panel (st.rowErr).
				if st.rowErr == "" {
					st.rowForm = ""
				}
				a.invalidate()
			})
		ctButton(c, t, "ct:img:"+ref+":"+action+":cancel", tr("取消"), ctButtonPlain,
			tr("收起输入框，不执行"), func() {
				st.rowForm = ""
				a.invalidate()
			})
	})
}
