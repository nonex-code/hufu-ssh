package gui

import (
	"context"
	"math"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/nonex-code/ai-ssh/internal/ai"
	"github.com/nonex-code/ai-ssh/internal/proto"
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
	scroll        ui.ScrollState

	// Markdown options for streaming.
	mdOpts markdown.Options
}

type aiPanelMsg struct {
	role      string // "user" | "ai"
	text      string
	done      bool // false while AI streaming
	toolCalls []aiToolCard
}

type aiToolCard struct {
	name     string
	args     string
	status   string // "running" | "done" | "error"
	result   string
	duration string
}

// ── Panel view ─────────────────────────────────────────────────────────────

func (a *App) aiPanelView(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel
	if p.tab == "" {
		p.tab = "chat"
	}
	p.mdOpts.Reveal = &markdown.Reveal{Unit: markdown.ByWord}

	ui.Column(c).Fill().Children(func() {
		// Header row.
		ui.Row(c).Height(36).Padding(0, 12).Gap(gapSmall).AlignItems(ui.Center).
			Background(t.Surface).Children(func() {
			ui.Text(c, "🤖 Copilot").FontSize(fontBody).Bold()
			ui.Spacer(c)
			// Pop-out button.
			popBtn := ui.ButtonBase(c.Key("aipanel:popout")).Tooltip(tr("弹出独立窗口")).
				Width(controlH).Height(controlH).Radius(radiusTab)
			popBtn.Children(func() {
				ui.Text(c, "📌").FontSize(fontBody - 2).TextColor(t.TextMuted)
			})
			if popBtn.Clicked() {
				a.popOutAIPanel()
			}
			// Close button.
			clsBtn := ui.ButtonBase(c.Key("aipanel:close")).Tooltip(tr("折叠面板")).
				Width(controlH).Height(controlH).Radius(radiusTab)
			clsBtn.Children(func() {
				ui.Text(c, "✕").FontSize(fontBody - 2).TextColor(t.TextMuted)
			})
			if clsBtn.Clicked() {
				p.open = false
			}
		})

		// Tab bar.
		ui.Row(c).Height(32).Padding(0, 8).Gap(2).Background(t.SurfaceHover).
			BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
			aiPanelTab(c, t, p, "chat", "💬 "+tr("对话"))
			aiPanelTab(c, t, p, "history", "📋 "+tr("历史"))
			aiPanelTab(c, t, p, "context", "📊 "+tr("上下文"))
		})

		// Content area — rendered directly without extra wrapper.
		switch p.tab {
		case "history":
			a.aiHistoryTab(c, t)
		case "context":
			a.aiContextTab(c, t)
		default:
			a.aiChatTab(c, t)
		}
	})
}

func aiPanelTab(c *ui.Context, t *ui.Theme, p *aiPanelState, key, label string) {
	active := p.tab == key
	el := ui.ButtonBase(c.Key("aipanel:tab:"+key)).Label(label).
		Height(26).Padding(10, 0).Radius(radiusTab)
	el.Children(func() {
		clr := t.TextMuted
		if active {
			clr = t.Text
		}
		ui.Text(c, label).FontSize(fontSmall).TextColor(clr)
	})
	if active {
		el.Background(t.Surface)
	} else if el.Hovered() {
		el.Background(t.SurfaceHover)
	}
	if el.Clicked() && !active {
		p.tab = key
	}
}

// ── Chat tab ───────────────────────────────────────────────────────────────

func (a *App) aiChatTab(c *ui.Context, t *ui.Theme) {
	p := &a.aiPanel

	// Message area: Scroll.Grow(1) is the proven pattern for constrained scrolling.
	scroll := ui.Scroll(c).Grow(1).Padding(8, 12).Gap(12).TrackScroll(&p.scroll)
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
		ui.Text(c, "🤖").FontSize(32)
		ui.Text(c, "AI Copilot").FontSize(fontCard).Bold()
		ui.Text(c, "用自然语言操作 SSH 服务器").FontSize(fontBody).TextColor(t.TextMuted)
		ui.Text(c, "试试：「查看 prod 的磁盘使用情况」").FontSize(fontSmall).TextColor(t.TextMuted)
	})
}

func (a *App) aiMessageRow(c *ui.Context, t *ui.Theme, i int) {
	p := &a.aiPanel
	msg := p.messages[i]

	switch msg.role {
	case "user":
		// User message: right-aligned blue bubble.
		ui.Row(c).Children(func() {
			ui.Spacer(c)
			ui.Text(c, msg.text).Selectable().
				Padding(8, 12).Radius(14).Background(t.Accent).
				TextColor(ui.RGBA(255, 255, 255, 255)).MaxWidth(400)
		})
	default:
		// AI message with Markdown.
		ui.Column(c).MaxWidth(760).Children(func() {
			if msg.done {
				markdown.View(c, msg.text, &p.mdOpts)
			} else {
				markdown.Stream(c, msg.text, &p.mdOpts)
			}
			// Tool call cards.
			for _, tc := range msg.toolCalls {
				a.aiToolCardView(c, t, tc)
			}
		})
	}
}

// ── Tool card ──────────────────────────────────────────────────────────────

func (a *App) aiToolCardView(c *ui.Context, t *ui.Theme, tc aiToolCard) {
	bg := ui.RGBA(255, 253, 246, 255) // light yellow
	border := ui.RGBA(253, 230, 138, 255)
	prefix := "⏳"

	switch tc.status {
	case "done":
		bg = ui.RGBA(240, 253, 244, 255)
		border = ui.RGBA(187, 247, 208, 255)
		prefix = "✅"
	case "error":
		bg = ui.RGBA(254, 242, 242, 255)
		border = ui.RGBA(254, 202, 202, 255)
		prefix = "❌"
	}

	ui.Row(c).Padding(8, 10).Gap(gapSmall).Background(bg).Border(1, border).Radius(8).Children(func() {
		ui.Text(c, prefix).FontSize(fontSmall)
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, tc.name).FontSize(fontSmall).Bold()
			if tc.result != "" {
				ui.Text(c, tc.result).FontSize(fontMicro).TextColor(t.TextMuted).MaxWidth(380)
			}
			if tc.duration != "" {
				ui.Text(c, tc.duration).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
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

	ui.Column(c).Gap(4).Padding(8, 12).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		// Model selector row.
		if len(modelIDs) > 0 {
			chosen := activeModel
			if ui.Select(c.Key("aipanel:model"), &chosen, modelIDs).Changed() {
				a.switchAIModel(chosen)
				p.messages = nil
			}
		}

		// Input row.
		ui.Row(c).Gap(gapSmall).Children(func() {
			in := ui.TextInput(c, &p.input).Placeholder(tr("输入消息…")).Grow(1).AutoFocus()
			canSend := strings.TrimSpace(p.input) != "" && !p.streaming
			if (ui.PrimaryButton(c, tr("发送")).Disabled(!canSend).Clicked() || in.Submitted()) && canSend {
				a.aiSend()
			}
			if p.streaming {
				if ui.Button(c, tr("停止")).Clicked() {
					a.aiStop()
				}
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
	if p.streaming {
		return // Already streaming; wait or stop first.
	}
	p.input = ""

	// Add user message.
	p.messages = append(p.messages, aiPanelMsg{role: "user", text: text, done: true})

	// Add placeholder AI message.
	p.messages = append(p.messages, aiPanelMsg{role: "ai"})
	aiIdx := len(p.messages) - 1
	p.streaming = true

	session := a.aiEng.NewSession()
	_ = session.Send(context.Background(), text)
	p.activeSession = session

	// Consume deltas on a goroutine, apply via win.Update.
	go func() {
		defer session.Close()
		for delta := range session.Deltas() {
			if delta.Done {
				a.window().Update(func() {
					// Only mark done if this is still the latest AI message.
					if aiIdx == len(p.messages)-1 {
						p.messages[aiIdx].done = true
						p.streaming = false
						p.activeSession = nil
					}
					if delta.Err != nil && aiIdx < len(p.messages) {
						p.messages[aiIdx].text += "\n\n❌ " + delta.Err.Error()
					}
				})
				return
			}

			a.window().Update(func() {
				if aiIdx >= len(p.messages) {
					return
				}
				msg := &p.messages[aiIdx]

				if delta.AppendText != "" {
					msg.text += delta.AppendText
				}

				if delta.ToolCallStart != nil {
					tc := aiToolCard{
						name:   delta.ToolCallStart.Name,
						args:   delta.ToolCallStart.Args,
						status: "running",
					}
					msg.toolCalls = append(msg.toolCalls, tc)
				}

				if delta.ToolCallEnd != nil {
					for i := range msg.toolCalls {
						if msg.toolCalls[i].name == delta.ToolCallEnd.Name &&
							msg.toolCalls[i].status == "running" {
							msg.toolCalls[i].status = "done"
							if delta.ToolCallEnd.IsError {
								msg.toolCalls[i].status = "error"
							}
							msg.toolCalls[i].result = delta.ToolCallEnd.Result
							msg.toolCalls[i].duration = delta.ToolCallEnd.Duration.String()
							break
						}
					}
				}
			})
		}
	}()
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
	ui.Column(c).Fill().Padding(16).Gap(gapSmall).Children(func() {
		ui.Text(c, tr("当前会话的命令历史")).FontSize(fontBody).Bold()
		// Scan messages for tool calls.
		hasHistory := false
		for _, msg := range a.aiPanel.messages {
			for _, tc := range msg.toolCalls {
				hasHistory = true
				ui.Row(c).Padding(8, 0).Gap(gapMid).Children(func() {
					ui.Text(c, tc.name).FontSize(fontSmall).Font(mono).TextColor(t.Accent)
					ui.Text(c, tc.args).FontSize(fontMicro).TextColor(t.TextMuted).MaxWidth(300)
					ui.Spacer(c)
					ui.Text(c, tc.duration).FontSize(fontMicro).TextColor(t.TextMuted)
				})
			}
		}
		if !hasHistory {
			ui.Text(c, tr("暂无命令历史")).FontSize(fontSmall).TextColor(t.TextMuted).Margin(ui.Auto)
		}
	})
}

// ── Context tab ────────────────────────────────────────────────────────────

func (a *App) aiContextTab(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Fill().Padding(16).Gap(gapWide).Children(func() {
		ui.Text(c, tr("当前上下文")).FontSize(fontBody).Bold()

		// Active host.
		section(c, t, tr("活跃主机"))
		if a.activeTab >= 0 && a.activeTab < len(a.tabs) {
			tb := a.tabs[a.activeTab]
			if tb != nil && tb.host != "" {
				ui.Text(c, tb.host).FontSize(fontCard).Bold()
				if tb.host != "" {
					h := a.hostInfo(tb.host)
					if h != nil {
						ui.Text(c, h.User+"@"+h.Addr).FontSize(fontSmall).TextColor(t.TextMuted)
					}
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

// ── Pop-out window ──────────────────────────────────────────────────────

func (a *App) popOutAIPanel() {
	if a.aiEng == nil {
		return
	}
	// Only allow one pop-out.
	if !a.aiPanel.open && a.popout != nil {
		a.popout.Focus()
		return
	}
	a.aiPanel.open = false

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "AI Copilot — ai-ssh",
		Width:     480,
		Height:    720,
		MinWidth:  360,
		MinHeight: 400,
		Content: ui.View(func(c *ui.Context) {
			t := a.applyTheme(c)
			a.aiPanelView(c, t)
		}),
	})
	setWindowIcon(win)
	win.Center()
	win.Focus()
	a.popout = win

	win.OnClosed(func() {
		a.popout = nil
		a.aiPanel.open = true
	})
}
