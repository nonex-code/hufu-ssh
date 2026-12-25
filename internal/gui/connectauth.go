package gui

import (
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
	tb     *terminalTab
	host   string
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
// pane never has to read the error's prose.
func authFailureActionFor(code string, kind authKind) authFailureAction {
	if code != proto.ErrAuth {
		return authFailureNone
	}
	if kind == authPassword {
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
	kind, _ := authOf(a.hostConfig(tb.host))
	switch authFailureActionFor(tb.errCode, kind) {
	case authFailurePassword:
		if ui.PrimaryButton(c.Key("fail:pw"), tr("改密码并重连")).Clicked() {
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
	a.authReq = &authRequest{tb: tb, host: tb.host}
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
		ui.Text(c, tr("服务器拒绝了这条连接的密码。输入新密码后保存到 vault 并重连；已经开着的会话不受影响。")).
			FontSize(fontBody).TextColor(t.TextMuted)

		input = ui.TextInput(c.Key("auth:pw"), &req.pw).Placeholder(tr("密码")).Password().AutoFocus()

		if req.err != "" {
			ui.Text(c, req.err).FontSize(fontBody).TextColor(t.Danger)
		}
		if req.saving {
			ui.Text(c, tr("正在保存…")).FontSize(fontBody).TextColor(t.TextMuted)
		}
		ui.Spacer(c)

		ui.Row(c).Gap(gapMid).Children(func() {
			if ui.PrimaryButton(c.Key("auth:save"), tr("保存并重连")).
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
	ag := a.agentRef()
	if ag == nil {
		req.err = tr("agent 未就绪")
		a.invalidateAuth()
		return
	}
	req.pw, req.err, req.saving = "", "", true
	alias, tb := req.host, req.tb
	a.invalidateAuth()

	go func() {
		err := ag.UpdateConfig(func(cfg *config.Config) error {
			return setHostPassword(cfg, alias, pw)
		})
		a.onMain(func() {
			req.saving = false
			if err != nil {
				req.err = err.Error()
				a.invalidateAuth()
				return
			}
			a.closeAuth()
			if tb != nil {
				a.closeTabByID(tb.id)
			}
			a.openTerminal(alias)
		})
	}()
}
