package journal

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"slices"
	"syscall"
)

// VerifyIndex verifies an immutable journal's complete native index graph before
// reuse. The caller must exclude writes and truncation for the entire call.
// Unlike VerifyFile, it requires every ENTRY/DATA link (including the final
// ENTRY), complete hash and FIELD-chain coverage, and consistent array tails.
// Unreferenced DATA and empty FIELD objects are rejected as incomplete producer
// state, even when a compatibility structural verification accepts them.
// It checks payload hashes, but does not verify sealed TAG authentication. Work
// scales with graph size. Auxiliary memory is about a sixth of the file size,
// plus 40 bytes for each DATA object that several entries use. This is an
// offline integrity check, not an indexed-query opening operation.
// Cancellation is cooperative; opening a whole-file .zst and an individual
// decompression or file operation cannot be interrupted by the context.
//
// A *VerificationError means that the content of the file is damaged. Every
// other error means that the content could not be judged: the file could not
// be opened or read, or it uses a format this version does not know.
func VerifyIndex(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// ReadAt returns a device error or a truncated file as an error. A mapping
	// would raise SIGBUS instead.
	opts := DefaultReaderOptions().WithSnapshot(true).WithAccessMode(ReaderAccessReadAt).WithWindowSize(indexVerifyPageSize)
	r, err := openFileWithPolicy(path, opts, false, false)
	if err != nil {
		return indexVerificationError(err)
	}
	defer r.Close()
	return verifyReaderIndex(ctx, r)
}

func verifyReaderIndex(ctx context.Context, r *Reader) error {
	source := &indexVerifySource{reader: r, ctx: ctx}
	strict := &indexGraphState{ctx: ctx, source: source}
	err := verifyObjectGraphMode(source, strict)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if err != nil && source.readErr != nil {
		// The verifier's own message can hide the cause.
		return source.readErr
	}
	if err != nil && (r.header.headerSize > headerSize || r.header.compatibleFlags&^knownCompatibleFlags != 0) {
		// A newer format may have rules that this verifier does not know.
		return fmt.Errorf("%w: %v", errUnsupportedJournal, err)
	}
	if err != nil {
		return indexVerificationError(err)
	}
	return ctx.Err()
}

func indexVerificationError(err error) error {
	if systemError(err) || errors.Is(err, errUnsupportedJournal) {
		return err
	}
	return &VerificationError{Reason: fmt.Sprintf("journal index verification failed: %v", err)}
}

// systemError reports that the operating system refused an operation, which
// says nothing about the content of the journal.
func systemError(err error) bool {
	var pathErr *os.PathError
	var errno syscall.Errno
	return errors.As(err, &pathErr) || errors.As(err, &errno)
}

// indexGraphState is what strict verification remembers of the object walk. A
// file can hold millions of objects, so this keeps a few bits for each one and
// reads the rest from the file again. The rules of the format replace the sets
// that a graph check needs otherwise: hash chains only increase and field
// chains only decrease, so counting their members proves complete coverage.
type indexGraphState struct {
	ctx    context.Context
	source *indexVerifySource

	names     map[string]uint32 // numbers of the field names
	entries   objectSet
	arrays    objectSet
	data      objectSet
	dataNames []uint32 // the field name of each DATA object, in file order

	shared  objectSet          // DATA objects that several entries use
	cursors []indexArrayCursor // their postings, in file order
	posted  objectSet          // the other DATA objects, once their ENTRY is found

	usedArrays objectSet
	dataErr    error // the first invalid DATA object, reported after its chains
}

func (s *indexGraphState) reset(arenaEnd, nData uint64) {
	s.names = make(map[string]uint32)
	for _, set := range []*objectSet{&s.entries, &s.arrays, &s.data, &s.shared, &s.posted, &s.usedArrays} {
		*set = newObjectSet(arenaEnd)
	}
	// The header is not verified yet.
	s.dataNames = make([]uint32, 0, minUint64(nData, arenaEnd/dataObjectHeaderSize))
	s.cursors = nil
	s.dataErr = nil
}

func (s *indexGraphState) nameNumber(name []byte) uint32 {
	number, ok := s.names[string(name)]
	if !ok {
		number = uint32(len(s.names))
		s.names[string(name)] = number
	}
	return number
}

func (s *indexGraphState) addData(offset uint64, data graphDataObject, name []byte) {
	s.data.add(offset)
	s.dataNames = append(s.dataNames, s.nameNumber(name))
	switch {
	case data.nEntries > 1:
		s.shared.add(offset)
		s.cursors = append(s.cursors, indexArrayCursor{array: data.entryArrayOffset, total: data.nEntries, last: data.entryOffset})
	case s.dataErr != nil:
	case data.nEntries == 0:
		s.dataErr = fmt.Errorf("DATA %d has no ENTRY references", offset)
	case data.tailEntryArrayOffset != 0 || data.tailEntryArrayNEntries != 0:
		s.dataErr = fmt.Errorf("DATA %d: empty ENTRY_ARRAY has nonempty metadata", offset)
	}
}

// objectSet is a set of object offsets, which are multiples of 8.
type objectSet struct {
	words []uint64
	ranks []uint32 // members before each word
	count uint64
}

func newObjectSet(end uint64) objectSet {
	return objectSet{words: make([]uint64, end/(objectAlignment*64)+1)}
}

func objectSetBit(offset uint64) (word, mask uint64) {
	slot := offset / objectAlignment
	return slot / 64, 1 << (slot % 64)
}

// add reports whether the offset is new. The offset is inside the arena.
func (s *objectSet) add(offset uint64) bool {
	word, mask := objectSetBit(offset)
	if s.words[word]&mask != 0 {
		return false
	}
	s.words[word] |= mask
	s.count++
	return true
}

func (s *objectSet) has(offset uint64) bool {
	word, mask := objectSetBit(offset)
	return offset%objectAlignment == 0 && word < uint64(len(s.words)) && s.words[word]&mask != 0
}

// index prepares rank. The set must not change afterwards.
func (s *objectSet) index() {
	s.ranks = make([]uint32, len(s.words))
	var members uint32
	for i, word := range s.words {
		s.ranks[i] = members
		members += uint32(bits.OnesCount64(word))
	}
}

// rank returns the position of a member in file order.
func (s *objectSet) rank(offset uint64) uint32 {
	word, mask := objectSetBit(offset)
	return s.ranks[word] + uint32(bits.OnesCount64(s.words[word]&(mask-1)))
}

// all yields the members in file order.
func (s *objectSet) all(yield func(offset uint64) bool) {
	for i, word := range s.words {
		for ; word != 0; word &= word - 1 {
			if !yield((uint64(i)*64 + uint64(bits.TrailingZeros64(word))) * objectAlignment) {
				return
			}
		}
	}
}

// A cursor advances once per posting. No reconstructed posting list or reverse
// edge set is needed: global ENTRY order is also every DATA posting's order.
type indexArrayCursor struct {
	array uint64
	index uint64
	used  uint64
	total uint64
	last  uint64
}

// indexArray reads the next pointer and the number of slots of an ENTRY_ARRAY.
func (v *graphVerifier) indexArray(offset uint64) (next, slots uint64, err error) {
	if !v.strict.arrays.has(offset) {
		return 0, 0, fmt.Errorf("missing ENTRY_ARRAY %d", offset)
	}
	size, err := verifySourceU64(v.source, offset+8)
	if err != nil {
		return 0, 0, err
	}
	if next, err = verifySourceU64(v.source, offset+16); err != nil {
		return 0, 0, err
	}
	return next, (size - offsetArrayObjectHeaderSize) / v.indexArrayItemSize(), nil
}

func (v *graphVerifier) indexArrayItemSize() uint64 {
	if v.compacted {
		return compactOffsetArrayItemSize
	}
	return regularOffsetArrayItemSize
}

func (v *graphVerifier) indexArrayItem(array, index uint64) (uint64, error) {
	offset := array + offsetArrayObjectHeaderSize + index*v.indexArrayItemSize()
	if v.compacted {
		value, err := verifySourceU32(v.source, offset)
		return uint64(value), err
	}
	return verifySourceU64(v.source, offset)
}

func (v *graphVerifier) indexArrayNext(c *indexArrayCursor) (uint64, error) {
	if c.used >= c.total {
		return 0, fmt.Errorf("more postings than declared")
	}
	next, slots, err := v.indexArray(c.array)
	if err != nil {
		return 0, err
	}
	if c.index == slots {
		if next <= c.array {
			return 0, fmt.Errorf("ENTRY_ARRAY chain ended early or points backwards")
		}
		if !v.strict.arrays.has(next) {
			return 0, fmt.Errorf("missing ENTRY_ARRAY %d", next)
		}
		c.array, c.index = next, 0
	}
	if c.index == 0 && !v.strict.usedArrays.add(c.array) {
		return 0, fmt.Errorf("ENTRY_ARRAY %d belongs to multiple chains", c.array)
	}
	item, err := v.indexArrayItem(c.array, c.index)
	if err != nil {
		return 0, err
	}
	if item == 0 || item <= c.last {
		return 0, fmt.Errorf("ENTRY_ARRAY postings are zero or not strictly increasing")
	}
	if !v.strict.entries.has(item) {
		return 0, fmt.Errorf("ENTRY_ARRAY references missing ENTRY %d", item)
	}
	c.index++
	c.used++
	c.last = item
	return item, nil
}

func (v *graphVerifier) indexArrayFinish(c indexArrayCursor, tailOffset, tailUsed uint64, checkTail bool) error {
	if c.used != c.total {
		return fmt.Errorf("ENTRY_ARRAY count mismatch")
	}
	if c.total == 0 {
		if c.array != 0 || (checkTail && (tailOffset != 0 || tailUsed != 0)) {
			return fmt.Errorf("empty ENTRY_ARRAY has nonempty metadata")
		}
		return nil
	}
	next, slots, err := v.indexArray(c.array)
	if err != nil {
		return err
	}
	if next != 0 {
		return fmt.Errorf("ENTRY_ARRAY continues beyond declared count")
	}
	for index := c.index; index < slots; index++ {
		item, err := v.indexArrayItem(c.array, index)
		if err != nil {
			return err
		}
		if item != 0 {
			return fmt.Errorf("ENTRY_ARRAY has unpublished posting")
		}
	}
	if checkTail && (tailOffset != c.array || tailUsed != c.index) {
		return fmt.Errorf("ENTRY_ARRAY tail metadata mismatch")
	}
	return nil
}

func (v *graphVerifier) validateIndex() error {
	v.strict.source.startLookups()
	v.strict.data.index()
	v.strict.shared.index()
	if err := v.validateIndexHashTables(); err != nil {
		return err
	}
	if err := v.validateIndexFieldChains(); err != nil {
		return err
	}
	if v.strict.dataErr != nil {
		return v.strict.dataErr
	}
	global := indexArrayCursor{array: v.header.entryArrayOffset, total: v.header.nEntries}
	if err := v.validateIndexReversePostings(&global); err != nil {
		return err
	}
	// Header counts, strict ordering, and membership together prove the global
	// array contains every ENTRY object exactly once.
	if err := v.indexArrayFinish(global, uint64(v.header.tailEntryArrayOffset), uint64(v.header.tailEntryArrayNEntries), v.header.tailEntryArrayHintUsable()); err != nil {
		return fmt.Errorf("global index: %w", err)
	}
	return v.validateIndexDataPostings()
}

// validateIndexReversePostings takes the entries in file order and checks that
// each DATA object they use lists them.
func (v *graphVerifier) validateIndexReversePostings(global *indexArrayCursor) error {
	for global.used < global.total {
		off, err := v.indexArrayNext(global)
		if err != nil {
			return fmt.Errorf("global index: %w", err)
		}
		size, err := verifySourceU64(v.source, off+8)
		if err != nil {
			return err
		}
		for item := off + entryObjectHeaderSize; item < off+size; item += v.entryItemSize() {
			dataOffset, err := v.readEntryItem(item)
			if err != nil {
				return err
			}
			if err := v.validateIndexReversePosting(off, dataOffset); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *graphVerifier) validateIndexReversePosting(entry, dataOffset uint64) error {
	if !v.strict.data.has(dataOffset) {
		return fmt.Errorf("ENTRY %d references missing DATA", entry)
	}
	if !v.strict.shared.has(dataOffset) {
		posted, err := verifySourceU64(v.source, dataOffset+40)
		if err != nil {
			return err
		}
		if posted != entry {
			return fmt.Errorf("DATA %d posting does not match ENTRY %d", dataOffset, entry)
		}
		v.strict.posted.add(dataOffset)
		return nil
	}
	cursor := &v.strict.cursors[v.strict.shared.rank(dataOffset)]
	// Reverse postings represent distinct DATA-to-ENTRY membership, not
	// the number of times an ENTRY repeats the same DATA reference.
	if cursor.used > 0 && cursor.last == entry {
		return nil
	}
	if cursor.used >= cursor.total {
		return fmt.Errorf("ENTRY %d has missing reverse DATA posting", entry)
	}
	posted := cursor.last // DATA's first entry is inline, rather than part of its array.
	if cursor.used == 0 {
		cursor.used++
	} else {
		var err error
		if posted, err = v.indexArrayNext(cursor); err != nil {
			return fmt.Errorf("DATA %d: %w", dataOffset, err)
		}
	}
	if posted != entry {
		return fmt.Errorf("DATA %d posting does not match ENTRY %d", dataOffset, entry)
	}
	return nil
}

// validateIndexDataPostings checks that no DATA object lists an ENTRY that does
// not use it, and that the arrays end where the DATA objects say.
func (v *graphVerifier) validateIndexDataPostings() error {
	if v.strict.posted.count != v.strict.data.count-v.strict.shared.count {
		return fmt.Errorf("DATA has posting without matching ENTRY data")
	}
	for off := range v.strict.shared.all {
		cursor := v.strict.cursors[v.strict.shared.rank(off)]
		if cursor.used != cursor.total {
			return fmt.Errorf("DATA %d has posting without matching ENTRY data", off)
		}
		cursor.total--
		cursor.used--
		var tailOffset, tailUsed uint32
		if v.compacted {
			var err error
			if tailOffset, err = verifySourceU32(v.source, off+64); err != nil {
				return err
			}
			if tailUsed, err = verifySourceU32(v.source, off+68); err != nil {
				return err
			}
		}
		if err := v.indexArrayFinish(cursor, uint64(tailOffset), uint64(tailUsed), v.compacted); err != nil {
			return fmt.Errorf("DATA %d: %w", off, err)
		}
	}
	if v.strict.usedArrays.count != v.strict.arrays.count {
		return fmt.Errorf("unreferenced ENTRY_ARRAY object")
	}
	return nil
}

func (v *graphVerifier) validateIndexHashTables() error {
	for _, table := range []struct {
		offset, size uint64
		fields       bool
	}{
		{v.header.dataHashTableOffset, v.header.dataHashTableSize, false},
		{v.header.fieldHashTableOffset, v.header.fieldHashTableSize, true},
	} {
		expected := v.strict.data.count
		tableType := uint8(objectTypeDataHashTable)
		if table.fields {
			expected = uint64(len(v.fieldObjects))
			tableType = objectTypeFieldHashTable
		}
		if table.offset != 0 && table.size != 0 && v.counts[tableType] != 1 {
			return fmt.Errorf("missing or duplicate native hash table object")
		}
		if table.offset == 0 || table.size == 0 {
			if expected != 0 {
				return fmt.Errorf("missing native hash table")
			}
			continue
		}
		if table.size%hashItemSize != 0 {
			return fmt.Errorf("invalid hash table size")
		}
		var members uint64
		var chain []hashChainMember
		buckets := table.size / hashItemSize
		for bucket := uint64(0); bucket < buckets; bucket++ {
			var err error
			chain, err = v.validateIndexHashBucket(table.offset, bucket, buckets, table.fields, chain[:0])
			if err != nil {
				return err
			}
			if !table.fields {
				if err := v.validateIndexUniqueData(chain); err != nil {
					return err
				}
			}
			members += uint64(len(chain))
		}
		// A chain only increases, and the hash of an object selects its bucket.
		// So no object was counted twice.
		if members != expected {
			return fmt.Errorf("objects missing from native hash table")
		}
	}
	return nil
}

type hashChainMember struct{ hash, offset uint64 }

// validateIndexHashBucket appends the members of the bucket's chain to chain.
func (v *graphVerifier) validateIndexHashBucket(offset, bucket, buckets uint64, fields bool, chain []hashChainMember) ([]hashChainMember, error) {
	current, err := verifySourceU64(v.source, offset+bucket*hashItemSize)
	if err != nil {
		return nil, err
	}
	tail, err := verifySourceU64(v.source, offset+bucket*hashItemSize+8)
	if err != nil {
		return nil, err
	}
	var last uint64
	for current != 0 {
		if current <= last {
			return nil, fmt.Errorf("hash chain is not strictly increasing")
		}
		var hash, next uint64
		if fields {
			field, ok := v.fieldObjects[current]
			if !ok {
				return nil, fmt.Errorf("FIELD hash chain references missing FIELD")
			}
			hash, next = field.hash, field.nextHashOffset
		} else {
			if !v.strict.data.has(current) {
				return nil, fmt.Errorf("DATA hash chain references missing DATA")
			}
			if hash, err = verifySourceU64(v.source, current+16); err != nil {
				return nil, err
			}
			if next, err = verifySourceU64(v.source, current+24); err != nil {
				return nil, err
			}
		}
		if hash%buckets != bucket {
			return nil, fmt.Errorf("hash bucket mismatch")
		}
		chain = append(chain, hashChainMember{hash: hash, offset: current})
		last, current = current, next
	}
	if last != tail {
		return nil, fmt.Errorf("hash bucket tail mismatch")
	}
	return chain, nil
}

// validateIndexUniqueData rejects a chain with two DATA objects of the same
// payload. The walk has verified the hashes, so equal payloads have equal
// hashes. It reorders the chain.
func (v *graphVerifier) validateIndexUniqueData(chain []hashChainMember) error {
	if len(chain) < 2 {
		return nil
	}
	slices.SortFunc(chain, func(a, b hashChainMember) int {
		return cmp.Or(cmp.Compare(a.hash, b.hash), cmp.Compare(a.offset, b.offset))
	})
	for len(chain) > 1 {
		same := 1
		for same < len(chain) && chain[same].hash == chain[0].hash {
			same++
		}
		if same > 1 {
			payloads := make(map[[sha256.Size]byte]uint64, same)
			for _, member := range chain[:same] {
				payload, err := v.indexDataPayload(member.offset)
				if err != nil {
					return err
				}
				digest := sha256.Sum256(payload)
				if previous, ok := payloads[digest]; ok {
					return fmt.Errorf("duplicate DATA payload at %d and %d", previous, member.offset)
				}
				payloads[digest] = member.offset
			}
		}
		chain = chain[same:]
	}
	return nil
}

func (v *graphVerifier) indexDataPayload(offset uint64) ([]byte, error) {
	header, _, err := v.readGraphObject(offset, v.header.tailObjectOffset)
	if err != nil {
		return nil, err
	}
	encoded, err := v.source.Slice(offset+v.dataObjectPayloadOffset(), header.size-v.dataObjectPayloadOffset())
	if err != nil {
		return nil, err
	}
	return v.dataHashPayload(offset, header.flag, encoded)
}

func (v *graphVerifier) validateIndexFieldChains() error {
	var members uint64
	names := make(map[uint32]struct{}, len(v.fieldObjects))
	for _, field := range v.fieldObjects {
		if field.headDataOffset == 0 {
			return fmt.Errorf("FIELD has no DATA")
		}
		if _, ok := names[field.name]; ok {
			return fmt.Errorf("duplicate FIELD name")
		}
		names[field.name] = struct{}{}
		for current := field.headDataOffset; current != 0; {
			if !v.strict.data.has(current) {
				return fmt.Errorf("FIELD chain references missing DATA")
			}
			next, err := verifySourceU64(v.source, current+32)
			if err != nil {
				return err
			}
			if next >= current {
				return fmt.Errorf("FIELD DATA chain does not decrease")
			}
			if v.strict.dataNames[v.strict.data.rank(current)] != field.name {
				return fmt.Errorf("FIELD chain DATA name mismatch")
			}
			members++
			current = next
		}
	}
	// A chain only decreases, and its DATA objects have the name of its FIELD,
	// which no other FIELD has. So no object was counted twice.
	if members != v.strict.data.count {
		return fmt.Errorf("DATA objects missing from FIELD chains")
	}
	return nil
}
