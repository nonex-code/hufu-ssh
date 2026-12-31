package gui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// The seven capabilities a server grants a device are defined once, in
// internal/serverauth (#144/#187/#213): these aliases are the same values, so
// the window can never drift from what the server judges by. The window
// degrades on them exactly as the design's table says: a page whose read is
// missing does not open, a page that needs audit or approve opens on a
// sentence naming the capability instead of an empty list (#147).
const (
	capRead    = serverauth.CapRead
	capExec    = serverauth.CapExec
	capSession = serverauth.CapSession
	capForward = serverauth.CapForward
	capApprove = serverauth.CapApprove
	capAudit   = serverauth.CapAudit
	capAdmin   = serverauth.CapAdmin
)

// allCaps is what the embedded server's connection carries: on the local IPC
// endpoint the socket's own permissions are the authentication (design #188),
// and the local connection holds every capability (serverauth.AllCaps).
var allCaps = capStrings(serverauth.AllCaps)

// capStrings turns the one capability list into plain strings, the shape the
// servers.json and the connection report them in.
func capStrings(caps []serverauth.Cap) []string {
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		out = append(out, string(c))
	}
	return out
}

// serverCaps is the current server's device capabilities.
//
//   - the embedded server is a local connection and carries all seven;
//   - a paired server carries what pairing recorded in servers.json;
//   - nil means unknown (a server paired before caps were recorded, or no
//     server at all): the window has nothing to degrade on yet — the hello
//     handshake (W4-C) will always fill it — so everything reads as allowed.
func (a *App) serverCaps() []string {
	e := a.currentServer()
	if e == nil {
		return nil
	}
	// Any mux connection knows its own capabilities: the hello carries the
	// device caps the server actually granted, which win over what
	// servers.json remembered at pairing time — and over the all-caps default
	// the local endpoint used to assume.
	if rc, ok := e.conn.(*serverClient); ok {
		if caps := rc.Caps(); caps != nil {
			return caps
		}
	}
	if e.Kind == "local" {
		// Local IPC with no hello yet (a window that has not dialed, a test
		// window): the socket's own permissions are the authentication, and
		// the local connection holds every capability (serverauth.AllCaps).
		return allCaps
	}
	if len(e.Caps) == 0 {
		return nil
	}
	return e.Caps
}

// hasCap reports whether the current server's device may use cap.
func (a *App) hasCap(want serverauth.Cap) bool {
	caps := a.serverCaps()
	if caps == nil {
		return true // unknown: no degradation to apply (see serverCaps)
	}
	for _, c := range caps {
		if c == string(want) {
			return true
		}
	}
	return false
}

// capsKnown reports whether the server's capabilities are real rather than the
// unknown placeholder (a paired server whose caps have not arrived yet).
func (a *App) capsKnown() bool { return a.serverCaps() != nil }

// pageAllowed reports whether a page may exist as a tab at all. Client-local
// pages always may; every server-backed page reads the server, so a device
// without read gets none of them. The audit log and the approval inbox are
// different: they still open without their capability and say why inside
// (pageCapNote), because a missing capability is worth a sentence and not a
// vanishing tab (design #147).
func (a *App) pageAllowed(id string) bool {
	if pageClientLocal(id) {
		return true
	}
	return a.hasCap(capRead)
}

// pageCapNote is what a page says when its own capability is missing, or ""
// when the page may show its content. It is checked before the page draws,
// after the connection-state gate.
func (a *App) pageCapNote(id string) string {
	switch id {
	case pageActivity:
		// The audit trail is the server's (needs audit). The Copilot page is
		// still this window's own engine and transcripts (W8 UI-3): it reads no
		// server data, so it must not be gated on the server's audit capability.
		if !a.hasCap(capAudit) {
			return tr("本设备未授予 audit 权能：审计记录读不了。")
		}
	case pageInbox:
		if !a.hasCap(capApprove) {
			return tr("本设备未授予 approve 权能：不能作答审批。")
		}
	case pageOps, pagePolicy:
		// Both pages write the server's runbooks and policies; without exec
		// their buttons would be refused, so the page names the capability
		// instead of drawing them.
		if !a.hasCap(capExec) {
			return tr("本设备未授予 exec 权能：不能改动服务端的脚本与策略。")
		}
	}
	return ""
}

// capNoteView is the page's own sentence for a missing capability: it names
// the capability, never an empty list.
func (a *App) capNoteView(c *ui.Context, t *ui.Theme, note string) {
	ui.Column(c).Grow(1).FillWidth().Padding(24).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("缺少权能")).FontSize(fontBody).Bold().TextColor(t.Text)
		ui.Text(c, note).FontSize(fontSmall).TextColor(t.TextMuted)
	})
}

// capsSummary is the one line the server picker's menu and the settings page
// show about the device's capabilities.
func (a *App) capsSummary() string {
	caps := a.serverCaps()
	if caps == nil {
		return tr("权能未知（等服务端握手）")
	}
	return tr("本设备权能：") + strings.Join(caps, " / ")
}
