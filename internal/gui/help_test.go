package gui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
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

// TestHelpViewReadsTheDocument: the native scrolled text carries every
// required section, so the page is never blank.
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
			t.Fatalf("fallback help view is missing %q: %v", want, tt.Texts())
		}
	}
	// The HTML tags must not leak into the native text.
	for _, leak := range []string{"<h2", "<div", "<style", "<table", "&lt;"} {
		for _, got := range tt.Texts() {
			if strings.Contains(got, leak) {
				t.Fatalf("fallback text carries markup %q: %q", leak, got)
			}
		}
	}
}

// TestHelpDocCoversEverySection: the embedded document has every required
// section as a real heading, not just as a word somewhere.
func TestHelpDocCoversEverySection(t *testing.T) {
	if strings.TrimSpace(helpDocHTML) == "" {
		t.Fatal("the embedded help document is empty")
	}
	for _, want := range helpSectionTitles {
		if !strings.Contains(helpDocHTML, want) {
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
	} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document does not mention %q", want)
		}
	}
}

// TestHelpDocHasNoInternalIssueNumbers: the guide is written for users, so it
// names no internal issue or plan and promises nothing that has not shipped.
func TestHelpDocHasNoInternalIssueNumbers(t *testing.T) {
	for _, banned := range []string{"issue #", "（#", "(#", "预留位", "合入后生效"} {
		if strings.Contains(helpDocHTML, banned) {
			t.Errorf("help document carries internal wording %q", banned)
		}
	}
}

// TestHelpDocStatesTheServiceAlertFamily: a service alert is judged per daemon
// family, not per name: a name the host does not know is no evidence, and one
// active member (a .socket included) silences the family.
func TestHelpDocStatesTheServiceAlertFamily(t *testing.T) {
	for _, want := range []string{"守护进程族", "不算证据", "没有任何成员处于", "unknown", ".socket"} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document does not state the service alert rule (%q missing)", want)
		}
	}
}

// TestHelpDocIsSelfContained: inline CSS and at most one inline script (the
// table-of-contents highlight), no external resources, and every
// table-of-contents link points at a section that exists.
func TestHelpDocIsSelfContained(t *testing.T) {
	low := strings.ToLower(helpDocHTML)
	for _, banned := range []string{"http://", "https://", "<link", "src=", "@import", "url("} {
		if strings.Contains(low, banned) {
			t.Errorf("help document must be self-contained, found %q", banned)
		}
	}
	if !strings.Contains(helpDocHTML, "<style>") || !strings.Contains(helpDocHTML, "prefers-color-scheme") {
		t.Error("help document should carry inline CSS that follows the light/dark appearance")
	}
	if !strings.Contains(helpDocHTML, `charset="utf-8"`) {
		t.Error("help document must declare its charset")
	}

	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1) {
		ids[m[1]] = true
	}
	links := regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1)
	linked := map[string]bool{}
	for _, m := range links {
		linked[m[1]] = true
		if !ids[m[1]] {
			t.Errorf("anchor #%s has no matching id", m[1])
		}
	}
	// Every section is reachable from the table of contents.
	sections := regexp.MustCompile(`<h2 id="([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1)
	if len(sections) == 0 {
		t.Fatal("help document has no section headings")
	}
	for _, m := range sections {
		if !linked[m[1]] {
			t.Errorf("section #%s has no table-of-contents link", m[1])
		}
	}
}

// TestHelpDocHasSidebarLayout: the guide is a two-column page — a sticky
// table of contents on the left in seven groups, the prose on the right at a
// readable measure — that folds the contents behind a button on a narrow
// window, with callouts for the notes and limits and one inline script that
// marks the section on screen.
func TestHelpDocHasSidebarLayout(t *testing.T) {
	for _, want := range []string{
		`class="sidebar"`,
		`class="content"`,
		"position: sticky",
		"@media (max-width: 940px)",
		"IntersectionObserver",
		`class="callout`,
		"--content: 800px",
		"<kbd>",
	} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document is missing layout piece %q", want)
		}
	}
	if got := strings.Count(helpDocHTML, `class="toc-group"`); got != 7 {
		t.Errorf("table of contents has %d groups, want 7", got)
	}
	// One inline script, and it loads nothing (the self-contained test bans
	// src= and URLs).
	if got := strings.Count(helpDocHTML, "<script>"); got != 1 {
		t.Errorf("help document has %d inline scripts, want 1", got)
	}
	// Every section heading carries its number in a .sec-num span, so the
	// numbered table of contents and the headings cannot drift apart: the
	// guide has 20 numbered sections (xup and xdn share one).
	h2 := regexp.MustCompile(`<h2 id="[^"]+"><span class="sec-num">[0-9]+\.</span> `).FindAllString(helpDocHTML, -1)
	if len(h2) != 20 {
		t.Errorf("help document has %d numbered section headings, want 20", len(h2))
	}
}

// TestHelpPlainTextIsReadable: the HTML-to-text conversion keeps the
// document's structure (headings, items) and drops the markup.
func TestHelpPlainTextIsReadable(t *testing.T) {
	txt := helpPlainText(helpDocHTML)
	if len(txt) < 4000 {
		t.Fatalf("plain-text help is suspiciously short: %d bytes", len(txt))
	}
	for _, want := range []string{"# 虎符 hufu-ssh 使用指南", "## 1. 快速开始", "## 19. 限制与已知边界", "  · "} {
		if !strings.Contains(txt, want) {
			t.Errorf("plain text is missing %q", want)
		}
	}
	for _, banned := range []string{"<style", "<h2", "<p>", "</", "&lt;", "&amp;", "&#"} {
		if strings.Contains(txt, banned) {
			t.Errorf("plain text still carries markup %q", banned)
		}
	}
	// The text must not have a run of more than two blank lines.
	if strings.Contains(txt, "\n\n\n") {
		t.Error("plain text keeps runs of blank lines")
	}
}

// TestHelpEntitiesDecode: the few entities the document writes come back as
// their characters.
func TestHelpEntitiesDecode(t *testing.T) {
	in := "<p>a &lt;b&gt; &amp; &quot;c&quot; &#39;d&#39; &nbsp;e</p>"
	got := helpPlainText(in)
	if got != "a <b> & \"c\" 'd'  e" {
		t.Fatalf("decoded = %q", got)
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

// TestHelpParseKeepsTheGuideShapes: the parser the page draws from keeps what
// the document says it is — the numbered sections and their subsections for the
// contents, headings, paragraphs, list items, table rows, code blocks, the
// callouts and the inline styles — and none of the markup.
func TestHelpParseKeepsTheGuideShapes(t *testing.T) {
	doc := helpGuide()
	if len(doc.Blocks) < 400 {
		t.Fatalf("the parsed guide is suspiciously short: %d blocks", len(doc.Blocks))
	}

	// Every contents entry points at the heading block that reads as it does,
	// and the sections are numbered 1..20 in order.
	nums := []string{}
	for _, sec := range doc.Sections {
		if sec.Block < 0 || sec.Block >= len(doc.Blocks) {
			t.Fatalf("contents entry %q points at block %d of %d", sec.Text, sec.Block, len(doc.Blocks))
		}
		b := doc.Blocks[sec.Block]
		want := helpKindSection
		if sec.Level == 3 {
			want = helpKindSub
		}
		if b.Kind != want {
			t.Errorf("contents entry %q points at a block of kind %d, want %d", sec.Text, b.Kind, want)
		}
		if got := helpRunsText(b.Runs); got != sec.label() {
			t.Errorf("contents entry %q reads as %q in the prose", sec.label(), got)
		}
		if sec.Level == 2 {
			nums = append(nums, sec.Num)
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
	if len(doc.Sections) < 40 {
		t.Errorf("the contents has %d entries: the subsections are missing", len(doc.Sections))
	}

	// Every shape the page draws is in the parsed guide.
	kinds := map[helpBlockKind]int{}
	notes := map[int]int{}
	titles := 0
	for _, b := range doc.Blocks {
		kinds[b.Kind]++
		if b.Note != helpNoteNone {
			notes[b.Note]++
		}
		if b.Title {
			titles++
		}
	}
	for _, k := range []helpBlockKind{
		helpKindTitle, helpKindSection, helpKindSub, helpKindPara, helpKindBullet,
		helpKindNumber, helpKindRow, helpKindCode, helpKindFoot,
	} {
		if kinds[k] == 0 {
			t.Errorf("the parsed guide has no block of kind %d", k)
		}
	}
	if kinds[helpKindRow] < 200 {
		t.Errorf("the parsed guide has only %d table rows", kinds[helpKindRow])
	}
	for _, kind := range []int{helpNoteNote, helpNoteWarn, helpNoteTip} {
		if notes[kind] == 0 {
			t.Errorf("the parsed guide has no callout of kind %d", kind)
		}
	}
	if titles != 13 {
		t.Errorf("the parsed guide has %d callout titles, want 13", titles)
	}

	// The inline styles survive as runs of their own: code, bold and a key cap.
	var sawCode, sawBold, sawKbd bool
	for _, b := range doc.Blocks {
		for _, runs := range append([][]helpRun{b.Runs}, b.Cells...) {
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

// TestHelpParseNumbersAndTrims: the parser counts the items of an ordered list
// from 1, marks a table's header row, keeps a code block's lines, and leaves
// every block trimmed — no markup, no indentation of the document it was
// written in.
func TestHelpParseNumbersAndTrims(t *testing.T) {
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
		for _, runs := range append([][]helpRun{b.Runs}, b.Cells...) {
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

// TestHelpParseSmallDocument: the parser reads a document a test writes itself
// the same way — the numbered heading becomes one contents entry with its number
// in a column of its own, the inline elements become runs of their own, the
// lists are numbered, the table has a header row — and the style block and the
// document's own sidebar are not the guide's text.
func TestHelpParseSmallDocument(t *testing.T) {
	in := `<!DOCTYPE html><html><head><style>p { color: red }</style></head><body>` +
		`<nav><ul><li><a href="#s">文档自己的目录</a></li></ul></nav>` +
		`<main><h2 id="s"><span class="sec-num">7.</span> 测试 &amp; 节</h2>` +
		`<p>一 <code>hufu</code> 二 <strong>粗</strong> 三 <kbd>Ctrl</kbd></p>` +
		`<ul><li>条目一</li><li>条目二</li></ul>` +
		`<ol><li>第一</li><li>第二</li></ol>` +
		`<table><thead><tr><th>键</th><th>作用</th></tr></thead>` +
		`<tbody><tr><td>o</td><td>覆盖</td></tr></tbody></table>` +
		"<pre><code>用法：xup -f\n  -h  帮助</code></pre>" +
		`<div class="callout warn"><div class="callout-title">限制</div><p>不行</p></div>` +
		`<footer>随程序内嵌</footer></main></body></html>`
	doc := parseHelpDoc(in)

	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %d, want 1: %+v", len(doc.Sections), doc.Sections)
	}
	sec := doc.Sections[0]
	if sec.Level != 2 || sec.Num != "7." || sec.Text != "测试 & 节" {
		t.Errorf("section = %+v, want the numbered heading 7. 测试 & 节", sec)
	}

	// The paragraph's runs: the prose around the inline elements, each in its
	// own style.
	want := []helpRun{
		{Text: "一 "},
		{Text: "hufu", Code: true},
		{Text: " 二 "},
		{Text: "粗", Strong: true},
		{Text: " 三 "},
		{Text: "Ctrl", Kbd: true},
	}
	var para *helpBlock
	for i := range doc.Blocks {
		if doc.Blocks[i].Kind == helpKindPara {
			para = &doc.Blocks[i]
			break
		}
	}
	if para == nil {
		t.Fatalf("the paragraph was not parsed: %+v", doc.Blocks)
	}
	if len(para.Runs) != len(want) {
		t.Fatalf("paragraph runs = %+v, want %+v", para.Runs, want)
	}
	for i, w := range want {
		if para.Runs[i] != w {
			t.Errorf("run %d = %+v, want %+v", i, para.Runs[i], w)
		}
	}

	// The lists, the table, the code block, the callout and the footer.
	byKind := map[helpBlockKind][]helpBlock{}
	for _, b := range doc.Blocks {
		byKind[b.Kind] = append(byKind[b.Kind], b)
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
	if got := helpRunsText(rows[1].Cells[1]); got != "覆盖" {
		t.Errorf("the body row's second cell reads %q", got)
	}
	codes := byKind[helpKindCode]
	if len(codes) != 1 || codes[0].Text != "用法：xup -f\n  -h  帮助" {
		t.Errorf("the code block = %+v", codes)
	}
	if got := len(byKind[helpKindFoot]); got != 1 {
		t.Errorf("footers = %d, want 1", got)
	}
	var noteTitle, noteBody *helpBlock
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.Note != helpNoteWarn {
			continue
		}
		if b.Title {
			noteTitle = b
		} else {
			noteBody = b
		}
	}
	if noteTitle == nil || noteBody == nil {
		t.Fatalf("the callout was not parsed: %+v", doc.Blocks)
	}
	if got := helpRunsText(noteTitle.Runs); got != "限制" {
		t.Errorf("the callout title reads %q, want 限制", got)
	}

	// The document's own sidebar and its style block are not the guide's text.
	for _, b := range doc.Blocks {
		for _, runs := range append([][]helpRun{b.Runs}, b.Cells...) {
			for _, r := range runs {
				if strings.Contains(r.Text, "文档自己的目录") || strings.Contains(r.Text, "color: red") {
					t.Errorf("the parsed guide carries %q, which is not its prose", r.Text)
				}
			}
		}
	}
}

// TestHelpDocStatesTheAuditedFacts: a line-by-line audit of the guide against
// the code listed what was out of date. The corrected sentences and the facts
// the guide used to leave out have to stay in the document.
func TestHelpDocStatesTheAuditedFacts(t *testing.T) {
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
		if !strings.Contains(helpDocHTML, want) {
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
	} {
		if strings.Contains(helpDocHTML, gone) {
			t.Errorf("help document still carries the out-of-date sentence %q", gone)
		}
	}
}
