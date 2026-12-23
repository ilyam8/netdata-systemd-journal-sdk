package journal

// reserveSpace is replaced by tests to report a full disk.
var reserveSpace = reserveFileSpace

// releaseUnusedSpace returns the storage reserved after the last object of a
// file that takes no more entries. The size stays, and the range reads as zeros
// as before. It is best effort: the file is complete without it.
func (w *Writer) releaseUnusedSpace() {
	if !w.created {
		return
	}
	const blockSize = 4096
	from := (w.appendOffset + blockSize - 1) &^ (blockSize - 1)
	to := w.header.headerSize + w.header.arenaSize
	if from < to {
		_ = releaseFileSpace(w.file, from, to)
	}
}
