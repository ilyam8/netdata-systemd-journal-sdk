//go:build unix && !linux && !darwin && !freebsd

package journal

import (
	"os"
	"syscall"
)

func allocateExistingRange(*os.File, uint64, uint64) error { return syscall.EOPNOTSUPP }

func allocateNewRange(*os.File, uint64, uint64) error { return syscall.EOPNOTSUPP }
