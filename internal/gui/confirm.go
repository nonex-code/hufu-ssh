package gui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// confirmRequest is one in-app confirmation, in the app's own window rather
// than a system message box (which looks foreign and blocks differently).
//
// DEPRECATED (no callers left, #513): every ordinary confirmation is now drawn
// in place — the strip of the pane that asked (systemConfirmStrip,
// inlineConfirmBar), next to the row or the form it belongs to. askConfirm and
// confirmView are kept for the tests that still render them; what used to be a
// window lives in the pane (servers.go, groups.go, editor.go, aipanel.go,
// files_panel.go). The security approvals (approval.go, hostkey, auth) and the
// two model-initiated gates (ai_mcp.go: approveMCPTool, ai_terminal.go:
// approveTerminalWrite) keep their own windows: they block a tool goroutine
// the human may never look at from the page in front.
type confirmRequest struct {
	title        string
	message      string
	detail       string
	confirmLabel string
	onConfirm    func()
}

func (a *App) askConfirm(req confirmRequest) {
	// No caller any more (#513): a confirmation belongs in the pane, next to
	// the button that asked. See confirmRequest for where each one went.
	if req.confirmLabel == "" {
		req.confirmLabel = tr("确定")
	}
	if a.window() == nil {
		return
	}
	if a.confirmWin != nil {
		a.confirmWin.Close()
	}
	a.confirmReq = &req
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         req.title,
		Width:         480,
		Height:        260,
		MinWidth:      420,
		MinHeight:     220,
		DisableResize: true,
		AlwaysOnTop:   true,
		Content:       ui.View(a.confirmView),
	})
	setWindowIcon(win)
	a.confirmWin = win
	win.OnClosed(func() {
		if a.confirmWin == win {
			a.confirmWin = nil
		}
	})
	win.Center()
	win.Focus()
}

func (a *App) closeConfirm() {
	if a.confirmWin != nil {
		a.confirmWin.Close()
	}
}

func (a *App) confirmView(c *ui.Context) {
	t := a.applyTheme(c)
	req := a.confirmReq
	if req == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeConfirm() })

	ui.Column(c).Fill().Background(t.Background).Padding(24).Gap(gapMid).Children(func() {
		ui.Text(c, req.title).FontSize(fontPage).Bold()
		ui.Text(c, req.message).FontSize(fontBody)
		if req.detail != "" {
			ui.Text(c, req.detail).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		ui.Spacer(c)
		ui.Row(c).Gap(gapMid).Children(func() {
			if ui.PrimaryButton(c.Key("cf:ok"), req.confirmLabel).Clicked() {
				a.closeConfirm()
				if req.onConfirm != nil {
					req.onConfirm()
				}
			}
			if ui.Button(c.Key("cf:cancel"), tr("取消")).Clicked() {
				a.closeConfirm()
			}
		})
	})
}
