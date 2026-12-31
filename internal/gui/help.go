package gui

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// helpDocHTML is the built-in guide (#24): one self-contained HTML document
// (inline CSS, no external resources) embedded in the binary, so the help page
// works offline and cannot drift from the build that ships it. The browser sees
// that document as it is; the window parses it (parseHelpDoc) and draws the
// same guide as native widgets.
//
//go:embed help/help.html
var helpDocHTML string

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
	// sel is the contents entry the reader picked, an index into the parsed
	// document's sections; -1 while nothing is picked.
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

// helpView draws the help page: the embedded guide as native widgets.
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
	row := ui.ButtonBase(c.Key("help:toc:" + strconv.Itoa(i))).Label(sec.label()).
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

// ── the guide, parsed ─────────────────────────────────────────────────────

// helpBlockKind is the shape of one block of the guide: the small set of
// pieces the embedded document is written in.
type helpBlockKind int

const (
	helpKindTitle   helpBlockKind = iota // the document's <h1>
	helpKindSection                      // an <h2>: a numbered section of the contents
	helpKindSub                          // an <h3>: a subsection, under its section
	helpKindPara                         // a <p>
	helpKindBullet                       // an <li> of a <ul>
	helpKindNumber                       // an <li> of an <ol>, numbered
	helpKindRow                          // a <tr>: the cells of one table row
	helpKindCode                         // a <pre>: lines drawn verbatim
	helpKindFoot                         // the closing <footer>
)

// The callouts the document writes — a note, a limit, a tip — and the one kind
// of block outside them.
const (
	helpNoteNone = iota
	helpNoteNote
	helpNoteWarn
	helpNoteTip
)

// helpRun is a run of the guide's text with the inline style it was written
// with: <code>, <kbd>, <strong> and <em> each draw differently, and the rest is
// plain prose.
type helpRun struct {
	Text   string
	Code   bool
	Kbd    bool
	Strong bool
	Em     bool
}

// helpBlock is one block of the guide.
type helpBlock struct {
	Kind helpBlockKind
	// Runs is the block's text, run by run: a heading's, a paragraph's, a
	// list item's or a callout title's. A code block keeps its text in Text.
	Runs []helpRun
	// Cells is a table row's cells, each a run list of its own; Head says
	// every cell of the row was a <th>.
	Cells [][]helpRun
	Head  bool
	// Text is a code block's content, verbatim.
	Text string
	// Num is a numbered list item's place in its list, from 1.
	Num int
	// Note is the callout the block sits in, and Title says the block is the
	// callout's own title.
	Note  int
	Title bool
}

// helpSection is one entry of the contents: the heading the reader jumps to.
type helpSection struct {
	// Level is the heading's: 2 for a section, 3 for a subsection.
	Level int
	// Num is the section's number ("19."), empty for a subsection and for a
	// heading the document did not number.
	Num string
	// Text is the heading's title without its number.
	Text string
	// Block is the index of the heading's block, the block a click scrolls
	// to.
	Block int
}

// label is what assistive technology calls the contents entry, the way the
// heading reads in the prose.
func (s helpSection) label() string {
	if s.Num == "" {
		return s.Text
	}
	return s.Num + " " + s.Text
}

// helpDoc is the guide parsed: the blocks the prose column draws and the
// headings the contents column lists.
type helpDoc struct {
	Blocks   []helpBlock
	Sections []helpSection
}

// helpGuide parses the embedded guide once: the document is a constant of the
// build, so one parse serves every frame and every help page.
var helpGuideOnce sync.Once
var helpGuideDoc *helpDoc

func helpGuide() *helpDoc {
	helpGuideOnce.Do(func() { helpGuideDoc = parseHelpDoc(helpDocHTML) })
	return helpGuideDoc
}

// helpParser is the state of one parse: the block being filled, the inline
// styles that are open and the callouts the parser sits in.
type helpParser struct {
	out *helpDoc
	// cur is the block being filled, nil between blocks.
	cur *helpBlock
	// cell is the cell of the table row being filled, -1 outside one.
	cell int
	// inline holds the styles of the inline elements that are open,
	// innermost last.
	inline []helpInline
	// divs holds, for each <div> open, the callout it opens: a </div> closes
	// one, so the callout a block belongs to is the innermost one that is
	// not helpNoteNone.
	divs []int
	// lists holds, for each <ul>/<ol> open, whether it is an ordered one.
	lists []bool
	// olNum counts the items of the ordered list that is open.
	olNum int
}

// helpInline is what the inline elements around a run of text say about it.
type helpInline struct {
	code   bool
	kbd    bool
	strong bool
	em     bool
}

// parseHelpDoc reads the guide's HTML into the blocks the page draws and the
// headings the contents lists. It knows the same small set of tags
// helpPlainText does — h1/h2/h3, p, li, tr/td/th, pre, the callouts' divs —
// plus the inline styles the document writes (code, kbd, strong, em). The
// style block, the document's own contents sidebar and the tags that carry no
// text are dropped; the entities the document writes are decoded.
func parseHelpDoc(doc string) *helpDoc {
	p := &helpParser{out: &helpDoc{}, cell: -1}
	p.run(helpMainHTML(doc))
	return p.out
}

// helpMainHTML is the part of the document the reader reads: the <main> block,
// or the whole document when it has none. The sidebar the HTML page carries
// is outside it, so the native contents column is the only table of contents
// the window shows.
func helpMainHTML(doc string) string {
	lower := strings.ToLower(doc)
	open := strings.Index(lower, "<main")
	if open < 0 {
		return doc
	}
	gt := strings.IndexByte(lower[open:], '>')
	if gt < 0 {
		return doc
	}
	start := open + gt + 1
	end := strings.Index(lower[start:], "</main>")
	if end < 0 {
		return doc[start:]
	}
	return doc[start : start+end]
}

// run walks the document's markup: text goes to the block being filled, and a
// tag opens or closes one.
func (p *helpParser) run(doc string) {
	lower := strings.ToLower(doc)
	i := 0
	for i < len(doc) {
		lt := strings.IndexByte(doc[i:], '<')
		if lt < 0 {
			p.text(decodeHelpEntities(doc[i:]))
			return
		}
		if lt > 0 {
			p.text(decodeHelpEntities(doc[i : i+lt]))
		}
		i += lt
		gt := strings.IndexByte(doc[i:], '>')
		if gt < 0 {
			return // an unterminated tag: drop the rest
		}
		raw := doc[i+1 : i+gt]
		i += gt + 1
		name, closing, attrs := helpTagName(raw)
		switch name {
		case "style", "script", "head", "nav", "aside":
			if !closing {
				i = skipHelpElement(lower, i, name)
			}
		case "h1":
			p.heading(helpKindTitle, closing)
		case "h2":
			p.heading(helpKindSection, closing)
		case "h3":
			p.heading(helpKindSub, closing)
		case "p":
			if closing {
				p.flushIf(helpKindPara)
			} else {
				p.start(&helpBlock{Kind: helpKindPara})
			}
		case "ul":
			p.list(closing, false)
		case "ol":
			p.list(closing, true)
		case "li":
			if closing {
				p.flushIf(helpKindBullet, helpKindNumber)
			} else {
				p.listItem()
			}
		case "tr":
			if closing {
				p.flushIf(helpKindRow)
			} else {
				p.start(&helpBlock{Kind: helpKindRow, Head: true})
			}
		case "th":
			p.cellOpen(closing, true)
		case "td":
			p.cellOpen(closing, false)
		case "pre":
			if closing {
				p.flushIf(helpKindCode)
			} else {
				p.start(&helpBlock{Kind: helpKindCode})
			}
		case "footer":
			if closing {
				p.flushIf(helpKindFoot)
			} else {
				p.start(&helpBlock{Kind: helpKindFoot})
			}
		case "div":
			p.div(closing, attrs)
		case "code", "kbd", "strong", "b", "em", "i":
			p.mark(name, closing)
		case "br":
			p.text("\n")
		}
	}
	p.flush()
}

// start begins a new block, closing whatever ran before it.
func (p *helpParser) start(b *helpBlock) {
	p.flush()
	b.Note = p.noteKind()
	p.cur = b
	p.cell = -1
	p.inline = p.inline[:0]
}

// heading opens or closes a heading block.
func (p *helpParser) heading(kind helpBlockKind, closing bool) {
	if closing {
		p.flushIf(kind)
		return
	}
	p.start(&helpBlock{Kind: kind})
}

// flushIf closes the block being filled when it is one of the kinds given: a
// closing tag of a block that is already done (a </p> after a callout's div
// closed it, say) changes nothing.
func (p *helpParser) flushIf(kinds ...helpBlockKind) {
	if p.cur == nil {
		return
	}
	for _, k := range kinds {
		if p.cur.Kind == k {
			p.flush()
			return
		}
	}
}

// list opens or closes a <ul>/<ol>.
func (p *helpParser) list(closing, ordered bool) {
	if closing {
		if n := len(p.lists); n > 0 {
			p.lists = p.lists[:n-1]
		}
		p.olNum = 0
		return
	}
	p.lists = append(p.lists, ordered)
	p.olNum = 0
}

// listItem starts the block of an <li>: a numbered item inside an <ol>, a
// bullet otherwise.
func (p *helpParser) listItem() {
	b := &helpBlock{Kind: helpKindBullet}
	if n := len(p.lists); n > 0 && p.lists[n-1] {
		p.olNum++
		b.Kind, b.Num = helpKindNumber, p.olNum
	}
	p.start(b)
}

// cellOpen opens or closes a table cell of the row being filled.
func (p *helpParser) cellOpen(closing, head bool) {
	if p.cur == nil || p.cur.Kind != helpKindRow {
		return
	}
	if closing {
		p.cell = -1
		return
	}
	if !head {
		p.cur.Head = false
	}
	p.cur.Cells = append(p.cur.Cells, nil)
	p.cell = len(p.cur.Cells) - 1
	p.inline = p.inline[:0]
}

// div opens or closes a <div>. The callouts are divs; any other div only marks
// where a callout's note kind ends.
func (p *helpParser) div(closing bool, attrs string) {
	if closing {
		if p.cur != nil {
			p.flush()
		}
		if n := len(p.divs); n > 0 {
			p.divs = p.divs[:n-1]
		}
		return
	}
	class := helpAttr(attrs, "class")
	switch {
	case strings.Contains(class, "callout-title"):
		// The callout's own title: a block of its own, in the callout's
		// colour, above its text.
		p.start(&helpBlock{Kind: helpKindPara, Title: true})
		p.divs = append(p.divs, helpNoteNone)
	case strings.Contains(class, "callout"):
		p.divs = append(p.divs, helpCalloutKind(class))
	default:
		p.divs = append(p.divs, helpNoteNone)
	}
}

// helpCalloutKind is the callout a class names.
func helpCalloutKind(class string) int {
	switch {
	case strings.Contains(class, "warn"):
		return helpNoteWarn
	case strings.Contains(class, "tip"):
		return helpNoteTip
	}
	return helpNoteNote
}

// noteKind is the callout the parser sits in, helpNoteNone outside one.
func (p *helpParser) noteKind() int {
	for i := len(p.divs) - 1; i >= 0; i-- {
		if p.divs[i] != helpNoteNone {
			return p.divs[i]
		}
	}
	return helpNoteNone
}

// mark opens or closes an inline element: <code>, <kbd>, <strong>, <em>.
func (p *helpParser) mark(name string, closing bool) {
	if closing {
		if n := len(p.inline); n > 0 {
			p.inline = p.inline[:n-1]
		}
		return
	}
	in := p.inlineNow()
	switch name {
	case "code":
		in.code = true
	case "kbd":
		in.kbd = true
	case "strong", "b":
		in.strong = true
	case "em", "i":
		in.em = true
	}
	p.inline = append(p.inline, in)
}

// inlineNow is the style of the innermost open inline element.
func (p *helpParser) inlineNow() helpInline {
	if n := len(p.inline); n > 0 {
		return p.inline[n-1]
	}
	return helpInline{}
}

// text adds a piece of the document's text to the block being filled: verbatim
// inside a code block, with its white space collapsed everywhere else, in the
// style of the inline elements around it.
func (p *helpParser) text(s string) {
	if p.cur == nil || s == "" {
		return
	}
	if p.cur.Kind == helpKindCode {
		p.cur.Text += s
		return
	}
	if p.cur.Kind == helpKindRow && p.cell < 0 {
		return // the space between the cells of a row
	}
	s = helpCollapse(s)
	if s == "" {
		return
	}
	in := p.inlineNow()
	runs := p.runs()
	if n := len(*runs); n > 0 {
		last := &(*runs)[n-1]
		if last.Code == in.code && last.Kbd == in.kbd && last.Strong == in.strong && last.Em == in.em {
			last.Text += s
			return
		}
	}
	*runs = append(*runs, helpRun{Text: s, Code: in.code, Kbd: in.kbd, Strong: in.strong, Em: in.em})
}

// runs is the run list of the block being filled: the cell of a table row, or
// the block's own prose.
func (p *helpParser) runs() *[]helpRun {
	if p.cur.Kind == helpKindRow && p.cell >= 0 && p.cell < len(p.cur.Cells) {
		return &p.cur.Cells[p.cell]
	}
	return &p.cur.Runs
}

// flush closes the block being filled: it is trimmed, dropped when it holds
// nothing, and added to the document. A heading joins the contents as well.
func (p *helpParser) flush() {
	b := p.cur
	p.cur, p.cell, p.inline = nil, -1, nil
	if b == nil {
		return
	}
	b.Runs = helpTrimRuns(b.Runs)
	for i := range b.Cells {
		b.Cells[i] = helpTrimRuns(b.Cells[i])
	}
	switch b.Kind {
	case helpKindCode:
		b.Text = strings.TrimRight(b.Text, "\n")
		if strings.TrimSpace(b.Text) == "" {
			return
		}
	case helpKindRow:
		if len(b.Cells) == 0 {
			return
		}
	default:
		if len(b.Runs) == 0 {
			return
		}
	}
	at := len(p.out.Blocks)
	p.out.Blocks = append(p.out.Blocks, *b)
	switch b.Kind {
	case helpKindSection, helpKindSub:
		sec := helpSection{Level: 2, Text: helpRunsText(b.Runs), Block: at}
		if b.Kind == helpKindSub {
			sec.Level = 3
		} else {
			sec.Num, sec.Text = helpSplitNum(sec.Text)
		}
		if sec.Text != "" {
			p.out.Sections = append(p.out.Sections, sec)
		}
	}
}

// helpTagName splits what sits between < and > into the tag's lowercase name,
// whether it closes, and the attributes after it, lowercased.
func helpTagName(raw string) (name string, closing bool, attrs string) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "/") {
		closing = true
		s = strings.TrimSpace(s[1:])
	}
	end := strings.IndexFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '/'
	})
	if end >= 0 {
		name, attrs = s[:end], s[end:]
	} else {
		name = s
	}
	return strings.ToLower(name), closing, strings.ToLower(attrs)
}

// helpAttr is the value of one attribute in a tag's text, or "" when it is not
// there.
func helpAttr(attrs, key string) string {
	i := strings.Index(attrs, key+"=")
	if i < 0 {
		return ""
	}
	rest := attrs[i+len(key)+1:]
	if rest == "" {
		return ""
	}
	if rest[0] == '"' || rest[0] == '\'' {
		if end := strings.IndexByte(rest[1:], rest[0]); end >= 0 {
			return rest[1 : 1+end]
		}
		return rest[1:]
	}
	if end := strings.IndexAny(rest, " \t\n\r"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// skipHelpElement moves past an element the native page does not draw, as
// helpPlainText does: its content is not the guide's text.
func skipHelpElement(lower string, i int, name string) int {
	end := strings.Index(lower[i:], "</"+name)
	if end < 0 {
		return len(lower)
	}
	gt := strings.IndexByte(lower[i+end:], '>')
	if gt < 0 {
		return len(lower)
	}
	return i + end + gt + 1
}

// helpCollapse turns every run of white space in a piece of the document's text
// into one space, keeping the space at either end: a piece ends where a tag
// begins, and the space between two pieces is the one the reader sees.
func helpCollapse(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

// helpTrimRuns cuts the white space at either end of a block's text and drops
// the runs that hold nothing: a block's own indentation is not its text.
func helpTrimRuns(runs []helpRun) []helpRun {
	kept := make([]helpRun, 0, len(runs))
	for _, r := range runs {
		if r.Text != "" {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	kept[0].Text = strings.TrimLeftFunc(kept[0].Text, unicode.IsSpace)
	kept[len(kept)-1].Text = strings.TrimRightFunc(kept[len(kept)-1].Text, unicode.IsSpace)
	out := kept[:0]
	for _, r := range kept {
		if r.Text != "" {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// helpRunsText is a run list's plain text.
func helpRunsText(runs []helpRun) string {
	var b strings.Builder
	for _, r := range runs {
		b.WriteString(r.Text)
	}
	return strings.TrimSpace(b.String())
}

// helpSplitNum splits a numbered heading's text into the number the contents
// keeps in its own column and the title beside it: "1. 快速开始" is "1." and
// "快速开始".
func helpSplitNum(text string) (num, title string) {
	i := strings.IndexByte(text, '.')
	if i <= 0 || i > 2 {
		return "", text
	}
	for _, r := range text[:i] {
		if r < '0' || r > '9' {
			return "", text
		}
	}
	return text[:i+1], strings.TrimSpace(text[i+1:])
}

// ── the guide as plain text ───────────────────────────────────────────────

// helpPlainText turns the embedded HTML document into the plain text the
// fallback window shows. It knows the small set of tags the document uses:
// headings become "# ", "## ", "### " lines, list items "  · ", table cells
// are joined with " | ", paragraphs and blocks become blank-line separated.
// The style block and everything between < and > are dropped; the five
// entities the document writes are decoded.
func helpPlainText(doc string) string {
	var b strings.Builder
	lower := strings.ToLower(doc)
	i := 0
	for i < len(doc) {
		lt := strings.IndexByte(doc[i:], '<')
		if lt < 0 {
			b.WriteString(decodeHelpEntities(doc[i:]))
			break
		}
		if lt > 0 {
			b.WriteString(decodeHelpEntities(doc[i : i+lt]))
		}
		i += lt
		gt := strings.IndexByte(doc[i:], '>')
		if gt < 0 {
			break // an unterminated tag: drop the rest
		}
		tag := doc[i+1 : i+gt]
		i += gt + 1
		name := strings.ToLower(strings.TrimSpace(tag))
		closing := strings.HasPrefix(name, "/")
		if closing {
			name = strings.TrimPrefix(name, "/")
		}
		if cut := strings.IndexFunc(name, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '/'
		}); cut >= 0 {
			name = name[:cut]
		}
		switch name {
		case "style", "script", "title", "head":
			if !closing {
				if end := strings.Index(lower[i:], "</"+name); end >= 0 {
					gt := strings.IndexByte(lower[i+end:], '>')
					if gt >= 0 {
						i += end + gt + 1
					} else {
						i = len(doc)
					}
				}
			}
		case "h1":
			writeBreak(&b, closing, "\n\n# ", "\n")
		case "h2":
			writeBreak(&b, closing, "\n\n## ", "\n")
		case "h3":
			writeBreak(&b, closing, "\n\n### ", "\n")
		case "h4":
			writeBreak(&b, closing, "\n\n#### ", "\n")
		case "p", "div", "section", "nav", "ul", "ol", "table", "pre":
			if closing {
				b.WriteString("\n")
			} else if name == "p" || name == "pre" {
				b.WriteString("\n\n")
			}
		case "li":
			if !closing {
				b.WriteString("\n  · ")
			}
		case "tr":
			if !closing {
				b.WriteString("\n")
			}
		case "td", "th":
			if !closing {
				b.WriteString(" | ")
			}
		case "br":
			b.WriteString("\n")
		}
	}
	return tidyHelpText(b.String())
}

// writeBreak writes a heading's opener or closer.
func writeBreak(b *strings.Builder, closing bool, open, close string) {
	if closing {
		b.WriteString(close)
		return
	}
	b.WriteString(open)
}

// decodeHelpEntities decodes the handful of entities the document uses.
func decodeHelpEntities(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	r := strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&amp;", "&",
		"&quot;", `"`,
		"&#39;", "'",
		"&nbsp;", " ",
	)
	return r.Replace(s)
}

// tidyHelpText trims trailing spaces per line and squeezes runs of blank lines.
func tidyHelpText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, ln := range lines {
		ln = strings.TrimRightFunc(ln, unicode.IsSpace)
		if ln == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
