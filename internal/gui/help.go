package gui

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"
	"unicode"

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
//
// The guide is drawn as native scrolled text, never in a web view: a browser
// has no system web view to render one in, and the same text view then reads
// the same on every platform.
type helpState struct {
	// open is true while the help page's tab is open.
	open bool
}

var helpStates sync.Map

func (a *App) helpState() *helpState {
	v, _ := helpStates.LoadOrStore(a, &helpState{})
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
// text view is the same wherever it is drawn, so nothing has to be torn down
// (detached.go calls it for symmetry with the other pages).
func (a *App) helpDetach() {}

// helpView draws the help page: the embedded guide as native scrolled text.
func (a *App) helpView(c *ui.Context) {
	a.helpTextView(c, a.applyTheme(c), a.helpState())
}

// helpTextView draws the guide as native scrolled text: the only view the
// page has, on the desktop and in a browser alike (a browser has no system
// web view to render HTML in).
func (a *App) helpTextView(c *ui.Context, t *ui.Theme, st *helpState) {
	ui.Row(c).FillWidth().Padding(24, 16).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("help")).Size(iconSize, iconSize).TextColor(t.TextMuted)
		ui.Text(c, tr("帮助")).FontSize(fontPage).Bold()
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
