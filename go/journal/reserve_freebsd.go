package journal

import (
	"os"
	"strconv"
	"syscall"
)

const (
	canSeekHoles = true
	seekData     = 3
	seekHole     = 4
)

func allocateExistingRange(f *os.File, from, to uint64) error { return allocateNewRange(f, from, to) }

func allocateNewRange(f *os.File, from, to uint64) error {
	if strconv.IntSize != 64 {
		// 32-bit system calls split the offsets by architecture-specific rules.
		return syscall.EOPNOTSUPP
	}
	for {
		// posix_fallocate returns the error as its result and leaves errno alone.
		result, _, errno := syscall.Syscall(syscall.SYS_POSIX_FALLOCATE, f.Fd(), uintptr(from), uintptr(to-from))
		if errno == 0 && result != 0 {
			errno = syscall.Errno(result)
		}
		if errno == 0 {
			return nil
		}
		if errno != syscall.EINTR {
			return errno
		}
	}
}
