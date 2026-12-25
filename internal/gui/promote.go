package gui

import (
	"net"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// promoteTemp opens the connection form prefilled from a temporary
// connection's spec, so the human can save it into the catalogue. The session
// keeps running on its temporary record: saving changes what the next
// connection uses, not the tab in front of the human.
func (a *App) promoteTemp(tb *terminalTab) {
	if tb == nil || tb.temp == nil {
		return
	}
	spec := tb.temp
	host, _, err := net.SplitHostPort(spec.Addr)
	if err != nil {
		host = spec.Addr
	}
	draft := editorDraft{
		alias:   a.freeAlias(host),
		addr:    spec.Addr,
		user:    spec.User,
		auth:    spec.Auth.Type,
		key:     spec.Auth.Key,
		pass:    spec.Auth.PassphraseRef(),
		secret:  spec.Auth.PasswordRef(),
		hostKey: spec.HostKey,
		workdir: spec.Workdir,
		elev:    "none",
	}
	if draft.auth == "" {
		draft.auth = "key"
	}
	if draft.hostKey == "" {
		draft.hostKey = config.HostKeyTOFU
	}
	a.openEditorDraft(draft, "", false)
	// After openEditorDraft: it clears the mark, and this form came from a
	// temporary connection whose password lives in memory only.
	a.editFromTemp = tb.host
}

// tempPasswordNote is the warning the form shows when the password it is about
// to save came from a temporary connection: until now it lived only in memory.
func (a *App) tempPasswordNote() string {
	if a.editFromTemp == "" || strings.TrimSpace(a.draft.secret) == "" {
		return ""
	}
	return tr("这个密码原本只在临时连接 ") + a.editFromTemp + tr(" 的内存里；保存后会写进 vault。")
}
