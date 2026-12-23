package journal

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	canSeekHoles = true
	seekHole     = 3
	seekData     = 4
)

// F_PREALLOCATE only adds storage after the end of the file.
func allocateExistingRange(*os.File, uint64, uint64) error { return syscall.ENOTSUP }

func allocateNewRange(f *os.File, from, to uint64) error {
	store := syscall.Fstore_t{
		Flags:   syscall.F_ALLOCATEALL,
		Posmode: syscall.F_PEOFPOSMODE,
		Length:  int64(to - from),
	}
	for {
		_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_PREALLOCATE, uintptr(unsafe.Pointer(&store)))
		if errno == 0 {
			return nil
		}
		if errno != syscall.EINTR {
			return errno
		}
	}
}
