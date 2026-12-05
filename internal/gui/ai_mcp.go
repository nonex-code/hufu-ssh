package gui

import (
	"encoding/json"

	"github.com/egoist/mygo"
)

// approveMCPTool is the human gate for mcp.permissions=approval. The MCP call
// runs on the AI tool goroutine; mygo's dialog API is safe to call there and
// posts the question to the window thread.
func (a *App) approveMCPTool(server, tool string, args json.RawMessage) bool {
	detail := string(args)
	if len([]rune(detail)) > 1200 {
		detail = string([]rune(detail)[:1200]) + "…"
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        a.window(),
		Type:          mygo.MessageQuestion,
		Title:         tr("MCP 工具审批"),
		Message:       server + "." + tool,
		Detail:        detail,
		Buttons:       []string{tr("拒绝"), tr("允许")},
		DefaultButton: 1,
		CancelButton:  0,
	})
	return err == nil && res.Button == 1
}
