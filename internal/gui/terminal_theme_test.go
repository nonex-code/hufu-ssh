package gui

import (
	"bytes"
	"image"
	"image/jpeg"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// TestTerminalFollowsTheme is issue #38: with the default "跟随主题" palette the
// terminal's page, ink, cursor and selection are the app theme's own colors,
// not the old fixed #f4f4f4 / #0d0d0d pair, and the two picture themes (forest,
// night) ask for a transparent terminal so the photograph under the window
// reaches it. system, light and dark keep the ink-on-page pair the window
// itself draws.
func TestTerminalFollowsTheme(t *testing.T) {
	stock := []ui.Color{ui.Hex("#f4f4f4"), ui.Hex("#0d0d0d")}
	stockSel := []ui.Color{ui.RGBA(17, 17, 17, 0.16), ui.RGBA(242, 242, 242, 0.20)}
	for _, sp := range themeSpecs {
		look := terminalThemes("window", sp.Key)
		if look.Light == nil || look.Dark == nil {
			t.Fatalf("%s: the window palette resolved nothing", sp.Key)
		}
		if want := sp.Image != ""; look.Transparent != want {
			t.Fatalf("%s: transparent = %v, want %v", sp.Key, look.Transparent, want)
		}
		if sp.Palette == (themePalette{}) {
			// system / light / dark: the stock pair, as the window draws it.
			if got := look.Light.Background; got != themePaletteOf("light").Background {
				t.Fatalf("%s: light terminal background = %v, want the light window's %v", sp.Key, got, themePaletteOf("light").Background)
			}
			if got := look.Dark.Background; got != themePaletteOf("dark").Background {
				t.Fatalf("%s: dark terminal background = %v, want the dark window's %v", sp.Key, got, themePaletteOf("dark").Background)
			}
			continue
		}
		pal := sp.Palette
		bg := terminalPageColor(pal)
		for _, th := range []*terminal.Theme{look.Light, look.Dark} {
			if th.Background != bg {
				t.Fatalf("%s: terminal background = %v, want %v", sp.Key, th.Background, bg)
			}
			if th.Foreground != pal.Text {
				t.Fatalf("%s: terminal foreground = %v, want the theme text %v", sp.Key, th.Foreground, pal.Text)
			}
			if th.Selection != pal.Selection {
				t.Fatalf("%s: terminal selection = %v, want the theme selection %v", sp.Key, th.Selection, pal.Selection)
			}
			if th.Cursor != pal.Accent {
				t.Fatalf("%s: terminal cursor = %v, want the theme accent %v", sp.Key, th.Cursor, pal.Accent)
			}
			if th.CursorText != bg {
				t.Fatalf("%s: text under the block cursor = %v, want the page %v", sp.Key, th.CursorText, bg)
			}
			if th.SelectionText != pal.Text {
				t.Fatalf("%s: selection text = %v, want the theme text %v", sp.Key, th.SelectionText, pal.Text)
			}
			for _, old := range stock {
				if th.Background == old {
					t.Fatalf("%s: terminal still paints the old fixed background %v", sp.Key, old)
				}
			}
			for _, old := range stockSel {
				if th.Selection == old {
					t.Fatalf("%s: terminal still uses the old fixed selection %v", sp.Key, old)
				}
			}
			if sp.Image != "" {
				// Transparent over the photograph: the page color is the
				// scrim composited over it, not the bare page.
				if th.Background == pal.Background {
					t.Fatalf("%s: picture terminal background = the bare page color %v, want the scrim composited over it", sp.Key, pal.Background)
				}
				if th.Background.A != 255 {
					t.Fatalf("%s: picture terminal background %v is not opaque", sp.Key, th.Background)
				}
			}
		}
	}
}

// TestTerminalPresetBeatsTheme: a named terminal palette (catppuccin, tokyonight,
// onedark, solarized) wins over the app theme and stays opaque.
func TestTerminalPresetBeatsTheme(t *testing.T) {
	for _, key := range []string{"catppuccin", "tokyonight", "onedark", "solarized"} {
		pr, _ := terminalPresetFor(key)
		for _, theme := range []string{"system", "light", "dark", "paper", "mint", "navy", "charcoal", "forest", "night"} {
			look := terminalThemes(key, theme)
			if look.Light == nil || look.Dark == nil {
				t.Fatalf("%s on %s: no pair", key, theme)
			}
			if look.Transparent {
				t.Fatalf("%s on %s: a named preset must not go transparent", key, theme)
			}
			if look.Light != ghosttyTheme(pr.Light) || look.Dark != ghosttyTheme(pr.Dark) {
				t.Fatalf("%s on %s: the preset did not win over the theme", key, theme)
			}
			if sp := themeSpecFor(theme); sp.Palette != (themePalette{}) {
				bg := terminalPageColor(sp.Palette)
				if look.Light.Background == bg || look.Dark.Background == bg {
					t.Fatalf("%s on %s: the theme's page color leaked into the preset", key, theme)
				}
			}
		}
	}
}

// TestTerminalThemeContrast holds every theme's terminal to a readable page:
// text on it at 4.5:1 or better, the cursor visible, the text under a block
// cursor readable on it, and none of the 16 program colors lost in the page.
func TestTerminalThemeContrast(t *testing.T) {
	for _, sp := range themeSpecs {
		look := terminalThemes("window", sp.Key)
		for _, th := range []*terminal.Theme{look.Light, look.Dark} {
			if got := contrastRatio(th.Foreground, th.Background); got < 4.5 {
				t.Fatalf("%s: terminal text on its page = %.2f:1, want >= 4.5:1", sp.Key, got)
			}
			if got := contrastRatio(th.Cursor, th.Background); got < 3.0 {
				t.Fatalf("%s: the cursor on the page = %.2f:1, want >= 3:1", sp.Key, got)
			}
			if got := contrastRatio(th.CursorText, th.Cursor); got < 4.5 {
				t.Fatalf("%s: text under the block cursor = %.2f:1, want >= 4.5:1", sp.Key, got)
			}
			if th.Selection.A == 0 {
				t.Fatalf("%s: the selection has no alpha", sp.Key)
			}
			if sel := th.Selection.Over(th.Background); sel == th.Background {
				t.Fatalf("%s: the selection is invisible on the page", sp.Key)
			}
			for i, c := range th.Palette {
				if c == th.Background {
					t.Fatalf("%s: palette[%d] equals the terminal background", sp.Key, i)
				}
				if got := contrastRatio(c, th.Background); got < 1.5 {
					t.Fatalf("%s: palette[%d] = %v on %v is %.2f:1, want >= 1.5:1", sp.Key, i, c, th.Background, got)
				}
			}
		}
	}
}

// themePictures maps a picture theme to the embedded photograph it lays under
// the window, for the tests that read its pixels.
var themePictures = map[string][]byte{"forest": bgGreenTree, "night": bgNightLights}

// TestPictureTerminalTextOnPhotograph holds the picture themes' terminal text to
// a readable ratio against the photograph itself, not just against the flat
// scrim-composited page color: every pixel the scrim dims is compared with the
// theme's text color, so changing the scrim's alpha or replacing the picture
// cannot silently sink the text below 4.5:1 (issue #38).
func TestPictureTerminalTextOnPhotograph(t *testing.T) {
	for _, key := range []string{"forest", "night"} {
		spec := themeSpecFor(key)
		data := themePictures[key]
		if len(data) == 0 {
			t.Fatalf("%s: no embedded picture", key)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: decoding the picture: %v", key, err)
		}
		th := terminalThemes("window", key).Light
		scrim := spec.Palette.Scrim
		if scrim.A == 0 {
			t.Fatalf("%s: the picture theme has no scrim", key)
		}
		worst := 99.0
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y += 2 {
			for x := b.Min.X; x < b.Max.X; x += 2 {
				r, g, bl, _ := img.At(x, y).RGBA()
				pix := ui.RGB(uint8(r>>8), uint8(g>>8), uint8(bl>>8))
				if got := contrastRatio(th.Foreground, scrim.Over(pix)); got < worst {
					worst = got
				}
			}
		}
		if worst < 4.5 {
			t.Fatalf("%s: the worst terminal text contrast over the photograph is %.2f:1, want >= 4.5:1", key, worst)
		}
	}
}

// themeProbeShell is a quiet fake shell whose UseTheme records the colors the
// terminal view shows: mygo tells a Conn with UseTheme each theme the view
// applies (plugins/terminal/terminal.go:102-104, 1221-1231), which is how a
// test reads back what a live terminal was painted with.
type themeProbeShell struct {
	quietShell
	mu    sync.Mutex
	theme *terminal.Theme
}

func (s *themeProbeShell) UseTheme(th *terminal.Theme) error {
	s.mu.Lock()
	s.theme = th
	s.mu.Unlock()
	return nil
}

func (s *themeProbeShell) shown() *terminal.Theme {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.theme
}

// terminalApp builds a ready app with one live terminal on the real widget over
// the probe shell, under the given app theme and terminal palette.
func terminalApp(t *testing.T, theme, preset string) (*App, *ui.Tester, *themeProbeShell) {
	t.Helper()
	a := readyApp(demoHosts...)
	a.prefs = themePrefs{Language: "zh", Theme: theme, Terminal: preset}
	sh := &themeProbeShell{block: make(chan struct{})}
	tb := &terminalTab{id: 1, host: "prod", label: "prod", status: tabConnecting, forwardPane: newForwardPane()}
	if !a.attachTerminal(tb, terminal.Options{Conn: sh}) {
		t.Fatal("attachTerminal failed")
	}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	t.Cleanup(func() {
		sh.closeBlock()
		_ = tb.term.Close()
	})
	tt := ui.NewTester(a.view, 1200, 700)
	tt.Frame()
	return a, tt, sh
}

func waitShownTheme(t *testing.T, sh *themeProbeShell, want ui.Color) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var got *terminal.Theme
	for time.Now().Before(deadline) {
		if got = sh.shown(); got != nil && got.Background == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the terminal was painted %+v, want background %v", got, want)
}

// TestThemeSwitchRepaintsOpenTerminal: changing the app theme (the gallery's
// click) or the terminal palette changes a terminal that is already open, at
// once, without opening a new tab — the colors go through Terminal.SetTheme.
func TestThemeSwitchRepaintsOpenTerminal(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	a, tt, sh := terminalApp(t, "paper", "window")
	// Changing a theme is a settings_set on the server now: attach a fake
	// server that holds the preference.
	f := startFakeSessionMux(t)
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)
	waitShownTheme(t, sh, terminalPageColor(themeSpecFor("paper").Palette))

	a.setTheme("navy")
	tt.Frame()
	waitShownTheme(t, sh, terminalPageColor(themeSpecFor("navy").Palette))

	// An explicit preset still wins, whichever theme is chosen.
	a.setTerminalTheme("tokyonight")
	tt.Frame()
	pr, _ := terminalPresetFor("tokyonight")
	waitShownTheme(t, sh, ghosttyTheme(pr.Dark).Background)

	// And back to following the theme.
	a.setTerminalTheme("window")
	tt.Frame()
	waitShownTheme(t, sh, terminalPageColor(themeSpecFor("navy").Palette))
}

// TestPictureThemeTerminalIsTransparent: under forest the terminal leaves its
// own background undrawn, so the photograph laid under the window shows through
// it; under a plain theme such as navy the terminal paints its own page color.
func TestPictureThemeTerminalIsTransparent(t *testing.T) {
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	shot := func(theme string) *image.RGBA {
		_, tt, _ := terminalApp(t, theme, "window")
		return tt.Image()
	}
	plain := shot("navy")
	forest := shot("forest")
	if n := countColors(plain, 300, 120, 900, 600); n != 1 {
		t.Fatalf("the navy terminal area is not a flat page color: %d colors", n)
	}
	if n := countColors(forest, 300, 120, 900, 600); n < 40 {
		t.Fatalf("the forest terminal area shows only %d colors; the picture does not reach the terminal", n)
	}
}
