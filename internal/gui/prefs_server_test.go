package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// appearanceOfThemeKey is the light/dark/system side of a theme key, the way
// the fake server (sessionclient_test.go) answers settings_get with it.
func appearanceOfThemeKey(key string) string {
	if key == "" {
		return ""
	}
	return themeSpecFor(key).appearance()
}

// prefsTestApp is readyApp attached to a fake mux server: the window's
// appearance preferences live on the server now (settings_get / settings_set),
// so a test that changes one needs a connection whose device holds admin.
func prefsTestApp(t *testing.T, hosts ...proto.HostInfo) (*App, *fakeSessionMux, *serverClient) {
	t.Helper()
	f := startFakeSessionMux(t)
	a := readyApp(hosts...)
	a.opts.Endpoint = f.ep
	rc := attachTestServer(t, a, f.ep)
	return a, f, rc
}

// TestPrefsComeFromTheServer: the window's preferences are the mirror of the
// server's snapshot — settings_get names them and the window applies them
// (theme, terminal palette, language) instead of reading its local gui.json.
func TestPrefsComeFromTheServer(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	f := startFakeSessionMux(t)
	f.settings = map[string]string{"theme": "navy", "terminal_theme": "tokyonight", "language": "en"}
	a := readyApp(demoHosts...)
	a.opts.Endpoint = f.ep
	rc := attachTestServer(t, a, f.ep)

	// A headless window is not synced behind the test's back ...
	if _, ok := f.callFor("settings_get"); ok {
		t.Fatal("a headless window read the preferences by itself")
	}
	// ... the sync is the one explicit read.
	if err := a.syncPrefsFromServer(rc); err != nil {
		t.Fatalf("syncPrefsFromServer: %v", err)
	}
	if _, ok := f.callFor("settings_get"); !ok {
		t.Fatal("syncPrefsFromServer did not read settings_get")
	}
	p := a.prefs
	if p.Theme != "navy" || p.Appearance != "dark" || p.Terminal != "tokyonight" || p.Language != "en" {
		t.Fatalf("a.prefs after the sync = %+v, want navy / dark / tokyonight / en", p)
	}
	if currentLanguage() != "en" {
		t.Fatalf("language = %q, want en (the server's)", currentLanguage())
	}
}

// TestPreferenceChangeWritesToTheServer: changing a theme, the terminal
// palette or the language writes settings_set (with confirm and dry_run=false:
// it is a plan-first write) and then re-reads settings_get — the mirror is the
// server's answer, never a local guess.
func TestPreferenceChangeWritesToTheServer(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a, f, _ := prefsTestApp(t, demoHosts...)

	a.setTheme("mint")
	c, ok := f.callFor("settings_set")
	if !ok {
		t.Fatal("changing the theme did not call settings_set")
	}
	if c.Args["theme"] != "mint" || c.Args["terminal_theme"] != "window" || c.Args["language"] != "zh" {
		t.Fatalf("settings_set args = %v", c.Args)
	}
	if c.Args["confirm"] != true || c.Args["dry_run"] != false {
		t.Fatalf("settings_set must be a confirmed write: %v", c.Args)
	}
	if a.prefs.Theme != "mint" || a.prefs.Appearance != "light" {
		t.Fatalf("a.prefs after the save = %+v, want mint / light", a.prefs)
	}
	// The mirror came back from the server: the fake stored what was sent.
	if f.settings["theme"] != "mint" {
		t.Fatalf("the fake server holds %v", f.settings)
	}
	// A second change (the terminal palette) goes through the same path.
	a.setTerminalTheme("onedark")
	if c, _ := f.callFor("settings_set"); c.Args["terminal_theme"] != "onedark" {
		t.Fatalf("settings_set args after the palette change = %v", c.Args)
	}
	if a.prefs.Terminal != "onedark" {
		t.Fatalf("a.prefs.Terminal = %q, want onedark", a.prefs.Terminal)
	}
	// The language page writes it too and the interface follows.
	a.settingsTab = "language"
	tt := ui.NewTester(a.settingsView, 840, 600)
	if err := tt.Click("English"); err != nil {
		t.Fatalf("click English: %v", err)
	}
	if c, _ := f.callFor("settings_set"); c.Args["language"] != "en" {
		t.Fatalf("settings_set args after the language change = %v", c.Args)
	}
	if a.prefs.Language != "en" || currentLanguage() != "en" {
		t.Fatalf("language after the click = %q / %q, want en", a.prefs.Language, currentLanguage())
	}
}

// TestPrefsReadOnlyWithoutAdmin: settings_set is an admin operation. A device
// that was not granted admin reads the server's preferences and sees them
// read-only, with the reason on the page.
func TestPrefsReadOnlyWithoutAdmin(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	f := startFakeSessionMux(t)
	f.caps = []string{"read", "exec", "session", "forward", "approve", "audit"}
	f.settings = map[string]string{"theme": "forest", "terminal_theme": "window", "language": "zh"}
	a := readyApp(demoHosts...)
	a.opts.Endpoint = f.ep
	rc := attachTestServer(t, a, f.ep)

	// Reading works: settings_get is a human read.
	if err := a.syncPrefsFromServer(rc); err != nil {
		t.Fatalf("syncPrefsFromServer: %v", err)
	}
	if a.prefs.Theme != "forest" {
		t.Fatalf("a.prefs after the sync = %+v, want forest", a.prefs)
	}
	if a.prefsEditable() {
		t.Fatal("a device without admin must not be able to change the preferences")
	}
	a.setTheme("navy")
	if _, ok := f.callFor("settings_set"); ok {
		t.Fatal("a device without admin sent settings_set")
	}
	if a.prefs.Theme != "forest" {
		t.Fatalf("the theme changed to %q on a read-only device", a.prefs.Theme)
	}
	if a.prefsMsg != tr("本设备未授予 admin 权能：偏好只读") {
		t.Fatalf("prefsMsg = %q, want the admin note", a.prefsMsg)
	}
	for _, tab := range []string{"appearance", "language", "terminal"} {
		a.settingsTab = tab
		tt := ui.NewTester(a.settingsView, 840, 600)
		if !tt.HasText(tr("本设备未授予 admin 权能：偏好只读")) {
			t.Fatalf("the %s page does not say the preferences are read-only: %v", tab, tt.Texts())
		}
	}
	// A click on a theme card changes nothing either.
	a.settingsTab = "appearance"
	tt := ui.NewTester(a.settingsView, 900, 900)
	if err := tt.Click("墨蓝"); err != nil {
		t.Fatalf("click 墨蓝: %v", err)
	}
	if a.prefs.Theme != "forest" {
		t.Fatalf("a read-only gallery click changed the theme to %q", a.prefs.Theme)
	}
	if _, ok := f.callFor("settings_set"); ok {
		t.Fatal("a read-only gallery click sent settings_set")
	}
}

// TestPrefsReadOnlyWithoutConnection: a window with no live connection has no
// one to write the preference to, so it is read-only too and says so.
func TestPrefsReadOnlyWithoutConnection(t *testing.T) {
	t.Cleanup(func() { setLanguage("zh") })
	a := readyApp(demoHosts...)
	before := a.prefs
	a.setTheme("navy")
	if a.prefs != before {
		t.Fatalf("a window with no server changed its preferences: %+v, was %+v", a.prefs, before)
	}
	if a.prefsMsg != "服务端未连接：偏好只读（连上后、本设备有 admin 权能时可改）" {
		t.Fatalf("prefsMsg = %q, want the not-connected note", a.prefsMsg)
	}
	a.settingsTab = "appearance"
	tt := ui.NewTester(a.settingsView, 840, 600)
	if !tt.HasText("服务端未连接：偏好只读（连上后、本设备有 admin 权能时可改）") {
		t.Fatalf("the appearance page does not say the preferences are read-only: %v", tt.Texts())
	}
}

// TestLocalGuiJsonKeepsOnlyGeometry: the window's gui.json keeps what belongs
// to this machine (geometry, recent connections, updates, the monitor panel),
// and leaves the preference keys alone — they are the server's, and on this
// machine's own server they live in the very same file.
func TestLocalGuiJsonKeepsOnlyGeometry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	// The server's settings_set wrote these keys into the same file.
	seed := `{
  "width": 900,
  "height": 600,
  "x": 10,
  "y": 20,
  "maximized": false,
  "appearance": "dark",
  "theme": "navy",
  "terminal_theme": "onedark",
  "language": "en"
}`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	// The window's own preferences say something else: its write must not
	// stamp them into the file.
	a.prefs = themePrefs{Theme: "mint", Terminal: "catppuccin", Language: "zh"}
	st := a.geometryState(loadWindowState(path), 1280, 820, 100, 120, true)
	if err := saveWindowState(path, st); err != nil {
		t.Fatal(err)
	}
	got := loadWindowState(path)
	if got.Width != 1280 || got.Height != 820 || got.X != 100 || got.Y != 120 || !got.Maximized {
		t.Fatalf("geometry = %+v, want the new window", got)
	}
	p := got.themePrefs()
	if p.Theme != "navy" || p.Appearance != "dark" || p.Terminal != "onedark" || p.Language != "en" {
		t.Fatalf("the window overwrote the server's preference keys: %+v", p)
	}
}
