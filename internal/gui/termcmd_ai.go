package gui

import (
	"context"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// aiCmd is the client-side command "ai": the line never reaches the remote
// shell; the natural-language text goes to the same AI session the cockpit
// uses, and the answer is drawn over the prompt with Feed.
//
// The line is a plain line the human typed, so the tracker sees it and Enter
// is the layer's: Engine.Decide gives VerdictRun for a bare `ai` first word,
// and VerdictNote for a line with shell syntax around it, which the shell
// runs as usual.
type aiCmd struct{}

func (aiCmd) Name() string { return "ai" }

func (aiCmd) Run(ctx context.Context, inv *termcmd.Invocation) int {
	text := strings.TrimSpace(strings.Join(inv.Args, " "))
	if text == "" {
		inv.Term.Feed([]byte("\r\n" + tr("用法：ai <自然语言，例如：ai 看看磁盘>") + "\r\n"))
		return 2
	}
	// xferDeps is the capability bundle wireCommands hands every session: it
	// already carries the window and the tab (gui/termcmd.go).
	d, ok := inv.Env.(*xferDeps)
	if !ok || d == nil || d.a == nil {
		inv.Term.Feed([]byte("\r\n" + tr("AI 未启用：在设置里配置 API Key 并开启 Copilot") + "\r\n"))
		return 1
	}
	return d.a.aiTerminalAsk(ctx, inv.Term, d.tb, text)
}
