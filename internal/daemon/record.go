package daemon

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

// Session recording is off unless the operator asks for it. The casts are
// asciinema v2 files, so `asciinema play file.cast` works without hufu-ssh in
// the loop.
const (
	defaultRecordRetention = 7 * 24 * time.Hour
	defaultRecordDisk      = 200 << 20 // all .cast files together
	defaultRecordMaxFile   = 16 << 20  // one session
)

type recordConfig struct {
	enabled   bool
	dir       string
	retention time.Duration
	disk      int64
	maxFile   int64
}

func recordingConfig() recordConfig {
	cfg := recordConfig{
		enabled:   envBool("HUFU_SESSION_RECORD", false),
		retention: envDuration("HUFU_RECORD_RETENTION_DAYS", defaultRecordRetention, 24*time.Hour),
		disk:      envInt64("HUFU_RECORD_DISK_BYTES", defaultRecordDisk),
		maxFile:   envInt64("HUFU_RECORD_MAX_BYTES", defaultRecordMaxFile),
	}
	cfg.dir = strings.TrimSpace(os.Getenv("HUFU_RECORD_DIR"))
	if cfg.dir == "" {
		if dir, err := appdir.Dir(); err == nil {
			cfg.dir = filepath.Join(dir, "recordings")
		}
	}
	return cfg
}

// castRedactHold is how much output is held back before it is written. A
// secret can be split across two PTY reads, so a chunk is never redacted on
// its own; the recorder keeps the tail in memory until a boundary that does
// not cut a secret is found.
const castRedactHold = 64

// castRecorder appends one asciinema v2 recording. It writes output only: a
// password typed into the shell is not part of the cast, and every output
// chunk is scrubbed with the same secret list as the audit trail.
type castRecorder struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	start   time.Time
	max     int64
	written int64
	trunc   bool
	redact  func(string) string
	hold    int
	pending string
	closed  bool
}

func newCastRecorder(cols, rows int, redact func(string) string) (*castRecorder, error) {
	cfg := recordingConfig()
	if !cfg.enabled || cfg.dir == "" {
		return nil, nil
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	if err := os.MkdirAll(cfg.dir, 0o700); err != nil {
		return nil, err
	}
	now := time.Now()
	pruneRecordings(cfg.dir, now.Add(-cfg.retention), cfg.disk)

	name := fmt.Sprintf("session-%s-%s.cast", now.UTC().Format("20060102T150405"), newID()[:8])
	path := filepath.Join(cfg.dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	rec := &castRecorder{path: path, f: f, start: now, max: cfg.maxFile, redact: redact, hold: castRedactHold}
	header := struct {
		Version   int               `json:"version"`
		Width     int               `json:"width"`
		Height    int               `json:"height"`
		Timestamp int64             `json:"timestamp"`
		Env       map[string]string `json:"env,omitempty"`
	}{
		Version:   2,
		Width:     cols,
		Height:    rows,
		Timestamp: now.Unix(),
		Env:       map[string]string{"TERM": "xterm-256color", "SHELL": "/bin/sh"},
	}
	if err := rec.line(header); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return rec, nil
}

// output records one chunk read from the remote side.
func (r *castRecorder) output(p []byte) {
	if r == nil || len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.trunc {
		return
	}
	text := r.pending + string(p)
	head, rest := splitRedacted(text, r.redact, r.hold)
	r.pending = rest
	if head != "" {
		r.writeLocked(head)
	}
}

// splitRedacted returns the largest prefix that is safe to write and the tail
// to keep for the next chunk. A secret split across the boundary would make
// redact(prefix)+redact(tail) differ from redact(whole); the loop walks back
// until the boundary is outside every secret. The emitted prefix is already
// redacted, so a masked secret is never written in the clear.
func splitRedacted(text string, redact func(string) string, hold int) (string, string) {
	if hold <= 0 {
		hold = castRedactHold
	}
	if len(text) <= hold {
		return "", text
	}
	if redact == nil {
		cut := len(text) - hold
		return text[:cut], text[cut:]
	}
	whole := redact(text)
	for cut := len(text) - hold; cut > 0; cut-- {
		prefix := redact(text[:cut])
		if prefix+redact(text[cut:]) == whole {
			return prefix, text[cut:]
		}
	}
	return "", text
}

// flush writes whatever is left when the session ends.
func (r *castRecorder) flushLocked() {
	if r.pending == "" {
		return
	}
	text := r.pending
	r.pending = ""
	if r.redact != nil {
		text = r.redact(text)
	}
	r.writeLocked(text)
}

func (r *castRecorder) writeLocked(text string) {
	if r.closed || r.trunc || text == "" {
		return
	}
	line, err := castEvent(r.start, "o", text)
	if err != nil {
		return
	}
	marker, _ := castEvent(r.start, "o", "\n[recording truncated: disk limit]\n")
	// Keep room for the marker: a cast that silently stops mid-session is
	// worse than one that says why it ended.
	if r.max > 0 && r.written+int64(len(line))+int64(len(marker)) > r.max {
		r.trunc = true
		if r.written+int64(len(marker)) <= r.max {
			_, _ = r.f.Write(marker)
			r.written += int64(len(marker))
		}
		return
	}
	if _, err := r.f.Write(line); err == nil {
		r.written += int64(len(line))
	}
}

func (r *castRecorder) line(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	n, err := r.f.Write(b)
	r.written += int64(n)
	return err
}

func (r *castRecorder) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.flushLocked()
	r.closed = true
	_ = r.f.Close()
}

func castEvent(start time.Time, kind, text string) ([]byte, error) {
	line, err := json.Marshal([]any{time.Since(start).Seconds(), kind, text})
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

// pruneRecordings enforces the retention age and the total disk budget. It is
// called once per new recording, so a long-lived window does not grow without
// bound.
func pruneRecordings(dir string, cutoff time.Time, maxBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		mod  time.Time
		size int64
	}
	var files []file
	var total int64
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".cast") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		if !info.ModTime().After(cutoff) {
			_ = os.Remove(filepath.Join(dir, de.Name()))
			continue
		}
		files = append(files, file{filepath.Join(dir, de.Name()), info.ModTime(), info.Size()})
		total += info.Size()
	}
	if maxBytes <= 0 || total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}

// ReplayCommand finds asciinema for the CLI replay subcommand. The cast
// format is compatible by construction, so hufu-ssh never ships a player.
func ReplayCommand(path string) (string, []string, error) {
	return replayCommand(exec.LookPath, path)
}

// replayCommand finds asciinema for the replay subcommand. The format is
// compatible by construction, so hufu-ssh never ships a player of its own.
func replayCommand(lookPath func(string) (string, error), path string) (string, []string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil, fmt.Errorf("recording path is required")
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	exe, err := lookPath("asciinema")
	if err != nil {
		return "", nil, fmt.Errorf("asciinema is not installed: install it, then run `asciinema play %s`", path)
	}
	return exe, []string{"play", path}, nil
}

// logRecordingFailure keeps a broken recording directory from stopping the
// shell. The session matters more than the cast.
func logRecordingFailure(lg *log.Logger, err error) {
	if err == nil {
		return
	}
	logEvent(lg, logWarn, "record", "", "session recording disabled", "err", err)
}
