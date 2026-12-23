package journal

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// guardArena turns a memory fault in the mapped file into a failed writer.
// Reserving space does not cover everything: copy-on-write file systems need
// new blocks to rewrite old ones, the device can fail, and the file can be
// truncated by someone else. Each of these raises SIGBUS on access, which
// otherwise ends the whole process.
//
//	defer w.guardArena(debug.SetPanicOnFault(true), &err)
func (w *Writer) guardArena(oldPanicOnFault bool, err *error) {
	debug.SetPanicOnFault(oldPanicOnFault)
	if fault := w.arenaFault(recover()); fault != nil {
		*err = w.fail(fault)
	}
}

// arenaFault describes a recovered fault in the mapped file and raises every
// other panic again.
func (w *Writer) arenaFault(reason any) error {
	if reason == nil {
		return nil
	}
	fault, ok := reason.(interface {
		runtime.Error
		Addr() uintptr
	})
	if !ok || !w.arena.contains(fault.Addr()) {
		panic(reason)
	}
	return fmt.Errorf("%w: %s", errArenaFault, w.path)
}
