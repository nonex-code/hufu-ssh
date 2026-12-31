package gui

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// defaultQuickKey is the key the connection form starts with when it is opened
// from the start page. A temporary connection never dials it on its own: Enter
// on an unsaved address asks which authentication to use first.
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
		// Never dial with a key picked behind the human's back: the address
		// stays in the field and the chooser asks which authentication to use.
		a.promptQuickAuth(t)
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

// quickAuthRequest is the authentication chooser a temporary connection opens
// before it dials. The start page used to connect with ~/.ssh/id_ed25519
// without asking; which key, or a password instead, is the human's
// choice. Whichever they pick stays out of the vault: a key is used as a path,
// a password lives in the daemon's in-memory record for the session.
type quickAuthRequest struct {
	target quickTarget
	auth   string // key | password
	key    string // the private key path picked or typed ("" until the human does)
	pw     string
	keys   []string // private keys found on this machine, offered as one click
	err    string
}

// The chooser's request and window belong to one App, but the App's own fields
// live in app.go: keying them by the App here keeps the whole feature in this
// file. Main thread only, like every other window field.
var (
	quickAuthReqs = map[*App]*quickAuthRequest{}
	quickAuthWins = map[*App]*mygo.Window{}
)

// quickAuthPending is the authentication chooser waiting for the human's
// choice on this window, or nil.
func (a *App) quickAuthPending() *quickAuthRequest { return quickAuthReqs[a] }

// promptQuickAuth asks which authentication to use for an address nobody
// saved. Nothing is dialled until the human picks a key or types a password;
// the address stays in the start page's field, so cancelling costs nothing.
func (a *App) promptQuickAuth(t quickTarget) {
	a.closeQuickAuth()
	quickAuthReqs[a] = &quickAuthRequest{target: t, auth: "key", keys: a.quickKeyChoices()}
	// A headless test has no window to open: the request is still there for
	// the test to render (quickAuthView) and drive.
	if a.window() == nil && a.newWindowFn == nil {
		return
	}
	newWin := a.newWindowFn
	if newWin == nil {
		newWin = mygo.NewWindow
	}
	win := newWin(mygo.WindowOptions{
		Title:         tr("选择认证方式"),
		Width:         520,
		Height:        400,
		MinWidth:      440,
		MinHeight:     340,
		DisableResize: true,
		AlwaysOnTop:   true,
		Content:       ui.View(guardedView("quick auth window", a.quickAuthView)),
	})
	if win == nil {
		return // the test seam made no window
	}
	setWindowIcon(win)
	quickAuthWins[a] = win
	win.OnClosed(func() {
		if quickAuthWins[a] == win {
			delete(quickAuthWins, a)
			delete(quickAuthReqs, a)
		}
	})
	win.Center()
	win.Focus()
}

// closeQuickAuth closes the chooser and forgets the half-typed choice: a
// password must not outlive the window it was typed in.
func (a *App) closeQuickAuth() {
	win := quickAuthWins[a]
	delete(quickAuthWins, a)
	delete(quickAuthReqs, a)
	if win != nil {
		win.Close()
	}
}

func (a *App) invalidateQuickAuth() {
	if win := quickAuthWins[a]; win != nil {
		win.Invalidate()
	}
}

// quickAuthView is the chooser: a key (one from this machine, or a path the
// human types) or a password, then 连接.
func (a *App) quickAuthView(c *ui.Context) {
	t := a.applyTheme(c)
	req := a.quickAuthPending()
	if req == nil {
		return
	}
	var submit bool
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeQuickAuth() })

	var field ui.Element
	hasField := false
	ui.Column(c).Fill().Background(t.Background).Padding(24).Gap(gapMid).Children(func() {
		ui.Text(c, tr("连接 ")+req.target.name()).FontSize(fontPage).Bold()
		ui.Text(c, tr("先选一种认证方式再连接：一把私钥，或一个密码。临时连接不保存，密码只留到这次会话结束。")).
			FontSize(fontBody).TextColor(t.TextMuted)

		ui.Select(c.Key("quick:auth:method"), &req.auth, []string{"key", "password"})

		if req.auth == "password" {
			field = ui.TextInput(c.Key("quick:auth:pw"), &req.pw).
				Placeholder(tr("密码")).Password().AutoFocus()
			hasField = true
		} else {
			ui.Text(c, tr("私钥")).FontSize(fontSmall).TextColor(t.TextMuted)
			if len(req.keys) > 0 {
				ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).Children(func() {
					for i, k := range req.keys {
						key := c.Key(fmt.Sprintf("quick:auth:key:%d", i))
						if k == req.key {
							// The chosen key is the primary one.
							if ui.PrimaryButton(key, k).Clicked() {
								req.key = k
							}
						} else if ui.Button(key, k).Clicked() {
							req.key = k
						}
					}
				})
			} else {
				ui.Text(c, tr("这台机器的 ~/.ssh 里没有找到私钥，直接填写私钥路径。")).
					FontSize(fontSmall).TextColor(t.TextMuted)
			}
			field = ui.TextInput(c.Key("quick:auth:key"), &req.key).
				Placeholder(defaultQuickKey).AutoFocus()
			hasField = true
		}

		if req.err != "" {
			ui.Text(c, req.err).FontSize(fontBody).TextColor(t.Danger)
		}
		ui.Spacer(c)
		ui.Row(c).Gap(gapMid).Children(func() {
			goLabel := tr("用这把私钥连接")
			if req.auth == "password" {
				goLabel = tr("用这个密码连接")
			}
			if ui.PrimaryButton(c.Key("quick:auth:go"), goLabel).Clicked() {
				submit = true
			}
			if ui.Button(c.Key("quick:auth:cancel"), tr("取消")).Clicked() {
				a.closeQuickAuth()
			}
		})
	})
	if hasField && field.Submitted() {
		submit = true
	}
	if submit {
		a.submitQuickAuth()
	}
}

// submitQuickAuth dials the temporary connection with what the human chose. An
// empty field is reported in the chooser rather than guessed at, so nothing is
// ever dialled with a key the human did not pick.
func (a *App) submitQuickAuth() {
	req := a.quickAuthPending()
	if req == nil {
		return
	}
	var auth config.Auth
	switch req.auth {
	case "password":
		pw := strings.TrimSpace(req.pw)
		if pw == "" {
			req.err = tr("密码不能为空")
			a.invalidateQuickAuth()
			return
		}
		auth.Type = "password"
		auth.SetPassword(pw)
	default:
		key := strings.TrimSpace(req.key)
		if key == "" {
			req.err = tr("先选一把私钥，或填写私钥路径")
			a.invalidateQuickAuth()
			return
		}
		auth = config.Auth{Type: "key", Key: key}
	}
	t := req.target
	req.pw, req.err = "", ""
	a.closeQuickAuth()
	a.connectTemp(t, auth)
}

// quickKeyChoices are the keys the chooser offers: the private keys this
// machine keeps in ~/.ssh, then any key a saved connection already names, so a
// key kept elsewhere is one click too.
func (a *App) quickKeyChoices() []string {
	return a.quickKeyChoicesFrom(localSSHKeys())
}

// quickKeyChoicesFrom is quickKeyChoices for a given local list, so what the
// chooser offers can be tested without depending on this machine's ~/.ssh.
// A key written ~/.ssh/id_ed25519 and the same key written out in full are one
// key: both are offered once, in the ~/... form the configuration uses.
func (a *App) quickKeyChoicesFrom(local []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		id := expandHomePath(p)
		if seen[id] {
			return
		}
		seen[id] = true
		out = append(out, shortKeyPath(p))
	}
	for _, k := range local {
		add(k)
	}
	var saved []string
	if cfg := a.config(); cfg != nil {
		for _, h := range cfg.Hosts {
			if h == nil || h.Auth.Type != "key" {
				continue
			}
			saved = append(saved, h.Auth.Key)
		}
	}
	sort.Strings(saved)
	for _, k := range saved {
		add(k)
	}
	return out
}

// expandHomePath turns the ~/... form the configuration writes into a path,
// leaving anything else alone: the chooser compares keys spelled either way.
func expandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Clean(filepath.Join(home, p[1:]))
		}
	}
	return p
}

// shortKeyPath writes a path under the home directory as ~/... (forward
// slashes, as the rest of the configuration spells it).
func shortKeyPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return expandHomePath(p)
	}
	rel, err := filepath.Rel(home, expandHomePath(p))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return expandHomePath(p)
	}
	return "~/" + filepath.ToSlash(rel)
}

// localSSHKeys is the private keys this machine keeps in ~/.ssh, the usual
// names first in that order, then any other private key file there.
func localSSHKeys() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	var out []string
	for _, name := range privateKeyNames(filepath.Join(home, ".ssh")) {
		out = append(out, "~/.ssh/"+name)
	}
	return out
}

// privateKeyNames lists the private key files in dir: the names ssh itself
// tries first, then any other key file. Public keys and ssh's own files
// (config, known_hosts, authorized_keys) are not keys to connect with.
func privateKeyNames(dir string) []string {
	var names []string
	seen := map[string]bool{}
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa", "id_dsa"} {
		if looksLikePrivateKey(filepath.Join(dir, name)) {
			names = append(names, name)
			seen[name] = true
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return names
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || seen[name] || strings.HasSuffix(name, ".pub") {
			continue
		}
		switch name {
		case "config", "known_hosts", "known_hosts.old", "authorized_keys":
			continue
		}
		if looksLikePrivateKey(filepath.Join(dir, name)) {
			names = append(names, name)
			seen[name] = true
		}
	}
	return names
}

// looksLikePrivateKey reports whether path is a file holding a PEM / OpenSSH
// private key: a stray text file must never be offered as one.
func looksLikePrivateKey(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 128)
	n, _ := f.Read(buf)
	return strings.Contains(string(buf[:n]), "PRIVATE KEY")
}

// connectTemp dials an address the human typed without saving it: the daemon
// keeps a temporary record under the readable name user@host:port, the tab
// carries the spec, and nothing reaches the vault. auth is what the human
// chose in the chooser (a key path, or a password kept in memory).
func (a *App) connectTemp(t quickTarget, auth config.Auth) {
	if a.client() == nil {
		a.flash = tr("agent 未就绪")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	h := &config.Host{
		User: t.user,
		Addr: net.JoinHostPort(t.host, t.port),
		Auth: auth,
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
		return tr("Enter 选择认证方式后连接，不保存 · + 保存为配置")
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

// English text of the start page's authentication chooser. It lives beside the
// feature (the same init pattern as lang_ai_participation.go) and never
// replaces an entry already in enCatalog.
func init() {
	catalog := map[string]string{
		"Enter 选择认证方式后连接，不保存 · + 保存为配置": "Enter to choose how to authenticate, without saving · + saves it as a configuration",
		"选择认证方式": "Choose authentication",
		"先选一种认证方式再连接：一把私钥，或一个密码。临时连接不保存，密码只留到这次会话结束。": "Choose how to authenticate before connecting: a private key, or a password. A temporary connection is not saved, and the password stays only for this session.",
		"这台机器的 ~/.ssh 里没有找到私钥，直接填写私钥路径。":              "No private key was found in ~/.ssh on this machine; type the key path.",
		"用这把私钥连接":        "Connect with this key",
		"用这个密码连接":        "Connect with this password",
		"先选一把私钥，或填写私钥路径": "Pick a private key, or type its path",
	}
	for k, v := range catalog {
		if _, ok := enCatalog[k]; !ok {
			enCatalog[k] = v
		}
	}
}
