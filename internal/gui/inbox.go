package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// inboxView is the 审批收件箱 page (design #112): the server's approvals as a
// list, one row each, and a click opens the row's panel right under it — the
// whole command, why it needs approval, and the three answers. Only one row is
// open at a time (MEMORY #2).
//
// It reads the same a.pending list the approval popup reads (app.go's attach
// stream keeps it), so an approval answered in the popup or on another client
// leaves this list the moment the server says so.
func (a *App) inboxView(c *ui.Context, t *ui.Theme) {
	s := a.snapshot()
	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).Padding(20, 18).Gap(gapMid).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, tr("审批收件箱 · %d"), len(s.pending)).FontSize(fontPage).Bold()
			ui.Spacer(c)
			ui.Text(c, tr("服务端的审批都在这里：谁先答谁生效")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Padding(20).Gap(gapTight).Children(func() {
			if a.inboxNote != "" {
				ui.Text(c, a.inboxNote).FontSize(fontSmall).TextColor(t.Warning)
			}
			if a.answeredNote != "" {
				// Somebody answered it (this window or another client): the row is
				// gone, the fact is not (design #132, W8 UI-6).
				ui.Text(c, a.answeredNote).FontSize(fontSmall).TextColor(t.TextMuted)
			}
			if len(s.pending) == 0 {
				ui.Text(c, tr("没有等待回答的审批。")).FontSize(fontBody).TextColor(t.TextMuted)
				return
			}
			for _, ap := range s.pending {
				open := a.inboxOpen == ap.ID
				if panelsRow(c, t, "inbox:row:"+ap.ID, open, func() {
					ui.Text(c, approvalSourceLabel(ap.Source)).FontSize(fontMicro).TextColor(t.TextMuted)
					ui.Text(c, approvalTitle(ap)).FontSize(fontBody).SingleLine().Grow(1)
					if ap.TimeoutS > 0 {
						ui.Textf(c, tr("%ds 后超时"), ap.TimeoutS).FontSize(fontMicro).TextColor(t.TextMuted)
					}
				}) {
					if open {
						a.inboxOpen = ""
					} else {
						a.inboxOpen = ap.ID
					}
					a.invalidate()
				}
				if !open {
					continue
				}
				a.inboxPanel(c, t, ap)
			}
		})
	})
}

// inboxPanel is one approval's panel, drawn under its own row: what will run,
// why it needs a human, and the answers.
func (a *App) inboxPanel(c *ui.Context, t *ui.Theme, ap proto.Approval) {
	panelsExpand(c, t, func() {
		if ap.Command != "" {
			ui.Text(c, ap.Command).Font(mono).FontSize(fontSmall)
		}
		if ap.Local != "" || ap.Remote != "" {
			ui.Textf(c, "%s → %s", ap.Local, ap.Remote).Font(mono).FontSize(fontSmall)
		}
		if ap.Reason != "" {
			panelsDetail(c, t, tr("为什么需要审批"), ap.Reason)
		}
		panelsActions(c, func() {
			ctButton(c, t, "inbox:allow:"+ap.ID, tr("批准"), ctButtonPrimary,
				tr("允许这一次操作"), func() { a.inboxAnswer(ap.ID, true) })
			ctButton(c, t, "inbox:deny:"+ap.ID, tr("拒绝"), ctButtonRowDanger,
				tr("拒绝这一次操作"), func() { a.inboxAnswer(ap.ID, false) })
			// The dry run is an answer the server does not take yet: say so in
			// the page rather than pretend the click did it.
			ctButton(c, t, "inbox:dry:"+ap.ID, tr("只做预检"), ctButtonPlain,
				tr("先跑一次只读预检"), func() {
					a.inboxNote = tr("只做预检要服务端支持 dry-run（尚未接入）；现在只能用「批准」或「拒绝」作答。")
					a.invalidate()
				})
		})
	})
}

// inboxAnswer answers the approval through the same a.decide the popup uses:
// one answer, one place that talks to the server.
func (a *App) inboxAnswer(id string, allow bool) {
	a.inboxNote = ""
	if a.inboxOpen == id {
		a.inboxOpen = ""
	}
	a.decide(id, allow)
}

// approvalSourceLabel names who asked, in words: the source the daemon puts on
// the request (proto.SourceAI, SourceCLI, SourceGUI, SourceMCP).
func approvalSourceLabel(source string) string {
	switch source {
	case proto.SourceAI:
		return tr("AI")
	case proto.SourceCLI:
		return tr("命令行")
	case proto.SourceMCP:
		return tr("MCP")
	case proto.SourceGUI:
		return tr("窗口")
	}
	return tr("未知来源")
}
