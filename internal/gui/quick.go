package gui

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// defaultQuickKey is the key a connection typed on the start page tries first.
// When the server wants a password instead, the failed session offers to take
// one; nothing about a temporary connection is ever written to the vault.
const defaultQuickKey = "~/.ssh/id_ed25519"

// quickKind is what the start page's field will do with what was typed.
type quickKind int

const (
	quickEmpty      quickKind = iota // nothing typed
	quickSavedAlias                  // exactly a saved alias
	quickSavedAddr                   // user@host:port of a saved host
	quickTemp                        // an address nobody saved: connect without saving
	quickBad                         // not readable as a connection
)

// quickTarget is the decision for one piece of text. It is computed from the
// catalogue alone, so the rules can be tested without a window or an agent.
type quickTarget struct {
	kind  quickKind
	alias string // the saved alias to open, for the two saved kinds
	user  string
	host  string
	port  string
}

// name is the readable alias a temporary connection is registered under:
// deploy@10.0.0.5:22. The port is always written out, so the same machine typed
// with or without it lands on one name.
func (t quickTarget) name() string {
	return t.user + "@" + net.JoinHostPort(t.host, t.port)
}

// classifyQuick decides what typed text means:
//
//   - a saved alias opens that connection;
//   - a user@host:port that matches a saved host's login and address opens that
//     host, so a machine already in the catalogue is never re-typed as a
//     key-only temporary connection;
//   - anything else that parses is a temporary connection;
//   - text that cannot be read at all is reported, not guessed at.
func classifyQuick(raw string, hosts []proto.HostInfo) quickTarget {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return quickTarget{kind: quickEmpty}
	}
	for _, h := range hosts {
		if h.Alias == raw {
			return quickTarget{kind: quickSavedAlias, alias: h.Alias}
		}
	}
	user, host, port, ok := parseQuick(raw)
	if !ok {
		return quickTarget{kind: quickBad}
	}
	addr := net.JoinHostPort(host, port)
	for _, h := range hosts {
		if h.User == user && h.Addr == addr {
			return quickTarget{kind: quickSavedAddr, alias: h.Alias, user: user, host: host, port: port}
		}
	}
	return quickTarget{kind: quickTemp, user: user, host: host, port: port}
}

// parseQuick splits user@host[:port], defaulting the port to 22 and the user to
// this machine's login name. Text with whitespace or a path separator in the
// host is not an address: the human gets told, instead of a connection attempt
// to something that cannot work.
func parseQuick(raw string) (user, host, port string, ok bool) {
	port = "22"
	rest := strings.TrimSpace(raw)
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		user, rest = rest[:i], rest[i+1:]
	}
	if rest == "" {
		return "", "", "", false
	}
	host = rest
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		if n, err := strconv.Atoi(rest[i+1:]); err == nil && n > 0 && n < 65536 {
			host, port = rest[:i], rest[i+1:]
		}
	}
	if host == "" || strings.ContainsAny(host, " 	/") {
		return "", "", "", false
	}
	if user == "" {
		user = osUser()
	}
	return user, host, port, true
}

// quickEnter is Enter in the start page's field: connect. A saved connection
// is opened as it is; an address nobody saved is connected without saving it.
func (a *App) quickEnter() {
	t := classifyQuick(a.quick, a.snapshot().hosts)
	switch t.kind {
	case quickEmpty:
		return
	case quickSavedAlias:
		a.quick = ""
		a.invalidate()
		a.openTerminal(t.alias)
	case quickSavedAddr:
		a.quick = ""
		// Say which saved connection was used: the human typed an address and
		// landed on an alias, and that should not be a surprise.
		a.flash = tr("这台已保存为 ") + t.alias + tr("，直接用它连接")
		a.flashStyle = flashInfo
		a.invalidate()
		a.openTerminal(t.alias)
	case quickTemp:
		a.connectTemp(t)
	case quickBad:
		a.quickFail()
	}
}

// quickPlus is the + beside the field: save as a configuration. With nothing
// typed it is the empty connection form, as it always was.
func (a *App) quickPlus() {
	t := classifyQuick(a.quick, a.snapshot().hosts)
	switch t.kind {
	case quickEmpty:
		a.openEditor("")
	case quickSavedAlias, quickSavedAddr:
		a.quick = ""
		a.invalidate()
		a.openEditor(t.alias)
	case quickTemp:
		// The whole form, prefilled: whoever saves a connection may still want
		// a password, another key or a pinned host key before it connects.
		draft := editorDraft{
			alias:   a.freeAlias(t.host),
			addr:    net.JoinHostPort(t.host, t.port),
			user:    t.user,
			auth:    "key",
			key:     defaultQuickKey,
			hostKey: config.HostKeyTOFU,
			elev:    "none",
		}
		a.quick = ""
		a.invalidate()
		a.openEditorDraft(draft, "", true)
	case quickBad:
		// Not a connection we can read, but it is text the human meant: hand
		// it to the form's address field rather than throwing it away.
		raw := strings.TrimSpace(a.quick)
		draft := editorDraft{
			addr:    raw,
			user:    osUser(),
			auth:    "key",
			key:     defaultQuickKey,
			hostKey: config.HostKeyTOFU,
			elev:    "none",
		}
		a.quick = ""
		a.invalidate()
		a.openEditorDraft(draft, "", true)
	}
}

// connectTemp dials an address the human typed without saving it: the daemon
// keeps a temporary record under the readable name user@host:port, the tab
// carries the spec, and nothing reaches the vault.
func (a *App) connectTemp(t quickTarget) {
	if a.client() == nil {
		a.flash = tr("agent 未就绪")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	h := &config.Host{
		User: t.user,
		Addr: net.JoinHostPort(t.host, t.port),
		Auth: config.Auth{Type: "key", Key: defaultQuickKey},
	}
	// The server prepared the record (default port, TOFU host key): the tab
	// carries that one, not the raw spec the human typed.
	spec, alias, err := a.registerTempHost(t.name(), h)
	if err != nil {
		a.flash = err.Error()
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	if spec == nil {
		spec = h
	}
	a.quick = ""
	a.flash = ""
	a.flashStyle = flashInfo
	a.invalidate()
	a.openTerminalWith(alias, spec)
}

// quickFail reports text that cannot be read as a connection.
func (a *App) quickFail() {
	a.flash = tr("写不成连接：") + strings.TrimSpace(a.quick) + tr("，试试 user@host:22")
	a.flashStyle = flashWarning
	a.invalidate()
}

// quickHint is the line under the field: it says what Enter is about to do.
func (a *App) quickHint(hosts []proto.HostInfo) string {
	t := classifyQuick(a.quick, hosts)
	switch t.kind {
	case quickEmpty:
		return tr("输入 user@host 后按 Enter 连接；+ 新建配置")
	case quickSavedAlias, quickSavedAddr:
		return tr("Enter 打开已保存的连接 ") + t.alias
	case quickTemp:
		return tr("Enter 直接连接，不保存 · + 保存为配置")
	default:
		return tr("写不成连接，改成 user@host 或 user@host:端口")
	}
}

// freeAlias is the name a new connection starts with in the form: the host
// itself, numbered when the catalogue already uses it.
func (a *App) freeAlias(base string) string {
	cfg := a.config()
	if cfg == nil {
		return base
	}
	hosts := cfg.Hosts
	if _, taken := hosts[base]; !taken {
		return base
	}
	for i := 2; ; i++ {
		name := fmt.Sprintf("%s-%d", base, i)
		if _, taken := hosts[name]; !taken {
			return name
		}
	}
}

// adoptTempSpec installs a record the daemon just replaced (a pin, a password)
// on every tab that holds the alias. The daemon replaces temporary records
// instead of mutating them, so a tab still pointing at the old one would show
// — and promote — a stale host key or authentication method.
func (a *App) adoptTempSpec(alias string, spec *config.Host) {
	if spec == nil {
		return
	}
	for _, tb := range a.tabs {
		if tb != nil && tb.temp != nil && tb.host == alias {
			tb.temp = spec
		}
	}
}

// forgetTempIfUnused drops a temporary connection from the daemon once no open
// pane uses it. While any pane still holds the alias the record has to stay:
// its files pane, forwards and health watcher are keyed by that name.
func (a *App) forgetTempIfUnused(tb *terminalTab) {
	if tb == nil || tb.temp == nil {
		return
	}
	for _, other := range a.tabs {
		if other != nil && other != tb && other.host == tb.host {
			return
		}
	}
	if a.client() != nil {
		a.forgetTempHost(tb.host)
	}
}
