package gui

import (
	"errors"
	"regexp"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// codeOfErr reads the protocol error code out of a failure. The daemon
// classifies every failure once, in classifyDialError / classifyHandshake; the
// window only maps that code onto what it shows, so wording on either side can
// change without the other noticing. The two host-key errors never go through
// codeOf on the daemon side, so they are mapped here the same way it maps them.
func codeOfErr(err error) string {
	if err == nil {
		return ""
	}
	var re *remoteOpError
	if errors.As(err, &re) {
		c := re.code()
		// The two host-key failures keep the code the window has always
		// mapped them to (proto.ErrHostKey), the same one codeOf on the
		// server side answers for both.
		if c == proto.ErrUnknownHostKey {
			return proto.ErrHostKey
		}
		return c
	}
	var ce *daemon.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	var unk *daemon.UnknownHostKeyError
	if errors.As(err, &unk) {
		return proto.ErrHostKey
	}
	var mm *daemon.HostKeyMismatchError
	if errors.As(err, &mm) {
		return proto.ErrHostKey
	}
	return ""
}

// hostKeyErrorFrom rebuilds the two host-key failures the fingerprint dialogs
// take out of a server error reply (G7): proto.Error carries the structured
// HostKey facts — the fingerprint of a first meeting, or got/want of a key
// that changed — so the dialogs never parse the message. A server that sends
// no structure falls back to the fixed wording of the two errors.
func hostKeyErrorFrom(e *proto.Error) error {
	if e == nil {
		return nil
	}
	switch e.Code {
	case proto.ErrUnknownHostKey:
		if hk := e.HostKey; hk != nil {
			return &daemon.UnknownHostKeyError{Host: firstNonEmpty(hk.Host, e.Host), Fingerprint: hk.Fingerprint}
		}
	case proto.ErrHostKey:
		if hk := e.HostKey; hk != nil {
			return &daemon.HostKeyMismatchError{Host: firstNonEmpty(hk.Host, e.Host), Got: hk.Got, Want: hk.Want}
		}
	default:
		return nil
	}
	if m := hostKeyFirstRe.FindStringSubmatch(e.Message); m != nil {
		return &daemon.UnknownHostKeyError{Host: m[1], Fingerprint: m[2]}
	}
	if m := hostKeyMismatchRe.FindStringSubmatch(e.Message); m != nil {
		return &daemon.HostKeyMismatchError{Host: m[1], Got: m[2], Want: m[3]}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

var (
	hostKeyFirstRe    = regexp.MustCompile(`^first connection to (.+): host key is not pinned yet \(presented (.+)\)$`)
	hostKeyMismatchRe = regexp.MustCompile(`^host key mismatch for (.+): got (.+), want (.+)$`)
)

// hostConfig is the saved connection behind an alias: nil when it was deleted
// while the tab was open, or when the tab is a local shell.
func (a *App) hostConfig(alias string) *config.Host {
	cfg := a.config()
	if cfg == nil || alias == "" {
		return nil
	}
	return cfg.Hosts[alias]
}

// specOf is the host spec behind a tab: the temporary record the tab carries,
// or the saved one. Every place that words a failure or asks for a password
// goes through it, so a temporary connection is treated like any other host
// except that there is no catalogue entry to write to.
func (a *App) specOf(tb *terminalTab) *config.Host {
	if tb == nil {
		return nil
	}
	if tb.temp != nil {
		return tb.temp
	}
	return a.hostConfig(tb.host)
}

// hostInfoForTab is hostInfo for the tab's host, temporary or saved: the AI
// panel's active-host card and the AI context block use it.
func (a *App) hostInfoForTab(tb *terminalTab) *proto.HostInfo {
	if tb == nil {
		return nil
	}
	if tb.temp == nil {
		return a.hostInfo(tb.host)
	}
	return &proto.HostInfo{
		Alias:     tb.host,
		Addr:      tb.temp.Addr,
		User:      tb.temp.User,
		Auth:      tb.temp.Auth.Type,
		HostKey:   tb.temp.HostKey,
		Temporary: true,
	}
}

// authKind is how a connection proves who it is. It decides what a human can
// actually do about an authentication failure: a stored password can be
// re-typed, a key cannot.
type authKind int

const (
	authKey         authKind = iota
	authPassword             // a literal password, stored in the vault
	authPasswordRef          // env:NAME or file:PATH: the client must not overwrite it
)

// authOf reports the authentication a host uses and, for a reference, the
// "env:NAME" / "file:PATH" string the human wrote.
func authOf(h *config.Host) (authKind, string) {
	if h == nil {
		return authKey, ""
	}
	if h.Auth.Type != "password" {
		return authKey, ""
	}
	ref := h.Auth.PasswordRef()
	if config.IsSecretRef(ref) {
		return authPasswordRef, ref
	}
	return authPassword, ""
}

// connectFailureView is the pane a session shows when it could not open: one
// conclusion, one next step, and the raw error folded away for whoever needs
// to paste it somewhere.
func (a *App) connectFailureView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	title, hint, warn := a.connectFailureText(tb)
	ui.Column(c).Grow(1).FillWidth().Center().Gap(gapMid).Padding(24).Children(func() {
		ui.Text(c, title).FontSize(fontCard).TextColor(t.Danger)
		if hint != "" {
			ui.Text(c, hint).FontSize(fontBody).TextColor(t.TextMuted)
		}
		if warn != "" {
			ui.Text(c, warn).FontSize(fontSmall).TextColor(t.Warning)
		}
		ui.Row(c).Gap(gapSmall).Children(func() {
			a.connectFailureAction(c, tb)
			if tb.temp != nil && ui.Button(c.Key("fail:save"), tr("保存为配置…")).Clicked() {
				a.promoteTemp(tb)
			}
			if ui.Button(c.Key("retry"), tr("重试")).Clicked() {
				a.retryTab(tb)
			}
			if ui.Button(c.Key("dismiss"), tr("断开")).Clicked() {
				a.closeTabByID(tb.id)
			}
		})
		if tb.err != "" {
			panelsFold(c, t, "cf:err", tr("原始错误"), &tb.errOpen, func() {
				ui.Text(c, tb.err).Font(mono).FontSize(fontSmall).TextColor(t.TextMuted)
			})
		}
	})
}

// retryTab retries a failed session where it stands: its pane keeps its place
// in a split and only the session is made again, so a temporary connection's
// record is still there for the fresh dial to use (issue #26).
func (a *App) retryTab(tb *terminalTab) {
	a.redialPane(tb)
}

// connectFailureText turns one error code into the three lines the pane
// shows. SSH cannot tell a wrong password from a locked account: both arrive
// as "permission denied", so the text lists the causes instead of guessing.
func (a *App) connectFailureText(tb *terminalTab) (title, hint, warn string) {
	h := a.specOf(tb)
	switch tb.errCode {
	case proto.ErrAuth:
		kind, ref := authOf(h)
		switch kind {
		case authPassword:
			title = tr("认证失败：") + tb.host
			hint = tr("密码被服务器拒绝。可能是密码改了、账号被锁、或服务器不允许这个用户登录——SSH 不区分这几种原因，要确认得到服务器上看日志。")
		case authPasswordRef:
			title = tr("认证失败：") + tb.host
			hint = tr("密码来自 ") + ref + tr("，客户端不会覆盖它。改那个变量或文件后再重试。")
		default:
			title = tr("认证失败：") + tb.host
			hint = tr("密钥被服务器拒绝。可能是私钥不对、口令错、公钥不在服务器的 authorized_keys 里，或账号被锁——SSH 不区分这几种原因。")
		}
		warn = tr("重试由你手动点击：连续失败可能触发服务器的登录锁定。")
	case proto.ErrTimeout:
		title = tr("连接超时：") + tb.host
		hint = tr("网络不通或握手太慢。稍后重试，或检查地址、端口与防火墙。")
	case proto.ErrConnect:
		title = tr("连不上：") + tb.host
		if h != nil {
			hint = tr("检查地址与端口 ") + h.Addr + tr("：端口默认 22，非 22 端口写成 主机:端口。")
		} else {
			hint = tr("检查地址、端口与网络。")
		}
	case proto.ErrUnknownHost:
		title = tr("连接已不存在：") + tb.host
		hint = tr("它可能已被删除或改名。")
	case proto.ErrHostKey:
		// The window opens the fingerprint dialog on its own; this is what is
		// left behind when the human closes it without trusting.
		title = tr("需要核对主机指纹：") + tb.host
		hint = tr("在弹窗里比对指纹，信任后会自动重连；不再信任就断开。")
	case proto.ErrLocked, proto.ErrUnlockRequired:
		title = tr("vault 已锁定")
		hint = tr("解锁后重试。")
	default:
		title = tr("无法打开终端")
	}
	return title, hint, warn
}
