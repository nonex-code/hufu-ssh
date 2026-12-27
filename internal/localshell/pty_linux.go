//go:build linux

package localshell

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// openMaster opens a pseudo-terminal master and returns its slave's path.
func openMaster() (*os.File, string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("localshell: %w", err)
	}
	var unlock int32
	if err := ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		master.Close()
		return nil, "", fmt.Errorf("localshell: unlocking: %w", err)
	}
	var n uint32
	if err := ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		master.Close()
		return nil, "", fmt.Errorf("localshell: %w", err)
	}
	return master, "/dev/pts/" + strconv.Itoa(int(n)), nil
}
