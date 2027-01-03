// Package gui is the desktop front end: a mygo window around the same agent
// core the CLI uses. It holds the credentials, and the AI reaches them through
// the MCP server or the CLI, never through this window.
package gui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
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

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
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
	hosts      []proto.HostInfo
	auditPath  string
	activity   []auditEntry
	copied     bool
	pending    []proto.Approval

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
	prefs       themePrefs
	settingsTab string
	// The server registry and the current server (servers_store.go): the one
	// place the window says which server it is talking to. The picker in the
	// menu row and the status band under the tab row read them; pages switch
	// with the current server. Main thread only.
	servers   []serverEntry
	curServer string
	// settingsScope is which half of the settings page is shown: this client
	// or the current server (settings_scope.go). Main thread only.
	settingsScope string
	// The server/client pages' own state (W4-B): which row is open in the
	// overview's server list and in the approval inbox (one at a time, MEMORY #2),
	// and the inbox's own last note. Main thread only.
	overviewOpen string
	inboxOpen    string
	inboxNote    string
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
	// selector names.
	ops *opsState
	// The 命令策略 page's form (#962). Main thread only.
	policyUI policyUIState
	// The 集群 page (cluster M1): its state, and the one-host health read its
	// monitor goes through — nil means the real client.Call, a test hands in
	// its own.
	clusterSt    *clusterState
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
	// management window. Main thread only.
	complete     *completer.FileStore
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

	ag      *agent.Agent
	aiEng   *ai.Engine
	aiErr   string // non-empty when AI init failed
	aiPanel aiPanelState
	aiStore *aiSessionStore // saved conversations, nil in tests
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

	uiMu    sync.Mutex
	uiConn  net.Conn
	decider func(proto.Decision)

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
		ep, err := ipc.Default()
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
	a.needsVault = needsBootstrap(opts.VaultPath)
	a.copyText = func(s string) {
		_ = mygo.Clipboard.Write(transfer.TextData(s))
	}

	state := loadWindowState(statePath(opts.VaultPath))
	a.prefs = state.themePrefs()
	if dir, err := appdir.Dir(); err == nil {
		a.aiStore = newAISessionStore(filepath.Join(dir, "ai-sessions"))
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

	update.CleanupOld()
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

// saveGeometry remembers the window for the next run.
func (a *App) saveGeometry() {
	w := a.window()
	if w == nil {
		return
	}
	width, height := w.Size()
	x, y := w.Position()
	if !validPosition(x, y) {
		// Minimized windows report the (-32000, -32000) sentinel. Keeping
		// the last good corner beats saving it and starting off screen.
		prev := loadWindowState(statePath(a.opts.VaultPath))
		x, y = prev.X, prev.Y
	}
	st := windowState{
		Width:     width,
		Height:    height,
		X:         x,
		Y:         y,
		Maximized: w.IsMaximized(),
	}
	st.setThemePrefs(a.prefs)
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
	if err := saveWindowState(statePath(a.opts.VaultPath), st); err != nil {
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
	a.mu.Lock()
	defer a.mu.Unlock()
	var groups []string
	if a.ag != nil {
		groups = append(groups, a.ag.Config().Defaults.Groups...)
	}
	return uiState{
		phase:      a.phase,
		needsVault: a.needsVault,
		copied:     a.copied,
		errMsg:     a.errMsg,
		hosts:      append([]proto.HostInfo(nil), a.hosts...),
		groups:     groups,
		activity:   append([]auditEntry(nil), a.activity...),
		auditPath:  a.auditPath,
		serversErr: a.serversErr,
		recent:     append([]recentConn(nil), a.recent...),
		pending:    a.pendingOfServerLocked(a.curServerID()),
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

// unlock runs the (slow) key derivation off the main thread. The vault is only
// ever opened here, inside the GUI process.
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
		ag, err := agent.Open(agent.Options{
			VaultPath: a.opts.VaultPath,
			Endpoint:  a.opts.Endpoint,
			Logger:    log.New(io.Discard, "", 0),
			Prompt: func(msg string) (string, error) {
				if strings.Contains(msg, "repeat") {
					return confirm, nil
				}
				return pw, nil
			},
			MFAPrompt: a.promptMFA,
		})
		if err != nil {
			a.onMain(func() {
				a.setPhase(phaseLocked)
				a.setErr(humanError(err))
				a.invalidate()
			})
			return
		}

		ctx, cancel := context.WithCancel(context.Background())
		serveDone := make(chan error, 1)
		go func() {
			// If an on-demand agent is already serving this endpoint (the CLI
			// started one while the window was locked), the window takes over:
			// it is the front end the human is looking at, and two listeners
			// cannot share one endpoint. OpLock is answered by any agent.
			a.takeOverEndpoint(ctx)
			serveDone <- ag.Serve(ctx)
		}()
		// Wait (bounded) for this process's own listener before anything in
		// the window talks to the endpoint: a takeover leaves a gap in which
		// the pipe does not exist at all, and a bind that loses to another
		// front end must not leave a "ready" window behind.
		if err := waitServing(ag, serveDone); err != nil {
			cancel()
			log.Printf("hufu-ssh: the agent is not serving: %v", err)
			a.onMain(func() {
				a.setPhase(phaseLocked)
				a.setErr(tr("agent 未能监听端点，请重新解锁") + "：" + err.Error())
				a.invalidate()
			})
			return
		}
		// From here on the endpoint is ours. If the agent stops without this
		// window asking — the idle lock fired, or another front end took the
		// endpoint over — the keys are gone: go back to the unlock screen
		// instead of leaving a "ready" window whose every call into the
		// endpoint fails with "hufu-ssh daemon is not running".
		stopped := make(chan struct{})
		go func() {
			err := <-serveDone
			if ctx.Err() != nil {
				return // this window is locking or quitting
			}
			if err != nil {
				log.Printf("hufu-ssh: the agent stopped: %v", err)
			}
			cancel()
			close(stopped)
			a.onAgentStopped()
		}()

		qctx, qcancel := context.WithCancel(context.Background())
		go a.runQueue(qctx)

		hosts, audit := a.bootstrapInfo(ctx, ag)
		if conn := a.attach(ctx); conn != nil {
			a.onMain(func() {
				a.uiMu.Lock()
				a.uiConn = conn
				a.decider = a.sendOn(conn)
				a.uiMu.Unlock()
			})
		}
		a.onMain(func() {
			// The agent stopped again while the window was still finishing
			// its unlock: show the unlock screen, not a ready window with no
			// endpoint behind it.
			select {
			case <-stopped:
				qcancel()
				a.agentStoppedScreen()
				return
			default:
			}
			a.mu.Lock()
			a.ag = ag
			a.cancel = cancel
			a.queueCancel = qcancel
			a.hosts = hosts
			a.auditPath = audit
			a.errMsg = ""
			a.phase = phaseReady
			cfg := ag.Config()
			if cfg.AI != nil {
				// The global AI participation drives the shared ops gate and the
				// scene AI badges; it is installed even when the copilot itself is
				// off, because a runbook_run or a scene card still reads it.
				_ = opstools.SetAIParticipation(cfg.AI.Policy.Participation)
			}
			if cfg.AI != nil && cfg.AI.Enabled {
				// The tool set is merged when the engine is built, so the
				// window's own tools have to be registered first.
				a.registerAITools()
				eng, aiErr := ai.NewEngineWithMCP(*cfg.AI, cfg.MCP, cfg.MCPPermission, a.opts.Endpoint, a.approveMCPTool)
				if aiErr != nil {
					log.Printf("hufu-ssh: AI copilot: %v", aiErr)
					a.aiErr = aiErr.Error()
				} else {
					eng.SetContextProvider(a.aiContextText)
					a.aiEng = eng
					a.aiErr = ""
				}
			}
			a.mu.Unlock()
			a.password, a.confirm = "", ""
			a.invalidate()
		})
	}()
}

// lock drops the keys and the socket, and puts the window back to the unlock
// screen.
func (a *App) lock() {
	// Answer whatever is waiting before the connection goes away: the daemon
	// must not leave the agent blocked on a prompt that no longer exists.
	a.denyAllPending()

	a.mu.Lock()
	cancel, ag := a.cancel, a.ag
	aiEng := a.aiEng
	qcancel := a.queueCancel
	a.cancel, a.ag, a.queueCancel = nil, nil, nil
	a.aiEng = nil
	a.aiErr = ""
	a.phase = phaseLocked
	a.hosts = nil
	a.activity = nil
	a.pending = nil
	a.errMsg = ""
	a.mu.Unlock()

	if qcancel != nil {
		qcancel()
	}
	if cancel != nil {
		cancel()
	}
	if ag != nil {
		go ag.Lock()
	}
	if aiEng != nil {
		aiEng.Close()
	}
	a.uiMu.Lock()
	if a.uiConn != nil {
		_ = a.uiConn.Close()
	}
	a.uiConn, a.decider = nil, nil
	a.uiMu.Unlock()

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

// takeOverEndpoint asks an already-running agent to stop, then waits for the
// endpoint to disappear so this process's Serve can bind it.
//
// While this runs the endpoint exists for nobody: the old agent's listener is
// closed before the new one binds. The poll is therefore short (10ms), because
// every millisecond in between is a millisecond in which a CLI or MCP call
// finds no pipe at all.
func (a *App) takeOverEndpoint(ctx context.Context) {
	dctx, dcancel := context.WithTimeout(ctx, 600*time.Millisecond)
	conn, err := a.opts.Endpoint.Dial(dctx)
	dcancel()
	if err != nil {
		return
	}
	_ = json.NewEncoder(conn).Encode(proto.Request{Op: proto.OpLock, Source: proto.SourceGUI})
	_ = conn.Close()
	log.Printf("asked the running agent to step aside for the window")
	stop := time.Now().Add(3 * time.Second)
	for time.Now().Before(stop) {
		dctx, dcancel := context.WithTimeout(ctx, 300*time.Millisecond)
		c, derr := a.opts.Endpoint.Dial(dctx)
		dcancel()
		if derr != nil {
			return
		}
		_ = c.Close()
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// waitServing waits until this process's agent accepts connections. The other
// two outcomes are bounded as well: Serve returning means the listener could
// not bind (another front end won the name) or stopped at once, and the
// timeout covers a bind that never settles.
func waitServing(ag *agent.Agent, serveDone <-chan error) error {
	select {
	case <-ag.Ready():
		return nil
	case err := <-serveDone:
		if err == nil {
			return errors.New("the agent stopped before it was listening")
		}
		return err
	case <-time.After(5 * time.Second):
		return errors.New("the endpoint did not become ready")
	}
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

// --- approval channel --------------------------------------------------------

// attach opens the long-lived event stream the daemon pushes approvals on.
func (a *App) attach(ctx context.Context) net.Conn {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := a.opts.Endpoint.Dial(dialCtx)
	if err != nil {
		return nil
	}
	if err := json.NewEncoder(conn).Encode(proto.Request{Op: proto.OpAttach, Source: proto.SourceGUI}); err != nil {
		_ = conn.Close()
		return nil
	}
	dec := json.NewDecoder(conn)
	var ack proto.Response
	if err := dec.Decode(&ack); err != nil || !ack.OK {
		_ = conn.Close()
		return nil
	}
	go a.readEvents(conn, dec)
	return conn
}

func (a *App) readEvents(conn net.Conn, dec *json.Decoder) {
	defer conn.Close()
	for {
		var ev proto.Event
		if err := dec.Decode(&ev); err != nil {
			return
		}
		switch ev.Type {
		case proto.EventApprovalRequest:
			if ev.Approval != nil {
				ap := *ev.Approval
				a.onMain(func() { a.addPending(ap, localServerID) })
			}
		case proto.EventApprovalClosed:
			id, by, decision := ev.ID, ev.By, ev.Decision
			a.onMain(func() {
				a.noteAnswered(by, decision)
				a.dropPending(id)
			})
		}
	}
}

// sendOn writes decisions back on the attached connection.
func (a *App) sendOn(conn net.Conn) func(proto.Decision) {
	var mu sync.Mutex
	return func(d proto.Decision) {
		mu.Lock()
		defer mu.Unlock()
		enc := json.NewEncoder(conn)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(d)
	}
}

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

// decide answers one approval. An approval that came in on a remote server's
// connection is answered on that connection; the embedded server's answer goes
// back on the local attach stream (a.decider).
func (a *App) decide(id string, allow bool) {
	// The approval is answered on the connection it came in on, not on the one
	// in front: switching servers between the request and the answer must not
	// send the decision somewhere else (W8 UI-1).
	if owner := a.ownerOfApproval(id); owner != "" && owner != localServerID {
		e := a.serverByID(owner)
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
		return
	}
	a.uiMu.Lock()
	send := a.decider
	a.uiMu.Unlock()
	if send != nil {
		send(proto.Decision{Op: proto.OpDecide, ID: id, Allow: allow})
	}
	a.dropPending(id)
}

// answerOnConn sends one decision on a remote connection off the main thread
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

// auditLoop refreshes the activity panel while the vault is unlocked.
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
		path := a.auditPath
		a.mu.Unlock()
		if !ready || path == "" {
			continue
		}
		entries := readAudit(path, 80)
		a.mu.Lock()
		changed := len(entries) != len(a.activity)
		if !changed && len(entries) > 0 {
			changed = entries[len(entries)-1].Time != a.activity[len(a.activity)-1].Time ||
				entries[len(entries)-1].Command != a.activity[len(a.activity)-1].Command
		}
		a.activity = entries
		a.mu.Unlock()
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
