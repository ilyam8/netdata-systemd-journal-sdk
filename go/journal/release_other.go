//go:build !linux

package journal

import "os"

// releaseFileSpace is an optimization that only Linux has.
func releaseFileSpace(*os.File, uint64, uint64) error { return nil }
