package xfer

import (
	"io"
	"os"
	"path/filepath"
	"time"
)

// partPath is the file a download is written into before it is moved into
// place: ".<name>.part" beside the target, so the rename stays inside one
// directory and the target is never seen half written.
func partPath(target string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".part")
}

// writeLocal writes src into target through a 0600 .part file, then renames.
// An existing target keeps its mode (the cp behaviour); a new one takes the
// source's mode through the umask. The mtime is set on the part, so the rename
// carries it. onBytes, when set, is called with every chunk read.
func writeLocal(target string, src io.Reader, srcMode os.FileMode, srcMtime time.Time, onBytes func(int64)) (int64, error) {
	part := partPath(target)
	// A part left by a killed run is not ours to resume: remove it and start over.
	_ = os.Remove(part)
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	fail := func(n int64, err error) (int64, error) {
		_ = f.Close()
		_ = os.Remove(part)
		return n, err
	}

	r := src
	if onBytes != nil {
		r = &countingReader{r: src, on: onBytes}
	}
	n, err := io.Copy(f, r)
	if err != nil {
		return fail(n, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(part)
		return n, err
	}

	mode := newFileMode(srcMode)
	if st, err := os.Lstat(target); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.Chmod(part, mode); err != nil {
		_ = os.Remove(part)
		return n, err
	}
	if !srcMtime.IsZero() {
		// Best effort: a filesystem that cannot hold it is a warning, not a failure.
		_ = os.Chtimes(part, time.Now(), srcMtime)
	}
	if err := os.Rename(part, target); err != nil {
		_ = os.Remove(part)
		return n, err
	}
	return n, nil
}

type countingReader struct {
	r  io.Reader
	on func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.on(int64(n))
	}
	return n, err
}

// removePart removes a part file left behind by a cancelled or failed write.
func removePart(target string) {
	_ = os.Remove(partPath(target))
}
