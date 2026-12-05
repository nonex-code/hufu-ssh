package daemon

// Retry and filtering for large file transfers. Both live next to Files so a
// flaky SFTP link can pick up where it stopped, and a directory transfer can be
// narrowed to the files an operator actually wants.

import (
	"context"
	"strings"
	"time"
)

// DefaultTransferRetryDelay is the pause between attempts. It is short: an
// SFTP failure is usually a dropped channel, not a busy remote server.
const DefaultTransferRetryDelay = 200 * time.Millisecond

// transferWithRetry runs one transfer attempt, re-running it up to Retries
// extra times. Every retry after the first is asked to resume from whatever is
// already on disk, so a 2 GiB upload that failed at 90% sends only 10% again.
//
// The returned size is the last attempt's total, which is the final file size
// on success; it is never the sum of the partial attempts.
func (f *Files) transferWithRetry(ctx context.Context, opts Transfer, once func(resume bool) (int64, error)) (int64, error) {
	attempts := opts.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	delay := opts.RetryDelay
	if delay <= 0 {
		delay = DefaultTransferRetryDelay
	}
	var (
		n   int64
		err error
	)
	for i := 0; i < attempts; i++ {
		if i > 0 {
			// The failure that triggered the retry was most likely a dropped
			// channel; retrying on the same client would fail identically.
			_ = f.reconnect(ctx)
		}
		resume := opts.Resume || i > 0
		n, err = once(resume)
		if err == nil {
			return n, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return n, ctxErr
		}
		if i+1 >= attempts {
			break
		}
		select {
		case <-ctx.Done():
			return n, ctx.Err()
		case <-time.After(delay):
		}
	}
	return n, err
}

// FileFilter narrows a directory transfer by file-name suffix. Include, when
// non-empty, is an allow-list; Exclude always wins. A suffix may be written
// "log", ".log", "*.log" or "tar.gz"; matching ignores case.
type FileFilter struct {
	Include []string
	Exclude []string
}

// Empty reports whether the filter lets everything through.
func (f FileFilter) Empty() bool { return len(f.Include) == 0 && len(f.Exclude) == 0 }

// Allow reports whether a file name passes the filter.
func (f FileFilter) Allow(name string) bool {
	if f.Empty() {
		return true
	}
	if len(f.Include) > 0 {
		ok := false
		for _, suf := range f.Include {
			if hasSuffixFold(name, suf) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, suf := range f.Exclude {
		if hasSuffixFold(name, suf) {
			return false
		}
	}
	return true
}

// hasSuffixFold compares a name with "log", ".log", "*.log" or "tar.gz" and
// ignores case so "APP.LOG" is excluded by "log".
func hasSuffixFold(name, suffix string) bool {
	suffix = strings.TrimSpace(suffix)
	suffix = strings.TrimPrefix(suffix, "*")
	if suffix == "" {
		return false
	}
	if !strings.Contains(suffix, ".") {
		suffix = "." + suffix
	}
	return strings.HasSuffix(strings.ToLower(name), strings.ToLower(suffix))
}
