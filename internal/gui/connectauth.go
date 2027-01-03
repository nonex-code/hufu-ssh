package gui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// authRequest is the password prompt for a session whose authentication
// failed: the human types a new password, the client writes it back to the
// vault and dials again.
type authRequest struct {
	tb   *terminalTab
	host string
	// temp marks a temporary connection: the password is kept in memory for
	// this session and is never written to the vault.
	temp   bool
	pw     string
	err    string
	saving bool
}

// authFailureAction is the one next step an authentication failure offers. A
// stored password can be re-typed here; a key, or a password kept in env:NAME
// / file:PATH, is the human's to change in the connection form.
type authFailureAction int

const (
	authFailureNone authFailureAction = iota
	authFailurePassword
	authFailureEdit
)

// authFailureActionFor decides the next step from the error code alone, so the
// pane never has to read the error's prose. A temporary connection has no
// catalogue entry to edit, and its key can be swapped for a password held in
// memory: that is the way forward for it, whatever it authenticated with.
func authFailureActionFor(code string, kind authKind, temp bool) authFailureAction {
	if code != proto.ErrAuth {
		return authFailureNone
	}
	if temp || kind == authPassword {
		return authFailurePassword
	}
	return authFailureEdit
}

// setHostPassword writes a new literal password into the catalogue. It refuses
// anything it must not decide for the human: a host that is gone, one that no
// longer authenticates with a password, and one whose password lives in
// env:NAME / file:PATH (overwriting that would quietly replace the human's
// secret management with a literal).
func setHostPassword(cfg *config.Config, alias, pw string) error {
	h := cfg.Hosts[alias]
	if h == nil {
		return fmt.Errorf(tr("连接 %s 已经不存在"), alias)
	}
	if h.Auth.Type != "password" {
		return fmt.Errorf(tr("%s 的认证方式已经不是密码了"), alias)
	}
	if ref := h.Auth.PasswordRef(); config.IsSecretRef(ref) {
		return fmt.Errorf(tr("%s 的密码来自 %s，客户端不会覆盖它"), alias, ref)
	}
	h.Auth.SetPassword(pw)
	return nil
}

// connectFailureAction draws the code's own primary button beside retry and
// disconnect.
func (a *App) connectFailureAction(c *ui.Context, tb *terminalTab) {
	kind, _ := authOf(a.specOf(tb))
	switch authFailureActionFor(tb.errCode, kind, tb.temp != nil) {
	case authFailurePassword:
		label := tr("改密码并重连")
		if tb.temp != nil {
			// There is no stored password to change: a temporary connection asks
			// for one (its key was refused) or asks again (the password was wrong).
			label = tr("输入密码并重连")
		}
		if ui.PrimaryButton(c.Key("fail:pw"), label).Clicked() {
			a.promptAuth(tb)
		}
	case authFailureEdit:
		if ui.PrimaryButton(c.Key("fail:edit"), tr("打开编辑连接")).Clicked() {
			a.openEditor(tb.host)
		}
	}
}

// promptAuth opens the password window for a failed session.
func (a *App) promptAuth(tb *terminalTab) {
	if a.window() == nil {
		return
	}
	if a.authWin != nil {
		a.authWin.Close()
	}
	a.authReq = &authRequest{tb: tb, host: tb.host, temp: tb.temp != nil}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("认证失败"),
		Width:         460,
		Height:        300,
		MinWidth:      400,
		MinHeight:     260,
		DisableResize: true,
		AlwaysOnTop:   true,
		Content:       ui.View(a.authView),
	})
	setWindowIcon(win)
	a.authWin = win
	win.OnClosed(func() {
		if a.authWin == win {
			a.authWin = nil
			// A half-typed password must not outlive the window.
			a.authReq = nil
		}
	})
	win.Center()
	win.Focus()
}

func (a *App) closeAuth() {
	if a.authWin != nil {
		a.authWin.Close()
	}
}

func (a *App) invalidateAuth() {
	if a.authWin != nil {
		a.authWin.Invalidate()
	}
}

func (a *App) authView(c *ui.Context) {
	t := a.applyTheme(c)
	req := a.authReq
	if req == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeAuth() })

	var input ui.Element
	ui.Column(c).Fill().Background(t.Background).Padding(24).Gap(gapMid).Children(func() {
		ui.Text(c, tr("认证失败：")+req.host).FontSize(fontPage).Bold()
		if req.temp {
			ui.Text(c, tr("服务器拒绝了这条连接。输入密码后用重连：这是临时连接，密码只留到本次会话结束，不写进 vault。")).
				FontSize(fontBody).TextColor(t.TextMuted)
		} else {
			ui.Text(c, tr("服务器拒绝了这条连接的密码。输入新密码后保存到 vault 并重连；已经开着的会话不受影响。")).
				FontSize(fontBody).TextColor(t.TextMuted)
		}

		input = ui.TextInput(c.Key("auth:pw"), &req.pw).Placeholder(tr("密码")).Password().AutoFocus()

		if req.err != "" {
			ui.Text(c, req.err).FontSize(fontBody).TextColor(t.Danger)
		}
		if req.saving {
			ui.Text(c, tr("正在保存…")).FontSize(fontBody).TextColor(t.TextMuted)
		}
		ui.Spacer(c)

		ui.Row(c).Gap(gapMid).Children(func() {
			save := tr("保存并重连")
			if req.temp {
				save = tr("用这个密码重连")
			}
			if ui.PrimaryButton(c.Key("auth:save"), save).
				Disabled(req.saving).Clicked() {
				a.submitAuth()
			}
			if ui.Button(c.Key("auth:cancel"), tr("取消")).Clicked() {
				a.closeAuth()
			}
		})
	})
	if input.Submitted() {
		a.submitAuth()
	}
}

// submitAuth saves the typed password and dials the host again. Nothing is
// retried on its own: every attempt is a click, so a wrong password can never
// hammer an account towards the server's lockout.
func (a *App) submitAuth() {
	req := a.authReq
	if req == nil || req.saving {
		return
	}
	pw := strings.TrimSpace(req.pw)
	if pw == "" {
		req.err = tr("密码不能为空")
		a.invalidateAuth()
		return
	}
	if a.client() == nil {
		req.err = tr("agent 未就绪")
		a.invalidateAuth()
		return
	}
	req.pw, req.err, req.saving = "", "", true
	alias, tb := req.host, req.tb
	temp := req.temp
	a.invalidateAuth()

	go func() {
		// A temporary connection has no catalogue entry: the password goes into
		// the daemon's in-memory record and nowhere else. A saved one is written
		// back to the vault as a literal secret (host_set_secret).
		var next *config.Host
		var err error
		if temp {
			next, err = a.setTempHostPassword(alias, pw)
		} else {
			// The same rules the vault applied stay on this side, checked
			// against a copy of the snapshot before anything is sent.
			work := &config.Config{Hosts: map[string]*config.Host{}}
			if cfg := a.config(); cfg != nil {
				for k, v := range cfg.Hosts {
					cp := *v
					work.Hosts[k] = &cp
				}
			}
			if err = setHostPassword(work, alias, pw); err == nil {
				// TODO(G1): the action lives in proto.ConfigHostSetSecret
				// once the server-side action is on main.
				const actSetSecret = "host_set_secret"
				var data []byte
				if data, err = json.Marshal(map[string]any{"password": pw}); err == nil {
					err = a.configEdit(proto.ConfigEdit{Action: actSetSecret, Alias: alias, Data: data})
				}
			}
		}
		a.onMain(func() {
			req.saving = false
			if err != nil {
				req.err = err.Error()
				a.invalidateAuth()
				return
			}
			a.closeAuth()
			if temp {
				// Open the replacement before closing the failed tab: closing the
				// last tab of a temporary connection forgets it, and the
				// replacement dials that same record. Every tab on the alias takes
				// the replaced record, so a later promote sees the password.
				a.adoptTempSpec(alias, next)
				a.openTerminalWith(alias, next)
				if tb != nil {
					a.closeTabByID(tb.id)
				}
				return
			}
			if tb != nil {
				a.closeTabByID(tb.id)
			}
			a.openTerminal(alias)
		})
	}()
}
