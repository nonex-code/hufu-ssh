package ai

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ExportJSON is the machine-readable transcript: every message and every tool
// call, including the argument summary, result and duration.
type ExportJSON struct {
	Title      string          `json:"title,omitempty"`
	ExportedAt time.Time       `json:"exported_at"`
	Messages   []ExportMessage `json:"messages"`
}

// ExportMessage is one message in the exported transcript.
type ExportMessage struct {
	Role      string           `json:"role"`
	Text      string           `json:"text,omitempty"`
	ToolCalls []ExportToolCall `json:"tool_calls,omitempty"`
}

// ExportToolCall is one tool invocation in the exported transcript.
type ExportToolCall struct {
	Name       string `json:"name"`
	Args       string `json:"args,omitempty"`
	Result     string `json:"result,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	IsError    bool   `json:"is_error,omitempty"`
}

// Messages returns a copy of the session log for export and for callers that
// must not mutate the live conversation.
func (s *Session) Messages() []SessionMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SessionMessage, len(s.messages))
	for i, m := range s.messages {
		out[i] = m
		out[i].ToolCalls = append([]SessionToolCall(nil), m.ToolCalls...)
	}
	return out
}

// ExportMarkdown renders the conversation as a readable Markdown document.
func (s *Session) ExportMarkdown(title string) []byte {
	var b strings.Builder
	if title == "" {
		title = "hufu-ssh AI 会话"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "_导出时间：%s_\n\n", time.Now().Format("2006-01-02 15:04:05"))
	for _, msg := range s.Messages() {
		switch msg.Role {
		case "user":
			fmt.Fprintf(&b, "## 用户\n\n%s\n\n", msg.Text)
		case "tool":
			for _, tc := range msg.ToolCalls {
				fmt.Fprintf(&b, "### 工具：`%s`（%s）\n\n", tc.Name, tc.Duration)
				if tc.Args != "" {
					fmt.Fprintf(&b, "参数：\n\n```json\n%s\n```\n\n", tc.Args)
				}
				if tc.Result != "" {
					fmt.Fprintf(&b, "结果：\n\n```\n%s\n```\n\n", tc.Result)
				}
			}
		default:
			fmt.Fprintf(&b, "## AI\n\n%s\n\n", msg.Text)
		}
	}
	return []byte(b.String())
}

// ExportJSONBytes renders the same transcript for scripts and for a future
// import path.
func (s *Session) ExportJSONBytes(title string) ([]byte, error) {
	doc := ExportJSON{Title: title, ExportedAt: time.Now()}
	for _, msg := range s.Messages() {
		em := ExportMessage{Role: msg.Role, Text: msg.Text}
		for _, tc := range msg.ToolCalls {
			em.ToolCalls = append(em.ToolCalls, ExportToolCall{
				Name:       tc.Name,
				Args:       tc.Args,
				Result:     tc.Result,
				DurationMS: tc.Duration.Milliseconds(),
				IsError:    tc.IsError,
			})
		}
		doc.Messages = append(doc.Messages, em)
	}
	return json.MarshalIndent(doc, "", "  ")
}

// LastExecSummary returns the last ssh_exec call in the current session, for
// the dynamic context. It is deliberately short: the model needs the outcome,
// not a transcript.
func (s *Session) LastExecSummary() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.messages) - 1; i >= 0; i-- {
		for j := len(s.messages[i].ToolCalls) - 1; j >= 0; j-- {
			tc := s.messages[i].ToolCalls[j]
			if tc.Name != "ssh_exec" {
				continue
			}
			status := "成功"
			if tc.IsError {
				status = "失败"
			}
			text := fmt.Sprintf("%s，耗时 %s", status, tc.Duration)
			if tc.Result != "" {
				r := strings.TrimSpace(tc.Result)
				// Cut by rune: remote output is often UTF-8, and slicing a
				// Chinese log mid-rune would put invalid bytes in front of the
				// model. The marker says the summary is not the whole result.
				if runes := []rune(r); len(runes) > 600 {
					r = string(runes[:600]) + "…（已截断）"
				}
				text += "\n" + r
			}
			return text
		}
	}
	return ""
}
