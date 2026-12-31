package gui

import (
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/gui/helpdoc"
)

// helpState is the help page's state. It lives outside App (like the activity
// page's filter state) so the help feature adds no field to the shared App
// struct, and it is keyed by *App because a test may build several apps in one
// process; the real app has exactly one.
//
// The guide is drawn as native text, never in a web view: a browser has no
// system web view to render one in, and the same text view then reads the same
// on every platform.
type helpState struct {
	// open is true while the help page's tab is open.
	open bool
	// sel is the contents entry the reader picked, an index into the guide's
	// sections; -1 while nothing is picked.
	sel int
	// jump is the block of the heading picked in the contents: the frame that
	// draws it scrolls the prose to it and clears this, so the reader can
	// scroll away again. -1 while nothing is pending.
	jump int
	// scroll is how far the prose column is scrolled (TrackScroll), so the
	// page keeps its place and a test can see the jump land.
	scroll ui.ScrollState
}

var helpStates sync.Map

func (a *App) helpState() *helpState {
	v, _ := helpStates.LoadOrStore(a, &helpState{sel: -1, jump: -1})
	return v.(*helpState)
}

// openHelp shows the built-in help page, a tab of the main window (pages.go).
// Repeated clicks only bring the open tab to the front. Main thread only.
func (a *App) openHelp() {
	a.helpState().open = true
	a.openPage(pageHelp)
}

// closeHelp closes the help page's tab. Headless it only clears the state bit.
func (a *App) closeHelp() {
	a.closePage(pageHelp)
}

// closeHelpView clears the state of the help page being closed.
func (a *App) closeHelpView() {
	a.helpState().open = false
}

// helpDetach is the page leaving the main window for a window of its own: the
// view is the same wherever it is drawn, so nothing has to be torn down
// (detached.go calls it for symmetry with the other pages).
func (a *App) helpDetach() {}

// ── the page ──────────────────────────────────────────────────────────────

// The two columns of the guide page: the contents on the left, the guide
// itself on the right. helpBreakW is the narrowest page the two columns take:
// the contents column, the divider beside it and a readable measure of prose
// (260 + 1 + ~500). A narrower window keeps one column — the prose — because
// a contents column would eat the 260 DIP it has none of to spare, and the
// numbered headings still mark the way.
const (
	helpTocW   float32 = 260
	helpBreakW float32 = 760
	// helpTocRowH is the height of one contents row: one entry per line, as
	// every list in the window is.
	helpTocRowH float32 = 26
	// helpTocNumW is the column the section's number ("19.") takes, so the
	// titles of the numbered sections line up.
	helpTocNumW float32 = 22
	// helpMarkerW is the column of a list item's bullet or number.
	helpMarkerW float32 = 14
	// helpColMin and helpColMax bound a table column's share: a column is as
	// wide as its longest cell in runes, never narrower than a few characters
	// and never so wide that the other columns are squeezed out.
	helpColMin float32 = 6
	helpColMax float32 = 48
)

// helpRoom remembers, per help page, the room the last build laid the columns
// out in. A view learns its room by being laid out, so the first frame and a
// resize ask for one more frame: the columns then follow the window at once
// instead of a frame late (ops_library.go does the same for the 脚本库 window).
var helpRoom sync.Map // *helpState -> float32

// helpWide reports whether the room takes the two columns. avail is the column
// row's own width as the previous frame laid it out: 0 on the first frame,
// before the window has been laid out once.
func helpWide(c *ui.Context, st *helpState, avail float32) bool {
	if avail <= 0 {
		c.Invalidate()
		return true
	}
	if prev, ok := helpRoom.Load(st); !ok || prev.(float32) != avail {
		helpRoom.Store(st, avail)
		c.Invalidate()
	}
	return avail >= helpBreakW
}

// helpView draws the help page: the built-in guide (helpdoc) as native widgets.
func (a *App) helpView(c *ui.Context) {
	a.helpTextView(c, a.applyTheme(c), a.helpState())
}

// helpTextView draws the guide: the page's header, then the contents column
// beside the prose on a wide page, or the prose alone in a narrow one. Only the
// page tab's own ✕ closes the page, so the header carries no 关闭 button of its
// own.
func (a *App) helpTextView(c *ui.Context, t *ui.Theme, st *helpState) {
	doc := helpGuide()
	ui.Row(c).FillWidth().Padding(24, 16).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("help")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("帮助")).FontSize(fontPage).Bold()
	})
	ui.Divider(c)
	row := ui.Row(c).FillWidth().Grow(1)
	if helpWide(c, st, row.Bounds().W) {
		row.Children(func() {
			a.helpContents(c, t, st, doc)
			ui.Box(c).Width(1).FillHeight().Background(t.Border)
			a.helpProse(c, t, st, doc)
		})
	} else {
		row.Children(func() {
			a.helpProse(c, t, st, doc)
		})
	}
	// A jump that pointed at no block this page drew (a heading inside a
	// table, say) is dropped too: the next click sets its own.
	st.jump = -1
}

// helpContents is the left column of a wide page: one row per heading of the
// guide — the numbered sections and the subsections under them — scrolling on
// its own, so a long contents list never pushes the prose away.
func (a *App) helpContents(c *ui.Context, t *ui.Theme, st *helpState, doc *helpDoc) {
	ui.Column(c).Width(helpTocW).Shrink(0).FillHeight().Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().Padding(gapMid, gapSmall).Gap(1).Children(func() {
			ui.Text(c, tr("目录")).FontSize(fontMicro).Bold().TextColor(t.TextMuted).
				Padding(0, gapSmall, gapMid, gapSmall)
			for i, sec := range doc.Sections {
				a.helpContentsRow(c, t, st, i, sec)
			}
		})
	})
}

// helpContentsRow is one entry of the contents: the whole row is one button,
// the section's number in a column of its own and its title after it, the
// entries of a subsection indented under their section. The entry picked stays
// highlighted and the prose is scrolled to its heading.
func (a *App) helpContentsRow(c *ui.Context, t *ui.Theme, st *helpState, i int, sec helpSection) {
	sel := st.sel == i
	size, color := fontBody, t.Text
	row := ui.ButtonBase(c.Key("help:toc:" + strconv.Itoa(i))).Label(sec.Label()).
		FillWidth().Height(helpTocRowH).Gap(gapSmall)
	if sec.Level >= 3 {
		size, color = fontSmall, t.TextMuted
		row.Padding(0, gapSmall, 0, gapSmall+panelsIndent)
	} else {
		row.Padding(0, gapSmall)
	}
	row.Children(func() {
		if sec.Num != "" {
			ui.Text(c, sec.Num).FontSize(fontSmall).TextColor(t.TextMuted).
				Width(helpTocNumW).Shrink(0).SingleLine()
		}
		el := ui.Text(c, sec.Text).FontSize(size).TextColor(color).
			Grow(1).SingleLine().Tooltip(sec.Text)
		if sel {
			el.Bold().TextColor(t.Text)
		}
	})
	if sel {
		row.Background(t.SurfaceHover).Border(1, t.Accent)
	} else if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		st.sel = i
		st.jump = sec.Block
		a.invalidatePage(pageHelp)
	}
}

// helpProse is the right column of a wide page and the whole page of a narrow
// one: the guide itself, scrolling on its own. The reader selects text on the
// whole column, so one drag copies a passage rather than a line.
func (a *App) helpProse(c *ui.Context, t *ui.Theme, st *helpState, doc *helpDoc) {
	ui.Column(c).Grow(1).FillHeight().Children(func() {
		ui.Scroll(c).Grow(1).FillWidth().TrackScroll(&st.scroll).
			Padding(24).Gap(2).Selectable().Children(func() {
			a.helpBlocks(c, t, st, doc)
		})
	})
}

// helpBlocks draws the guide's blocks in order: the headings, the paragraphs,
// the list items and the code blocks one by one, the rows of a table as one
// table and the blocks of a callout as one callout.
func (a *App) helpBlocks(c *ui.Context, t *ui.Theme, st *helpState, doc *helpDoc) {
	blocks := doc.Blocks
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		switch {
		case b.Kind == helpKindRow:
			j := i + 1
			for j < len(blocks) && blocks[j].Kind == helpKindRow {
				j++
			}
			a.helpTableRows(c, t, i, blocks[i:j])
			i = j - 1
		case b.Note != helpNoteNone:
			j := i + 1
			for j < len(blocks) && blocks[j].Note == b.Note && !blocks[j].Title {
				j++
			}
			a.helpCallout(c, t, st, i, blocks[i:j])
			i = j - 1
		default:
			a.helpBlock(c, t, st, i, b)
		}
	}
}

// helpBlock draws one block of the guide: its text in the type the block's
// level calls for, the headings standing out and the list items behind their
// bullet. A jump picked in the contents scrolls the prose to its block here.
func (a *App) helpBlock(c *ui.Context, t *ui.Theme, st *helpState, i int, b helpBlock) {
	key := "help:b:" + strconv.Itoa(i)
	var el ui.Element
	switch {
	case b.Title:
		// A callout's title: in the callout's own colour, above its text.
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).
			FontSize(fontSmall).Bold().TextColor(helpNoteTone(t, b.Note)).
			Margin(0, 0, 2, 0)
	case b.Kind == helpKindTitle:
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).
			FontSize(fontPage).Bold().TextColor(t.Text).Margin(0, 0, 6, 0)
	case b.Kind == helpKindSection:
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).
			FontSize(fontCard).Bold().TextColor(t.Accent).Margin(14, 0, 4, 0)
	case b.Kind == helpKindSub:
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).
			FontSize(fontBody).Bold().TextColor(t.Text).Margin(8, 0, 2, 0)
	case b.Kind == helpKindBullet || b.Kind == helpKindNumber:
		marker := "·"
		if b.Kind == helpKindNumber {
			marker = strconv.Itoa(b.Num) + "."
		}
		row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Start).Gap(gapSmall).
			Padding(0, 0, 0, panelsIndent)
		row.Children(func() {
			ui.Text(c, marker).FontSize(fontSmall).TextColor(t.TextMuted).
				Width(helpMarkerW).Shrink(0).SingleLine()
			ui.RichText(c, helpSpans(t, b.Runs)...).FontSize(fontBody).TextColor(t.Text).Grow(1)
		})
		el = row
	case b.Kind == helpKindCode:
		el = a.helpCodeBlock(c, t, key, b.Text)
	case b.Kind == helpKindFoot:
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).
			FontSize(fontMicro).TextColor(t.TextMuted).Margin(16, 0, 0, 0)
	default: // a paragraph
		el = ui.RichText(c.Key(key), helpSpans(t, b.Runs)...).FontSize(fontBody).TextColor(t.Text)
	}
	helpReveal(st, i, el)
}

// helpReveal scrolls the prose to the block the contents was just pointed at,
// in the frame that draws it, and clears the jump so the reader can scroll away
// again.
func helpReveal(st *helpState, i int, el ui.Element) {
	if st.jump != i {
		return
	}
	st.jump = -1
	el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
}

// helpTableRows draws the rows of one table as one card: the header row in
// the small print and a hairline under it, the body rows in the prose type,
// the first cell of a row the row's label. The columns are as wide as their
// longest cell, kept between helpColMin and helpColMax runes so that a long
// column never starves a short one: a table reads as a table when its columns
// are not all the same width (the keycap tables of the shortcuts section, whose
// four columns are equally short, come out even).
func (a *App) helpTableRows(c *ui.Context, t *ui.Theme, first int, rows []helpBlock) {
	weights := helpColWeights(rows)
	ui.Column(c.Key("help:tbl:"+strconv.Itoa(first))).FillWidth().Gap(gapTight).
		Padding(gapSmall, gapMid).Radius(radiusTab).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		for _, row := range rows {
			ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(gapMid).Children(func() {
				for i, cell := range row.Cells {
					el := ui.RichText(c, helpSpans(t, cell)...).FontSize(fontSmall)
					switch {
					case row.Head:
						el = el.Bold().TextColor(t.TextMuted)
					case i == 0:
						el = el.Bold().TextColor(t.Text)
					default:
						el = el.TextColor(t.Text)
					}
					weight := helpColMin
					if i < len(weights) {
						weight = weights[i]
					}
					el.Grow(weight)
				}
			})
			if row.Head {
				ui.Divider(c)
			}
		}
	})
}

// helpColWeights is how the width of a table is shared between its columns:
// each column by the length of its longest cell, in runes, kept between
// helpColMin and helpColMax.
func helpColWeights(rows []helpBlock) []float32 {
	cols := 0
	for _, row := range rows {
		if len(row.Cells) > cols {
			cols = len(row.Cells)
		}
	}
	weights := make([]float32, cols)
	for i := range weights {
		weights[i] = helpColMin
	}
	for _, row := range rows {
		for i, cell := range row.Cells {
			n := float32(utf8.RuneCountInString(helpRunsText(cell)))
			if n > helpColMax {
				n = helpColMax
			}
			if n > weights[i] {
				weights[i] = n
			}
		}
	}
	return weights
}

// helpCallout draws one callout — 注意 / 限制 / 提示 — in the language the
// panels speak (containers_netvolcfg.go: panelsExpand): the accent bar on the
// left, a ground of its own, its title in its colour and its blocks inside.
func (a *App) helpCallout(c *ui.Context, t *ui.Theme, st *helpState, first int, blocks []helpBlock) {
	tone := helpNoteTone(t, blocks[0].Note)
	ui.Row(c.Key("help:note:" + strconv.Itoa(first))).FillWidth().
		AlignItems(ui.Stretch).Background(t.Surface).Radius(radiusTab).Children(func() {
		ui.Box(c).Width(panelsBarW).Shrink(0).Background(tone)
		ui.Column(c).Grow(1).Gap(gapTight).Padding(gapSmall, gapMid).Children(func() {
			for k, b := range blocks {
				a.helpBlock(c, t, st, first+k, b)
			}
		})
	})
}

// helpCodeBlock draws a <pre> block: its lines verbatim in the mono face on a
// chip of their own, so a command reads as a command.
func (a *App) helpCodeBlock(c *ui.Context, t *ui.Theme, key, text string) ui.Element {
	col := ui.Column(c.Key(key)).FillWidth().Gap(1).Padding(gapSmall, gapMid).
		Radius(radiusTab).Background(t.Surface).Border(1, t.Border)
	col.Children(func() {
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) == "" {
				ui.Spacer(c).Height(fontSmall)
				continue
			}
			ui.Text(c, line).Font(mono).FontSize(fontSmall).TextColor(t.Text)
		}
	})
	return col
}

// helpNoteTone is the colour a callout is drawn in.
func helpNoteTone(t *ui.Theme, kind int) ui.Color {
	switch kind {
	case helpNoteWarn:
		return t.Danger
	case helpNoteTip:
		return t.Accent
	}
	return t.Warning
}

// helpSpans turns one block's runs into the styled spans of a single
// paragraph: code in the mono face on a chip, a key cap for <kbd>, bold for
// <strong>, italic for <em>, and plain prose as it is. The spans wrap together
// as the paragraph they came from.
func helpSpans(t *ui.Theme, runs []helpRun) []ui.Span {
	spans := make([]ui.Span, 0, len(runs))
	for _, r := range runs {
		sp := ui.Span{Text: r.Text}
		switch {
		case r.Kbd:
			sp.Font = mono
			sp.Size = fontSmall
			sp.Background = t.SurfaceHover
			sp.Radius = 4
			sp.PaddingX = 4
		case r.Code:
			sp.Font = mono
			sp.Background = t.SurfaceHover
			sp.Radius = 3
			sp.PaddingX = 2
		case r.Strong:
			sp.Weight = 700
		case r.Em:
			sp.Italic = true
		}
		spans = append(spans, sp)
	}
	return spans
}

// ── the guide, in Go data ─────────────────────────────────────────────────

// The guide is Go data (internal/gui/helpdoc), not a document the page parses:
// the browser has no web view to render markup in, and the window draws the
// same blocks as native widgets. These aliases keep the drawing code above
// reading as the guide's own vocabulary.
type (
	helpDoc     = helpdoc.Doc
	helpBlock   = helpdoc.Block
	helpRun     = helpdoc.Run
	helpSection = helpdoc.Section
)

const (
	helpKindTitle   = helpdoc.KindTitle
	helpKindSection = helpdoc.KindSection
	helpKindSub     = helpdoc.KindSub
	helpKindPara    = helpdoc.KindPara
	helpKindBullet  = helpdoc.KindBullet
	helpKindNumber  = helpdoc.KindNumber
	helpKindRow     = helpdoc.KindRow
	helpKindCode    = helpdoc.KindCode
	helpKindFoot    = helpdoc.KindFoot

	helpNoteNone = helpdoc.NoteNone
	helpNoteNote = helpdoc.NoteNote
	helpNoteWarn = helpdoc.NoteWarn
	helpNoteTip  = helpdoc.NoteTip
)

// helpGuide is the built-in guide: a constant of the build, so one build of it
// (helpdoc.Guide builds it once) serves every frame and every help page.
func helpGuide() *helpDoc { return helpdoc.Guide() }

// helpRunsText is a run list's plain text.
func helpRunsText(runs []helpRun) string { return helpdoc.RunsText(runs) }
