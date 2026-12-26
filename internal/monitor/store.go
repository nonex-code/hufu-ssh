// Package monitor keeps the optional on-disk history of one host's health
// samples: gzip NDJSON shards per day and writer process, the run intervals
// the client was alive, and the coverage and aggregation the window, the CLI
// and the MCP tool read back.
//
// It depends on health only (no daemon, no gui), so the store, the aggregator
// and the coverage rules are testable without a server or a window.
package monitor

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/health"
)

const (
	// ShardPrefix starts every raw sample shard: raw-YYYY-MM-DD.<pid>.jsonl.gz.
	ShardPrefix = "raw-"
	runsFile    = "runs.jsonl"
	metaFile    = "meta.json"
	// shardSuffix is the rest of a shard's name.
	shardSuffix = ".jsonl.gz"
)

// Meta is the per-host record kept next to the shards: which alias the
// directory belonged to when it was created (an alias can be renamed).
type Meta struct {
	Alias   string    `json:"alias"`
	HostKey string    `json:"host_key"`
	Created time.Time `json:"created"`
}

// Store reads and writes one host's samples under <root>/<hostKey>.
//
// Writing is per process: every hufu-ssh process appends to its own
// raw-<day>.<pid>.jsonl.gz shard and each append is a complete gzip member, so
// two processes never interleave bytes in one member and a crash truncates at
// most the last line. Readers merge every shard of a day. No file lock.
type Store struct {
	dir   string
	alias string
	pid   int

	mu       sync.Mutex
	openRuns map[string]Run
	seq      int
}

// Open prepares the store of one host. root is ~/.hufu-ssh/monitor (or the
// configured override); hostKey comes from SanitizeHostKey.
func Open(root, hostKey string) (*Store, error) {
	key := SanitizeHostKey(hostKey)
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("monitor: empty store root")
	}
	dir := filepath.Join(root, key)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("monitor: create %s: %w", dir, err)
	}
	s := &Store{dir: dir, alias: hostKey, pid: os.Getpid(), openRuns: map[string]Run{}}
	if err := s.writeMeta(); err != nil {
		return nil, err
	}
	return s, nil
}

// Dir is the host's directory.
func (s *Store) Dir() string { return s.dir }

// OpenRead opens an existing host store for reading without creating
// anything. A host that never saved has no directory, and asking for its
// history must not create one; ok is false then.
func OpenRead(root, hostKey string) (*Store, bool) {
	if strings.TrimSpace(root) == "" {
		return nil, false
	}
	dir := filepath.Join(root, SanitizeHostKey(hostKey))
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	return &Store{dir: dir, alias: hostKey, pid: os.Getpid(), openRuns: map[string]Run{}}, true
}

// writeMeta records the alias the directory was created for. An existing
// meta.json is kept: the directory's name is the stable key, and the alias is
// only informational.
func (s *Store) writeMeta() error {
	path := filepath.Join(s.dir, metaFile)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	b, err := json.Marshal(Meta{Alias: s.alias, HostKey: filepath.Base(s.dir), Created: time.Now().UTC()})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// SanitizeHostKey turns an alias into a directory name: [a-z0-9._-] are kept
// (upper case is folded so a case-insensitive filesystem cannot collide two
// hosts), anything else becomes %XX, the result is trimmed to 64 bytes, and
// "." / ".." / Windows device names (CON, NUL, COM1, ...) are refused.
func SanitizeHostKey(alias string) string {
	var b strings.Builder
	for i := 0; i < len(alias); i++ {
		c := alias[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	key := b.String()
	if len(key) > 64 {
		key = key[:64]
	}
	// Windows strips trailing dots from a file name, so "web." and "web" would
	// be the same directory there: drop them up front instead of ending up
	// with two aliases sharing a directory.
	key = strings.TrimRight(key, ".")
	if key == "" || key == "." || key == ".." {
		return "host"
	}
	if isWindowsReserved(key) {
		return "host-" + key
	}
	return key
}

// isWindowsReserved reports whether name (or its dot-separated stem) is one of
// the device names Windows refuses as a file name.
func isWindowsReserved(name string) bool {
	stem := name
	if i := strings.IndexByte(stem, '.'); i > 0 {
		stem = stem[:i]
	}
	stem = strings.ToUpper(stem)
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	return false
}

// shardName is the shard of one day for this process.
func (s *Store) shardName(day string) string {
	return fmt.Sprintf("%s%s.%d%s", ShardPrefix, day, s.pid, shardSuffix)
}

// Append writes one sample to the day's shard. Each append is its own gzip
// member, flushed and closed, so a crash leaves at most the last member
// truncated; readers stop at the last whole line.
func (s *Store) Append(sm health.Sample) error {
	day := sm.Time.Format("2006-01-02")
	line, err := json.Marshal(sm)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, s.shardName(day))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("monitor: open %s: %w", path, err)
	}
	zw := gzip.NewWriter(f)
	if _, err := zw.Write(line); err != nil {
		zw.Close()
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// record is one sample with the writer pid that produced it, used to order
// shards from two processes.
type record struct {
	Sample health.Sample
	PID    int
}

// shards lists the raw shards of the store, sorted by name.
func (s *Store) shards() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, ShardPrefix) || !strings.HasSuffix(name, shardSuffix) {
			continue
		}
		out = append(out, filepath.Join(s.dir, name))
	}
	sort.Strings(out)
	return out, nil
}

// pidOfShard reads the writer pid out of raw-<day>.<pid>.jsonl.gz.
func pidOfShard(path string) int {
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), ShardPrefix), shardSuffix)
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		n := 0
		for _, c := range name[i+1:] {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
		return n
	}
	return 0
}

// readShard reads every whole line of a shard. A truncated gzip tail (crash
// mid-append) ends the read at the last line that parsed: it is not an error
// and never panics.
func readShard(path string) []record {
	return readShardContext(context.Background(), path)
}

// readShardContext is readShard with a cancellation check between lines: a
// year of shards is a lot of lines to parse for a request whose caller is
// already gone.
func readShardContext(ctx context.Context, path string) []record {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	defer zr.Close()
	// Multistream is the default: each append is its own gzip member. A
	// truncated final member makes the reader return io.ErrUnexpectedEOF after
	// the earlier members; stop there.
	pid := pidOfShard(path)
	var out []record
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if len(out)%256 == 0 && ctx.Err() != nil {
			return out
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var sm health.Sample
		if err := json.Unmarshal([]byte(line), &sm); err != nil {
			continue // a partial line at a truncated tail
		}
		out = append(out, record{Sample: sm, PID: pid})
	}
	// sc.Err() is io.ErrUnexpectedEOF or io.EOF here: both mean "stop".
	return out
}

// readAll reads every shard, returning the samples oldest first. Two writers
// on the same day are merged; of two samples with the same timestamp the one
// from the higher pid wins, so a merged read is stable.
func (s *Store) readAll() []record {
	return s.readAllContext(context.Background())
}

func (s *Store) readAllContext(ctx context.Context) []record {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := s.shards()
	if err != nil {
		return nil
	}
	var out []record
	for _, p := range paths {
		if ctx.Err() != nil {
			return out
		}
		out = append(out, readShardContext(ctx, p)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Sample.Time, out[j].Sample.Time
		if !a.Equal(b) {
			return a.Before(b)
		}
		return out[i].PID < out[j].PID
	})
	// Same timestamp twice (two writers recording the same instant): keep the
	// later writer's sample.
	dedup := out[:0]
	for i, r := range out {
		if i+1 < len(out) && out[i+1].Sample.Time.Equal(r.Sample.Time) {
			continue
		}
		dedup = append(dedup, r)
	}
	return dedup
}

// ReadRange returns every stored sample within [from, to] (zero means open),
// oldest first, merged across the day shards and writer processes. Gaps are
// not interpolated: a missing interval simply has no samples.
func (s *Store) ReadRange(from, to time.Time) ([]health.Sample, error) {
	return s.ReadRangeContext(context.Background(), from, to)
}

// ReadRangeContext is ReadRange with cancellation: the scan stops between
// shards and between lines when ctx is done, and reports ctx.Err().
func (s *Store) ReadRangeContext(ctx context.Context, from, to time.Time) ([]health.Sample, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	recs := s.readAllContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]health.Sample, 0, len(recs))
	for _, r := range recs {
		t := r.Sample.Time
		if !from.IsZero() && t.Before(from) {
			continue
		}
		if !to.IsZero() && t.After(to) {
			continue
		}
		out = append(out, r.Sample)
	}
	return out, nil
}

// Size is the disk space the host's files take, in bytes.
func (s *Store) Size() int64 {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// Coverage describes what the store holds: the first and last sample, the
// point count, the bytes on disk, the run intervals, the gaps between them and
// the three-state verdict (ok / error / not_running).
type Coverage struct {
	First  time.Time `json:"first,omitempty"`
	Last   time.Time `json:"last,omitempty"`
	Points int       `json:"points"`
	Bytes  int64     `json:"bytes,omitempty"`
	Runs   []Run     `json:"runs,omitempty"`
	Gaps   []Gap     `json:"gaps,omitempty"`
	State  string    `json:"state"`
}

const (
	// runGrace is how long after a run ended the client still counts as up.
	runGrace = 2 * time.Minute
	// sampleGrace is how long after the last sample collection still counts
	// as healthy; past it the state is "error" (the client is up, samples
	// are not arriving).
	sampleGrace = 3 * time.Minute
)

// Coverage reads the store and reports what it covers. An empty store is
// "not_running", not an error.
func (s *Store) Coverage() (Coverage, error) {
	return s.CoverageContext(context.Background())
}

// CoverageContext is Coverage with cancellation; the runs file is read once
// and reused for the gap list and the state.
func (s *Store) CoverageContext(ctx context.Context) (Coverage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	recs := s.readAllContext(ctx)
	if err := ctx.Err(); err != nil {
		return Coverage{}, err
	}
	now := time.Now()
	runs := s.ReadRuns()
	cov := Coverage{
		Points: len(recs),
		Bytes:  s.Size(),
		Runs:   runs,
		State:  State(runs, now),
	}
	if len(recs) > 0 {
		cov.First = recs[0].Sample.Time
		cov.Last = recs[len(recs)-1].Sample.Time
	}
	if cov.State == StateOK && !cov.Last.IsZero() && now.Sub(cov.Last) > sampleGrace {
		cov.State = StateError
	}
	if cov.State == StateOK && cov.Last.IsZero() {
		cov.State = StateError
	}
	// Gaps: the intervals the client was not recording (between run
	// intervals) union the intervals with no sample at all.
	cov.Gaps = mergeGaps(gapsFromRuns(cov.Runs, now), sampleGaps(recs, now))
	return cov, nil
}

// Purge deletes the host's samples and runs. It is only called by an explicit
// user action (the panel's clear button); nothing deletes automatically.
func (s *Store) Purge() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == metaFile {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
