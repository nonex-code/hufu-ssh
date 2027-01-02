package servconf

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// State is server-state.json: the runtime facts that are written often and
// that nobody would miss for long.
//
// It is deliberately NOT part of a backup. Restoring yesterday's state would
// resurrect an unlock lockout that expired, or a failure counter that was
// reset, and that surprise is worse than losing last_seen. Delete the file
// and the server behaves as if no device had ever connected and nothing was
// ever locked, which is the safe direction.
//
// The per-IP pairing window is not here either: its keys come from whoever
// connects, so it lives in memory only (bounded) and disappears on restart.
type State struct {
	// Devices is keyed by the device id from server.json's ledger.
	Devices map[string]DeviceState `json:"devices,omitempty"`
	// UnlockGlobal is the server-wide unlock throttle. Per-device counters
	// live in Devices[id]; the caller takes the stricter of the two.
	UnlockGlobal UnlockGlobal `json:"unlock_global"`
}

// DeviceState is what is remembered about one device between connections.
type DeviceState struct {
	// LastSeen is when the device last completed a handshake. It is null
	// until the device has been seen (and after a restore, because state is
	// not backed up: a null here does not mean "never paired").
	LastSeen *time.Time `json:"last_seen,omitempty"`
	// LastAddr is the address the device last connected from. It is personal
	// data: never print it in doctor or diagnostics. String() below leaves it
	// out on purpose.
	LastAddr string `json:"last_addr,omitempty"`
	// UnlockFailCount and UnlockLockedUntil are the per-device unlock
	// throttle.
	UnlockFailCount   int        `json:"unlock_fail_count,omitempty"`
	UnlockLockedUntil *time.Time `json:"unlock_locked_until,omitempty"`
}

// UnlockGlobal is the server-wide unlock throttle.
type UnlockGlobal struct {
	FailCount   int        `json:"fail_count,omitempty"`
	LockedUntil *time.Time `json:"locked_until,omitempty"`
}

// String renders the device state without the address: a value printed by
// accident (a log line, a doctor report, a test failure) must not carry
// personal data. %v and %+v both use String.
func (d DeviceState) String() string {
	var b strings.Builder
	b.WriteString("device{")
	if d.LastSeen != nil {
		b.WriteString("last_seen=" + d.LastSeen.UTC().Format(time.RFC3339))
	} else {
		b.WriteString("last_seen=never")
	}
	fmt.Fprintf(&b, " unlock_fail=%d", d.UnlockFailCount)
	if d.UnlockLockedUntil != nil {
		b.WriteString(" unlock_locked_until=" + d.UnlockLockedUntil.UTC().Format(time.RFC3339))
	}
	b.WriteString("}")
	return b.String()
}

// String renders the whole state the same way: ids and counters, no addresses.
func (s State) String() string {
	ids := make([]string, 0, len(s.Devices))
	for id := range s.Devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	fmt.Fprintf(&b, "state{devices=%d unlock_fail=%d", len(ids), s.UnlockGlobal.FailCount)
	if s.UnlockGlobal.LockedUntil != nil {
		b.WriteString(" unlock_locked_until=" + s.UnlockGlobal.LockedUntil.UTC().Format(time.RFC3339))
	}
	for _, id := range ids {
		b.WriteString(" " + id + "=" + s.Devices[id].String())
	}
	b.WriteString("}")
	return b.String()
}

// Device returns the state of one device; an unknown id yields a zero value.
func (s State) Device(id string) DeviceState {
	if s.Devices == nil {
		return DeviceState{}
	}
	return s.Devices[id]
}

// ErrCorrupt is wrapped into the error LoadState returns for a file that is
// not valid JSON. State is disposable, so the caller logs it and carries on
// with the empty State: it must never refuse to start over this.
var ErrCorrupt = errors.New("servconf: server-state.json is corrupt")

// LoadState reads server-state.json from dir.
//
// A missing file yields an empty State and no error: that is the normal first
// run, and also what a deleted file looks like. A corrupt file yields an
// empty State plus an error wrapping ErrCorrupt; the error is informational
// (log it, keep going), unlike the errors LoadServer returns.
func LoadState(dir string) (State, error) {
	path := StatePath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return State{}, nil
		}
		return State{}, fmt.Errorf("servconf: read %s: %w", path, err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return st, nil
}

// SaveState writes server-state.json atomically with mode 0600.
//
// Its error is the opposite of SaveServer's: state is disposable, so the
// caller logs this and keeps serving. It is deliberately not shared with
// SaveServer — one ignore-error helper across both files is exactly the
// mistake this package is shaped to avoid.
func SaveState(dir string, st State) error {
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("servconf: create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("servconf: marshal server-state.json: %w", err)
	}
	data = append(data, '\n')

	path := StatePath(dir)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, FileMode)
	if err != nil {
		return fmt.Errorf("servconf: write %s: %w", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("servconf: write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("servconf: sync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: close %s: %w", tmp, err)
	}
	// OpenFile's mode is filtered by the umask; set it again so the file is
	// 0600 whatever the umask says.
	if err := os.Chmod(tmp, FileMode); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("servconf: replace %s: %w", path, err)
	}
	return nil
}
