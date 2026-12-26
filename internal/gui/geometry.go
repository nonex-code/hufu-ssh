package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// recentConn is one entry of the home page's connection history.
type recentConn struct {
	Alias string    `json:"alias"`
	At    time.Time `json:"at"`
}

// windowState is what the app remembers about its window between runs. It holds
// no secrets, so it lives next to the vault in plain text.
type windowState struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Maximized bool `json:"maximized"`

	// Appearance choices. Empty means the default: follow the system, black
	// or white, terminal follows the window. Theme is the gallery's choice
	// (issue #34); Appearance stays for files written before it existed.
	Appearance    string `json:"appearance,omitempty"`
	Theme         string `json:"theme,omitempty"`
	TerminalTheme string `json:"terminal_theme,omitempty"`
	Language      string `json:"language,omitempty"`

	// Recent is the home page's connection history, newest first.
	Recent []recentConn `json:"recent,omitempty"`

	// Update preferences and the time of the last successful check. A nil
	// AutoCheckUpdate means the default: check on start.
	AutoCheckUpdate   *bool     `json:"auto_check_update,omitempty"`
	AutoInstallUpdate bool      `json:"auto_install_update,omitempty"`
	LastUpdateCheck   time.Time `json:"last_update_check,omitempty"`

	// Monitor panel choices: the range bar and the folded card groups.
	MonitorRange     string          `json:"monitor_range,omitempty"`
	MonitorCollapsed map[string]bool `json:"monitor_collapsed,omitempty"`
}

func (st windowState) autoCheckUpdates() bool {
	return st.AutoCheckUpdate == nil || *st.AutoCheckUpdate
}

func (st windowState) themePrefs() themePrefs {
	return themePrefs{
		Appearance: st.Appearance,
		Theme:      st.Theme,
		Terminal:   st.TerminalTheme,
		Language:   st.Language,
	}.normalized()
}

func (st *windowState) setThemePrefs(p themePrefs) {
	st.Appearance = p.Appearance
	st.Theme = p.Theme
	st.TerminalTheme = p.Terminal
	st.Language = p.Language
}

const (
	defaultWidth  = 1200
	defaultHeight = 760
	minWidth      = 780
	minHeight     = 520
)

func statePath(vaultPath string) string {
	return filepath.Join(filepath.Dir(vaultPath), "gui.json")
}

// validPosition reports whether a saved window corner is usable. Windows
// reports a minimized window at (-32000, -32000), and that is what gets saved
// when the window is closed from the taskbar while minimized; restoring it
// would put the window off screen, where it looks like the app never started.
func validPosition(x, y int) bool {
	const limit = 30000
	return x > -limit && x < limit && y > -limit && y < limit
}

// restorePosition keeps a remembered window reachable: (0, 0) means "center",
// and a corner no display covers (a monitor was unplugged) is centered too,
// instead of leaving the window off screen.
func restorePosition(x, y int, displays []mygo.Display) (int, int) {
	if x == 0 && y == 0 {
		return 0, 0
	}
	for _, d := range displays {
		b := d.Bounds
		if b.Width > 0 && b.Height > 0 &&
			x >= b.X && x < b.X+b.Width && y >= b.Y && y < b.Y+b.Height {
			return x, y
		}
	}
	return 0, 0
}

func loadWindowState(path string) windowState {
	st := windowState{Width: defaultWidth, Height: defaultHeight}

	data, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	var saved windowState
	if json.Unmarshal(data, &saved) != nil {
		return st
	}
	if saved.Width >= minWidth && saved.Width <= 8000 {
		st.Width = saved.Width
	}
	if saved.Height >= minHeight && saved.Height <= 8000 {
		st.Height = saved.Height
	}
	st.X, st.Y = saved.X, saved.Y
	if !validPosition(st.X, st.Y) {
		// Center it instead of reopening off screen.
		st.X, st.Y = 0, 0
	}
	st.Maximized = saved.Maximized
	st.Appearance = saved.Appearance
	st.Theme = saved.Theme
	st.TerminalTheme = saved.TerminalTheme
	st.Language = saved.Language
	st.Recent = saved.Recent
	st.AutoCheckUpdate = saved.AutoCheckUpdate
	st.AutoInstallUpdate = saved.AutoInstallUpdate
	st.LastUpdateCheck = saved.LastUpdateCheck
	st.MonitorRange = saved.MonitorRange
	st.MonitorCollapsed = saved.MonitorCollapsed
	return st
}

func saveWindowState(path string, st windowState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
