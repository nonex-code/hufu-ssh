package daemon

// ai_session_save / ai_session_read: the AI panel's saved conversations
// (~/.hufu-ssh/ai-sessions/<id>.json plus index.json). ai_session_list and
// ai_session_delete are served by the shared ops package (see opsbridge.go);
// these two live here because the shared package has no "read one" / "save"
// (the window used to call its own aiSessionStore in-process).
//
// Both carry the audit capability and are human-only, like the list and delete
// ops: an AI transcript is the trail's business, not a model's.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiSessionDir is ~/.hufu-ssh/ai-sessions.
func aiSessionDir() (string, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ai-sessions"), nil
}

// validAISessionID mirrors the window's check: one file name inside
// ai-sessions, never a path and never the index itself.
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

// aiSessionRow is one row of the index: the summary the history tab lists.
type aiSessionRow struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Updated  json.RawMessage `json:"updated"`
	Messages int             `json:"messages"`
}

// handleAISessionOp answers ai_session_read and ai_session_save.
func (s *Server) handleAISessionOp(req proto.Request) proto.Response {
	dir, err := aiSessionDir()
	if err != nil {
		return fail(proto.ErrConfig, "ai sessions: "+err.Error(), req.Host)
	}
	switch req.Op {
	case proto.OpAISessionRead:
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(req.Args, &a); err != nil || !validAISessionID(strings.TrimSpace(a.ID)) {
			return fail(proto.ErrUsage, "ai_session_read needs id (from ai_session_list)", req.Host)
		}
		data, rerr := os.ReadFile(filepath.Join(dir, strings.TrimSpace(a.ID)+".json"))
		if rerr != nil {
			if os.IsNotExist(rerr) {
				return fail(proto.ErrConfig, fmt.Sprintf("no saved AI session %q", a.ID), req.Host)
			}
			return fail(proto.ErrConfig, "ai_session_read: "+rerr.Error(), req.Host)
		}
		return proto.Response{OK: true, Host: req.Host, Data: json.RawMessage(data)}

	case proto.OpAISessionSave:
		return s.saveAISession(dir, req)
	}
	return fail(proto.ErrUnsupported, "unknown ai_session op", req.Host)
}

// saveAISession stores one conversation and updates the index.
func (s *Server) saveAISession(dir string, req proto.Request) proto.Response {
	raw := []byte(strings.TrimSpace(string(req.Args)))
	if len(raw) == 0 || !isJSONObject(raw) {
		return fail(proto.ErrUsage, "ai_session_save needs the conversation document as its args", req.Host)
	}
	var doc struct {
		ID       string            `json:"id"`
		Title    string            `json:"title"`
		Updated  json.RawMessage   `json:"updated"`
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fail(proto.ErrUsage, "ai_session_save: "+err.Error(), req.Host)
	}
	doc.ID = strings.TrimSpace(doc.ID)
	if !validAISessionID(doc.ID) {
		return fail(proto.ErrUsage, fmt.Sprintf("ai_session_save: invalid session id %q (letters, digits, '-' and '_' only)", doc.ID), req.Host)
	}
	updated := ""
	if len(doc.Updated) > 0 && strings.TrimSpace(string(doc.Updated)) != "null" {
		if err := json.Unmarshal(doc.Updated, &updated); err != nil {
			return fail(proto.ErrUsage, "ai_session_save: updated must be a timestamp string", req.Host)
		}
	}
	if updated == "" {
		updated = time.Now().UTC().Format(time.RFC3339Nano)
	}
	// Store the document with the timestamp the index carries, so a reader of
	// both never sees two different values.
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return fail(proto.ErrUsage, "ai_session_save: "+err.Error(), req.Host)
	}
	u, _ := json.Marshal(updated)
	m["updated"] = u
	out, err := json.Marshal(m)
	if err != nil {
		return fail(proto.ErrInternal, "ai_session_save: "+err.Error(), req.Host)
	}
	if err := writeStateFileAtomic(filepath.Join(dir, doc.ID+".json"), append(out, '\n')); err != nil {
		return fail(proto.ErrConfig, "ai_session_save: "+err.Error(), req.Host)
	}

	rows, listErr := readAISessionRows(dir)
	if listErr != nil {
		rows = nil
	}
	next := make([]aiSessionRow, 0, len(rows)+1)
	for _, r := range rows {
		if r.ID != doc.ID {
			next = append(next, r)
		}
	}
	next = append(next, aiSessionRow{ID: doc.ID, Title: doc.Title, Updated: u, Messages: len(doc.Messages)})
	sortAISessionRows(next)
	index, err := json.Marshal(map[string]any{"sessions": next})
	if err != nil {
		return fail(proto.ErrInternal, "ai_session_save: "+err.Error(), req.Host)
	}
	if err := writeStateFileAtomic(filepath.Join(dir, "index.json"), append(index, '\n')); err != nil {
		return fail(proto.ErrConfig, "ai_session_save: "+err.Error(), req.Host)
	}
	return proto.Response{OK: true, Host: req.Host}
}

// readAISessionRows reads the index, falling back to the session files the way
// the window's own list does.
func readAISessionRows(dir string) ([]aiSessionRow, error) {
	if data, err := os.ReadFile(filepath.Join(dir, "index.json")); err == nil {
		var idx struct {
			Sessions []aiSessionRow `json:"sessions"`
		}
		if json.Unmarshal(data, &idx) == nil {
			return idx.Sessions, nil
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []aiSessionRow
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "index.json" {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var f struct {
			ID       string            `json:"id"`
			Title    string            `json:"title"`
			Updated  json.RawMessage   `json:"updated"`
			Messages []json.RawMessage `json:"messages"`
		}
		if json.Unmarshal(data, &f) != nil || !validAISessionID(f.ID) {
			continue
		}
		out = append(out, aiSessionRow{ID: f.ID, Title: f.Title, Updated: f.Updated, Messages: len(f.Messages)})
	}
	sortAISessionRows(out)
	return out, nil
}

// sortAISessionRows orders conversations newest first.
func sortAISessionRows(rows []aiSessionRow) {
	ts := func(r aiSessionRow) time.Time {
		var s string
		if err := json.Unmarshal(r.Updated, &s); err != nil {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				return t
			}
		}
		return time.Time{}
	}
	sort.SliceStable(rows, func(i, j int) bool { return ts(rows[i]).After(ts(rows[j])) })
}
