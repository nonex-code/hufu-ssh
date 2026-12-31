// Package gui is the desktop front end: a mygo window that is a mux client of
// a server (this machine's server over the local IPC endpoint, a paired server
// over TLS, or one started on demand) — the same frames and the same op table
// the browser and a paired client speak. The window holds no credentials: the
// vault lives with the server process.
package gui

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/config"

	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/update"
)

// Options configures the window.
type Options struct {
	VaultPath string
	Endpoint  ipc.Endpoint
	Version   string
}

type flashStyle int

const (
	flashInfo flashStyle = iota
	flashWarning
	flashSuccess
)

type phase int

const (
	phaseLocked phase = iota
	phaseUnlocking
	phaseReady
)

// App is the window's state. Views read it on the main thread; goroutines
// change it through the mutex and then ask for a frame.
type App struct {
	opts Options

	win   *mygo.Window
	popup *mygo.Window
	quit  chan struct{}

	mu         sync.Mutex
	phase      phase
	needsVault bool
	errMsg     string
	// data is what the window read from each server: its hosts, the audit
	// trail path and the tail read from it, and its user runbooks, keyed by
	// registry entry id (serverdata.go).
	data    map[string]*serverData
	copied  bool
	pending []proto.Approval

	// main-thread only
	password string
	confirm  string

	// Terminal tabs. Main thread only. One tab is one session: a split is
	// between tabs (a.split, split.go), not inside one.
	tabs      []*terminalTab
	activeTab int // -1 shows the start page
	// split is the two-pane split of the content area (split.go): nil is the
	// single pane, and focusQuick asks the new-tab page to put the keyboard in
	// its quick-connect field on the next frame (the pane a split just
	// opened). Main thread only, like the tabs.
	split      *tabSplit
	focusQuick bool
	// crashAtStart is when the crash log was last written before this launch,
	// when that was recent: the start page says the last run ended badly
	// (crash.go). Guarded by the mutex.
	crashAtStart time.Time
	nextTab      int // id allocator for tabs
	// refocusTerm asks the frame being built to give the active tab's
	// terminal the keyboard (issue #20): a click on a toolbar button or a
	// tab, or the terminal coming back into view, moves or replaces the
	// element mygo's focus was on. terminalBody consumes it and view()
	// clears it at the end of the frame, so it never lingers.
	refocusTerm bool
	// refocusNext keeps a request made DURING a frame's build (a pane switch
	// from a pointer press, split.go) alive for the next frame's build: the
	// frame's end would otherwise clear it before the terminal was built with
	// it (issue #20).
	refocusNext bool
	// Tab row overflow (issue #33): where the row is scrolled to, what the last
	// frame showed there (to bring the active tab into view when the tab or the
	// width changes, without fighting the user's own scrolling), and the last
	// frame's layout.
	tabScroll ui.ScrollState
	tabShown  tabRowShown
	tabRow    tabRowLayout
	// tabDrop is the insertion point while an open tab is being dragged.
	tabDrop tabDropTarget

	// Connection editor. Main thread only.
	editor    *mygo.Window
	editAlias string
	editErr   string
	saving    bool
	draft     editorDraft

	// Quick connect and import, on the start page.
	quick      string
	flash      string
	flashStyle flashStyle
	// model detection feedback, only shown in AI settings page.
	modelDetectMsg string
	modelDetectOK  bool
	connectOnSave  bool

	// The connection form's test button state. Main thread only.
	testing bool
	testMsg string
	testOK  bool

	// prefs is the appearance the user chose; main thread only, like the
	// settings page it edits. The page's own state lives here, not on a tab or
	// in a window: the pages are tabs of the main window now (pages.go).
	//
	// The server is the one source of these preferences (prefs_server.go):
	// a.prefs is the mirror of the snapshot settings_get answers with, and
	// changing one writes it back with settings_set before it is put into
	// effect. prefsMsg is the last answer of that page (why it could not be
	// saved, or that it is read-only here) and prefsSyncedRC is the connection
	// a.prefs was last read from, so a switch to another server refreshes it.
	prefs         themePrefs
	prefsMsg      string
	prefsSyncedRC *serverClient
	settingsTab   string
	// The server registry and the current server (servers_store.go): the one
	// place the window says which server it is talking to. The picker in the
	// menu row and the status band under the tab row read them; pages switch
	// with the current server. Main thread only.
	servers   []serverEntry
	curServer string
	// settingsScope is which half of the settings page is shown: this client
	// or the current server (settings_scope.go). Main thread only.
	settingsScope string
	// The 服务器 page's own state: which row is open in its list, the pairing
	// form under the header (open flag, the two fields, its last note and the
	// pairing in flight) and which row's 解除配对 is armed for a second click
	// (MEMORY #2: one row open at a time; a destructive action asks twice).
	// The list itself is this device's (servers.json), not one server's, so
	// this state stays window-wide; the open row is kept per server in the
	// workspace.
	// Main thread only, like the pages it belongs to.
	srvOpen    string
	srvAdd     bool
	srvURL     string
	srvName    string
	srvNote    string
	srvNoteErr bool
	srvPairing bool
	srvUnpair  string
	// srvPair is the pairing client the server page's form calls: nil means
	// pairing.PairClient. A test hands in its own so no server is needed.
	srvPair func(dir, rawURL, deviceName string, now time.Time) (pairing.Server, error)
	// The approval inbox's open row and its own last note. Main thread only.
	inboxOpen string
	inboxNote string
	// workspaces is what each server remembers: its tab, its page, its open
	// rows (workspace.go). Main thread only.
	workspaces map[string]*workspace
	// unlockNote is the last thing the band said about unlocking or locking
	// the server's vault. Main thread only.
	unlockNote string
	// unlockPrompt shows the passphrase row under a locked remote vault, and
	// unlockPass is what the human typed (cleared the moment it is sent).
	unlockPrompt bool
	unlockPass   string
	// pendingOwner says which server each waiting approval came in on (its
	// entry id; "" is the embedded one). The inbox, the popup and decide() all
	// read it, so an approval of one server is never answered on another one's
	// connection (W8 UI-1). Guarded by mu, like pending.
	pendingOwner map[string]string
	// answeredNote is the last "already answered by …" line the inbox shows
	// (approval_closed carries who answered). Main thread only.
	answeredNote string
	// The 脚本库 page (issue #37). Main thread only: its state lives on the
	// App, not on a session tab, because the page acts on the host its
	// selector names. One state per server (opss), and ops is the one of the
	// server in front — the same pointer, refreshed when the server switches
	// (workspace.go: a server's status document and its library view are its
	// own).
	ops  *opsState
	opss map[string]*opsState
	// The 命令策略 page's form (#962). Main thread only.
	policyUI policyUIState
	// The editable 本服务端 half of the settings page: the drafts of its fields
	// and the last note of each section (settings_server.go). Main thread only.
	srvSet serverSettingsUI
	// The cluster sections of the 资产 page (cluster M1): one state per server
	// (clusterSts, keyed by registry entry id), and the one-host health read
	// its monitor goes through — nil means the real client.Call, a test hands
	// in its own.
	clusterSts   map[string]*clusterState
	clusterFetch func(ctx context.Context, host string) (health.Snapshot, error)
	// clusterRun is the 运行 panel's run seam: nil means cluster.Run against
	// the agent endpoint, a test hands in its own so no daemon is needed.
	clusterRun clusterRunFunc
	serversErr string
	hostKeyWin *mygo.Window
	hostKeyReq *hostKeyRequest
	// monRange and monCollapsed are the monitor panel's range and folded
	// card groups; saved in gui.json with the geometry.
	monRange     string
	monCollapsed map[string]bool
	// cmdEng is the registry of client-side commands (xup/xdn, later a
	// Markdown viewer or a completer); cmdHandlers are the handlers registered
	// before it is first built. Main thread only.
	cmdOnce     sync.Once
	cmdEng      *termcmd.Engine
	cmdHandlers []termcmd.Handler
	// complete is the history store behind the command completer, opened on
	// first use (completeStore); completerWin and completerUI are its
	// management window. The history lives on the server now
	// (completer_server.go): the store the window uses is the server's behind
	// a temporary cache. Main thread only.
	complete     completerStore
	completeOnce sync.Once
	completerUI  completerUI
	// pages are the page tabs open beside the sessions, in the order they
	// were opened, and activePage is the page in front ("" = the content area
	// shows the sessions). detached are the tabs torn out into windows of
	// their own, and newWindowFn is how one is made (nil → mygo.NewWindow; a
	// headless test hands in its own). Main thread only, like the tabs.
	pages       []string
	activePage  string
	detached    []*detachedWindow
	newWindowFn func(mygo.WindowOptions) *mygo.Window
	// pendingTear is a tab dragged out this frame: the tab row finishes
	// building before the tab leaves a.tabs.
	pendingTear *tearOff
	// editFromTemp is the temporary alias the open connection form was
	// prefilled from, so it can warn that the password is about to leave
	// memory for the vault. Empty for every other way into the form.
	editFromTemp string
	authWin      *mygo.Window
	authReq      *authRequest
	confirmWin   *mygo.Window
	confirmReq   *confirmRequest
	pickWin      *mygo.Window
	pickReq      *pickRequest
	mfaWin       *mygo.Window
	mfaReq       *mfaRequest
	serverQuery  string
	// hostsUI carries the server manager's tag filter, multi-selection and the
	// bulk exec/transfer dialog. Main thread only.
	hostsUI hostAssets
	// batchSts is the bulk dialog's state per server (the fields, the run in
	// flight and its report): the targets are one server's hosts, so a run and
	// its matrix belong to that server. hostsUI.batch points at the one of the
	// server in front (a.batch). Main thread only.
	batchSts map[string]*batchState
	// serversSel is the host the server manager's wide window shows in its
	// right-hand pane (the alias, "" when the list has none selected). It is
	// cleared when the host leaves the list (deleted, filtered out) or when
	// the page closes; a narrower window does not use it (its rows expand
	// under themselves instead). Main thread only.
	serversSel string
	// filesUI is the file panel's own view state (issue #35): the side the
	// keyboard acts on and whether the transfer queue is folded. It lives on
	// the App and not in terminalTab, whose size is capped at its 1024-byte
	// baseline (filePane is a value field of it). Main thread only.
	filesUI filesUIState

	// Changing the master password, inline in the settings window. Main thread
	// only.
	passwdOld    string
	passwdNew    string
	passwdAgain  string
	passwdErr    string
	passwdDone   bool
	passwdSaving bool

	// Server groups. collapsedGroups keeps the manager's sections folded; the
	// group dialog creates or renames one. Main thread only.
	collapsedGroups map[string]bool
	groupWin        *mygo.Window
	groupDlg        groupDialog

	// Update state, main thread only. The check and download run in goroutines.
	upd               *update.Release
	updChecking       bool
	updInstalling     bool
	updDone           bool
	updErr            string
	updLastCheck      time.Time
	autoCheckUpdate   bool
	autoInstallUpdate bool

	localShells []localshell.Shell

	// recent is the home page's connection history, newest first. Main thread
	// only; saved in gui.json.
	recent []recentConn

	// local is the window's connection to this machine's server (the local
	// IPC endpoint): the unlock screen's target, and the connection behind the
	// local registry entry when the window has one. Main thread only.
	local *serverClient

	// clientEnv is the machine-side half of the window (dialogs, local shells,
	// local files, the updater). nil means the desktop (defaultClientEnv), or
	// the browser stubs on js; a test may hand in its own.
	clientEnv ClientEnv

	// The Copilot: the server holds the model key and the engine, so the
	// window only remembers whether it is available and which server-side
	// conversation the next turn continues (copilot_send).
	copilotOn        bool
	aiConversationID string
	aiErr            string // non-empty when AI init failed
	aiPanel          aiPanelState
	aiStore          aiSessionSaver // saved conversations, nil in tests
	// The AI cockpit's writes into the terminal the human is looking at
	// (issue #10). The policy comes from ai.policy.terminal; these three are
	// the seams a headless window needs — it has no agent to read the policy
	// from, no dialog to ask, and no engine to open a session with.
	aiTermMode      aiTerminalMode
	approveTerminal func(host, command string) bool
	aiConfigFn      func() (*config.AIConfig, []string, bool)
	// aiToolsOnce registers the window's tool provider (see registerAITools).
	aiToolsOnce sync.Once
	// aiTermSess builds the session for one `ai` turn typed in a terminal
	// (issue #11); nil means a.aiEng.RestoreSession.
	aiTermSess     func(msgs []*model.Message, cp *window.Compaction) aiTermSession
	aiMemoryDraft  string
	aiMemoryLoaded bool
	aiMemoryMsg    string
	mcpMsg         string
	cancel         context.CancelFunc

	// Transfers run one at a time, across tabs.
	q           *transferQueue
	queueCancel context.CancelFunc
	libReady    bool
	lastTitle   string

	// copyText is swapped in tests so no system clipboard is needed.
	copyText func(string)

	// The settings pages' per-row state, main thread only: which MCP server
	// card the last 测试连接 answer belongs to and what it said (mcpTestFor /
	// mcpTestNote), and which server of the MCP list / which AI model is one
	// press away from being deleted (mcpDelFor / modelDelFor). Each answer and
	// each second confirmation is drawn in the card of the row it is about
	// (#507 P1-2⑦, #510 P2-4).
	mcpTestFor  string
	mcpTestNote string
	mcpDelFor   string
	modelDelFor string
}

// Run opens the window and blocks until the app quits.
func Run(opts Options) error {
	if opts.Endpoint.Addr == "" {
		ep, err := localDefaultEndpoint()
		if err != nil {
			return err
		}
		opts.Endpoint = ep
	}
	a := &App{
		opts:      opts,
		quit:      make(chan struct{}),
		activeTab: -1,
		q:         newTransferQueue(),
	}
	a.needsVault = needsVaultForWindow(opts.VaultPath)
	a.copyText = func(s string) {
		_ = mygo.Clipboard.Write(transfer.TextData(s))
	}

	state := loadWindowState(statePath(opts.VaultPath))
	// The appearance preferences are the server's (prefs_server.go): the local
	// gui.json no longer names them, so the window starts from the defaults and
	// takes the server's snapshot once its connection is up (maybeSyncPrefs).
	a.prefs = themePrefs{}.normalized()
	if dir, err := a.env().AppDir(); err == nil {
		// The conversations live with the server now (ai_session_* ops); the
		// local directory is only read once to import an older install.
		a.aiStore = a.newAISessionOpStore(filepath.Join(dir, "ai-sessions"))
	}
	setLanguage(a.prefs.Language)
	// The server registry: servers.json (pairing.LoadServers) plus the embedded
	// server when nothing has been paired yet.
	a.loadServers()
	// A paired remote server that is the current one is dialed at startup;
	// the embedded server needs no dial.
	if e := a.currentServer(); e != nil {
		a.connectRemote(*e)
	}
	a.recent = state.Recent
	a.autoCheckUpdate = state.autoCheckUpdates()
	a.autoInstallUpdate = state.AutoInstallUpdate
	a.updLastCheck = state.LastUpdateCheck
	a.monRange = state.MonitorRange
	a.monCollapsed = state.MonitorCollapsed
	// A saved appearance must be in effect before the first window exists.
	mygo.Theme.SetSource(mygo.ThemeSource(a.prefs.source()))
	wopts := mygo.WindowOptions{
		Title:     "hufu-ssh",
		Width:     state.Width,
		Height:    state.Height,
		X:         state.X,
		Y:         state.Y,
		MinWidth:  minWidth,
		MinHeight: minHeight,
		// The tab strip is the title bar: the native bar is hidden, and its
		// buttons stay over the strip (Windows 11 draws them, snap layouts
		// included). The view keeps clear of them via Context.TitleBar.
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: int(titleBarH),
		// A panic inside a frame is recorded (crash.go) and the frame draws a
		// short line: one bad frame must not take the window down.
		Content: ui.View(guardedView("main window view", a.view)),
	}
	// A crash record from the last run is news worth one line on the start page.
	a.noteCrashAtStart()

	a.env().CleanupOldUpdate()
	mygo.App.WhenReady(func() {
		// The app's locale is available now; resolve "follow system" again.
		setLanguage(a.prefs.Language)
		setDockIcon()
		// A saved corner is only used while a display still covers it: a
		// monitor may have been unplugged, and then the window would open
		// where nobody can see it.
		wopts.X, wopts.Y = restorePosition(wopts.X, wopts.Y, mygo.Screen.Displays())
		win := mygo.NewWindow(wopts)
		a.setWin(win)
		setWindowIcon(win)
		win.OnClose(func(e *mygo.CloseEvent) {
			a.saveGeometry()
			// Windows torn out of this one go with it (detached.go).
			a.closeDetachedAll()
			// The history store is flushed and tidied (expired rows dropped,
			// the file rewritten when it pays off) as the window closes.
			if a.complete != nil {
				_ = a.complete.Close()
				a.complete = nil
			}
			// Closing the main window is a lock: keys go, the agent stops.
			a.lock()
		})
		go a.auditLoop()
		go a.warmTerminalLibrary()
		go a.detectLocalShells()
		a.startUpdateCheck()
	})
	return mygo.App.Run()
}

func (a *App) setWin(w *mygo.Window) {
	a.mu.Lock()
	a.win = w
	a.mu.Unlock()
}

func (a *App) window() *mygo.Window {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.win
}

// geometryState is what the window writes into gui.json: the state read from
// the file first — so the keys this window does not own survive, above all the
// server's preference keys, which live in this very file on this machine's own
// server — with the geometry and the other local window keys filled in. Main
// thread only.
func (a *App) geometryState(st windowState, width, height, x, y int, maximized bool) windowState {
	if !validPosition(x, y) {
		// Minimized windows report the (-32000, -32000) sentinel. Keeping
		// the last good corner beats saving it and starting off screen.
		x, y = st.X, st.Y
	}
	st.Width, st.Height, st.X, st.Y = width, height, x, y
	st.Maximized = maximized
	st.Recent = a.recent
	st.AutoCheckUpdate = &a.autoCheckUpdate
	st.AutoInstallUpdate = a.autoInstallUpdate
	st.LastUpdateCheck = a.updLastCheck
	st.MonitorRange = a.monRange
	st.MonitorCollapsed = a.monCollapsed
	if st.Width < minWidth {
		st.Width = defaultWidth
	}
	if st.Height < minHeight {
		st.Height = defaultHeight
	}
	return st
}

// saveGeometry remembers the window for the next run.
func (a *App) saveGeometry() {
	w := a.window()
	if w == nil {
		return
	}
	width, height := w.Size()
	x, y := w.Position()
	path := statePath(a.opts.VaultPath)
	// The window writes only what belongs to this machine. The preference keys
	// of the file (theme, appearance, terminal_theme, language) belong to the
	// server's settings ops (prefs_server.go) — and on this machine's own
	// server that is the very same gui.json — so they are carried over
	// untouched instead of being rewritten from a.prefs (a second store of the
	// same choice).
	st := a.geometryState(loadWindowState(path), width, height, x, y, w.IsMaximized())
	if err := saveWindowState(path, st); err != nil {
		// Geometry is a nicety; never block closing on it.
		_ = err
	}
}

// invalidate asks for a frame. It is a no-op before the window exists, which
// is what makes the views testable headless.
func (a *App) invalidate() {
	w := a.window()
	if w == nil {
		return
	}
	mygo.RunOnMain(func() { w.Invalidate() })
}

// onMain runs fn on the main thread in the real app, and inline when there is
// no window (tests). A panic inside fn is recorded in the crash log instead of
// ending the process: these are the callbacks the agent, the dial and the
// terminal hand back to the window.
func (a *App) onMain(fn func()) {
	guarded := func() {
		defer func() {
			if r := recover(); r != nil {
				RecordCrash("onMain", r, nil)
			}
		}()
		fn()
	}
	if a.window() == nil {
		guarded()
		return
	}
	mygo.RunOnMain(guarded)
}

// --- state accessors ---------------------------------------------------------

type uiState struct {
	phase      phase
	needsVault bool
	copied     bool
	errMsg     string
	hosts      []proto.HostInfo
	groups     []string
	activity   []auditEntry
	auditPath  string
	serversErr string
	recent     []recentConn
	pending    []proto.Approval
}

func (a *App) snapshot() uiState {
	// A new connection in front means the server's preferences may be another
	// server's: pull them into the mirror (prefs_server.go). One background
	// read per connection; a headless window has nothing to repaint.
	a.maybeSyncPrefs()
	// The completer's history lives on the server too: read it once per
	// connection (completer_server.go).
	a.maybeLoadCompleter()
	a.mu.Lock()
	defer a.mu.Unlock()
	var groups []string
	if cfg := a.config(); cfg != nil {
		groups = append(groups, cfg.Defaults.Groups...)
	}
	cur := a.curServerID()
	return uiState{
		phase:      a.phase,
		needsVault: a.needsVault,
		copied:     a.copied,
		errMsg:     a.errMsg,
		hosts:      a.hostsLocked(cur),
		groups:     groups,
		activity:   a.activityLocked(cur),
		auditPath:  a.auditPathLocked(cur),
		serversErr: a.serversErr,
		recent:     append([]recentConn(nil), a.recent...),
		pending:    a.pendingOfServerLocked(cur),
	}
}

func (a *App) curPhase() phase {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.phase
}

func (a *App) setPhase(p phase) {
	a.mu.Lock()
	a.phase = p
	a.mu.Unlock()
}

func (a *App) setErr(msg string) {
	a.mu.Lock()
	a.errMsg = msg
	a.mu.Unlock()
}

// --- unlock / lock -----------------------------------------------------------

// unlockTimeout bounds one unlock: the dial (which may start the server) and
// the unlock request on top of it.
const unlockTimeout = 30 * time.Second

// unlock opens the vault for the window. The vault belongs to the server
// process now, so this dials this machine's server (starting one when nothing
// listens there), sends it the passphrase and turns the window ready once the
// server opened the vault.
func (a *App) unlock() {
	if a.curPhase() == phaseUnlocking {
		return
	}
	pw := a.password
	confirm := a.confirm
	if strings.TrimSpace(pw) == "" {
		a.setErr(tr("请输入主密码"))
		a.invalidate()
		return
	}
	a.setPhase(phaseUnlocking)
	a.setErr("")
	a.invalidate()

	go func() {
		rc := a.localClient()
		ctx, cancel := context.WithTimeout(context.Background(), unlockTimeout)
		defer cancel()
		if err := rc.Connect(ctx, a); err != nil {
			log.Printf("hufu-ssh: the server is not reachable: %v", err)
			a.onMain(func() {
				a.setPhase(phaseLocked)
				a.setErr(humanError(err))
				a.invalidate()
			})
			return
		}
		// A vault that is already open (the server was unlocked by another
		// front end) needs no passphrase; a locked one is opened here. A vault
		// that does not exist yet is created with create:true (G6, local
		// transport only).
		if !rc.isUnlocked() {
			if err := rc.UnlockCreate(pw, a.needsVault); err != nil {
				a.onMain(func() {
					a.setPhase(phaseLocked)
					a.setErr(humanError(err))
					a.invalidate()
				})
				return
			}
			// The vault was locked when the hello went through, so the
			// catalogue could not be read then: read it now.
			_ = rc.loadCatalogue(ctx, a)
			rc.subscribeApprovals(ctx, a)
		}
		_ = confirm

		a.enterReady(rc)
	}()
}

// enterReady leaves the unlock screen: it runs once the server's vault is
// open. unlock() calls it after sending the passphrase, and connectLocal
// calls it directly when the server's vault is already open (a `serve` that
// was unlocked elsewhere, another window, or the embedded server this window
// unlocked before) — the same state, whichever way the key got there.
func (a *App) enterReady(rc *serverClient) {
	qctx, qcancel := context.WithCancel(context.Background())
	go a.runQueue(qctx)
	a.onMain(func() {
		a.mu.Lock()
		if a.phase == phaseReady {
			a.mu.Unlock()
			qcancel()
			return
		}
		a.queueCancel = qcancel
		a.errMsg = ""
		a.phase = phaseReady
		// The server's user runbooks (script_list) and the one-time import
		// of an older install's ~/.hufu-ssh/runbooks run in the background
		// once the window is ready.
		go func() {
			a.migrateUserRunbooks()
			a.refreshUserRunbooksFor(rc.ownerID())
		}()
		cfg := rc.Config()
		if cfg.AI != nil {
			// The global AI participation drives the shared ops gate and the
			// scene AI badges; it is installed even when the copilot itself is
			// off, because a runbook_run or a scene card still reads it.
			_ = opstools.SetAIParticipation(cfg.AI.Policy.Participation)
		}
		if cfg.AI != nil && cfg.AI.Enabled {
			// The Copilot runs on the server now (copilot_send): the window
			// only records that it is available. a.mu is already held here
			// (the lock above): locking it again deadlocks the main thread
			// and the window freezes on "deriving the key…".
			a.copilotOn = true
			a.aiErr = ""
		}
		a.mu.Unlock()
		a.password, a.confirm = "", ""
		a.invalidate()
	})
}

// lock locks the vault and puts the window back to the unlock screen. The
// server process and its listener stay up (vault_lock only drops the key):
// locking is no longer "stop the agent".
func (a *App) lock() {
	// Answer whatever is waiting before the connection goes away: the daemon
	// must not leave the agent blocked on a prompt that no longer exists.
	a.denyAllPending()

	a.mu.Lock()
	qcancel := a.queueCancel
	a.queueCancel = nil
	a.copilotOn = false
	a.aiConversationID = ""
	a.aiErr = ""
	a.phase = phaseLocked
	a.data = nil
	a.pending = nil
	a.errMsg = ""
	a.mu.Unlock()

	if qcancel != nil {
		qcancel()
	}
	// The vault key goes back to the server (vault_lock, admin + human-only):
	// every open shell keeps running there, and the next unlock re-reads the
	// catalogue.
	if rc := a.local; rc != nil {
		rc.resetRetry()
		go func() {
			_ = rc.LockVault()
			rc.Close()
		}()
		if e := a.client(); e != nil && e == rc {
			rc.mu.Lock()
			rc.cfg = nil
			rc.mu.Unlock()
		}
	}

	// Sessions are the human's, not the agent's: locking drops the keys and
	// the endpoint but leaves open shells running, so a long task is not
	// killed by a lock. Their tabs stay (behind the unlock screen), and so do
	// the page tabs: the pages are only hidden behind the unlock screen.
	a.password, a.confirm = "", ""
	a.closeActivity()
	a.closeServers()
	a.closeHostKey()
	a.closeConfirm()
	a.closeMFA()
	a.closeGroupDialog()
	// The host assets state is owned by app_hosts.go (tags, selection, the bulk
	// dialog); A1's lock only calls the hook.
	a.closeHostsUI()
	a.closeSettings()
	a.resetPasswd()
	a.syncApprovalWindow()
	a.invalidate()
}

// onAgentStopped puts the window back on the unlock screen after the agent
// behind it went away on its own: the idle lock fired, or another front end
// asked for the endpoint (OpLock). Without this the window keeps showing the
// unlocked UI while every call into the endpoint gets "daemon is not running":
// the keys are gone, so the honest state is locked.
func (a *App) onAgentStopped() {
	a.onMain(func() {
		if a.curPhase() == phaseLocked {
			return // locked (or quitting) already
		}
		a.agentStoppedScreen()
	})
}

// agentStoppedScreen locks the window and says why. Main thread only.
func (a *App) agentStoppedScreen() {
	a.lock()
	a.setErr(tr("agent 已停止（空闲锁定，或已被另一个窗口接管），请重新解锁"))
	a.invalidate()
}

// --- approvals ------------------------------------------------------------------------

// addPending puts one approval into the window's pending list — the one list
// the popup, the approval inbox and the picker's count all read. owner is the
// server entry id the approval came in on (localServerID for the embedded
// server's attach stream), so it is answered on the right connection and shown
// under the right server (W8 UI-1).
func (a *App) addPending(ap proto.Approval, owner string) {
	if owner == "" {
		owner = localServerID
	}
	a.mu.Lock()
	for _, p := range a.pending {
		if p.ID == ap.ID {
			a.mu.Unlock()
			return
		}
	}
	a.pending = append(a.pending, ap)
	if a.pendingOwner == nil {
		a.pendingOwner = map[string]string{}
	}
	a.pendingOwner[ap.ID] = owner
	a.mu.Unlock()
	a.syncApprovalWindow()
}

// ownerOfApproval is the server an approval came in on, or "" when it is gone.
func (a *App) ownerOfApproval(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pendingOwner == nil {
		return ""
	}
	return a.pendingOwner[id]
}

// pendingOfServer is the approvals waiting on one server, in arrival order.
func (a *App) pendingOfServer(serverID string) []proto.Approval {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingOfServerLocked(serverID)
}

func (a *App) pendingOfServerLocked(serverID string) []proto.Approval {
	out := make([]proto.Approval, 0, len(a.pending))
	for _, ap := range a.pending {
		owner := a.pendingOwner[ap.ID]
		if owner == "" {
			owner = localServerID
		}
		if owner == serverID {
			out = append(out, ap)
		}
	}
	return out
}

// serverByID is the registry entry with that id, or nil.
func (a *App) serverByID(id string) *serverEntry {
	if i := a.serverIndex(id); i >= 0 {
		return &a.servers[i]
	}
	return nil
}

// decide answers one approval on the connection it came in on: the local
// server's mux session answers through its own decide request, a paired
// server's the same way (W8 UI-1: switching servers between the request and
// the answer must not send the decision somewhere else).
func (a *App) decide(id string, allow bool) {
	owner := a.ownerOfApproval(id)
	if owner == "" {
		owner = localServerID
	}
	e := a.serverByID(owner)
	if e == nil && owner == localServerID {
		e = a.currentServer()
	}
	var ca approvalAnswerer
	if e != nil {
		ca, _ = e.conn.(approvalAnswerer)
	}
	if ca == nil || !ca.Owns(id) {
		// The server that asked is gone from the window: say so and keep
		// the approval rather than answering it on another connection.
		a.inboxNote = tr("作答没有送到服务端：") + tr("发起审批的服务端已不在窗口里")
		a.invalidate()
		return
	}
	a.answerOnConn(ca, id, allow)
}

// answerOnConn sends one decision on a connection off the main thread
// and lands the result back on it: success takes the approval off the list, a
// refusal (another client won the race) says so and keeps it.
func (a *App) answerOnConn(ca approvalAnswerer, id string, allow bool) {
	go func() {
		err := ca.Answer(id, allow)
		a.onMain(func() {
			if err != nil {
				a.inboxNote = tr("作答没有送到服务端：") + err.Error()
				a.invalidate()
				return
			}
			a.inboxNote = ""
			a.dropPending(id)
		})
	}()
}

func (a *App) dropPending(id string) {
	a.mu.Lock()
	out := a.pending[:0]
	for _, ap := range a.pending {
		if ap.ID != id {
			out = append(out, ap)
		}
	}
	a.pending = out
	if a.pendingOwner != nil {
		delete(a.pendingOwner, id)
	}
	a.mu.Unlock()
	a.syncApprovalWindow()
	a.invalidate()
}

// --- audit ---------------------------------------------------------------

// auditLoop refreshes the activity panel while the vault is unlocked. Every
// server with an audit trail of its own is tailed, and the tail lands in that
// server's entry: the page shows the tail of the server in front, and a switch
// never shows the last server's log under another one's name.
func (a *App) auditLoop() {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-a.quit:
			return
		case <-ticker.C:
		}
		a.mu.Lock()
		ready := a.phase == phaseReady
		paths := make(map[string]string, len(a.data))
		for id, d := range a.data {
			if d.auditPath != "" {
				paths[id] = d.auditPath
			}
		}
		a.mu.Unlock()
		if !ready || len(paths) == 0 {
			continue
		}
		changed := false
		for id, path := range paths {
			entries := readAudit(path, 80)
			a.mu.Lock()
			d := a.data[id]
			if d != nil {
				old := d.activity
				same := len(entries) == len(old)
				if same && len(entries) > 0 {
					same = entries[len(entries)-1].Time == old[len(old)-1].Time &&
						entries[len(entries)-1].Command == old[len(old)-1].Command
				}
				if !same {
					d.activity = entries
					changed = true
				}
			}
			a.mu.Unlock()
		}
		if changed {
			a.invalidate()
			a.invalidateActivity()
			a.invalidateServers()
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// needsBootstrap reports whether the window must offer to create the vault.
func needsBootstrap(vaultPath string) bool { return !fileExists(vaultPath) }

func humanError(err error) string {
	switch {
	case strings.Contains(err.Error(), "wrong master password"):
		return tr("主密码不正确")
	case strings.Contains(err.Error(), "do not match"):
		return tr("两次输入的主密码不一致")
	case strings.Contains(err.Error(), "at least 8"):
		return tr("主密码至少 8 位")
	case strings.Contains(err.Error(), "same as the old"):
		return tr("新主密码不能与当前密码相同")
	}
	return err.Error()
}

// noteAnswered keeps the last "already answered by …" line for the inbox: an
// approval that another client answered leaves the list, and without this it
// would simply vanish (design #132, W8 UI-6).
func (a *App) noteAnswered(by, decision string) {
	if by == "" {
		return
	}
	verb := tr("批准")
	if decision == "deny" {
		verb = tr("拒绝")
	}
	a.answeredNote = tr("已被 ") + by + " " + verb
	a.invalidate()
}
