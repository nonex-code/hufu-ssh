package daemon

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Structured log levels. The daemon writes key=value records so an operator
// can grep or stream them without parsing prose:
//
//	level=info module=daemon req=8f3a1c2d9e0b msg="request" op="exec" ...
const (
	logDebug = "debug"
	logInfo  = "info"
	logWarn  = "warn"
	logError = "error"
)

// logEvent writes one structured line. msg is quoted so spaces stay readable;
// every key/value pair is appended as key="value". A request id, when present,
// lets one model turn or CLI call be followed across log lines.
func logEvent(lg *log.Logger, level, module, requestID, msg string, kv ...any) {
	if lg == nil || !logEnabled(level) {
		return
	}
	var b strings.Builder
	b.WriteString("level=")
	b.WriteString(level)
	b.WriteString(" module=")
	if module == "" {
		module = "daemon"
	}
	b.WriteString(quoteField(module))
	if requestID != "" {
		b.WriteString(" req=")
		b.WriteString(quoteField(requestID))
	}
	b.WriteString(" msg=")
	b.WriteString(strconv.Quote(msg))
	for i := 0; i+1 < len(kv); i += 2 {
		key := logKey(fmt.Sprint(kv[i]))
		if key == "" {
			continue
		}
		b.WriteString(" ")
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(strconv.Quote(fmt.Sprint(kv[i+1])))
	}
	lg.Print(b.String())
}

// serverLogEvent is logEvent with the server's secret scrubber applied to every
// value. A command, path or remote error must never reach the log verbatim.
func (s *Server) serverLogEvent(level, module, requestID, msg string, kv ...any) {
	if s == nil || s.log == nil {
		return
	}
	clean := make([]any, len(kv))
	copy(clean, kv)
	for i := 1; i < len(clean); i += 2 {
		clean[i] = s.redact(fmt.Sprint(clean[i]))
	}
	logEvent(s.log, level, module, requestID, s.redact(msg), clean...)
}

func logKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func quoteField(s string) string {
	if s == "" {
		return `""`
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return r == ' ' || r == '=' || r == '"' || r == '\t' || r == '\n'
	}) < 0 {
		return s
	}
	return strconv.Quote(s)
}

type requestIDContextKey struct{}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDContextKey{}, id)
}

func requestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDContextKey{}).(string)
	return id
}

// --- log level (W7-B) ---

// logLevelRank orders the four levels. HUFU_LOG_LEVEL sets the floor: a line
// below it is dropped before it reaches the logger, so an operator can quieten
// a busy server without rebuilding it.
var logLevelRank = map[string]int{logDebug: 0, logInfo: 1, logWarn: 2, logError: 3}

// logFloor is the minimum level that is written. The variable is read on each
// call rather than once at start-up so a test can change it without a restart.
// An unset or unrecognised value means info.
func logFloor() int {
	if r, ok := logLevelRank[strings.ToLower(strings.TrimSpace(os.Getenv("HUFU_LOG_LEVEL")))]; ok {
		return r
	}
	return logLevelRank[logInfo]
}

// logLevelName is the normalised name of the floor in force (debug, info, warn
// or error), for the doctor report.
func logLevelName() string {
	switch logFloor() {
	case logLevelRank[logDebug]:
		return logDebug
	case logLevelRank[logWarn]:
		return logWarn
	case logLevelRank[logError]:
		return logError
	default:
		return logInfo
	}
}

// logEnabled reports whether a line at this level passes the floor. A level
// the daemon does not know is treated as info, which is what it has always
// meant.
func logEnabled(level string) bool {
	rank, ok := logLevelRank[level]
	if !ok {
		rank = logLevelRank[logInfo]
	}
	return rank >= logFloor()
}

// LogSettings reports the operator log settings in force, as the daemon will
// apply them: the level floor from HUFU_LOG_LEVEL and the rotation from
// HUFU_LOG_MAX_BYTES / HUFU_LOG_ROTATE_HOURS / HUFU_LOG_RETENTION_DAYS.
// Doctor prints these so the number an operator sees is the number in force.
func LogSettings() (level string, maxBytes int64, rotateHours, retentionDays int) {
	rot := logRotation()
	return logLevelName(), rot.maxBytes, int(rot.period / time.Hour), int(rot.retention / (24 * time.Hour))
}

// --- rotation shared by the audit trail and the log file (W7-B) ---

// fileRotation is the policy the daemon's own append-only files share: the
// audit trail and the operator log file are both capped the same way, so a
// server that runs for months cannot fill the disk with either.
type fileRotation struct {
	maxBytes  int64
	period    time.Duration
	retention time.Duration
}

// auditPolicy is the rotation policy of the audit trail, from the
// HUFU_AUDIT_* knobs. It is used both when the trail is opened and when the
// doctor reports the numbers in force.
func auditPolicy() fileRotation {
	return fileRotation{
		maxBytes:  envInt64("HUFU_AUDIT_MAX_BYTES", defaultAuditMaxBytes),
		period:    envDuration("HUFU_AUDIT_ROTATE_HOURS", defaultAuditRotate, time.Hour),
		retention: envDuration("HUFU_AUDIT_RETENTION_DAYS", defaultAuditRetention, 24*time.Hour),
	}
}

// AuditRotation reports the audit trail's rotation and retention in force:
// HUFU_AUDIT_ROTATE_HOURS and HUFU_AUDIT_RETENTION_DAYS with their defaults.
func AuditRotation() (rotateHours, retentionDays int) {
	rot := auditPolicy()
	return int(rot.period / time.Hour), int(rot.retention / (24 * time.Hour))
}

// logRotation is the rotation policy of the operator log file, from the
// HUFU_LOG_* knobs. Its shape matches the audit trail's on purpose: one set of
// rules, one place to reason about them.
func logRotation() fileRotation {
	return fileRotation{
		maxBytes:  envInt64("HUFU_LOG_MAX_BYTES", defaultLogMaxBytes),
		period:    envDuration("HUFU_LOG_ROTATE_HOURS", defaultLogRotate, time.Hour),
		retention: envDuration("HUFU_LOG_RETENTION_DAYS", defaultAuditRetention, 24*time.Hour),
	}
}

// rotateIfNeeded renames path aside when the next write of incoming bytes
// would cross the byte cap, or when the rotation period has turned over since
// the active file was opened. openedAt is the in-memory start time of the
// active file (zero when unknown: the file's mtime is then a lower bound). It
// returns the openedAt to remember and whether a rotation happened.
//
// The caller holds whatever lock protects the file. A missing or empty file is
// not an error: there is nothing to rotate yet.
func rotateIfNeeded(path string, rot fileRotation, openedAt, now time.Time, incoming int64) (time.Time, bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return openedAt, false, nil
		}
		return openedAt, false, err
	}
	if fi.Size() == 0 {
		return openedAt, false, nil
	}
	if openedAt.IsZero() {
		// A daemon restarted with an existing file has no in-memory start
		// time; the last write is a safe lower bound for the file's age.
		openedAt = fi.ModTime()
	}
	bySize := rot.maxBytes > 0 && fi.Size()+incoming > rot.maxBytes
	// Compare calendar periods instead of elapsed time. An on-demand agent
	// exits when idle, so the next process only has the file's mtime as a
	// lower bound. Elapsed 24h would let a restart just before midnight push
	// the next rotation a whole day out; truncating both times to the rotation
	// period rotates at the day boundary regardless.
	byAge := rot.period > 0 && !openedAt.IsZero() &&
		!now.UTC().Truncate(rot.period).Equal(openedAt.UTC().Truncate(rot.period))
	if !bySize && !byAge {
		return openedAt, false, nil
	}
	stamp := now.UTC().Format("20060102T150405.000000000")
	if err := os.Rename(path, path+"."+stamp); err != nil {
		return openedAt, false, err
	}
	return now, true, nil
}

// pruneArchives deletes the path.<stamp> files older than retention.
func pruneArchives(path string, retention time.Duration, now time.Time) {
	if retention <= 0 {
		return
	}
	cutoff := now.Add(-retention)
	dir := filepath.Dir(path)
	base := filepath.Base(path) + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasPrefix(de.Name(), base) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, de.Name()))
		}
	}
}

// --- the operator log file (W7-B) ---

// Defaults for the operator log file. HUFU_LOG_MAX_BYTES,
// HUFU_LOG_ROTATE_HOURS and HUFU_LOG_RETENTION_DAYS move them, the same way
// the audit trail is capped.
const (
	defaultLogMaxBytes = 16 << 20 // 16 MiB per active file
	defaultLogRotate   = 24 * time.Hour
)

// logSink is the operator log file named by HUFU_LOG_FILE. It writes through
// the same rotation the audit trail uses (fileRotation), so a server that runs
// for months cannot fill the disk with its own output.
//
// The file is opened per write and closed again, exactly like the audit trail:
// on Windows a file cannot be renamed while a handle is open, so holding one
// open across the rotation would disable it there. One log line per request
// costs nothing to open.
type logSink struct {
	mu       sync.Mutex
	path     string
	rot      fileRotation
	openedAt time.Time
	now      func() time.Time
	// first is true until the first write, so the archives are pruned once at
	// start-up and then only when the file is rotated.
	first bool
}

// newLogSink creates the directory 0700 and the file 0600, so a bad path is
// reported when the server starts and not on the first log line.
func newLogSink(path string) (*logSink, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return &logSink{path: path, rot: logRotation(), now: time.Now, first: true}, nil
}

// Write appends p to the log file, rotating it first when the write would
// cross the cap or the rotation period has turned over.
func (s *logSink) Write(p []byte) (int, error) {
	if s == nil {
		return len(p), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	next, rotated, err := rotateIfNeeded(s.path, s.rot, s.openedAt, now, int64(len(p)))
	if err != nil {
		// A rename that failed must not lose the line: keep appending to the
		// file we have and try again on the next write.
		rotated = false
	} else {
		s.openedAt = next
	}
	if rotated || s.first {
		pruneArchives(s.path, s.rot.retention, now)
		s.first = false
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Write(p)
}

// Close exists so the sink satisfies io.Closer: there is no handle to release,
// because every Write opens and closes the file itself.
func (s *logSink) Close() error { return nil }
