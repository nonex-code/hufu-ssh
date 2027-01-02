package gui

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// helpDocHTML is the built-in guide (#24): one self-contained HTML document
// (inline CSS, no external resources) embedded in the binary, so the help page
// works offline and cannot drift from the build that ships it.
//
//go:embed help/help.html
var helpDocHTML string

// helpState is the help page's state. It lives outside App (like the activity
// page's filter state) so the help feature adds no field to the shared App
// struct, and it is keyed by *App because a test may build several apps in one
// process; the real app has exactly one.
type helpState struct {
	// view is the web view the page is drawn in, while it is drawn in the main
	// window. The web view belongs to that window: a help page torn out into a
	// window of its own shows the native text view instead (helpDetach).
	view *mygo.WebView
	// open is true while the help page's tab is open.
	open bool
	// fallback is true when the native scrolled-text view is what shows
	// instead of the web view: no system web view on this machine, the web
	// view could not be created, or headless.
	fallback bool
	// err is why the web view was not used, when creating one failed.
	err string
	// forceFallback makes openHelp skip the web view even when the machine
	// has one. Tests set it to exercise the fallback path; nothing in the app
	// sets it.
	forceFallback bool
	// colored is the palette block the web view was last loaded with. When
	// the app theme changes the next frame the page draws sees a different
	// block and loads the document again in the new colors (helpRecolor);
	// savePrefs empties it so a theme switch always repaints. Main thread
	// only.
	colored string
}

var helpStates sync.Map

func (a *App) helpState() *helpState {
	v, _ := helpStates.LoadOrStore(a, &helpState{})
	return v.(*helpState)
}

// helpWebViewAvailable reports whether the system has a web view the help page
// can be drawn in. It is a variable so a test can pin either answer without a
// machine that has (or lacks) WebView2 / WebKitGTK.
var helpWebViewAvailable = func() bool { return mygo.WebViewAvailable() }

// helpUseWebView decides how the help page is drawn: in the system web view
// when there is one and nothing forced the fallback, otherwise as native
// scrolled text.
func helpUseWebView(forceFallback bool) bool {
	return !forceFallback && helpWebViewAvailable()
}

// openHelp shows the built-in help page, a tab of the main window (pages.go).
// Repeated clicks only bring the open tab to the front. Main thread only.
func (a *App) openHelp() {
	st := a.helpState()
	st.open = true
	st.err = ""
	st.fallback = !helpUseWebView(st.forceFallback)
	if a.window() == nil {
		// Headless: there is no window to create a web view in.
		st.fallback = true
	}
	a.openPage(pageHelp)
}

// closeHelp closes the help page's tab. Headless it only clears the state bit.
func (a *App) closeHelp() {
	a.closePage(pageHelp)
}

// closeHelpView drops the web view and the state of the help page being
// closed: what the old window did in its OnClosed handler.
func (a *App) closeHelpView() {
	st := a.helpState()
	st.open = false
	if st.view != nil && !st.view.IsDestroyed() {
		st.view.Destroy()
	}
	st.view = nil
	st.fallback = false
	st.err = ""
	st.colored = ""
}

// helpDetach is the help page leaving the main window for a window of its own:
// the web view belongs to the main window, so it is destroyed and the torn-out
// page shows the native text view instead.
func (a *App) helpDetach() {
	st := a.helpState()
	if st.view != nil && !st.view.IsDestroyed() {
		st.view.Destroy()
	}
	st.view = nil
	st.fallback = true
	st.colored = ""
}

// helpEnsureView creates the web view the first frame the page is drawn in the
// main window. It falls back to the text view when there is no web view, no
// window (headless), or creating one failed.
func (a *App) helpEnsureView(t *ui.Theme) *helpState {
	st := a.helpState()
	if st.fallback || st.view != nil {
		return st
	}
	w := a.window()
	if w == nil {
		st.fallback = true
		return st
	}
	// The page is coloured from the app theme and not from the document's own
	// fixed light / dark pair, and the web view's background is the same color
	// the document paints, so nothing flashes white before the page paints.
	v, err := w.NewWebView(mygo.WebViewOptions{BackgroundColor: cssColor(t.Background)})
	if err != nil {
		// No usable web view after all (a runtime that is installed but
		// cannot start, say): show the native text instead of an empty page.
		st.fallback = true
		st.err = err.Error()
		return st
	}
	st.colored = helpPaletteCSS(t)
	v.Page().LoadHTML(helpDocFor(st.colored), "")
	st.view = v
	return st
}

// helpRecolor loads the guide again when the app theme changed under the web
// view: the palette block and the web view's own background follow the theme
// the rest of the window is drawn with.
func (a *App) helpRecolor(st *helpState, t *ui.Theme) {
	css := helpPaletteCSS(t)
	if st.view == nil || st.view.IsDestroyed() || st.colored == css {
		return
	}
	st.colored = css
	_ = st.view.SetBackgroundColor(cssColor(t.Background))
	st.view.Page().LoadHTML(helpDocFor(css), "")
}

// helpView draws the help page: the embedded document in the web view, or the
// same document as native scrolled text when there is no web view.
func (a *App) helpView(c *ui.Context) {
	t := a.applyTheme(c)
	st := a.helpEnsureView(t)

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		if st.view != nil && !st.fallback && !st.view.IsDestroyed() {
			a.helpRecolor(st, t)
			ui.WebView(c, st.view).Grow(1).FillWidth()
			return
		}
		a.helpTextView(c, t, st)
	})
}

// helpPaletteCSS is the :root block that colours the guide from an app theme:
// every variable the document defines for its own fixed light / dark pair is
// set from the palette the rest of the window draws with, so the page is
// 树影's greens or 灯火's lamp light like the page around it. The tints
// (code, tables, callouts) are mixed from the page color and the theme's own
// text and signal colors, which keeps them readable in all six themes.
func helpPaletteCSS(t *ui.Theme) string {
	bg := t.Background
	panel := t.Surface.Over(bg)
	line := t.Border.Over(bg)
	side := bg.Mix(panel, 0.6)
	scheme := "light"
	if t.Dark {
		scheme = "dark"
	}
	return fmt.Sprintf("  :root {\n"+
		"    color-scheme: %s;\n"+
		"    --bg: %s;\n"+
		"    --panel: %s;\n"+
		"    --side: %s;\n"+
		"    --side-line: %s;\n"+
		"    --text: %s;\n"+
		"    --muted: %s;\n"+
		"    --line: %s;\n"+
		"    --accent: %s;\n"+
		"    --accent-soft: %s;\n"+
		"    --code-bg: %s;\n"+
		"    --th-bg: %s;\n"+
		"    --zebra: %s;\n"+
		"    --kbd-bg: %s;\n"+
		"    --note-bg: %s;\n"+
		"    --note-bar: %s;\n"+
		"    --note-ink: %s;\n"+
		"    --warn-bg: %s;\n"+
		"    --warn-bar: %s;\n"+
		"    --warn-ink: %s;\n"+
		"    --tip-bg: %s;\n"+
		"    --tip-bar: %s;\n"+
		"    --tip-ink: %s;\n"+
		"  }\n",
		scheme,
		cssColor(bg), cssColor(panel), cssColor(side), cssColor(line),
		cssColor(t.Text), cssColor(t.TextMuted), cssColor(line),
		cssColor(t.Accent), cssColor(bg.Mix(t.Accent, 0.16)),
		cssColor(bg.Mix(t.Text, 0.06)), cssColor(bg.Mix(t.Text, 0.05)),
		cssColor(bg.Mix(t.Text, 0.03)), cssColor(bg.Mix(t.Text, 0.08)),
		cssColor(bg.Mix(t.Warning, 0.14)), cssColor(t.Warning), cssColor(t.Warning),
		cssColor(bg.Mix(t.Danger, 0.14)), cssColor(t.Danger), cssColor(t.Danger),
		cssColor(bg.Mix(t.Accent, 0.14)), cssColor(t.Accent), cssColor(t.Accent))
}

// helpDocFor puts a generated :root block last inside the document's own
// <style>: the fixed light palette and its @media (prefers-color-scheme: dark)
// twin stay as the fallback for anyone opening the file itself, and the
// generated block — same specificity, later in the sheet — wins in the web
// view.
func helpDocFor(css string) string {
	i := strings.Index(helpDocHTML, "</style>")
	if i < 0 {
		return helpDocHTML
	}
	return helpDocHTML[:i] + css + helpDocHTML[i:]
}

// helpTextView is the fallback: the document as native scrolled text, so the
// guide is readable on a machine without a web view (or when creating one
// failed) instead of an empty window.
func (a *App) helpTextView(c *ui.Context, t *ui.Theme, st *helpState) {
	ui.Row(c).FillWidth().Padding(24, 16).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("help")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("帮助")).FontSize(fontPage).Bold()
		ui.Text(c, tr("（纯文本视图：这台机器没有可用的 WebView）")).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Spacer(c)
		if ui.Button(c.Key("help:close"), tr("关闭")).Clicked() {
			a.closePageAnywhere(pageHelp)
		}
	})
	ui.Divider(c)
	ui.Scroll(c).Grow(1).Padding(24).Gap(2).Children(func() {
		for i, line := range strings.Split(helpPlainText(helpDocHTML), "\n") {
			key := "help:line:" + strconv.Itoa(i)
			switch {
			case strings.HasPrefix(line, "# "):
				ui.Text(c.Key(key), strings.TrimPrefix(line, "# ")).
					FontSize(fontPage).Bold().Margin(0, 10, 0, 6).Selectable()
			case strings.HasPrefix(line, "## "):
				ui.Text(c.Key(key), strings.TrimPrefix(line, "## ")).
					FontSize(fontCard).Bold().Margin(0, 8, 0, 4).Selectable()
			case strings.HasPrefix(line, "### "):
				ui.Text(c.Key(key), strings.TrimPrefix(line, "### ")).
					FontSize(fontBody).Bold().Margin(0, 4, 0, 2).Selectable()
			case line == "":
				ui.Spacer(c.Key(key)).Height(6)
			default:
				ui.Text(c.Key(key), line).Font(mono).FontSize(fontSmall).
					TextColor(t.TextMuted).Selectable()
			}
		}
	})
}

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
