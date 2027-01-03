//go:build js

package onagent

import "os"

// lock is the browser's stand-in for the advisory file lock. A page's wasm has
// no file locks and no process to start: nothing else can be unlocking the
// vault from this wasm instance, so the lock is always granted, and spawn
// refuses (below) instead of a second start.
type lock struct{ f *os.File }

func tryLock(string) (*lock, bool) { return &lock{}, true }

func (l *lock) Close() { l.f = nil }
