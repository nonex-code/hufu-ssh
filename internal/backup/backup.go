// Package backup archives and restores one server data directory: the layout
// `hufu-ssh serve` keeps under ~/.hufu-ssh (design #130, #186, #146, #194).
//
// A backup carries the server's identity and device ledger (server.json), the
// vault **as ciphertext** — so taking or moving a backup never needs the
// master passphrase — the audit trail and its rotated archives, the job and
// schedule metadata (jobs.json, schedules.json), the policy packs and user
// runbooks, the checkup status, the scheduler jobs and runs, the AI
// transcripts, the facts cache and the monitor store. It never carries
// server-state.json: it is disposable runtime state (last-seen times, unlock
// throttles) and restoring it would resurrect stale locks.
//
// Restore is deliberately strict: every file's sha256 is checked against the
// manifest before a byte lands, a schema newer than this build is refused, a
// non-empty target needs an explicit --force, a directory a server is using is
// refused outright, and the extracted tree is rebuilt with 0700 directories and
// 0600 files regardless of the modes the archive happened to record.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SchemaVersion is the manifest layout this build reads and writes.
const SchemaVersion = 1

// Names inside the data directory that the archive knows about.
const (
	ManifestName  = "MANIFEST.json"
	stateFileName = "server-state.json"
	vaultName     = "vault"
	auditLogName  = "audit.log"
	opsStatusName = "ops-status.json"
	// jobsFileName and schedulesFileName are the daemon's own job and schedule
	// metadata: they sit at the top of the data directory, beside vault and
	// server.json (daemon's jobStoreFileName / scheduleStoreFileName).
	jobsFileName      = "jobs.json"
	schedulesFileName = "schedules.json"
	policiesDir       = "policies"
	runbooksDir       = "runbooks"
	aiSessionsDir     = "ai-sessions"
	factsDir          = "facts"
	monitorDir        = "monitor"
	schedulerDir      = "scheduler"
	schedulerJobsName = "scheduler/jobs.json"
	schedulerRunsDir  = "scheduler/runs"
	// ServerKeyName is the server's long-term TLS private key (servconf names
	// it). It never travels in a backup: the archive is not encrypted.
	ServerKeyName = "server.key"
	// LockName is the single-instance lock a server keeps while it runs.
	LockName = "agent.lock"
	// SocketName is the local endpoint socket when one is placed in this
	// directory (the default lives in the runtime directory instead).
	SocketName = "agent.sock"
)

// maxArchiveBytes bounds one archive read into memory during a restore.
const maxArchiveBytes = 2 << 30

// Options select what a backup carries and where it goes.
type Options struct {
	// DataDir is the server's data directory (the one holding vault).
	DataDir string
	// Out is the archive to write.
	Out string
	// NoAISessions leaves the ai-sessions/ transcripts out of the archive.
	NoAISessions bool
	// NoFacts leaves the facts/ cache out of the archive.
	NoFacts bool
	// MonitorDays keeps monitor files dated within this many days; 0 keeps
	// them all. Negative is an error.
	MonitorDays int
	// Version is the build's version string, recorded in the manifest.
	Version string
	// Now is the clock; zero means time.Now. It exists for tests.
	Now time.Time
}

// FileEntry is one archived file in the manifest.
type FileEntry struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Manifest is the archive's index: written first, checked first on restore.
type Manifest struct {
	Schema        int    `json:"schema"`
	ServerID      string `json:"server_id,omitempty"`
	CreatedAt     string `json:"created_at"`
	ServerVersion string `json:"server_version"`
	MonitorDays   int    `json:"monitor_days"`
	AISessions    int    `json:"ai_sessions"`
	// Omitted names the directories left out on purpose (ai-sessions, facts).
	Omitted []string `json:"omitted,omitempty"`
	// Excluded names the files never carried: server-state.json is disposable
	// runtime state and restoring it would resurrect stale locks.
	// NotCarried names the files deliberately left out of the archive that a
	// server needs to run: server.key, the long-term TLS private key. A backup
	// is not encrypted, so the key every client has pinned does not travel in
	// it; a server restored from a backup generates a new key and the clients
	// that pinned the old one have to pair again.
	NotCarried []string    `json:"not_carried,omitempty"`
	Excluded   []string    `json:"excluded"`
	Files      []FileEntry `json:"files"`
}

// ErrTargetNotEmpty is returned when the restore target already holds files
// and --force was not given.
var ErrTargetNotEmpty = errors.New("restore target is not empty (use --force to overwrite)")

// ErrInUse is returned when the restore target looks like a data directory a
// server is running from right now.
var ErrInUse = errors.New("restore target is in use by a running server (stop it first)")

// InUse reports whether dir holds the markers of a server that is up: the
// single-instance lock or an endpoint socket inside the directory itself.
//
// The default endpoint lives in the runtime directory, not in the data
// directory, so on a stock install this check is false even while a server
// runs: the CLI also probes the endpoint (see cmdServerRestore) and refuses a
// live server whose data directory looks like this target. A server placed
// with its endpoint inside its data directory is caught here, before anything
// is read.
func InUse(dir string) bool {
	for _, name := range []string{LockName, SocketName} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// monDayRE matches the dated files inside the monitor directory
// (raw-YYYY-MM-DD.<pid>.jsonl.gz and alerts-YYYY-MM-DD.jsonl.gz).
var monDayRE = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})`)

// keepMonitorFile decides whether one monitor file falls inside the days
// window. A file whose name carries no date (meta.json, runs.jsonl) is always
// kept: it describes the host rather than one day of samples.
func keepMonitorFile(name string, cutoff string) bool {
	if cutoff == "" {
		return true
	}
	m := monDayRE.FindStringSubmatch(name)
	if m == nil {
		return true
	}
	return m[1] >= cutoff
}

// collect lists the files to archive, as slash-separated paths relative to
// dir, plus the manifest's bookkeeping.
func collect(dir string, opts Options) (paths []string, m Manifest, err error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	if opts.MonitorDays < 0 {
		return nil, m, errors.New("--monitor-days must not be negative")
	}
	m = Manifest{
		Schema:        SchemaVersion,
		CreatedAt:     now.UTC().Format(time.RFC3339),
		ServerVersion: opts.Version,
		MonitorDays:   opts.MonitorDays,
		Excluded:      []string{stateFileName},
		NotCarried:    []string{ServerKeyName},
		Files:         []FileEntry{},
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "server.json")); err == nil {
		var s struct {
			ServerID string `json:"server_id"`
		}
		if json.Unmarshal(raw, &s) == nil {
			m.ServerID = s.ServerID
		}
	}
	seen := map[string]bool{}
	add := func(rel string) {
		rel = path.Clean(filepath.ToSlash(rel))
		if rel == "." || strings.HasPrefix(rel, "..") || path.IsAbs(rel) {
			return
		}
		if rel == ManifestName || rel == stateFileName {
			return
		}
		if seen[rel] {
			return
		}
		seen[rel] = true
		paths = append(paths, rel)
	}
	// fixed files, when present
	for _, name := range []string{"server.json", vaultName, auditLogName, opsStatusName, jobsFileName, schedulesFileName, schedulerJobsName} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.Mode().IsRegular() {
			add(name)
		}
	}
	// rotated audit archives
	if rotated, err := filepath.Glob(filepath.Join(dir, auditLogName+".*")); err == nil {
		for _, p := range rotated {
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				add(filepath.Base(p))
			}
		}
	}
	// directories walked whole
	walk := func(root string, filter func(name string) bool) (int, error) {
		full := filepath.Join(dir, root)
		if _, err := os.Stat(full); err != nil {
			return 0, nil
		}
		n := 0
		err := filepath.Walk(full, func(p string, fi os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			if fi.IsDir() || !fi.Mode().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(dir, p)
			if rerr != nil {
				return rerr
			}
			if filter != nil && !filter(fi.Name()) {
				return nil
			}
			add(rel)
			n++
			return nil
		})
		return n, err
	}
	if _, err := walk(policiesDir, nil); err != nil {
		return nil, m, err
	}
	if _, err := walk(runbooksDir, nil); err != nil {
		return nil, m, err
	}
	if _, err := walk(schedulerRunsDir, nil); err != nil {
		return nil, m, err
	}
	if !opts.NoAISessions {
		n, err := walk(aiSessionsDir, nil)
		if err != nil {
			return nil, m, err
		}
		m.AISessions = n
	} else {
		m.Omitted = append(m.Omitted, aiSessionsDir)
	}
	if !opts.NoFacts {
		if _, err := walk(factsDir, nil); err != nil {
			return nil, m, err
		}
	} else {
		m.Omitted = append(m.Omitted, factsDir)
	}
	cutoff := ""
	if opts.MonitorDays > 0 {
		cutoff = now.UTC().AddDate(0, 0, -opts.MonitorDays).Format("2006-01-02")
	}
	if _, err := walk(monitorDir, func(name string) bool { return keepMonitorFile(name, cutoff) }); err != nil {
		return nil, m, err
	}
	sort.Strings(paths)
	return paths, m, nil
}

// Create writes the backup archive described by opts and returns its manifest.
// The manifest is written first inside the archive, and every file's sha256 is
// recorded so a restore can refuse a tampered or truncated archive.
func Create(opts Options) (Manifest, error) {
	var m Manifest
	if strings.TrimSpace(opts.DataDir) == "" {
		return m, errors.New("backup: data directory is required")
	}
	if strings.TrimSpace(opts.Out) == "" {
		return m, errors.New("backup: output file is required")
	}
	if fi, err := os.Stat(opts.DataDir); err != nil || !fi.IsDir() {
		return m, fmt.Errorf("backup: data directory %s is not a directory", opts.DataDir)
	}
	paths, manifest, err := collect(opts.DataDir, opts)
	if err != nil {
		return m, err
	}
	// Hash every file first so the manifest can be the archive's first entry.
	for _, rel := range paths {
		sum, size, herr := hashFile(filepath.Join(opts.DataDir, filepath.FromSlash(rel)))
		if herr != nil {
			return m, herr
		}
		manifest.Files = append(manifest.Files, FileEntry{Path: rel, Sha256: sum, Bytes: size})
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return m, err
	}
	manifestJSON = append(manifestJSON, '\n')

	if dir := filepath.Dir(opts.Out); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return m, err
		}
	}
	f, err := os.OpenFile(opts.Out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return m, err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	writeFileEntry := func(name string, mode int64, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(data)),
			ModTime: now, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeFileEntry(ManifestName, 0o600, manifestJSON); err != nil {
		return m, err
	}
	dirs := map[string]bool{}
	for _, rel := range paths {
		for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	dirList := make([]string, 0, len(dirs))
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Strings(dirList)
	for _, d := range dirList {
		hdr := &tar.Header{Name: d + "/", Mode: 0o700, ModTime: now, Typeflag: tar.TypeDir}
		if err := tw.WriteHeader(hdr); err != nil {
			return m, err
		}
	}
	for _, rel := range paths {
		full := filepath.Join(opts.DataDir, filepath.FromSlash(rel))
		data, rerr := os.ReadFile(full)
		if rerr != nil {
			return m, rerr
		}
		if err := writeFileEntry(rel, 0o600, data); err != nil {
			return m, err
		}
	}
	if err := tw.Close(); err != nil {
		return m, err
	}
	if err := gz.Close(); err != nil {
		return m, err
	}
	if err := f.Close(); err != nil {
		return m, err
	}
	return manifest, nil
}

// hashFile returns the hex sha256 and the byte size of one file.
func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// RestoreOptions select the archive and the target directory.
type RestoreOptions struct {
	Archive string
	DataDir string
	// Force allows writing into a directory that already holds files.
	Force bool
}

// Result says what a restore put back.
type Result struct {
	Files        int
	MonitorFiles int
	AISessions   int
	Manifest     Manifest
}

// Restore unpacks opts.Archive into opts.DataDir.
//
// The order is the contract: the target must not belong to a running server
// (ErrInUse) and must be empty unless opts.Force (ErrTargetNotEmpty); the
// manifest is read and its schema checked against this build; every file's
// sha256 and size is compared with the manifest before anything is written,
// and a file the manifest does not list is refused rather than extracted; only
// then are the files written, with 0700 directories and 0600 files whatever
// modes the archive recorded. server-state.json is never restored. Restoring
// does not start a server: the vault is unlocked by the next `serve`.
func Restore(opts RestoreOptions) (Result, error) {
	var res Result
	if strings.TrimSpace(opts.Archive) == "" || strings.TrimSpace(opts.DataDir) == "" {
		return res, errors.New("restore: archive and data directory are required")
	}
	if InUse(opts.DataDir) {
		return res, ErrInUse
	}
	if fi, err := os.Stat(opts.DataDir); err == nil {
		if !fi.IsDir() {
			return res, fmt.Errorf("restore: %s is not a directory", opts.DataDir)
		}
		entries, rerr := os.ReadDir(opts.DataDir)
		if rerr != nil {
			return res, rerr
		}
		if len(entries) > 0 && !opts.Force {
			return res, ErrTargetNotEmpty
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}

	raw, err := readArchive(opts.Archive)
	if err != nil {
		return res, err
	}
	manifestRaw, ok := raw[ManifestName]
	if !ok {
		return res, errors.New("restore: archive has no MANIFEST.json")
	}
	var m Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		return res, fmt.Errorf("restore: MANIFEST.json is unreadable: %w", err)
	}
	if m.Schema > SchemaVersion {
		return res, fmt.Errorf("restore: archive schema %d is newer than this build supports (%d); upgrade hufu-ssh", m.Schema, SchemaVersion)
	}
	if m.Schema <= 0 {
		return res, fmt.Errorf("restore: MANIFEST.json has no schema (got %d)", m.Schema)
	}
	listed := make(map[string]FileEntry, len(m.Files))
	for _, fe := range m.Files {
		listed[fe.Path] = fe
	}
	for _, fe := range m.Files {
		if fe.Path == stateFileName {
			return res, errors.New("restore: archive lists server-state.json, which is never restored")
		}
		data, ok := raw[fe.Path]
		if !ok {
			return res, fmt.Errorf("restore: archive is missing %s", fe.Path)
		}
		if got := sha256Hex(data); got != fe.Sha256 || int64(len(data)) != fe.Bytes {
			return res, fmt.Errorf("restore: %s does not match MANIFEST.json (sha256 %s, want %s)", fe.Path, got, fe.Sha256)
		}
	}
	for name := range raw {
		if name == ManifestName {
			continue
		}
		if _, ok := listed[name]; !ok {
			return res, fmt.Errorf("restore: archive carries %s, which MANIFEST.json does not list", name)
		}
	}

	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return res, err
	}
	_ = os.Chmod(opts.DataDir, 0o700)
	for _, fe := range m.Files {
		full := filepath.Join(opts.DataDir, filepath.FromSlash(fe.Path))
		parent := filepath.Dir(full)
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return res, err
		}
		_ = os.Chmod(parent, 0o700)
		if err := os.WriteFile(full, raw[fe.Path], 0o600); err != nil {
			return res, err
		}
		_ = os.Chmod(full, 0o600)
		if strings.HasPrefix(fe.Path, monitorDir+"/") {
			res.MonitorFiles++
		}
	}
	res.Files = len(m.Files)
	res.AISessions = m.AISessions
	res.Manifest = m
	return res, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// readArchive reads every regular file out of the tar.gz. A name that would
// escape the data directory, a duplicate, a non-regular entry or an oversized
// archive is refused.
func readArchive(p string) (map[string][]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("restore: archive is not a gzip stream: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("restore: read archive: %w", err)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("restore: archive carries an unsupported entry %q", hdr.Name)
		}
		name := path.Clean(filepath.ToSlash(hdr.Name))
		if name == "." || name == ".." || path.IsAbs(name) || strings.HasPrefix(name, "../") {
			return nil, fmt.Errorf("restore: archive entry %q is outside the data directory", hdr.Name)
		}
		total += hdr.Size
		if total > maxArchiveBytes {
			return nil, errors.New("restore: archive is larger than this build will read")
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("restore: archive carries %q twice", name)
		}
		data, rerr := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if rerr != nil {
			return nil, fmt.Errorf("restore: read %s: %w", name, rerr)
		}
		out[name] = data
	}
	if len(out) == 0 {
		return nil, errors.New("restore: archive is empty")
	}
	return out, nil
}
