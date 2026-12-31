package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestPageUsableTable locks the state × page matrix of the server/client
// window: a page may not show its normal content while the window has no server
// or the device is not authenticated, and the approval inbox answers nothing
// while the server's vault is locked or the versions disagree. Every refusal
// carries a note, so "cannot connect" is drawn as a sentence and never as an
// empty list.
func TestPageUsableTable(t *testing.T) {
	setLanguage("zh")
	// Client-local pages only touch this machine: no server state may gate
	// them, or the settings page could never be opened to add the server that
	// is missing (the guidance card's own button would be dead). The 服务端
	// page is one of them: it manages servers.json, so it is the entrance to a
	// server and never gated on one.
	for _, p := range []string{pageSettings, pageServer, pageCompleter, pageHelp} {
		if !pageClientLocal(p) {
			t.Fatalf("%s must be client-local", p)
		}
		for _, st := range allStates() {
			if ok, note := pageUsable(p, st); !ok || note != "" {
				t.Fatalf("%s in state %d: ok=%v note=%q, want it usable with no note", p, st, ok, note)
			}
			if pageReadOnly(p, st) {
				t.Fatalf("%s in state %d must never be read-only: it writes nothing to a server", p, st)
			}
		}
	}
	// Server-backed pages.
	for _, p := range []string{pageServers, pageOps, pagePolicy, pageActivity, pageCopilot} {
		if ok, note := pageUsable(p, ConnConnected); !ok || note != "" {
			t.Fatalf("connected %s: ok=%v note=%q, want ok with no note", p, ok, note)
		}
		for _, st := range []ConnState{ConnNoServer, ConnUnauth} {
			if ok, note := pageUsable(p, st); ok || note == "" {
				t.Fatalf("%s in state %d: ok=%v note=%q, want the state's own view with a note", p, st, ok, note)
			}
		}
		for _, st := range []ConnState{ConnOffline, ConnReconnecting, ConnVersionMismatch, ConnLocked} {
			if ok, _ := pageUsable(p, st); !ok {
				t.Fatalf("%s in state %d: the last snapshot stays readable", p, st)
			}
			if !pageReadOnly(p, st) {
				t.Fatalf("%s in state %d must be read-only", p, st)
			}
		}
	}
	for _, st := range []ConnState{ConnLocked, ConnVersionMismatch} {
		if ok, note := pageUsable(pageInbox, st); ok || note == "" {
			t.Fatalf("inbox in state %d: ok=%v note=%q, want the no-answer note", st, ok, note)
		}
	}
}

// allStates is every connection state the window can be in.
func allStates() []ConnState {
	return []ConnState{ConnNoServer, ConnConnected, ConnOffline, ConnUnauth, ConnReconnecting, ConnVersionMismatch, ConnLocked}
}

// TestNoServerBandIsGuidanceCard is the rule the whole design leans on: with no
// server at all the window draws the state band's guidance card — what is
// wrong and the way out (the embedded server) — not an empty page.
func TestNoServerBandIsGuidanceCard(t *testing.T) {
	a := readyApp()
	// An empty (non-nil) registry is a window with no server at all; a nil one
	// is the embedded-server default (servers_store.go).
	a.servers = []serverEntry{}
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"还没有服务端", "使用本机内嵌", "添加服务端…"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the no-server band: %v", want, tt.Texts())
		}
	}
	if tt.HasText("已连接 ") {
		t.Fatalf("no server must not draw the connected line: %v", tt.Texts())
	}
	// The picker says the same thing in the menu row: there is no current
	// server.
	if _, ok := tt.Find("切换服务端：未选服务端"); !ok {
		t.Fatalf("the menu row picker does not name the missing server: %v", tt.Texts())
	}
}

// TestNoServerGuidanceLeadsToTheEmbeddedServer: the guidance card's first
// button really adds the embedded server and selects it, so the way out is a
// button and not a sentence.
func TestNoServerGuidanceLeadsToTheEmbeddedServer(t *testing.T) {
	a := readyApp()
	a.servers = []serverEntry{}
	tt := ui.NewTester(a.view, 1000, 700)
	if err := tt.Click("使用本机内嵌"); err != nil {
		t.Fatalf("clicking the guidance card's button: %v", err)
	}
	if a.curServer != localServerID {
		t.Fatalf("curServer = %q, want %q", a.curServer, localServerID)
	}
	if got := a.connState(); got != ConnConnected {
		t.Fatalf("connState after using the embedded server = %d, want connected", got)
	}
	if tt.HasText("还没有服务端") {
		t.Fatalf("the guidance card stayed after choosing the embedded server: %v", tt.Texts())
	}
	// Connected draws no band: the guidance card is gone and the picker names
	// the server that is now live.
	if _, ok := tt.Find("切换服务端：本机内嵌"); !ok {
		t.Fatalf("the picker does not name the embedded server: %v", tt.Texts())
	}
}

// TestConnectedDrawsNoBand: a connected server takes no room — the picker's
// coloured glyph says it is live, and the band is only the place a state that
// needs saying goes. A fresh window is connected to the embedded server
// (a nil registry), the zero-configuration path.
func TestConnectedDrawsNoBand(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	if tt.HasText("连接状态带") || tt.HasText("还没有服务端") || tt.HasText("使用本机内嵌") {
		t.Fatalf("a connected window must draw no status band: %v", tt.Texts())
	}
	if _, ok := tt.Find("切换服务端：本机内嵌"); !ok {
		t.Fatalf("the picker does not name the current server: %v", tt.Texts())
	}
}

// TestOfflineBandShowsTheReason: an offline server says why in the band, and
// the state's own sentence — never a bare "connection failed".
func TestOfflineBandShowsTheReason(t *testing.T) {
	a := readyApp()
	a.servers = []serverEntry{{
		ID: "tls:10.0.0.5:7443", Name: "10.0.0.5:7443", Addr: "10.0.0.5:7443", Kind: "tls",
		conn: &placeholderConn{state: ConnOffline, reason: "dial tcp 10.0.0.5:7443: connect: connection refused"},
	}}
	a.curServer = a.servers[0].ID
	tt := ui.NewTester(a.view, 1000, 700)
	for _, want := range []string{"离线", "connection refused"} {
		if !tt.HasText(want) {
			t.Fatalf("offline band missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("还没有服务端") {
		t.Fatalf("an offline server is not a missing server: %v", tt.Texts())
	}
}

// TestSettingsScopeSwitch: the settings page carries the 本客户端 | 本服务端
// switch, and the server side is read-only facts about the current server.
func TestSettingsScopeSwitch(t *testing.T) {
	a := readyApp()
	a.servers = []serverEntry{a.localServerEntry()}
	a.curServer = localServerID
	a.activePage = pageSettings
	tt := ui.NewTester(a.view, 1200, 800)
	for _, want := range []string{"本客户端", "本服务端"} {
		if !tt.HasText(want) {
			t.Fatalf("scope switch missing %q: %v", want, tt.Texts())
		}
	}
	// The server side names the current server and its state.
	a.settingsScope = scopeServer
	tt = ui.NewTester(a.view, 1200, 800)
	for _, want := range []string{"本设备权能", "已连接", "本机内嵌"} {
		if !tt.HasText(want) {
			t.Fatalf("server scope missing %q: %v", want, tt.Texts())
		}
	}
}

// TestStateGuidanceIsNeverBare: every state has a sentence of its own, so a
// missing reason still names what is wrong and what to do.
func TestStateGuidanceIsNeverBare(t *testing.T) {
	setLanguage("zh")
	for _, st := range []ConnState{ConnNoServer, ConnOffline, ConnUnauth, ConnReconnecting, ConnVersionMismatch, ConnLocked} {
		if stateGuidance(st) == "" {
			t.Fatalf("state %d has no guidance sentence", st)
		}
		if stateLabel(st) == "" {
			t.Fatalf("state %d has no label", st)
		}
	}
	if stateGuidance(ConnConnected) != "" {
		t.Fatal("the connected state has no guidance to show")
	}
}

// TestPageGateDrawsTheStateNotAnEmptyList: the state table gates every page
// (pages.go pageView). With no server the 服务器 page draws the guard sentence
// instead of an empty list; with a connected server the page draws as before.
func TestPageGateDrawsTheStateNotAnEmptyList(t *testing.T) {
	a := readyApp()
	a.servers = []serverEntry{}
	a.activePage = pageServers
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("还没有服务端：先添加服务端，或直接用本机内嵌。") {
		t.Fatalf("the guard sentence is missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("新建分组"); ok {
		t.Fatalf("the empty page still drew its own controls: %v", tt.Texts())
	}

	// Connected (the embedded-server default) the page is the page.
	b := readyApp(demoHosts...)
	b.activePage = pageServers
	tb := ui.NewTester(b.view, 1000, 700)
	if tb.HasText("还没有服务端：先添加服务端，或直接用本机内嵌。") {
		t.Fatalf("a connected window must not draw the guard: %v", tb.Texts())
	}
	if _, ok := tb.Find("新建分组"); !ok {
		t.Fatalf("the servers page did not draw: %v", tb.Texts())
	}
}

// TestGuidanceCardOpensTheServerPage: the no-server band's "添加服务端…"
// button must land where a server is actually paired: the 服务端 page, with its
// pairing form unfolded. The settings page's 本服务端 half is read-only (it has
// no way to add a server), and the 服务端 page is client-local, so the page
// gate can never turn the button into a guard sentence.
func TestGuidanceCardOpensTheServerPage(t *testing.T) {
	a := readyApp()
	a.servers = []serverEntry{}
	tt := ui.NewTester(a.view, 1000, 700)
	if err := tt.Click("添加服务端…"); err != nil {
		t.Fatalf("clicking the guidance card's add-server button: %v", err)
	}
	if a.activePage != pageServer || !a.pageOpen(pageServer) {
		t.Fatalf("the add-server button landed on %q (pages=%v), want the 服务端 page", a.activePage, a.pages)
	}
	if !a.srvAdd {
		t.Fatal("the 服务端 page opened without unfolding its pairing form")
	}
	if a.pageOpen(pageSettings) {
		t.Fatalf("添加服务端… still opened the settings page: pages=%v", a.pages)
	}
	tt.Frame()
	for _, want := range []string{"配对", "取消"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the pairing form is missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("本客户端") {
		t.Fatal("the settings page was drawn instead of the 服务端 page")
	}
}
