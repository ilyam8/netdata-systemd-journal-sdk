package journal

import (
	"errors"
	"os"
	"syscall"
)

const (
	canSeekHoles = true
	seekData     = 3
	seekHole     = 4

	fallocKeepSize  = 0x1
	fallocPunchHole = 0x2
)

func allocateExistingRange(f *os.File, from, to uint64) error { return allocateNewRange(f, from, to) }

func allocateNewRange(f *os.File, from, to uint64) error {
	return fallocate(f, 0, from, to)
}

func fallocate(f *os.File, mode uint32, from, to uint64) error {
	for {
		err := syscall.Fallocate(int(f.Fd()), mode, int64(from), int64(to-from))
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// releaseFileSpace returns the storage of [from, to) and keeps the file size;
// the range reads as zeros.
func releaseFileSpace(f *os.File, from, to uint64) error {
	return fallocate(f, fallocPunchHole|fallocKeepSize, from, to)
}
