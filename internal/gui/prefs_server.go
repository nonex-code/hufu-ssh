package gui

// The window's appearance preferences (theme, terminal palette, language) live
// on the server: settings_get reads them, settings_set writes them (admin),
// and a.prefs is the window's local mirror of that one snapshot.
//
// Until this moved, the window read and wrote its own ~/.hufu-ssh/gui.json and
// the server's settings_get/settings_set read and wrote the same three keys of
// the server machine's gui.json — two stores for one choice. Now gui.json on
// this machine keeps only what belongs to this machine (the window geometry
// and the other window-local keys); the three preference keys belong to the
// server's settings ops, and a local server shares the very same file, which
// is why the window's own writes leave them untouched (app.go saveGeometry).
//
// A device without admin — or a window with no connection at all — cannot
// change the preferences: the pages show them read-only and say why.

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/egoist/mygo"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// prefsPayload is the shape settings_get answers with (the whitelist of the
// three preference keys in internal/opstools/prefs.go).
type prefsPayload struct {
	OK            bool   `json:"ok"`
	Theme         string `json:"theme"`
	Appearance    string `json:"appearance"`
	TerminalTheme string `json:"terminal_theme"`
	Language      string `json:"language"`
}

// set reports whether the answer carried any preference at all: a server that
// does not know the op (an older one) answers an empty document, and then the
// window keeps what it has instead of resetting itself to the defaults.
func (p prefsPayload) set() bool {
	return p.Theme != "" || p.Appearance != "" || p.TerminalTheme != "" || p.Language != ""
}

// prefs is the answer as the window's own preference set (the theme name wins
// over the older appearance field, as it does everywhere else).
func (p prefsPayload) prefs() themePrefs {
	theme := p.Theme
	if theme == "" {
		theme = p.Appearance
	}
	return themePrefs{
		Appearance: p.Appearance,
		Theme:      theme,
		Terminal:   p.TerminalTheme,
		Language:   p.Language,
	}.normalized()
}

// prefsReadOnlyNote says why the appearance preferences cannot be changed
// here, or "" when this device may change them (connected, admin).
func (a *App) prefsReadOnlyNote() string {
	if a.client() == nil {
		return tr("服务端未连接：偏好只读（连上后、本设备有 admin 权能时可改）")
	}
	if !a.hasCap(capAdmin) {
		return tr("本设备未授予 admin 权能：偏好只读")
	}
	return ""
}

// prefsEditable reports whether the appearance preferences may be changed from
// this window: the server's settings_set is an admin operation.
func (a *App) prefsEditable() bool { return a.prefsReadOnlyNote() == "" }

// fetchPrefs reads the current server's appearance preferences (settings_get).
// ok is false when the answer held no preference (an older server): nothing is
// applied then.
func (a *App) fetchPrefs(rc *serverClient) (prefs themePrefs, ok bool, err error) {
	if rc == nil {
		return themePrefs{}, false, errNotReady()
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: "settings_get", Args: json.RawMessage(`{}`)})
	if err != nil {
		return themePrefs{}, false, err
	}
	if resp.Error != nil {
		return themePrefs{}, false, errors.New(resp.Error.Message)
	}
	var p prefsPayload
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &p); err != nil {
			return themePrefs{}, false, err
		}
	}
	if !p.set() {
		return themePrefs{}, false, nil
	}
	return p.prefs(), true, nil
}

// syncPrefsFromServer pulls the server's preferences into a.prefs and puts
// them into effect: the mirror is refreshed from the one source. It runs off
// the main thread and lands the answer on it.
func (a *App) syncPrefsFromServer(rc *serverClient) error {
	p, ok, err := a.fetchPrefs(rc)
	if err != nil || !ok {
		return err
	}
	a.onMain(func() {
		a.prefs = p
		a.prefsMsg = ""
		a.applyPrefs()
	})
	return nil
}

// maybeSyncPrefs starts one background read of the server's preferences when
// the connection in front changed since the last read. The frame calls it
// (app.go snapshot), so the first frame after ready, a switch to another
// server and a new connection all pick that server's preferences up without
// every page knowing. A headless window has nothing to repaint and is left
// alone; a test calls syncPrefsFromServer itself.
func (a *App) maybeSyncPrefs() {
	if a.window() == nil {
		return
	}
	rc := a.client()
	if rc == nil {
		return
	}
	a.mu.Lock()
	if a.prefsSyncedRC == rc {
		a.mu.Unlock()
		return
	}
	a.prefsSyncedRC = rc
	a.mu.Unlock()
	go func() {
		if err := a.syncPrefsFromServer(rc); err != nil {
			// One try per connection: an older server has no settings_get, and
			// asking on every frame would only flood it.
			log.Printf("hufu-ssh: read the server's preferences: %v", err)
		}
	}()
}

// pushPrefs writes the three preference keys to the server (settings_set,
// admin). The edit is the whole choice — the three keys the server's whitelist
// covers — so the server's answer is the one stored state.
func (a *App) pushPrefs(rc *serverClient, p themePrefs) error {
	if rc == nil {
		return errNotReady()
	}
	args, err := json.Marshal(map[string]any{
		"theme":          p.Theme,
		"terminal_theme": p.Terminal,
		"language":       p.Language,
		"confirm":        true,
		"dry_run":        false,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: "settings_set", Args: args})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Message)
	}
	return nil
}

// savePrefsAs sends the preference set p to the server, then re-reads it
// (settings_get) and puts the server's answer into effect — the mirror is the
// server's snapshot, never a local guess. Without a connection or without
// admin nothing is sent: the change does not happen and prefsMsg says why.
// Main thread only.
func (a *App) savePrefsAs(p themePrefs) bool {
	p = p.normalized()
	if note := a.prefsReadOnlyNote(); note != "" {
		a.prefsMsg = note
		a.invalidateSettings()
		return false
	}
	rc := a.client()
	if err := a.pushPrefs(rc, p); err != nil {
		a.prefsMsg = tr("保存失败：") + err.Error()
		a.invalidateSettings()
		return false
	}
	got, ok, err := a.fetchPrefs(rc)
	if err != nil {
		a.prefsMsg = tr("保存失败：") + err.Error()
		a.invalidateSettings()
		return false
	}
	if ok {
		a.prefs = got
	} else {
		a.prefs = p
	}
	a.prefsMsg = ""
	a.applyPrefs()
	return true
}

// applyPrefs puts a.prefs into effect and repaints every window. It writes
// nothing: the persistence is the server's (savePrefsAs). Main thread only.
func (a *App) applyPrefs() {
	a.prefs = a.prefs.normalized()
	setLanguage(a.prefs.Language)
	if a.window() != nil {
		mygo.Theme.SetSource(mygo.ThemeSource(a.prefs.source()))
	}
	// The terminal follows both the app theme and the terminal palette
	// (issue #38): a live terminal repaints on either change.
	a.refreshTerminalThemes()
	a.invalidate()
	a.invalidateSettings()
	a.invalidatePage(pageServers)
	a.invalidatePage(pageActivity)
	a.invalidatePage(pageOps)
	a.invalidatePage(pageCompleter)
	a.invalidatePage(pageHelp)
	// Torn-out windows carry the same theme and repaint with it.
	a.invalidateDetached()
	if a.popup != nil {
		a.popup.Invalidate()
	}
	if a.editor != nil {
		a.editor.Invalidate()
	}
	if a.hostKeyWin != nil {
		a.hostKeyWin.Invalidate()
	}
	if a.confirmWin != nil {
		a.confirmWin.Invalidate()
	}
	if a.groupWin != nil {
		a.groupWin.Invalidate()
	}
	if a.authWin != nil {
		a.authWin.Invalidate()
	}
	if a.mfaWin != nil {
		a.mfaWin.Invalidate()
	}
	if a.pickWin != nil {
		a.pickWin.Invalidate()
	}
	if a.hostsUI.batchWin != nil {
		a.hostsUI.batchWin.Invalidate()
	}
}
