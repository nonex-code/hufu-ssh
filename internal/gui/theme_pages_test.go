package gui

import (
	"image"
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
