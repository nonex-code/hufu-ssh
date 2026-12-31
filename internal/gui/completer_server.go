package gui

// The command completer's history lives on the server now: completer_state
// carries the preferences (paused, sanitize, retention, the abbreviation
// table), completer_records_get the raw records of every host,
// completer_record_add appends the line the user just ran, and the existing
// completer_import / completer_clear_host / completer_abbr_* / completer_prefs
// ops write it. The window keeps no history file of its own any more: the
// suggestion engine (internal/completer) reads a temporary FileStore cache in
// the OS temp directory, filled from the server's answer and thrown away when
// the window closes.
//
// An older build wrote ~/.hufu-ssh/complete on this machine. That directory is
// read ONCE and imported when the server has nothing yet (then renamed to
// complete.imported, the same one-time migration ai-sessions and runbooks do).
// When this machine's own server is the one in front, that directory IS the
// server's store, so there is nothing to import and the directory is never
// touched.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/completer"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// completerStore is what the window's completion layer and its 命令补全 page
// need from the history store: the completer.Store the suggestion engine
// reads, plus the preferences it edits. *completer.FileStore is the plain
// implementation (tests pin one in a temp directory); *serverCompleterStore is
// the one the window uses — the server's store behind a temporary cache.
type completerStore interface {
	completer.Store
	Dir() string
	SetPrefs(completer.Prefs) error
	SetAbbr([]completer.Abbr) error
}

// serverCompleterStore is the window's completer store: the server holds the
// history, a temporary local FileStore is the cache the suggestion engine
// reads (it is handed records and preferences from the server's answers, and
// every write goes back to the server).
//
// The store loads lazily and per host: load reads the preferences and the top
// keys (completer_state), and one host's records are fetched the first time
// that host is needed — a session tab opening on it, or the 命令补全 page
// showing it (completer_records_get {"host": …}). The window never pulls every
// host's whole history just to show one.
type serverCompleterStore struct {
	a   *App
	st  *completer.FileStore
	dir string // the cache directory (removed on Close)

	// local is the pre-mux store directory (~/.hufu-ssh/complete): only ever
	// read, once, for the one-time import.
	local string

	mu      sync.Mutex
	loaded  bool
	loading bool
	closed  bool
	// hostsRead / hostsReading are the hosts whose records are in the cache /
	// on their way there, so a host is asked once.
	hostsRead    map[string]bool
	hostsReading map[string]bool
	wg           sync.WaitGroup
}

// newServerCompleterStore opens the cache in a fresh temporary directory and
// returns the store. Nothing is read from the server here — load does that,
// off the main thread.
func (a *App) newServerCompleterStore(localDir string) (*serverCompleterStore, error) {
	dir, err := os.MkdirTemp("", "complete-cache-*")
	if err != nil {
		return nil, err
	}
	st, err := completer.Open(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return &serverCompleterStore{
		a: a, st: st, dir: dir, local: localDir,
		hostsRead: map[string]bool{}, hostsReading: map[string]bool{},
	}, nil
}

// Dir is the cache directory. It is a temporary directory: the records are the
// server's, this is not a file a user keeps.
func (s *serverCompleterStore) Dir() string { return s.dir }

// readOnlyNote is why the history cannot be changed from this window, or ""
// when it can (connected, admin — the completer writes are admin ops).
func (s *serverCompleterStore) readOnlyNote() string {
	if s.a.client() == nil {
		return tr("服务端未连接：补全历史只读（连上后、本设备有 admin 权能时可改）")
	}
	if !s.a.hasCap(capAdmin) {
		return tr("本设备未授予 admin 权能：补全历史只读")
	}
	return ""
}

// ── reads (the suggestion engine and the panel) ───────────────────────────

func (s *serverCompleterStore) Complete(host, prefix string) []completer.Candidate {
	return s.st.Complete(host, prefix)
}

func (s *serverCompleterStore) NextTokens(host string, ctx []string) []completer.Candidate {
	return s.st.NextTokens(host, ctx)
}

func (s *serverCompleterStore) TopKeys(host string, n int) []completer.KeyScore {
	return s.st.TopKeys(host, n)
}

func (s *serverCompleterStore) Prefs() completer.Prefs { return s.st.Prefs() }

func (s *serverCompleterStore) Abbr() []completer.Abbr { return s.st.Abbr() }

func (s *serverCompleterStore) SetShellHistory(host string, lines []string) {
	s.st.SetShellHistory(host, lines)
}

func (s *serverCompleterStore) ShellHistoryLoaded(host string) bool {
	return s.st.ShellHistoryLoaded(host)
}

func (s *serverCompleterStore) Flush() error { return s.st.Flush() }

// Delete drops one record from the cache. Nothing in the window deletes a
// single record (清空 goes through ClearHost → completer_clear_host); the
// method is here because completer.Store has it.
func (s *serverCompleterStore) Delete(id string) error { return s.st.Delete(id) }

// Close flushes the cache, gives the records still on their way to the server
// a moment to leave and removes the temporary directory. The wait is bounded:
// closing the window must never hang on an unreachable server.
func (s *serverCompleterStore) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
	err := s.st.Close()
	_ = os.RemoveAll(s.dir)
	return err
}

// ── writes (they go to the server) ────────────────────────────────────────

// Append records one command line: into the cache at once (so the next
// keystroke completes from it) and to the server (completer_record_add) off
// the main thread — the completer calls this from its quiet timer, and a slow
// link must not hold the terminal. Without a connection the line lives in the
// cache only.
func (s *serverCompleterStore) Append(rec completer.Record) error {
	if s.st.Prefs().Paused {
		return nil
	}
	if err := s.st.Append(rec); err != nil {
		return err
	}
	s.pushRecords(rec)
	return nil
}

// pushRecords sends records to the server (completer_record_add) in the
// background; failures are logged, never shown: recording history must not
// interrupt typing.
func (s *serverCompleterStore) pushRecords(recs ...completer.Record) {
	if len(recs) == 0 {
		return
	}
	rc := s.a.client()
	if rc == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		if err := s.addRecordsOn(rc, recs); err != nil {
			log.Printf("hufu-ssh: save completion record: %v", err)
		}
	}()
}

// addRecordsOn hands records to the server in batches (completer_record_add).
func (s *serverCompleterStore) addRecordsOn(rc *serverClient, recs []completer.Record) error {
	const batch = 500
	for i := 0; i < len(recs); i += batch {
		end := i + batch
		if end > len(recs) {
			end = len(recs)
		}
		args, err := json.Marshal(map[string]any{"records": recs[i:end]})
		if err != nil {
			return err
		}
		resp, err := rc.DoTimeout(proto.Request{Op: proto.OpCompleterRecordAdd, Args: args})
		if err != nil {
			return err
		}
		if resp.Error != nil {
			return errors.New(resp.Error.Message)
		}
	}
	return nil
}

// SetPrefs writes the whole preference document to the server
// (completer_import, admin) and keeps the cache in step with the answer. A
// window that may not write answers with the read-only note.
func (s *serverCompleterStore) SetPrefs(p completer.Prefs) error {
	if note := s.readOnlyNote(); note != "" {
		return errors.New(note)
	}
	rc := s.a.client()
	args, err := json.Marshal(map[string]any{"prefs": p})
	if err != nil {
		return err
	}
	resp, err := rc.DoTimeout(proto.Request{Op: proto.OpCompleterImport, Args: args})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Message)
	}
	got := p
	var answer struct {
		Prefs completer.Prefs `json:"prefs"`
	}
	if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &answer) == nil && answer.Prefs.RetentionDays != 0 {
		got = answer.Prefs
	}
	return s.st.SetPrefs(got)
}

// SetAbbr replaces the abbreviation table through SetPrefs (the whole
// document, the same write the panel's 添加 / 删除 do).
func (s *serverCompleterStore) SetAbbr(list []completer.Abbr) error {
	p := s.st.Prefs()
	p.Abbr = list
	return s.SetPrefs(p)
}

// ClearHost empties one host's history on the server (completer_clear_host,
// plan-first, admin) and then in the cache.
func (s *serverCompleterStore) ClearHost(host string) error {
	if note := s.readOnlyNote(); note != "" {
		return errors.New(note)
	}
	rc := s.a.client()
	args, err := json.Marshal(map[string]any{"host": host, "confirm": true, "dry_run": false})
	if err != nil {
		return err
	}
	resp, err := rc.DoTimeout(proto.Request{Op: "completer_clear_host", Args: args})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Message)
	}
	return s.st.ClearHost(host)
}

// ── loading the store from the server ─────────────────────────────────────

// load reads what the whole store needs to know: the preferences and which
// hosts have history (completer_state). One host's records are read later and
// on demand (ensureHost) — a window showing one session does not pull every
// host's whole history.
//
// The first time the server has nothing yet (no host with history, default
// preferences) and this machine still carries the pre-mux ~/.hufu-ssh/complete,
// that directory is imported once and renamed to complete.imported, so an
// upgrade does not look like a wiped history.
//
// Safe to call more than once: the first call does the work, the rest return.
func (s *serverCompleterStore) load() {
	s.mu.Lock()
	if s.loaded || s.loading {
		s.mu.Unlock()
		return
	}
	rc := s.a.client()
	if rc == nil {
		s.mu.Unlock()
		return
	}
	s.loading = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.loading = false
		s.mu.Unlock()
	}()

	prefs, hostsWithHistory, ok := s.fetchState(rc)
	if !ok {
		return
	}
	var seed map[string][]completer.Record
	if hostsWithHistory == 0 && completerPrefsAreDefault(prefs) {
		// The server has nothing at all: import an older install's local
		// directory once, if this machine carries one.
		if imported, localPrefs, done := s.importLocalDir(rc); done {
			seed = imported
			if localPrefs != nil {
				prefs = *localPrefs
			}
		}
	}

	if err := s.st.SetPrefs(prefs); err != nil {
		log.Printf("hufu-ssh: seed completer preferences: %v", err)
	}
	for host, list := range seed {
		s.seedRecords(host, list)
	}
	s.mu.Lock()
	s.loaded = true
	s.mu.Unlock()
	s.a.onMain(func() {
		// The panel may have been drawn before the answer landed: reseed it
		// and refresh the tabs' candidate bars.
		s.a.completerUI.loaded = false
		s.a.invalidatePage(pageCompleter)
		s.a.refreshCompleters()
		// A tab opened before the store was ready still wants its host.
		s.a.ensureOpenTabHosts()
	})
}

// fetchState reads the preferences and the list of hosts that have history
// (completer_state). ok is false when the server could not be asked (the load
// is then retried on a later frame).
func (s *serverCompleterStore) fetchState(rc *serverClient) (prefs completer.Prefs, hosts int, ok bool) {
	resp, err := rc.DoTimeout(proto.Request{Op: proto.OpCompleterState})
	if err != nil || resp.Error != nil {
		if err == nil {
			err = errors.New(resp.Error.Message)
		}
		log.Printf("hufu-ssh: read completer state: %v", err)
		return completer.Prefs{}, 0, false
	}
	var view struct {
		Prefs completer.Prefs            `json:"prefs"`
		Hosts map[string]json.RawMessage `json:"hosts"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &view); err != nil {
			log.Printf("hufu-ssh: read completer state: %v", err)
			return completer.Prefs{}, 0, false
		}
	}
	return view.Prefs, len(view.Hosts), true
}

// ensureHost puts one host's records into the cache (completer_records_get
// with {"host": …}) the first time that host is needed: a session tab opening
// on it, or the 命令补全 page looking at it. Cheap to call on every frame — a
// host is asked once, and the read runs off the main thread.
func (s *serverCompleterStore) ensureHost(host string) {
	if host == "" {
		return
	}
	s.mu.Lock()
	if s.hostsRead[host] || s.hostsReading[host] || s.closed {
		s.mu.Unlock()
		return
	}
	rc := s.a.client()
	if rc == nil {
		// No connection yet (or none at all): try again when there is one.
		s.mu.Unlock()
		return
	}
	s.hostsReading[host] = true
	s.mu.Unlock()
	go func() {
		ok := s.fetchHost(host)
		s.mu.Lock()
		delete(s.hostsReading, host)
		s.mu.Unlock()
		if ok {
			s.a.onMain(func() {
				s.a.invalidatePage(pageCompleter)
				s.a.refreshCompleters()
			})
		}
	}()
}

// fetchHost reads one host's records (completer_records_get with its host) and
// puts them into the cache. It is synchronous: ensureHost runs it on its own
// goroutine, and a test calls it directly.
func (s *serverCompleterStore) fetchHost(host string) bool {
	rc := s.a.client()
	if rc == nil {
		return false
	}
	args, err := json.Marshal(map[string]any{"host": host})
	if err != nil {
		return false
	}
	resp, err := rc.DoTimeout(proto.Request{Op: proto.OpCompleterRecordsGet, Args: args})
	if err != nil || resp.Error != nil {
		if err == nil {
			err = errors.New(resp.Error.Message)
		}
		log.Printf("hufu-ssh: read completer records for %q: %v", host, err)
		return false
	}
	var view struct {
		Hosts map[string][]completer.Record `json:"hosts"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &view); err != nil {
			log.Printf("hufu-ssh: read completer records for %q: %v", host, err)
			return false
		}
	}
	for h, list := range view.Hosts {
		s.seedRecords(h, list)
	}
	s.mu.Lock()
	s.hostsRead[host] = true
	s.mu.Unlock()
	return true
}

// seedRecords hands one host's records to the cache and remembers the host as
// read (it is not asked for again).
func (s *serverCompleterStore) seedRecords(host string, list []completer.Record) {
	for _, rec := range list {
		if rec.H == "" {
			rec.H = host
		}
		if err := s.st.Append(rec); err != nil {
			log.Printf("hufu-ssh: seed completer record: %v", err)
			break
		}
	}
	s.mu.Lock()
	if s.hostsRead == nil {
		s.hostsRead = map[string]bool{}
	}
	s.hostsRead[host] = true
	s.mu.Unlock()
}

// ensureCompleterHost asks the server for one host's completion records the
// first time that host is needed. A store pinned by a test (a plain
// FileStore) keeps its own records and is left alone.
func (a *App) ensureCompleterHost(host string) {
	if host == "" {
		return
	}
	if s, ok := a.complete.(*serverCompleterStore); ok && s != nil {
		s.ensureHost(host)
	}
}

// ensureOpenTabHosts asks for the records of every session tab's host, so a
// tab opened before the store was ready catches up. Main thread only.
func (a *App) ensureOpenTabHosts() {
	for _, tb := range a.tabs {
		if tb != nil {
			a.ensureCompleterHost(completerHostKey(tb))
		}
	}
}

// completerPrefsAreDefault reports whether a preference document says nothing
// yet: what the store answers when nobody ever changed anything.
func completerPrefsAreDefault(p completer.Prefs) bool {
	return !p.Paused && p.Sanitize && p.RetentionDays == 90 && p.MaxRowsPerHost == 100000 &&
		len(p.Abbr) == 0 && len(p.Pinned) == 0 && len(p.Hidden) == 0
}

// importLocalDir imports the pre-mux ~/.hufu-ssh/complete once: its records
// through completer_record_add and its preferences (when they differ from the
// server's defaults) through completer_import. Only a directory that holds
// something is imported, and only a successful import renames it to
// complete.imported — a device without admin leaves both untouched.
func (s *serverCompleterStore) importLocalDir(rc *serverClient) (records map[string][]completer.Record, prefs *completer.Prefs, imported bool) {
	if s.local == "" {
		return nil, nil, false
	}
	if _, err := os.Stat(s.local); err != nil {
		return nil, nil, false
	}
	local, err := completer.Open(s.local)
	if err != nil {
		return nil, nil, false
	}
	localPrefs := local.Prefs()
	recs := readLocalCompleterRecords(s.local)
	if len(recs) == 0 && completerPrefsAreDefault(localPrefs) {
		return nil, nil, false
	}
	var all []completer.Record
	for _, list := range recs {
		all = append(all, list...)
	}
	if len(all) > 0 {
		if err := s.addRecordsOn(rc, all); err != nil {
			log.Printf("hufu-ssh: import the local completer history: %v", err)
			return nil, nil, false
		}
	}
	if !completerPrefsAreDefault(localPrefs) {
		args, err := json.Marshal(map[string]any{"prefs": localPrefs})
		if err != nil {
			return nil, nil, false
		}
		resp, err := rc.DoTimeout(proto.Request{Op: proto.OpCompleterImport, Args: args})
		if err != nil || resp.Error != nil {
			if err == nil {
				err = errors.New(resp.Error.Message)
			}
			log.Printf("hufu-ssh: import the local completer preferences: %v", err)
			return nil, nil, false
		}
		prefs = &localPrefs
	}
	// Leave a marker: the directory is renamed so the import happens once.
	if err := os.Rename(s.local, s.local+".imported"); err != nil {
		log.Printf("hufu-ssh: mark the imported completer directory: %v", err)
	} else {
		imported = true
	}
	if recs == nil {
		recs = map[string][]completer.Record{}
	}
	return recs, prefs, true
}

// readLocalCompleterRecords reads a pre-mux store directory's history files
// (history/<hash>.jsonl) into records grouped by their host. A torn tail stops
// the readable part of a file, the same reading the store itself does.
func readLocalCompleterRecords(dir string) map[string][]completer.Record {
	out := map[string][]completer.Record{}
	entries, err := os.ReadDir(filepath.Join(dir, "history"))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, "history", e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var rec completer.Record
			if json.Unmarshal(line, &rec) != nil {
				break
			}
			if rec.Text == "" || rec.H == "" {
				continue
			}
			out[rec.H] = append(out[rec.H], rec)
		}
		_ = f.Close()
	}
	return out
}

// maybeLoadCompleter starts the one-time read of the completer store from the
// server when a store exists and its history has not been read yet (the first
// frame after the connection is up). The frame calls it (app.go snapshot): a
// headless window is left alone.
func (a *App) maybeLoadCompleter() {
	if a.window() == nil {
		return
	}
	s, ok := a.complete.(*serverCompleterStore)
	if !ok || s == nil {
		return
	}
	s.mu.Lock()
	loaded := s.loaded
	need := !s.loaded && !s.loading
	s.mu.Unlock()
	if need {
		go s.load()
		return
	}
	if loaded {
		// The connection may just have come up: a tab opened before then (or
		// while the vault was locked) still wants its own host's records.
		a.ensureOpenTabHosts()
	}
}

// refreshCompleters recomputes every open tab's candidates: the history that
// just landed on the cache should be offered without another keystroke.
func (a *App) refreshCompleters() {
	for _, tb := range a.tabs {
		if tb != nil && tb.completer != nil {
			tb.completer.Refresh()
		}
	}
}
