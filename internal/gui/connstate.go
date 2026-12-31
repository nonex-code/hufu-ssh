package gui

// ConnState is how the window shows one server connection. The status band and
// the server picker read it, and a page never paints an empty list while the
// state is not ConnConnected: every state has its own view instead (the design
// table "状态×页面矩阵", #112).
type ConnState int

const (
	// ConnNoServer is a window with no server at all to talk to: it shows the
	// guidance card, not an empty list. It is the zero value, so a fresh App
	// reports the honest state. The registry never ends up empty in a real
	// window — loadServers always puts the embedded server first — so this is
	// the state of a defensive, emptied registry (pageUsable still gates on it).
	ConnNoServer ConnState = iota
	ConnConnected
	ConnOffline
	ConnUnauth
	ConnReconnecting
	ConnVersionMismatch
	ConnLocked
)

// serverConn is the narrow seam between the window and one server connection.
// W4-A ships only placeholderConn (no dial, no TLS): the mux client in
// internal/ipc fills this interface in later, and nothing in the views has to
// change when it does.
type serverConn interface {
	// State is the connection state the band shows.
	State() ConnState
	// Reason is the error the state came from. It is shown in the band
	// instead of a generic "connection failed".
	Reason() string
	// Pending is the number of approvals waiting for an answer.
	Pending() int
}

// approvalAnswerer is a connection that can answer an approval itself: a
// remote server connection does (its mux session), the embedded one answers
// through the local attach stream (a.decider in app.go).
type approvalAnswerer interface {
	// Owns reports whether the approval came in on this connection.
	Owns(id string) bool
	// Answer sends one decision, allow or deny.
	Answer(id string, allow bool) error
}

// placeholderConn is the W4-A implementation of serverConn: the state is held
// in the struct and written by the window (or a test), never by a network
// call. When the real connection lands, its state machine replaces this type
// and nothing else moves.
type placeholderConn struct {
	state   ConnState
	reason  string
	pending int
}

func (p *placeholderConn) State() ConnState { return p.state }
func (p *placeholderConn) Reason() string   { return p.reason }
func (p *placeholderConn) Pending() int     { return p.pending }

// stateLabel is the short name of a state: the picker's menu rows and the
// status band's title.
func stateLabel(s ConnState) string {
	switch s {
	case ConnConnected:
		return tr("已连接")
	case ConnOffline:
		return tr("离线")
	case ConnUnauth:
		return tr("未认证")
	case ConnReconnecting:
		return tr("重连中")
	case ConnVersionMismatch:
		return tr("版本不匹配")
	case ConnLocked:
		return tr("vault 已锁")
	}
	return tr("未选服务端")
}

// stateGuidance is what the band says for a state when the connection gave no
// reason of its own: one sentence that names what is wrong and what can still
// be done. Never "连接失败".
func stateGuidance(s ConnState) string {
	switch s {
	case ConnNoServer:
		return tr("还没有服务端：单机使用可直接用本机内嵌，或添加一台远端服务端。")
	case ConnOffline:
		return tr("连不上这台服务端；页面显示的是上次的数据（只读）。")
	case ConnUnauth:
		return tr("这台设备还没有通过服务端认证：先配对，或检查设备是否被吊销。")
	case ConnReconnecting:
		return tr("正在重连服务端…")
	case ConnVersionMismatch:
		return tr("客户端与服务端的协议版本不兼容；版本信息见服务端。")
	case ConnLocked:
		return tr("服务端的 vault 已锁：只能读状态，写操作要等服务端解锁。")
	}
	return ""
}

// pageClientLocal reports whether a page only touches this machine: its
// content is this client's own state (gui.json, local history, the help text),
// so no server state may gate it — not even "no server at all" (ownership table
// #110 D2). It is also the only way back into the settings page to add a
// server, so gating it would make the guidance card's own button dead.
//
// The 服务端 page (pageServer) is client-local for the same reason and one
// more: it manages servers.json — the list of servers this device has paired
// with — so it is the one entrance to a server that works with no server at
// all, offline, or with the vault locked.
func pageClientLocal(page string) bool {
	switch page {
	case pageSettings, pageServer, pageCompleter, pageHelp:
		return true
	}
	return false
}

// pageUsable answers whether a page may render its normal content in this
// state, and what it says instead when it may not. A false answer means the
// page draws the state's own view (guidance card, sign-in card, version card)
// — never an empty list. It is a pure function so the whole table is testable
// without a window.
func pageUsable(page string, s ConnState) (bool, string) {
	if pageClientLocal(page) {
		return true, ""
	}
	switch s {
	case ConnConnected:
		return true, ""
	case ConnNoServer:
		return false, tr("还没有服务端：先添加服务端，或直接用本机内嵌。")
	case ConnUnauth:
		return false, tr("这台设备还没有通过服务端认证：先配对，或检查设备是否被吊销。")
	case ConnVersionMismatch:
		if page == pageInbox {
			return false, tr("版本不匹配：不能作答审批。")
		}
		return true, ""
	case ConnLocked:
		if page == pageInbox {
			return false, tr("服务端 vault 已锁：不能作答审批。")
		}
		return true, ""
	}
	return true, ""
}

// pageReadOnly answers whether the page's write actions must be disabled in
// this state: the snapshot a page shows while offline or locked is readable
// but never a place to write from. A client-local page writes nothing to a
// server, so it is never held back by one.
func pageReadOnly(page string, s ConnState) bool {
	if pageClientLocal(page) || s == ConnConnected {
		return false
	}
	return true
}
