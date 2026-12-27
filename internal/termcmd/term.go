// Package termcmd is the layer that lets a few commands typed inside a remote
// shell be handled on this side: the line never reaches the remote shell, its
// output is drawn locally, and the prompt is put back afterwards.
//
// Nothing here knows about a particular command. A command is a Handler
// registered by name; the engine, the line tracker and the terminal plumbing
// are the same for every one of them, which is what makes xup/xdn the first
// users of a layer a Markdown viewer or an inline completer can plug into
// without touching it.
package termcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// defaultRedrawWait bounds the wait for the shell to answer ^U with a fresh
// prompt. It is a safety net, not a delay: the redraw normally arrives in one
// round trip and Output ends the wait immediately.
const defaultRedrawWait = 200 * time.Millisecond

// defaultVerifyWait bounds how long a pressed Enter is held while the screen
// catches up with the typed line (issue #18). On a real connection the shell's
// echo of the last keys can still be on its way when Enter is pressed; the
// echo comes back in one round trip, so this is only a safety net for a screen
// that will never show the line (a shell with echo off, or another writer on
// the line).
const defaultVerifyWait = 300 * time.Millisecond

// defaultVerifyGap is the least time between two looks at the screen while an
// Enter is held. Reading the screen text and scanning it costs a couple of
// milliseconds on a long scrollback, and a remote that is printing a lot (a
// build log, tail -f) delivers a chunk per line: the screen is looked at a few
// times in the hold, not once per chunk. The hold's last look (the deadline)
// is never skipped, so a chunk folded into the gap still decides the line.
const defaultVerifyGap = 25 * time.Millisecond

// Key is the named key the terminal hands over. Only the two keys the session
// acts on itself arrive here: Enter and Ctrl-C. Every other key is the shell's,
// and the session sees it as the bytes the widget typed for it
// (Conn.Write → Typed): forwarded while it is idle, held as typeahead while a
// handler runs.
type Key int

const (
	KeyEnter Key = iota
	KeyCtrlC
)

// Terminal is what the engine and a handler may do to the session's terminal.
type Terminal interface {
	// Cols is the visible width, for wrapping local output.
	Cols() int
	// Feed writes local output as if the remote program had written it.
	Feed(b []byte)
	// Send hands bytes to the remote shell as if typed. It must not come back
	// through the terminal's write path, or the tracker would see the engine's
	// own bytes as the user's.
	Send(b []byte)
	// Text is the screen and scrollback text, wrapped lines joined.
	Text() string
	// Ask shows a prompt and waits for one key. The prompt and the answer
	// stay on this side: nothing reaches the shell. Ctrl-C or Escape returns
	// context.Canceled.
	Ask(ctx context.Context, prompt string) (byte, error)
}

// Handler is one client-side command: a plain line starting with its name runs
// it here instead of in the remote shell.
type Handler interface {
	Name() string
	// Run does the work and returns the exit code. It prints its own lines
	// through Invocation.Term.
	Run(ctx context.Context, inv *Invocation) int
}

// Invocation is one intercepted call.
type Invocation struct {
	// Args are the operands with quoting removed; Raw the same operands as
	// written, for telling a $-expansion or a brace expansion from a literal.
	Args []string
	Raw  []string
	// Dollar and Brace are set when the line used $... or {a,b}: nothing on
	// this side can expand them, and passing the line on is not an option
	// (the shell never sees it), so handlers that take paths refuse.
	Dollar bool
	Brace  bool
	Term   Terminal
	// Env is the capability bundle the window handed to the session (dialogs,
	// an SFTP bridge, a local working directory). The core never looks at it.
	Env any
}

// Verdict is what the engine decided about one typed line.
type Verdict int

const (
	// VerdictPass lets the remote shell have the line.
	VerdictPass Verdict = iota
	// VerdictRun handles the line here.
	VerdictRun
	// VerdictNote passes the line but says why it was not handled: it looks
	// like one of ours behind a prefix command, in quotes, or with shell
	// syntax around it.
	VerdictNote
)

// Decision is the engine's answer for one line.
type Decision struct {
	Verdict Verdict
	Handler Handler
	Inv     *Invocation
	Note    string
}

// Engine is the registry of client-side commands. Adding one is adding a
// Handler; nothing else in the layer changes.
type Engine struct {
	handlers map[string]Handler
	// Tr localizes the engine's own messages; a window sets it to its own
	// translation function. Nil leaves them as written.
	Tr func(string) string
}

// NewEngine builds an engine over the given handlers.
func NewEngine(handlers ...Handler) *Engine {
	e := &Engine{handlers: map[string]Handler{}}
	for _, h := range handlers {
		e.Register(h)
	}
	return e
}

// Register adds a handler under its name.
func (e *Engine) Register(h Handler) {
	if h == nil {
		return
	}
	e.handlers[h.Name()] = h
}

func (e *Engine) tr(s string) string {
	if e.Tr != nil {
		return e.Tr(s)
	}
	return s
}

// wrapperCommands are the prefixes that make a handler name an argument
// rather than the command: `sudo xup a` is the shell's business.
var wrapperCommands = map[string]bool{
	"sudo": true, "doas": true, "pkexec": true, "env": true, "nohup": true,
	"time": true, "nice": true, "ionice": true, "command": true, "exec": true,
	"xargs": true, "strace": true, "watch": true,
}

// WrapperCommand reports whether a word is one of the prefixes that make a
// command name an argument rather than the command itself (`sudo xup a` is
// the shell's business). It is the same list Decide uses, exported so an
// observer such as the completer's key normalisation reads one rule, not a
// copy that can drift.
func WrapperCommand(name string) bool { return wrapperCommands[name] }

// ScreenPrompt is the prompt in front of a typed line, as screenPrompt reads
// it: the last non-empty screen line must end with exactly the typed line —
// the cross-check that keeps a mis-tracked line from being acted on — and
// what stands before it is the prompt. Exported so an observer (the
// completer's capture) checks a line against the screen by the same rule
// Decide uses before intercepting it.
func ScreenPrompt(screen, line string) (string, bool) { return screenPrompt(screen, line) }

// Decide reads one line and says whether it is a call of a registered
// handler. Anything it cannot read with certainty is passed to the shell.
func (e *Engine) Decide(line string) Decision {
	ln := Parse(line)
	if ln.Incomplete || len(ln.Words) == 0 {
		return Decision{Verdict: VerdictPass}
	}
	first := ln.Words[0]
	bare := ln.Raw[0] == first
	if h, ok := e.handlers[first]; ok && bare {
		if ln.Meta {
			// `xup a; ls`: the shell has to run the rest, so the whole line goes to it.
			return Decision{Verdict: VerdictNote, Note: e.note(first)}
		}
		// A $ or a brace that made it into a word is refused by the handler
		// whether it was quoted or not: a file literally called "$HOME/a.txt"
		// is a typo far more often than a file (issue #2 §10 case 17).
		dollar, brace := ln.Dollar, ln.Brace
		for _, w := range ln.Words[1:] {
			if strings.ContainsRune(w, '$') {
				dollar = true
			}
			if strings.ContainsAny(w, "{},}") {
				brace = true
			}
		}
		return Decision{
			Verdict: VerdictRun,
			Handler: h,
			Inv: &Invocation{
				Args:   ln.Words[1:],
				Raw:    ln.Raw[1:],
				Dollar: dollar,
				Brace:  brace,
			},
		}
	}

	// Passed, but worth a line of explanation: quoted command word, a wrapper
	// in front of it, or shell syntax around it.
	for i, w := range ln.Words {
		if _, ok := e.handlers[w]; !ok {
			continue
		}
		switch {
		case i == 0 && !bare, i == 1 && wrapperCommands[ln.Words[0]], ln.Meta:
			return Decision{Verdict: VerdictNote, Note: e.note(w)}
		}
	}
	return Decision{Verdict: VerdictPass}
}

func (e *Engine) note(name string) string {
	return fmt.Sprintf(e.tr("%s: 该行含 shell 语法或前缀命令，未作为 %s 处理"), name, name)
}

type sessState int

const (
	stIdle sessState = iota
	stAwaiting
	stRunning
	// stVerifying: Enter was pressed on a line that looks like a handler's,
	// but the screen does not end with it yet (the shell's echo is still in
	// flight). The Enter is held until the screen agrees or the wait runs out
	// (issue #18: on a real connection the echo lags the keys, and giving the
	// line to the shell at once sent `xdn ...` to `command not found`).
	stVerifying
)

// Session is one tab's view of the layer: it follows the line being typed,
// takes Enter when a handler should run, and puts the prompt back afterwards.
//
// The window forwards three things (see Typed, Output, OnKey) and nothing
// else. Handlers never talk to the session; they get the Terminal.
type Session struct {
	eng  *Engine
	term Terminal
	// Env is handed to every handler as Invocation.Env.
	Env any
	// RedrawWait bounds the wait for the shell's prompt after ^U; tests set it
	// short. Zero means defaultRedrawWait.
	RedrawWait time.Duration
	// VerifyWait bounds the wait for the screen's echo of a typed line before
	// Enter is given back to the shell; tests set it short. Zero means
	// defaultVerifyWait.
	VerifyWait time.Duration
	// OnTyped, when set, is told the bytes that went to the remote shell while
	// the session is idle, right after the line tracker saw them. It is a
	// read-only side channel for observers (the completer's draft line): no
	// return value, nothing waits for it, and the typeahead branch never calls
	// it — bytes held while a handler runs are not the user typing at a prompt.
	OnTyped func(p []byte)
	// OnOutput, when set, is called every time the remote shell's output has
	// reached the screen. It carries no bytes: whoever needs them reads the
	// terminal's own read path.
	OnOutput func()

	mu     sync.Mutex
	tr     Tracker
	state  sessState
	dec    Decision
	prompt string
	// verifyLine and verifyDec are the held Enter's line and decision while
	// state is stVerifying; verifyAt is when the screen was last read for it.
	verifyLine string
	verifyDec  Decision
	verifyAt   time.Time
	// verifyTick is the catch-up look a coalesced chunk (one that arrived
	// inside the gap) armed: it reads the screen when the gap is over.
	verifyTick *time.Timer
	cancel     context.CancelFunc
	timer      *time.Timer
	typed      []byte // typeahead collected while a handler runs
	askCh      chan byte
}

// NewSession binds an engine to one terminal.
func NewSession(eng *Engine, term Terminal) *Session {
	return &Session{eng: eng, term: term}
}

// Typed is called on the terminal's write path, with the bytes about to go to
// the remote shell. It returns the bytes that may go; while a handler is
// running the keyboard is kept as typeahead instead, except Ctrl-C, which
// cancels the work and is not replayed.
func (s *Session) Typed(p []byte) []byte {
	s.mu.Lock()
	if s.state == stIdle {
		s.tr.Typed(p)
		hook := s.OnTyped
		// The observer is called with the lock released: it runs on the write
		// path and may call back into the session (Busy, or Send through the
		// host), which would deadlock on s.mu.
		s.mu.Unlock()
		if hook != nil {
			hook(p)
		}
		return p
	}
	defer s.mu.Unlock()
	if s.askCh != nil {
		// A key for Ask: the first answer wins, the rest is swallowed — it was
		// typed at a question, not at the shell.
		for _, b := range p {
			if b == 0x03 || b == 0x1b || (b >= 0x20 && b < 0x7f) {
				select {
				case s.askCh <- b:
				default:
				}
				break
			}
		}
		return nil
	}
	if i := bytes.IndexByte(p, 0x03); i >= 0 {
		s.cancelLocked()
		rest := make([]byte, 0, len(p)-1)
		rest = append(rest, p[:i]...)
		rest = append(rest, p[i+1:]...)
		p = rest
	}
	s.typed = append(s.typed, p...)
	return nil
}

// Output is called with each chunk the remote shell wrote, after the chunk
// has been shown: the first chunk after ^U is the redrawn prompt, and its
// arrival is what lets the handler start and wipe that line. While an Enter
// is held waiting for the screen to catch up, its arrival is what lets the
// line be read and decided.
func (s *Session) Output(p []byte) {
	s.mu.Lock()
	switch s.state {
	case stAwaiting:
		s.beginLocked()
	case stVerifying:
		s.verifyLocked()
	}
	hook := s.OnOutput
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
}

// OnKey is what the terminal calls for a named key. It reports whether the
// key was taken, in which case nothing is sent to the remote shell.
//
// It knows only the two keys the session acts on itself, KeyEnter and
// KeyCtrlC. Every other key is the shell's: its bytes reach the session
// through the write path instead (Conn.Write → Typed), which forwards them
// while the session is idle and holds them as typeahead while a handler runs.
// A key OnKey does not know is not taken.
func (s *Session) OnKey(k Key) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch k {
	case KeyCtrlC:
		if s.askCh != nil {
			select {
			case s.askCh <- 0x03:
			default:
			}
			return true
		}
		if s.state == stVerifying {
			// The Enter is held and the shell still has the line: the ^C goes
			// to it, and the held Enter and anything typed since are dropped.
			s.dropVerifyLocked()
			s.state = stIdle
			s.typed = nil
			s.tr.Reset()
			s.term.Send([]byte{0x03})
			return true
		}
		if s.state != stIdle {
			s.cancelLocked()
			return true
		}
		return false
	case KeyEnter:
		if s.askCh != nil {
			// Enter at a question ends it (Ask reads it as a cancel); it is not
			// a line for the shell to get later.
			select {
			case s.askCh <- 0x0d:
			default:
			}
			return true
		}
		if s.state != stIdle {
			// The text of the line already went through Typed; the Enter is
			// remembered so the replay can tell where the line ended.
			s.typed = append(s.typed, '\r')
			return true
		}
		return s.enterLocked()
	}
	return false
}

// Busy reports whether a handler is running or about to.
func (s *Session) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state != stIdle
}

// MarkExternalTyping marks the line the terminal shows as one the tracker
// cannot mirror: a client-side writer (the AI cockpit) put bytes into the
// shell through termHost.Send, which bypasses the tracker, so tr.buf is not
// what is on screen. Unknown is the honest state for that line: the next Enter
// passes it to the shell instead of deciding on a line read wrong.
func (s *Session) MarkExternalTyping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tr.unknown = true
}

// Prompt is the prompt the running handler's line was typed at, as the screen
// showed it (issue #18: the transfer commands ask it to erase their own probes
// off the screen by the rows they took). Empty outside a handler.
func (s *Session) Prompt() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prompt
}

// Insert mirrors bytes that a client-side observer (the completer's candidate
// or an abbreviation) put into the shell's line behind the tracker's back. They
// reach the shell through Send, never through Typed, so the tracker would keep
// the line as it was before the insertion and the next Enter's screen
// cross-check would fail; feeding the same bytes here keeps the two in step.
func (s *Session) Insert(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != stIdle {
		return
	}
	s.tr.Typed(p)
}

// Ask shows a prompt and waits for one printable key, or Ctrl-C / Escape
// (context.Canceled). It is the handler's way to ask a question like the
// conflict prompt; the line stays on this side and never reaches the shell.
func (s *Session) Ask(ctx context.Context, prompt string) (byte, error) {
	s.mu.Lock()
	if s.state != stRunning {
		s.mu.Unlock()
		return 0, errors.New("termcmd: Ask outside a running handler")
	}
	ch := make(chan byte, 1)
	s.askCh = ch
	s.mu.Unlock()

	s.term.Feed([]byte(prompt))
	end := func() {
		s.mu.Lock()
		s.askCh = nil
		s.mu.Unlock()
		s.term.Feed([]byte("\r\n"))
	}
	select {
	case b := <-ch:
		end()
		if b == 0x03 || b == 0x1b || b == 0x0d {
			return 0, context.Canceled
		}
		s.term.Feed([]byte(string(b) + "\r\n"))
		return b, nil
	case <-ctx.Done():
		end()
		return 0, ctx.Err()
	}
}

// Close cancels whatever is running; the tab is going away.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.askCh != nil {
		select {
		case s.askCh <- 0x03:
		default:
		}
	}
	s.cancelLocked()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.verifyLine = ""
	s.verifyDec = Decision{}
	s.verifyAt = time.Time{}
	if s.verifyTick != nil {
		s.verifyTick.Stop()
		s.verifyTick = nil
	}
	s.state = stIdle
}

func (s *Session) cancelLocked() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Session) enterLocked() bool {
	line, ok := s.tr.Line()
	if !ok {
		// Something the tracker cannot mirror was typed: pass the line on
		// rather than risk running a command read wrong.
		s.tr.Reset()
		return false
	}
	if strings.TrimSpace(line) == "" {
		s.tr.Reset()
		return false
	}
	dec := s.eng.Decide(line)
	if dec.Verdict != VerdictRun {
		if dec.Verdict == VerdictNote && dec.Note != "" {
			// Printed above the shell's own "command not found": ordering it
			// after would mean matching the shell's localized output.
			s.term.Feed([]byte("\r\n" + dec.Note + "\r\n"))
		}
		s.tr.Reset()
		return false
	}
	prompt, ok := screenPrompt(s.term.Text(), line)
	if ok {
		s.interceptLocked(prompt, dec)
		return true
	}
	// The line reads as a handler's, but the screen does not end with it yet.
	// On a real connection the shell's echo of the last keys can still be in
	// flight when Enter is pressed (issue #18: the check read a screen a round
	// trip behind the typing and sent the whole line to the shell). Hold the
	// Enter and look again as the output reaches the screen; if the echo never
	// agrees, the line is the shell's, as before.
	s.verifyLine, s.verifyDec = line, dec
	s.state = stVerifying
	wait := s.VerifyWait
	if wait <= 0 {
		wait = defaultVerifyWait
	}
	s.timer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.state != stVerifying {
			return
		}
		// The deadline looks once more without the gap: the chunk that carried
		// the echo may have been folded into it.
		s.verifyAt = time.Time{}
		if !s.verifyLocked() {
			s.releaseEnterLocked()
		}
	})
	return true
}

// interceptLocked takes the line from the shell: the prompt it was typed at is
// remembered for the redraw, ^U drops the shell's copy of the line, and the
// handler starts once the shell's fresh prompt has reached the screen.
func (s *Session) interceptLocked(prompt string, dec Decision) {
	s.dropVerifyLocked()
	s.tr.Reset()
	s.dec = dec
	s.prompt = prompt
	s.state = stAwaiting
	// ^U makes the shell drop the line it has and redraw its prompt.
	s.term.Send([]byte{0x15})
	wait := s.RedrawWait
	if wait <= 0 {
		wait = defaultRedrawWait
	}
	s.timer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.state == stAwaiting {
			s.beginLocked()
		}
	})
}

// verifyLocked re-reads the screen while an Enter is held; once the echo has
// caught up the line is intercepted as if the screen had shown it at once. It
// reports whether the line was intercepted. Calls closer together than
// defaultVerifyGap are coalesced: only the first reads the screen, and the ones
// that follow arm one look for the moment the gap is over, so an echo arriving
// in two chunks inside a gap is read then, not at the deadline.
func (s *Session) verifyLocked() bool {
	if !s.verifyAt.IsZero() {
		if since := time.Since(s.verifyAt); since < defaultVerifyGap {
			if s.verifyTick == nil {
				s.verifyTick = time.AfterFunc(defaultVerifyGap-since, func() {
					s.mu.Lock()
					defer s.mu.Unlock()
					s.verifyTick = nil
					if s.state == stVerifying {
						s.verifyAt = time.Time{}
						s.verifyLocked()
					}
				})
			}
			return false
		}
	}
	s.verifyAt = time.Now()
	prompt, ok := screenPrompt(s.term.Text(), s.verifyLine)
	if !ok {
		return false
	}
	dec := s.verifyDec
	s.interceptLocked(prompt, dec)
	return true
}

// releaseEnterLocked gives up on a held Enter: the screen never showed the
// line, so the line is the shell's. The Enter the widget did not send is sent
// here, followed by anything typed while it was held.
func (s *Session) releaseEnterLocked() {
	s.dropVerifyLocked()
	s.tr.Reset()
	s.state = stIdle
	s.term.Send([]byte("\r"))
	if len(s.typed) > 0 {
		replay := s.typed
		s.typed = nil
		s.tr.Typed(replay)
		s.term.Send(replay)
	}
}

// dropVerifyLocked forgets the held Enter and its timers.
func (s *Session) dropVerifyLocked() {
	for _, t := range []**time.Timer{&s.timer, &s.verifyTick} {
		if *t != nil {
			(*t).Stop()
			*t = nil
		}
	}
	s.verifyLine = ""
	s.verifyDec = Decision{}
	s.verifyAt = time.Time{}
}

// beginLocked starts the handler: the prompt ^U produced is on screen, wipe
// the line and print from its start.
func (s *Session) beginLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.term.Feed([]byte("\r\x1b[K"))
	s.state = stRunning
	dec := s.dec
	s.dec = Decision{}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	inv := dec.Inv
	inv.Term = s.term
	inv.Env = s.Env
	go func() {
		code := dec.Handler.Run(ctx, inv)
		s.mu.Lock()
		s.finishLocked(code)
		s.mu.Unlock()
	}()
}

// finishLocked puts a prompt back and replays the typeahead. The prompt is
// drawn here rather than asked for: a bare Enter to the shell would clear its
// $?.
func (s *Session) finishLocked(code int) {
	_ = code
	s.cancel = nil
	s.state = stIdle
	replay := s.filterTypeahead()
	s.term.Feed([]byte("\r\n" + s.prompt))
	if len(replay) > 0 {
		// Replayed bytes are the user's typing as far as the next line is
		// concerned: let the tracker see them too.
		s.tr.Typed(replay)
		s.term.Send(replay)
	}
}

// pasteRefused is the one line shown when a paste block typed while a handler
// ran is dropped: the block is not a command, so it is not run and not passed
// on.
const pasteRefused = "另一个命令正在运行，粘贴的输入未执行"

// dropPasteBlocks takes every paste block out of buf and says so, once. What
// stands between pasteStart and pasteEnd is the terminal speaking to the
// program that asked for bracketed paste, not a line for the shell: replaying
// it would put control sequences in the shell's line buffer. A block whose
// pasteEnd never arrived is dropped to the end of the buffer. The session
// keeps no paste state of its own — this reads only the bytes at hand.
func (s *Session) dropPasteBlocks(buf []byte) []byte {
	i := bytes.Index(buf, pasteStartSeq)
	if i < 0 {
		return buf
	}
	var keep []byte
	for i >= 0 {
		keep = append(keep, buf[:i]...)
		rest := buf[i+len(pasteStartSeq):]
		j := bytes.Index(rest, pasteEndSeq)
		if j < 0 {
			// Never closed: the rest of the buffer is paste as far as this
			// buffer can tell.
			buf = nil
			break
		}
		buf = rest[j+len(pasteEndSeq):]
		i = bytes.Index(buf, pasteStartSeq)
	}
	keep = append(keep, buf...)
	s.term.Feed([]byte(s.eng.tr(pasteRefused) + "\r\n"))
	return keep
}

// filterTypeahead takes the lines typed while a handler ran and drops the ones
// that are client-side commands themselves: only one runs at a time, so the
// second is answered here instead of being sent to the shell to come back as
// "command not found". A paste block goes the same way (dropPasteBlocks). An
// unfinished line stays as typeahead.
func (s *Session) filterTypeahead() []byte {
	buf := s.typed
	s.typed = nil
	buf = s.dropPasteBlocks(buf)
	var out []byte
	for len(buf) > 0 {
		// Enter leaves a \r here, a paste may leave \n or \r\n: both end a line.
		i := bytes.IndexAny(buf, "\r\n")
		if i < 0 {
			out = append(out, buf...)
			break
		}
		line := string(buf[:i])
		buf = buf[i+1:]
		if strings.TrimSpace(line) == "" {
			// A blank line has nothing to submit: another \r only makes the
			// shell run an empty command, and a pasted run of newlines would
			// do it again for every one of them.
			if len(out) > 0 && out[len(out)-1] == '\r' {
				continue
			}
			out = append(out, '\r')
			continue
		}
		if strings.HasPrefix(string(buf), "\n") {
			buf = buf[1:] // \r\n: one line break
		}
		if dec := s.eng.Decide(line); dec.Verdict == VerdictRun && dec.Handler != nil {
			name := ""
			if dec.Handler != nil {
				name = dec.Handler.Name()
			}
			s.term.Feed([]byte(fmt.Sprintf(s.eng.tr("%s: 另一个命令正在运行，该行未执行"), name) + "\r\n"))
			continue
		}
		out = append(out, line...)
		out = append(out, '\r')
	}
	return out
}

// screenPrompt is the prompt in front of the typed line. The last non-empty
// screen line must end with exactly what was typed — that is the cross-check
// that keeps a mis-tracked line from being intercepted — and what stands
// before it is the prompt to draw again at the end.
func screenPrompt(screen, line string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimRight(lines[i], "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if !strings.HasSuffix(l, line) {
			return "", false
		}
		return l[:len(l)-len(line)], true
	}
	return "", false
}
