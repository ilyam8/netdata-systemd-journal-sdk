package journal

import (
	"context"
	"encoding/binary"
	"fmt"
)

type verifyByteSource interface {
	Len() uint64
	Slice(offset, size uint64) ([]byte, error)
}

type readerVerifySource struct {
	reader *Reader
}

func (s readerVerifySource) Len() uint64 {
	// Verifier readers are opened with snapshot bounds; this is the immutable
	// byte view that structural and sealed verification operate on.
	return s.reader.fileSize
}

func (s readerVerifySource) Slice(offset, size uint64) ([]byte, error) {
	end, ok := checkedAdd(offset, size)
	if !ok {
		return nil, fmt.Errorf("slice %d..+%d overflows", offset, size)
	}
	if end > s.Len() {
		return nil, fmt.Errorf("slice %d..%d exceeds file bounds", offset, end)
	}
	if size > uint64(int(^uint(0)>>1)) {
		return nil, fmt.Errorf("slice %d..%d exceeds platform bounds", offset, end)
	}
	buf := make([]byte, int(size))
	if err := s.reader.readAt(buf, offset); err != nil {
		return nil, err
	}
	return buf, nil
}

func verifySourceByte(source verifyByteSource, offset uint64) (byte, error) {
	buf, err := source.Slice(offset, 1)
	if err != nil {
		return 0, err
	}
	return buf[0], nil
}

func verifySourceU32(source verifyByteSource, offset uint64) (uint32, error) {
	buf, err := source.Slice(offset, 4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(buf), nil
}

func verifySourceU64(source verifyByteSource, offset uint64) (uint64, error) {
	buf, err := source.Slice(offset, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(buf), nil
}

func verifySourceUUID(source verifyByteSource, offset uint64) (UUID, error) {
	buf, err := source.Slice(offset, 16)
	if err != nil {
		return UUID{}, err
	}
	var id UUID
	copy(id[:], buf)
	return id, nil
}

func verifySourceHeader(source verifyByteSource) (journalHeader, error) {
	size := minUint64(headerSize, source.Len())
	if size < headerMinSize {
		return journalHeader{}, errInvalidJournal
	}
	buf, err := source.Slice(0, size)
	if err != nil {
		return journalHeader{}, err
	}
	return parseHeader(buf)
}

func verifySourceHasHeaderField(source verifyByteSource, headerSize uint64, end int) bool {
	return headerSize >= uint64(end) && source.Len() >= uint64(end)
}

// indexVerifySource reads the file without retaining it: the object walk
// through one window, and the later lookups, which jump through the file,
// through a cache of pages. It bypasses the reader's windows, whose copies are
// larger than everything else that strict verification holds.
type indexVerifySource struct {
	reader *Reader
	ctx    context.Context
	base   uint64
	window []byte
	pages  []indexVerifyPage
	// readErr is the first error of the operating system.
	readErr error
}

type indexVerifyPage struct {
	number uint64 // plus one, so that zero means an empty slot
	data   []byte
}

const (
	indexVerifyWindowSize = 256 * 1024
	indexVerifyPageSize   = 4096
	indexVerifyPages      = 1024
	indexVerifyScalarSize = 16 // the largest value that callers decode at once
)

func (s *indexVerifySource) Len() uint64 { return s.reader.fileSize }

// startLookups ends the walk. From now on only slices of scalars share memory.
func (s *indexVerifySource) startLookups() {
	s.window = nil
	s.pages = make([]indexVerifyPage, indexVerifyPages)
}

// Slice returns bytes that stay valid during the walk. Later a scalar is valid
// only until the next call.
func (s *indexVerifySource) Slice(offset, size uint64) ([]byte, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	end, ok := checkedAdd(offset, size)
	if !ok || end > s.Len() {
		return nil, fmt.Errorf("verification read exceeds file bounds")
	}
	if offset >= s.base && end-s.base <= uint64(len(s.window)) {
		return s.window[offset-s.base : end-s.base], nil
	}
	if s.pages != nil {
		if within := offset % indexVerifyPageSize; size <= indexVerifyScalarSize && within+size <= indexVerifyPageSize {
			page, err := s.page(offset / indexVerifyPageSize)
			if err != nil {
				return nil, err
			}
			return page[within : within+size], nil
		}
		return s.read(nil, offset, size)
	}
	base := offset - offset%indexVerifyWindowSize
	length := minUint64(indexVerifyWindowSize, s.Len()-base)
	if end-base > length {
		// Unusually large objects get their own read, leaving the scalar window in
		// place for their headers. This avoids copying the same large payload twice.
		return s.read(nil, offset, size)
	}
	window, err := s.read(nil, base, length)
	if err != nil {
		return nil, err
	}
	s.base, s.window = base, window
	return window[offset-base : end-base], nil
}

func (s *indexVerifySource) page(number uint64) ([]byte, error) {
	page := &s.pages[number%indexVerifyPages]
	if page.number != number+1 {
		page.number = 0
		base := number * indexVerifyPageSize
		data, err := s.read(page.data, base, minUint64(indexVerifyPageSize, s.Len()-base))
		if err != nil {
			return nil, err
		}
		page.number, page.data = number+1, data
	}
	return page.data, nil
}

// read fills buf, or a new buffer if buf is too small.
func (s *indexVerifySource) read(buf []byte, offset, size uint64) ([]byte, error) {
	if size > uint64(int(^uint(0)>>1)) {
		return nil, fmt.Errorf("verification read exceeds platform bounds")
	}
	if uint64(cap(buf)) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	if err := readFileAtFull(s.reader.file, buf, offset); err != nil {
		if s.readErr == nil && systemError(err) {
			s.readErr = err
		}
		return nil, err
	}
	return buf, nil
}
