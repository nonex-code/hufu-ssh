package gui

import (
	"os"
	"strings"

	"github.com/egoist/mygo"
)

// exportAISession writes the current (or restored) transcript to a file the
// user picks. Format is "md" or "json"; the dialog runs off the UI thread.
func (a *App) exportAISession(format string) {
	if a.aiEng == nil {
		return
	}
	session := a.aiEng.Session()
	if session == nil && len(a.aiPanel.transcript) > 0 {
		session = a.aiEng.RestoreSession(a.aiPanel.transcript, a.aiPanel.compaction)
	}
	if session == nil {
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
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       tr("导出 AI 会话"),
			DefaultPath: name,
			Filters:     []mygo.FileFilter{{Name: strings.ToUpper(format), Extensions: []string{strings.TrimPrefix(ext, ".")}}},
		})
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		var data []byte
		if format == "json" {
			data, err = session.ExportJSONBytes(title)
		} else {
			data = session.ExportMarkdown(title)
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
