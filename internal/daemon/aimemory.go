package daemon

// ai_memory_save: write the AI's long-term memory file (ai.memory.path of the
// vault config — the notes the model carries into every conversation). The
// window's settings page edits it in-process today; on the mux path it is this
// op, and config_get returns the text under ai_memory.
//
// Capability: admin (a paired ai/mcp device never holds admin, so a model
// cannot rewrite its own memory notes through the wire). The file is plain
// text, capped the way config_get caps what it returns.

import (
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// handleAIMemorySave answers ai_memory_save: args {"text": "..."} (an empty
// text clears the file).
func (s *Server) handleAIMemorySave(req proto.Request) proto.Response {
	var a struct {
		Text *string `json:"text"`
	}
	if len(req.Args) > 0 {
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(proto.ErrUsage, "ai_memory_save: the arguments are not a JSON object", req.Host)
		}
	}
	if a.Text == nil {
		return fail(proto.ErrUsage, "ai_memory_save needs text (use \"\" to clear the memory file)", req.Host)
	}
	if len(*a.Text) > aiMemoryViewMax {
		return fail(proto.ErrUsage, "ai_memory_save: the memory text is too large", req.Host)
	}
	cfg := s.config()
	path := ""
	if cfg != nil && cfg.AI != nil {
		path = strings.TrimSpace(cfg.AI.Memory.Path)
	}
	if path == "" {
		return fail(proto.ErrConfig, "ai_memory_save: ai.memory.path is not configured", req.Host)
	}
	if err := writeStateFileAtomic(path, []byte(*a.Text)); err != nil {
		return fail(proto.ErrConfig, "ai_memory_save: "+err.Error(), req.Host)
	}
	data, _ := json.Marshal(map[string]any{"path": path, "bytes": len(*a.Text)})
	return proto.Response{OK: true, Host: req.Host, Data: data}
}
