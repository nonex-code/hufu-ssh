package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-gocel/gocel/model"
	"github.com/go-gocel/gocel/window"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A conversation is saved with two views of the same turn: the panel messages
// the window draws, and the protocol transcript the model needs to continue.
// The panel view keeps fold state and tool cards; the transcript is the exact
// context a restored chat sends to the provider. A long conversation also
// carries the window's compaction checkpoint: it is what explains the rounds no
// longer sent, so saving the transcript alone would reopen the chat with its
// elided history unexplained.
type aiSessionFile struct {
	ID         string             `json:"id"`
	Title      string             `json:"title"`
	Updated    time.Time          `json:"updated"`
	Messages   []aiStoredMessage  `json:"messages"`
	Transcript []*model.Message   `json:"transcript"`
	Compaction *window.Compaction `json:"compaction,omitempty"`
}

type aiSessionSummary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Updated  time.Time `json:"updated"`
	Messages int       `json:"messages"`
}

type aiStoredMessage struct {
	Role  string         `json:"role"`
	Text  string         `json:"text,omitempty"`
	Done  bool           `json:"done,omitempty"`
	Parts []aiStoredPart `json:"parts,omitempty"`
}

type aiStoredPart struct {
	Kind   string         `json:"kind"`
	Text   string         `json:"text,omitempty"`
	Tools  []aiStoredTool `json:"tools,omitempty"`
	Events []aiPanelEvent `json:"events,omitempty"`
}

type aiStoredTool struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Args     string `json:"args,omitempty"`
	Status   string `json:"status,omitempty"`
	Result   string `json:"result,omitempty"`
	Output   string `json:"output,omitempty"`
	Duration string `json:"duration,omitempty"`
}

func (m aiPanelMsg) stored() aiStoredMessage {
	out := aiStoredMessage{Role: m.role, Text: m.text, Done: m.done}
	for _, p := range m.parts {
		sp := aiStoredPart{Kind: p.kind, Text: p.text}
		for _, tc := range p.tools {
			sp.Tools = append(sp.Tools, aiStoredTool{
				ID: tc.id, Name: tc.name, Args: tc.args, Status: tc.status,
				Result: tc.result, Output: tc.output, Duration: tc.duration,
			})
		}
		sp.Events = append(sp.Events, p.events...)
		out.Parts = append(out.Parts, sp)
	}
	return out
}

func (m aiStoredMessage) panel() aiPanelMsg {
	out := aiPanelMsg{role: m.Role, text: m.Text, done: true}
	for _, sp := range m.Parts {
		p := aiPanelPart{kind: sp.Kind, text: sp.Text}
		for _, tc := range sp.Tools {
			p.tools = append(p.tools, aiToolCard{
				id: tc.ID, name: tc.Name, args: tc.Args, status: tc.Status,
				result: tc.Result, output: tc.Output, duration: tc.Duration,
			})
		}
		p.events = append(p.events, sp.Events...)
		out.parts = append(out.parts, p)
	}
	return out
}

// aiSessionSaver is what the AI panel needs from the conversation store. Two
// implementations exist: the file store below (an older install, and the
// tests) and aiSessionOpStore (the server's ai_session_* ops).
type aiSessionSaver interface {
	List() ([]aiSessionSummary, error)
	Save(f *aiSessionFile) error
	Delete(ids ...string) error
	Load(id string) (*aiSessionFile, error)
}

// aiSessionOpStore keeps the AI panel's conversations in the server's store:
// ai_session_list / ai_session_read / ai_session_save / ai_session_delete.
//
// An older build wrote them into ~/.hufu-ssh/ai-sessions on this machine; that
// directory is read ONCE and imported when the server has none yet, so an
// upgrade does not look like a wiped history (then it is renamed to
// "ai-sessions.imported" so it is never imported twice).
type aiSessionOpStore struct {
	a     *App
	dir   string // the pre-mux local directory, only read for the one-time import
	mu    sync.Mutex
	built bool
}

func (a *App) newAISessionOpStore(dir string) *aiSessionOpStore {
	return &aiSessionOpStore{a: a, dir: dir}
}

func (s *aiSessionOpStore) call(op string, args any) (proto.Response, error) {
	rc := s.a.client()
	if rc == nil {
		return proto.Response{}, errNotReady()
	}
	var raw []byte
	if args != nil {
		var err error
		raw, err = json.Marshal(args)
		if err != nil {
			return proto.Response{}, err
		}
	} else {
		raw = []byte(`{}`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp, err := rc.Do(ctx, proto.Request{Op: op, Args: raw})
	if err != nil {
		return proto.Response{}, err
	}
	if resp.Error != nil {
		return proto.Response{}, errors.New(resp.Error.Message)
	}
	return resp, nil
}

// List is ai_session_list; a server without the op (or no connection) answers
// an error the panel shows in its own strip.
func (s *aiSessionOpStore) List() ([]aiSessionSummary, error) {
	resp, err := s.call("ai_session_list", nil)
	if err != nil {
		return nil, err
	}
	s.migrateOnce(resp)
	var doc struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &doc); err != nil {
			return nil, err
		}
	}
	sortSessions(doc.Sessions)
	return doc.Sessions, nil
}

// migrateOnce imports the local directory when the server has no conversation
// yet and the directory holds some.
func (s *aiSessionOpStore) migrateOnce(resp proto.Response) {
	s.mu.Lock()
	if s.built {
		s.mu.Unlock()
		return
	}
	s.built = true
	s.mu.Unlock()
	if s.dir == "" {
		return
	}
	var doc struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}
	if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &doc) == nil && len(doc.Sessions) > 0 {
		return // the server already holds conversations: nothing to import
	}
	local := newAISessionStore(s.dir)
	list, err := local.List()
	if err != nil || len(list) == 0 {
		return
	}
	imported := 0
	for _, sum := range list {
		f, lerr := local.Load(sum.ID)
		if lerr != nil {
			continue
		}
		if serr := s.Save(f); serr != nil {
			break
		}
		imported++
	}
	if imported == 0 {
		return
	}
	// Leave a marker: the directory is renamed so the import happens once.
	_ = os.Rename(s.dir, s.dir+".imported")
}

// Save stores one conversation (ai_session_save takes the document itself).
func (s *aiSessionOpStore) Save(f *aiSessionFile) error {
	if f == nil || f.ID == "" {
		return errors.New("ai_session_save needs a conversation id")
	}
	_, err := s.call("ai_session_save", f)
	return err
}

// Load reads one conversation (ai_session_read answers the document).
func (s *aiSessionOpStore) Load(id string) (*aiSessionFile, error) {
	resp, err := s.call("ai_session_read", map[string]any{"id": id})
	if err != nil {
		return nil, err
	}
	var f aiSessionFile
	if err := json.Unmarshal(resp.Data, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Delete removes one or more conversations (ai_session_delete; the shared op
// wants the execution confirmed explicitly).
func (s *aiSessionOpStore) Delete(ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.call("ai_session_delete", map[string]any{
		"ids": ids, "confirm": true, "dry_run": false,
	})
	return err
}

// aiSessionStore keeps one JSON file per conversation plus an index for the
// history tab. It lives under the app directory, beside the vault; it is the
// pre-mux store an older install wrote, and the tests' stand-in.
type aiSessionStore struct {
	dir string
	mu  sync.Mutex
}

func newAISessionStore(dir string) *aiSessionStore { return &aiSessionStore{dir: dir} }

func (s *aiSessionStore) indexPath() string { return filepath.Join(s.dir, "index.json") }

func (s *aiSessionStore) path(id string) (string, error) {
	if !validAISessionID(id) {
		return "", fmt.Errorf("ai: invalid session id %q", id)
	}
	return filepath.Join(s.dir, id+".json"), nil
}

func validAISessionID(id string) bool {
	if id == "" || id == "index" {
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

func (s *aiSessionStore) List() ([]aiSessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *aiSessionStore) listLocked() ([]aiSessionSummary, error) {
	if s == nil || s.dir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(s.indexPath())
	if err == nil {
		var idx struct {
			Sessions []aiSessionSummary `json:"sessions"`
		}
		if json.Unmarshal(data, &idx) == nil {
			sortSessions(idx.Sessions)
			return idx.Sessions, nil
		}
	}
	// No usable index: recover the summaries from the files themselves.
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []aiSessionSummary
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "index.json" {
			continue
		}
		f, err := readAISessionFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, f.summary())
	}
	sortSessions(out)
	return out, nil
}

func (s *aiSessionStore) Save(f *aiSessionFile) error {
	if s == nil || s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	path, err := s.path(f.ID)
	if err != nil {
		return err
	}
	if err := writeJSON(path, f); err != nil {
		return err
	}

	list, err := s.listLocked()
	if err != nil {
		return err
	}
	next := make([]aiSessionSummary, 0, len(list)+1)
	for _, it := range list {
		if it.ID != f.ID {
			next = append(next, it)
		}
	}
	next = append(next, f.summary())
	sortSessions(next)
	return writeJSON(s.indexPath(), struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}{next})
}

// Delete removes saved conversations and drops them from the index. Missing
// files count as already deleted; the index still loses their rows.
func (s *aiSessionStore) Delete(ids ...string) error {
	if s == nil || s.dir == "" || len(ids) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	gone := make(map[string]bool, len(ids))
	for _, id := range ids {
		path, err := s.path(id)
		if err != nil {
			return err
		}
		gone[id] = true
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	list, err := s.listLocked()
	if err != nil {
		return err
	}
	keep := make([]aiSessionSummary, 0, len(list))
	for _, it := range list {
		if !gone[it.ID] {
			keep = append(keep, it)
		}
	}
	return writeJSON(s.indexPath(), struct {
		Sessions []aiSessionSummary `json:"sessions"`
	}{keep})
}

func (s *aiSessionStore) Load(id string) (*aiSessionFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	return readAISessionFile(path)
}

func readAISessionFile(path string) (*aiSessionFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f aiSessionFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	if f.ID == "" {
		f.ID = strings.TrimSuffix(filepath.Base(path), ".json")
	}
	if f.Updated.IsZero() {
		if info, err := os.Stat(path); err == nil {
			f.Updated = info.ModTime()
		}
	}
	return &f, nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func sortSessions(list []aiSessionSummary) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].Updated.After(list[j].Updated) })
}

func (f *aiSessionFile) summary() aiSessionSummary {
	return aiSessionSummary{ID: f.ID, Title: f.Title, Updated: f.Updated, Messages: len(f.Messages)}
}

func newAISessionID() string { return fmt.Sprintf("%d", time.Now().UnixNano()) }

func (a *App) refreshAISessions() {
	p := &a.aiPanel
	p.sessionsLoaded = true
	if a.aiStore == nil {
		p.sessions = nil
		p.sessionsErr = ""
		return
	}
	list, err := a.aiStore.List()
	if err != nil {
		p.sessionsErr = err.Error()
		return
	}
	p.sessionsErr = ""
	p.sessions = list
	if len(p.selected) > 0 {
		live := make(map[string]bool, len(p.sessions))
		for _, it := range p.sessions {
			live[it.ID] = true
		}
		for id := range p.selected {
			if !live[id] {
				delete(p.selected, id)
			}
		}
		if len(p.selected) == 0 {
			p.selecting = false
		}
	}
}

func (a *App) toggleAISelection(id string) {
	p := &a.aiPanel
	if p.selected == nil {
		p.selected = map[string]bool{}
	}
	if p.selected[id] {
		delete(p.selected, id)
	} else {
		p.selected[id] = true
	}
}

func (a *App) selectedAISessions() []string {
	p := &a.aiPanel
	ids := make([]string, 0, len(p.selected))
	for _, it := range p.sessions {
		if p.selected[it.ID] {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

// confirmDeleteAISession arms the deletion of one conversation: the
// confirmation strip is drawn under that very row in the history list (#513)
// and 确认 runs deleteAISessions.
func (a *App) confirmDeleteAISession(id, title string) {
	a.aiPanel.delAsk = id
	a.aiPanel.delAskBulk = false
	a.invalidate()
}

// confirmDeleteSelectedAISessions arms the deletion of the ticked
// conversations: the strip is drawn under the selection row (#513).
func (a *App) confirmDeleteSelectedAISessions() {
	if len(a.selectedAISessions()) == 0 {
		return
	}
	a.aiPanel.delAskBulk = true
	a.aiPanel.delAsk = ""
	a.invalidate()
}

// deleteAISessions removes the files and, when the current chat is among them,
// clears the panel without re-saving the conversation being deleted.
func (a *App) deleteAISessions(ids []string) {
	if a.aiStore == nil || len(ids) == 0 {
		return
	}
	p := &a.aiPanel
	current := false
	for _, id := range ids {
		if id == p.sessionID {
			current = true
			break
		}
	}
	if err := a.aiStore.Delete(ids...); err != nil {
		p.sessionsErr = err.Error()
		a.refreshAISessions()
		a.invalidate()
		return
	}
	p.sessionsErr = ""
	if current {
		if p.streaming {
			a.aiStop()
		}
		p.messages = nil
		p.sessionID = ""
		p.sessionTitle = ""
		p.transcript = nil
		p.compaction = nil
		p.streaming = false
		p.activeSession = nil
		p.scroll.Y = 0
		a.aiConversationID = ""
	}
	for _, id := range ids {
		delete(p.selected, id)
	}
	if len(p.selected) == 0 {
		p.selecting = false
	}
	a.refreshAISessions()
	a.invalidate()
}

// currentAISessionFile snapshots what the window shows and the model context.
// It returns nil for a conversation that has not started yet.
func (a *App) currentAISessionFile() *aiSessionFile {
	p := &a.aiPanel
	if p.sessionID == "" || len(p.messages) == 0 {
		return nil
	}
	hasAnswer := false
	for _, m := range p.messages {
		if m.role == "ai" && m.done {
			hasAnswer = true
			break
		}
	}
	if !hasAnswer {
		return nil
	}
	title := p.sessionTitle
	if title == "" {
		title = tr("新会话")
	}
	stored := make([]aiStoredMessage, 0, len(p.messages))
	for _, m := range p.messages {
		stored = append(stored, m.stored())
	}
	return &aiSessionFile{
		ID:         p.sessionID,
		Title:      title,
		Updated:    time.Now(),
		Messages:   stored,
		Transcript: model.CloneMessages(p.transcript),
		Compaction: p.compaction,
	}
}

func (a *App) saveCurrentAISession() {
	if a.aiStore == nil {
		return
	}
	f := a.currentAISessionFile()
	if f == nil {
		return
	}
	if err := a.aiStore.Save(f); err != nil {
		log.Printf("hufu-ssh: save AI session: %v", err)
		return
	}
	a.refreshAISessions()
}

// newAISession saves the current chat and starts a clean one.
func (a *App) newAISession() {
	p := &a.aiPanel
	if p.streaming {
		// The turn is still running and its transcript is not final; discard
		// the partial turn rather than saving a transcript that disagrees with
		// what the panel showed.
		a.aiStop()
	} else {
		a.saveCurrentAISession()
	}
	p.messages = nil
	p.sessionID = ""
	p.sessionTitle = ""
	p.transcript = nil
	p.compaction = nil
	p.streaming = false
	p.activeSession = nil
	p.selecting = false
	p.selected = nil
	p.tab = "chat"
	p.scroll.Y = 0
	a.aiConversationID = ""
}

// restoreAISession replaces the panel with a saved conversation. Both the
// display messages and the provider transcript come back, so the next turn
// continues the old context.
func (a *App) restoreAISession(id string) {
	if a.aiStore == nil {
		return
	}
	if a.aiPanel.streaming {
		// Same rule as a new chat: never save a half-finished turn whose
		// transcript is still moving.
		a.aiStop()
	} else {
		a.saveCurrentAISession()
	}
	f, err := a.aiStore.Load(id)
	if err != nil {
		a.aiPanel.sessionsErr = err.Error()
		return
	}
	p := &a.aiPanel
	p.messages = make([]aiPanelMsg, 0, len(f.Messages))
	for _, m := range f.Messages {
		p.messages = append(p.messages, m.panel())
	}
	p.sessionID = f.ID
	p.sessionTitle = f.Title
	if p.sessionTitle == "" {
		for _, m := range p.messages {
			if m.role == "user" && m.text != "" {
				p.sessionTitle = aiSessionTitle(m.text)
				break
			}
		}
	}
	p.transcript = model.CloneMessages(f.Transcript)
	p.compaction = f.Compaction
	p.streaming = false
	p.activeSession = nil
	p.selecting = false
	p.selected = nil
	p.tab = "chat"
	p.scroll.Y = math.MaxFloat32
	p.sessionsErr = ""
	// The server holds the Copilot's own transcript per conversation; a
	// restored panel conversation starts a fresh server conversation.
	a.aiConversationID = ""
}

// aiSessionTitle makes a compact history label from the first user message.
func aiSessionTitle(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return tr("新会话")
	}
	r := []rune(text)
	if len(r) > 42 {
		r = append(r[:42], '…')
	}
	return string(r)
}
