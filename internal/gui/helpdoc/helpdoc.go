// Package helpdoc holds the built-in guide as Go data.
//
// The guide used to be an embedded HTML document that the window parsed. It is
// data now: the browser has no web view to render HTML in, and a window draws
// the same blocks as native widgets (internal/gui/help.go). One guide, one
// source, no markup and no parser.
//
// The blocks are written with the builder in this file (H1/H2/H3/P/Bullet/
// Number/Thead/Trow/Code/Foot/Callout), one call per block of the guide, in
// reading order; the contents column is the section list the heading calls
// fill in, so the prose and the contents cannot drift apart.
package helpdoc

import (
	"strings"
	"sync"
)

// Kind is the shape of one block of the guide.
type Kind int

const (
	// KindTitle is the guide's own title, the one heading at the top.
	KindTitle Kind = iota
	// KindSection is a numbered section: an entry of the contents.
	KindSection
	// KindSub is a subsection, listed under its section in the contents.
	KindSub
	// KindPara is a paragraph.
	KindPara
	// KindBullet is an item of an unordered list.
	KindBullet
	// KindNumber is an item of an ordered list, numbered from 1 in its list.
	KindNumber
	// KindRow is one row of a table: its cells are Cells.
	KindRow
	// KindCode is a block of verbatim lines, drawn in the mono face.
	KindCode
	// KindFoot is the closing line of the guide.
	KindFoot
)

// The callouts the guide writes — a note, a limit, a tip — and the one kind of
// block outside them.
const (
	NoteNone = iota
	NoteNote
	NoteWarn
	NoteTip
)

// Run is a run of the guide's text with the inline style it was written with:
// code, a key cap, bold and italic each draw differently, and the rest is
// plain prose.
type Run struct {
	Text   string
	Code   bool
	Kbd    bool
	Strong bool
	Em     bool
}

// Pl is a plain run of prose.
func Pl(text string) Run { return Run{Text: text} }

// Cd is a run of code: the mono face on a chip of its own.
func Cd(text string) Run { return Run{Text: text, Code: true} }

// Kb is a run of a key name: a key cap.
func Kb(text string) Run { return Run{Text: text, Kbd: true} }

// Bd is a bold run.
func Bd(text string) Run { return Run{Text: text, Strong: true} }

// It is an italic run.
func It(text string) Run { return Run{Text: text, Em: true} }

// RunsText is a run list's plain text.
func RunsText(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		b.WriteString(r.Text)
	}
	return strings.TrimSpace(b.String())
}

// Cell is one table cell: the runs of its text.
func Cell(runs ...Run) []Run { return runs }

// Block is one block of the guide.
type Block struct {
	Kind Kind
	// Runs is the block's text, run by run: a heading's, a paragraph's, a
	// list item's or a callout title's. A code block keeps its text in Text.
	Runs []Run
	// Cells is a table row's cells, each a run list of its own; Head says
	// every cell of the row was a header cell.
	Cells [][]Run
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

// Section is one entry of the contents: the heading the reader jumps to.
type Section struct {
	// Level is the heading's: 2 for a section, 3 for a subsection.
	Level int
	// Num is the section's number ("19."), empty for a subsection and for a
	// heading the guide did not number.
	Num string
	// Text is the heading's title without its number.
	Text string
	// Block is the index of the heading's block, the block a click scrolls
	// to.
	Block int
}

// Label is what assistive technology calls the contents entry, the way the
// heading reads in the prose.
func (s Section) Label() string {
	if s.Num == "" {
		return s.Text
	}
	return s.Num + " " + s.Text
}

// Doc is the guide: the blocks the prose column draws and the headings the
// contents column lists.
type Doc struct {
	// Title is the guide's own title.
	Title    string
	Blocks   []Block
	Sections []Section
}

// Guide is the built-in guide, built once: it is a constant of the build, so
// one build serves every frame and every help page.
var Guide = sync.OnceValue(build)

// Builder writes the guide's blocks in reading order. Every method is one block
// of the guide; the zero Builder is not usable, start with New.
type Builder struct {
	d    Doc
	note int
}

// New starts an empty guide.
func New() *Builder { return &Builder{} }

// H1 adds the guide's own title.
func (b *Builder) H1(runs ...Run) {
	if b.d.Title == "" {
		b.d.Title = RunsText(runs)
	}
	b.add(Block{Kind: KindTitle, Runs: runs})
}

// H2 adds a numbered section: a heading the contents lists with its number in a
// column of its own.
func (b *Builder) H2(runs ...Run) {
	at := b.add(Block{Kind: KindSection, Runs: runs})
	t := Section{Level: 2, Text: RunsText(runs), Block: at}
	t.Num, t.Text = splitNum(t.Text)
	if t.Text != "" {
		b.d.Sections = append(b.d.Sections, t)
	}
}

// H3 adds a subsection, listed under its section in the contents.
func (b *Builder) H3(runs ...Run) {
	at := b.add(Block{Kind: KindSub, Runs: runs})
	if t := RunsText(runs); t != "" {
		b.d.Sections = append(b.d.Sections, Section{Level: 3, Text: t, Block: at})
	}
}

// P adds a paragraph.
func (b *Builder) P(runs ...Run) {
	b.add(Block{Kind: KindPara, Runs: runs})
}

// Bullet adds an item of an unordered list.
func (b *Builder) Bullet(runs ...Run) {
	b.add(Block{Kind: KindBullet, Runs: runs})
}

// Number adds an item of an ordered list. n is its place in that list, from 1:
// the caller numbers the items because the guide writes the numbers of a list
// out in its calls.
func (b *Builder) Number(n int, runs ...Run) {
	b.add(Block{Kind: KindNumber, Runs: runs, Num: n})
}

// Thead adds a table's header row.
func (b *Builder) Thead(cells ...[]Run) {
	b.add(Block{Kind: KindRow, Cells: cells, Head: true})
}

// Trow adds a table's body row.
func (b *Builder) Trow(cells ...[]Run) {
	b.add(Block{Kind: KindRow, Cells: cells})
}

// Code adds a block of verbatim lines.
func (b *Builder) Code(text string) {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	b.add(Block{Kind: KindCode, Text: text})
}

// Foot adds the guide's closing line.
func (b *Builder) Foot(runs ...Run) {
	b.add(Block{Kind: KindFoot, Runs: runs})
}

// Callout adds a note, a limit or a tip: its title (NT) and its blocks, all
// drawn inside one card in the callout's colour.
func (b *Builder) Callout(kind int, body func()) {
	prev := b.note
	b.note = kind
	body()
	b.note = prev
}

// NT adds the title of the callout being built.
func (b *Builder) NT(runs ...Run) {
	b.add(Block{Kind: KindPara, Runs: runs, Title: true})
}

// add appends one block and returns its index.
func (b *Builder) add(blk Block) int {
	blk.Runs = trimRuns(blk.Runs)
	for i := range blk.Cells {
		blk.Cells[i] = trimRuns(blk.Cells[i])
	}
	blk.Note = b.note
	at := len(b.d.Blocks)
	b.d.Blocks = append(b.d.Blocks, blk)
	return at
}

// Doc returns the guide the builder has written.
func (b *Builder) Doc() *Doc {
	d := b.d
	return &d
}

// trimRuns drops the runs that hold nothing and cuts the white space at either
// end of a block's text: a caller's own formatting is not the reader's text.
func trimRuns(runs []Run) []Run {
	kept := make([]Run, 0, len(runs))
	for _, r := range runs {
		if r.Text != "" {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	kept[0].Text = strings.TrimLeft(kept[0].Text, " \t\n\r")
	kept[len(kept)-1].Text = strings.TrimRight(kept[len(kept)-1].Text, " \t\n\r")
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

// splitNum splits a numbered heading's text into the number the contents keeps
// in its own column and the title beside it: "1. 快速开始" is "1." and
// "快速开始".
func splitNum(text string) (num, title string) {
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
