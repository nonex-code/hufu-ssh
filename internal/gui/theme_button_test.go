package gui

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// themeMenuWant is the menu the strip's theme button opens (#39): the three
// plain appearances under 基础, the six gallery themes under 主题, and the way
// into the settings' appearance page at the bottom.
var themeMenuWant = []string{
	"基础", "跟随系统", "白", "黑",
	"-",
	"主题", "暖纸", "薄荷", "墨蓝", "暖炭", "树影", "灯火",
	"-",
	"更多主题设置…",
}

// themeButtonWant is the label (and tooltip) of the strip's theme button for
// a theme: it names the theme in effect.
func themeButtonWant(key string) string {
	return "主题：" + themeSpecFor(key).Label + "（点击切换）"
}

// imageHasColor reports whether img has a pixel of want within tol per
// channel: the menu's swatches are drawn in the theme's own colors.
func imageHasColor(img image.Image, want ui.Color, tol uint8) bool {
	close := func(a, b uint8) bool {
		if a > b {
			a, b = b, a
		}
		return b-a <= tol
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			if close(uint8(r>>8), want.R) && close(uint8(g>>8), want.G) && close(uint8(bl>>8), want.B) {
				return true
			}
		}
	}
	return false
}

// openThemeMenu clicks the strip's theme button and returns the labels of the
// menu it opens.
func openThemeMenu(t *testing.T, tt *ui.Tester) []string {
	t.Helper()
	if err := tt.Click(themeLabel(t, tt)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	menu := tt.Menu()
	if len(menu) == 0 {
		t.Fatalf("clicking the theme button opened no menu: %v", tt.Texts())
	}
	return menu
}

// TestThemeButtonMenuListsEveryTheme is issue #39: one click on the strip's
// theme button lists the three base appearances and all six gallery themes,
// the current one checked, each with a swatch of its colors, and a way into
// the appearance settings.
func TestThemeButtonMenuListsEveryTheme(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if got := themeLabel(t, tt); got != themeButtonWant("system") {
		t.Fatalf("theme button label = %q, want %q", got, themeButtonWant("system"))
	}
	menu := openThemeMenu(t, tt)
	if got := strings.Join(menu, "|"); got != strings.Join(themeMenuWant, "|") {
		t.Fatalf("menu = %v\nwant  %v", menu, themeMenuWant)
	}
	// The nine themes: the three base appearances and the six of #34.
	for _, spec := range themeSpecs {
		if !containsString(menu, spec.Label) {
			t.Fatalf("menu is missing the theme %q: %v", spec.Label, menu)
		}
		info, ok := tt.AccessByRole(ui.RoleMenuItemRadio, spec.Label)
		if !ok {
			t.Fatalf("the menu item %q is not a radio item", spec.Label)
		}
		if want := spec.Key == "system"; info.Checked != want {
			t.Fatalf("%s: Checked = %v, want %v", spec.Label, info.Checked, want)
		}
	}
	// The group headers are headers: shown, not choosable.
	for _, header := range []string{"基础", "主题"} {
		info, ok := tt.AccessByRole(ui.RoleMenuItem, header)
		if !ok || !info.Disabled {
			t.Fatalf("the group header %q = %+v, want a disabled item", header, info)
		}
	}
	// Each theme carries a swatch of its page and accent colors, so the navy
	// page color and accent show in the menu before it is chosen.
	img := tt.Image()
	if !imageHasColor(img, themePaletteOf("navy").Background, 2) {
		t.Fatalf("no swatch in the navy page color %+v in the open menu", themePaletteOf("navy").Background)
	}
	if !imageHasColor(img, themePaletteOf("mint").Accent, 2) {
		t.Fatalf("no swatch in the mint accent color %+v in the open menu", themePaletteOf("mint").Accent)
	}
	// The button says the menu shows, for assistive technology.
	if info, ok := tt.AccessByRole(ui.RoleMenuButton, themeButtonWant("system")); !ok || !info.Expanded {
		t.Fatalf("the theme button = %+v, want expanded while its menu shows", info)
	}
}

// TestThemeButtonMenuAppliesEveryTheme: choosing an item applies that theme at
// once, its light/dark side with it, and the button's label follows. The
// preference is the server's now (settings_get / settings_set), so the window
// is attached to a fake server: the click really goes through settings_set.
func TestThemeButtonMenuAppliesEveryTheme(t *testing.T) {
	a, _, _ := prefsTestApp(t, demoHosts...)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, spec := range themeSpecs {
		openThemeMenu(t, tt)
		if err := tt.ChooseMenuItem(spec.Label); err != nil {
			t.Fatalf("choosing %q: %v", spec.Label, err)
		}
		tt.Frame()
		if p := a.prefs.normalized(); p.Theme != spec.Key || p.Appearance != spec.appearance() {
			t.Fatalf("after choosing %q: prefs = %+v", spec.Label, p)
		}
		if got := themeLabel(t, tt); got != themeButtonWant(spec.Key) {
			t.Fatalf("after choosing %q: label = %q, want %q", spec.Label, got, themeButtonWant(spec.Key))
		}
		if len(tt.Menu()) != 0 {
			t.Fatalf("after choosing %q the menu is still open: %v", spec.Label, tt.Menu())
		}
	}
}

// TestThemeButtonMenuNavyDraws: choosing 墨蓝 sets the theme and paints the
// window in its palette, as the brief of #39 asks.
func TestThemeButtonMenuNavyDraws(t *testing.T) {
	a, _, _ := prefsTestApp(t, demoHosts...)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	openThemeMenu(t, tt)
	if err := tt.ChooseMenuItem("墨蓝"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Theme != "navy" || a.prefs.Appearance != "dark" {
		t.Fatalf("prefs = %+v", a.prefs)
	}
	th := appThemeFor(ui.LightTheme(), a.prefs.normalized().Theme)
	page := themePaletteOf("navy").Background
	if !th.Dark || th.Background != page {
		t.Fatalf("resolved theme: dark = %v, background = %+v, want true and %+v", th.Dark, th.Background, page)
	}
	// The empty page at the bottom of the window is the navy background.
	img := tt.Image()
	b := img.Bounds()
	got := img.RGBAAt(b.Max.X/2, b.Max.Y-4)
	if got.R != page.R || got.G != page.G || got.B != page.B {
		t.Fatalf("page pixel = %+v, want %+v", got, page)
	}
}

// TestThemeButtonRightClickOpensSameMenu: the secondary button opens the same
// menu, without changing the theme by itself.
func TestThemeButtonRightClickOpensSameMenu(t *testing.T) {
	a, _, _ := prefsTestApp(t, demoHosts...)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.RightClick(themeLabel(t, tt)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := strings.Join(tt.Menu(), "|"); got != strings.Join(themeMenuWant, "|") {
		t.Fatalf("right-click menu = %v\nwant  %v", tt.Menu(), themeMenuWant)
	}
	if a.prefs.normalized().Theme != "system" {
		t.Fatalf("a right click changed the theme to %q", a.prefs.Theme)
	}
	if err := tt.ChooseMenuItem("暖纸"); err != nil {
		t.Fatalf("choosing from the right-click menu: %v", err)
	}
	tt.Frame()
	if a.prefs.Theme != "paper" || a.prefs.Appearance != "light" {
		t.Fatalf("prefs after choosing 暖纸 = %+v", a.prefs)
	}
}

// TestThemeButtonMoreSettings: the last item of the menu takes the settings
// window to its appearance page.
func TestThemeButtonMoreSettings(t *testing.T) {
	a := readyApp(demoHosts...)
	a.settingsTab = "terminal"
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	menu := openThemeMenu(t, tt)
	if menu[len(menu)-1] != "更多主题设置…" {
		t.Fatalf("the menu does not end with the settings item: %v", menu)
	}
	if err := tt.ChooseMenuItem("更多主题设置…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsTab != "appearance" {
		t.Fatalf("settingsTab = %q, want appearance", a.settingsTab)
	}
}

// TestThemeButtonMenuInEnglish: the menu and its swatches translate, with no
// Chinese left in the English interface.
func TestThemeButtonMenuInEnglish(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a, _, _ := prefsTestApp(t, demoHosts...)
	a.prefs.Language = "en"
	a.savePrefs()
	setLanguage("en")
	// The server's own name is user data (the embedded one is born 本机内嵌,
	// which the picker shows as it is): give it an English name so this test
	// keeps checking the window's own wording, not the server's name.
	for i := range a.servers {
		a.servers[i].Name = "Embedded"
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	label := "Theme: Follow system (click to switch)"
	if !tt.HasText(label) {
		t.Fatalf("no English theme button %q in %v", label, tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := []string{
		"Basic", "Follow system", "Light", "Dark",
		"-",
		"Theme", "Warm Paper", "Mint", "Ink Navy", "Warm Charcoal", "Forest", "Night Lights",
		"-",
		"More theme settings…",
	}
	menu := tt.Menu()
	if got := strings.Join(menu, "|"); got != strings.Join(want, "|") {
		t.Fatalf("English menu = %v\nwant           %v", menu, want)
	}
	for _, item := range menu {
		if containsHan(item) {
			t.Fatalf("Chinese leaked into the English menu: %q", item)
		}
	}
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Fatalf("Chinese leaked into the English window: %q", text)
		}
	}
	if err := tt.ChooseMenuItem("Ink Navy"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Theme != "navy" {
		t.Fatalf("theme = %q, want navy", a.prefs.Theme)
	}
	if !tt.HasText("Theme: Ink Navy (click to switch)") {
		t.Fatalf("the English label did not follow the theme: %v", tt.Texts())
	}
}
