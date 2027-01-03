package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The server-side Copilot loop (design #169, #183; W7-E).
//
// The model key lives in the vault, so the loop that spends it runs here and
// not in a client: the server builds the engine out of its own live
// configuration, runs one turn, and answers with the reply and the tools the
// turn ran.
//
// Every tool the engine calls is an ordinary operation against this server: the
// engine dials the server's own endpoint (s.ep), so the request arrives on the
// local IPC path and meets exactly the policy, the approval gate and the audit
// trail every other call meets. The audit row of a tool call therefore carries
// source=ai (the engine's tools stamp it) and the local pseudo device kind.
// An approval the policy asks for is raised to the attached human front end;
// with nobody attached the call is refused (approval_unavailable) rather than
// silently allowed.
//
// The conversation is stored under <dataDir>/ai-sessions/<id>.json (0600, in a
// 0700 directory), in the same shape the window's history store reads, so a
// person can pick the conversation up in the window later.

// copilotSessionDir is where server-side conversations live: beside the audit
// trail (the same data directory), in ai-sessions/.
func (s *Server) copilotSessionDir() string {
	if s.audit != nil && strings.TrimSpace(s.audit.path) != "" {
		return filepath.Join(filepath.Dir(s.audit.path), "ai-sessions")
	}
	if dir, err := appdir.Dir(); err == nil {
		return filepath.Join(dir, "ai-sessions")
	}
	return ""
}

// copilotSession is one stored conversation. The field names match the
// window's history file (internal/gui/aisessions.go) so either side can read
// what the other wrote.
type copilotSession struct {
	ID         string             `json:"id"`
	Title      string             `json:"title"`
	Updated    time.Time          `json:"updated"`
	Messages   []copilotStored    `json:"messages,omitempty"`
	Transcript []*model.Message   `json:"transcript"`
	Compaction *window.Compaction `json:"compaction,omitempty"`
}

// copilotStored is the readable digest of the conversation the window's
// history tab lists.
type copilotStored struct {
	Role string `json:"role"`
	Text string `json:"text,omitempty"`
	Done bool   `json:"done,omitempty"`
}

// copilotSessionID accepts only the ids that are safe as a file name in the
// session directory: the same rule the window's store uses.
func copilotSessionID(id string) bool {
	if id == "" || id == "index" || len(id) > 96 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// readCopilotSession loads one stored conversation. A missing or unreadable
// file is (nil, false): a bad conversation id starts a new conversation rather
// than failing the turn.
func readCopilotSession(dir, id string) (*copilotSession, bool) {
	if dir == "" || !copilotSessionID(id) {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil, false
	}
	var sc copilotSession
	if json.Unmarshal(data, &sc) != nil {
		return nil, false
	}
	return &sc, true
}

// writeCopilotSession stores one conversation with 0600 in a 0700 directory,
// and updates the window-compatible index.json beside it (best effort: a
// missing or unreadable index is rebuilt from what is there).
func writeCopilotSession(dir string, sc *copilotSession) error {
	if dir == "" {
		return fmt.Errorf("copilot: no data directory to store the conversation in")
	}
	if !copilotSessionID(sc.ID) {
		return fmt.Errorf("copilot: invalid conversation id %q", sc.ID)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	body, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	path := filepath.Join(dir, sc.ID+".json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	writeCopilotIndex(dir)
	return nil
}

// writeCopilotIndex refreshes index.json (the window's history list) from the
// session files. It never fails a turn: the window can rebuild the list from
// the files when the index is missing.
func writeCopilotIndex(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type summary struct {
		ID       string    `json:"id"`
		Title    string    `json:"title"`
		Updated  time.Time `json:"updated"`
		Messages int       `json:"messages"`
	}
	out := []summary{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "index.json" {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var sc copilotSession
		if json.Unmarshal(data, &sc) != nil || sc.ID == "" {
			continue
		}
		out = append(out, summary{ID: sc.ID, Title: sc.Title, Updated: sc.Updated, Messages: len(sc.Messages)})
	}
	body, err := json.MarshalIndent(map[string]any{"sessions": out}, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(dir, "index.json")
	if err := os.WriteFile(path, append(body, '\n'), 0o600); err != nil {
		return
	}
	_ = os.Chmod(path, 0o600)
}

// copilotArgs reads the operation's payload.
func copilotArgs(raw json.RawMessage) (proto.CopilotArgs, error) {
	var a proto.CopilotArgs
	if len(raw) == 0 {
		return a, fmt.Errorf(`copilot_send needs args: {"text":"..."} and optionally "conversation_id"`)
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("copilot_send args: %v", err)
	}
	if strings.TrimSpace(a.Text) == "" {
		return a, fmt.Errorf("copilot_send needs a non-empty text")
	}
	return a, nil
}

// handleCopilotSend answers OpCopilotSend: one turn of the Copilot loop, run
// here because the model key lives in the vault the server holds.
func (s *Server) handleCopilotSend(ctx context.Context, req proto.Request) proto.Response {
	args, err := copilotArgs(req.Args)
	if err != nil {
		return fail(proto.ErrUsage, err.Error(), req.Host)
	}
	if s.vaultLocked() {
		return fail(proto.ErrLocked, "the vault is locked: the Copilot needs the model key from it", req.Host)
	}
	cfg := s.config()
	if cfg.AI == nil || strings.TrimSpace(cfg.AI.Endpoint) == "" || strings.TrimSpace(cfg.AI.APIKey) == "" {
		return fail(proto.ErrConfig,
			"copilot: the server has no model configured (ai.endpoint and ai.api_key in the vault)", req.Host)
	}
	if !cfg.AI.Enabled {
		return fail(proto.ErrConfig, "copilot: the Copilot is switched off on this server (ai.enabled is false)", req.Host)
	}
	if cfg.AI.Policy.Participation == "deny" {
		return fail(proto.ErrBlocked,
			"copilot: ai.policy.participation is deny on this server: the Copilot is switched off", req.Host)
	}

	// One engine per turn. Its tools dial this server's own endpoint, so every
	// call the model makes is an ordinary operation here: policy, approval gate
	// and audit trail all apply, and the audit row says source=ai.
	ai.SetMaxConcurrent(cfg.AI.Policy.MaxConcurrent)
	eng, err := ai.NewEngineWithMCP(*cfg.AI, cfg.MCP, cfg.MCPPermission, s.ep)
	if err != nil {
		return fail(proto.ErrConfig, "copilot: "+err.Error(), req.Host)
	}
	defer func() { _ = eng.Close() }()

	dir := s.copilotSessionDir()
	convID := strings.TrimSpace(args.ConversationID)
	if convID != "" && !copilotSessionID(convID) {
		return fail(proto.ErrUsage, fmt.Sprintf("copilot: invalid conversation_id %q", convID), req.Host)
	}
	if convID == "" {
		convID = "conv-" + newID()[:12]
	}
	var sess *ai.Session
	if stored, ok := readCopilotSession(dir, convID); ok && len(stored.Transcript) > 0 {
		sess = eng.RestoreSession(stored.Transcript, stored.Compaction)
	} else {
		sess = eng.NewSession()
	}
	if err := sess.Send(ctx, args.Text); err != nil {
		return fail(proto.ErrInternal, "copilot: "+err.Error(), req.Host)
	}
	deltas, werr := waitCopilotTurn(ctx, sess)
	if werr != nil {
		code := proto.ErrInternal
		if ctx.Err() != nil {
			code = proto.ErrTimeout
		}
		return fail(code, "copilot: the turn failed: "+werr.Error(), req.Host)
	}

	snap := sess.Snapshot()
	turn := copilotTurnOf(convID, snap)
	if deltas != nil {
		if r := deltas.reply(); r != "" {
			turn.Reply = r
		}
		if len(deltas.calls) > 0 {
			turn.ToolCalls = deltas.calls
		}
	}
	sc := &copilotSession{
		ID:         convID,
		Title:      copilotTitleOf(snap),
		Updated:    time.Now().UTC(),
		Messages:   copilotDigestOf(snap),
		Transcript: snap,
		Compaction: sess.Checkpoint(),
	}
	if err := writeCopilotSession(dir, sc); err != nil {
		// A reply the server cannot keep is a reply the next turn would forget:
		// say so instead of answering as if the conversation had been stored.
		return fail(proto.ErrInternal, "copilot: store the conversation: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Action: proto.OpCopilotSend, Host: req.Host, Copilot: turn}
}

// copilotTurnOf reads the reply text and the tools out of one turn's snapshot.
// A tool call the gate refused stays in the list with its refusal as the
// result — a dropped call would make a refused action look like one that never
// happened.
func copilotTurnOf(convID string, snap []*model.Message) *proto.CopilotTurn {
	turn := &proto.CopilotTurn{ConversationID: convID, Messages: len(snap)}
	index := map[string]int{}
	var replies []string
	for _, m := range snap {
		if m == nil {
			continue
		}
		switch m.Role {
		case model.RoleAssistant:
			for _, c := range m.ToolCalls {
				index[c.ID] = len(turn.ToolCalls)
				turn.ToolCalls = append(turn.ToolCalls, proto.CopilotToolCall{
					Name: c.Function.Name, Args: c.Function.Arguments,
				})
			}
			if len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) != "" {
				replies = append(replies, strings.TrimSpace(m.Content))
			}
		case model.RoleTool:
			if i, ok := index[m.ToolCallID]; ok {
				turn.ToolCalls[i].Result = m.Content
				turn.ToolCalls[i].IsError = copilotToolFailed(m.Content)
			}
		}
	}
	turn.Reply = strings.Join(replies, "\n\n")
	return turn
}

// copilotToolFailed reads the tool result: every hufu-ssh tool answers a JSON
// object of proto.Response, so a refusal or a remote failure carries ok:false.
func copilotToolFailed(content string) bool {
	var r struct {
		OK *bool `json:"ok"`
	}
	if json.Unmarshal([]byte(content), &r) != nil || r.OK == nil {
		return false
	}
	return !*r.OK
}

// copilotDigestOf keeps the readable messages (user text and assistant text)
// for the window's history list.
func copilotDigestOf(snap []*model.Message) []copilotStored {
	var out []copilotStored
	for _, m := range snap {
		if m == nil {
			continue
		}
		switch m.Role {
		case model.RoleUser:
			out = append(out, copilotStored{Role: "user", Text: m.Content, Done: true})
		case model.RoleAssistant:
			if len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) != "" {
				out = append(out, copilotStored{Role: "assistant", Text: m.Content, Done: true})
			}
		}
	}
	return out
}

// copilotTitleOf is the first thing the person said, shortened to 60 runes.
func copilotTitleOf(snap []*model.Message) string {
	for _, m := range snap {
		if m == nil || m.Role != model.RoleUser {
			continue
		}
		t := strings.TrimSpace(strings.ReplaceAll(m.Content, "\n", " "))
		if t == "" {
			continue
		}
		if r := []rune(t); len(r) > 60 {
			return string(r[:60]) + "…"
		}
		return t
	}
	return ""
}

// copilotRun is what one turn's delta stream says: the text the model wrote
// and the tools it ran, with the result each tool produced. The transcript the
// engine keeps does not carry tool results, so this stream is where they come
// from.
type copilotRun struct {
	toolOut strings.Builder
	text    strings.Builder
	calls   []proto.CopilotToolCall
	index   map[string]int
}

func (r *copilotRun) reply() string { return strings.TrimSpace(r.text.String()) }

// waitCopilotTurn reads the turn Send started on its goroutine until it is
// done, collecting the reply text and each tool call with its result. A
func waitCopilotTurn(ctx context.Context, sess *ai.Session) (*copilotRun, error) {
	run := &copilotRun{index: map[string]int{}}
	deltas := sess.Deltas()
	for {
		select {
		case <-ctx.Done():
			sess.Stop()
			return nil, ctx.Err()
		case d, ok := <-deltas:
			if !ok {
				// The channel closed without a Done frame: the turn was cut off
				// (the session was closed under us). Reporting the half reply as
				// a finished turn is exactly the kind of claim the Copilot must
				// not make, so this is an error.
				return run, fmt.Errorf("the turn ended without a done frame")
			}
			if d.Err != nil {
				// A failed turn arrives as its own frame (Done is false) followed
				// by a Done frame that carries nothing. Reading the error only on
				// the Done frame would turn a model 500 into an empty, successful
				// reply — and write it to the conversation as if it had worked.
				return run, d.Err
			}
			if d.Done {
				return run, nil
			}
			run.text.WriteString(d.AppendText)
			if d.ToolOutput != "" {
				// The engine streams a tool's output as its own frames; the end
				// frame carries the result only when the tool answered directly.
				run.toolOut.WriteString(d.ToolOutput)
			}
			if d.ToolCallStart != nil {
				run.toolOut.Reset()
				run.index[d.ToolCallStart.ID] = len(run.calls)
				run.calls = append(run.calls, proto.CopilotToolCall{
					Name: d.ToolCallStart.Name, Args: d.ToolCallStart.Args,
				})
			}
			if d.ToolCallEnd != nil {
				result := d.ToolCallEnd.Result
				if strings.TrimSpace(result) == "" {
					result = strings.TrimSpace(run.toolOut.String())
				}
				run.toolOut.Reset()
				if i, ok := run.index[d.ToolCallEnd.ID]; ok {
					run.calls[i].Result = result
					run.calls[i].IsError = d.ToolCallEnd.IsError || copilotToolFailed(result)
					continue
				}
				run.calls = append(run.calls, proto.CopilotToolCall{
					Name: d.ToolCallEnd.Name, Result: result,
					IsError: d.ToolCallEnd.IsError || copilotToolFailed(result),
				})
			}
		}
	}
}
