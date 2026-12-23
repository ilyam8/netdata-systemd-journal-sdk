//go:build unix

package journal

import (
	"errors"
	"io"
	"os"
	"syscall"
)

const zeroFillChunk = 256 * 1024

// reserveFileSpace gives every block of [from, to) storage and keeps the bytes
// that are already there. A write through a shared mapping of a block without
// storage raises SIGBUS when the file system is full, so the space has to be
// taken while an error can still be returned.
// On failure the file keeps its size.
func reserveFileSpace(f *os.File, from, to uint64) error {
	if err := reserveRange(f, from, to); err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return err
		}
		return &os.PathError{Op: "reserve space", Path: f.Name(), Err: err}
	}
	return nil
}

func reserveRange(f *os.File, from, to uint64) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := uint64(info.Size())
	if from < size {
		end := min(to, size)
		err := allocateExistingRange(f, from, end)
		if allocationUnsupported(err) {
			err = fillHoles(f, from, end)
		}
		if err != nil {
			return err
		}
	}
	if to <= size {
		return nil
	}
	start := max(from, size)
	err = allocateNewRange(f, start, to)
	if allocationUnsupported(err) {
		err = writeZeros(f, start, to)
	}
	if err != nil {
		// Give back what a partial allocation took. The error to report is the
		// allocation's; a file that stays longer than its arena is valid.
		_ = f.Truncate(int64(size))
	}
	return err
}

// allocationUnsupported lists what file systems without preallocation return:
// ZFS on FreeBSD EINVAL, NFS before 4.2 and some FUSE file systems EOPNOTSUPP.
// Old kernels return ENOSYS, and a seccomp filter returns ENOSYS or EPERM.
func allocationUnsupported(err error) bool {
	return errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EPERM)
}

// fillHoles writes zeros where the file has no storage. A file system that
// cannot report holes describes the whole range as data and is left alone.
func fillHoles(f *os.File, from, to uint64) error {
	if !canSeekHoles {
		return nil
	}
	for from < to {
		hole, err := f.Seek(int64(from), seekHole)
		if allocationUnsupported(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if uint64(hole) >= to {
			return nil
		}
		end := to
		data, err := f.Seek(hole, seekData)
		if err != nil && !errors.Is(err, syscall.ENXIO) {
			return err
		}
		// ENXIO means that no data follows the hole.
		if err == nil {
			end = min(uint64(data), to)
		}
		if err := writeZeros(f, uint64(hole), end); err != nil {
			return err
		}
		from = end
	}
	return nil
}

func writeZeros(f *os.File, from, to uint64) error {
	zeros := make([]byte, min(zeroFillChunk, to-from))
	for from < to {
		n, err := f.WriteAt(zeros[:min(uint64(len(zeros)), to-from)], int64(from))
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		from += uint64(n)
	}
	return nil
}
