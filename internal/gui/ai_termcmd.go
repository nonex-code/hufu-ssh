package gui

import (
	"context"
	"errors"
	"strings"

	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// aiTermSession is the part of an ai.Session the terminal's `ai` command used
// to drive: the window's session was one, and a test handed in a stub so the
// command could be exercised without a model behind it. The turn is one
// copilot_send request now, so the interface is kept only
// for the tests that still name it.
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
// same Copilot conversation the panel uses (copilot_send on the current
// server), and the answer is drawn over the prompt with Feed. It returns the
// command's exit code.
//
// The turn is one request: the answer arrives whole, so the terminal shows the
// tools the turn ran and then the reply (it used to stream word by word). The
// panel's message list is deliberately not touched (plan-11 §4.3).
func (a *App) aiTerminalAsk(ctx context.Context, term termcmd.Terminal, text string) int {
	p := &a.aiPanel

	var (
		streaming bool
		on        bool
		convID    string
	)
	a.onMain(func() {
		streaming, on, convID = p.streaming, a.copilotReady(), a.aiConversationID
	})
	if streaming {
		term.Feed([]byte("\r\n" + tr("AI 正在忙，请等它答完或先在面板里点停止") + "\r\n"))
		return 1
	}
	if !on {
		term.Feed([]byte("\r\n" + tr("AI 未启用：在设置里配置 API Key 并开启 Copilot") + "\r\n"))
		return 1
	}
	// termBusy holds the panel's send button for as long as this turn runs:
	// both turns share the server's conversation.
	a.onMain(func() { p.termBusy = true })

	turn, err := a.copilotSend(ctx, convID, text)
	a.onMain(func() {
		p.termBusy = false
		if turn != nil && turn.ConversationID != "" {
			a.aiConversationID = turn.ConversationID
		}
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			term.Feed([]byte("\r\n" + tr("（已中断）") + "\r\n"))
			return 130
		}
		term.Feed([]byte("\r\n❌ " + aiFeedText(err.Error()) + "\r\n"))
		return 1
	}
	// What the model did first, then its answer — the same order the panel's
	// tool cards give.
	for _, tc := range turn.ToolCalls {
		status := tr("完成")
		if tc.IsError {
			status = tr("失败")
		}
		term.Feed([]byte("· " + aiFeedText(tc.Name) + " " + status + "\r\n"))
	}
	if turn.Reply != "" {
		term.Feed([]byte(aiFeedText(turn.Reply)))
	}
	return 0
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
