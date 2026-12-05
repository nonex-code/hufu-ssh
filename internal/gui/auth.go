package gui

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/prompt"
)

// mfaRequest is one keyboard-interactive round (usually an OTP) shown in a
// modal. The answers are held here only until they are handed back to the
// daemon handshake, and are never logged or persisted.
type mfaRequest struct {
	host        string
	name        string
	instruction string
	questions   []string
	echos       []bool
	answers     []string
	err         string
	done        chan mfaResult
	once        sync.Once
}

type mfaResult struct {
	answers []string
	err     error
}

// promptMFA is the daemon's MFAPrompt. It is called from the handshake
// goroutine, hops to the main thread to show the modal and waits for the human.
func (a *App) promptMFA(host, name, instruction string, questions []string, echos []bool) ([]string, error) {
	if a.window() == nil {
		return prompt.MFA(host, name, instruction, questions, echos)
	}
	req := &mfaRequest{
		host:        host,
		name:        name,
		instruction: instruction,
		questions:   append([]string(nil), questions...),
		echos:       append([]bool(nil), echos...),
		answers:     make([]string, len(questions)),
		done:        make(chan mfaResult, 1),
	}
	a.onMain(func() { a.showMFAWindow(req) })

	select {
	case r := <-req.done:
		return r.answers, r.err
	case <-time.After(5 * time.Minute):
		a.onMain(func() { a.closeMFA() })
		return nil, errors.New("MFA prompt timed out")
	}
}

func (a *App) showMFAWindow(req *mfaRequest) {
	if a.window() == nil {
		req.settle(nil, errors.New("no window available for MFA"))
		return
	}
	if a.mfaWin != nil {
		a.mfaWin.Close()
	}
	a.mfaReq = req
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         tr("需要二次验证"),
		Width:         460,
		Height:        300,
		MinWidth:      400,
		MinHeight:     240,
		DisableResize: true,
		AlwaysOnTop:   true,
		Content:       ui.View(a.mfaView),
	})
	setWindowIcon(win)
	a.mfaWin = win
	win.OnClosed(func() {
		if a.mfaWin == win {
			a.mfaWin = nil
			a.mfaReq = nil
		}
		req.settle(nil, errors.New("MFA prompt closed"))
	})
	win.Center()
	win.Focus()
}

func (a *App) closeMFA() {
	if a.mfaWin != nil {
		a.mfaWin.Close()
	}
	a.mfaWin = nil
	a.mfaReq = nil
}

func (r *mfaRequest) settle(answers []string, err error) {
	r.once.Do(func() {
		r.done <- mfaResult{answers: answers, err: err}
	})
}

func (a *App) mfaView(c *ui.Context) {
	t := a.applyTheme(c)
	req := a.mfaReq
	if req == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeMFA() })

	submit := func() {
		answers := append([]string(nil), req.answers...)
		req.settle(answers, nil)
		a.closeMFA()
	}

	ui.Column(c).Fill().Background(t.Background).Padding(24).Gap(gapMid).Children(func() {
		ui.Text(c, tr("需要二次验证")).FontSize(fontPage).Bold()
		ui.Text(c, fmt.Sprintf(tr("主机 %s 要求键盘交互式认证。"), req.host)).
			FontSize(fontBody).TextColor(t.TextMuted)
		if req.instruction != "" {
			ui.Text(c, req.instruction).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		for i, q := range req.questions {
			if q != "" {
				ui.Text(c, q).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			input := ui.TextInput(c.Key(fmt.Sprintf("mfa:%d", i)), &req.answers[i]).
				Placeholder(tr("验证码或密码")).AutoFocus()
			if i >= len(req.echos) || !req.echos[i] {
				input.Password()
			}
			if input.Submitted() && i == len(req.questions)-1 {
				submit()
			}
		}
		ui.Text(c, tr("答案只在这次连接握手中使用，不会写入日志、审计或 AI 上下文。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		ui.Spacer(c)
		ui.Row(c).Gap(gapMid).Children(func() {
			if ui.PrimaryButton(c.Key("mfa:ok"), tr("提交")).Clicked() {
				submit()
			}
			if ui.Button(c.Key("mfa:cancel"), tr("取消")).Clicked() {
				a.closeMFA()
			}
		})
	})
}
