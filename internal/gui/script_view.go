package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/checks"
)

// The 脚本 pane of a session tab: the header row (host, the script selector
// and 直接做), the selected script's flow and its result zone, all on one
// screen. There is no 概览 / 巡检 / 整改 / 场景 page here: one script is
// selected, it runs, and its result — verdict, counts, findings, last vs now,
// trend, history, exports and the facts block — appears below.

// The blocks of the 脚本 pane a message can belong to: the error is drawn in
// the block whose button produced it, so what happened is stated where the
// human acted (#509 P2-5).
const (
	scriptErrPick    = "pick"    // the selector row at the top of the pane
	scriptErrChecks  = "checks"  // the assessment flow (运行脚本 / 复算)
	scriptErrSafe    = "safe"    // the safe action form (计划 / 准备执行)
	scriptErrRunbook = "runbook" // the runbook preview (试运行 / 真实运行)
	scriptErrFacts   = "facts"   // the result zone (只读采集事实)
)

// fail records the pane's error together with the block it belongs to.
func (st *scriptState) fail(where, msg string) {
	st.err, st.errFor = msg, where
}

// scriptErrLine draws st.err when it belongs to this block — and, for an error
// that was recorded before it was attributed to one, in the selector block.
func scriptErrLine(c *ui.Context, t *ui.Theme, st *scriptState, where string) {
	if st.err == "" {
		return
	}
	owner := st.errFor
	if owner == "" {
		owner = scriptErrPick
	}
	if owner != where {
		return
	}
	ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger).SingleLine()
}

// scriptView draws the pane.
func (a *App) scriptView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := a.scriptState(tb)
	if st == nil {
		return
	}
	st.load()
	st.loadSafeList()
	ui.Column(c).FillWidth().FillHeight().Background(t.Background).Children(func() {
		// The selector row lives in the scrolled content, and the panels it
		// opens right under it: what a button opens appears where the button
		// is, not pinned to the top of a scroll that may be scrolled away
		// from (#507 P1-2⑤).
		ui.Scroll(c).Grow(1).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).Children(func() {
			a.scriptHeader(c, t, tb, st)
			ui.Divider(c)
			if st.pickOpen {
				a.scriptPicker(c, t, tb, st)
			}
			if st.directOpen {
				a.scriptDirect(c, t, tb, st)
			}
			switch st.kind {
			case opsSceneKindPack, opsSceneKindProfile:
				a.scriptChecksFlow(c, t, tb, st)
			case opsSceneKindRunbook:
				a.scriptRunbookFlow(c, t, tb, st)
			case "safe":
				a.scriptSafeFlow(c, t, tb, st)
			default:
				opsEmpty(c, t, tr("选一个脚本，或按「直接做」挑一个"),
					tr("上面选一个脚本执行；「直接做」可以直接挑任意检查包 / 配置档，或一个安全动作。"))
			}
			if st.kind != "" {
				a.scriptResultZone(c, t, tb, st)
			}
		})
		a.scriptConfirmBar(c, t, tb, st)
	})
}

// scriptSelectionLabel is what the selector button reads for the current
// choice: the script's own name, the wrapper's Chinese name, or 选择脚本.
func (st *scriptState) selectionLabel() string {
	switch st.kind {
	case opsSceneKindPack, opsSceneKindProfile, opsSceneKindRunbook:
		if sc, ok := st.sceneByID(st.sel); ok {
			return sc.titleText()
		}
		return st.sel
	case "safe":
		return opsSafeDisplayName(st.safeSel)
	}
	return ""
}

// scriptHeader is the pane's selector row: the host, the script selector and
// the 直接做 entry. It sits at the top of the scrolled content, so the panels
// the two buttons open are drawn right under them (scriptView).
func (a *App) scriptHeader(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tb.host).FontSize(fontCard).Bold().SingleLine().Tooltip(tb.host)
		label := tr("脚本") + "：" + tr("选择脚本")
		if sel := st.selectionLabel(); sel != "" {
			label = tr("脚本") + "：" + sel
		}
		opsButton(c, t, "script:pickbtn", label, func() {
			st.pickOpen = !st.pickOpen
			if st.pickOpen {
				st.directOpen = false
			}
		})
		opsButton(c, t, "script:directbtn", tr("直接做"), func() {
			st.directOpen = !st.directOpen
			if st.directOpen {
				st.pickOpen = false
			}
		})
		if st.busy {
			ui.Text(c, tr("读取中…")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
	// An error of the selector itself (no script picked yet) is stated where
	// the buttons are, not in a fixed line at the top of the pane (#509 P2-5).
	scriptErrLine(c, t, st, scriptErrPick)
}

// scriptPicker is the script selector panel: every script of the library
// (built-in and custom), grouped by category, filterable by category and
// searchable; each item carries its own name, its category and source pills,
// its size and — when it ran on this host — its last run.
func (a *App) scriptPicker(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	opsCard(c, t, tr("选择脚本"), func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsChip(c, t, "script:pick:cat:all", tr("全部"), st.pickCat == "", func() {
				st.pickCat = ""
				a.invalidate()
			})
			for _, cat := range st.sceneCategories() {
				cat := cat
				opsChip(c, t, "script:pick:cat:"+cat, tr(cat), st.pickCat == cat, func() {
					st.pickCat = cat
					a.invalidate()
				})
			}
		})
		ui.TextInput(c.Key("script:pick:search"), &st.pickQuery).
			Label(tr("搜索脚本")).
			Placeholder(tr("搜索脚本（标题、id、说明或标签）")).FillWidth()
		groups := st.sceneGroups(st.pickCat, st.pickQuery)
		if len(groups) == 0 {
			ui.Text(c, tr("这个筛选下没有脚本")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		store := a.opsStore()
		for _, g := range groups {
			ui.Text(c, tr(g.Cat)).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				for _, sc := range g.Items {
					sc := sc
					btn := ui.ButtonBase(c.Key("script:pick:"+sc.id)).Label(sc.titleText()).
						Tooltip(sc.titleText()+" · "+sc.id).
						Padding(10, 6).Radius(radiusTab).Gap(3).AlignItems(ui.Start).
						Background(t.Surface).Border(1, t.Border)
					if st.sel == sc.id {
						btn.Background(t.SurfacePressed).BorderColor(t.Accent)
					} else if btn.Hovered() {
						btn.Background(t.SurfaceHover)
					}
					btn.Children(func() {
						ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
							ui.Text(c, sc.titleText()).FontSize(fontSmall).SingleLine()
							opsPill(c, t, tr(sc.category), t.Accent)
							opsPill(c, t, tr(opsSceneSourceLabel(sc.source)), opsSceneSourceTone(t, sc.source))
							opsPill(c, t, tr(opsSceneAILabel(sc.ai)), opsSceneAITone(t, sc.ai))
							ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
						})
						if run, ok := store.sceneRun(st.host, sc.id); ok {
							ui.Text(c, opsSceneRunLine(sc, run)).FontSize(fontMicro).
								TextColor(t.TextMuted).SingleLine()
						}
					})
					if btn.Clicked() {
						a.scriptChoose(tb, sc.kind, sc.id)
					}
				}
			})
		}
	})
}

// scriptDirect is the 直接做 panel: pick any policy pack or profile, or one
// single safe action (ssh_safe_*), without going through the script list.
func (a *App) scriptDirect(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	opsCard(c, t, tr("直接做"), func() {
		ui.Text(c, tr("直接挑一个检查包 / 配置档，或一个安全动作执行。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Text(c, tr("检查包 / 配置档")).FontSize(fontSmall).Bold()
		opsChips(c, func() {
			for _, name := range st.packs {
				name := name
				opsPickChip(c, t, "script:direct:pack:"+name, st.packLabel(name), name,
					st.target == name && !st.targetProfile && st.kind == opsSceneKindPack,
					func() { a.scriptChoose(tb, opsSceneKindPack, name) })
			}
			for _, name := range st.profiles {
				name := name
				opsPickChip(c, t, "script:direct:profile:"+name, st.profileLabel(name), tr("配置档")+" · "+name,
					st.target == name && st.targetProfile && st.kind == opsSceneKindProfile,
					func() { a.scriptChoose(tb, opsSceneKindProfile, name) })
			}
		})
		if len(st.safeList) == 0 {
			ui.Text(c, tr("没有可用的安全动作")).FontSize(fontSmall).TextColor(t.TextMuted)
			return
		}
		ui.Text(c, tr("安全动作")).FontSize(fontSmall).Bold()
		for _, group := range opsSafeGroupOrder {
			var names []string
			for _, n := range st.safeList {
				if opsSafeGroupKey(n.Name) == group {
					names = append(names, n.Name)
				}
			}
			if len(names) == 0 {
				continue
			}
			ui.Text(c, tr(group)).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				for _, name := range names {
					name := name
					opsPickChip(c, t, "script:direct:safe:"+name, opsSafeDisplayName(name), name,
						st.safeSel == name && st.kind == "safe",
						func() { a.scriptChoose(tb, "safe", name) })
				}
			})
		}
	})
}

// ── assessment scripts: run, counts, findings, compare ────────────────────

// opsCheckFilters are the finding list's result filters.
var opsCheckFilters = []struct {
	key   string
	label string
}{
	{"", "全部"},
	{"fail", "只看失败"},
	{"warn", "只看警告"},
	{"skip", "只看跳过"},
}

// scriptVisibleFindings is what the finding list shows: sorted fail → warn →
// skip → pass, filtered by result and with passes folded away by default.
func scriptVisibleFindings(st *scriptState) []checks.Finding {
	out := make([]checks.Finding, 0, len(st.findings))
	for _, f := range opsSortedFindings(st.findings) {
		switch st.checksFilter {
		case "fail":
			if f.Result != checks.Fail {
				continue
			}
		case "warn":
			if f.Result != checks.Warn {
				continue
			}
		case "skip":
			if f.Result != checks.Skip {
				continue
			}
		default:
			if f.Result == checks.Pass && st.foldPass {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// scriptChecksFlow is one assessment script (a pack or a profile) on this tab:
// its title and actions, and once it ran the verdict banner, the counts, the
// 上次 vs 本次 card and the failing checks with their evidence and 一键整改.
func (a *App) scriptChecksFlow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	sc, hasScene := st.sceneByID(st.target)
	title := st.target
	if hasScene {
		title = sc.titleText()
	}
	opsCard(c, t, title, func() {
		if hasScene {
			ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
				opsPill(c, t, tr(sc.category), t.Accent)
				opsPill(c, t, tr(opsSceneSourceLabel(sc.source)), opsSceneSourceTone(t, sc.source))
				ui.Text(c, st.target).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.Text(c, sc.itemsText()).FontSize(fontMicro).TextColor(t.TextMuted)
			})
			ui.Text(c, sc.descText()).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsPrimary(c, t, "script:run", tr("运行脚本"), func() { a.scriptCheckup(tb) })
			opsButton(c, t, "script:runcached", tr("用上次采集离线复算"), func() { a.scriptRunChecks(tb, false) })
			if st.findingsFor != "" {
				ui.Text(c, tr("脚本：")+st.findingsFor).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
		// Whatever the two buttons above refused to do is stated under them.
		scriptErrLine(c, t, st, scriptErrChecks)
	})
	if st.counts == nil {
		ui.Text(c, tr("选好脚本后点「运行脚本」：只读采集事实并评估；「用上次采集离线复算」不连接主机。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}

	// ① the verdict banner: 正常 / 需注意 / 有风险 in one big word, counts and time.
	word, col := opsVerdictWord(*st.counts), t.TextMuted
	col = opsToneColor(opsStatusTone(true, *st.counts), t)
	ui.Column(c).FillWidth().Background(opsTint(col, t)).Border(1, col).Radius(radiusCard).
		Padding(gapMid).Gap(gapSmall).Children(func() {
		ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Text(c, word).FontSize(fontPage).Bold().TextColor(col)
			ui.Text(c, fmt.Sprintf(tr("通过 %d · 失败 %d · 警告 %d · 跳过 %d"),
				st.counts.Pass, st.counts.Fail, st.counts.Warn, st.counts.Skip)).
				FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Spacer(c)
			if !st.findingsAt.IsZero() {
				ui.Text(c, tr("体检时间 ")+st.findingsAt.Format("2006-01-02 15:04:05")).
					FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
	})

	// ② the counts card: summary, filter chips and 折叠通过的.
	summary := opsCountsText(*st.counts)
	if st.findingsCache {
		summary += " · " + tr("基于缓存事实")
	}
	opsCard(c, t, summary, func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			for _, f := range opsCheckFilters {
				f := f
				opsChip(c, t, "script:chk:filter:"+f.key, tr(f.label), st.checksFilter == f.key, func() {
					a.scriptSetChecksFilter(tb, f.key)
				})
			}
			ui.Box(c).Width(1).Height(16).Background(t.Border).Margin(0, gapTight)
			fold := ui.ButtonBase(c.Key("script:chk:fold")).Label(tr("折叠通过的")).Tooltip(tr("折叠通过的")).
				Height(controlH).Padding(10, 4).Radius(radiusTab).Background(t.Surface).Border(1, t.Border)
			foldColor := t.TextMuted
			if st.foldPass {
				fold.Background(t.SurfacePressed).BorderColor(t.Accent)
				foldColor = t.Text
			}
			buttonText(c, fold, tr("折叠通过的"), foldColor)
			if fold.Hovered() {
				fold.Background(t.SurfaceHover)
			}
			if fold.Clicked() {
				st.foldPass = !st.foldPass
			}
		})
	})

	// ③ 上次 vs 本次 (新失败 / 已修复 / 第一次体检), in ops_trends.go.
	a.scriptCheckCompare(c, t, st)

	// ③b the last 体检一次 comparison, when there is one.
	a.scriptRecheckView(c, t, st)

	// ④ the list, fail → warn → skip → pass.
	rows := scriptVisibleFindings(st)
	if len(rows) == 0 {
		ui.Text(c, tr("这个筛选下没有检查项。")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	opsCard(c, t, "", func() {
		for _, f := range rows {
			f := f
			a.scriptCheckRow(c, t, tb, st, f)
		}
	})
}

// scriptCheckRow is one finding row: verdict pill, Chinese title with the
// check id as a small subtitle, the plain-language evidence (the raw condition
// string stays under 查看详情), and 一键整改 when the finding maps to an action
// or runbook. 一键整改 opens its form / preview in the panel right under this
// row (scriptFixPanel), one row at a time; the checks list stays where it is.
func (a *App) scriptCheckRow(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState, f checks.Finding) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			opsBadge(c, t, string(f.Result), opsResultColor(f.Result, t))
			ui.Column(c).Grow(1).Shrink(1).Gap(1).Children(func() {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, opsFindingTitle(f)).FontSize(fontSmall).SingleLine().Shrink(1)
					ui.Text(c, f.ID).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Shrink(1)
				})
				ui.Text(c, opsPlainEvidence(f)).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
			opsRowAction(c, t, "script:chk:detail:"+f.ID, tr("查看详情"),
				tr("查看详情")+"："+opsFindingTitle(f), func() { a.scriptToggleCheckDetail(tb, f.ID) })
			// 一键整改 only where there is something to fix: a passing or skipped check
			// offers no link even when its id matches a remedy.
			if f.Result == checks.Fail || f.Result == checks.Warn {
				if s, ok := a.opsSuggestionFor(&st.opsCatalogue, f); ok {
					opsRowAction(c, t, "script:chk:fix:"+f.ID, tr("一键整改"),
						tr("一键整改")+"："+opsFindingTitle(f)+" → "+s.Title, func() { a.scriptRemediate(tb, f) })
				}
			}
		})
		if st.checksOpen != nil && st.checksOpen[f.ID] {
			ui.Text(c, tr("原条件：")+f.Evidence).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		}
		if st.fixFor == f.ID {
			a.scriptFixPanel(c, t, tb, st)
		}
	})
}

// scriptFixPanel is the 一键整改 answer of one finding, drawn right under that
// row: the safe action's stage bar / form / plan / 只读预检 / result, or the
// runbook's preview and its 试运行 / 真实运行. The panel borrows the shared
// expand block (accent bar + indent) so it reads as part of its row.
func (a *App) scriptFixPanel(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	panelsExpand(c, t, func() {
		switch st.fixKind {
		case "safe":
			a.scriptSafeFlow(c, t, tb, st)
		case opsSceneKindRunbook:
			a.scriptRunbookFlow(c, t, tb, st)
		default:
			ui.Text(c, tr("这个发现项没有可执行的整改动作")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// ── the result zone: exports, trend, history and the facts block ───────────

// scriptResultZone is on the same screen as the flow: 导出报告… / 导出快照 /
// 查看事实, the 体检趋势 card (mini bar, 上次体检 line, history list,
// 导出历史报告…) and, once 查看事实 is opened, the host's facts as the five
// cards an operator reads. The 查看事实 cards are drawn right under the toggle
// that opens them (#508 P1-3⑨).
func (a *App) scriptResultZone(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	opsCard(c, t, "", func() {
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			opsButton(c, t, "script:export:report", tr("导出报告…"), func() { a.scriptExportReport(tb) })
			if st.facts != nil {
				opsButton(c, t, "script:export:facts", tr("导出快照"), func() { a.scriptExportFacts(tb) })
			}
			label := tr("查看事实")
			if st.showFacts {
				label = tr("收起事实")
			}
			opsButton(c, t, "script:facts:toggle", label, func() { st.showFacts = !st.showFacts })
			opsButton(c, t, "script:facts:collect", tr("只读采集事实"), func() { a.scriptCollectFacts(tb) })
		})
		// The export and 只读采集事实 answers belong beside these four buttons.
		scriptErrLine(c, t, st, scriptErrFacts)
		if st.exportMsg != "" {
			ui.Text(c, st.exportMsg).FontSize(fontSmall).TextColor(t.Success).SingleLine()
		}
	})
	// 查看事实 opens its cards right under this card's buttons, not at the far
	// end of the scroll (#508 P1-3⑨).
	if st.showFacts {
		a.scriptFactsView(c, t, tb, st)
	}
	a.scriptTrendCard(c, t, tb, st)
}

// scriptFactsView is the 查看事实 block: the host's snapshot as the five cards
// an operator reads (系统 / SSH / 账号 / 网络与服务 / 审计与时钟).
func (a *App) scriptFactsView(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	if st.facts == nil {
		opsEmpty(c, t, tr("还没有这台主机的事实快照"),
			tr("点「只读采集事实」或「运行脚本」跑一次只读采集：系统、sshd、重启需求、账号、监听端口与防火墙。"))
		return
	}
	meta := fmt.Sprintf(tr("采集于 %s"), st.factsAt.Format("2006-01-02 15:04:05"))
	if st.factsFromCache {
		meta += " · " + tr("来自缓存")
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, meta).FontSize(fontMicro).TextColor(t.TextMuted).Grow(1).Shrink(1).SingleLine()
		opsButton(c, t, "script:facts:recollect", tr("重新采集"), func() { a.scriptCollectFacts(tb) })
	})
	for _, g := range opsFactGroups(*st.facts) {
		opsCard(c, t, g.Title, func() {
			for _, row := range g.Rows {
				ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
					ui.Text(c, row.Label).Width(opsFactKeyW).FontSize(fontSmall).TextColor(t.TextMuted).SingleLine()
					val := ui.Text(c, row.Value).Grow(1).Shrink(1).FontSize(fontSmall).SingleLine()
					if row.Mono {
						val = val.Font(mono)
					}
					if row.Badge != "" {
						opsPill(c, t, row.Badge, opsToneColor(row.Tone, t))
					}
				})
			}
		})
	}
}

// ── the confirm strip pinned at the bottom of the pane ─────────────────────

// scriptConfirmBar is the confirmation strip pinned at the bottom of the pane:
// it does not scroll with the page, so the human always sees what they are
// about to run and the two ways out of it.
func (a *App) scriptConfirmBar(c *ui.Context, t *ui.Theme, tb *terminalTab, st *scriptState) {
	var (
		prompt string
		yes    func()
		no     func()
		yesKey string
		noKey  string
	)
	switch {
	case st.awaitConfirm:
		summary := opsActionSummary(st.safeSel, st.fields, st.plan)
		if addr := a.opsHostAddr(st.host); addr != "" {
			prompt = fmt.Sprintf(tr("确认对 %s（%s）执行「%s」？"), st.host, addr, summary)
		} else {
			prompt = fmt.Sprintf(tr("确认对 %s 执行「%s」？"), st.host, summary)
		}
		yes = func() { a.scriptSafeExecute(tb) }
		no = func() { a.scriptSafeCancelConfirm(tb) }
		yesKey, noKey = "script:safe:confirm:yes", "script:safe:confirm:no"
	case st.rbConfirm:
		title := st.runbookInfo(st.rbSel).Title
		if title == "" {
			title = st.rbSel
		}
		prompt = tr("确认真实运行：") + tr(title)
		yes = func() { a.scriptRunbookStart(tb, false) }
		no = func() { a.scriptRunbookCancel(tb) }
		yesKey, noKey = "script:rb:confirm:yes", "script:rb:confirm:no"
	default:
		return
	}
	ui.Divider(c)
	ui.Row(c).FillWidth().Padding(gapSmall, gapWide).Gap(gapSmall).AlignItems(ui.Center).
		Background(opsTint(t.Warning, t)).Children(func() {
		ui.Text(c, prompt).FontSize(fontSmall).Bold().TextColor(t.Warning).SingleLine().Shrink(1)
		ui.Spacer(c)
		opsPrimary(c, t, yesKey, tr("确认执行"), yes)
		opsButton(c, t, noKey, tr("取消"), no)
	})
}
