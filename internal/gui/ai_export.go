package gui

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/egoist/mygo"
)

// exportAISession writes the current conversation the panel shows to a file
// the user picks. Format is "md" or "json"; the dialog runs off the UI thread.
//
// The provider transcript lives with the server now (copilot_send), so the
// export is built from the panel's own messages: what the human sees is what
// is written.
func (a *App) exportAISession(format string) {
	if len(a.aiPanel.messages) == 0 {
		return
	}
	title := a.aiPanel.sessionTitle
	if title == "" {
		title = "hufu-ssh-ai-session"
	}
	ext := ".md"
	if format == "json" {
		ext = ".json"
	}
	name := safeExportName(title) + ext
	msgs := append([]aiPanelMsg(nil), a.aiPanel.messages...)
	go func() {
		path, err := a.saveDialog(mygo.SaveDialogOptions{
			Title:       tr("导出 AI 会话"),
			DefaultPath: name,
			Filters:     []mygo.FileFilter{{Name: strings.ToUpper(format), Extensions: []string{strings.TrimPrefix(ext, ".")}}},
		})
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		var data []byte
		if format == "json" {
			doc := map[string]any{"title": title, "messages": msgs}
			data, err = json.MarshalIndent(doc, "", "  ")
			if err == nil {
				data = append(data, '\n')
			}
		} else {
			var b strings.Builder
			b.WriteString("# " + title + "\n\n")
			for _, m := range msgs {
				who := "用户"
				if m.role == "ai" {
					who = "AI"
				}
				b.WriteString("## " + who + "\n\n" + m.text + "\n\n")
			}
			data = []byte(b.String())
		}
		if err == nil {
			err = os.WriteFile(path, data, 0o600)
		}
		a.window().Update(func() {
			if err != nil {
				a.aiPanel.sessionsErr = tr("导出失败：") + err.Error()
			} else {
				a.aiPanel.sessionsErr = tr("已导出：") + path
			}
			a.invalidate()
		})
	}()
}

func safeExportName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "hufu-ssh-ai-session"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "hufu-ssh-ai-session"
	}
	if len([]rune(out)) > 60 {
		out = string([]rune(out)[:60])
	}
	return out
}
