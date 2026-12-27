package completer

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// defaultRetentionDays keeps three months of history: long enough for the
	// quarterly command to still complete.
	defaultRetentionDays = 90
	// defaultMaxRowsPerHost caps one host's history file.
	defaultMaxRowsPerHost = 100000
	// maxLineBytes bounds one JSONL line read back; a line longer than this is
	// treated as a torn one rather than buffered without limit.
	maxLineBytes = 1 << 20
	// compactGoneRatio rewrites a file once at least this share of its rows is
	// gone (expired or deleted), so an appendix-only file does not grow forever.
	compactGoneRatio = 0.3
)

// Prefs is complete/prefs.json: the user's choices for the completer, one file
// for every host. It deliberately does not reuse gui.json: that file's schema
// is windowState (internal/gui/geometry.go), and adding fields there would tie
// two unrelated features together.
type Prefs struct {
	// Paused stops recording: nothing is appended while it is set.
	Paused bool `json:"paused"`
	// Sanitize masks credential shapes (not the vault's literal secrets, which
	// are always masked).
	Sanitize bool `json:"sanitize"`
	// RetentionDays and MaxRowsPerHost are the retention policy (plan §4.4).
	RetentionDays  int `json:"retentionDays"`
	MaxRowsPerHost int `json:"maxRowsPerHost"`
	// Abbr is the abbreviation table, typed key -> expanded text.
	Abbr []Abbr `json:"abbr"`
	// Pinned sorts first in the candidate bar; Hidden never shows. Entries for
	// a host that no longer exists are left alone (harmless orphans).
	Pinned []string `json:"pinned"`
	Hidden []string `json:"hidden"`
}

// Abbr is one abbreviation: K typed at a token boundary, V expanded.
type Abbr struct {
	K string `json:"k"`
	V string `json:"v"`
}

func defaultPrefs() Prefs {
	return Prefs{
		Sanitize:       true,
		RetentionDays:  defaultRetentionDays,
		MaxRowsPerHost: defaultMaxRowsPerHost,
		Abbr:           []Abbr{},
		Pinned:         []string{},
		Hidden:         []string{},
	}
}

// normalized fills in what a hand-edited or older file left out.
func (p Prefs) normalized() Prefs {
	if p.RetentionDays <= 0 {
		p.RetentionDays = defaultRetentionDays
	}
	if p.MaxRowsPerHost <= 0 {
		p.MaxRowsPerHost = defaultMaxRowsPerHost
	}
	if p.Abbr == nil {
		p.Abbr = []Abbr{}
	}
	if p.Pinned == nil {
		p.Pinned = []string{}
	}
	if p.Hidden == nil {
		p.Hidden = []string{}
	}
	return p
}

// FileStore is the history store: <dir>/prefs.json and one JSONL file per host
// under <dir>/history/. It is safe for concurrent use; one store serves every
// tab.
type FileStore struct {
	mu    sync.Mutex
	dir   string
	prefs Prefs
	hosts map[string]*hostIndex
	// shell is the remote shell's own history as read once per host
	// (Completer.LoadShellHistory): suggestions only, never written down and
	// never counted as a record of this store. Process memory, not a file.
	shell map[string]*shellHistory
	now   func() time.Time
}

// shellHistory is one host's copy of the shell's own history file(s).
type shellHistory struct {
	lines  []shellLine
	loaded bool
}

// shellLine is one command line of the shell's history with what the two
// suggestion paths need: its aggregation key (empty when it does not
// aggregate) and how often the file carried it.
type shellLine struct {
	text string
	k    string
	uses int
}

// hostIndex is one host's in-memory view of its history file.
type hostIndex struct {
	host string
	path string
	recs []Record
	byID map[string]int
	// gone counts rows that are no longer in recs (expired at load, deleted
	// since) so compaction can compare it with len(recs).
	gone int
	// torn is set when the file ended in a half-written line: the next append
	// rewrites the file instead of writing after garbage.
	torn bool
	file *os.File
}

// Open reads a store directory. A directory that does not exist yet is an
// empty store — and stays uncreated until a line is recorded, which is what
// "zero preset" means for a fresh install.
func Open(dir string) (*FileStore, error) {
	s := &FileStore{
		dir:   dir,
		prefs: defaultPrefs(),
		hosts: map[string]*hostIndex{},
		shell: map[string]*shellHistory{},
		now:   time.Now,
	}
	data, err := os.ReadFile(filepath.Join(dir, "prefs.json"))
	switch {
	case err == nil:
		p := defaultPrefs()
		if err := json.Unmarshal(data, &p); err != nil {
			// A corrupt prefs file falls back to the defaults rather than
			// blocking completion altogether.
			s.prefs = defaultPrefs()
		} else {
			s.prefs = p.normalized()
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	return s, nil
}

// Dir is the directory the store reads and writes.
func (s *FileStore) Dir() string { return s.dir }

// historyPath is where one host's history lives. The alias is hashed because
// an alias is free text (it may hold a slash) and must not shape a path.
func (s *FileStore) historyPath(host string) string {
	sum := sha256.Sum256([]byte(host))
	return filepath.Join(s.dir, "history", hex.EncodeToString(sum[:])[:16]+".jsonl")
}

// cutoff is the oldest record the store still keeps.
func (s *FileStore) cutoffLocked() int64 {
	days := s.prefs.RetentionDays
	if days <= 0 {
		days = defaultRetentionDays
	}
	return s.now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
}

// loadLocked reads a host's file once; later calls return the index.
func (s *FileStore) loadLocked(host string) *hostIndex {
	if h, ok := s.hosts[host]; ok {
		return h
	}
	h := &hostIndex{host: host, path: s.historyPath(host), byID: map[string]int{}}
	s.hosts[host] = h
	f, err := os.Open(h.path)
	if err != nil {
		return h
	}
	defer f.Close()
	cutoff := s.cutoffLocked()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			// A torn tail — a crash mid-write, or a hand edit: stop here.
			// Everything before it is good; the file is rewritten on the next
			// append so the torn line never swallows the lines after it.
			h.torn = true
			break
		}
		if rec.Text == "" {
			continue
		}
		if rec.T != 0 && rec.T < cutoff {
			h.gone++
			continue
		}
		h.add(rec)
	}
	if err := sc.Err(); err != nil {
		// A line over maxLineBytes ends the readable part the same way a torn
		// one does.
		h.torn = true
	}
	return h
}

// add puts one record in the index, ignoring a repeated id.
func (h *hostIndex) add(rec Record) {
	if rec.ID != "" {
		if _, dup := h.byID[rec.ID]; dup {
			return
		}
		h.byID[rec.ID] = len(h.recs)
	}
	h.recs = append(h.recs, rec)
}

// reindex rebuilds the id map after records were removed.
func (h *hostIndex) reindex() {
	h.byID = make(map[string]int, len(h.recs))
	for i, rec := range h.recs {
		if rec.ID != "" {
			h.byID[rec.ID] = i
		}
	}
}

// Append records one command line. While prefs.Paused is set nothing is
// written: the file (and its size, and its mtime) stays exactly as it was.
//
// The line is written straight to the file (no user-space buffer), but it is
// not fsynced per line: plan §2.7 allows batching, Flush (tab close) and Close
// (window close) sync. A hard kill of the process can therefore lose the last
// few lines of a tab still open — a crash of the machine, not of a command.
func (s *FileStore) Append(rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prefs.Paused || rec.Text == "" {
		return nil
	}
	if rec.T == 0 {
		rec.T = s.now().UnixMilli()
	}
	if rec.ID == "" {
		rec.ID = newID(rec.T)
	}
	// A second copy of the same line (same id) is not written twice.
	h := s.loadLocked(rec.H)
	if _, dup := h.byID[rec.ID]; dup {
		return nil
	}
	if h.torn {
		if err := s.compactLocked(h); err != nil {
			return err
		}
	}
	if h.file == nil {
		if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(h.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		h.file = f
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := h.file.Write(line); err != nil {
		return err
	}
	h.add(rec)
	return nil
}

// Flush syncs the files opened for appending.
func (s *FileStore) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for _, h := range s.hosts {
		if h.file != nil {
			if err := h.file.Sync(); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

// Close flushes, then compacts the hosts that need it (torn tail, too many
// rows, or enough expired/deleted rows) and closes the files. The store stays
// usable for a later Append, which simply reopens.
func (s *FileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for _, h := range s.hosts {
		if h.file != nil {
			if err := h.file.Sync(); err != nil && first == nil {
				first = err
			}
			_ = h.file.Close()
			h.file = nil
		}
		if s.needsCompactLocked(h) {
			if err := s.compactLocked(h); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

func (s *FileStore) needsCompactLocked(h *hostIndex) bool {
	if h.torn {
		return true
	}
	if max := s.prefs.MaxRowsPerHost; max > 0 && len(h.recs) > max {
		return true
	}
	return h.gone > 0 && float64(h.gone) >= compactGoneRatio*float64(len(h.recs)+h.gone)
}

// compactLocked rewrites one host's file atomically with the records kept:
// expired rows are dropped and the newest MaxRowsPerHost rows survive.
func (s *FileStore) compactLocked(h *hostIndex) error {
	cutoff := s.cutoffLocked()
	keep := make([]Record, 0, len(h.recs))
	for _, rec := range h.recs {
		if rec.T != 0 && rec.T < cutoff {
			continue
		}
		keep = append(keep, rec)
	}
	if max := s.prefs.MaxRowsPerHost; max > 0 && len(keep) > max {
		keep = keep[len(keep)-max:]
	}
	var buf bytes.Buffer
	for _, rec := range keep {
		line, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(h.path, buf.Bytes()); err != nil {
		return err
	}
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
	h.recs = keep
	h.gone = 0
	h.torn = false
	h.reindex()
	return nil
}

// writeFileAtomic replaces path with data: write a temp file beside it, sync,
// then rename (the same shape as internal/gui/aisessions.go writeJSON).
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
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
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Delete removes one record from the index and marks the file for compaction.
func (s *FileStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.hosts {
		i, ok := h.byID[id]
		if !ok {
			continue
		}
		h.recs = append(h.recs[:i], h.recs[i+1:]...)
		h.reindex()
		h.gone++
		return nil
	}
	return nil
}

// ClearHost replaces one host's history with an empty file.
func (s *FileStore) ClearHost(host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.loadLocked(host)
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
	h.recs = nil
	h.gone = 0
	h.torn = false
	h.reindex()
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(h.path, nil)
}

// SetShellHistory replaces one host's copy of the remote shell's own history
// (Completer.LoadShellHistory). It suggests only: nothing is written to the
// user's history file, nothing counts in TopKeys, and the lines never leave
// this process. A line the file carries more than once is kept once with its
// count, which the ranking uses up to maxShellHistoryUses.
func (s *FileStore) SetShellHistory(host string, lines []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := &shellHistory{loaded: true}
	at := make(map[string]int, len(lines))
	for _, raw := range lines {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		if i, ok := at[text]; ok {
			h.lines[i].uses++
			continue
		}
		at[text] = len(h.lines)
		h.lines = append(h.lines, shellLine{text: text, k: normKey(text, nil), uses: 1})
	}
	if len(h.lines) > maxShellHistoryLines {
		h.lines = h.lines[len(h.lines)-maxShellHistoryLines:]
	}
	s.shell[host] = h
}

// ShellHistoryLoaded reports whether this host's shell history was read
// already (possibly empty): the shell is asked once per session, not on
// every tab for the same host.
func (s *FileStore) ShellHistoryLoaded(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.shell[host]
	return h != nil && h.loaded
}

// Prefs returns a copy of the preferences.
func (s *FileStore) Prefs() Prefs {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.prefs
	p.Abbr = append([]Abbr(nil), s.prefs.Abbr...)
	p.Pinned = append([]string(nil), s.prefs.Pinned...)
	p.Hidden = append([]string(nil), s.prefs.Hidden...)
	return p
}

// SetPrefs stores the preferences in prefs.json (atomic write, 0600).
func (s *FileStore) SetPrefs(p Prefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prefs = p.normalized()
	return s.savePrefsLocked()
}

// SetPaused flips the recording switch.
func (s *FileStore) SetPaused(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prefs.Paused = paused
	return s.savePrefsLocked()
}

// Abbr is the abbreviation table.
func (s *FileStore) Abbr() []Abbr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Abbr(nil), s.prefs.Abbr...)
}

// SetAbbr replaces the abbreviation table.
func (s *FileStore) SetAbbr(list []Abbr) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean := make([]Abbr, 0, len(list))
	for _, a := range list {
		a.K = strings.TrimSpace(a.K)
		if a.K == "" || a.V == "" {
			continue
		}
		clean = append(clean, a)
	}
	s.prefs.Abbr = clean
	return s.savePrefsLocked()
}

func (s *FileStore) savePrefsLocked() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.prefs, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.dir, "prefs.json"), data)
}

// newID builds a short, time-ordered id: the millisecond clock in base36 plus
// a counter so two records in the same millisecond still differ.
var idSeq atomic.Uint64

func newID(ms int64) string {
	seq := idSeq.Add(1)
	return fmt.Sprintf("%s-%04x", strconv.FormatInt(ms, 36), seq&0xffff)
}

// hiddenSet and pinnedSet are the two preference lists as sets.
func (s *FileStore) hiddenSetLocked() map[string]bool { return setOf(s.prefs.Hidden) }
func (s *FileStore) pinnedSetLocked() map[string]bool { return setOf(s.prefs.Pinned) }

func setOf(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, v := range list {
		if v != "" {
			out[strings.ToLower(v)] = true
		}
	}
	return out
}

// sortCandidates orders by score (pinned first), then uses, then text.
func sortCandidates(scored []scoredCandidate) []Candidate {
	sort.SliceStable(scored, func(i, j int) bool {
		a, b := scored[i], scored[j]
		if a.pinned != b.pinned {
			return a.pinned
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if a.cand.Uses != b.cand.Uses {
			return a.cand.Uses > b.cand.Uses
		}
		return a.cand.Text < b.cand.Text
	})
	out := make([]Candidate, 0, len(scored))
	for _, sc := range scored {
		out = append(out, sc.cand)
	}
	return out
}
