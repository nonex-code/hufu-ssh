//go:build unix

package daemon

import (
	"fmt"
	"os"
	"syscall"
)

// endpointIdentity names the socket file that is bound right now: device and
// inode. If the endpoint path later resolves to a different file, another
// process unlinked our socket and bound its own — the one thing a server must
// never miss, because two processes holding the same vault would overwrite each
// other's saves.
func endpointIdentity(addr string) (string, bool) {
	fi, err := os.Lstat(addr)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return "", false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), true
}
