//go:build !unix

package journal

import "os"

// reserveFileSpace has nothing to do here: setting the size of a file already
// allocates its storage on NTFS and fails when the volume is full, and these
// platforms write without a mapping, so a full disk is an ordinary write error.
func reserveFileSpace(*os.File, uint64, uint64) error { return nil }
