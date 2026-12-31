package gui

import (
	"image"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// relLum and contrastRatio are WCAG 2.x relative luminance and contrast ratio:
// the test holds every theme to a readable pair of colors, not just a
// different-looking one.
func relLum(c ui.Color) float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b ui.Color) float64 {
	l1, l2 := relLum(a), relLum(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

// TestThemeTable covers the six themes of issue #34: their names, their
// light/dark sides, the two background pictures, and that every color the
// widgets draw with is set on the resolved theme.
func TestThemeTable(t *testing.T) {
	var light, dark, pics int
	for _, sp := range themeSpecs {
		if sp.Key == "" || sp.Label == "" || sp.Hint == "" {
			t.Fatalf("theme %q is missing a key, name or hint: %+v", sp.Key, sp)
		}
		if sp.Key == "system" || sp.Key == "light" || sp.Key == "dark" {
			continue
		}
		if sp.Image != "" {
			pics++
		}
		if sp.Dark {
			dark++
		} else {
			light++
		}
	}
	// 2 light, 2 dark, 1 light with a picture and 1 dark with a picture.
	if light != 3 || dark != 3 || pics != 2 {
		t.Fatalf("new themes = %d light / %d dark / %d with a picture, want 3/3/2", light, dark, pics)
	}

	fields := []struct {
		name string
		get  func(*ui.Theme) ui.Color
	}{
		{"Background", func(t *ui.Theme) ui.Color { return t.Background }},
		{"Surface", func(t *ui.Theme) ui.Color { return t.Surface }},
		{"SurfaceHover", func(t *ui.Theme) ui.Color { return t.SurfaceHover }},
		{"SurfacePressed", func(t *ui.Theme) ui.Color { return t.SurfacePressed }},
		{"Border", func(t *ui.Theme) ui.Color { return t.Border }},
		{"Text", func(t *ui.Theme) ui.Color { return t.Text }},
		{"TextMuted", func(t *ui.Theme) ui.Color { return t.TextMuted }},
		{"Accent", func(t *ui.Theme) ui.Color { return t.Accent }},
		{"AccentHover", func(t *ui.Theme) ui.Color { return t.AccentHover }},
		{"AccentPressed", func(t *ui.Theme) ui.Color { return t.AccentPressed }},
		{"AccentText", func(t *ui.Theme) ui.Color { return t.AccentText }},
		{"Danger", func(t *ui.Theme) ui.Color { return t.Danger }},
		{"Warning", func(t *ui.Theme) ui.Color { return t.Warning }},
		{"Success", func(t *ui.Theme) ui.Color { return t.Success }},
		{"Selection", func(t *ui.Theme) ui.Color { return t.Selection }},
		{"Focus", func(t *ui.Theme) ui.Color { return t.Focus }},
		{"Inverse", func(t *ui.Theme) ui.Color { return t.Inverse }},
		{"InverseText", func(t *ui.Theme) ui.Color { return t.InverseText }},
		{"Scrollbar", func(t *ui.Theme) ui.Color { return t.Scrollbar }},
	}
	for _, sp := range themeSpecs {
		for _, base := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
			th := appThemeFor(base, sp.Key)
			for _, f := range fields {
				c := f.get(th)
				if c.A == 0 {
					t.Fatalf("%s on %v base: %s has no alpha: %+v", sp.Key, base.Dark, f.name, c)
				}
			}
			if th.Radius != 10 || th.Font != uiFont || th.FontSize != 13 {
				t.Fatalf("%s: metrics = radius %v font %q size %v", sp.Key, th.Radius, th.Font, th.FontSize)
			}
			// The six new themes ignore the system's side: they fix it.
			if sp.Palette != (themePalette{}) {
				if th.Dark != sp.Dark {
					t.Fatalf("%s: Dark = %v on a base of %v, want %v", sp.Key, th.Dark, base.Dark, sp.Dark)
				}
			}
		}
	}
}

// TestThemeContrast holds every theme to a readable palette: body text on the
// page and on cards at 4.5:1 or better, the accent's own text on it at 4.5:1,
// muted text and the status colors well above 4:1. Translucent surfaces (the
// picture themes) are composited over the page color first.
func TestThemeContrast(t *testing.T) {
	for _, sp := range themeSpecs {
		for _, base := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
			th := appThemeFor(base, sp.Key)
			surface := th.Surface.Over(th.Background)
			hover := th.SurfaceHover.Over(th.Background)
			checks := []struct {
				name     string
				fg, bg   ui.Color
				minRatio float64
			}{
				{"Text on Background", th.Text, th.Background, 4.5},
				{"Text on Surface", th.Text, surface, 4.5},
				{"Text on SurfaceHover", th.Text, hover, 4.5},
				{"TextMuted on Background", th.TextMuted, th.Background, 4.5},
				{"TextMuted on Surface", th.TextMuted, surface, 4.5},
				{"AccentText on Accent", th.AccentText, th.Accent, 4.5},
				{"InverseText on Inverse", th.InverseText, th.Inverse, 4.5},
				{"Danger on Background", th.Danger, th.Background, 4.0},
				{"Warning on Background", th.Warning, th.Background, 4.0},
				{"Success on Background", th.Success, th.Background, 4.0},
				{"Accent on Background", th.Accent, th.Background, 4.0},
			}
			for _, c := range checks {
				if got := contrastRatio(c.fg, c.bg); got < c.minRatio {
					t.Fatalf("%s (base dark=%v): %s = %.2f:1, want >= %.1f:1", sp.Key, base.Dark, c.name, got, c.minRatio)
				}
			}
		}
	}
}

func TestThemePrefsNormalizeTheme(t *testing.T) {
	cases := []struct {
		in         themePrefs
		theme, app string
	}{
		{themePrefs{}, "system", "system"},
		{themePrefs{Theme: "night"}, "night", "dark"},
		{themePrefs{Theme: "paper"}, "paper", "light"},
		{themePrefs{Theme: "forest"}, "forest", "light"},
		{themePrefs{Theme: "navy"}, "navy", "dark"},
		// An old gui.json with only appearance keeps its light/dark choice.
		{themePrefs{Appearance: "dark"}, "dark", "dark"},
		{themePrefs{Appearance: "light"}, "light", "light"},
		// Theme is the source of truth; appearance follows it.
		{themePrefs{Theme: "mint", Appearance: "dark"}, "mint", "light"},
		// Unknown keys fall back to following the system.
		{themePrefs{Theme: "neon"}, "system", "system"},
		{themePrefs{Appearance: "neon"}, "system", "system"},
	}
	for _, c := range cases {
		got := c.in.normalized()
		if got.Theme != c.theme || got.Appearance != c.app {
			t.Fatalf("%+v normalized = theme %q appearance %q, want %q / %q", c.in, got.Theme, got.Appearance, c.theme, c.app)
		}
		if src := c.in.source(); src != c.app {
			t.Fatalf("%+v source = %q, want %q", c.in, src, c.app)
		}
	}
}

func TestWindowStateKeepsTheme(t *testing.T) {
	path := t.TempDir() + "/gui.json"
	st := windowState{Width: 1200, Height: 800}
	st.setThemePrefs(themePrefs{Theme: "forest", Terminal: "onedark"})
	if err := saveWindowState(path, st); err != nil {
		t.Fatal(err)
	}
	got := loadWindowState(path).themePrefs()
	if got.Theme != "forest" || got.Appearance != "light" || got.Terminal != "onedark" {
		t.Fatalf("theme prefs = %+v", got)
	}
}

// TestThemeGallerySettings renders the appearance page and clicks through the
// gallery: every theme is listed, a click applies it at once, and the English
// names are all there too.
func TestThemeGallerySettings(t *testing.T) {
	// The gallery's click writes the theme to the server (settings_set): the
	// window needs a connection whose device holds admin.
	a, _, _ := prefsTestApp(t, demoHosts...)
	a.settingsTab = "appearance"
	tt := ui.NewTester(a.settingsView, 900, 900)
	for _, sp := range themeSpecs {
		if !tt.HasText(sp.Label) {
			t.Fatalf("gallery is missing %q: %v", sp.Label, tt.Texts())
		}
	}

	if err := tt.Click("薄荷"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p := a.prefs; p.Theme != "mint" || p.Appearance != "light" {
		t.Fatalf("after clicking mint: %+v", p)
	}
	if err := tt.Click("灯火"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p := a.prefs; p.Theme != "night" || p.Appearance != "dark" {
		t.Fatalf("after clicking night: %+v", p)
	}

	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	tt.Frame()
	for _, want := range []string{"Follow system", "Warm Paper", "Mint", "Ink Navy", "Warm Charcoal", "Forest", "Night Lights"} {
		if !tt.HasText(want) {
			t.Fatalf("English gallery is missing %q: %v", want, tt.Texts())
		}
	}
}

// TestThemeBackgroundPictures checks the embedded pictures decode once, are
// the resized copies (not the multi-megabyte originals) and that only the two
// picture themes have one.
func TestThemeBackgroundPictures(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		src := themeBackground(key)
		if src == nil {
			t.Fatalf("%s: the embedded picture did not decode", key)
		}
		w, h := ui.ImageSize(src)
		if w < 1200 || h < 700 || w > 2000 {
			t.Fatalf("%s: picture is %vx%v, want a resized copy around 1600 px wide", key, w, h)
		}
		if themeBackground(key) != src {
			t.Fatalf("%s: the picture was decoded again instead of cached", key)
		}
	}
	for _, key := range []string{"system", "light", "dark", "paper", "mint", "navy", "charcoal"} {
		if src := themeBackground(key); src != nil {
			t.Fatalf("%s has no picture, got %v", key, src)
		}
	}
	if len(bgGreenTree)+len(bgNightLights) > 1<<20 {
		t.Fatalf("embedded pictures are %d bytes, want at most 1 MB together", len(bgGreenTree)+len(bgNightLights))
	}
}

// countColors returns how many different colors appear in a rectangle of img.
func countColors(img *image.RGBA, x0, y0, x1, y1 int) int {
	seen := map[uint32]bool{}
	b := img.Bounds()
	for y := y0; y < y1 && y < b.Max.Y; y++ {
		for x := x0; x < x1 && x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			seen[uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B)] = true
		}
	}
	return len(seen)
}

// TestThemeBackdrop draws the main window in a picture theme and in a plain
// one: the picture layers are laid under everything (themeBackdrop), and the
// rendered window really shows the photograph instead of the flat page color.
func TestThemeBackdrop(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		var got bool
		ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { got = themeBackdrop(c, key) })
		}, 320, 240)
		if !got {
			t.Fatalf("%s: themeBackdrop laid no picture layer", key)
		}
	}
	for _, key := range []string{"system", "light", "dark", "paper", "mint", "navy", "charcoal"} {
		var got bool
		ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { got = themeBackdrop(c, key) })
		}, 320, 240)
		if got {
			t.Fatalf("%s: themeBackdrop laid a picture for a plain theme", key)
		}
	}

	shot := func(key string) *image.RGBA {
		a := readyApp(demoHosts...)
		a.prefs = themePrefs{Theme: key}
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		return tt.Image()
	}
	plain := shot("navy")
	night := shot("night")

	// The page around the start page's cards is flat in a plain theme and a
	// photograph in a picture theme.
	if n := countColors(plain, 10, 120, 250, 420); n != 1 {
		t.Fatalf("plain theme page is not a flat color: %d colors in the corner", n)
	}
	if n := countColors(night, 10, 120, 250, 420); n < 40 {
		t.Fatalf("night theme page shows only %d colors in the corner; the picture is missing", n)
	}
	// And the two windows differ across most of their pixels.
	diff := 0
	for i := 0; i+3 < len(plain.Pix); i += 4 {
		if plain.Pix[i] != night.Pix[i] || plain.Pix[i+1] != night.Pix[i+1] || plain.Pix[i+2] != night.Pix[i+2] {
			diff++
		}
	}
	if total := len(plain.Pix) / 4; diff < total/4 {
		t.Fatalf("night vs navy differ in only %d of %d pixels", diff, total)
	}
}
