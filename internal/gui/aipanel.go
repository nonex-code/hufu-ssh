package gui

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"
	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// ── Panel state ────────────────────────────────────────────────────────────

// aiPanelDefaultMainShare is where the main area and the panel start: the
// main area keeps this percentage of the split and the panel takes the rest.
// A double click on the divider puts them back there.
const aiPanelDefaultMainShare = 70

// aiPanelState is the UI state for the right-side AI Copilot panel.
type aiPanelState struct {
	open bool // toggled by Ctrl+Shift+A
	// mainShare is the percentage of the split the main area keeps while the
	// panel is open; the divider between them drags it. 0 until first shown.
	mainShare float32
	tab       string // "chat" | "history" | "context"

	// Chat tab.
	messages      []aiPanelMsg
	input         string
	streaming     bool
	activeSession *ai.Session // non-nil while streaming
	// termBusy is set while the terminal's `ai` command is answering. It
	// holds the panel's send button: the two share one transcript, and two
	// turns at once would each restore the same history.
	termBusy bool
	scroll   ui.ScrollState

	// Conversation history. Main thread only.
	sessionID      string
	sessionTitle   string
	transcript     []*model.Message
	compaction     *window.Compaction
	sessions       []aiSessionSummary
	sessionsLoaded bool
	sessionsErr    string
	selecting      bool
	selected       map[string]bool
	// delAsk is the one conversation whose 删除会话 was pressed once, and
	// delAskBulk says 删除所选 was: the confirmation strip is drawn in the
	// history list, under the row that asked (#513), and 确认 deletes.
	delAsk     string
	delAskBulk bool

	// Markdown options for streaming.
	mdOpts markdown.Options
}

type aiPanelMsg struct {
	role  string // "user" | "ai"
	text  string // user messages
	done  bool   // false while AI streaming
	parts []aiPanelPart
}

// aiPanelPart is one block in the order the model produced it. Keeping the
// order here is what lets thinking, prose and tool calls render as they
// happened rather than in buckets at the end.
type aiPanelPart struct {
	kind   string // "text" | "reasoning" | "tools" | "events"
	text   string
	open   *bool // reasoning, tools and events fold
	tools  []aiToolCard
	events []aiPanelEvent
}

// openState keeps the disclosure's state on the heap: the parts slice can
// reallocate as the reply grows, so a pointer into the slice would go stale
// under the widget that holds it across frames.
func (p *aiPanelPart) openState() *bool {
	if p.open == nil {
		p.open = new(bool)
	}
	return p.open
}

type aiPanelEvent struct {
	Kind string `json:"kind"` // "notice" | "decision" | "interrupt"
	Text string `json:"text"`
}

type aiToolCard struct {
	id       string
	name     string
	args     string
	status   string // "running" | "done" | "error"
	result   string
	output   string
	duration string
	open     bool
}

func (m *aiPanelMsg) lastPart() *aiPanelPart {
	if len(m.parts) == 0 {
		return nil
	}
	return &m.parts[len(m.parts)-1]
}

func (m *aiPanelMsg) appendText(s string) {
	if s == "" {
		return
	}
	if p := m.lastPart(); p != nil && p.kind == "text" {
		p.text += s
		return
	}
	m.parts = append(m.parts, aiPanelPart{kind: "text", text: s})
}

func (m *aiPanelMsg) appendReasoning(s string) {
	if s == "" {
		return
	}
	if p := m.lastPart(); p != nil && p.kind == "reasoning" {
		p.text += s
		return
	}
	m.parts = append(m.parts, aiPanelPart{kind: "reasoning", text: s})
}

func (m *aiPanelMsg) appendTool(tc aiToolCard) {
	if p := m.lastPart(); p != nil && p.kind == "tools" {
		p.tools = append(p.tools, tc)
		return
	}
	m.parts = append(m.parts, aiPanelPart{kind: "tools", tools: []aiToolCard{tc}})
}

func (m *aiPanelMsg) appendToolOutput(s string) {
	if s == "" {
		return
	}
	for pi := len(m.parts) - 1; pi >= 0; pi-- {
		p := &m.parts[pi]
		for ti := len(p.tools) - 1; ti >= 0; ti-- {
			if p.tools[ti].status == "running" {
				p.tools[ti].output += s
				return
			}
		}
	}
}

func (m *aiPanelMsg) finishTool(end *ai.ToolCallEnd) {
	for pi := len(m.parts) - 1; pi >= 0; pi-- {
		p := &m.parts[pi]
		for ti := range p.tools {
			tc := &p.tools[ti]
			if tc.status != "running" {
				continue
			}
			if end.ID != "" && tc.id != "" {
				if tc.id != end.ID {
					continue
				}
			} else if tc.name != end.Name {
				continue
			}
			tc.status = "done"
			if end.IsError {
				tc.status = "error"
			}
			tc.result = end.Result
			tc.duration = end.Duration.String()
			return
		}
	}
}

func (m *aiPanelMsg) appendEvent(ev aiPanelEvent) {
	if p := m.lastPart(); p != nil && p.kind == "events" {
		p.events = append(p.events, ev)
		return
	}
	m.parts = append(m.parts, aiPanelPart{kind: "events", events: []aiPanelEvent{ev}})
}

// ── Panel view ─────────────────────────────────────────────────────────────

// aiPane is where the assistant panel is being drawn: beside the sessions, as
// the sidebar (ui.SplitPercent in views.go), or as the body of the AI Copilot
// page tab — and of the window that tab is torn out into (detached.go).
//
// The two forms are one panel: same state (a.aiPanel), same body. Only the
// controls at the end of the header differ, because the two forms dock
// differently — the sidebar folds away, the page tab is closed by its ✕.
type aiPane int

const (
	aiPaneSidebar aiPane = iota
	aiPanePage
)

// aiPanelView is the panel's sidebar form: beside the sessions.
func (a *App) aiPanelView(c *ui.Context, t *ui.Theme) { a.aiPanelBody(c, t, aiPaneSidebar) }

// openCopilot opens the AI Copilot page tab: the menu row's button and
// Ctrl+Shift+A both do this, and like every other page the tab is a singleton
// (a second open only brings it to the front). The panel's other form — the
// sidebar beside the sessions — is the switch on the page's own header
// (停靠为侧栏 / 取消侧栏), so one entry never does two different things.
func (a *App) openCopilot() { a.openPage(pageCopilot) }

// aiPageView is the AI Copilot page's body: the panel itself, or — with no AI
// engine behind it (the copilot is switched off, or its start failed) — the
// hint the sidebar has no room for.
func (a *App) aiPageView(c *ui.Context, t *ui.Theme) {
	if a.aiEng == nil {
		a.aiPageEmpty(c, t)
		return
	}
	a.aiPanelBody(c, t, aiPanePage)
}

// aiPageEmpty is what the AI Copilot page shows when there is no engine: the
// same thing the sidebar cannot show, because the sidebar is not drawn at all
// without one.
func (a *App) aiPageEmpty(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Grow(1).FillWidth().Center().Gap(gapSmall).Children(func() {
		ui.Icon(c, icon("log")).Size(36, 36).TextColor(t.TextMuted)
		ui.Text(c, "AI Copilot").FontSize(fontCard).Bold().TextColor(t.Text)
		if a.aiErr != "" {
			ui.Text(c, "❌ "+a.aiErr).FontSize(fontBody).TextColor(t.Danger)
		} else {
			ui.Text(c, tr("AI 未启用：在设置里配置 API Key 并开启 Copilot")).
				FontSize(fontBody).TextColor(t.TextMuted)
		}
		if ui.Button(c.Key("ai:page:settings"), tr("打开 AI 设置")).Clicked() {
			a.settingsTab = "ai"
			a.openSettings()
		}
	})
}

// aiPanelBody draws the panel itself in the place pane names. It fills the room
// it is given: the sidebar's share of the split, or the whole content area of
// the page tab (and of a window the tab was torn out into). Nothing inside is
// sized for the sidebar — the message column caps its own width, the header
// takes what it needs.
func (a *App) aiPanelBody(c *ui.Context, t *ui.Theme, pane aiPane) {
	p := &a.aiPanel
	if p.tab == "" {
		p.tab = "chat"
	}
	if !p.sessionsLoaded {
		a.refreshAISessions()
	}
	if p.mdOpts.Theme == nil {
		// A slightly roomier type scale than the default keeps long replies
		// readable; the colors stay zero, so they follow the window theme.
		p.mdOpts.Theme = &markdown.Theme{
			FontSize:     fontBody,
			LineHeight:   1.55,
			CodeFont:     monoFont,
			CodeSize:     0.9,
			BlockSpacing: 0.8,
			ItemSpacing:  0.3,
		}
		p.mdOpts.WrapCode = true
		// Pace words in, but do not fade them: the fade made streaming
		// text look blurry until it settled.
		p.mdOpts.Reveal = &markdown.Reveal{Unit: markdown.ByWord, Fade: -1}
	}

	ui.Column(c).Fill().Children(func() {
		// Header row: the three tabs and the window controls share one
		// line, so the panel spends no extra height on chrome.
		ui.Row(c).Height(44).Padding(0, 6).Gap(3).AlignItems(ui.Center).
			Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
			// Leaving the history tab drops any armed delete: its strip lives there.
			switchTab := func(tab string) func() {
				return func() {
					p.tab = tab
					p.delAsk, p.delAskBulk = "", false
				}
			}
			a.modeButton(c, t, "chat", tr("对话"), "aipanel:tab:chat", p.tab == "chat", switchTab("chat"))
			a.modeButton(c, t, "history", tr("历史"), "aipanel:tab:history", p.tab == "history", switchTab("history"))
			a.modeButton(c, t, "terminal", tr("命令"), "aipanel:tab:commands", p.tab == "commands", switchTab("commands"))
			a.modeButton(c, t, "context", tr("上下文"), "aipanel:tab:context", p.tab == "context", switchTab("context"))
			ui.Spacer(c)
			a.stripButton(c, t, "ai-new", "plus", tr("新建会话"), t.TextMuted, func() {
				a.newAISession()
			})
			switch pane {
			case aiPaneSidebar:
				// The pop-out button moves the panel to the page tab it can
				// also be (from there the tab drags out into a window of its
				// own, detached.go): there is one way to a separate window,
				// not two.
				popLabel := tr("作为标签页打开")
				popBtn := ui.ButtonBase(c.Key("aipanel:popout")).Label(popLabel).Tooltip(popLabel).
					Width(controlH).Height(controlH).Radius(radiusTab)
				popBtn.Children(func() {
					ui.Icon(c, icon("newtab")).Size(iconSize, iconSize).TextColor(t.TextMuted)
				})
				if popBtn.Hovered() {
					popBtn.Background(t.SurfaceHover)
				}
				if popBtn.Clicked() {
					a.openCopilot()
				}
				// Close button: folds the sidebar away. The page tab, if open,
				// is its own business — the two forms do not close each other.
				clsBtn := ui.ButtonBase(c.Key("aipanel:close")).Label(tr("折叠面板")).Tooltip(tr("折叠面板")).
					Width(controlH).Height(controlH).Radius(radiusTab)
				clsBtn.Children(func() {
					ui.Icon(c, icon("x")).Size(iconSize, iconSize).TextColor(t.TextMuted)
				})
				if clsBtn.Hovered() {
					clsBtn.Background(t.SurfaceHover)
				}
				if clsBtn.Clicked() {
					p.open = false
				}
			case aiPanePage:
				// The dock switch: whether the panel is ALSO the sidebar beside
				// the sessions. Docking goes back to the session side, so the
				// dock just asked for is the thing on screen.
				if a.aiPanel.open {
					label := tr("取消侧栏")
					a.stripButton(c, t, "ai-undock", "split", label, t.TextMuted, func() {
						a.aiPanel.open = false
						a.invalidate()
					})
				} else {
					label := tr("停靠为侧栏")
					a.stripButton(c, t, "ai-dock", "split", label, t.TextMuted, func() {
						a.aiPanel.open = true
						if a.activePage == pageCopilot {
							a.activePage = ""
							a.askTerminalFocus()
						}
						a.invalidate()
					})
				}
			}
		})

		// Content area — rendered directly without extra wrapper.
		switch p.tab {
		case "history":
			a.aiHistoryTab(c, t)
		case "commands":
			a.aiCommandsTab(c, t)
		case "context":
			a.aiContextTab(c, t)
		default:
			a.aiChatTab(c, t)
		}
	})
}

// ── Chat tab ───────────────────────────────────────────────────────────────

func (a *App) aiChatTab(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel

	// Message area: Scroll.Grow(1) is the proven pattern for constrained scrolling.
	scroll := ui.Scroll(c).Grow(1).Padding(12, 14).Gap(14).TrackScroll(&p.scroll)
	scroll.Children(func() {
		if len(p.messages) == 0 {
			a.aiEmptyState(c, t)
		}
		for i := range p.messages {
			a.aiMessageRow(c, t, i)
		}
	})

	// Auto-scroll to bottom while streaming or when new messages arrive.
	if p.streaming && len(p.messages) > 0 {
		p.scroll.Y = float32(math.MaxFloat32)
	}

	// Input row (includes model selector).
	a.aiInputRow(c, t)
}

func (a *App) aiEmptyState(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Margin(ui.Auto).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon("log")).Size(36, 36).TextColor(t.TextMuted)
		ui.Text(c, "AI Copilot").FontSize(fontCard).Bold().TextColor(t.Text)
		ui.Text(c, "用自然语言操作 SSH 服务器").FontSize(fontBody).TextColor(t.TextMuted)
		ui.Text(c, "试试：「查看 prod 的磁盘使用情况」").FontSize(fontSmall).TextColor(t.TextMuted)
	})
}

func (a *App) aiMessageRow(c *ui.Context, t *ui.Theme, i int) {
	p := &a.aiPanel
	msg := &p.messages[i]

	switch msg.role {
	case "user":
		// User message: right-aligned bubble in the theme's ink, with the
		// contrasting text color so it stays readable in both appearances.
		ui.Row(c).Children(func() {
			ui.Text(c, msg.text).Selectable().MarginStart(ui.Auto).
				Padding(9, 12).Radius(14).Background(t.Accent).
				TextColor(t.AccentText).FontSize(fontBody).LineHeight(1.45).
				MaxWidth(360)
		})
	default:
		ui.Column(c).MaxWidth(760).Gap(gapSmall).Children(func() {
			for pi := range msg.parts {
				part := &msg.parts[pi]
				switch part.kind {
				case "text":
					// A text part before another part is finished even while
					// the turn streams; only the last one is still arriving.
					if msg.done || pi != len(msg.parts)-1 {
						markdown.View(c, part.text, &p.mdOpts)
					} else {
						markdown.Stream(c, part.text, &p.mdOpts)
					}
				case "reasoning":
					a.aiReasoningView(c, t, part, msg.done || pi != len(msg.parts)-1, fmt.Sprintf("aipanel:fold:reasoning:%d:%d", i, pi))
				case "tools":
					label := fmt.Sprintf("%s · %d", tr("工具调用"), len(part.tools))
					panelsFold(c, t, fmt.Sprintf("aipanel:fold:tools:%d:%d", i, pi), label, part.openState(), func() {
						ui.Column(c).Gap(gapSmall).Children(func() {
							for ti := range part.tools {
								a.aiToolCardView(c, t, &part.tools[ti],
									fmt.Sprintf("aipanel:tool:%d:%d:%d", i, pi, ti))
							}
						})
					})
				case "events":
					label := fmt.Sprintf("%s · %d", tr("其他事件"), len(part.events))
					panelsFold(c, t, fmt.Sprintf("aipanel:fold:events:%d:%d", i, pi), label, part.openState(), func() {
						ui.Column(c).Gap(gapTight).Children(func() {
							for _, ev := range part.events {
								ui.Text(c, aiEventLine(ev)).FontSize(fontMicro).
									TextColor(t.TextMuted).LineHeight(1.45)
							}
						})
					})
				}
			}
			// A fresh reply with no frames yet still needs the streaming view,
			// so the first token has a place to land.
			if len(msg.parts) == 0 && !msg.done {
				markdown.Stream(c, "", &p.mdOpts)
			}
		})
	}
}

// aiReasoningView folds the model's thinking: the answer stays the loud part
// of the message, while the thought is one line until the reader asks for it.
func (a *App) aiReasoningView(c *ui.Context, t *ui.Theme, part *aiPanelPart, done bool, key string) {
	label := tr("思考过程")
	if !done {
		label = tr("思考中…")
	}
	panelsFold(c, t, key, label, part.openState(), func() {
		ui.Text(c, part.text).Selectable().FontSize(fontSmall).
			TextColor(t.TextMuted).LineHeight(1.5)
	})
}

func aiEventLine(ev aiPanelEvent) string {
	label := tr("事件")
	switch ev.Kind {
	case "notice":
		label = tr("通知")
	case "decision":
		label = tr("策略")
	case "interrupt":
		label = tr("人工确认")
	}
	if ev.Text == "" {
		return label
	}
	return label + " · " + ev.Text
}

// ── Tool card ──────────────────────────────────────────────────────────────

func (a *App) aiToolCardView(c *ui.Context, t *ui.Theme, tc *aiToolCard, key string) {
	statusIcon, statusColor := "refresh", t.TextMuted
	switch tc.status {
	case "done":
		statusIcon, statusColor = "check", t.Success
	case "error":
		statusIcon, statusColor = "x", t.Danger
	}
	ui.Column(c).Background(t.SurfaceHover).Border(1, t.Border).
		Radius(radiusTab).Children(func() {
		head := ui.ButtonBase(c.Key(key)).Label(tc.name).Tooltip(tc.name).Padding(9, 10)
		head.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
				ui.Icon(c, icon(statusIcon)).Size(iconSize, iconSize).TextColor(statusColor)
				ui.Text(c, tc.name).Font(mono).FontSize(fontSmall).Bold().TextColor(t.Text)
				if badge := aiTerminalToolBadge(tc); badge != "" {
					ui.Text(c, badge).FontSize(fontMicro).TextColor(t.TextMuted)
				}
				ui.Spacer(c)
				if tc.duration != "" {
					ui.Text(c, tc.duration).FontSize(fontMicro).TextColor(t.TextMuted)
				}
				// The same ▸/▾ marker the tables use, at the end of the card's head.
				panelsChevron(c, t, tc.open)
			})
		})
		if head.Hovered() {
			head.Background(t.SurfacePressed)
		}
		if head.Clicked() {
			tc.open = !tc.open
		}
		if tc.open {
			panelsExpand(c, t, func() {
				if tc.args != "" {
					aiToolField(c, t, tr("参数"), tc.args)
				}
				result := tc.result
				if result == "" {
					result = tc.output
				}
				if result != "" {
					aiToolField(c, t, tr("结果"), result)
				}
				if tc.args == "" && result == "" {
					ui.Text(c, tr("暂无详情")).FontSize(fontMicro).TextColor(t.TextMuted)
				}
			})
		}
	})
}

// aiTerminalToolBadge is the one word a terminal tool card needs in its
// header: whether the line was only put in the input row (terminal_fill) or a
// command was actually sent and waited on (terminal_exec) — the two must never
// look alike. terminal_exec answers JSON; finished:true says the command
// ended, anything else says the wait stopped with the command possibly still
// running, and the badge says so instead of claiming it ran.
func aiTerminalToolBadge(tc *aiToolCard) string {
	if tc.status != "done" {
		return ""
	}
	switch tc.name {
	case "terminal_fill":
		if strings.HasPrefix(tc.result, "已填入") {
			return tr("已填入")
		}
	case "terminal_exec":
		if finished, ok := aiTerminalExecFinished(tc.result); ok {
			if finished {
				return tr("已执行")
			}
			return tr("未结束")
		}
		if strings.HasPrefix(tc.result, "已执行") {
			return tr("已执行")
		}
	}
	return ""
}

func aiToolField(c *ui.Context, t *ui.Theme, label, value string) {
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, label).FontSize(fontMicro).Bold().TextColor(t.TextMuted)
		ui.Text(c, value).Selectable().Font(mono).FontSize(fontMicro).
			TextColor(t.Text).LineHeight(1.4)
	})
}

// ── Input row ──────────────────────────────────────────────────────────────

func (a *App) aiInputRow(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel

	var modelIDs []string
	activeModel := ""
	if a.ag != nil {
		cfg := a.ag.Config()
		if cfg.AI != nil {
			activeModel = cfg.AI.ActiveModel
			for _, m := range cfg.AI.Models {
				modelIDs = append(modelIDs, m.ID)
			}
		}
	}

	ui.Column(c).Gap(gapSmall).Padding(10, 12).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		// Model selector: a small caption keeps the control from looking
		// like a stray full-width box above the composer.
		if len(modelIDs) > 0 {
			ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
				ui.Text(c, tr("模型")).FontSize(fontMicro).TextColor(t.TextMuted)
				chosen := activeModel
				sel := ui.Select(c.Key("aipanel:model"), &chosen, modelIDs).
					Height(controlH).Grow(1)
				if sel.Changed() {
					a.switchAIModel(chosen)
					a.newAISession()
				}
			})
		}

		// Composer: a taller input and a send button of the same height.
		if p.termBusy {
			ui.Text(c, tr("终端里的 AI 回答进行中")).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			in := ui.TextInput(c, &p.input).
				Placeholder(tr("输入消息…")).Grow(1).Height(38).FontSize(fontBody).
				Radius(radiusTab).AutoFocus()
			canSend := strings.TrimSpace(p.input) != "" && !p.streaming && !p.termBusy
			if p.streaming {
				if ui.Button(c, tr("停止")).Height(38).Width(64).Radius(radiusTab).Clicked() {
					a.aiStop()
				}
				return
			}
			if (ui.PrimaryButton(c, tr("发送")).Height(38).Width(64).
				Radius(radiusTab).Disabled(!canSend).Clicked() || in.Submitted()) && canSend {
				a.aiSend()
			}
		})
	})
}

// ── Send / Stop ────────────────────────────────────────────────────────────

func (a *App) aiSend() {
	p := &a.aiPanel
	text := strings.TrimSpace(p.input)
	if text == "" || a.aiEng == nil {
		return
	}
	if p.streaming || p.termBusy {
		return // A turn is running here or in a terminal; wait or stop first.
	}
	p.input = ""

	if p.sessionID == "" {
		p.sessionID = newAISessionID()
		p.sessionTitle = aiSessionTitle(text)
	}

	// Add user message.
	p.messages = append(p.messages, aiPanelMsg{role: "user", text: text, done: true})

	// Add placeholder AI message.
	p.messages = append(p.messages, aiPanelMsg{role: "ai"})
	aiIdx := len(p.messages) - 1
	p.streaming = true

	session := a.aiEng.RestoreSession(p.transcript, p.compaction)
	p.activeSession = session
	sendSID := p.sessionID
	if err := session.Send(context.Background(), text); err != nil {
		// The turn never started: surface the error and keep the transcript
		// clean so the next send can retry from the same history.
		session.Close()
		p.activeSession = nil
		p.streaming = false
		p.messages[aiIdx].appendText("\n\n❌ " + err.Error())
		return
	}

	// Consume deltas on a goroutine, apply via win.Update. A failed turn is its
	// own frame (delta.Err, no Done, no text): aiPanelDelta draws it wherever
	// it arrives, Done or not.
	go func() {
		defer session.Close()
		for delta := range session.Deltas() {
			if delta.Done {
				// Snapshot and Checkpoint are taken here, before Close, and
				// only for the Done frame: it is the turn's end.
				snap := session.Snapshot()
				cp := session.Checkpoint()
				a.window().Update(func() {
					aiPanelDelta(p, aiIdx, sendSID, delta, snap, cp)
				})
				return
			}
			a.window().Update(func() {
				aiPanelDelta(p, aiIdx, sendSID, delta, nil, nil)
			})
		}
	}()
}

// aiPanelDelta applies one frame from the session's delta channel to the
// panel's message list: the growing answer, its tool cards and events, the end
// of the turn (Done) and a failed turn (Err). It is a function of its own so
// the headless tests can drive every one of those transitions without an
// engine or a window.
//
// snap and cp are the session's transcript snapshot taken when the Done frame
// arrived; they are only read for a Done frame.
func aiPanelDelta(p *aiPanelState, aiIdx int, sendSID string, delta ai.FrameDelta, snap []*model.Message, cp *window.Compaction) {
	if delta.Err != nil {
		// A failed turn is reported as a frame of its own:
		// internal/ai/session.go sends FrameDelta{Err: err} with no Done and no
		// text, and the Done frame that follows carries no error. So the error
		// is handled here, outside the Done branch: the message shows it, and
		// a turn without a Done frame still ends instead of staying locked in
		// the streaming state (issue #15).
		if aiIdx >= len(p.messages) {
			return
		}
		p.messages[aiIdx].appendText("\n\n❌ " + delta.Err.Error())
		p.messages[aiIdx].done = true
		// Only the latest answer owns the streaming state: an older index
		// means the user is on another conversation now.
		if aiIdx == len(p.messages)-1 {
			p.streaming = false
			p.activeSession = nil
		}
		return
	}
	if delta.Done {
		// Persist the full conversation (including this turn's tool traffic) so
		// the next send restores it as context. Without this the AI chat never
		// carries over across turns.
		//
		// Only adopt the transcript if the user is still on the conversation
		// this turn belongs to; otherwise the old history would overwrite a
		// restored/new session's.
		if p.sessionID == sendSID {
			p.transcript = snap
			p.compaction = cp
		}
		// Only mark done if this is still the latest AI message.
		if aiIdx == len(p.messages)-1 {
			p.messages[aiIdx].done = true
			p.streaming = false
			p.activeSession = nil
		}
		return
	}
	if aiIdx >= len(p.messages) {
		return
	}
	msg := &p.messages[aiIdx]

	msg.appendText(delta.AppendText)
	msg.appendReasoning(delta.Reasoning)
	msg.appendToolOutput(delta.ToolOutput)
	if delta.Event != nil {
		msg.appendEvent(aiPanelEvent{
			Kind: delta.Event.Kind,
			Text: delta.Event.Text,
		})
	}
	if delta.ToolCallStart != nil {
		msg.appendTool(aiToolCard{
			id:     delta.ToolCallStart.ID,
			name:   delta.ToolCallStart.Name,
			args:   delta.ToolCallStart.Args,
			status: "running",
		})
	}
	if delta.ToolCallEnd != nil {
		msg.finishTool(delta.ToolCallEnd)
	}
}

func (a *App) aiStop() {
	p := &a.aiPanel
	if !p.streaming {
		return
	}
	if p.activeSession != nil {
		p.activeSession.Stop()
		p.activeSession = nil
	}
	p.streaming = false
	if len(p.messages) > 0 && p.messages[len(p.messages)-1].role == "ai" {
		p.messages[len(p.messages)-1].done = true
	}
}

// switchAIModel updates the active model and restarts the engine.
func (a *App) switchAIModel(modelID string) {
	if a.ag == nil || modelID == "" {
		return
	}
	a.aiStop()
	// Persist the choice via config, which also restarts the engine.
	a.updateAIConfig(func(cfg *AIConfigUpdate) {
		cfg.ActiveModel = modelID
	})
}

// ── History tab ────────────────────────────────────────────────────────────

func (a *App) aiHistoryTab(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel
	selected := len(a.selectedAISessions())
	ui.Scroll(c).Grow(1).FillWidth().Padding(16).Gap(gapMid).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
			ui.Text(c, tr("会话历史")).FontSize(fontBody).Bold()
			ui.Spacer(c)
			if len(p.sessions) > 0 {
				label := tr("选择")
				if p.selecting {
					label = tr("取消")
				}
				if ui.Button(c.Key("ai:select-mode"), label).Height(controlH).Clicked() {
					p.selecting = !p.selecting
					p.selected = map[string]bool{}
				}
			}
			if ui.Button(c.Key("ai:new-chat"), tr("新建会话")).Height(controlH).Clicked() {
				a.newAISession()
			}
			if len(p.messages) > 0 || len(p.transcript) > 0 {
				if ui.Button(c.Key("ai:export-md"), "MD").Height(controlH).Tooltip(tr("导出 Markdown")).Clicked() {
					a.exportAISession("md")
				}
				if ui.Button(c.Key("ai:export-json"), "JSON").Height(controlH).Tooltip(tr("导出 JSON")).Clicked() {
					a.exportAISession("json")
				}
			}
		})
		if p.selecting {
			ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
				ui.Text(c, fmt.Sprintf(tr("已选择 %d 个"), selected)).
					FontSize(fontSmall).TextColor(t.TextMuted)
				ui.Spacer(c)
				if selected > 0 && ui.Button(c.Key("ai:delete-selected"), tr("删除所选")).
					Height(controlH).TextColor(t.Danger).Clicked() {
					a.confirmDeleteSelectedAISessions()
				}
			})
			// 删除所选 asks once more right here, under the selection row (#513).
			if p.delAskBulk {
				ids := a.selectedAISessions()
				inlineConfirmBar(c, t, "ai:delete-selected",
					fmt.Sprintf(tr("删除选中的 %d 个会话"), len(ids)),
					tr("删除后无法恢复。"),
					tr("确认删除"),
					func() {
						p.delAskBulk = false
						a.deleteAISessions(ids)
					},
					func() {
						p.delAskBulk = false
						a.invalidate()
					})
			}
		}
		if p.sessionsErr != "" {
			ui.Text(c, p.sessionsErr).FontSize(fontMicro).TextColor(t.Danger)
		}
		if len(p.sessions) == 0 {
			ui.Text(c, tr("暂无会话历史")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
		for _, s := range p.sessions {
			active := s.ID == p.sessionID
			picked := p.selected[s.ID]
			ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
				row := ui.ButtonBase(c.Key("ai:session:"+s.ID)).Label(s.Title).Tooltip(s.Title).
					Grow(1).Justify(ui.Start).Padding(9, 10).Radius(radiusTab)
				row.Children(func() {
					ui.Row(c).FillWidth().Justify(ui.Start).AlignItems(ui.Center).
						Gap(gapSmall).Children(func() {
						if p.selecting {
							box := ui.Box(c).Size(16, 16).Radius(4).Border(1, t.Border).Shrink(0)
							if picked {
								box.Background(t.Accent)
							}
							box.Children(func() {
								if picked {
									ui.Icon(c, icon("check")).Size(12, 12).TextColor(t.AccentText)
								}
							})
						}
						ui.Column(c).Grow(1).Gap(3).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
								ui.Text(c, s.Title).FontSize(fontSmall).Bold().TextColor(t.Text)
								if active {
									ui.Text(c, tr("当前")).FontSize(fontMicro).TextColor(t.Accent)
								}
								ui.Spacer(c)
								ui.Text(c, s.Updated.Local().Format("2006-01-02 15:04")).
									FontSize(fontMicro).TextColor(t.TextMuted)
							})
							ui.Row(c).AlignItems(ui.Center).Gap(gapSmall).Children(func() {
								ui.Text(c, fmt.Sprintf(tr("共 %d 条消息"), s.Messages)).
									FontSize(fontMicro).TextColor(t.TextMuted)
								if !active && !p.selecting {
									ui.Spacer(c)
									ui.Text(c, tr("恢复")).FontSize(fontMicro).TextColor(t.Accent)
								}
							})
						})
					})
				})
				if picked || active {
					row.Background(t.SurfaceHover)
				} else if row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				if row.Clicked() {
					if p.selecting {
						a.toggleAISelection(s.ID)
					} else if !active {
						a.restoreAISession(s.ID)
					}
				}
				if !p.selecting {
					del := ui.ButtonBase(c.Key("ai:del:" + s.ID)).Label(tr("删除会话")).
						Tooltip(tr("删除会话")).Width(controlH).Height(controlH).Radius(radiusTab)
					del.Children(func() {
						ui.Icon(c, icon("trash")).Size(iconSize, iconSize).TextColor(t.TextMuted)
					})
					if del.Hovered() {
						del.Background(t.SurfaceHover)
					}
					if del.Clicked() {
						a.confirmDeleteAISession(s.ID, s.Title)
					}
				}
			})
			// 删除会话 asks once more under its own row (#513), not in a window.
			if p.delAsk == s.ID {
				id, title := s.ID, s.Title
				inlineConfirmBar(c, t, "ai:del:"+id,
					fmt.Sprintf(tr("删除会话「%s」"), title),
					tr("删除后无法恢复。"),
					tr("确认删除"),
					func() {
						p.delAsk = ""
						a.deleteAISessions([]string{id})
					},
					func() {
						p.delAsk = ""
						a.invalidate()
					})
			}
		}
	})
}

// aiCommandsTab is the command log: what the model actually ran over SSH (or
// asked the local tools to do), kept apart from the conversation list.
func (a *App) aiCommandsTab(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel
	ui.Scroll(c).Grow(1).FillWidth().Padding(16).Gap(gapMid).Children(func() {
		ui.Text(c, tr("当前会话的命令")).FontSize(fontBody).Bold()
		hasHistory := false
		for _, msg := range p.messages {
			for _, part := range msg.parts {
				for _, tc := range part.tools {
					hasHistory = true
					ui.Row(c).Padding(8, 0).Gap(gapMid).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tc.name).FontSize(fontSmall).Font(mono).TextColor(t.Accent)
						ui.Text(c, tc.args).FontSize(fontMicro).TextColor(t.TextMuted).
							Grow(1).MaxLines(1).Ellipsis("…")
						ui.Text(c, tc.duration).FontSize(fontMicro).TextColor(t.TextMuted)
					})
				}
			}
		}
		if !hasHistory {
			ui.Text(c, tr("暂无命令历史")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

// ── Context tab ────────────────────────────────────────────────────────────

func (a *App) aiContextTab(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Fill().Padding(16).Gap(gapWide).Children(func() {
		ui.Text(c, tr("当前上下文")).FontSize(fontBody).Bold()

		// Active host.
		section(c, t, tr("活跃主机"))
		if tb := a.activeTerminal(); tb != nil {
			if tb.host != "" {
				ui.Text(c, tb.host).FontSize(fontCard).Bold()
				if h := a.hostInfoForTab(tb); h != nil {
					ui.Text(c, h.User+"@"+h.Addr).FontSize(fontSmall).TextColor(t.TextMuted)
				}
				if tb.temp != nil {
					ui.Text(c, tr("临时连接 · 未保存")).FontSize(fontMicro).TextColor(t.TextMuted)
				}
			} else {
				ui.Text(c, tr("本机终端")).FontSize(fontSmall).TextColor(t.TextMuted)
			}
		} else {
			ui.Text(c, tr("未连接")).FontSize(fontSmall).TextColor(t.TextMuted)
		}

		// AI config summary.
		section(c, t, tr("AI 配置"))
		if a.aiEng != nil {
			ui.Text(c, tr("已启用 · 模型由设置页配置")).FontSize(fontSmall).TextColor(t.TextMuted)
			if a.ag != nil {
				if cfg := a.ag.Config(); cfg.AI != nil && cfg.AI.Memory.Enabled {
					ui.Text(c, tr("长期记忆：")+cfg.AI.Memory.Path).FontSize(fontMicro).TextColor(t.TextMuted)
				}
			}
			section(c, t, tr("即将注入的上下文"))
			ctx := a.aiContextText()
			if strings.TrimSpace(ctx) == "" {
				ui.Text(c, tr("当前没有可注入的上下文。")).FontSize(fontSmall).TextColor(t.TextMuted)
			} else {
				ui.Text(c, truncateRunes(ctx, 2400)).Selectable().FontSize(fontMicro).
					TextColor(t.TextMuted).LineHeight(1.45)
			}
			ui.Row(c).Gap(gapSmall).Children(func() {
				if ui.Button(c.Key("ai:ctx:export-md"), tr("导出 Markdown")).Height(controlH).Clicked() {
					a.exportAISession("md")
				}
				if ui.Button(c.Key("ai:ctx:export-json"), tr("导出 JSON")).Height(controlH).Clicked() {
					a.exportAISession("json")
				}
			})
		} else if a.aiErr != "" {
			ui.Text(c, "❌ "+a.aiErr).FontSize(fontSmall).TextColor(t.Danger)
		} else {
			ui.Text(c, tr("未启用 · 请在设置中配置 API Key 并开启")).FontSize(fontSmall).TextColor(t.TextMuted)
		}
	})
}

func (a *App) hostInfo(alias string) *proto.HostInfo {
	for _, h := range a.hosts {
		if h.Alias == alias {
			return &h
		}
	}
	return nil
}

// ── Page tab ────────────────────────────────────────────────────────────
//
// The AI Copilot is the page tab an.openCopilot() opens (pages.go): the panel
// above, drawn in the content area or — dragged out — in a window of its own
// (detached.go). The old pop-out window is gone: tearing the tab out is the one
// way to a separate window, so there is one window mechanism.

// truncateRunes bounds a preview without splitting a multi-byte character.
func truncateRunes(s string, n int) string {
	if n <= 0 || len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
