package gui

// The Copilot turn: one request to the server's own loop (copilot_send).
//
// The server holds the model key (in the vault) and the engine, so the
// conversation and its transcript live beside the server's other data. The
// window sends the text and draws what comes back: the reply and the tools the
// turn ran. One turn is one answer — the server answers when the turn is over,
// so the panel shows the answer whole instead of word by word (the streaming
// engine the window used to hold is gone; its UI, layout and wording are
// unchanged).
//
// Every tool the server's engine calls is an ordinary operation on that
// server: the same policy, the same approval gate (which is what asks the
// human for an MCP tool now) and the same audit trail, recorded as source=ai.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// copilotSend runs one turn: conversationID continues a conversation the
// server holds ("" starts a new one), text is what the person typed.
func (a *App) copilotSend(ctx context.Context, conversationID, text string) (*proto.CopilotTurn, error) {
	raw, err := json.Marshal(proto.CopilotArgs{ConversationID: conversationID, Text: text})
	if err != nil {
		return nil, err
	}
	resp := a.call(ctx, proto.Request{Op: proto.OpCopilotSend, Args: raw})
	if resp.Error != nil {
		return nil, errors.New(resp.Error.Message)
	}
	if resp.Copilot == nil {
		return nil, errors.New("copilot_send answered no turn")
	}
	return resp.Copilot, nil
}

// copilotConfigured reports whether the current server's catalogue has a
// Copilot at all: the AI block is present, switched on, and names an endpoint
// and a model key. It is what the panel's "no Copilot" hint and the page list
// gate on — over the mux the window has no engine object to ask.
func (a *App) copilotConfigured() bool {
	cfg := a.config()
	if cfg == nil || cfg.AI == nil || !cfg.AI.Enabled {
		return false
	}
	return cfg.AI.Endpoint != "" && cfg.AI.APIKey != ""
}

// copilotReady is the window's "the Copilot is available" flag: configured on
// the server, and the window has not been told otherwise (a failed start, a
// test handing in its own answer).
func (a *App) copilotReady() bool {
	a.mu.Lock()
	on := a.copilotOn
	a.mu.Unlock()
	if on {
		return true
	}
	return a.copilotConfigured()
}

// aiApplyTurn lands one finished turn in the panel: the reply, the tool cards
// and the end of the streaming state. It is the one-shot counterpart of
// aiPanelDelta (which stays for the tests that drive every delta transition).
func (a *App) aiApplyTurn(p *aiPanelState, aiIdx int, sendSID string, turn *proto.CopilotTurn, err error) {
	if aiIdx < len(p.messages) {
		msg := &p.messages[aiIdx]
		if err != nil {
			msg.appendText("\n\n❌ " + err.Error())
		} else if turn != nil {
			for _, tc := range turn.ToolCalls {
				msg.appendTool(aiToolCard{name: tc.Name, args: tc.Args, status: "running"})
				msg.finishTool(&ai.ToolCallEnd{Name: tc.Name, Result: tc.Result, IsError: tc.IsError})
			}
			if turn.Reply != "" {
				msg.appendText(turn.Reply)
			}
			if turn.ConversationID != "" && p.sessionID == sendSID {
				a.aiConversationID = turn.ConversationID
			}
		}
	}
	if aiIdx == len(p.messages)-1 {
		if aiIdx < len(p.messages) {
			p.messages[aiIdx].done = true
		}
		p.streaming = false
		p.activeSession = nil
		p.turnCancel = nil
	}
}

// copilotArgsDoc is copilot_send's argument document; kept beside the call so
// the shape is in one place.
func copilotArgsDoc(conversationID, text string) json.RawMessage {
	raw, _ := json.Marshal(proto.CopilotArgs{ConversationID: conversationID, Text: text})
	return raw
}
