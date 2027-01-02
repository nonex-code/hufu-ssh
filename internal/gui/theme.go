package gui

import (
	_ "embed"
	"fmt"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// themePrefs is what the user chose in the appearance sheet. It is stored next
// to the window geometry in gui.json; the zero value means "system default".
//
// Theme is the single choice the gallery makes: one of the keys in themeSpecs
// (system, light, dark, paper, mint, navy, charcoal, forest, night). Appearance
// is kept in step with it (system / light / dark) for gui.json files written
// before the gallery existed and for the window's native chrome.
type themePrefs struct {
	Appearance string `json:"appearance,omitempty"` // system | light | dark, derived from Theme
	Theme      string `json:"theme,omitempty"`      // system | light | dark | paper | mint | navy | charcoal | forest | night
	Terminal   string `json:"terminal,omitempty"`   // window | catppuccin | tokyonight | onedark | solarized
	Language   string `json:"language,omitempty"`   // system | zh | en
}

// Appearance modes, in the order the segmented control showed them (the menu
// on the strip's quick switch still lists these three).
var appearanceKeys = []string{"system", "light", "dark"}
var appearanceLabels = []string{"跟随系统", "白", "黑"}

// Terminal palette presets: a light and a dark Ghostty theme. "window" names
// no Ghostty theme: the terminal follows the app theme instead (issue #38),
// painted from themeSpecs and, for a picture theme, transparent over the
// photograph.
type terminalPreset struct {
	Key, Label  string
	Light, Dark string
}

var terminalPresets = []terminalPreset{
	{"window", "跟随主题", "", ""},
	{"catppuccin", "Catppuccin", "Catppuccin Latte", "Catppuccin Mocha"},
	{"tokyonight", "Tokyo Night", "TokyoNight Day", "TokyoNight"},
	{"onedark", "One Dark", "Atom One Light", "Atom One Dark"},
	{"solarized", "Solarized", "iTerm2 Solarized Light", "iTerm2 Solarized Dark"},
}

// themePalette is every color a theme sets on ui.Theme. The six themes of
// issue #34 give all of them, so nothing is inherited from mygo's stock
// light/dark colors by accident; the original three keep the black-and-white
// pair appTheme has always drawn.
type themePalette struct {
	Background     ui.Color
	Surface        ui.Color
	SurfaceHover   ui.Color
	SurfacePressed ui.Color
	Border         ui.Color
	Text           ui.Color
	TextMuted      ui.Color
	Accent         ui.Color
	AccentHover    ui.Color
	AccentPressed  ui.Color
	AccentText     ui.Color
	Danger         ui.Color
	Warning        ui.Color
	Success        ui.Color
	Selection      ui.Color
	Focus          ui.Color
	Inverse        ui.Color
	InverseText    ui.Color
	Scrollbar      ui.Color
	// Scrim lies over the background picture; its alpha is what dims the
	// photograph until text on the page stays readable.
	Scrim ui.Color
}

// themeSpec is one entry of the theme table: the key stored in gui.json, the
// Chinese name and hint translated on display, whether it is a dark theme, the
// embedded picture it lays under the window ("" for none) and its palette.
type themeSpec struct {
	Key   string
	Label string // Chinese source string, translated by tr
	Hint  string // Chinese source string, translated by tr
	Dark  bool
	Image string // embedded picture key: "" | "forest" | "night"
	// Palette is zero for system, light and dark: those keep the built-in
	// black-and-white pair, which also follows the system when on "system".
	Palette themePalette
}

var themeSpecs = []themeSpec{
	{Key: "system", Label: "跟随系统", Hint: "跟随系统的浅色 / 深色"},
	{Key: "light", Label: "白", Hint: "固定浅色"},
	{Key: "dark", Label: "黑", Hint: "固定深色", Dark: true},

	// Two light themes without a picture: warm paper and cool mint.
	{Key: "paper", Label: "暖纸", Hint: "浅色", Palette: themePalette{
		Background:     ui.Hex("#f5efe3"),
		Surface:        ui.Hex("#fffaf0"),
		SurfaceHover:   ui.Hex("#f2e9d8"),
		SurfacePressed: ui.Hex("#e7dbc5"),
		Border:         ui.Hex("#dfd3bb"),
		Text:           ui.Hex("#2b241a"),
		TextMuted:      ui.Hex("#6f604c"),
		Accent:         ui.Hex("#8a4b1f"),
		AccentHover:    ui.Hex("#7a411a"),
		AccentPressed:  ui.Hex("#6a3715"),
		AccentText:     ui.Hex("#fff8ec"),
		Danger:         ui.Hex("#a4251d"),
		Warning:        ui.Hex("#8a5a00"),
		Success:        ui.Hex("#2f6f2c"),
		Selection:      ui.RGBA(138, 75, 31, 0.20),
		Focus:          ui.RGBA(138, 75, 31, 0.42),
		Inverse:        ui.Hex("#2b241a"),
		InverseText:    ui.Hex("#fbf5e9"),
		Scrollbar:      ui.RGBA(70, 55, 35, 0.26),
	}},
	{Key: "mint", Label: "薄荷", Hint: "浅色", Palette: themePalette{
		Background:     ui.Hex("#eaf4f1"),
		Surface:        ui.Hex("#ffffff"),
		SurfaceHover:   ui.Hex("#e0eeea"),
		SurfacePressed: ui.Hex("#cfe4df"),
		Border:         ui.Hex("#c9ddd8"),
		Text:           ui.Hex("#12312c"),
		TextMuted:      ui.Hex("#496962"),
		Accent:         ui.Hex("#0f766e"),
		AccentHover:    ui.Hex("#0c6560"),
		AccentPressed:  ui.Hex("#0a5550"),
		AccentText:     ui.Hex("#ffffff"),
		Danger:         ui.Hex("#b3261e"),
		Warning:        ui.Hex("#8a5a00"),
		Success:        ui.Hex("#1a7a45"),
		Selection:      ui.RGBA(15, 118, 110, 0.20),
		Focus:          ui.RGBA(15, 118, 110, 0.42),
		Inverse:        ui.Hex("#10322d"),
		InverseText:    ui.Hex("#eef7f4"),
		Scrollbar:      ui.RGBA(15, 60, 55, 0.24),
	}},

	// Two dark themes without a picture: ink navy and warm charcoal.
	{Key: "navy", Label: "墨蓝", Hint: "深色", Dark: true, Palette: themePalette{
		Background:     ui.Hex("#0d1526"),
		Surface:        ui.Hex("#16213a"),
		SurfaceHover:   ui.Hex("#1d2b49"),
		SurfacePressed: ui.Hex("#25365a"),
		Border:         ui.Hex("#2a3a5c"),
		Text:           ui.Hex("#e8eefb"),
		TextMuted:      ui.Hex("#9db0d2"),
		Accent:         ui.Hex("#7cb2ff"),
		AccentHover:    ui.Hex("#96c2ff"),
		AccentPressed:  ui.Hex("#6aa2f0"),
		AccentText:     ui.Hex("#071023"),
		Danger:         ui.Hex("#ff7b72"),
		Warning:        ui.Hex("#e3b341"),
		Success:        ui.Hex("#4cc38a"),
		Selection:      ui.RGBA(124, 178, 255, 0.28),
		Focus:          ui.RGBA(124, 178, 255, 0.52),
		Inverse:        ui.Hex("#e8eefb"),
		InverseText:    ui.Hex("#0d1526"),
		Scrollbar:      ui.RGBA(200, 220, 255, 0.24),
	}},
	{Key: "charcoal", Label: "暖炭", Hint: "深色", Dark: true, Palette: themePalette{
		Background:     ui.Hex("#14110f"),
		Surface:        ui.Hex("#201b16"),
		SurfaceHover:   ui.Hex("#2a231d"),
		SurfacePressed: ui.Hex("#352c24"),
		Border:         ui.Hex("#3c322a"),
		Text:           ui.Hex("#f2e9df"),
		TextMuted:      ui.Hex("#b9ab9a"),
		Accent:         ui.Hex("#e8a45c"),
		AccentHover:    ui.Hex("#f2b574"),
		AccentPressed:  ui.Hex("#d6924a"),
		AccentText:     ui.Hex("#1a140f"),
		Danger:         ui.Hex("#ff7b72"),
		Warning:        ui.Hex("#e6b450"),
		Success:        ui.Hex("#6fc47a"),
		Selection:      ui.RGBA(232, 164, 92, 0.28),
		Focus:          ui.RGBA(232, 164, 92, 0.52),
		Inverse:        ui.Hex("#f2e9df"),
		InverseText:    ui.Hex("#14110f"),
		Scrollbar:      ui.RGBA(240, 225, 200, 0.22),
	}},

	// Two themes with a background picture: the green tree (light, accent
	// taken from the leaves) and the night sky over the town (dark, accent
	// taken from the warm lamp light).
	{Key: "forest", Label: "树影", Hint: "浅色 · 背景图", Image: "forest", Palette: themePalette{
		Background:     ui.Hex("#eef4ea"),
		Surface:        ui.RGBA(255, 255, 255, 0.93),
		SurfaceHover:   ui.RGBA(244, 250, 241, 0.96),
		SurfacePressed: ui.RGBA(226, 240, 222, 0.97),
		Border:         ui.Hex("#cfe0c9"),
		Text:           ui.Hex("#12301f"),
		TextMuted:      ui.Hex("#41604f"),
		Accent:         ui.Hex("#1e7a4a"),
		AccentHover:    ui.Hex("#176540"),
		AccentPressed:  ui.Hex("#115234"),
		AccentText:     ui.Hex("#ffffff"),
		Danger:         ui.Hex("#b3261e"),
		Warning:        ui.Hex("#8a5a00"),
		Success:        ui.Hex("#1f7a45"),
		Selection:      ui.RGBA(30, 122, 74, 0.22),
		Focus:          ui.RGBA(30, 122, 74, 0.45),
		Inverse:        ui.Hex("#14301f"),
		InverseText:    ui.Hex("#f2f8f0"),
		Scrollbar:      ui.RGBA(20, 60, 35, 0.28),
		Scrim:          ui.RGBA(240, 247, 236, 0.70),
	}},
	{Key: "night", Label: "灯火", Hint: "深色 · 背景图", Dark: true, Image: "night", Palette: themePalette{
		Background:     ui.Hex("#0a1020"),
		Surface:        ui.RGBA(18, 26, 44, 0.90),
		SurfaceHover:   ui.RGBA(27, 38, 60, 0.93),
		SurfacePressed: ui.RGBA(36, 49, 76, 0.95),
		Border:         ui.RGBA(130, 160, 210, 0.34),
		Text:           ui.Hex("#eef2fb"),
		TextMuted:      ui.Hex("#a9b8d4"),
		Accent:         ui.Hex("#f4c26b"),
		AccentHover:    ui.Hex("#ffd58a"),
		AccentPressed:  ui.Hex("#e0ad57"),
		AccentText:     ui.Hex("#1a1305"),
		Danger:         ui.Hex("#ff8177"),
		Warning:        ui.Hex("#f0c060"),
		Success:        ui.Hex("#57c98e"),
		Selection:      ui.RGBA(244, 194, 107, 0.28),
		Focus:          ui.RGBA(244, 194, 107, 0.55),
		Inverse:        ui.Hex("#eef2fb"),
		InverseText:    ui.Hex("#0a1020"),
		Scrollbar:      ui.RGBA(230, 236, 255, 0.26),
		Scrim:          ui.RGBA(7, 11, 22, 0.66),
	}},
}

// themeSpecFor returns the spec for a key; an unknown key falls back to
// system, as normalized() does.
func themeSpecFor(key string) themeSpec {
	for _, s := range themeSpecs {
		if s.Key == key {
			return s
		}
	}
	return themeSpecs[0]
}

// appearance is the system/light/dark value the window's native chrome and
// gui.json's older field use for this theme.
func (s themeSpec) appearance() string {
	if s.Key == "system" {
		return "system"
	}
	if s.Dark {
		return "dark"
	}
	return "light"
}

func validTheme(key string) bool {
	for _, s := range themeSpecs {
		if s.Key == key {
			return true
		}
	}
	return false
}

func (p themePrefs) normalized() themePrefs {
	// gui.json from before the gallery has only Appearance: it selects one of
	// the first three themes.
	if p.Theme == "" {
		switch p.Appearance {
		case "light":
			p.Theme = "light"
		case "dark":
			p.Theme = "dark"
		default:
			p.Theme = "system"
		}
	}
	if !validTheme(p.Theme) {
		p.Theme = "system"
	}
	p.Appearance = themeSpecFor(p.Theme).appearance()
	if _, ok := terminalPresetFor(p.Terminal); !ok {
		p.Terminal = "window"
	}
	switch p.Language {
	case "zh", "en", "system":
	default:
		p.Language = "system"
	}
	return p
}

// source maps the stored appearance to mygo's theme source.
func (p themePrefs) source() string {
	return p.normalized().Appearance
}

func terminalPresetFor(key string) (terminalPreset, bool) {
	for _, t := range terminalPresets {
		if t.Key == key {
			return t, true
		}
	}
	return terminalPresets[0], false
}

func indexOf(list []string, want string) int {
	for i, v := range list {
		if v == want {
			return i
		}
	}
	return 0
}

// appTheme turns mygo's light/dark base into the app's own look: a tinted
// page, white cards, hairline borders, 10pt corners and Inter. Everything the
// widgets draw comes from here, so both the main window and the dialogs use it.
func appTheme(base *ui.Theme) *ui.Theme {
	return appThemeFor(base, "")
}

// appThemeFor is appTheme for a chosen theme. system, light and dark keep the
// original black-and-white pair (the accent is the text color, so primary
// buttons and focus rings are ink); the six new themes come from themeSpecs,
// each giving every color the widgets draw with.
func appThemeFor(base *ui.Theme, key string) *ui.Theme {
	spec := themeSpecFor(key)
	dark := base.Dark
	switch spec.Key {
	case "light":
		dark = false
	case "dark":
		dark = true
	}

	if spec.Palette == (themePalette{}) {
		// The original pair: black and white, following the system on
		// "system". Swap the base when the chosen side differs from the
		// system's, so Danger/Warning/Success match the side drawn.
		if dark != base.Dark {
			src := ui.LightTheme()
			if dark {
				src = ui.DarkTheme()
			}
			base = src
		}
		t := *base
		white := ui.Color{R: 255, G: 255, B: 255, A: 255}
		black := ui.Color{A: 255}
		if base.Dark {
			t.Background = ui.Hex("#0d0d0d")
			t.Surface = ui.Hex("#171717")
			t.SurfaceHover = ui.Hex("#1f1f1f")
			t.SurfacePressed = ui.Hex("#282828")
			t.Border = ui.Hex("#2c2c2c")
			t.Text = ui.Hex("#f2f2f2")
			t.TextMuted = ui.Hex("#a0a0a0")
			t.Accent = t.Text
			t.AccentHover = t.Text.Mix(black, 0.15)
			t.AccentPressed = t.Text.Mix(black, 0.30)
			t.AccentText = ui.Hex("#101010")
			t.Selection = t.Text.Alpha(0.22)
			t.Focus = t.Text.Alpha(0.40)
			t.Scrollbar = ui.RGBA(255, 255, 255, 0.24)
			t.Inverse = t.Text
			t.InverseText = t.Background
			t.Danger = ui.Hex("#ff7b72")
			t.Warning = ui.Hex("#e3b341")
			t.Success = ui.Hex("#4cc38a")
		} else {
			t.Background = ui.Hex("#f4f4f4")
			t.Surface = ui.Hex("#ffffff")
			t.SurfaceHover = ui.Hex("#efefef")
			t.SurfacePressed = ui.Hex("#e4e4e4")
			t.Border = ui.Hex("#e0e0e0")
			t.Text = ui.Hex("#111111")
			t.TextMuted = ui.Hex("#6b6b6b")
			t.Accent = t.Text
			t.AccentHover = t.Text.Mix(white, 0.18)
			t.AccentPressed = t.Text.Mix(white, 0.32)
			t.AccentText = white
			t.Selection = t.Text.Alpha(0.16)
			t.Focus = t.Text.Alpha(0.38)
			t.Scrollbar = ui.RGBA(0, 0, 0, 0.22)
			t.Inverse = ui.Hex("#1b1b1b")
			t.InverseText = ui.Hex("#f7f7f7")
			t.Danger = ui.Hex("#c62828")
			t.Warning = ui.Hex("#8a5a00")
			t.Success = ui.Hex("#2e7d32")
		}
		t.Radius = 10
		t.Spacing = 4
		t.FontSize = 13
		t.Font = uiFont
		t.ScrollbarWidth = 8
		t.FocusRingWidth = 2
		t.FocusRingOffset = 1
		return &t
	}

	t := *base
	p := spec.Palette
	t.Dark = spec.Dark
	t.Background = p.Background
	t.Surface = p.Surface
	t.SurfaceHover = p.SurfaceHover
	t.SurfacePressed = p.SurfacePressed
	t.Border = p.Border
	t.Text = p.Text
	t.TextMuted = p.TextMuted
	t.Accent = p.Accent
	t.AccentHover = p.AccentHover
	t.AccentPressed = p.AccentPressed
	t.AccentText = p.AccentText
	t.InactiveAccent = p.Accent
	t.Danger = p.Danger
	t.Warning = p.Warning
	t.Success = p.Success
	t.Selection = p.Selection
	t.Focus = p.Focus
	t.Inverse = p.Inverse
	t.InverseText = p.InverseText
	t.Scrollbar = p.Scrollbar
	t.Radius = 10
	t.Spacing = 4
	t.FontSize = 13
	t.Font = uiFont
	t.ScrollbarWidth = 8
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	return &t
}

// themePaletteOf is the palette a gallery card previews for a theme: the stock
// three resolve through appThemeFor on a light base (the system card previews
// the light side and draws the dark one beside it), and the six new ones are
// their own table entry.
func themePaletteOf(key string) themePalette {
	th := appThemeFor(ui.LightTheme(), key)
	return themePalette{
		Background:     th.Background,
		Surface:        th.Surface,
		SurfaceHover:   th.SurfaceHover,
		SurfacePressed: th.SurfacePressed,
		Border:         th.Border,
		Text:           th.Text,
		TextMuted:      th.TextMuted,
		Accent:         th.Accent,
		AccentText:     th.AccentText,
		Selection:      th.Selection,
		Focus:          th.Focus,
		Inverse:        th.Inverse,
		InverseText:    th.InverseText,
		Scrollbar:      th.Scrollbar,
		Scrim:          themeSpecFor(key).Palette.Scrim,
	}
}

// Background pictures for the two picture themes. The originals were 5.8 MB
// (3840x2742) and 1.5 MB (4080x2160); they are stored resized to 1600 px and
// 1920 px wide, JPEG quality 80, 362 KB and 180 KB together, and decoded once
// on the first frame that shows one (themeImage).
//
//go:embed assets/themes/green-tree.jpg
var bgGreenTree []byte

//go:embed assets/themes/night-lights.jpg
var bgNightLights []byte

// themeImage is one embedded picture, decoded at most once. ui.DecodeImage
// parses the JPEG into a bitmap; doing that every frame would cost tens of
// milliseconds a frame.
type themeImage struct {
	data []byte
	once sync.Once
	src  ui.ImageSource
	err  error
}

func (im *themeImage) source() ui.ImageSource {
	im.once.Do(func() { im.src, im.err = ui.DecodeImage(im.data) })
	if im.err != nil {
		return nil
	}
	return im.src
}

var themeImages = map[string]*themeImage{
	"forest": {data: bgGreenTree},
	"night":  {data: bgNightLights},
}

// themeBackground returns the decoded background picture of a theme, nil for
// a theme without one (or if the picture cannot be decoded, in which case the
// theme keeps its plain page color).
func themeBackground(key string) ui.ImageSource {
	im, ok := themeImages[themeSpecFor(key).Image]
	if !ok {
		return nil
	}
	return im.source()
}

// themeBackdrop lays the theme's picture under the window content: the image
// covers the window (cropped, not stretched) and a scrim of the theme's color
// dims it so the tab strip, cards and text on the page stay readable. Both
// layers are Absolute with ZIndex(-1): they sit above the page color and under
// every sibling, and IgnoreInput leaves clicks to the controls over them.
//
// The main window lays it — views.go — and a torn-out tab's window lays it too
// (detached.go). The pages live inside the main window, so a page root must not
// paint the plain page color over the whole area: that would cover these two
// layers and turn the window back into one flat color. Dialogs — the approval,
// unlock, connection form, group and host key sheets — keep the theme's plain
// colors: a photograph behind a form's labels and small print is harder to
// read.
func themeBackdrop(c *ui.Context, key string) bool {
	src := themeBackground(key)
	if src == nil {
		return false
	}
	ui.Image(c, src).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		Fit(ui.Cover).ZIndex(-1).IgnoreInput(true)
	ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		Background(themeSpecFor(key).Palette.Scrim).ZIndex(-1).IgnoreInput(true)
	return true
}

// cssColor writes a palette color as the #rrggbb CSS the help page and the web
// view background take: the colors are opaque, so the alpha is dropped.
func cssColor(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// shadow is the soft lift under cards and sheets.
func shadow(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(0, 0, 0, 0.45)
	}
	return ui.RGBA(16, 18, 27, 0.07)
}

// ensureFonts is called from every window's root view: the window may be
// created before the main view ran (a dialog, say).
func (a *App) applyTheme(c *ui.Context) *ui.Theme {
	ensureFonts()
	c.SetTheme(appThemeFor(c.Theme(), a.prefs.normalized().Theme))
	return c.Theme()
}

// terminalLook is what a terminal gets for a palette preset and an app theme:
// the light and dark terminal themes (mygo picks between them by the window's
// own light/dark side) and whether the terminal leaves its own background
// undrawn so what lies under the window shows through.
type terminalLook struct {
	Light, Dark *terminal.Theme
	Transparent bool
}

// terminalThemes resolves the chosen palette for an app theme (issue #38).
//
// A named terminal preset (catppuccin, tokyonight, onedark, solarized) always
// wins, whatever the app theme is. "window" follows the app theme: the
// terminal's page, ink, cursor and selection come from that theme's palette,
// so a warm paper, mint, ink navy, warm charcoal, forest or night window no
// longer gets a black or white terminal; the two picture themes (forest,
// night) also set Transparent so the photograph under the window reaches the
// terminal. system, light and dark keep the stock pair, which the window
// follows as well (ink on #f4f4f4 / #0d0d0d with the GitHub ANSI hues).
func terminalThemes(preset, theme string) terminalLook {
	if pr, _ := terminalPresetFor(preset); pr.Light != "" || pr.Dark != "" {
		return terminalLook{Light: ghosttyTheme(pr.Light), Dark: ghosttyTheme(pr.Dark)}
	}
	if spec := themeSpecFor(theme); spec.Palette != (themePalette{}) {
		th := terminalThemeFrom(spec.Palette, spec.Dark)
		return terminalLook{Light: th, Dark: th, Transparent: spec.Image != ""}
	}
	light, dark := plainTerminalThemes()
	return terminalLook{Light: light, Dark: dark}
}

// terminalPageColor is the page color a terminal of this theme sits on: the
// theme's background, or for a picture theme the scrim composited over it,
// which is what the transparent terminal effectively shows between the
// photograph's own pixels (and what the text under a block cursor takes).
func terminalPageColor(p themePalette) ui.Color {
	if p.Scrim.A > 0 {
		return p.Scrim.Over(p.Background)
	}
	return p.Background
}

// terminalThemeFrom paints a terminal theme from one app theme palette (issue
// #38): the page is the theme's background (for a picture theme the scrim
// composited over it), the ink its text, the cursor its accent and the
// selection its selection color. The 16 program colors keep the GitHub hues of
// the matching light/dark side, with the neutral slots (ANSI black and white,
// plain and bright) taken from the theme so a program's black or white text
// never vanishes into the page.
func terminalThemeFrom(p themePalette, dark bool) *terminal.Theme {
	bg := terminalPageColor(p)
	th := &terminal.Theme{
		Foreground:    p.Text,
		Background:    bg,
		Cursor:        p.Accent,
		CursorText:    bg,
		Selection:     p.Selection,
		SelectionText: p.Text,
		Palette:       plainTerminalPalette(dark),
	}
	if dark {
		// On a dark page black has to lift off it, and white can be the
		// theme's own ink.
		th.Palette[0] = bg.Mix(p.Text, 0.30)
		th.Palette[8] = bg.Mix(p.Text, 0.46)
		th.Palette[7] = p.TextMuted
		th.Palette[15] = p.Text
	} else {
		// On a light page black is the theme's ink and white sinks toward
		// the page instead of glaring.
		th.Palette[0] = p.Text
		th.Palette[8] = p.TextMuted
		th.Palette[7] = p.TextMuted.Mix(bg, 0.30)
		th.Palette[15] = p.TextMuted.Mix(bg, 0.45)
	}
	return th
}

// plainTerminalThemes is the pair the original three themes use: ink on the
// window's page, with the GitHub palettes' hues, which are readable on both.
func plainTerminalThemes() (*terminal.Theme, *terminal.Theme) {
	light := &terminal.Theme{
		Foreground:    ui.Hex("#1b1b1b"),
		Background:    ui.Hex("#f4f4f4"),
		Cursor:        ui.Hex("#111111"),
		CursorText:    ui.Hex("#f4f4f4"),
		Selection:     ui.RGBA(17, 17, 17, 0.16),
		SelectionText: ui.Hex("#111111"),
		Palette:       plainTerminalPalette(false),
	}
	dark := &terminal.Theme{
		Foreground:    ui.Hex("#e6e6e6"),
		Background:    ui.Hex("#0d0d0d"),
		Cursor:        ui.Hex("#f2f2f2"),
		CursorText:    ui.Hex("#0d0d0d"),
		Selection:     ui.RGBA(242, 242, 242, 0.20),
		SelectionText: ui.Hex("#f2f2f2"),
		Palette:       plainTerminalPalette(true),
	}
	return light, dark
}

// plainTerminalPalette is the 16 program colors for a light or a dark page:
// GitHub's hues, readable on both.
func plainTerminalPalette(dark bool) [16]ui.Color {
	if dark {
		return [16]ui.Color{
			ui.Hex("#4b515a"), ui.Hex("#ff7b72"), ui.Hex("#3fb950"), ui.Hex("#d29922"),
			ui.Hex("#58a6ff"), ui.Hex("#bc8cff"), ui.Hex("#39c5cf"), ui.Hex("#b1bac4"),
			ui.Hex("#6e7681"), ui.Hex("#ffa198"), ui.Hex("#56d364"), ui.Hex("#e3b341"),
			ui.Hex("#79c0ff"), ui.Hex("#d2a8ff"), ui.Hex("#56d4dd"), ui.Hex("#f0f6fc"),
		}
	}
	return [16]ui.Color{
		ui.Hex("#24292f"), ui.Hex("#cf222e"), ui.Hex("#116329"), ui.Hex("#7d4e00"),
		ui.Hex("#0969da"), ui.Hex("#8250df"), ui.Hex("#1b7c83"), ui.Hex("#6e7781"),
		ui.Hex("#57606a"), ui.Hex("#a40e26"), ui.Hex("#1a7f37"), ui.Hex("#8a5a00"),
		ui.Hex("#218bff"), ui.Hex("#a475f9"), ui.Hex("#3192aa"), ui.Hex("#8c959f"),
	}
}

var ghosttyThemes sync.Map // name -> *terminal.Theme

func ghosttyTheme(name string) *terminal.Theme {
	if name == "" {
		return nil
	}
	if v, ok := ghosttyThemes.Load(name); ok {
		return v.(*terminal.Theme)
	}
	th, err := terminal.GhosttyTheme(name)
	if err != nil || th == nil {
		return nil
	}
	ghosttyThemes.Store(name, th)
	return th
}
