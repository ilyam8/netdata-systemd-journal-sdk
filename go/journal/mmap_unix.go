//go:build unix

package journal

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

type mappedArena struct {
	file *os.File
	data []byte
	size uint64
}

func checkedAdd(a, b uint64) (uint64, bool) {
	if a > ^uint64(0)-b {
		return 0, false
	}
	return a + b, true
}

func newMappedArena(file *os.File, size uint64) (*mappedArena, error) {
	arena := &mappedArena{file: file}
	if err := arena.remap(size); err != nil {
		return nil, err
	}
	return arena, nil
}

func checkArenaSize(size uint64) error {
	if size > uint64(int(^uint(0)>>1)) {
		return fmt.Errorf("%w: mapped arena too large", errInvalidJournal)
	}
	return nil
}

// remap grows the file and its mapping together. It changes nothing when it
// fails: the space is reserved first, and the old mapping goes last.
func (a *mappedArena) remap(size uint64) error {
	if size == a.size && len(a.data) > 0 {
		return nil
	}
	if err := checkArenaSize(size); err != nil {
		return err
	}
	if err := reserveSpace(a.file, a.size, size); err != nil {
		return err
	}
	return a.mapFile(size)
}

// mapFile sets the size of the file and maps it, without reserving space.
func (a *mappedArena) mapFile(size uint64) error {
	if err := a.file.Truncate(int64(size)); err != nil {
		return err
	}
	var data []byte
	if size > 0 {
		var err error
		data, err = syscall.Mmap(
			int(a.file.Fd()),
			0,
			int(size),
			syscall.PROT_READ|syscall.PROT_WRITE,
			syscall.MAP_SHARED,
		)
		if err != nil {
			if a.size > 0 {
				err = errors.Join(err, a.file.Truncate(int64(a.size)))
			}
			return err
		}
	}
	old := a.data
	a.data = data
	a.size = size
	if len(old) > 0 {
		// The new mapping is complete; failing here would only hide that.
		_ = syscall.Munmap(old)
	}
	return nil
}

// contains reports whether an address lies in the mapping.
func (a *mappedArena) contains(addr uintptr) bool {
	if a == nil || len(a.data) == 0 {
		return false
	}
	start := uintptr(unsafe.Pointer(&a.data[0]))
	return addr >= start && addr-start < uintptr(len(a.data))
}

func (a *mappedArena) bytesAt(offset, size uint64) ([]byte, error) {
	end, ok := checkedAdd(offset, size)
	if !ok || end > a.size || end > uint64(len(a.data)) {
		return nil, fmt.Errorf("%w: mapped arena access out of bounds", errInvalidJournal)
	}
	return a.data[int(offset):int(end)], nil
}

func (a *mappedArena) directBytesAt(offset, size uint64) ([]byte, bool, error) {
	data, err := a.bytesAt(offset, size)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func (a *mappedArena) readAt(dst []byte, offset uint64) error {
	src, err := a.bytesAt(offset, uint64(len(dst)))
	if err != nil {
		return err
	}
	copy(dst, src)
	return nil
}

func (a *mappedArena) sync() error {
	if len(a.data) > 0 {
		_, _, errno := syscall.Syscall(
			syscall.SYS_MSYNC,
			uintptr(unsafe.Pointer(&a.data[0])),
			uintptr(len(a.data)),
			uintptr(syscall.MS_SYNC),
		)
		if errno != 0 {
			return errno
		}
	}
	return a.file.Sync()
}

func (a *mappedArena) close() error {
	if len(a.data) == 0 {
		a.size = 0
		return nil
	}
	err := syscall.Munmap(a.data)
	a.data = nil
	a.size = 0
	return err
}
