package gui

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
)

// serverEntry is one server the window can switch to: a server this device has
// paired with (servers.json, read through pairing.LoadServers) or this
// machine's embedded server. The connection behind it is a serverConn, so the
// views never know whether it is the placeholder or the mux client.
type serverEntry struct {
	ID   string
	Name string
	Addr string
	// Kind is "local" for the embedded server, "tls" for a paired one.
	Kind string
	Caps []string
	// The pairing record (pairing.Server): the server's own id, the device
	// this machine became when it paired, and when that happened. The server
	// page's open row shows them; the embedded server has none.
	ServerID   string
	DeviceID   string
	DeviceName string
	PairedAt   time.Time
	conn       serverConn
}

// localServerID is the embedded server's entry id. It is the zero-configuration
// path and the list's built-in entry: this machine's own server is always the
// first row of the registry, next to the paired (remote) servers — one server
// among the others, not a fallback shown only when nothing has been paired.
const localServerID = "local"

// serverKey is the stable id of a paired server entry: the server's own id
// when it gave one, else its address (which is what pairing upserts on).
func serverKey(s pairing.Server) string {
	if s.ServerID != "" {
		return "srv:" + s.ServerID
	}
	return "tls:" + s.Addr
}

// localServerEntry is this machine's server. In the window it is a real mux
// connection to the local IPC endpoint (the same serverClient a paired server
// gets, dialed on a different endpoint); a headless window with no endpoint
// configured keeps the old always-connected placeholder.
func (a *App) localServerEntry() serverEntry {
	e := serverEntry{
		ID:   localServerID,
		Name: tr("本机内嵌"),
		Kind: "local",
	}
	if a.opts.Endpoint.Addr == "" {
		e.conn = &placeholderConn{state: ConnConnected}
		return e
	}
	e.conn = a.localClient()
	return e
}

// loadServers fills the window's server registry. This machine's embedded
// server is always the first entry — the built-in server of the list — and the
// servers in servers.json (the paired remote ones) follow it: every server the
// window can talk to is one row of the same list, whether it is built in or
// reached over TLS.
//
// A reload (after pairing or 解除配对) keeps the connections the entries
// already had: the server that is in front keeps its live connection instead
// of being redialed because a second server was added next to it. A server
// that was paired again (new DeviceID or PairedAt) does not inherit the old
// connection: the old session still holds the old device identity, so the new
// device key only takes effect on a fresh dial.
func (a *App) loadServers() {
	old := make(map[string]serverEntry, len(a.servers))
	for _, e := range a.servers {
		if e.conn != nil {
			old[e.ID] = e
		}
	}
	// sameConn hands back the connection an entry with this id, address and
	// pairing record already had, so a reload does not drop it.
	sameConn := func(e serverEntry) serverConn {
		o, ok := old[e.ID]
		if !ok || o.Addr != e.Addr || o.Kind != e.Kind {
			return e.conn
		}
		if o.DeviceID != e.DeviceID || !o.PairedAt.Equal(e.PairedAt) {
			// Paired again: the old session holds the old device identity.
			return e.conn
		}
		return o.conn
	}
	entries := make([]serverEntry, 0, 4)
	// The embedded server is always in the list, first: it is the built-in one,
	// not a fallback for "nothing paired yet" (servers_store.go: localServerID).
	local := a.localServerEntry()
	local.conn = sameConn(local)
	entries = append(entries, local)
	if dir, err := appdir.Dir(); err == nil {
		// A missing servers.json is an empty list (pairing.LoadServers says so
		// with a nil error); an error here is a file that exists and cannot be
		// read or parsed, and the paired servers would otherwise vanish
		// silently, so it is worth the one line.
		sf, err := pairing.LoadServers(dir)
		if err != nil {
			log.Printf("hufu-ssh: %s: %v", pairing.ServersPath(dir), err)
			// The window keeps working on the embedded server, and the failure
			// is said out loud: the status band and the server manager's banner
			// both show it (statusband.go, servers.go).
			a.serversErr = fmt.Sprintf("%s: %v", pairing.ServersPath(dir), err)
		}
		if err == nil {
			for _, s := range sf.Servers {
				id := serverKey(s)
				e := serverEntry{
					ID:         id,
					Name:       s.Addr,
					Addr:       s.Addr,
					Kind:       "tls",
					Caps:       append([]string(nil), s.Caps...),
					ServerID:   s.ServerID,
					DeviceID:   s.DeviceID,
					DeviceName: s.DeviceName,
					PairedAt:   s.PairedAt,
					conn:       newRemoteConnFor(id, s.Addr),
				}
				e.conn = sameConn(e)
				entries = append(entries, e)
			}
		}
	}
	a.servers = entries
	if a.serverIndex(a.curServer) < 0 {
		a.curServer = entries[0].ID
		a.syncCurrentScoped()
	}
}

// serverIndex is the entry's place in a.servers, or -1 when it is not there.
func (a *App) serverIndex(id string) int {
	if id == "" {
		return -1
	}
	for i := range a.servers {
		if a.servers[i].ID == id {
			return i
		}
	}
	return -1
}

// currentServer is the server the pages speak to (the "current server").
//
// A nil registry means the window has not read servers.json yet, and a window
// starts on the embedded server — the zero-configuration path (invariant 1),
// which is what every fixture that never calls loadServers gets too. An
// empty but non-nil registry is a window with no server at all: that is the
// guidance-card state, not an error.
func (a *App) currentServer() *serverEntry {
	if a.servers == nil {
		e := a.localServerEntry()
		return &e
	}
	if i := a.serverIndex(a.curServer); i >= 0 {
		return &a.servers[i]
	}
	return nil
}

// connState is the state the band, the picker and the page guards read: the
// current server's, or ConnNoServer when the window has none.
func (a *App) connState() ConnState {
	if e := a.currentServer(); e != nil {
		return e.conn.State()
	}
	return ConnNoServer
}

// selectServer makes id the current server. Switching never closes a page or a
// session tab: each server keeps its own workspace (W4-B), so this only moves
// the pointer here.
func (a *App) selectServer(id string) {
	if a.serverIndex(id) < 0 {
		return
	}
	// The 服务端 page belongs to no server: it is this device's own list of
	// them (servers.json), so making a server current from that page leaves
	// it in front — the list stays where it was and the 当前 mark moves to the
	// new row. Every other page goes with its server (workspace.go).
	keepServerPage := a.activePage == pageServer
	if a.curServer != id {
		// Where the server we are leaving was: its tab, its page, its open
		// rows stay with it (workspace.go).
		a.saveWorkspace()
	}
	a.curServer = id
	// The window-wide handles of the per-server state (a.ops) follow the server
	// in front; the rest of the state is restored by the workspace below.
	a.syncCurrentScoped()
	// To where this server was the last time; a server never visited starts on
	// its first session tab, or its home page. The page tabs it had come back
	// with it; one it may not open here stays out while this server is in
	// front and is not dropped from the window (W8 UI-5).
	a.restoreWorkspace(id)
	a.pages = a.allowedPages(a.pages)
	if keepServerPage {
		if !a.pageOpen(pageServer) {
			a.pages = append(a.pages, pageServer)
		}
		a.activePage = pageServer
	}
	// A paired remote server is dialed when it becomes the current one; the
	// embedded server needs no dial (its local IPC path is the attach stream).
	if e := a.currentServer(); e != nil {
		a.connectRemote(*e)
	}
	a.invalidate()
}

// useLocalServer selects the embedded server. It is the guidance card's
// one-click path for the defensive state of an empty registry (loadServers
// always keeps the embedded entry first, so in a real window the entry is
// already there and this is only a walk to it); it puts the entry in when the
// list does not have it, and selects it.
func (a *App) useLocalServer() {
	if a.serverIndex(localServerID) < 0 {
		a.servers = append(a.servers, a.localServerEntry())
	}
	a.selectServer(localServerID)
}

// connectRemote dials a paired remote server off the main thread. The dial and
// the hello are internal/ipc's (the pin, the device certificate, the
// negotiation); what comes back lands in the connection the picker, the status
// band and the capability gates read.
func (a *App) connectRemote(e serverEntry) {
	rc, ok := e.conn.(*serverClient)
	if !ok {
		return
	}
	if st := rc.State(); st == ConnConnected || st == ConnLocked || st == ConnReconnecting {
		return
	}
	// An explicit retry (the band's 重连, a server switch, startup) starts the
	// backoff over: the human asked, so the first pause is the short one again.
	rc.resetRetry()
	if e.Kind == "local" {
		a.connectLocal(rc)
		return
	}
	a.dialRemote(e)
}

// dialRemote is one dial attempt. When it ends offline the connection retries
// itself after the backoff (2s, 5s, then 15s) for as long as the server is the
// one in front — a server the human is not looking at is not dialed in a loop.
func (a *App) dialRemote(e serverEntry) {
	rc, ok := e.conn.(*serverClient)
	if !ok {
		return
	}
	rc.set(ConnReconnecting, "", nil, "", false)
	a.invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteDialTimeout)
		defer cancel()
		err := rc.Connect(ctx, a)
		a.onMain(func() {
			if err != nil && rc.State() == ConnOffline && e.ID == a.curServerID() {
				rc.scheduleRetry(func() { a.dialRemote(e) })
			}
			a.invalidate()
		})
	}()
}

// backoffFor is the pause before the n-th retry (0-based): 2s, 5s, then 15s
// for as long as it stays offline.
func backoffFor(n int) time.Duration {
	switch {
	case n <= 0:
		return 2 * time.Second
	case n == 1:
		return 5 * time.Second
	}
	return 15 * time.Second
}

// canReconnect reports whether the status band should offer a retry for the
// server in front: a paired remote server that is not connected can always be
// dialed again.
func (a *App) canReconnect() bool {
	e := a.currentServer()
	if e == nil {
		return false
	}
	return a.canReconnectEntry(*e)
}

// canReconnectEntry is the same question for one entry: what the open row's
// 重连 in the 服务端 page asks about, which may be a server that is not in
// front. A locked vault is a live connection — the server answers, it just
// refuses writes — so dialing again would change nothing (connectRemote
// returns on ConnLocked too): no 重连 button for it, the band offers 解锁
// instead.
func (a *App) canReconnectEntry(e serverEntry) bool {
	rc, ok := e.conn.(*serverClient)
	if !ok {
		return false
	}
	switch rc.State() {
	case ConnConnected, ConnReconnecting, ConnLocked:
		return false
	}
	return true
}

// redialRemote dials the paired server at addr again, but only while it is
// still the one in front: a server the human left is not dialed in the
// background.
func (a *App) redialRemote(addr string) {
	e := a.currentServer()
	if e == nil || e.Addr != addr {
		return
	}
	a.dialRemote(*e)
}
