package gui

import (
	_ "embed"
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

// helpState is the help window's state. It lives outside App (like the activity
// page's filter state) so the help feature adds no field to the shared App
// struct, and it is keyed by *App because a test may build several apps in one
// process; the real app has exactly one.
type helpState struct {
	win  *mygo.Window
	view *mygo.WebView
	// open is true while the help window is up; headless (no window) it is
	// the state a click leaves behind, which is what the tests assert.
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

// openHelp shows the built-in help window. Repeated clicks focus the one
// window instead of opening another. Main thread only.
func (a *App) openHelp() {
	st := a.helpState()
	if st.win != nil {
		st.win.Focus()
		return
	}
	st.open = true
	st.err = ""
	st.fallback = !helpUseWebView(st.forceFallback)
	if a.window() == nil {
		// Headless: tests render helpView themselves.
		st.fallback = true
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("帮助"),
		Width:         980,
		Height:        740,
		MinWidth:      640,
		MinHeight:     420,
		DisableResize: false,
		Content:       ui.View(a.helpView),
	})
	setWindowIcon(win)
	st.win = win
	st.view = nil
	if !st.fallback {
		// The page follows the window's light/dark appearance by itself
		// (color-scheme), and the two backgrounds hold the same two tones the
		// document paints, so nothing flashes white before the page paints.
		v, err := win.NewWebView(mygo.WebViewOptions{BackgroundColor: "light-dark(#fbfaf7, #14161a)"})
		if err != nil {
			// No usable web view after all (a runtime that is installed but
			// cannot start, say): show the native text instead of an empty
			// window.
			st.fallback = true
			st.err = err.Error()
		} else {
			v.Page().LoadHTML(helpDocHTML, "")
			st.view = v
		}
	}
	win.OnClosed(func() {
		if st.win == win {
			st.win = nil
			st.open = false
		}
		if st.view != nil && !st.view.IsDestroyed() {
			st.view.Destroy()
		}
		st.view = nil
		st.fallback = false
		st.err = ""
	})
	win.Center()
	win.Focus()
	win.Invalidate()
}

// closeHelp closes the help window. Headless it only clears the state bit.
func (a *App) closeHelp() {
	st := a.helpState()
	if st.win != nil {
		st.win.Close()
		return
	}
	st.open = false
}

// helpView draws the help window: the embedded document in the web view, or
// the same document as native scrolled text when there is no web view.
func (a *App) helpView(c *ui.Context) {
	t := a.applyTheme(c)
	st := a.helpState()
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeHelp() })

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		if st.view != nil && !st.fallback && !st.view.IsDestroyed() {
			ui.WebView(c, st.view).Grow(1)
			return
		}
		a.helpTextView(c, t, st)
	})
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
			a.closeHelp()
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
