package gui

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// flatShare is the fraction of a rendered frame painted one exact color.
func flatShare(img *image.RGBA, want ui.Color) float64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	total, same := 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			total++
			if c.R == want.R && c.G == want.G && c.B == want.B {
				same++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return float64(same) / float64(total)
}

// TestPictureThemeReachesEveryPage: the pages are tabs of the main window, so
// the picture theme's photograph — laid under the window's content by
// themeBackdrop (views.go:22, ZIndex -1) — shows through each of them. A page
// root that paints the plain page color over its whole area covers those two
// layers and the window turns back into one flat color, which is what the six
// pages used to do while the start page and the AI Copilot page did not.
func TestPictureThemeReachesEveryPage(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		page := appThemeFor(ui.LightTheme(), key).Background
		for _, id := range pageIDs {
			a := readyApp(demoHosts...)
			a.prefs = themePrefs{Theme: key}
			a.openPage(id)
			tt := ui.NewTester(a.view, 1200, 800)
			tt.Frame()
			if got := flatShare(tt.Image(), page); got > 0.10 {
				t.Errorf("%s / %s page: %.0f%% of the window is the flat page color %v; the picture backdrop is covered",
					key, id, got*100, page)
			}
		}
	}
}

// TestTornOutWindowKeepsThePicture: a tab dragged out into its own window
// carries the theme's picture too, as the main window does.
func TestTornOutWindowKeepsThePicture(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		page := appThemeFor(ui.LightTheme(), key).Background
		a := readyApp(demoHosts...)
		a.prefs = themePrefs{Theme: key}
		a.newWindowFn = (&windowSpy{}).newWindow
		a.openPage(pageSettings)
		a.tearOffPage(pageSettings, ui.Point{X: 1200, Y: 100})
		if len(a.detached) != 1 {
			t.Fatalf("%s: tearing the page out made %d windows, want 1", key, len(a.detached))
		}
		d := a.detached[0]
		dt := ui.NewTester(func(c *ui.Context) { a.detachedWindowView(c, d) }, 900, 620)
		dt.Frame()
		if got := flatShare(dt.Image(), page); got > 0.30 {
			t.Errorf("%s / torn-out window: %.0f%% of the window is the flat page color %v; the picture is missing",
				key, got*100, page)
		}
	}
}

// TestDialogsStaySolid: only dialogs keep the theme's plain page color — the
// photograph never sits behind a form's labels and small print.
func TestDialogsStaySolid(t *testing.T) {
	const key = "night"
	page := appThemeFor(ui.LightTheme(), key).Background
	a := readyApp(demoHosts...)
	a.prefs = themePrefs{Theme: key}
	a.pending = []proto.Approval{{ID: "a1", Op: proto.OpExec, Host: "prod", Command: "ls"}}

	tt := ui.NewTester(a.approvalView, 560, 360)
	tt.Frame()
	if got := flatShare(tt.Image(), page); got < 0.5 {
		t.Errorf("the approval dialog is %.0f%% page color; a dialog must stay solid, got %v elsewhere",
			got*100, page)
	}
}

// TestHelpDocTakesTheAppTheme: the guide's web page is colored from the app
// theme, not from its own fixed light / dark palette, and the generated block
// goes last in the sheet so the prefers-color-scheme twin cannot win.
func TestHelpDocTakesTheAppTheme(t *testing.T) {
	seen := map[string]string{}
	for _, key := range []string{"paper", "mint", "navy", "charcoal", "forest", "night"} {
		th := appThemeFor(ui.LightTheme(), key)
		css := helpPaletteCSS(th)
		doc := helpDocFor(css)
		for _, want := range []string{
			"--bg: " + cssColor(th.Background),
			"--text: " + cssColor(th.Text),
			"--accent: " + cssColor(th.Accent),
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s: the help page does not carry %q", key, want)
			}
		}
		if th.Dark {
			if !strings.Contains(css, "color-scheme: dark") {
				t.Errorf("%s is dark but the page is not", key)
			}
		} else if !strings.Contains(css, "color-scheme: light") {
			t.Errorf("%s is light but the page is not", key)
		}
		// The document's own two tones must not survive in the generated block.
		if strings.Contains(css, "#fbfaf7") || strings.Contains(css, "#14161a") {
			t.Errorf("%s: the generated palette still carries the document's fixed tones", key)
		}
		at, end := strings.Index(doc, css), strings.Index(doc, "</style>")
		media := strings.Index(doc, "prefers-color-scheme")
		if at < 0 || end < 0 || at > end {
			t.Errorf("%s: the palette block is not inside the document's own style sheet", key)
		}
		if media >= 0 && at < media {
			t.Errorf("%s: the palette block comes before the document's own dark media query: the query would win", key)
		}
		if other, ok := seen[css]; ok {
			t.Errorf("%s and %s generate the same palette", key, other)
		}
		seen[css] = key
		// The page's ink must stay readable on its page color in every theme.
		if r := contrastRatio(th.Text, th.Background); r < 4.5 {
			t.Errorf("%s: page ink on page color is only %.1f:1", key, r)
		}
	}
}

// TestAutoWindowsFollowTheChosenTheme: the on-demand agent's own windows (the
// unlock prompt, the approval dialog, the failure window) are drawn in the
// theme chosen in the app, not the stock light/dark pair.
func TestAutoWindowsFollowTheChosenTheme(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		bg := appThemeFor(ui.LightTheme(), key).Background
		u := &autoUI{prefs: themePrefs{Theme: key},
			prompt: &promptState{create: false, done: make(chan promptAnswer, 1)}}
		tt := ui.NewTesterWith(func(c *ui.Context) { u.promptView(c) }, 460, 280, ui.TesterOptions{})
		tt.Frame()
		if got := flatShare(tt.Image(), bg); got < 0.2 {
			t.Errorf("%s: the unlock prompt is only %.0f%% the theme's page color %v; it ignores the chosen theme",
				key, got*100, bg)
		}

		au := &autoUI{prefs: themePrefs{Theme: key}, pending: []proto.Approval{{ID: "a1", Op: proto.OpExec, Host: "prod", Command: "ls"}}}
		aup := ui.NewTesterWith(au.approvalView, 560, 360, ui.TesterOptions{})
		aup.Frame()
		if got := flatShare(aup.Image(), bg); got < 0.2 {
			t.Errorf("%s: the approval dialog is only %.0f%% the theme's page color %v; it ignores the chosen theme",
				key, got*100, bg)
		}
	}
}

// TestSavePrefsRecolorsTheHelpPage: switching the theme in the settings page
// makes the help page load its document again, in the new theme's colors.
func TestSavePrefsRecolorsTheHelpPage(t *testing.T) {
	a := readyApp()
	a.openHelp()
	a.helpState().colored = "the old theme's palette"
	a.setTheme("forest")
	if got := a.helpState().colored; got != "" {
		t.Fatalf("savePrefs left the painted palette %q: the help page is never loaded again", got)
	}
}
