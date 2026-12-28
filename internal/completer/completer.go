package completer

import (
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// Defaults for the two timers.
const (
	// defaultDebounce is how long typing settles before candidates are asked
	// for (plan §2.4: 80ms, so a fast typist is not re-ranked on every key).
	defaultDebounce = 80 * time.Millisecond
	// defaultQuiet is how long the remote shell must stay silent after Enter
	// before the line counts as run (plan §2.4: 300ms, the same order as
	// termcmd's 200ms redraw wait).
	defaultQuiet = 300 * time.Millisecond
	// tailLines is how much of the screen text is looked at: the widget's text
	// can hold the whole scrollback (up to 10 MB), and only the end matters.
	tailLines = 200
)

// Screen is the part of the terminal widget the completer reads: the screen
// text, for the prompt cross-check. It is deliberately tiny.
type Screen interface {
	Text() string
	Size() (cols, rows int)
}

// Store is the history store the completer reads and appends to. FileStore is
// the real one; the interface exists so a test can pass a fake.
type Store interface {
	Append(rec Record) error
	Complete(host, prefix string) []Candidate
	NextTokens(host string, ctx []string) []Candidate
	TopKeys(host string, n int) []KeyScore
	Delete(id string) error
	ClearHost(host string) error
	Flush() error
	Close() error
	Prefs() Prefs
	Abbr() []Abbr
	// SetShellHistory / ShellHistoryLoaded carry the remote shell's own
	// history file(s) for one host into the suggestions (see
	// Completer.LoadShellHistory). It is suggestions only: nothing is
	// recorded and nothing is persisted.
	SetShellHistory(host string, lines []string)
	ShellHistoryLoaded(host string) bool
}

// Config is what one tab's completer is built from.
type Config struct {
	// Host is the host alias this tab is connected to: its history and its
	// TopKeys.
	Host string
	// Store is the shared history store.
	Store Store
	// Screen reads the terminal's text: for the prompt cross-check at Enter,
	// and to read the draft line off the screen again when the line tracker
	// lost it (see refreshLocked).
	Screen Screen
	// Send writes bytes to the remote shell as if typed, bypassing the line
	// tracker (gui's termHost.Send). It is how a suggestion or an abbreviation
	// is inserted without being recorded as the user's typing.
	Send func([]byte)
	// Secrets is asked for the vault's literal secrets on every capture, never
	// cached (plan §3 R2): a password saved a minute ago must be masked too.
	Secrets func() []string
	// Busy reports whether a client-side command is running; while it is,
	// nothing is suggested and no key is taken. Bytes typed meanwhile are held
	// as typeahead by termcmd and replayed through Send, never through
	// OnTyped: they neither enter the history nor move the draft line here
	// (plan §2.4 — known limit, not a bug).
	Busy func() bool
	// IsClient reports whether a word is a client-side command (xup/xdn): such
	// a line never enters the history and no abbreviation expands in it.
	IsClient func(string) bool
	// Session names this tab in a record's S field.
	Session string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// OnChange is called after candidates changed so the window can redraw.
	OnChange func()
	// Debounce is the typing settle time; zero means defaultDebounce and a
	// negative value computes candidates at once (tests).
	Debounce time.Duration
	// Quiet is the silence after Enter that counts as "the command ran"; zero
	// means defaultQuiet.
	Quiet time.Duration
}

// pendingCapture is a line that was typed and Enter pressed, waiting for the
// shell to go quiet before it is written down.
type pendingCapture struct {
	line string
	at   int64
}

// Completer is one tab's observer: it mirrors the typed line, suggests
// candidates from the store, expands abbreviations and records what ran. It
// is a side channel — it never takes a key the shell uses (only Ctrl+1..8,
// see OnKey) and never runs anything.
type Completer struct {
	cfg Config

	mu        sync.Mutex
	closed    bool
	line      termcmd.Tracker // the draft line, mirrored from the typed bytes
	cands     []Candidate
	obs       observer
	pending   *pendingCapture
	quietT    *time.Timer
	debounceT *time.Timer

	// prompt is the prompt in front of the draft as the screen showed it
	// (termcmd.ScreenPrompt): it is what a lost line is read off the screen
	// by, so it is kept from the last time the screen confirmed a line.
	// promptStale is set when the prompt no longer stands at the front of
	// the screen's last line (the shell changed it, or the screen is not on
	// a prompt line) and has to be learned again.
	prompt      string
	promptStale bool
	// screenQuery is set once the user types text on a line the tracker
	// cannot mirror (an arrow key, Home/End, Tab, Ctrl-A/E/K/R came first):
	// only then is the draft read off the screen, so moving about on a line
	// does not pop the bar open.
	screenQuery bool
	// replace is set when the candidates on offer were computed for a draft
	// read off the screen: where the cursor stands in that line is unknown,
	// so accepting one writes the whole line (see acceptLocked).
	replace bool
	// clearMark is the text as it stood before the last chunk that wiped the
	// visible screen (Ctrl-L, `clear`), nil when the visible screen still
	// shows the bottom of the text. Anchor reads it to know where the screen
	// drew its content again from the top (see anchor.go).
	clearMark *clearMark
}

// replaceLineSeq makes the shell drop its line from its start (^A, ^K) so a
// candidate can be written whole: it works wherever the cursor stands, which
// is what a draft read off the screen needs (its cursor position is unknown).
const replaceLineSeq = "\x01\x0b"

// New builds a tab's completer.
func New(cfg Config) *Completer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Quiet == 0 {
		cfg.Quiet = defaultQuiet
	}
	if cfg.Debounce == 0 {
		cfg.Debounce = defaultDebounce
	}
	return &Completer{cfg: cfg}
}

// Typed is called by termcmd.Session.OnTyped with the bytes that went to the
// remote shell while the session was idle. It mirrors the line, expands an
// abbreviation at a token boundary, and records the line on Enter.
func (c *Completer) Typed(p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if c.prompt == "" {
		// With nothing typed on the line, the last thing on the screen is the
		// prompt. Knowing it is what lets a line the tracker loses be read off
		// the screen again (screenDraftLocked); the screen text costs a copy
		// of the scrollback, so it is read once, not per key. A prompt that
		// went stale is learned again from a line the tracker knows
		// (learnPromptLocked), where termcmd.ScreenPrompt confirms it.
		if line, ok := c.line.Line(); ok && line == "" {
			if row, _, ok := lastScreenRow(c.screenTextLocked()); ok {
				c.prompt = row
			}
		}
	}
	for i := 0; i < len(p); i++ {
		b := p[i]
		if b == '\r' || b == '\n' {
			// Enter: the line before it is what the shell is about to run.
			c.onEnterLocked()
			c.line.Typed(p[i : i+1])
			c.cands = nil
			c.replace = false
			continue
		}
		c.line.Typed(p[i : i+1])
		if b == ' ' {
			c.maybeExpandAbbrLocked()
		}
	}
	if _, ok := c.line.Line(); ok {
		c.screenQuery = false
	} else if typedText(p) && c.line.Lost() {
		// Text was typed on a line the tracker lost (an arrow key, Tab, Home/
		// End, Ctrl-A/E/K/R came before it): from here the draft is read off
		// the screen. Typing nothing — just moving about — opens no bar, and
		// a paste block is not typing at a prompt (Lost excludes it).
		c.screenQuery = true
	}
	c.scheduleLocked()
}

// typedText reports whether p carries a character the user typed rather than
// a control key or an escape sequence (an arrow key is ESC [ A, whose "[" and
// "A" are printable bytes).
func typedText(p []byte) bool {
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch {
		case b == 0x1b:
			// Skip the sequence: CSI/SS3 (parameters, then a final byte in
			// 0x40..0x7e) or ESC and one character (Alt).
			if i+1 < len(p) && (p[i+1] == '[' || p[i+1] == 'O') {
				i += 2
				for i < len(p) && (p[i] < 0x40 || p[i] > 0x7e) {
					i++
				}
			} else {
				i++
			}
		case b >= 0x20 && b != 0x7f:
			return true
		}
	}
	return false
}

// maybeExpandAbbrLocked expands an abbreviation when the space that follows
// the key was just typed. The expansion is sent to the shell directly (Send),
// so the shell's line becomes the expansion, and the shadow tracker is fed
// the same bytes to stay in step with it.
func (c *Completer) maybeExpandAbbrLocked() {
	if c.cfg.Store == nil || c.cfg.Send == nil || c.obs.alt {
		return
	}
	line, ok := c.line.Line()
	if !ok {
		return
	}
	if c.cfg.IsClient != nil && c.cfg.IsClient(firstWord(line)) {
		// xup/xdn and the like: their command word is not the shell's to
		// rewrite.
		return
	}
	key, value, ok := abbrExpand(line, c.cfg.Store.Abbr())
	if !ok {
		return
	}
	bytes := abbrBytes(key, value)
	c.line.Typed([]byte(bytes))
	c.cfg.Send([]byte(bytes))
}

// onEnterLocked starts a capture when the screen agrees with the line: the
// last screen line must end with exactly the tracked line (the same
// cross-check termcmd's screenPrompt makes before intercepting). A line the
// screen cannot confirm is not recorded — never guess a command into a file.
func (c *Completer) onEnterLocked() {
	c.pending = nil
	if c.closed || c.cfg.Store == nil || c.obs.alt {
		return
	}
	line, ok := c.line.Line()
	if !ok || strings.TrimSpace(line) == "" {
		return
	}
	if c.cfg.IsClient != nil && c.cfg.IsClient(firstWord(line)) {
		return
	}
	prompt, ok := termcmd.ScreenPrompt(c.screenTextLocked(), line)
	if !ok {
		return
	}
	// The prompt in front of the line is remembered: it is what a line the
	// tracker loses later is read off the screen by.
	c.prompt, c.promptStale = prompt, false
	c.pending = &pendingCapture{line: line, at: c.cfg.Now().UnixMilli()}
	c.armQuietLocked()
}

// armQuietLocked (re)starts the silence timer for the pending capture.
func (c *Completer) armQuietLocked() {
	if c.quietT != nil {
		c.quietT.Stop()
		c.quietT = nil
	}
	if c.pending == nil {
		return
	}
	c.quietT = time.AfterFunc(c.cfg.Quiet, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed {
			return
		}
		c.commitLocked()
	})
}

// OutputArrived is called by termcmd.Session.OnOutput: a chunk of the shell's
// output reached the screen, so the shell is not quiet.
func (c *Completer) OutputArrived() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.pending == nil {
		return
	}
	c.armQuietLocked()
}

// ObserveBytes is fed the raw remote output by gui's shellConn.Read. It is
// where a full-screen program and the shell's cwd (OSC 7) are noticed.
func (c *Completer) ObserveBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	alt, _ := c.obs.feed(p)
	// A wiped screen decides where Anchor puts the cursor: a clear leaves the
	// scrollback standing in the text above the content the screen redraws
	// from its top row (see anchor.go). A full-screen program has the grid,
	// and what it clears says nothing about the screen the user returns to.
	if alt {
		c.clearMark = nil
	} else if effect := clearEffectOf(p); effect != clearNone {
		if effect == clearAll {
			c.clearMark = nil
		} else {
			c.markClearedLocked()
		}
	}
	if c.pending != nil {
		c.armQuietLocked()
	}
	if alt && len(c.cands) > 0 {
		// A full-screen program took the screen: the bar is wrong there.
		c.cands = nil
	}
}

// commitLocked writes the pending capture down. The screen check was made at
// Enter (that is when the prompt and the line are on the screen together);
// here the line has already run, so the only extra gate is the alt-screen one.
func (c *Completer) commitLocked() {
	if c.quietT != nil {
		c.quietT.Stop()
		c.quietT = nil
	}
	pend := c.pending
	c.pending = nil
	if pend == nil || c.obs.alt {
		return
	}
	now := c.cfg.Now()
	patterns := true
	if c.cfg.Store != nil {
		patterns = c.cfg.Store.Prefs().Sanitize
	}
	var secrets []string
	if c.cfg.Secrets != nil {
		secrets = c.cfg.Secrets()
	}
	text := Sanitize(pend.line, secrets, patterns)
	rec := Record{
		ID:   newID(now.UnixMilli()),
		T:    pend.at,
		Text: text,
		K:    normKey(text, c.cfg.IsClient),
		D:    now.UnixMilli() - pend.at,
		C:    c.obs.cwd,
		S:    c.cfg.Session,
		H:    c.cfg.Host,
	}
	_ = c.cfg.Store.Append(rec)
}

// scheduleLocked recomputes the candidates after typing settles.
func (c *Completer) scheduleLocked() {
	if c.debounceT != nil {
		c.debounceT.Stop()
		c.debounceT = nil
	}
	if c.cfg.Debounce < 0 {
		c.refreshLocked()
		c.notifyLocked()
		return
	}
	c.debounceT = time.AfterFunc(c.cfg.Debounce, func() {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.refreshLocked()
		cb := c.cfg.OnChange
		c.mu.Unlock()
		if cb != nil {
			cb()
		}
	})
}

// Refresh recomputes the candidates now, without waiting for the debounce.
func (c *Completer) Refresh() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.refreshLocked()
}

// refreshLocked asks the store for candidates for the draft line: the next
// token when the line ends in a space, the whole command otherwise.
//
// The draft is the shadow tracker's line. A key the tracker cannot mirror
// (arrows, Home/End, Tab, Ctrl-A/E/K/R) makes that line unknown until Enter;
// once the user types on such a line anyway, the draft is read off the screen
// instead (screenDraftLocked), so moving about in a command line no longer
// blanks the bar for the rest of it.
func (c *Completer) refreshLocked() {
	c.cands = nil
	c.replace = false
	if c.cfg.Store == nil || c.obs.alt {
		return
	}
	if c.cfg.Busy != nil && c.cfg.Busy() {
		return
	}
	line, ok := c.line.Line()
	fromScreen := false
	if ok {
		if strings.TrimSpace(line) == "" {
			// Zero preset: an empty line offers nothing.
			return
		}
		c.learnPromptLocked(line)
	} else {
		if !c.screenQuery || !c.line.Lost() {
			return
		}
		line, ok = c.screenDraftLocked()
		if !ok || strings.TrimSpace(line) == "" {
			return
		}
		fromScreen = true
	}
	var cands []Candidate
	if fromScreen {
		// Where the cursor stands in a line read off the screen is unknown, so
		// only whole-command candidates are safe: a token to append (NextTokens)
		// would have to know where the cursor is, and every candidate replaces
		// the shell's line whole when accepted (acceptLocked).
		cands = c.cfg.Store.Complete(c.cfg.Host, line)
		for i := range cands {
			cands[i].Insert = replaceLineSeq + cands[i].Text
		}
	} else {
		trimmed := strings.TrimRight(line, " ")
		if len(trimmed) < len(line) {
			// The line ends in a space: a new token is being started, so the next
			// token is what history can offer.
			cands = c.cfg.Store.NextTokens(c.cfg.Host, words(trimmed))
		}
		if len(cands) == 0 {
			cands = c.cfg.Store.Complete(c.cfg.Host, line)
		}
	}
	if len(cands) > maxCandidates {
		cands = cands[:maxCandidates]
	}
	c.cands = cands
	c.replace = fromScreen && len(cands) > 0
}

// learnPromptLocked remembers the prompt in front of a line the tracker
// knows, so a line it loses later can be read off the screen. It reads the
// screen only while the prompt is unknown or was marked stale, never on an
// ordinary keystroke (the screen text copies the whole scrollback).
func (c *Completer) learnPromptLocked(line string) {
	if c.prompt != "" && !c.promptStale {
		return
	}
	if prompt, ok := termcmd.ScreenPrompt(c.screenTextLocked(), line); ok {
		c.prompt, c.promptStale = prompt, false
	}
}

// screenDraftLocked reads the draft line off the screen for a line the
// tracker lost: the last non-empty screen line, with the remembered prompt
// taken off its front. Fewer candidates are better than a candidate for a
// line the user did not type, so it answers false — no candidates — unless
// there is an anchor to trust the reading by:
//
//   - the prompt is known and really stands at the front of that line;
//   - the line has not wrapped: the row above it would be full width then,
//     which would leave only the tail of the line on the last row.
func (c *Completer) screenDraftLocked() (string, bool) {
	if c.prompt == "" {
		return "", false
	}
	row, above, ok := lastScreenRow(c.screenTextLocked())
	if !ok {
		return "", false
	}
	rest, ok := promptRemainder(row, c.prompt)
	if !ok {
		// The prompt moved (cd, a prompt that changes with the directory) or
		// the screen is not on a prompt line: learn it again on a line the
		// tracker still knows.
		c.promptStale = true
		return "", false
	}
	cols := 0
	if c.cfg.Screen != nil {
		cols, _ = c.cfg.Screen.Size()
	}
	if screenRowFull(above, cols) {
		return "", false
	}
	return rest, true
}

// lastScreenRow is the last non-empty row of the screen text and the row
// right above it ("" when there is none).
func lastScreenRow(text string) (row, above string, ok bool) {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimRight(lines[i], "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if i > 0 {
			above = strings.TrimRight(lines[i-1], "\r")
		}
		return l, above, true
	}
	return "", "", false
}

// promptRemainder is what stands on the screen line after the prompt. The
// screen text drops a row's trailing spaces, so the prompt's own trailing
// spaces are trimmed on both sides of the comparison.
func promptRemainder(row, prompt string) (string, bool) {
	p := strings.TrimRight(prompt, " ")
	if p == "" || !strings.HasPrefix(row, p) {
		return "", false
	}
	return strings.TrimLeft(row[len(p):], " "), true
}

// screenRowFull reports whether a screen row reaches the terminal's width, as
// the row above a wrapped line does. Runes count one column each, so a row of
// wide (CJK) characters may look shorter than it is: the guard then lets more
// through, never less, and the prompt anchor still has to hold.
func screenRowFull(row string, cols int) bool {
	return cols > 0 && utf8.RuneCountInString(row) >= cols
}

// ResetLine forgets the draft line. The window calls it when termcmd took
// Enter: a client-side command (xup/xdn) or a handler still running means the
// line never reached the shell, so no "\r" arrives here through the write
// path — without this the draft mirrored in c.line would stand in front of the
// next line typed (and `xup a.txt` followed by `kub` would read `xup a.txtkub`,
// leaving the bar empty until the next Enter).
//
// A pending capture is deliberately left alone: it belongs to the line
// submitted just before, already confirmed against the screen, and still has
// to be written down when the shell goes quiet.
func (c *Completer) ResetLine() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.line.Reset()
	c.cands = nil
	c.replace = false
	c.screenQuery = false
	if c.debounceT != nil {
		c.debounceT.Stop()
		c.debounceT = nil
	}
}

// SetSend replaces the function a candidate or an abbreviation is inserted
// with. The window calls it once the tab is wired so the insertion is mirrored
// to the session's line tracker too (issue #18: Send bypasses Typed, so after
// an insertion the tracker kept the line as it was before it and the next
// Enter's screen cross-check failed); a nil f keeps the current one.
func (c *Completer) SetSend(f func([]byte)) {
	if f == nil {
		return
	}
	c.mu.Lock()
	c.cfg.Send = f
	c.mu.Unlock()
}

// NeedsShellHistory reports whether the remote shell's own history still has
// to be read for this tab's host: once per host per session (the store keeps
// it), never for a tab with no store or no host.
func (c *Completer) NeedsShellHistory() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.cfg.Store == nil || c.cfg.Host == "" {
		return false
	}
	return !c.cfg.Store.ShellHistoryLoaded(c.cfg.Host)
}

// LoadShellHistory feeds the shell's own history files into the store for
// this tab's host: name -> raw bytes, as read from ~/.bash_history and
// ~/.zsh_history (or wherever $HISTFILE points). The bytes are parsed by
// ParseHistory, scrubbed by Sanitize with the vault's current secrets and the
// store's scrub setting, and handed to the store as suggestions only — a line
// of the shell's history is offered, never written to the user's records.
// Candidates are recomputed afterwards, so a bar already on screen fills in
// when the read lands.
func (c *Completer) LoadShellHistory(files map[string][]byte) {
	c.mu.Lock()
	if c.closed || c.cfg.Store == nil {
		c.mu.Unlock()
		return
	}
	st := c.cfg.Store
	host := c.cfg.Host
	secretsFn := c.cfg.Secrets
	isClient := c.cfg.IsClient
	c.mu.Unlock()

	// The store's own settings and the vault's secrets are read fresh, like
	// every capture does: a secret saved a minute ago is scrubbed too.
	patterns := st.Prefs().Sanitize
	var secrets []string
	if secretsFn != nil {
		secrets = secretsFn()
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var lines []string
	for _, name := range names {
		for _, ln := range ParseHistory(files[name]) {
			if isClient != nil && isClient(firstWord(ln)) {
				// A client-side command (xup/xdn) never reaches the shell,
				// so a stale history that carries one offers nothing useful.
				continue
			}
			ln = Sanitize(ln, secrets, patterns)
			lines = append(lines, ln)
		}
	}
	if len(lines) > maxShellHistoryLines {
		lines = lines[len(lines)-maxShellHistoryLines:]
	}
	st.SetShellHistory(host, lines)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.refreshLocked()
	c.notifyLocked()
}

// Suggest is the candidate list under the bar, in order.
func (c *Completer) Suggest() []Candidate {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	if c.cfg.Busy != nil && c.cfg.Busy() {
		// A client-side command is running: there is no bar.
		return nil
	}
	out := make([]Candidate, len(c.cands))
	copy(out, c.cands)
	return out
}

// Accept inserts the candidate at index i of Suggest() — 0-based, in the order
// the window shows them. It is how a click on a candidate row is taken (the
// window's path); Ctrl+1..8 goes through OnKey instead, and both end in
// acceptLocked so the shadow line and the bytes sent to the shell agree.
//
// It answers false, changing nothing, when there is no such candidate, when
// the completer is closed, and while a client-side command runs (Busy): then
// there is no bar and nothing to accept.
func (c *Completer) Accept(i int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || i < 0 || i >= len(c.cands) {
		return false
	}
	if c.cfg.Busy != nil && c.cfg.Busy() {
		return false
	}
	if c.cfg.Send == nil {
		return false
	}
	c.acceptLocked(c.cands[i])
	return true
}

// OnKey is the completer's half of the terminal's OnKey: it is asked before
// termcmd's session and reports whether the key was taken.
//
// Only Ctrl+1..8 is ever taken: it accepts the n-th candidate. Every other key
// is the shell's — Tab is the shell's own completion (bash/zsh's complete,
// PSReadLine's Tab), the arrows and Escape are its history, cursor and line,
// Enter runs the line — so the candidate bar neither takes those nor keeps
// them from the shell; a key that is not an accepted Ctrl+digit closes the bar
// and goes through. While a client-side command is running (Busy) nothing is
// taken.
func (c *Completer) OnKey(mods ui.Modifiers, key ui.Key) bool {
	if mods&ui.Super != 0 {
		return false // the app's own shortcuts stay the app's
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if c.cfg.Busy != nil && c.cfg.Busy() {
		return false
	}
	if n := ctrlDigit(mods, key); n > 0 && n <= len(c.cands) && c.cfg.Send != nil {
		c.acceptLocked(c.cands[n-1])
		return true
	}
	if len(c.cands) > 0 {
		// Not an accepted Ctrl+digit: the candidates go away and the key is
		// the shell's. Enter closes the bar here too and still runs the line
		// (and termcmd's own interception).
		c.cands = nil
		c.replace = false
		c.notifyLocked()
	}
	return false
}

// ctrlDigit is the candidate number a Ctrl+digit key names, 0 for any other
// key. Plain Ctrl only: with Alt it would take AltGr (Ctrl+Alt on Windows) and
// readline's Alt+digit (digit-argument), with Shift the app's own
// Ctrl+Shift+digit shortcuts.
func ctrlDigit(mods ui.Modifiers, key ui.Key) int {
	if mods&ui.Ctrl == 0 || mods&ui.Alt != 0 || mods&ui.Shift != 0 {
		return 0
	}
	switch key {
	case ui.Key1:
		return 1
	case ui.Key2:
		return 2
	case ui.Key3:
		return 3
	case ui.Key4:
		return 4
	case ui.Key5:
		return 5
	case ui.Key6:
		return 6
	case ui.Key7:
		return 7
	case ui.Key8:
		return 8
	}
	return 0
}

// acceptLocked inserts one candidate into the shell's line: Send writes it
// straight to the shell (never through the tracker), and the shadow tracker
// is fed the same bytes so the completer's line matches what the shell has.
//
// A candidate computed for a draft read off the screen replaces the whole
// line instead (its Insert starts with ^A ^K, which clears the shell's line
// wherever the cursor stands): where the cursor was in that draft is unknown,
// so appending to it would put the text in the wrong place. The shadow
// tracker is then told the line that results, so the next Enter's screen
// cross-check and the recording see a line it knows.
func (c *Completer) acceptLocked(cand Candidate) {
	b := []byte(cand.Insert)
	replace := c.replace
	c.cands = nil
	c.replace = false
	if replace {
		c.line.Reset()
		c.line.Typed([]byte(cand.Text))
	} else {
		c.line.Typed(b)
	}
	c.cfg.Send(b)
	c.notifyLocked()
	c.scheduleLocked()
}

// Close stops the timers, writes down a capture that is still pending, and
// flushes the store. The tab is going away.
func (c *Completer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.debounceT != nil {
		c.debounceT.Stop()
		c.debounceT = nil
	}
	// The last command of the tab still counts: commit it before shutting
	// down rather than losing it.
	if c.pending != nil {
		wasClosed := c.closed
		c.closed = false
		c.commitLocked()
		c.closed = wasClosed
	}
	if c.quietT != nil {
		c.quietT.Stop()
		c.quietT = nil
	}
	if c.cfg.Store != nil {
		return c.cfg.Store.Flush()
	}
	return nil
}

func (c *Completer) notifyLocked() {
	cb := c.cfg.OnChange
	if cb == nil {
		return
	}
	// On its own goroutine: the callback redraws the window, and a redraw asks
	// Suggest() — which takes this mutex. Calling it inline under the lock
	// would deadlock the frame.
	go cb()
}

// screenTextLocked is the end of the screen text: the last tailLines lines,
// never the whole scrollback (plan §3 R4).
func (c *Completer) screenTextLocked() string {
	if c.cfg.Screen == nil {
		return ""
	}
	return tailLinesOf(c.cfg.Screen.Text(), tailLines)
}

// tailLinesOf keeps the last n lines of s.
func tailLinesOf(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := len(s)
	for count := 0; count < n; count++ {
		j := strings.LastIndexByte(s[:i], '\n')
		if j < 0 {
			return s
		}
		i = j
	}
	return s[i+1:]
}

// Compile-time check that the file store satisfies the interface.
var _ Store = (*FileStore)(nil)
