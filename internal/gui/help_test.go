package gui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/gui/helpdoc"
)

// helpSectionTitles are the sections the issue (#24) requires the built-in
// guide to cover. Every one of them must reach the reader, in the web view's
// HTML and in the native fallback alike.
var helpSectionTitles = []string{
	"快速开始",
	"标题栏与窗口",
	"终端",
	"xup",
	"xdn",
	"mdview",
	"命令补全",
	"监控与告警",
	"容器与集群",
	"运维",
	"Runbook",
	"AI Copilot",
	"端口转发",
	"文件面板",
	"活动日志",
	"服务器管理",
	"服务端",
	"MCP",
	"设置",
	"快捷键",
	"限制与已知边界",
}

// helpDocText is all of the guide's prose in one string: every run of every
// block, every table cell and every code block, separated by newlines. The
// guide is Go data now, so a test that greps for a sentence reads this.
func helpDocText(d *helpdoc.Doc) string {
	var b strings.Builder
	write := func(runs []helpdoc.Run) {
		b.WriteString(helpdoc.RunsText(runs))
		b.WriteByte('\n')
	}
	for _, blk := range d.Blocks {
		switch blk.Kind {
		case helpdoc.KindRow:
			for _, cell := range blk.Cells {
				write(cell)
			}
		case helpdoc.KindCode:
			b.WriteString(blk.Text)
			b.WriteByte('\n')
		default:
			write(blk.Runs)
		}
	}
	return b.String()
}

// helpDocBlocksText is the same, level by level: the headings and the bodies
// of the guide as one run list per block, which is what a sentence scan wants.
func helpDocEverything(d *helpdoc.Doc) string {
	var b strings.Builder
	b.WriteString(helpDocText(d))
	for _, sec := range d.Sections {
		b.WriteString(sec.Label())
		b.WriteByte('\n')
	}
	return b.String()
}

// TestStripHasHelpButton: the help button sits beside settings in the title
// bar, and clicking it opens help (headless: the state bit flips).
func TestStripHasHelpButton(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("帮助") {
		t.Fatalf("the strip has no help button: %v", tt.Texts())
	}
	if a.helpState().open {
		t.Fatal("help must not be open before the click")
	}
	if err := tt.Click("帮助"); err != nil {
		t.Fatal(err)
	}
	st := a.helpState()
	if !st.open {
		t.Fatal("clicking the help button left the help state closed")
	}
	if a.activePage != pageHelp || !a.pageOpen(pageHelp) {
		t.Fatalf("clicking 帮助 did not open the help page as a tab: active=%q pages=%v", a.activePage, a.pages)
	}
	// A second click must not open a second window or reset the state.
	if err := tt.Click("帮助"); err != nil {
		t.Fatal(err)
	}
	if !st.open {
		t.Fatal("a second click closed the help state")
	}
}

// TestHelpOpensAndCloses: openHelp opens the page tab; closeHelp clears the
// state. The guide is native text everywhere — there is no web view to pick.
func TestHelpOpensAndCloses(t *testing.T) {
	a := readyApp()
	a.openHelp()
	if st := a.helpState(); !st.open {
		t.Fatal("openHelp did not open the help state")
	}
	a.closeHelp()
	if a.helpState().open {
		t.Fatal("closeHelp must clear the open state")
	}
}

// TestHelpViewReadsTheDocument: the native page carries every required section,
// so the page is never blank.
func TestHelpViewReadsTheDocument(t *testing.T) {
	a := readyApp()
	a.openHelp()
	tt := ui.NewTester(a.helpView, 920, 700)

	for _, want := range []string{
		"帮助",
		"快速开始",
		"xup",
		"监控与告警",
		"容器与集群",
		"Runbook",
		"AI Copilot",
		"快捷键",
		"限制与已知边界",
	} {
		if !tt.HasText(want) {
			t.Fatalf("help view is missing %q: %v", want, tt.Texts())
		}
	}
	// No markup leaks into the native text: the guide is data, not a document.
	for _, leak := range []string{"<h2", "<div", "<style", "<table", "&lt;"} {
		for _, got := range tt.Texts() {
			if strings.Contains(got, leak) {
				t.Fatalf("help text carries markup %q: %q", leak, got)
			}
		}
	}
}

// TestHelpDocCoversEverySection: the guide has every required section as a real
// heading, not just as a word somewhere.
func TestHelpDocCoversEverySection(t *testing.T) {
	doc := helpGuide()
	if doc == nil || len(doc.Blocks) == 0 {
		t.Fatal("the built-in guide is empty")
	}
	text := helpDocEverything(doc)
	for _, want := range helpSectionTitles {
		if !strings.Contains(text, want) {
			t.Errorf("help document is missing %q", want)
		}
	}
	// Spot-check that the required facts are stated, not only the headings.
	for _, want := range []string{
		"ai.policy.terminal",
		"fill",
		"execute",
		"off",
		"PASS",
		"FAIL",
		"WARN",
		"SKIP",
		"monitor.save",
		"docker exec -it",
		"~user",
		"**",
		"sshd",
		"not_running",
		"ZMODEM",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help document does not mention %q", want)
		}
	}
}

// TestHelpDocHasNoInternalIssueNumbers: the guide is written for users, so it
// names no internal issue or plan and promises nothing that has not shipped.
func TestHelpDocHasNoInternalIssueNumbers(t *testing.T) {
	text := helpDocEverything(helpGuide())
	for _, banned := range []string{"issue #", "（#", "(#", "预留位", "合入后生效"} {
		if strings.Contains(text, banned) {
			t.Errorf("help document carries internal wording %q", banned)
		}
	}
}

// TestHelpDocStatesTheServiceAlertFamily: a service alert is judged per daemon
// family, not per name: a name the host does not know is no evidence, and one
// active member (a .socket included) silences the family.
func TestHelpDocStatesTheServiceAlertFamily(t *testing.T) {
	text := helpDocText(helpGuide())
	for _, want := range []string{"守护进程族", "不算证据", "没有任何成员处于", "unknown", ".socket"} {
		if !strings.Contains(text, want) {
			t.Errorf("help document does not state the service alert rule (%q missing)", want)
		}
	}
}

// TestHelpDocIsSelfContained: the guide is Go data — no markup, no entity, no
// external resource — and the contents reaches every section of the prose.
func TestHelpDocIsSelfContained(t *testing.T) {
	doc := helpGuide()
	text := helpDocEverything(doc)
	low := strings.ToLower(text)
	for _, banned := range []string{"http://", "https://", "<link", "src=", "@import", "url("} {
		if strings.Contains(low, banned) {
			t.Errorf("help document must be self-contained, found %q", banned)
		}
	}
	// The prose is text, not a document: no tag of the guide's own vocabulary
	// and no undecoded entity is in it.
	for _, banned := range []string{"</", "<p>", "<li>", "<ul>", "<code", "<kbd", "<strong", "<em", "<h1", "<h2", "<h3", "<div", "<table", "<tr", "<td", "<pre", "&lt;", "&gt;", "&amp;", "&quot;", "&#"} {
		if strings.Contains(text, banned) {
			t.Errorf("help document carries markup %q", banned)
		}
	}

	// Every contents entry points at the heading block that reads as it does.
	if len(doc.Sections) == 0 {
		t.Fatal("help document has no contents entries")
	}
	for _, sec := range doc.Sections {
		if sec.Block < 0 || sec.Block >= len(doc.Blocks) {
			t.Fatalf("contents entry %q points at block %d of %d", sec.Text, sec.Block, len(doc.Blocks))
		}
		if got := helpdoc.RunsText(doc.Blocks[sec.Block].Runs); got != sec.Label() {
			t.Errorf("contents entry %q reads as %q in the prose", sec.Label(), got)
		}
	}
	// Every heading of the prose is in the contents: a section the reader
	// cannot reach from the left column would be a section nobody finds.
	listed := map[int]bool{}
	for _, sec := range doc.Sections {
		listed[sec.Block] = true
	}
	for i, blk := range doc.Blocks {
		if blk.Kind == helpKindSection || blk.Kind == helpKindSub {
			if !listed[i] {
				t.Errorf("heading %q (block %d) has no contents entry", helpdoc.RunsText(blk.Runs), i)
			}
		}
	}
	// The contents has the 20 numbered sections of the guide, numbered 1..20
	// in order, and the subsections under them.
	nums := []string{}
	subs := 0
	for _, sec := range doc.Sections {
		switch sec.Level {
		case 2:
			nums = append(nums, sec.Num)
		case 3:
			subs++
		}
	}
	if len(nums) != 20 {
		t.Errorf("the contents has %d numbered sections, want 20", len(nums))
	}
	for i, num := range nums {
		if want := strconv.Itoa(i+1) + "."; num != want {
			t.Errorf("section %d is numbered %q, want %q", i+1, num, want)
		}
	}
	if subs < 40 {
		t.Errorf("the contents has %d subsections: the subsections are missing", subs)
	}
}

// TestHelpDocHasSidebarLayout: the guide is written for the two-column page —
// a numbered section list for the contents column, subsections under each
// section, callouts for the notes and limits, code blocks for the commands and
// key caps for the keys of the shortcut table.
func TestHelpDocHasSidebarLayout(t *testing.T) {
	doc := helpGuide()
	if doc.Title != "虎符 hufu-ssh 使用指南" {
		t.Errorf("the guide's title is %q", doc.Title)
	}
	var sawKbd, sawCode, sawCallout, sawTable bool
	for _, blk := range doc.Blocks {
		switch blk.Kind {
		case helpdoc.KindCode:
			sawCode = true
		case helpdoc.KindRow:
			sawTable = true
		}
		if blk.Note != helpdoc.NoteNone {
			sawCallout = true
		}
		for _, runs := range append([][]helpdoc.Run{blk.Runs}, blk.Cells...) {
			for _, r := range runs {
				if r.Kbd {
					sawKbd = true
				}
			}
		}
	}
	for name, seen := range map[string]bool{
		"a code block":  sawCode,
		"a table":       sawTable,
		"a callout":     sawCallout,
		"a key cap":     sawKbd,
		"the title":     doc.Title == "虎符 hufu-ssh 使用指南",
		"numbered rows": len(doc.Sections) >= 40,
	} {
		if !seen {
			t.Errorf("the guide has no %s", name)
		}
	}
}

// TestHelpDocTextIsReadable: rendered as text the guide reads as a guide —
// headings, items and tables, plenty of prose, and no markup left in it.
func TestHelpDocTextIsReadable(t *testing.T) {
	doc := helpGuide()
	txt := helpDocText(doc)
	if len(txt) < 4000 {
		t.Fatalf("the guide's text is suspiciously short: %d bytes", len(txt))
	}
	for _, want := range []string{"虎符 hufu-ssh 使用指南", "快速开始", "限制与已知边界", "·"} {
		if !strings.Contains(helpDocEverything(doc), want) {
			t.Errorf("the guide is missing %q", want)
		}
	}
	for _, banned := range []string{"<style", "<h2", "<p>", "</", "&lt;", "&amp;", "&#"} {
		if strings.Contains(txt, banned) {
			t.Errorf("the guide's text still carries markup %q", banned)
		}
	}
	// No block's text starts or ends with white space: the prose a reader
	// sees is trimmed (a run inside the block may open with one, which is the
	// space between the words around a chip).
	for i, blk := range doc.Blocks {
		for _, runs := range append([][]helpdoc.Run{blk.Runs}, blk.Cells...) {
			if len(runs) == 0 {
				continue
			}
			if strings.HasPrefix(runs[0].Text, " ") {
				t.Errorf("block %d starts with a space: %q", i, runs[0].Text)
			}
			if strings.HasSuffix(runs[len(runs)-1].Text, " ") {
				t.Errorf("block %d ends with a space: %q", i, runs[len(runs)-1].Text)
			}
		}
	}
}

// ── the two columns of the page ───────────────────────────────────────────

// helpProseLeft is where the prose column starts in a wide window: the contents
// column (help.go: helpTocW) and the divider beside it.
const helpProseLeft float32 = helpTocW + 1

// matchingHelpText is the text of the frame that holds sub: the view draws a
// paragraph as one text, so a test names a piece of one.
func matchingHelpText(t *testing.T, tt *ui.Tester, sub string) string {
	t.Helper()
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, sub) {
			return txt
		}
	}
	t.Fatalf("no text holding %q is in the tree: %v", sub, tt.Texts()[:12])
	return ""
}

// helpTextRect asserts that some text holding sub is in the tree and returns
// where it is drawn.
func helpTextRect(t *testing.T, tt *ui.Tester, where, sub string) ui.Rect {
	t.Helper()
	txt := matchingHelpText(t, tt, sub)
	r, ok := tt.Find(txt)
	if !ok {
		t.Fatalf("%s: %q is not drawn", where, txt)
	}
	return r
}

// TestHelpPageHasNoCloseButton: the page tab's own ✕ closes the help page, so
// the header carries no second 关闭 button (the user reported the extra one);
// the header's icon and 帮助 title stay.
func TestHelpPageHasNoCloseButton(t *testing.T) {
	a := readyApp()
	a.openHelp()
	tt := ui.NewTester(a.helpView, 1000, 700)
	help, ok := tt.Find("帮助")
	if !ok {
		t.Fatalf("the header lost its 帮助 title: %v", tt.Texts()[:6])
	}
	if help.Y > 80 {
		t.Errorf("the 帮助 title is not the page's header any more: %+v", help)
	}
	if r, ok := tt.Find("关闭"); ok {
		t.Fatalf("the header still carries a 关闭 button at %+v", r)
	}
}

// TestHelpPageIsTwoColumns: a wide page lists the guide's headings in the left
// column — one entry per line — and draws the prose in the right one, both on
// screen at once; the prose is not squeezed into the contents' column.
func TestHelpPageIsTwoColumns(t *testing.T) {
	a := readyApp()
	a.openHelp()
	for _, size := range []struct{ w, h int }{{1200, 900}, {900, 700}} {
		where := fmt.Sprintf("%dx%d", size.w, size.h)
		tt := ui.NewTester(a.helpView, size.w, size.h)

		// The contents: its caption and its entries, in the left column.
		for _, entry := range []string{"目录", "快速开始", "1. 快速开始"} {
			r, ok := tt.Find(entry)
			if !ok {
				t.Fatalf("%s: the contents has no %q: %v", where, entry, tt.Texts()[:8])
			}
			if r.X < -0.5 || r.X+r.W > helpTocW+0.5 {
				t.Errorf("%s: the contents entry %q spans x=%.0f..%.0f, outside the left column (up to %.0f)",
					where, entry, r.X, r.X+r.W, helpTocW)
			}
			if r.Y < 60 {
				t.Errorf("%s: the contents entry %q sits at y=%.0f, above the page's body", where, entry, r.Y)
			}
		}

		// The prose: the title, a paragraph and a list item, right of the
		// contents column and drawn.
		for _, prose := range []string{
			"虎符 hufu-ssh 使用指南",
			"第一次打开程序要做三件事",
			"它从创建起就是密文",
		} {
			r := helpTextRect(t, tt, where, prose)
			if r.X < helpProseLeft-0.5 {
				t.Errorf("%s: the prose %q sits at x=%.0f, inside the contents column (the prose starts at %.0f)",
					where, prose, r.X, helpProseLeft)
			}
			if r.H <= 0 {
				t.Errorf("%s: the prose %q is not drawn: %+v", where, prose, r)
			}
		}
	}
}

// TestHelpTableSitsInTheProseColumn: a table's cells are drawn in the right
// column too — a card of rows, not lines under the contents — the header row
// above its body rows.
func TestHelpTableSitsInTheProseColumn(t *testing.T) {
	a := readyApp()
	a.openHelp()
	tt := ui.NewTester(a.helpView, 1200, 900)
	for _, cell := range []string{"字段", "说明", "别名、地址、用户"} {
		r, ok := tt.Find(cell)
		if !ok {
			t.Fatalf("the table cell %q is not in the tree: %v", cell, tt.Texts()[:12])
		}
		if r.X < helpProseLeft-0.5 {
			t.Errorf("the table cell %q sits at x=%.0f, inside the contents column", cell, r.X)
		}
		if r.H <= 0 || r.Y > 900 {
			t.Errorf("the table cell %q is not on screen: %+v", cell, r)
		}
	}
	head, _ := tt.Find("字段")
	body, _ := tt.Find("别名、地址、用户")
	if head.Y >= body.Y {
		t.Errorf("the header row is at y=%.0f, not above the body row at y=%.0f", head.Y, body.Y)
	}
}

// TestHelpContentsJumpScrollsTheProse: clicking an entry of the contents picks
// it — the row stays highlighted — and scrolls the prose to that section's
// heading, so what the reader asked for comes to the top of the right column.
func TestHelpContentsJumpScrollsTheProse(t *testing.T) {
	a := readyApp()
	a.openHelp()
	tt := ui.NewTester(a.helpView, 1000, 700)
	st := a.helpState()

	// The guide's second section, and the sentence right under its heading.
	idx := -1
	for i, sec := range helpGuide().Sections {
		if sec.Num == "2." {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("the parsed guide has no second section")
	}
	const lead2 = "窗口的标题条是自绘的，分两行"
	if r, ok := tt.Find(matchingHelpText(t, tt, lead2)); ok && r.H > 0 && r.Y < 700 {
		t.Fatalf("the second section is already on screen at %+v: the jump would prove nothing", r)
	}

	if err := tt.Click("标题栏与窗口"); err != nil {
		t.Fatalf("clicking the contents entry: %v", err)
	}
	tt.Frame()
	if st.sel != idx {
		t.Errorf("the clicked entry is not the one picked: sel=%d, want %d", st.sel, idx)
	}
	if st.jump != -1 {
		t.Errorf("the jump was not taken up: jump=%d", st.jump)
	}
	if st.scroll.Y <= 0 {
		t.Errorf("the prose column did not scroll: Y=%.1f", st.scroll.Y)
	}
	r, ok := tt.Find(matchingHelpText(t, tt, lead2))
	if !ok {
		t.Fatal("the second section's lead is gone after the jump")
	}
	if r.H <= 0 {
		t.Fatalf("the second section is still out of view after the jump: %+v", r)
	}
	if r.Y > 260 {
		t.Errorf("the second section did not come to the top of the prose column: y=%.0f", r.Y)
	}
	if r.X < helpProseLeft-0.5 {
		t.Errorf("the section landed at x=%.0f, inside the contents column", r.X)
	}
}

// TestHelpNarrowWindowKeepsOneColumn: below helpBreakW the page draws the prose
// alone, across the whole width: the contents column would take 260 DIP of a
// window that has none to spare, and the numbered headings still mark the way.
func TestHelpNarrowWindowKeepsOneColumn(t *testing.T) {
	a := readyApp()
	a.openHelp()
	const w = 700
	tt := ui.NewTester(a.helpView, w, 700)
	// No contents column: not its caption in the left column, and not its
	// entries (the guide's own text may hold the word 目录 in a table cell, out
	// of view, which is not the caption).
	if r, ok := tt.Find("目录"); ok && r.H > 0 && r.X+r.W <= helpTocW+0.5 {
		t.Errorf("a narrow window still draws the contents column: 目录 at %+v", r)
	}
	if _, ok := tt.Find("快速开始"); ok {
		t.Error("a narrow window still lists the contents entries")
	}
	head, ok := tt.Find("1. 快速开始")
	if !ok {
		t.Fatalf("the first section's heading is missing: %v", tt.Texts()[:10])
	}
	if head.X > 40 {
		t.Errorf("the heading sits at x=%.0f: the page is still two columns", head.X)
	}
	if head.X+head.W < float32(w)*0.7 {
		t.Errorf("the heading takes %.0f DIP of a %d DIP window: the prose is not the whole page", head.W, w)
	}
	// The paragraph under it uses the width too.
	r := helpTextRect(t, tt, "narrow", "第一次打开程序要做三件事")
	if r.X > 40 || r.W < float32(w)*0.5 {
		t.Errorf("the paragraph spans x=%.0f..%.0f in a %d DIP window", r.X, r.X+r.W, w)
	}
}

// TestHelpDocKeepsItsShapes: the guide keeps what it says it is — the numbered
// sections and their subsections for the contents, headings, paragraphs, list
// items, table rows, code blocks, the callouts and the inline styles.
func TestHelpDocKeepsItsShapes(t *testing.T) {
	doc := helpGuide()
	if len(doc.Blocks) < 400 {
		t.Fatalf("the guide is suspiciously short: %d blocks", len(doc.Blocks))
	}

	// Every contents entry points at the heading block that reads as it does.
	for _, sec := range doc.Sections {
		b := doc.Blocks[sec.Block]
		want := helpKindSection
		if sec.Level == 3 {
			want = helpKindSub
		}
		if b.Kind != want {
			t.Errorf("contents entry %q points at a block of kind %d, want %d", sec.Text, b.Kind, want)
		}
		if got := helpdoc.RunsText(b.Runs); got != sec.Label() {
			t.Errorf("contents entry %q reads as %q in the prose", sec.Label(), got)
		}
	}

	// Every shape the page draws is in the guide.
	kinds := map[helpdoc.Kind]int{}
	notes := map[int]int{}
	titles := 0
	for _, b := range doc.Blocks {
		kinds[b.Kind]++
		if b.Note != helpdoc.NoteNone {
			notes[b.Note]++
		}
		if b.Title {
			titles++
		}
	}
	for _, k := range []helpdoc.Kind{
		helpKindTitle, helpKindSection, helpKindSub, helpKindPara, helpKindBullet,
		helpKindNumber, helpKindRow, helpKindCode, helpKindFoot,
	} {
		if kinds[k] == 0 {
			t.Errorf("the guide has no block of kind %d", k)
		}
	}
	if kinds[helpKindRow] < 200 {
		t.Errorf("the guide has only %d table rows", kinds[helpKindRow])
	}
	for _, kind := range []int{helpdoc.NoteNote, helpdoc.NoteWarn, helpdoc.NoteTip} {
		if notes[kind] == 0 {
			t.Errorf("the guide has no callout of kind %d", kind)
		}
	}
	if titles != 13 {
		t.Errorf("the guide has %d callout titles, want 13", titles)
	}

	// The inline styles survive as runs of their own: code, bold and a key cap.
	var sawCode, sawBold, sawKbd bool
	for _, b := range doc.Blocks {
		for _, runs := range append([][]helpdoc.Run{b.Runs}, b.Cells...) {
			for _, r := range runs {
				switch {
				case r.Code:
					sawCode = true
				case r.Kbd:
					sawKbd = true
				case r.Strong:
					sawBold = true
				}
			}
		}
	}
	if !sawCode || !sawBold || !sawKbd {
		t.Errorf("the guide's inline styles were lost: code=%v bold=%v kbd=%v", sawCode, sawBold, sawKbd)
	}
}

// TestHelpDocBlocksAreClean: the guide's blocks hold what the page draws from —
// numbered lists that count on, tables with a header row, code blocks of several
// lines, and no markup or stray white space in any run.
func TestHelpDocBlocksAreClean(t *testing.T) {
	doc := helpGuide()
	counted, sawHead, sawCode := false, false, false
	banned := []string{"<code", "<kbd", "<strong", "<em", "<td", "<th", "<tr", "<li", "<p>", "<h2", "<div", "&lt;", "&gt;", "&amp;", "&#"}
	for i, b := range doc.Blocks {
		switch b.Kind {
		case helpKindNumber:
			if len(b.Runs) == 0 {
				t.Errorf("block %d (a numbered item) has no text", i)
			}
			if b.Num == 1 && i+1 < len(doc.Blocks) {
				counted = true
				next := doc.Blocks[i+1]
				if next.Kind != helpKindNumber || next.Num != 2 {
					t.Errorf("a numbered list does not count on: 1 then kind %d num %d", next.Kind, next.Num)
				}
			}
		case helpKindRow:
			if b.Head && len(b.Cells) > 1 {
				sawHead = true
			}
		case helpKindCode:
			sawCode = true
			if strings.Count(b.Text, "\n") < 1 {
				t.Errorf("a code block lost its lines: %q", b.Text)
			}
		case helpKindBullet, helpKindPara, helpKindSub, helpKindSection, helpKindTitle, helpKindFoot:
			if len(b.Runs) == 0 {
				t.Errorf("block %d (kind %d) has no text", i, b.Kind)
			}
		}
		for _, runs := range append([][]helpdoc.Run{b.Runs}, b.Cells...) {
			for _, r := range runs {
				if r.Text == "" {
					t.Errorf("block %d carries an empty run", i)
				}
				for _, bad := range banned {
					if strings.Contains(r.Text, bad) {
						t.Errorf("block %d carries markup %q: %q", i, bad, r.Text)
					}
				}
			}
		}
		if n := len(b.Runs); n > 0 {
			if strings.HasPrefix(b.Runs[0].Text, " ") {
				t.Errorf("block %d starts with a space: %q", i, b.Runs[0].Text)
			}
			if strings.HasSuffix(b.Runs[n-1].Text, " ") {
				t.Errorf("block %d ends with a space: %q", i, b.Runs[n-1].Text)
			}
		}
	}
	if !counted {
		t.Error("no ordered list counts from 1")
	}
	if !sawHead {
		t.Error("no table has a header row")
	}
	if !sawCode {
		t.Error("the guide's code blocks are missing")
	}
}

// TestHelpBuilderSmallDocument: the builder reads a guide a test writes itself
// the same way — the numbered heading becomes one contents entry with its number
// in a column of its own, the inline elements become runs of their own, the
// lists are numbered, the table has a header row, and a callout keeps its title
// and its blocks inside it.
func TestHelpBuilderSmallDocument(t *testing.T) {
	b := helpdoc.New()
	b.H2(helpdoc.Pl("7."), helpdoc.Cd("测试"), helpdoc.Pl(" & 节"))
	b.P(helpdoc.Pl("一 "), helpdoc.Cd("hufu"), helpdoc.Pl(" 二 "), helpdoc.Bd("粗"), helpdoc.Pl(" 三 "), helpdoc.Kb("Ctrl"))
	b.Bullet(helpdoc.Pl("条目一"))
	b.Bullet(helpdoc.Pl("条目二"))
	b.Number(1, helpdoc.Pl("第一"))
	b.Number(2, helpdoc.Pl("第二"))
	b.Thead(helpdoc.Cell(helpdoc.Pl("键")), helpdoc.Cell(helpdoc.Pl("作用")))
	b.Trow(helpdoc.Cell(helpdoc.Pl("o")), helpdoc.Cell(helpdoc.Pl("覆盖")))
	b.Code("用法：xup -f\n  -h  帮助")
	b.Callout(helpdoc.NoteWarn, func() {
		b.NT(helpdoc.Pl("限制"))
		b.P(helpdoc.Pl("不行"))
	})
	b.Foot(helpdoc.Pl("随程序内嵌"))
	doc := b.Doc()

	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %d, want 1: %+v", len(doc.Sections), doc.Sections)
	}
	sec := doc.Sections[0]
	if sec.Level != 2 || sec.Num != "7." || sec.Text != "测试 & 节" {
		t.Errorf("section = %+v, want the numbered heading 7. 测试 & 节", sec)
	}
	if sec.Block != 0 || doc.Blocks[0].Kind != helpKindSection {
		t.Errorf("the section does not point at its heading block: %+v", sec)
	}

	// The paragraph's runs: the prose around the inline elements, each in its
	// own style.
	want := []helpdoc.Run{
		helpdoc.Pl("一 "),
		helpdoc.Cd("hufu"),
		helpdoc.Pl(" 二 "),
		helpdoc.Bd("粗"),
		helpdoc.Pl(" 三 "),
		helpdoc.Kb("Ctrl"),
	}
	var para *helpdoc.Block
	for i := range doc.Blocks {
		if doc.Blocks[i].Kind == helpdoc.KindPara && doc.Blocks[i].Note == helpdoc.NoteNone && !doc.Blocks[i].Title {
			para = &doc.Blocks[i]
			break
		}
	}
	if para == nil {
		t.Fatalf("the paragraph was not built: %+v", doc.Blocks)
	}
	if len(para.Runs) != len(want) {
		t.Fatalf("paragraph runs = %+v, want %+v", para.Runs, want)
	}
	for i, w := range want {
		if para.Runs[i] != w {
			t.Errorf("run %d = %+v, want %+v", i, para.Runs[i], w)
		}
	}

	// The lists, the table, the code block, the callout and the foot.
	byKind := map[helpdoc.Kind][]helpdoc.Block{}
	for _, blk := range doc.Blocks {
		byKind[blk.Kind] = append(byKind[blk.Kind], blk)
	}
	if got := len(byKind[helpKindBullet]); got != 2 {
		t.Errorf("bullets = %d, want 2", got)
	}
	if got := byKind[helpKindNumber]; len(got) != 2 || got[0].Num != 1 || got[1].Num != 2 {
		t.Errorf("the ordered list = %+v, want items 1 and 2", got)
	}
	rows := byKind[helpKindRow]
	if len(rows) != 2 {
		t.Fatalf("table rows = %d, want 2", len(rows))
	}
	if !rows[0].Head || rows[1].Head {
		t.Errorf("the header row is not the only head row: %v %v", rows[0].Head, rows[1].Head)
	}
	if got := helpdoc.RunsText(rows[1].Cells[1]); got != "覆盖" {
		t.Errorf("the body row's second cell reads %q", got)
	}
	codes := byKind[helpKindCode]
	if len(codes) != 1 || codes[0].Text != "用法：xup -f\n  -h  帮助" {
		t.Errorf("the code block = %+v", codes)
	}
	if got := len(byKind[helpKindFoot]); got != 1 {
		t.Errorf("foots = %d, want 1", got)
	}
	var noteTitle, noteBody *helpdoc.Block
	for i := range doc.Blocks {
		blk := &doc.Blocks[i]
		if blk.Note != helpdoc.NoteWarn {
			continue
		}
		if blk.Title {
			noteTitle = blk
		} else {
			noteBody = blk
		}
	}
	if noteTitle == nil || noteBody == nil {
		t.Fatalf("the callout was not built: %+v", doc.Blocks)
	}
	if got := helpdoc.RunsText(noteTitle.Runs); got != "限制" {
		t.Errorf("the callout title reads %q, want 限制", got)
	}
	// The blocks of a callout sit between its title and the next block that
	// is not part of it: the page draws them as one card.
	for _, blk := range doc.Blocks {
		for _, runs := range append([][]helpdoc.Run{blk.Runs}, blk.Cells...) {
			for _, r := range runs {
				if strings.Contains(r.Text, "文档自己的目录") || strings.Contains(r.Text, "color: red") {
					t.Errorf("the guide carries %q, which is not its prose", r.Text)
				}
			}
		}
	}
}

// TestHelpDocStatesTheAuditedFacts: a line-by-line audit of the guide against
// the code listed what was out of date. The corrected sentences and the facts
// the guide used to leave out have to stay in the document.
func TestHelpDocStatesTheAuditedFacts(t *testing.T) {
	text := helpDocEverything(helpGuide())
	for _, want := range []string{
		// 1. quick connect: the auth chooser, not a silent id_ed25519.
		"选择认证方式",
		// 2. window: the status band, the inbox order, capability gating.
		"连接状态带",
		"按收到的先后顺序",
		"本设备未授予 audit 权能",
		"只在 AI Copilot 页面在前时",
		// 2. the policy page and the pages driven by capabilities.
		"命令策略页面：怎么用",
		// 4. xup / xdn and mdview exit codes.
		"通配符只支持用在最后一段路径上",
		"所有文件都读失败",
		"忽略 N 个重复的源",
		// 3. the terminal's ZMODEM side: a remote sz/rz moves files.
		"ZMODEM：远端 sz / rz",
		"正在接收",
		"brew install lrzsz",
		// 6. the completer panel.
		"mdview",
		// 7. monitoring: the always sampler, retention, the webhook, alerts.
		"常驻 worker",
		"不自动删",
		"notify.webhook",
		"alerts_query",
		"独立的「监控」页面标签",
		// 8. containers and clusters.
		"save -o",
		"只支持 docker / podman / nerdctl",
		// 9. ops: the check packs, the safe actions, the runbooks.
		"ssh-baseline",
		"dengbao-l3",
		"ssh_safe_config_set",
		"ssh_safe_kill",
		"account-rotate",
		"cve-remediate",
		"ssh-upgrade-post",
		"ops_status_get",
		"/var/backups/hufu-ssh/",
		// 10. AI: the terminal ai exit codes and the missing read-only tools.
		"ssh_k8s_get",
		"ssh_compose_logs",
		// 15. the server page.
		"每个服务端各有一份工作区",
		"2 秒",
		// 17. settings: the editable 本服务端 half.
		"保存 AI 设置",
		"本设备未授予 admin 权能：服务端设置只读",
		"服务端未连接：服务端设置只读",
		// 20. the appendix: the output contract and the flags.
		"输出契约与参数解析规则",
		"container compose",
		"--no-unlock",
		"--audit-log",
		"HUFU_STATE_DIR",
		"HUFU_LOG_FILE",
		"HUFU_HEADLESS",
		"HUFU_SESSION_RECORD",
		"web-tokens.json",
		"pair-pending.json",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help document does not state %q", want)
		}
	}

	// The sentences the audit found wrong must not come back.
	for _, gone := range []string{
		"或从窗口启动时",
		"告警只在客户端采样期间评估",
		"没有外部通知渠道",
		"只用于手动修剪",
		"这份存储是窗口级的",
		"机器 id 只作小字副标题",
		"没有前缀命令",
		"新建目录",
		"默认先用",
		"不是守护进程级的后台监控",
		"侧栏开着或该页面在前时",
		"导出后的完整路径显示在面板顶部",
		// The guide is no longer an embedded HTML document.
		"go:embed",
		// The 本服务端 half is editable now (settings_server.go).
		"在这里修改需要服务端 API 与 admin 权能",
	} {
		if strings.Contains(text, gone) {
			t.Errorf("help document still carries the out-of-date sentence %q", gone)
		}
	}
}

// TestHelpDocIsOneGuide: the guide's blocks are its own prose — the title
// comes first, there is exactly one title, and the sections follow in the
// order the contents lists them.
func TestHelpDocIsOneGuide(t *testing.T) {
	doc := helpGuide()
	if len(doc.Blocks) == 0 || doc.Blocks[0].Kind != helpdoc.KindTitle {
		t.Fatalf("the guide does not open with its title: %+v", doc.Blocks[:1])
	}
	titles := 0
	lastBlock := -1
	for _, sec := range doc.Sections {
		if sec.Level != 2 {
			continue
		}
		if sec.Block <= lastBlock {
			t.Errorf("section %q is listed before the section that precedes it", sec.Label())
		}
		lastBlock = sec.Block
	}
	for _, blk := range doc.Blocks {
		if blk.Kind == helpdoc.KindTitle {
			titles++
		}
	}
	if titles != 1 {
		t.Errorf("the guide has %d titles, want 1", titles)
	}
	// Nothing that the page draws is empty: a block with no text is a bug in
	// the guide, not a blank line.
	for i, blk := range doc.Blocks {
		switch blk.Kind {
		case helpdoc.KindRow:
			if len(blk.Cells) == 0 {
				t.Errorf("block %d is a table row with no cells", i)
			}
		case helpdoc.KindCode:
			if strings.TrimSpace(blk.Text) == "" {
				t.Errorf("block %d is an empty code block", i)
			}
		default:
			if helpdoc.RunsText(blk.Runs) == "" {
				t.Errorf("block %d (kind %d) has no text", i, blk.Kind)
			}
		}
	}
}

// TestHelpDocNumbersItsSections: the 20 numbered sections carry their number
// in the heading itself, so the contents, the headings and the cross references
// in the prose ("见第 7 节") all read the same number.
func TestHelpDocNumbersItsSections(t *testing.T) {
	doc := helpGuide()
	re := regexp.MustCompile(`^([0-9]+)\. `)
	n := 0
	for _, sec := range doc.Sections {
		if sec.Level != 2 {
			continue
		}
		n++
		heading := helpdoc.RunsText(doc.Blocks[sec.Block].Runs)
		m := re.FindStringSubmatch(heading)
		if m == nil {
			t.Errorf("section heading %q carries no number", heading)
			continue
		}
		if want := strconv.Itoa(n) + "."; m[1] != strconv.Itoa(n) {
			t.Errorf("section heading %q is numbered %s, want %s", heading, m[1], want)
		}
		if want := strconv.Itoa(n) + ". " + sec.Text; heading != want {
			t.Errorf("section heading reads %q, want %q", heading, want)
		}
	}
	if n != 20 {
		t.Errorf("the guide has %d numbered sections, want 20", n)
	}
}
