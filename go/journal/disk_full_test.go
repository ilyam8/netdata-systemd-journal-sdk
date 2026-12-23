package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// replaceReserveSpace lets a test decide which reservations a full disk refuses.
func replaceReserveSpace(t *testing.T, refuse func() bool) {
	t.Helper()
	old := reserveSpace
	t.Cleanup(func() { reserveSpace = old })
	reserveSpace = func(f *os.File, from, to uint64) error {
		if refuse() {
			return &os.PathError{Op: "reserve space", Path: f.Name(), Err: syscall.ENOSPC}
		}
		return old(f, from, to)
	}
}

func requireDiskFull(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrWriterFailed) {
		t.Fatalf("error = %v, want ENOSPC from a usable writer", err)
	}
}

func requireIndexedEntries(t *testing.T, path string, want int) {
	t.Helper()
	if err := VerifyIndex(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	header, err := readJournalHeader(path)
	if err != nil {
		t.Fatal(err)
	}
	if header.nEntries != uint64(want) {
		t.Fatalf("entries = %d, want %d", header.nEntries, want)
	}
}

func diskFullFormats() map[string]func(*Options) {
	return map[string]func(*Options){
		"regular": func(*Options) {},
		"compact": func(o *Options) { o.Compact = true },
		"zstd":    func(o *Options) { o.Compression = CompressionZSTD },
		"sealed":  func(o *Options) { o.Seal = testSealOpts() },
	}
}

// Every growth fails once before it succeeds, whatever part of the entry
// needs the space.
func TestAppendSurvivesFullDiskAtEveryGrowth(t *testing.T) {
	for name, change := range diskFullFormats() {
		t.Run(name, func(t *testing.T) {
			opts := testOptions()
			change(&opts)
			path := filepath.Join(t.TempDir(), "active.journal")
			w, err := Create(path, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			var reservations, refusals int
			replaceReserveSpace(t, func() bool {
				reservations++
				return reservations%2 == 1
			})

			const entries = 40_000
			for i := range entries {
				fields := []Field{
					StringField("SHARED", "value"),
					StringField("UNIQUE", fmt.Sprintf("%016x%0480d", uint64(i)*0x9e3779b97f4a7c15, i)),
				}
				entryOpts := EntryOptions{RealtimeUsec: 1_000_000 + uint64(i), MonotonicUsec: uint64(i + 1)}
				size, offset := w.header.arenaSize, w.appendOffset
				err := w.Append(fields, entryOpts)
				if err == nil {
					continue
				}
				refusals++
				requireDiskFull(t, err)
				info, statErr := os.Stat(path)
				if statErr != nil {
					t.Fatal(statErr)
				}
				if w.header.arenaSize != size || w.appendOffset != offset || uint64(info.Size()) != headerSize+size {
					t.Fatalf("refused entry %d changed the file", i)
				}
				if err := w.Append(fields, entryOpts); err != nil {
					t.Fatalf("entry %d after the refusal: %v", i, err)
				}
			}
			if refusals == 0 || reservations < 3 {
				t.Fatalf("%d refusals in %d reservations: the test does not reach the growth", refusals, reservations)
			}
			if err := w.CloseOffline(); err != nil {
				t.Fatal(err)
			}
			requireIndexedEntries(t, path, entries)
		})
	}
}

// Entries go on as long as they fit, with small arrays where the doubled ones
// have no space.
func TestAppendUsesRemainingSpaceOnFullDisk(t *testing.T) {
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			opts := testOptions()
			opts.Compact = compact
			path := filepath.Join(t.TempDir(), "active.journal")
			w, err := Create(path, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			full := true
			replaceReserveSpace(t, func() bool { return full })

			appendOne := func(i int) error {
				return w.Append([]Field{StringField("SHARED", "value"), StringField("SECOND", "value")}, EntryOptions{RealtimeUsec: 1_000_000 + uint64(i), MonotonicUsec: uint64(i + 1)})
			}
			stored := 0
			for ; ; stored++ {
				if err := appendOne(stored); err != nil {
					requireDiskFull(t, err)
					break
				}
				if stored > 500_000 {
					t.Fatal("the file grows on a full disk")
				}
			}
			if left := headerSize + w.header.arenaSize - w.appendOffset; left > 1024 {
				t.Fatalf("%d bytes left unused", left)
			}
			full = false
			for range 1000 {
				if err := appendOne(stored); err != nil {
					t.Fatal(err)
				}
				stored++
			}
			if err := w.CloseOffline(); err != nil {
				t.Fatal(err)
			}
			requireIndexedEntries(t, path, stored)
		})
	}
}

func TestCreateOnFullDiskLeavesNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.journal")
	replaceReserveSpace(t, func() bool { return true })
	w, err := Create(path, testOptions())
	if err == nil {
		_ = w.Close()
	}
	requireDiskFull(t, err)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file left behind: %v", err)
	}
}

func TestOpenOnFullDiskChangesNothing(t *testing.T) {
	path := verifyIndexFixture(t, 3, false)
	before := readFileForTest(t, path)
	full := true
	replaceReserveSpace(t, func() bool { return full })
	w, err := Open(path)
	if err == nil {
		_ = w.Close()
	}
	requireDiskFull(t, err)
	if !bytes.Equal(readFileForTest(t, path), before) {
		t.Fatal("refused open changed the file")
	}
	full = false
	if w, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLogRecordsAgainAfterFullDisk(t *testing.T) {
	for _, strict := range []bool{false, true} {
		for _, root := range []bool{false, true} {
			if root && !strict {
				continue
			}
			t.Run(fmt.Sprintf("strict=%v/root=%v", strict, root), func(t *testing.T) {
				var events []LogLifecycleEvent
				l, dir := newTestLog(t, LogConfig{
					Options: testOptions(), Source: "system", StrictSystemdNaming: strict, RootRetention: root,
					RotationPolicy: RotationPolicy{}.WithMaxEntries(2),
					Lifecycle:      LogLifecycleObserverFunc(func(e LogLifecycleEvent) { events = append(events, e) }),
				})
				full := false
				replaceReserveSpace(t, func() bool { return full })
				base := uint64(time.Now().UnixMicro())
				appendAtClock := func(i uint64) error {
					return l.Append([]Field{StringField("MESSAGE", "entry")}, EntryOptions{RealtimeUsec: base + i, MonotonicUsec: i})
				}

				full = true
				requireDiskFull(t, appendAtClock(1))
				if files := journalFiles(t, dir); len(files) != 0 {
					t.Fatalf("files after the refused creation: %v", files)
				}
				full = false
				for i := uint64(1); i <= 2; i++ {
					if err := appendAtClock(i); err != nil {
						t.Fatal(err)
					}
				}
				first := l.ActivePath()

				full = true
				events = nil
				for range 2 {
					requireDiskFull(t, appendAtClock(3))
				}
				if len(events) != 1 || events[0].Type != LogLifecycleArchived || events[0].Reason != LogLifecycleReasonRotation || events[0].ActivePath != "" {
					t.Fatalf("events = %+v, want one archived file", events)
				}
				archived := events[0].ArchivedPath
				if !strict && archived != first {
					t.Fatalf("archived %q, want %q", archived, first)
				}
				full = false
				for i := uint64(3); i <= 4; i++ {
					if err := appendAtClock(i); err != nil {
						t.Fatal(err)
					}
				}
				if err := l.CloseWithoutRetention(); err != nil {
					t.Fatal(err)
				}
				files := journalFiles(t, dir)
				if len(files) != 2 {
					t.Fatalf("files = %v, want two", files)
				}
				tails := map[uint64]bool{}
				for _, file := range files {
					path := filepath.Join(dir, filepath.Base(file))
					requireIndexedEntries(t, path, 2)
					header, err := readJournalHeader(path)
					if err != nil {
						t.Fatal(err)
					}
					tails[header.tailEntrySeqnum] = true
				}
				if !tails[2] || !tails[4] {
					t.Fatalf("tail sequence numbers = %v, want 2 and 4", tails)
				}
			})
		}
	}
}

// The files that retention is about to delete can hold the space that the
// next file needs.
func TestLogAppliesRetentionBeforeGivingUpOnSpace(t *testing.T) {
	for _, root := range []bool{false, true} {
		t.Run(fmt.Sprintf("root=%v", root), func(t *testing.T) {
			config := LogConfig{
				Options: testOptions(), Source: "system", StrictSystemdNaming: true, RootRetention: root,
				RotationPolicy: RotationPolicy{}.WithMaxEntries(1),
			}
			l, dir := newTestLog(t, config)
			expired := uint64(time.Now().Add(-2 * time.Hour).UnixMicro())
			for i := uint64(1); i <= 2; i++ {
				if err := l.Append([]Field{StringField("MESSAGE", "old")}, EntryOptions{RealtimeUsec: expired + i, MonotonicUsec: i}); err != nil {
					t.Fatal(err)
				}
			}
			if err := l.CloseWithoutRetention(); err != nil {
				t.Fatal(err)
			}
			replaceReserveSpace(t, func() bool { return len(journalFiles(t, dir)) > 1 })
			config.RetentionPolicy = RetentionPolicy{}.WithMaxAge(time.Hour)
			config.OpenMode = LogOpenEager
			l, err := NewLog(filepath.Dir(dir), config)
			if err != nil {
				t.Fatalf("expired files still hold the space: %v", err)
			}
			if err := l.Append([]Field{StringField("MESSAGE", "new")}, EntryOptions{RealtimeUsec: uint64(time.Now().UnixMicro()), MonotonicUsec: 3}); err != nil {
				t.Fatal(err)
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Set JOURNAL_SDK_SMALL_FS to an empty directory on a small file system that
// may be filled, such as a 24 MiB tmpfs.
func TestLogOnRealFullFileSystem(t *testing.T) {
	root := os.Getenv("JOURNAL_SDK_SMALL_FS")
	if root == "" {
		t.Skip("JOURNAL_SDK_SMALL_FS is not set")
	}
	ballast := filepath.Join(root, "ballast")
	fill := func() {
		f, err := os.OpenFile(ballast, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for block := make([]byte, 1<<20); len(block) > 0; {
			if _, err := f.Write(block); err != nil {
				block = block[:len(block)/2]
			}
		}
		_ = f.Sync()
	}
	l, err := NewLog(filepath.Join(root, "logs"), LogConfig{Options: testOptions(), Source: "system", StrictSystemdNaming: true, RootRetention: true})
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	appendOne := func() error {
		err := l.Append([]Field{StringField("SHARED", "value"), StringField("UNIQUE", fmt.Sprintf("%0400d", stored))},
			EntryOptions{RealtimeUsec: 1_700_000_000_000_000 + uint64(stored), MonotonicUsec: uint64(stored + 1)})
		if err == nil {
			stored++
		}
		return err
	}
	for range 2 {
		if err := appendOne(); err != nil {
			t.Fatal(err)
		}
		fill()
		for {
			err := appendOne()
			if errors.Is(err, errArenaFault) {
				// Btrfs needs new blocks to rewrite old ones, so reserving does not
				// help there. The process survives and the failure is reported.
				if err := l.Close(); !errors.Is(err, ErrWriterFailed) {
					t.Fatalf("Close = %v", err)
				}
				t.Skip("copy-on-write file system: ", err)
			}
			if err != nil {
				requireDiskFull(t, err)
				break
			}
		}
		requireDiskFull(t, appendOne())
		if err := os.Remove(ballast); err != nil {
			t.Fatal(err)
		}
	}
	for range 100 {
		if err := appendOne(); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	inventory, err := InspectRootRetention(filepath.Join(root, "logs"), "system")
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Files) != 1 || inventory.Files[0].Entries != uint64(stored) {
		t.Fatalf("inventory = %+v, want one file with %d entries", inventory, stored)
	}
	requireIndexedEntries(t, inventory.Files[0].Path, stored)
}

func TestArrayGrowthKeepsHistoryWithinBudget(t *testing.T) {
	const mib = 1 << 20
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			opts := testOptions()
			opts.Compact = compact
			l, dir := newTestLog(t, LogConfig{
				Options: opts, Source: "system", StrictSystemdNaming: true, RootRetention: true,
				RotationPolicy:  RotationPolicy{}.WithMaxFileSize(28 * mib),
				RetentionPolicy: RetentionPolicy{}.WithMaxBytes(32 * mib),
			})
			for i := 1; i <= 6; i++ {
				// The global array grows on row five and both DATA arrays on row six.
				size := 20
				if i == 5 {
					size = 20 * mib
				}
				fields := []Field{
					StringField("ONE", "same"), StringField("TWO", "same"),
					{Name: "MESSAGE", Value: bytes.Repeat([]byte{byte('a' + i)}, size)},
				}
				if err := l.Append(fields, testEntryOptions(uint64(i))); err != nil {
					t.Fatal(err)
				}
				if i >= 5 {
					info, err := os.Stat(l.ActivePath())
					if err != nil {
						t.Fatal(err)
					}
					if info.Size() != 24*mib {
						t.Errorf("row %d: size = %d, want 24 MiB", i, info.Size())
					}
				}
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			files := journalFiles(t, dir)
			if len(files) != 1 {
				t.Fatalf("history after close: %v", files)
			}
			requireIndexedEntries(t, files[0], 6)
		})
	}
}

func TestRotationReportsArchiveBeforeRetryRetention(t *testing.T) {
	for _, mode := range []struct{ strict, root bool }{{false, false}, {true, false}, {true, true}} {
		for _, failures := range []int{1, 2} {
			t.Run(fmt.Sprintf("strict=%v/root=%v/refusals=%d", mode.strict, mode.root, failures), func(t *testing.T) {
				var seen []LogLifecycleEvent
				l, _ := newTestLog(t, LogConfig{
					Options: testOptions(), Source: "system", StrictSystemdNaming: mode.strict, RootRetention: mode.root,
					RotationPolicy:  RotationPolicy{}.WithMaxEntries(1),
					RetentionPolicy: RetentionPolicy{}.WithMaxAge(time.Hour),
					Lifecycle: LogLifecycleObserverFunc(func(e LogLifecycleEvent) {
						if e.ArchivedPath != "" {
							if _, err := os.Stat(e.ArchivedPath); err != nil {
								t.Errorf("archive at notification: %v", err)
							}
						}
						seen = append(seen, e)
					}),
				})
				defer l.CloseWithoutRetention()
				expired := uint64(time.Now().Add(-2 * time.Hour).UnixMicro())
				if err := l.AppendRaw([][]byte{[]byte("MESSAGE=first")}, EntryOptions{RealtimeUsec: expired, MonotonicUsec: 1}); err != nil {
					t.Fatal(err)
				}
				seen = nil
				attempts := 0
				replaceReserveSpace(t, func() bool { attempts++; return attempts <= failures })
				err := l.AppendRaw([][]byte{[]byte("MESSAGE=next")}, EntryOptions{RealtimeUsec: uint64(time.Now().UnixMicro()), MonotonicUsec: 2})
				if failures == 2 {
					requireDiskFull(t, err)
					if l.ActivePath() != "" || len(seen) != 2 {
						t.Fatalf("active=%q events=%+v", l.ActivePath(), seen)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if len(seen) != 3 || seen[2].Type != LogLifecycleCreated || seen[2].Reason != LogLifecycleReasonRotation || seen[2].ActivePath != l.ActivePath() {
						t.Fatalf("retry events=%+v", seen)
					}
					requireIndexedEntries(t, l.ActivePath(), 1)
				}
				if attempts != 2 || seen[0].Type != LogLifecycleArchived || seen[0].Reason != LogLifecycleReasonRotation || seen[0].ActivePath != "" ||
					seen[1].Type != LogLifecycleDeleted || len(seen[1].DeletedPaths) != 1 || seen[1].DeletedPaths[0] != seen[0].ArchivedPath {
					t.Fatalf("attempts=%d events=%+v", attempts, seen)
				}
			})
		}
	}
}

func TestRotationPreservesUncertainSuccessor(t *testing.T) {
	var seen []LogLifecycleEvent
	l, _ := newTestLog(t, LogConfig{
		Options: testOptions(), Source: "system", StrictSystemdNaming: true,
		RotationPolicy:  RotationPolicy{}.WithMaxEntries(1),
		RetentionPolicy: RetentionPolicy{}.WithMaxAge(time.Hour),
		Lifecycle:       LogLifecycleObserverFunc(func(e LogLifecycleEvent) { seen = append(seen, e) }),
	})
	entry := []Field{StringField("MESSAGE", "entry")}
	if err := l.Append(entry, testEntryOptions(1)); err != nil {
		t.Fatal(err)
	}
	path := l.ActivePath()
	seen = nil
	oldRemove := removeJournalFile
	t.Cleanup(func() { removeJournalFile = oldRemove })
	removeJournalFile = func(string) error { return errors.New("remove failure") }
	attempts := 0
	replaceReserveSpace(t, func() bool { attempts++; return true })
	if err := l.Append(entry, testEntryOptions(2)); !errors.Is(err, ErrWriterFailed) {
		t.Fatalf("rotation: %v", err)
	}
	if attempts != 1 || len(seen) != 1 || seen[0].Type != LogLifecycleArchived || l.ActivePath() != path {
		t.Fatalf("attempts=%d events=%+v active=%q", attempts, seen, l.ActivePath())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	requireIndexedEntries(t, seen[0].ArchivedPath, 1)
	if err := l.Close(); !errors.Is(err, ErrWriterFailed) {
		t.Fatalf("close: %v", err)
	}
}

func TestRotationCleanupFailureLeavesNoTentativePath(t *testing.T) {
	var seen []LogLifecycleEvent
	l, _ := newTestLog(t, LogConfig{
		Options: testOptions(), Source: "system", StrictSystemdNaming: true,
		RotationPolicy:  RotationPolicy{}.WithMaxEntries(1),
		RetentionPolicy: RetentionPolicy{}.WithMaxAge(time.Hour),
		Lifecycle:       LogLifecycleObserverFunc(func(e LogLifecycleEvent) { seen = append(seen, e) }),
	})
	defer l.CloseWithoutRetention()
	entry := []Field{StringField("MESSAGE", "entry")}
	if err := l.Append(entry, testEntryOptions(1)); err != nil {
		t.Fatal(err)
	}
	seen = nil
	cleanupErr := errors.New("cannot sync directory after deletion")
	oldSync := syncJournalDirectory
	t.Cleanup(func() { syncJournalDirectory = oldSync })
	fail := true
	replaceReserveSpace(t, func() bool { return fail })
	syncJournalDirectory = func(path string) error {
		if path == l.machineDir && fail {
			return cleanupErr
		}
		return oldSync(path)
	}
	if err := l.Append(entry, testEntryOptions(2)); !errors.Is(err, cleanupErr) || l.ActivePath() != "" {
		t.Fatalf("cleanup: %v active=%q", err, l.ActivePath())
	}
	if len(seen) != 2 || seen[0].Type != LogLifecycleArchived || seen[1].Type != LogLifecycleDeleted ||
		len(seen[1].DeletedPaths) != 1 || seen[1].DeletedPaths[0] != seen[0].ArchivedPath {
		t.Fatalf("cleanup events=%+v", seen)
	}
	fail = false
	if err := l.Append(entry, testEntryOptions(2)); err != nil {
		t.Fatal(err)
	}
	requireIndexedEntries(t, l.ActivePath(), 1)
}
