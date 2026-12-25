//go:build windows

package xfer

import "os"

// newFileMode: Windows has no umask, and Go maps only the read-only bit.
func newFileMode(src os.FileMode) os.FileMode {
	return src & 0777
}
