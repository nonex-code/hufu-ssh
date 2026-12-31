package gui

// The script library's user documents (runbooks) live with the server now:
//
//	script_list   {"kind":"runbook"}                       → the user entries
//	script_show   {"id":…,"kind":"runbook"}                → one document
//	script_save   {"kind":"runbook","document":…,confirm}  → write one
//	script_delete {"kind":"runbook","id":…,confirm}        → remove one
//	script_import {"document":…,confirm}                   → one-time import
//
// The embedded runbooks are compiled into the binary on both sides, so those
// are still read locally (runbook.LoadByName / runbook.List + runbook.IsBuiltin);
// only the user directory (~/.hufu-ssh/runbooks on the server machine) moved.
// An older install wrote that directory on this machine: migrateUserRunbooks
// imports its files once, then renames the directory so it is never imported
// twice (the same rule the AI sessions follow).

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// scriptCall sends one script-library op with its arguments object on the
// current server's connection.
func (a *App) scriptCall(op string, args map[string]any) (proto.Response, error) {
	return a.scriptCallOn(a.curServerID(), op, args)
}

// scriptCallOn sends one script-library op on one server's connection: a
// document lives with the server, so the call goes to that server and not to
// whichever one is in front.
func (a *App) scriptCallOn(serverID, op string, args map[string]any) (proto.Response, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return proto.Response{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTimeout)
	defer cancel()
	resp := callOn(ctx, a.serverClientFor(serverID), proto.Request{Op: op, Args: raw})
	if resp.Error != nil {
		return proto.Response{}, errors.New(resp.Error.Message)
	}
	return resp, nil
}

// serverRunbookEntries lists the user runbooks the server in front holds
// (script_list kind=runbook, custom ones only: the embedded list is local and
// merged by the caller).
func (a *App) serverRunbookEntries() ([]runbook.Entry, error) {
	return a.serverRunbookEntriesFor(a.curServerID())
}

// serverRunbookEntriesFor lists the user runbooks one server holds
// (script_list kind=runbook, custom ones only).
func (a *App) serverRunbookEntriesFor(serverID string) ([]runbook.Entry, error) {
	resp, err := a.scriptCallOn(serverID, "script_list", map[string]any{"kind": "runbook"})
	if err != nil {
		return nil, err
	}
	var doc struct {
		Scripts []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Source      string `json:"source"`
			Steps       int    `json:"steps"`
			Custom      bool   `json:"custom"`
		} `json:"scripts"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &doc); err != nil {
			return nil, err
		}
	}
	out := make([]runbook.Entry, 0, len(doc.Scripts))
	for _, s := range doc.Scripts {
		if !s.Custom {
			continue
		}
		src := s.Source
		if src == "" {
			src = "user"
		}
		out = append(out, runbook.Entry{
			ID: s.ID, Title: s.Title, Desc: s.Description, Source: src, Steps: s.Steps,
		})
	}
	return out, nil
}

// runbookDocument reads one runbook's document from the server (script_show).
func (a *App) runbookDocument(id string) (*runbook.Runbook, error) {
	resp, err := a.scriptCall("script_show", map[string]any{"id": id, "kind": "runbook"})
	if err != nil {
		return nil, err
	}
	var doc struct {
		ID       string          `json:"id"`
		Document json.RawMessage `json:"document"`
	}
	if err := json.Unmarshal(resp.Data, &doc); err != nil {
		return nil, err
	}
	var rb runbook.Runbook
	if err := json.Unmarshal(doc.Document, &rb); err != nil {
		return nil, err
	}
	if rb.ID == "" {
		rb.ID = doc.ID
	}
	return &rb, nil
}

// runbookByID is "the runbook with this id": an embedded one is read from the
// binary (it needs no server), a user one from the server (script_show).
func (a *App) runbookByID(id string) (*runbook.Runbook, error) {
	for _, e := range runbook.List() {
		if e.ID == id && runbook.IsBuiltin(e) {
			rb, err := runbook.LoadByName(id)
			return &rb, err
		}
	}
	if a.client() == nil {
		// No connection: an embedded runbook (or a local file, in a headless
		// test) is all this window can offer.
		rb, err := runbook.LoadByName(id)
		return &rb, err
	}
	return a.runbookDocument(id)
}

// saveRunbook stores one runbook document on the server (script_save; the
// shared write op wants the execution confirmed).
func (a *App) saveRunbook(rb runbook.Runbook) error {
	doc, err := json.Marshal(rb)
	if err != nil {
		return err
	}
	_, err = a.scriptCall("script_save", map[string]any{
		"kind": "runbook", "document": json.RawMessage(doc), "confirm": true, "dry_run": false,
	})
	return err
}

// deleteRunbook removes one user runbook on the server (script_delete).
func (a *App) deleteRunbook(id string) error {
	_, err := a.scriptCall("script_delete", map[string]any{
		"id": id, "kind": "runbook", "confirm": true, "dry_run": false,
	})
	return err
}

// saveRunbookOrLocal stores a runbook: on the server when a connection is up
// (script_save), else in this machine's ~/.hufu-ssh/runbooks the way a
// headless window always did. The returned path is what the saved message
// shows, and it is the same on both sides (the server's runbook directory).
func (a *App) saveRunbookOrLocal(rb runbook.Runbook) (string, error) {
	if a.client() == nil {
		return runbook.Save(rb)
	}
	if err := a.saveRunbook(rb); err != nil {
		return "", err
	}
	a.refreshUserRunbooks()
	return filepath.Join("~/.hufu-ssh/runbooks", rb.ID+".json"), nil
}

// deleteRunbookOrLocal removes a user runbook: on the server when a
// connection is up (script_delete), else the local file.
func (a *App) deleteRunbookOrLocal(id string) error {
	if a.client() == nil {
		return runbook.Delete(id)
	}
	if err := a.deleteRunbook(id); err != nil {
		return err
	}
	a.refreshUserRunbooks()
	return nil
}

// userRunbookCache is one server's user runbook list, refreshed in the
// background (script_list on that server) and read synchronously by the
// catalogue builder, so no page render waits for a round trip. Each server's
// list lives in its own entry: another server's user runbooks are not offered
// under its name.
func (a *App) cachedUserRunbooks() []runbook.Entry {
	return a.cachedUserRunbooksFor(a.curServerID())
}

// refreshUserRunbooks re-reads the current server's user runbook list off the
// main thread and lands it in that server's cache.
func (a *App) refreshUserRunbooks() {
	a.refreshUserRunbooksFor(a.curServerID())
}

// refreshUserRunbooksFor re-reads one server's user runbook list (script_list)
// on that server's connection and lands it in that server's cache.
func (a *App) refreshUserRunbooksFor(serverID string) {
	rc := a.serverClientFor(serverID)
	if rc == nil || rc.session() == nil {
		return
	}
	go func() {
		list, err := a.serverRunbookEntriesFor(serverID)
		if err != nil {
			return
		}
		a.onMain(func() {
			a.setUserRunbooksFor(serverID, list)
			a.invalidate()
		})
	}()
}

// migrateUserRunbooks imports this machine's pre-mux ~/.hufu-ssh/runbooks into
// the server's library, once: a file whose id the server does not have yet is
// sent with script_import, and the directory is then renamed to
// "runbooks.imported" so the next start does not repeat it. With the server on
// this machine the two directories are the same, so nothing is imported and
// only the rename would be wrong — it is skipped when the server already has
// every file.
func (a *App) migrateUserRunbooks() (imported int) {
	dir := runbook.UserDir()
	if dir == "" || a.client() == nil {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return 0
	}
	have := map[string]bool{}
	if list, lerr := a.serverRunbookEntries(); lerr == nil {
		for _, e := range list {
			have[e.ID] = true
		}
	}
	total := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		total++
		if have[id] {
			continue
		}
		rb, lerr := runbook.LoadFile(filepath.Join(dir, e.Name()))
		if lerr != nil {
			continue
		}
		doc, merr := json.Marshal(rb)
		if merr != nil {
			continue
		}
		if _, ierr := a.scriptCall("script_import", map[string]any{
			"document": json.RawMessage(doc), "confirm": true, "dry_run": false,
		}); ierr != nil {
			continue
		}
		imported++
	}
	// Rename only when this window actually moved something out of the
	// directory: a server on this machine already reads the very same files.
	if imported > 0 {
		_ = os.Rename(dir, dir+".imported")
	}
	return imported
}
