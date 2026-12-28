package gui

import (
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// overlayScreen is the part of the terminal widget the completer reads: the
// screen text and its size.
type overlayScreen struct {
	text       string
	cols, rows int
}

func (s *overlayScreen) Text() string { return s.text }

func (s *overlayScreen) Size() (int, int) {
	if s.cols <= 0 || s.rows <= 0 {
		return 80, 24
	}
	return s.cols, s.rows
}

// The fake terminal the overlay tests draw: a window 900×600 DIPs with a
// 40-DIP strip above the terminal (where the tab strip stands), so the
// terminal's box is not the window's.
const (
	overlayWinW = 900
	overlayWinH = 600
	overlayTopH = 40
)

var overlayTermRect = ui.Rect{X: 0, Y: overlayTopH, W: overlayWinW, H: overlayWinH - overlayTopH}

// overlayTab is a tab whose completer offers candidates for the draft "kub"
// over a's temp store, with the screen text and size it reads.
func overlayTab(t *testing.T, a *App, text string, cols, rows int) *terminalTab {
	t.Helper()
	return overlayTabDraft(t, a, text, cols, rows, "kub")
}

// overlayTabDraft is overlayTab with the typed draft spelled out.
func overlayTabDraft(t *testing.T, a *App, text string, cols, rows int, draft string) *terminalTab {
	t.Helper()
	comp := completer.New(completer.Config{
		Host:     "prod",
		Store:    a.complete,
		Screen:   &overlayScreen{text: text, cols: cols, rows: rows},
		Debounce: -1,
	})
	t.Cleanup(func() { _ = comp.Close() })
	comp.Typed([]byte(draft))
	tb := &terminalTab{id: 1, host: "prod", completer: comp}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return tb
}

// overlayView draws what terminalBody draws — a terminal element filling the
// area under the strip — and the candidate overlay over it. The element is a
// plain box: the overlay only ever asks it for its bounds.
func overlayView(a *App, tb *terminalTab) func(c *ui.Context) {
	return func(c *ui.Context) {
		t := a.applyTheme(c)
		ui.Column(c).Fill().Children(func() {
			ui.Box(c).FillWidth().Height(overlayTopH)
			el := ui.Box(c.Key("term")).Grow(1).FillWidth()
			a.completerOverlay(c, t, tb, el)
		})
	}
}

// overlayTester renders the fake terminal and the overlay twice: the panel is
// placed from the terminal's bounds of the previous frame, as in the window.
func overlayTester(a *App, tb *terminalTab) *ui.Tester {
	tt := ui.NewTester(overlayView(a, tb), overlayWinW, overlayWinH)
	tt.Frame()
	tt.Frame()
	return tt
}

// near says a and b agree to within half a DIP (layout rounds to device
// pixels).
func near(a, b float32) bool { return math.Abs(float64(a-b)) <= 0.5 }

// TestPlaceCompleterPanel: the placement maths on its own, over a known
// terminal box — under the input row, flipped above it near the bottom,
// clamped inside the terminal and the window, and degraded when the cursor
// is unknown.
func TestPlaceCompleterPanel(t *testing.T) {
	const panelW, panelH = 300, 59                     // one candidate row: 2+16+20+1+20
	cellW := (overlayTermRect.W - 2*terminalPadX) / 80 // 11
	cellH := (overlayTermRect.H - 2*terminalPadY) / 24 // 22.6667
	rowTop := func(row int) float32 { return overlayTermRect.Y + terminalPadY + float32(row)*cellH }

	cases := []struct {
		name    string
		term    ui.Rect
		anchor  completer.Anchor
		wantX   float32
		wantY   float32
		flipped bool
	}{
		{
			// Mid-screen: the panel hangs under the input row, at the cursor's
			// left edge.
			name:   "under the input row",
			term:   overlayTermRect,
			anchor: completer.Anchor{Row: 5, Col: 10, Cols: 80, Rows: 24, OK: true},
			wantX:  overlayTermRect.X + terminalPadX + 10*cellW,
			wantY:  rowTop(5) + cellH + completerPanelGap,
		},
		{
			// The top row: room below, so still under it.
			name:   "top row stays below",
			term:   overlayTermRect,
			anchor: completer.Anchor{Row: 0, Col: 0, Cols: 80, Rows: 24, OK: true},
			wantX:  overlayTermRect.X + terminalPadX,
			wantY:  rowTop(0) + cellH + completerPanelGap,
		},
		{
			// The last row: no room below, the panel flips above the input row.
			name:    "last row flips above",
			term:    overlayTermRect,
			anchor:  completer.Anchor{Row: 23, Col: 2, Cols: 80, Rows: 24, OK: true},
			wantX:   overlayTermRect.X + terminalPadX + 2*cellW,
			wantY:   rowTop(23) - panelH - completerPanelGap,
			flipped: true,
		},
		{
			// A cursor at the right edge: the panel is pulled back inside the
			// terminal's right edge.
			name:   "right edge clamps inside the terminal",
			term:   overlayTermRect,
			anchor: completer.Anchor{Row: 5, Col: 78, Cols: 80, Rows: 24, OK: true},
			wantX:  overlayTermRect.X + overlayTermRect.W - panelW - completerPanelMargin,
			wantY:  rowTop(5) + cellH + completerPanelGap,
		},
		{
			// A terminal wider than the window: the window wins.
			name:   "window clamps a terminal wider than it",
			term:   ui.Rect{X: 0, Y: 0, W: 1200, H: 600},
			anchor: completer.Anchor{Row: 5, Col: 79, Cols: 80, Rows: 24, OK: true},
			wantX:  overlayWinW - panelW - completerPanelMargin,
			wantY:  terminalPadY + 5*(600-2*terminalPadY)/24 + (600-2*terminalPadY)/24 + completerPanelGap,
		},
		{
			// No cursor position: inside the terminal's lower left corner, not
			// the window's bottom edge.
			name:   "unknown cursor sits inside the terminal",
			term:   overlayTermRect,
			anchor: completer.Anchor{},
			wantX:  overlayTermRect.X + completerPanelMargin,
			wantY:  overlayTermRect.Y + overlayTermRect.H - panelH - completerPanelMargin,
		},
		{
			// A screen of no size is no anchor either.
			name:   "zero screen size sits inside the terminal",
			term:   overlayTermRect,
			anchor: completer.Anchor{Row: 3, Col: 3, Cols: 0, Rows: 0, OK: true},
			wantX:  overlayTermRect.X + completerPanelMargin,
			wantY:  overlayTermRect.Y + overlayTermRect.H - panelH - completerPanelMargin,
		},
		{
			// A one-row terminal has no room on either side: the panel stays
			// inside the terminal's box, top first.
			name:    "short terminal keeps the panel inside the box",
			term:    ui.Rect{X: 0, Y: 300, W: 900, H: 60},
			anchor:  completer.Anchor{Row: 1, Col: 3, Cols: 80, Rows: 2, OK: true},
			wantX:   terminalPadX + 3*(900-2*terminalPadX)/80,
			wantY:   300 + completerPanelMargin,
			flipped: true,
		},
		{
			// No bounds for the terminal yet (its first frame): the window
			// stands in, so the panel is still on screen.
			name:   "no bounds yet falls back to the window",
			term:   ui.Rect{},
			anchor: completer.Anchor{Row: 0, Col: 3, Cols: 80, Rows: 24, OK: true},
			wantX:  terminalPadX + 3*(overlayWinW-2*terminalPadX)/80,
			wantY:  terminalPadY + (overlayWinH-2*terminalPadY)/24 + completerPanelGap,
		},
	}
	for _, c := range cases {
		got := placeCompleterPanel(c.term, overlayWinW, overlayWinH, c.anchor, panelW, panelH)
		if !near(got.X, c.wantX) || !near(got.Y, c.wantY) {
			t.Errorf("%s: got (%.2f, %.2f), want (%.2f, %.2f)", c.name, got.X, got.Y, c.wantX, c.wantY)
		}
		if got.Flipped != c.flipped {
			t.Errorf("%s: flipped = %v, want %v", c.name, got.Flipped, c.flipped)
		}
	}
}

// TestPlaceCompleterPanelStaysInsideTheTerminal walks every cell of an 80×24
// screen: a panel that fits in the terminal is always inside it and inside the
// window, and never covers the input row with an unflipped panel.
func TestPlaceCompleterPanelStaysInsideTheTerminal(t *testing.T) {
	const panelW, panelH = 300, 59
	for row := 0; row < 24; row++ {
		for col := 0; col < 80; col++ {
			a := completer.Anchor{Row: row, Col: col, Cols: 80, Rows: 24, OK: true}
			p := placeCompleterPanel(overlayTermRect, overlayWinW, overlayWinH, a, panelW, panelH)
			if p.X < overlayTermRect.X || p.X+panelW > overlayTermRect.X+overlayTermRect.W+0.01 {
				t.Fatalf("row %d col %d: x=%.1f runs out of the terminal %+v", row, col, p.X, overlayTermRect)
			}
			if p.Y < overlayTermRect.Y || p.Y+panelH > overlayTermRect.Y+overlayTermRect.H+0.01 {
				t.Fatalf("row %d col %d: y=%.1f runs out of the terminal %+v", row, col, p.Y, overlayTermRect)
			}
			if p.X < 0 || p.X+panelW > overlayWinW || p.Y < 0 || p.Y+panelH > overlayWinH {
				t.Fatalf("row %d col %d: panel runs out of the window at (%.1f,%.1f)", row, col, p.X, p.Y)
			}
			// Only the rows with room under them keep the panel below.
			if !p.Flipped && p.Y < overlayTermRect.Y+terminalPadY+float32(row)*((overlayTermRect.H-2*terminalPadY)/24) {
				t.Fatalf("row %d col %d: an unflipped panel sits over the input row (y=%.1f)", row, col, p.Y)
			}
		}
	}
}

// TestCompleterVisibleRange: a list longer than the panel scrolls around the
// chosen candidate, and a short one is shown whole.
func TestCompleterVisibleRange(t *testing.T) {
	for _, c := range []struct {
		n, sel, max int
		lo, hi      int
	}{
		{3, 0, 8, 0, 3},
		{8, 7, 8, 0, 8},
		{12, 0, 8, 0, 8},
		{12, 6, 8, 2, 10},
		{12, 11, 8, 4, 12},
		{12, -3, 8, 0, 8},
		{12, 99, 8, 4, 12},
	} {
		lo, hi := completerVisibleRange(c.n, c.sel, c.max)
		if lo != c.lo || hi != c.hi {
			t.Errorf("completerVisibleRange(%d, %d, %d) = (%d,%d), want (%d,%d)", c.n, c.sel, c.max, lo, hi, c.lo, c.hi)
		}
	}
}

// TestCompleterOverlaySitsByTheCursor: the panel is drawn over the terminal,
// in its box and next to the input row, with the hint — not as a strip at the
// bottom of the window.
func TestCompleterOverlaySitsByTheCursor(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	tb := overlayTab(t, a, "user@host:~$ kub", 80, 24)
	anc := tb.completer.Anchor()
	if !anc.OK || anc.Row != 0 {
		t.Fatalf("anchor = %+v, want the prompt on row 0", anc)
	}
	tt := overlayTester(a, tb)

	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel: %v", tt.Texts())
	}
	if panel.Y < overlayTermRect.Y || panel.Y+panel.H > overlayTermRect.Y+overlayTermRect.H {
		t.Fatalf("panel %+v is not inside the terminal %+v", panel, overlayTermRect)
	}
	if panel.Y+panel.H > overlayWinH-100 {
		t.Fatalf("panel %+v is at the bottom of the window again", panel)
	}

	cand, ok := tt.Find("kubectl get pods")
	if !ok {
		t.Fatalf("the candidate is missing: %v", tt.Texts())
	}
	hint, ok := tt.Find(tr("Tab 接受 · ↑↓ 选择 · Esc 关闭"))
	if !ok {
		t.Fatalf("the hint is missing: %v", tt.Texts())
	}
	for name, r := range map[string]ui.Rect{"candidate": cand, "hint": hint} {
		if r.X < panel.X || r.X+r.W > panel.X+panel.W+0.5 || r.Y < panel.Y || r.Y+r.H > panel.Y+panel.H+0.5 {
			t.Fatalf("the %s %+v is outside the panel %+v", name, r, panel)
		}
	}
	if !tt.HasText(tr("补全")) {
		t.Fatalf("the panel has no title line: %v", tt.Texts())
	}

	// The panel starts at the cursor's cell, just under the input row: the
	// cell height for 24 rows in the terminal's box.
	cellH := (overlayTermRect.H - 2*terminalPadY) / 24
	wantY := overlayTermRect.Y + terminalPadY + cellH + completerPanelGap
	if !near(panel.Y, wantY) {
		t.Fatalf("panel y = %.1f, want %.1f (under the input row)", panel.Y, wantY)
	}
}

// TestCompleterOverlayFlipsAboveOnTheLastRow: with the input on the terminal's
// last row the panel is drawn above it, still inside the terminal.
func TestCompleterOverlayFlipsAboveOnTheLastRow(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	// A full screen: 24 rows of text, the prompt on the last one.
	screen := strings.Repeat("previous output line\n", 23) + "user@host:~$ kub"
	tb := overlayTab(t, a, screen, 80, 24)
	anc := tb.completer.Anchor()
	if !anc.OK || anc.Row != 23 {
		t.Fatalf("anchor = %+v, want the input on row 23", anc)
	}
	tt := overlayTester(a, tb)

	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel: %v", tt.Texts())
	}
	cellH := (overlayTermRect.H - 2*terminalPadY) / 24
	rowTop := overlayTermRect.Y + terminalPadY + 23*cellH
	if panel.Y+panel.H > rowTop+0.5 {
		t.Fatalf("panel %+v overlaps the input row at y=%.1f: it did not flip above", panel, rowTop)
	}
	if panel.Y < overlayTermRect.Y {
		t.Fatalf("panel %+v is above the terminal %+v", panel, overlayTermRect)
	}
	if !tt.HasText("kubectl get pods") {
		t.Fatalf("the candidate is missing: %v", tt.Texts())
	}
}

// TestCompleterOverlayWithoutACursorFallsBack: with no screen to read the
// cursor from, the panel still shows, inside the terminal's box.
func TestCompleterOverlayWithoutACursorFallsBack(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	comp := completer.New(completer.Config{Host: "prod", Store: a.complete, Debounce: -1})
	t.Cleanup(func() { _ = comp.Close() })
	comp.Typed([]byte("kub"))
	tb := &terminalTab{id: 1, host: "prod", completer: comp}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	if tb.completer.Anchor().OK {
		t.Fatal("a completer with no screen claims to know the cursor")
	}
	tt := overlayTester(a, tb)

	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel without an anchor: %v", tt.Texts())
	}
	if panel.X < overlayTermRect.X || panel.X+panel.W > overlayTermRect.X+overlayTermRect.W ||
		panel.Y < overlayTermRect.Y || panel.Y+panel.H > overlayTermRect.Y+overlayTermRect.H {
		t.Fatalf("panel %+v is not inside the terminal %+v", panel, overlayTermRect)
	}
	if !tt.HasText("kubectl get pods") {
		t.Fatalf("the candidate is missing: %v", tt.Texts())
	}
}

// TestCompleterOverlayDrawsNothingWithoutCandidates: an empty completer leaves
// no panel and no overlay behind, and the hint is not shown at all.
func TestCompleterOverlayDrawsNothingWithoutCandidates(t *testing.T) {
	a := completerTestApp(t)
	// Nothing in the store: "kub" matches nothing.
	tb := overlayTab(t, a, "user@host:~$ kub", 80, 24)
	if len(tb.completer.Suggest()) != 0 {
		t.Fatal("the empty store offered candidates")
	}
	tt := overlayTester(a, tb)
	if _, ok := tt.Find("completer:panel"); ok {
		t.Fatalf("an empty completer still drew a panel: %v", tt.Texts())
	}
	if tt.HasText("Tab 接受 · ↑↓ 选择 · Esc 关闭") {
		t.Fatalf("an empty completer still drew the hint: %v", tt.Texts())
	}
}

// TestCompleterOverlayFollowsTheSelection: the chosen candidate is marked, and
// the mark moves with Selected().
func TestCompleterOverlayFollowsTheSelection(t *testing.T) {
	a := completerTestApp(t)
	a.complete.SetShellHistory("prod", []string{"kubectl get pods", "kubectl logs", "kubectl describe"})
	tb := overlayTab(t, a, "user@host:~$ kub", 80, 24)
	cands := tb.completer.Suggest()
	if len(cands) != 3 {
		t.Fatalf("candidates = %+v, want 3", cands)
	}
	tt := overlayTester(a, tb)
	first, ok := tt.Find(truncateRunes(cands[0].Text, completerLabelMaxRunes))
	if !ok {
		t.Fatalf("the first candidate is missing: %v", tt.Texts())
	}
	selected, ok := tt.Find("completer:selected")
	if !ok {
		t.Fatalf("no chosen candidate is marked: %v", tt.Texts())
	}
	if !(selected.Y <= first.Y+0.5 && selected.Y+selected.H >= first.Y+first.H-0.5) {
		t.Fatalf("the mark %+v is not on the chosen candidate %+v", selected, first)
	}

	// ↓ moves the choice: the mark follows it.
	if !tb.completer.OnKey(0, ui.KeyDown) {
		t.Fatal("Down did not move the choice")
	}
	tt.Frame()
	second, ok := tt.Find(truncateRunes(cands[1].Text, completerLabelMaxRunes))
	if !ok {
		t.Fatalf("the second candidate is missing: %v", tt.Texts())
	}
	selected, ok = tt.Find("completer:selected")
	if !ok {
		t.Fatalf("no chosen candidate is marked after Down: %v", tt.Texts())
	}
	if !(selected.Y <= second.Y+0.5 && selected.Y+selected.H >= second.Y+second.H-0.5) {
		t.Fatalf("the mark %+v did not follow the choice to %+v", selected, second)
	}
	if !tt.HasText(tr("Tab 接受 · ↑↓ 选择 · Esc 关闭")) {
		t.Fatalf("the hint went missing: %v", tt.Texts())
	}
}

// TestCompleterOverlayTakesNoFocusOrClick: the panel is built over a
// focusable, clickable control; the focus stays where it was, and a click on
// the panel reaches the control under it instead of being swallowed.
func TestCompleterOverlayTakesNoFocusOrClick(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	tb := overlayTab(t, a, "user@host:~$ kub", 80, 24)
	hits := 0
	tt := ui.NewTester(func(c *ui.Context) {
		t := a.applyTheme(c)
		ui.Column(c).Fill().Children(func() {
			// What stands where the terminal element stands, and what a click
			// under the panel has to reach: a focusable, clickable control.
			el := ui.Button(c, "under").Grow(1).FillWidth().AutoFocus()
			if el.Clicked() {
				hits++
			}
			a.completerOverlay(c, t, tb, el)
		})
	}, overlayWinW, overlayWinH)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("under") {
		t.Fatalf("the control under the panel did not start focused: %v", tt.Texts())
	}
	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel: %v", tt.Texts())
	}
	if !tt.Focused("under") {
		t.Fatal("showing the candidate panel took the focus")
	}
	before := hits
	tt.ClickAt(panel.X+panel.W/2, panel.Y+panel.H/2)
	tt.Frame()
	if hits == before {
		t.Fatal("a click on the candidate panel did not reach what is under it")
	}
	if !tt.Focused("under") {
		t.Fatalf("a click on the candidate panel took the focus: %v", tt.Texts())
	}
}

// TestCompleterOverlayOnlyForTheActivePane: in a split every pane is built; a
// pane that is not the one in front shows no panel, even with candidates.
func TestCompleterOverlayOnlyForTheActivePane(t *testing.T) {
	a := completerTestApp(t)
	seedRecord(t, a, "prod", "kubectl get pods")
	// The tab in front is a second, empty one...
	active := &terminalTab{id: 2, host: "staging"}
	// ...while the pane behind it has candidates.
	behind := overlayTab(t, a, "user@host:~$ kub", 80, 24)
	behind.id = 1
	a.tabs = []*terminalTab{active, behind}
	a.activeTab = 0
	tt := overlayTester(a, behind)
	if _, ok := tt.Find("completer:panel"); ok {
		t.Fatalf("a pane that is not in front drew a candidate panel: %v", tt.Texts())
	}
}

// TestCompleterOverlayLangCoversEveryTrInSource: every tr("…") literal in
// completer_overlay.go has an English entry, so a new string cannot ship
// without one.
func TestCompleterOverlayLangCoversEveryTrInSource(t *testing.T) {
	re := regexp.MustCompile(`tr\("([^"]+)"\)`)
	src, err := os.ReadFile("completer_overlay.go")
	if err != nil {
		t.Fatalf("read completer_overlay.go: %v", err)
	}
	keys := re.FindAllStringSubmatch(string(src), -1)
	if len(keys) == 0 {
		t.Fatal("no tr() literal found in completer_overlay.go; the scan is broken")
	}
	for _, m := range keys {
		if enCatalog[m[1]] == "" {
			t.Errorf("missing English text for tr(%q)", m[1])
		}
	}
}

// overlaySmokeShell prints what it was given and then sits quiet, so the real
// terminal widget keeps the screen up instead of reading EOF.
type overlaySmokeShell struct {
	fakeShell
	block chan struct{}
}

func (s *overlaySmokeShell) Read(p []byte) (int, error) {
	s.mu.Lock()
	if len(s.chunks) > 0 {
		c := s.chunks[0]
		s.chunks = s.chunks[1:]
		s.mu.Unlock()
		return copy(p, c), nil
	}
	s.mu.Unlock()
	<-s.block
	return 0, io.EOF
}

// TestCompleterOverlayOverTheRealTerminal is the smoke test with the real
// terminal widget in the window: the completer's Anchor() reads a real screen,
// the panel lands inside the terminal's box next to the input row (no strip
// under it any more), and the terminal keeps the keyboard.
func TestCompleterOverlayOverTheRealTerminal(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a := completerTestApp(t)
	a.cmdHandlers = []termcmd.Handler{&fakeCmdHandler{name: "xdn"}}
	seedRecord(t, a, "prod", "kubectl get pods")
	sh := &overlaySmokeShell{block: make(chan struct{})}
	sh.pushChunk("user@host:~$ ")
	tb := &terminalTab{id: 1, host: "prod", label: "prod", status: tabConnecting, forwardPane: newForwardPane()}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	term, err := terminal.New(terminal.Options{Conn: opts.Conn})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() {
		close(sh.block)
		term.Close()
	})
	tb.term = term
	tb.status = tabLive
	if tb.cmdHost != nil {
		tb.cmdHost.w = term
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0

	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatalf("the terminal did not get the keyboard: %v", tt.Texts())
	}
	tt.Type("kub")
	tt.Frame()
	waitWritten(t, sh, "kub")
	tb.completer.Refresh()
	if len(tb.completer.Suggest()) == 0 {
		t.Fatal("no candidates to show")
	}
	tt.Frame()
	tt.Frame() // the overlay is placed from the terminal's bounds of the last frame

	anc := tb.completer.Anchor()
	if !anc.OK {
		t.Fatalf("the real terminal gave no cursor anchor: %+v (screen %q)", anc, term.Text())
	}
	if anc.Row < 0 || anc.Row >= anc.Rows || anc.Col < 0 || anc.Col >= anc.Cols {
		t.Fatalf("anchor is off the screen: %+v", anc)
	}
	panel, ok := tt.Find("completer:panel")
	if !ok {
		t.Fatalf("no candidate panel over the real terminal: %v", tt.Texts())
	}
	termRect, ok := tt.Find("Terminal")
	if !ok {
		t.Fatalf("the terminal element is not in the frame: %v", tt.Texts())
	}
	if panel.X < termRect.X-0.5 || panel.X+panel.W > termRect.X+termRect.W+0.5 ||
		panel.Y < termRect.Y-0.5 || panel.Y+panel.H > termRect.Y+termRect.H+0.5 {
		t.Fatalf("the panel %+v is not inside the terminal %+v", panel, termRect)
	}
	if !tt.HasText("kubectl get pods") || !tt.HasText("Tab 接受 · ↑↓ 选择 · Esc 关闭") {
		t.Fatalf("the panel is missing its lines: %v", tt.Texts())
	}
	if !tt.Focused("Terminal") {
		t.Fatal("showing the candidate panel took the keyboard from the terminal")
	}
}
