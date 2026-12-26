package gui

import (
	"context"
	"strings"

	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// aiTermSession is the part of an ai.Session the terminal's `ai` command
// drives: the window's session is one, and a test hands in a stub so the
// command can be exercised without a model behind it.
type aiTermSession interface {
	Send(ctx context.Context, userText string) error
	Deltas() <-chan ai.FrameDelta
	Snapshot() []*model.Message
	Checkpoint() *window.Compaction
	Stop()
	Close()
	Running() bool
}

// aiTerminalAsk is the `ai <text>` command of issue #11: the text goes to the
// same session the AI cockpit uses, and the answer is drawn over the prompt
// with Feed. It returns the command's exit code.
//
// The conversation is the cockpit's own transcript, so what is asked in the
// terminal and what is asked in the panel are one conversation; the panel's
// message list is deliberately not touched (plan-11 §4.3).
func (a *App) aiTerminalAsk(ctx context.Context, term termcmd.Terminal, text string) int {
	p := &a.aiPanel

	// The one busy test is p.streaming. Not aiEng.Session().Running(): that
	// is e.cur, which RestoreSession replaces before a turn even starts, so a
	// running turn would read as idle. Not p.activeSession either: this
	// function sets it itself. It is read on the main thread, as every write
	// of a panel field is.
	var (
		eng       *ai.Engine
		msgs      []*model.Message
		cp        *window.Compaction
		sendSID   string
		streaming bool
	)
	a.onMain(func() {
		eng, msgs, cp, sendSID, streaming = a.aiEng, p.transcript, p.compaction, p.sessionID, p.streaming
	})
	if streaming {
		term.Feed([]byte("\r\n" + tr("AI 正在忙，请等它答完或先在面板里点停止") + "\r\n"))
		return 1
	}
	if eng == nil {
		term.Feed([]byte("\r\n" + tr("AI 未启用：在设置里配置 API Key 并开启 Copilot") + "\r\n"))
		return 1
	}

	var session aiTermSession
	if a.aiTermSess != nil {
		session = a.aiTermSess(msgs, cp)
	} else {
		session = eng.RestoreSession(msgs, cp)
	}
	// Bookkeeping only: aiStop() returns at once while p.streaming is false,
	// so the panel's Stop button cannot stop this turn (Ctrl+C can). termBusy
	// is the other direction: it holds the panel's send button for as long as
	// this turn runs, because both turns would restore the same transcript and
	// the later write-back would drop the other.
	a.onMain(func() {
		if s, ok := session.(*ai.Session); ok {
			p.activeSession = s
		}
		p.termBusy = true
	})

	if err := session.Send(ctx, text); err != nil {
		session.Close()
		a.onMain(func() { p.activeSession, p.termBusy = nil, false })
		term.Feed([]byte("\r\n❌ " + aiFeedText(err.Error()) + "\r\n"))
		return 1
	}

	// A failed turn is its own frame (internal/ai/session.go: no Done, no
	// text), so it is drawn where it arrives; the Done frame then decides the
	// exit code.
	hadErr := false
	for {
		select {
		case d, ok := <-session.Deltas():
			if !ok {
				// The channel is closed: nothing more to draw and nothing to
				// close — Close on a closed session would close it twice.
				a.onMain(func() { p.activeSession, p.termBusy = nil, false })
				if hadErr {
					return 1
				}
				return 0
			}
			if d.Err != nil {
				hadErr = true
				term.Feed([]byte("\r\n❌ " + aiFeedText(d.Err.Error()) + "\r\n"))
			}
			if d.Done {
				// Snapshot and Checkpoint are taken here, before Close:
				// Close ends the turn's goroutine and closes the channel the
				// frames arrived on.
				snap, checkpoint := session.Snapshot(), session.Checkpoint()
				a.onMain(func() {
					// Same rule as the panel's own send: adopt the transcript
					// only if the user is still on this conversation.
					if p.sessionID == sendSID {
						p.transcript, p.compaction = snap, checkpoint
					}
					p.activeSession, p.termBusy = nil, false
				})
				session.Close()
				if hadErr {
					return 1
				}
				return 0
			}
			if d.AppendText != "" {
				term.Feed([]byte(aiFeedText(d.AppendText)))
			}
			// Reasoning stays folded in the panel; the terminal shows the
			// answer and what the model did.
			if d.ToolCallStart != nil {
				term.Feed([]byte("· " + aiFeedText(d.ToolCallStart.Name) + "\r\n"))
			}
			if d.ToolCallEnd != nil {
				status := tr("完成")
				if d.ToolCallEnd.IsError {
					status = tr("失败")
				}
				term.Feed([]byte("· " + aiFeedText(d.ToolCallEnd.Name) + " " + status + "\r\n"))
			}
		case <-ctx.Done():
			// Ctrl+C reaches the handler as a canceled ctx; the session's
			// running flag and done channel are reset by Stop, not by ctx
			// reaching the model call, so Stop is called here explicitly.
			session.Stop()
			a.onMain(func() { p.activeSession, p.termBusy = nil, false })
			term.Feed([]byte("\r\n" + tr("（已中断）") + "\r\n"))
			// Close is left to the turn's own goroutine: it waits for that
			// goroutine to exit, and a model call that ignores the canceled
			// ctx would otherwise hold the prompt hostage.
			return 130
		}
	}
}

// aiFeedText makes model text safe to draw over the prompt: a newline becomes
// CRLF so the cursor returns to the left margin, a tab passes through, and no
// other control byte is written — an escape sequence from the model must not
// move the screen around or switch modes.
func aiFeedText(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString("\r\n")
		case r == '\t':
			b.WriteByte('\t')
		case r < 0x20 || r == 0x7f:
			// dropped
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
