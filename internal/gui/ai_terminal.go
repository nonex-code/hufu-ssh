package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// aiTerminalMaxInput bounds the one command the AI may put on the input line.
const aiTerminalMaxInput = 4096

// terminal_exec waits for the command it sent to end. Every number its
// judgement rests on is named here:
//
//   - aiExecPollInterval: how often the screen is read (50 ms).
//   - aiExecStableWindow: how long the screen must stay byte-identical before
//     a prompt-looking last row counts as "the prompt came back" (400 ms).
//   - aiExecDefaultTimeout and aiExecMinTimeoutS..aiExecMaxTimeoutS: how long
//     terminal_exec waits by default (15 s) and what timeout_s may ask for
//     (1..60 s). A timeout never kills the command: it reports still_running.
//   - aiExecMaxOutputLines / aiExecMaxOutputBytes: the tail budget of the
//     answer (200 lines / 8 KB; the newest end is what is kept).
const (
	aiExecPollInterval   = 50 * time.Millisecond
	aiExecStableWindow   = 400 * time.Millisecond
	aiExecDefaultTimeout = 15 * time.Second
	aiExecMinTimeoutS    = 1
	aiExecMaxTimeoutS    = 60
	aiExecMaxOutputLines = 200
	aiExecMaxOutputBytes = 8 * 1024
)

// aiTerminalMode mirrors config.AIPolicy.Terminal. Bytes written into a live
// shell never pass the daemon's policy or approval gate, so the only way in is
// this setting, and its default never presses Enter.
type aiTerminalMode string

const (
	aiTerminalOff     aiTerminalMode = config.TerminalOff
	aiTerminalFill    aiTerminalMode = config.TerminalFill
	aiTerminalExecute aiTerminalMode = config.TerminalExecute
)

// aiTerminalTarget is the handle the AI may write to: the active tab's shell.
// host is the tab's termHost, whose Send writes to the shell directly —
// through the terminal widget the tracker would read the engine's bytes as
// the human's.
type aiTerminalTarget struct {
	tb   *terminalTab
	host *termHost
	name string // the host alias, for the confirmation dialog
}

// aiTerminalTarget resolves the terminal the human is looking at. It answers
// nil only when there is no tab at all: whether the tab may be written to is
// the gate's business, so the refusals stay distinguishable.
func (a *App) aiTerminalTarget() *aiTerminalTarget {
	tb := a.mainActiveTerminal()
	if tb == nil {
		return nil
	}
	return &aiTerminalTarget{tb: tb, host: tb.cmdHost, name: tb.host}
}

// mainActiveTerminal reads the tab in front on the main thread. The AI's
// terminal tools run on the AI engine's goroutine: reading a.tabs / a.activeTab
// there while the window closes a tab is a data race (and a torn slice header
// would be an out-of-range panic in a goroutine nobody recovers), so the read
// is handed to the main thread. Headless (a test, no window) onMain runs
// inline.
func (a *App) mainActiveTerminal() *terminalTab {
	var tb *terminalTab
	a.onMain(func() { tb = a.activeTerminal() })
	return tb
}

// aiTerminalGate says why the AI may not write to this terminal, or "" when it
// may. The mode is an argument rather than read from the config, so the whole
// decision is testable without an agent.
func aiTerminalGate(mode aiTerminalMode, t *aiTerminalTarget, exec bool) string {
	switch {
	case mode == aiTerminalOff:
		return "terminal input is disabled (ai.policy.terminal=off)"
	case t == nil || t.tb == nil || t.tb.term == nil:
		return "no active terminal"
	case t.tb.isLocal():
		// A local tab has no termHost and no policy layer above it.
		return "local terminal is not writable by AI"
	case t.tb.cmds != nil && t.tb.cmds.Busy():
		// While a handler runs, bytes written to the shell would be held as
		// typeahead for a line nobody typed.
		return "the terminal command layer is busy"
	case t.host == nil:
		return "no active terminal"
	case exec && mode != aiTerminalExecute:
		return "executing needs ai.policy.terminal=execute"
	}
	return ""
}

// ── the per-host AI switches ─────────────────────────────────────────────────

// The confirmation leases 「AI 连接时需要确认」 opens in this window, one per
// host: after a human says yes, further AI requests to that host do not ask
// again until the lease runs out. The daemon keeps its own leases for every
// request that reaches it; these cover the two tools that never do.
var (
	aiHostLeaseMu sync.Mutex
	aiHostLeases  = map[string]time.Time{}
)

// aiHostLeaseValid reports whether a human's yes still covers alias.
func aiHostLeaseValid(alias string, now time.Time) bool {
	aiHostLeaseMu.Lock()
	defer aiHostLeaseMu.Unlock()
	until, ok := aiHostLeases[alias]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(aiHostLeases, alias)
		return false
	}
	return true
}

// aiHostLeaseOpen remembers a yes for the host's confirmation window.
func aiHostLeaseOpen(alias string, until time.Time) {
	aiHostLeaseMu.Lock()
	aiHostLeases[alias] = until
	aiHostLeaseMu.Unlock()
}

// resetAIHostLeases drops every lease (tests).
func resetAIHostLeases() {
	aiHostLeaseMu.Lock()
	aiHostLeases = map[string]time.Time{}
	aiHostLeaseMu.Unlock()
}

// confirmTerminalHost is the human gate for 「AI 连接时需要确认」 on a terminal
// write. It runs on the AI tool goroutine, as approveTerminalWrite does: mygo
// posts the question to the window thread. It is a variable so a headless test
// can pin the answer without a dialog.
var confirmTerminalHost = func(a *App, host, window string) bool {
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        a.window(),
		Type:          mygo.MessageQuestion,
		Title:         tr("AI 连接需要确认"),
		Message:       host,
		Detail:        fmt.Sprintf(tr("AI 请求连接 %s（确认后 %s 内不再询问）"), host, window),
		Buttons:       []string{tr("拒绝"), tr("允许")},
		DefaultButton: 1,
		CancelButton:  0,
	})
	return err == nil && res.Button == 1
}

// aiTerminalHostGate is the per-host AI policy as this window can see it.
//
// Bytes written into a live shell never reach the daemon — termHost.Send hands
// them to the shell directly — so the daemon's aiHostGate never runs for
// terminal_fill or terminal_exec. The two switches still apply:
//
//   - 「允许 AI 操作」off: refused with the daemon's own sentence, word for
//     word, so the model reads the same reason whichever side said no;
//   - 「AI 连接时需要确认」on and no live lease: a human is asked once per
//     confirmation window, and the lease is kept here, in the window holding
//     the terminal.
//
// It returns "" when the write may go ahead. Without an agent (headless tests,
// an older daemon) or for a host the catalogue does not know (a temporary
// connection) there is no per-host policy to apply.
func (a *App) aiTerminalHostGate(t *aiTerminalTarget) string {
	if t == nil || t.name == "" {
		return ""
	}
	ag := a.agentRef()
	if ag == nil {
		return ""
	}
	cfg := ag.Config()
	if cfg == nil {
		return ""
	}
	h := cfg.Hosts[t.name]
	if h == nil {
		return ""
	}
	if !cfg.AIHostAllowed(h) {
		return fmt.Sprintf("AI 不允许操作主机 %s（服务器管理里「允许 AI 操作」已关闭）", t.name)
	}
	if !cfg.AIHostNeedsConfirm(h) {
		return ""
	}
	now := time.Now()
	if aiHostLeaseValid(t.name, now) {
		return ""
	}
	window := cfg.AIHostConfirmWindow(h)
	if !confirmTerminalHost(a, t.name, confirmWindowLabel(window)) {
		return "用户 denied：AI 连接需要确认"
	}
	aiHostLeaseOpen(t.name, now.Add(window))
	return ""
}

// confirmWindowLabel renders a confirmation window for the dialog: whole
// minutes as 「N 分钟」, anything else as Go's own duration string. It is the
// same wording the daemon's approval dialog uses.
func confirmWindowLabel(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", int(d/time.Minute))
	}
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return d.String()
}

// aiTerminalModeNow is the configured terminal policy, defaulting to fill:
// filling the line lets the human press Enter, which is what issue #10 asked
// for, and executing is an explicit opt-in.
func (a *App) aiTerminalModeNow() aiTerminalMode {
	if a.aiTermMode != "" {
		return a.aiTermMode
	}
	if a.ag != nil {
		if cfg := a.ag.Config(); cfg != nil && cfg.AI != nil {
			if m := aiTerminalMode(cfg.AI.Policy.Terminal); m != "" {
				return m
			}
		}
	}
	return aiTerminalFill
}

// sanitizeTerminalInput keeps one line of shell text and refuses anything that
// could turn "fill the line" into "submit it": a newline or a carriage return
// would press Enter, ^C/^D/^U/ESC and the rest would be keys rather than text,
// and a tab would make the shell complete the line behind the tracker's back.
// The rules are hard; repairing the text would hide what was asked for.
func sanitizeTerminalInput(s string) (string, bool) {
	if strings.TrimSpace(s) == "" || len(s) > aiTerminalMaxInput {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", false
		}
	}
	return s, true
}

// aiTerminalSend is the one place the AI's bytes go into a terminal: ^U drops
// whatever is on the shell's line first (the same byte termcmd's own
// enterLocked sends, internal/termcmd/term.go), then the text, and \r only
// when exec is true. Send bypasses the tracker, so the line on screen is not
// the line the tracker holds: mark it unknown, and the next Enter passes it to
// the shell instead of deciding on a line read wrong.
func (a *App) aiTerminalSend(t *aiTerminalTarget, clean string, exec bool) {
	t.host.Send([]byte{0x15})
	if exec {
		t.host.Send([]byte(clean + "\r"))
	} else {
		t.host.Send([]byte(clean))
	}
	if t.tb.cmds != nil {
		t.tb.cmds.MarkExternalTyping()
	}
}

// aiTerminalFill is terminal_fill: put one command on the input line and never
// press Enter, so the human decides whether it runs. It returns the sentence
// the model sees.
func (a *App) aiTerminalFill(text string) (string, error) {
	clean, ok := sanitizeTerminalInput(text)
	if !ok {
		return "", fmt.Errorf("terminal_fill: text must be one line of shell text, at most %d bytes, with no control characters (no newline, no escape); drop the Markdown fence", aiTerminalMaxInput)
	}
	mode := a.aiTerminalModeNow()
	t := a.aiTerminalTarget()
	if why := aiTerminalGate(mode, t, false); why != "" {
		return "", errors.New(why)
	}
	if why := a.aiTerminalHostGate(t); why != "" {
		return "", errors.New(why)
	}
	a.aiTerminalSend(t, clean, false)
	return "已填入终端输入行（未执行），用户按回车后才会运行", nil
}

// ── terminal_exec ───────────────────────────────────────────────────────────

// aiTerminalExecResult is the JSON terminal_exec hands the model. ExitCode is
// a *int and always nil: a terminal session does not report a shell's exit
// status, and a made-up 0 would be a lie, so the field is always null.
type aiTerminalExecResult struct {
	Executed     bool   `json:"executed"`
	Finished     bool   `json:"finished"`
	TimedOut     bool   `json:"timed_out"`
	StillRunning bool   `json:"still_running"`
	ExitCode     *int   `json:"exit_code"`
	Output       string `json:"output"`
	Truncated    bool   `json:"truncated"`
	Note         string `json:"note"`
}

// Only one terminal_exec may wait at a time per terminal: a second call while
// the first is waiting would send its command into the same shell and both
// answers would be a mixture of the two commands' output. The registry is
// keyed by the tab (the terminal), not by the window, so a split pane in
// another tab is still its own terminal.
var (
	aiTerminalExecMu      sync.Mutex
	aiTerminalExecWaiting = map[*terminalTab]bool{}
)

// aiTerminalExecLock takes the terminal's exec slot; false means another
// terminal_exec is already waiting on that terminal.
func aiTerminalExecLock(tb *terminalTab) bool {
	aiTerminalExecMu.Lock()
	defer aiTerminalExecMu.Unlock()
	if aiTerminalExecWaiting[tb] {
		return false
	}
	aiTerminalExecWaiting[tb] = true
	return true
}

func aiTerminalExecUnlock(tb *terminalTab) {
	aiTerminalExecMu.Lock()
	delete(aiTerminalExecWaiting, tb)
	aiTerminalExecMu.Unlock()
}

// aiTerminalWatchTyped marks that the human typed at the keyboard while an
// exec wait is running. Bytes the human types reach the session on the
// widget's write path (shellConn.Write → Session.Typed → OnTyped), while the
// AI's own bytes do not (termHost.Send writes to the shell directly), so
// anything seen here is the human's. The completer is the only other user of
// OnTyped (wireCompleter sets it once when the tab is built) and the exec lock
// keeps the chain at one link, so the previous hook is called through and put
// back when the wait ends.
func aiTerminalWatchTyped(sess *termcmd.Session, typed *atomic.Bool) (restore func()) {
	if sess == nil {
		return func() {}
	}
	prev := sess.OnTyped
	sess.OnTyped = func(p []byte) {
		if len(p) > 0 {
			typed.Store(true)
		}
		if prev != nil {
			prev(p)
		}
	}
	return func() { sess.OnTyped = prev }
}

// aiTerminalExec is terminal_exec: put the command on the active terminal's
// input line, send Enter, then wait for it to end and bring the new output
// back as JSON (see aiTerminalExecResult).
//
// When does it count as ended? In order of trust:
//
//	a) the prompt came back: the last non-empty screen row equals the prompt
//	   shape read off the screen before the send (aiTerminalPromptShape), or
//	   the prompt termcmd.ScreenPrompt finds in front of the echoed command
//	   when the baseline row was not prompt-shaped; only accepted once the
//	   screen has changed from the baseline;
//	b) otherwise the screen has been byte-identical for aiExecStableWindow
//	   (400 ms) and its last row still looks like a prompt — this is what
//	   catches a prompt that changed shape (`cd` changes a cwd prompt); it
//	   never fires while the screen has not changed at all, because a silent
//	   command (sleep) looks exactly like that;
//	c) the timeout (timeout_s, default aiExecDefaultTimeout 15 s, 1..60 s):
//	   the answer says finished:false, timed_out:true, still_running:true and
//	   carries the output so far. The command is left alone, never killed.
//
// It stops waiting early, with finished:false and a note, when the human
// types on the keyboard, switches to another tab, or the tab is closed.
//
// Full-screen programs (the alternate screen) are deliberately not driven:
// nothing reachable from here exposes an alt-screen state (mygo's
// terminal.Terminal has no AltScreen(), and the completer's observer is
// unexported in another package), so terminal_exec cannot tell vim/top apart
// from a shell. It does not guess: inside a full-screen program the prompt
// never comes back, so the answer is the timeout one (finished:false,
// still_running:true) with whatever the screen shows.
func (a *App) aiTerminalExec(ctx context.Context, text string, timeout time.Duration) (string, error) {
	clean, ok := sanitizeTerminalInput(text)
	if !ok {
		return "", fmt.Errorf("terminal_exec: text must be one line of shell text, at most %d bytes, with no control characters (no newline, no escape); drop the Markdown fence", aiTerminalMaxInput)
	}
	if timeout <= 0 {
		timeout = aiExecDefaultTimeout
	}
	mode := a.aiTerminalModeNow()
	t := a.aiTerminalTarget()
	if why := aiTerminalGate(mode, t, true); why != "" {
		return "", errors.New(why)
	}
	if why := a.aiTerminalHostGate(t); why != "" {
		return "", errors.New(why)
	}
	// The gate already refused exec outside the execute mode; what is left is
	// the human's one look at the exact bytes before an Enter is sent with them.
	approve := a.approveTerminal
	if approve == nil {
		approve = a.approveTerminalWrite
	}
	if !approve(t.name, clean) {
		return "", errors.New("user denied")
	}
	if !aiTerminalExecLock(t.tb) {
		return "", errors.New("terminal_exec: this terminal is already waiting for an earlier terminal_exec; wait for it to finish or time out before sending another")
	}
	defer aiTerminalExecUnlock(t.tb)

	scr := completerScreen{h: t.host}
	base := scr.Text()
	prompt := aiTerminalPromptShape(base)

	var typed atomic.Bool
	restore := aiTerminalWatchTyped(t.tb.cmds, &typed)
	defer restore()

	a.aiTerminalSend(t, clean, true)

	answered := func(cur string, finished, timedOut, stillRunning bool, note string) (string, error) {
		return a.aiTerminalExecAnswer(base, cur, clean, prompt, finished, timedOut, stillRunning, note), nil
	}

	lastScreen := base
	lastChange := time.Now()
	seenChange := false

	tick := time.NewTicker(aiExecPollInterval)
	defer tick.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		select {
		case <-ctx.Done():
			return answered(scr.Text(), false, false, true,
				"等待被取消（AI 请求被中止），命令可能还在跑；不要当成已失败")
		case <-deadline.C:
			return answered(scr.Text(), false, true, true,
				fmt.Sprintf("%d 秒没等到提示符，命令可能还在跑；不要当成已失败", int(timeout/time.Second)))
		case <-tick.C:
		}

		// The human took the terminal back, or the tab went away: stop
		// waiting. Both are read on the main thread — this loop is the AI
		// engine's goroutine (see mainActiveTerminal).
		var switched, gone bool
		a.onMain(func() {
			switched = a.activeTerminal() != t.tb
			gone = t.tb.closed || t.tb.term == nil
		})
		if switched {
			return answered(scr.Text(), false, false, true,
				"用户切换了标签页，已停止等待；命令可能还在原终端里跑，不要当成已失败")
		}
		if gone {
			return answered(scr.Text(), false, false, false,
				"终端已被关闭，已停止等待；看不到后续输出")
		}
		if typed.Load() {
			return answered(scr.Text(), false, false, true,
				"等待期间用户输入了按键，已停止等待；命令可能还在跑，不要当成已失败")
		}

		cur := scr.Text()
		if prompt == "" {
			// The row before the send was not prompt-shaped (a program was
			// still printing): once the shell echoes the command back,
			// termcmd.ScreenPrompt names the prompt in front of that echo.
			if p, ok := termcmd.ScreenPrompt(cur, clean); ok {
				if p = strings.TrimRight(p, " \t"); aiTerminalLooksLikePrompt(p) {
					prompt = p
				}
			}
		}
		if cur != lastScreen {
			lastScreen = cur
			lastChange = time.Now()
			if cur != base {
				seenChange = true
			}
		}
		if !seenChange {
			// Nothing happened yet: the shell has not echoed the line. A
			// screen identical to the baseline cannot be told apart from a
			// command still on its way, so only the timeout decides here.
			continue
		}
		last := aiTerminalLastLine(cur)
		if prompt != "" && aiTerminalSamePrompt(last, prompt) {
			return answered(cur, true, false, false,
				"已在当前终端执行并等它结束（屏幕回到提示符）；终端里拿不到退出码，exit_code 恒为 null")
		}
		if time.Since(lastChange) >= aiExecStableWindow && aiTerminalLooksLikePrompt(last) {
			return answered(cur, true, false, false,
				"已在当前终端执行并等它结束（屏幕 400ms 没有变化，最后一行像提示符）；终端里拿不到退出码，exit_code 恒为 null")
		}
	}
}

// aiTerminalExecAnswer builds the JSON answer. The output is scrubbed of the
// vault's literal secrets (redactSecrets, the same list the completer
// scrubs with) before it is bounded, so a secret is never cut in half and
// passed on.
func (a *App) aiTerminalExecAnswer(base, cur, text, prompt string, finished, timedOut, stillRunning bool, note string) string {
	raw := aiTerminalOutput(base, cur, text, prompt, finished)
	raw = redactSecrets(raw, a.completerSecrets())
	out, truncated := aiTerminalBoundOutput(raw)
	res := aiTerminalExecResult{
		Executed:     true,
		Finished:     finished,
		TimedOut:     timedOut,
		StillRunning: stillRunning,
		Output:       out,
		Truncated:    truncated,
		Note:         note,
	}
	b, err := json.Marshal(res)
	if err != nil {
		return `{"executed":true,"finished":false,"timed_out":false,"still_running":true,"exit_code":null,"output":"","truncated":false,"note":"结果编码失败"}`
	}
	return string(b)
}

// aiTerminalExecFinished reads terminal_exec's JSON answer for the panel's
// badge: finished reports finished:true, and known reports that the answer
// was a terminal_exec answer at all (executed:true).
func aiTerminalExecFinished(result string) (finished, known bool) {
	var r aiTerminalExecResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(result)), &r); err != nil || !r.Executed {
		return false, false
	}
	return r.Finished, true
}

// aiTerminalLastLine is the last non-empty screen row, right-trimmed.
func aiTerminalLastLine(screen string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimRight(lines[i], " \t"); strings.TrimSpace(l) != "" {
			return l
		}
	}
	return ""
}

// aiTerminalPromptEnds are the characters a shell prompt ends with. It is a
// heuristic: a prompt is a row ending in one of these, and a shell's default
// prompt ends in one of $ # % > or ❯ (bash, root, zsh, fish, starship). ':'
// is deliberately not one of them: program output ends in a colon far more
// often than a prompt does.
const aiTerminalPromptEnds = "$#%>❯»λ➜"

// aiTerminalLooksLikePrompt says whether a screen row could be a prompt. It is
// used where there is no known prompt to compare against (the screen was not
// on a prompt row before the send) and as the second, weaker half of rule (b).
// It is knowingly a guess: a program whose last output row ends in '>' or '%'
// and then prints nothing for 400 ms can look like a prompt — which is why
// rule (a) (the prompt we saw before the send) is tried first.
func aiTerminalLooksLikePrompt(line string) bool {
	line = strings.TrimRight(line, " \t")
	if line == "" || len(line) > 120 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(line)
	if !strings.ContainsRune(aiTerminalPromptEnds, r) {
		return false
	}
	// "100%" is progress output, not a prompt.
	if r == '%' && len(line) > 1 {
		if c := line[len(line)-2]; (c >= '0' && c <= '9') || c == '.' {
			return false
		}
	}
	return true
}

// aiTerminalPromptShape reads the prompt shape off the screen before the
// command is sent: the last non-empty row is the prompt, or the prompt with
// the human's draft still on the line — then everything up to the last prompt
// terminator followed by a space is the prompt. termcmd.ScreenPrompt cannot
// be used here because it needs the typed line, which before the send is the
// human's draft and unknown.
func aiTerminalPromptShape(screen string) string {
	line := aiTerminalLastLine(screen)
	if line == "" {
		return ""
	}
	if aiTerminalLooksLikePrompt(line) {
		return line
	}
	idx := strings.LastIndexAny(line, aiTerminalPromptEnds)
	if idx >= 0 && idx+1 < len(line) && line[idx+1] == ' ' {
		if head := strings.TrimRight(line[:idx+1], " \t"); aiTerminalLooksLikePrompt(head) {
			return head
		}
	}
	return ""
}

// aiTerminalSamePrompt compares a screen row with the prompt shape.
func aiTerminalSamePrompt(line, prompt string) bool {
	return strings.TrimRight(line, " \t") == strings.TrimRight(prompt, " \t")
}

// aiTerminalOutput is the text the screen gained after the baseline, without
// the command's own echo line and — once the command has finished — without
// the prompt row that closed it.
func aiTerminalOutput(base, cur, text, prompt string, finished bool) string {
	if cur == "" || cur == base {
		return ""
	}
	bl := strings.Split(strings.ReplaceAll(base, "\r\n", "\n"), "\n")
	cl := strings.Split(strings.ReplaceAll(cur, "\r\n", "\n"), "\n")
	i := 0
	for i < len(bl) && i < len(cl) && strings.TrimRight(bl[i], " \t\r") == strings.TrimRight(cl[i], " \t\r") {
		i++
	}
	lines := append([]string(nil), cl[i:]...)
	// The shell echoes the command back on the prompt's own row.
	if len(lines) > 0 && aiTerminalIsEchoLine(lines[0], text, prompt) {
		lines = lines[1:]
	}
	if finished {
		j := len(lines) - 1
		for j >= 0 && strings.TrimSpace(lines[j]) == "" {
			j--
		}
		if j >= 0 {
			last := strings.TrimRight(lines[j], " \t\r")
			if (prompt != "" && last == prompt) || aiTerminalLooksLikePrompt(last) {
				lines = lines[:j]
			}
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// aiTerminalIsEchoLine reports whether a screen row is the shell echoing the
// command back: the command text right after the prompt, nothing else.
func aiTerminalIsEchoLine(line, text, prompt string) bool {
	l := strings.TrimRight(line, " \t\r")
	if text == "" || !strings.HasSuffix(l, text) {
		return false
	}
	head := strings.TrimSuffix(l, text)
	if prompt == "" {
		return strings.TrimSpace(head) == ""
	}
	return strings.TrimSpace(head) == strings.TrimSpace(prompt)
}

// aiTerminalBoundOutput keeps the newest end of the output within 200 lines
// and 8 KB, and says whether anything was dropped.
func aiTerminalBoundOutput(s string) (string, bool) {
	truncated := false
	if lines := strings.Split(s, "\n"); len(lines) > aiExecMaxOutputLines {
		s = strings.Join(lines[len(lines)-aiExecMaxOutputLines:], "\n")
		truncated = true
	}
	if len(s) > aiExecMaxOutputBytes {
		s = tailBytes(s, aiExecMaxOutputBytes)
		truncated = true
	}
	return s, truncated
}

// approveTerminalWrite is the one human gate for ai.policy.terminal=execute.
// It runs on the AI tool goroutine, as approveMCPTool does: mygo posts the
// question to the window thread.
func (a *App) approveTerminalWrite(host, command string) bool {
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        a.window(),
		Type:          mygo.MessageQuestion,
		Title:         tr("AI 请求在终端中执行"),
		Message:       host,
		Detail:        command,
		Buttons:       []string{tr("拒绝"), tr("允许")},
		DefaultButton: 1,
		CancelButton:  0,
	})
	return err == nil && res.Button == 1
}

// ── terminal_fill ───────────────────────────────────────────────────────────

// terminalFillCallable is the AI tool that puts one command on the input line
// of the terminal the human is looking at and never presses Enter.
type terminalFillCallable struct{ a *App }

func (c *terminalFillCallable) Name() string { return "terminal_fill" }

func (c *terminalFillCallable) Description() string {
	return "把一条命令填入用户当前终端（活跃标签页的输入行），只填不按回车：用户自己在终端里按回车后才会运行。" +
		"text 只放命令本身：一行 shell 文本，不要带 Markdown 代码块围栏。" +
		"要真正执行并拿到输出，用 terminal_exec 或 ssh_exec。"
}

func (c *terminalFillCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:   extension.ToolKindFunction,
		Source: extension.HostGo,
		// Writing into a live shell is at least as strong as running a
		// command: declare Exec, and let the effect follow the policy.
		Effects: []admission.Effect{admission.EffectExec},
	}
}

func (c *terminalFillCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{
				"type":        "string",
				"description": "一条 shell 命令（一行，不含换行、回车和控制字符，≤4096 字节；不要代码块围栏）",
			},
		},
		"required": []any{"text"},
	}
}

func (c *terminalFillCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("terminal_fill: %w", err)
	}
	return c.a.aiTerminalFill(args.Text)
}

// ── terminal_exec ───────────────────────────────────────────────────────────

// terminalExecCallable is the AI tool that sends one command to the active
// terminal, waits for it to end and brings the output back.
type terminalExecCallable struct{ a *App }

func (c *terminalExecCallable) Name() string { return "terminal_exec" }

func (c *terminalExecCallable) Description() string {
	return "把一条命令送进用户当前终端并执行（填输入行 + 回车），等它结束，把新输出的文本一起返回（JSON：output、finished、timed_out、still_running、truncated、note；exit_code 恒为 null）。" +
		"只在 ai.policy.terminal=execute 时允许，并且会先请用户确认。" +
		"需要退出码或确定的结果时用 ssh_exec，不要用这个工具；全屏程序里也不要靠它代跑。" +
		"timeout_s 默认 15，允许 1–60；等不到提示符时不会杀命令，会返回 finished:false 和 still_running:true。" +
		"text 只放命令本身：一行 shell 文本，不要带 Markdown 代码块围栏。"
}

func (c *terminalExecCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:   extension.ToolKindFunction,
		Source: extension.HostGo,
		// It presses Enter in a live shell: as strong as running a command.
		Effects: []admission.Effect{admission.EffectExec},
	}
}

func (c *terminalExecCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{
				"type":        "string",
				"description": "一条 shell 命令（一行，不含换行、回车和控制字符，≤4096 字节；不要代码块围栏）",
			},
			"timeout_s": map[string]any{
				"type":        "integer",
				"description": "等命令结束的秒数，1–60，默认 15；超时不会杀命令，返回 still_running:true",
				"minimum":     aiExecMinTimeoutS,
				"maximum":     aiExecMaxTimeoutS,
			},
		},
		"required": []any{"text"},
	}
}

func (c *terminalExecCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Text     string `json:"text"`
		TimeoutS int    `json:"timeout_s"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("terminal_exec: %w", err)
	}
	timeout := aiExecDefaultTimeout
	if args.TimeoutS != 0 {
		if args.TimeoutS < aiExecMinTimeoutS || args.TimeoutS > aiExecMaxTimeoutS {
			return "", fmt.Errorf("terminal_exec: timeout_s must be between %d and %d seconds (got %d)", aiExecMinTimeoutS, aiExecMaxTimeoutS, args.TimeoutS)
		}
		timeout = time.Duration(args.TimeoutS) * time.Second
	}
	return c.a.aiTerminalExec(ctx, args.Text, timeout)
}

// registerAITools installs the window's tool provider with the AI registry.
// It must run before the engine is built (MergeTools copies the providers at
// construction) and at most once per window: the registry is a package-level
// slice that every engine creation appends to, so registering again on each
// settings change would pile providers up.
func (a *App) registerAITools() {
	a.aiToolsOnce.Do(func() {
		ai.RegisterToolProvider(func(ipc.Endpoint) []extension.Callable {
			return []extension.Callable{
				&terminalFillCallable{a: a},
				&terminalExecCallable{a: a},
			}
		})
	})
}
