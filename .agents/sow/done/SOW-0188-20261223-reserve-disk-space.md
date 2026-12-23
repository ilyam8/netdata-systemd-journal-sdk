# SOW-0188 - Reserve Disk Space Before A Writer Changes A File

## Status

Status: completed

`completed` is the successful terminal status. `done` is a directory name, not a status value. Do not use `Status: done` or `Status: complete`.

Sub-state: implemented and reviewed, including Go reader cleanup during FIELD enumeration.

## Requirements

### Purpose

A full disk must not end the process that writes a journal. The writer reports
the error, keeps its file valid, and records again once there is space.

### User Request

The user asked for a fix of the crash that a full disk causes in Netdata's
`go.d.plugin`, in two parts: reserve the space before an append changes
anything, with an answer for file systems where `fallocate` is missing or does
not help and for macOS, FreeBSD and Windows; and let a stream go on after a file
that cannot be repaired. The user approved the design on 2026-12-23. The second
part belongs to Netdata's `eventjournal` package; this SOW covers the SDK.

### Assistant Understanding

Facts:

- Up to `0.11.0` both writers grew a file by setting its size and mapping it.
  The new blocks had no storage. On a full file system the first write to such a
  block raises SIGBUS, which ends the process; Go cannot recover from it without
  `debug.SetPanicOnFault`.
- Reproduced on a full tmpfs with the Go writer, with Netdata's SNMP trap and
  Plan History journals, and with the Rust writer (`Bus error`, exit 135).
- The interrupted append leaves an inconsistent file that strict verification
  rejects, so a consumer that verifies before opening cannot open its stream
  again.
- systemd allocates with `posix_fallocate_loop` before it declares the arena
  (`journal_file_allocate`), and reports ENOSPC to its caller.

Inferences:

- Copy-on-write file systems can still fault on a rewrite of reserved blocks.

Unknowns:

- None that block the work.

### Acceptance Criteria

- An append, a creation and an append-open on a full disk return an ordinary
  error, change nothing, and succeed later without reopening. Verified by mocked
  refusals at every growth step in both languages and by a real full tmpfs, ext4
  and XFS.
- Files stay byte-identical with systemd v260.1. Verified by
  `run_byte_identity.py --final-state all` and by a file that grows several times.
- Live readers of both languages and stock readers are unaffected. Verified by
  the live feature, live growth, lock and directory matrices.
- Go keeps the process alive when a mapped write still faults, and
  `VerifyIndex` does not call a file damaged that it could not read. Verified by
  unit tests.
- No material regression of the append path. Verified with `writer_core_bench`.

## Analysis

Sources checked:

- `go/journal/{writer,writer_init,mmap_unix,mmap_other,log,root_retention,verify_index,verify_source}.go`
- `rust/src/crates/journal-core/src/file/{mmap,file_mut,writer}.rs`
- `rust/src/crates/journal-log-writer/src/log/{mod,startup,root_retention}.rs`

Current state:

- Both writers already bound the space an entry can need before they change the
  file (SOW-0156, `ErrJournalFileFull`). That bound is the size to reserve.

Risks:

- Allocation must not change the bytes of a file, or byte identity breaks.
- The Rust writer maps windows and used to extend the file for a window rather
  than for an entry; growth must follow the entry.

## Pre-Implementation Gate

Status: ready

Problem / root-cause model:

- `ftruncate` plus `mmap` creates blocks without storage, and the first write
  finds the disk full at a point where no error can be returned.

Evidence reviewed:

- Reproductions above; `systemd/systemd @ v260.1`
  `src/libsystemd/sd-journal/journal-file.c` (`journal_file_allocate`).

Affected contracts and surfaces:

- Go: errors of `Append*`, `Create`, `Open`, `NewLog`; new
  `RootRetentionFileError`; error classes of `VerifyIndex`; when
  `LogLifecycleArchived` is emitted.
- Rust: errors of `add_entry*`, `create`, `open_for_append`, `Log`; when
  `LogLifecycleEvent::Archived` is emitted. No public type changes.
- Disk use: an active file occupies its whole size.

Existing patterns to reuse:

- `boundEntryGrowth` / the Rust entry bound, `ensureArenaSize`, the pre-mutation
  error contract of `ErrJournalFileFull`, test hooks that replace a function.

Risk and blast radius:

- Every writer. File format, reader behavior and public signatures are unchanged.

Sensitive data handling plan:

- Tests use synthetic identities only.

Implementation plan:

1. Go: reserve before mutation, all-or-nothing growth, creation and append-open,
   release at archive, fault backstop, verification error classes.
2. Rust: the same without the fault backstop and the error classes.
3. Docs, spec, validation recipe.

Validation plan:

- Unit tests with mocked refusals; a real full disk on tmpfs, ext4, XFS and
  Btrfs; counter-checks without the reservation; interoperability matrices;
  benchmark; cross builds.

Artifact impact plan:

- AGENTS.md: unaffected; no workflow change.
- Runtime project skills: `project-journal-compatibility` recipe for a full disk
  and the live growth note.
- Specs: `product-scope.md`, writer target and recovery contract.
- End-user/operator docs: `docs/Writer-APIs.md`, `docs/Indexed-Snapshots.md`,
  `docs/Go-API.md`, `docs/Rust-API.md`.
- End-user/operator skills: none exist for the writer.
- SOW lifecycle: single SOW.
- SOW-status.md: entry added.

Open-source reference evidence:

- `systemd/systemd @ v260.1`, `src/libsystemd/sd-journal/journal-file.c`.

Open decisions:

- None.

## Implications And Decisions

Decided by the user on 2026-12-23 (option A in each case):

1. Reserve the space of a whole entry before any mutation, in both languages, in
   the existing 8 MiB steps. A full disk is a plain error; writer and file stay
   usable.
2. Storage comes from `fallocate` (Linux), `F_PREALLOCATE` (macOS) and
   `posix_fallocate` (FreeBSD), and from written zeros where that is not
   supported. Windows needs only the order of operations.
3. Archiving releases the unused end of the allocation on Linux.
4. Go only: turn a remaining memory fault in the mapping into `ErrWriterFailed`.
   Rust has no equivalent without a process-wide signal handler, so this is a
   recorded exception to Go/Rust parity.
5. Go only: `VerifyIndex` and the root inventory separate damage from errors of
   the operating system and from unknown formats, because Netdata sets damaged
   files aside and must never do that to a healthy one.

Not included: deleting old archives because the disk is full, repair of damaged
files, and protection against power loss.

## Plan

1. Go writer and verifier, with tests.
2. Rust writer and log writer, with tests.
3. Parity and compatibility matrices, benchmark, cross builds.
4. Docs, spec, recipe, independent review.

## Implementation And Review Plan

Implementation:

- One owner for both languages.

Reviewers:

- Whole-SOW self-review after local validation; tests are the gate. The user's
  task also asks for one independent read-only review.

Repository boundary block for every external-agent prompt:

```text
CRITICAL REPOSITORY BOUNDARY:
- Do not make changes outside this repository for any reason.
- Repository path: current repository root.
- You may inspect external references read-only when the task requires it.
- Write, edit, delete, move, reset, checkout, install, generate, cache, or format nothing outside this repository.
- The only write exception outside the repository is /tmp.
- Prefer .local/ inside this repository for scratch work, generated temporary files, cloned references, logs, and working notes.
```

Failure handling:

- Failures are recorded in the execution log and fixed before the SOW closes.

## Execution Log

### 2026-12-23

- Go: new `reserve*.go`, `release_other.go`, `arena_fault.go`; `appendPayloads`
  reserves the bound of the entry before `appendMutated` can be set; `remap`
  reserves, resizes, maps the new range and only then drops the old one; `Create`
  removes a file it cannot initialize; `Log` applies retention before one retry.
- Go uses the `syscall` package for allocation, so the `journal` package gets no
  new dependency; the fixture generator builds it with the direct requirements
  only and caught the first version, which imported `golang.org/x/sys`.
- The fault guard sits in a wrapper of the append function. Inside it, the extra
  deferred call cost 7 to 8 percent on small rows; as a wrapper it costs 1 to 3.
- Rust: new `reserve.rs`; `WindowManager::grow`; a writable window extends the
  file only for a range past its end; `Log` splits archive and creation so that a
  failed creation leaves the archived file with its own event.
- Three existing Rust tests and one Go test pinned the old temporary growth and
  now assert that the file has storage before the header declares it.
- `run_live_growth.py` asserted a physical size of 4 MiB at its "prepared" stage
  and already failed on the unchanged `v0.11.0` tree, because the writer reads
  every field before it changes the file. It now asserts the full step.
- Go readers: opening a file and the Netdata query code close the file and its
  mapping also when a panic passes through. A caller that recovers a memory
  fault would otherwise keep the space of a deleted file on a full tmpfs.
- Go `VerifyIndex` keeps bit sets instead of a map of every object. A consumer
  verifies the active file when it starts after an unclean exit. For a 200 MB
  file that took 882 MB of heap, enough for a small host to kill the process
  again. It now takes 49 MB. Rules and results are the same. The Rust verifier is
  unchanged: no caller verifies large files at its start.

## Validation

Acceptance criteria evidence:

- Full disk is an ordinary error: `TestAppendSurvivesFullDiskAtEveryGrowth`,
  `TestAppendUsesRemainingSpaceOnFullDisk`, `TestCreateOnFullDiskLeavesNoFile`,
  `TestOpenOnFullDiskChangesNothing`, `TestLogRecordsAgainAfterFullDisk` and their
  Rust counterparts in both `disk_full_tests.rs`. Without the reservation these
  Go tests and four Rust core tests fail, and the unchanged Rust writer dies on a
  full tmpfs with `Bus error`.
- Real full disk: `TestLogOnRealFullFileSystem` and
  `log_on_a_real_full_file_system` pass on tmpfs, ext4 and XFS. On Btrfs the Go
  writer returns `ErrWriterFailed` and the process goes on.
- Byte identity with systemd v260.1: `run_byte_identity.py --final-state all`
  equal in the online, offline and archived states; a 64 MiB file with 40,000
  entries, 700 field names and 3 MiB values is identical for systemd, Go and Rust.
- Readers: live feature matrix 18 of 18, live growth, lock, compact, compression,
  directory, mixed directory, verify and root retention parity pass.
- Fault and error classes: `TestMemoryFault*`, `TestQueryClosesFilesAfterMemoryFault`
  (one file stays open without the change), the `VerifyIndex` and root inventory
  tests.
- `VerifyIndex` memory: peak heap 882 MB before and 49 MB after for 200 MB with
  416,000 entries; 1.7 s before and 1.1 s after. The test
  `TestVerifyIndexMemoryIsSmallerThanTheFile` fails with the previous code
  (55 MB for a 12 MB file).
- The previous and the new Go verifier gave the same class of result for 271,454
  changed files (`VerifyIndex`, 217,403 damaged) and 155,508 (`VerifyFile`,
  119,937 damaged). The changes hit header fields, hash buckets, links, counts and
  array items of regular, compact, compressed, one-entry and empty journals.
- Append cost, 100,000 rows, best of 7: Go -0.3 to +3.2 percent in seven of
  eight workloads, about 50 to 100 ns per entry; the eighth was noisy (best +6.1,
  median -3.5 percent). Rust, best of 5: -2.2 to +0.1 percent.

Tests or equivalent validation:

- `cargo test --locked --workspace --no-fail-fast`: 831 tests pass.
- `go vet ./...`, `go test ./...` on macOS and Linux: pass. On Linux in a 5 GiB
  container the existing subtest
  `TestRootLogArchivesActiveFileItCannotExtend/beyond-4gib` is killed for memory
  when it runs after the others, with and without this change; it passes alone.
- `go build ./journal` for Linux (amd64, arm, 386, riscv64), FreeBSD (amd64, 386,
  arm64), Windows, OpenBSD and macOS; `cargo check` of both writer crates for
  Windows, macOS, FreeBSD and NetBSD. `F_PREALLOCATE` ran in Go on macOS;
  `posix_fallocate` on FreeBSD and the Rust writer on macOS were only compiled.
- `cargo fmt --check`, `tests/docs/check_wiki_docs.py`,
  `tests/docs/verify_examples.py`: pass.

Real-use evidence:

- Netdata's `go.d.plugin`, built with this branch, with two journals and an
  unrelated collector on full tmpfs, ext4 and Btrfs volumes: the process stays,
  the other collector keeps its rate, both journals record again by themselves,
  and every file is valid without sequence gaps. The build with `v0.11.0`
  restarted 65 times on tmpfs and left 16 invalid files.
- The same plugin restarted while the volume is full (Btrfs and tmpfs): both
  journals record again when there is space.
- `kill -9` at full write speed: 27 kills of the plugin and 180 in Netdata's
  package test. The next writer always recorded.

Reviewer findings:

- One independent read-only review of this branch and of the Netdata change that
  uses it. It found no crash, no partial entry, no difference in the results of
  `VerifyIndex` on another 387,594 changed files, and identical bytes from the
  old and the new Go writer after 70,000 entries (regular, compact, sealed).
- Near a growth step the file is one 8 MiB step larger for a few appends, because
  the arena grows for the bound of the entry. Kept: the reservation needs it.
  Recorded in the product scope.
- It measured 2 to 3 percent for an append on macOS and 1 to 2 percent on Linux.
- The two blocking findings were in the Netdata change and are fixed or decided
  there.
- After the review the text of `ErrWriterFailed` with its cause became one line,
  because consumers log it. `errors.Is` works as before.

Same-failure scan:

- `grep -rnE "Truncate\(|set_len\(" go/journal rust/src/crates`: outside tests, a
  mapped file grows only through the reservation. The other callers truncate an
  empty file, restore a size, or set the declared size again. The exception is
  the unpublished legacy writer in `rust/src/crates/jf`, tracked by SOW-0098.

Sensitive data gate:

- Tests, docs and this SOW contain synthetic identities only.

Artifact maintenance gate:

- AGENTS.md: no update needed; no workflow or boundary changed.
- Runtime project skills: `project-journal-compatibility`
  `references/validation-recipes.md` (live growth note, full disk recipe).
- Specs: `.agents/sow/specs/product-scope.md`.
- End-user/operator docs: `docs/Writer-APIs.md` (Full Disks),
  `docs/Indexed-Snapshots.md`, `docs/Go-API.md`, `docs/Rust-API.md`.
- End-user/operator skills: none affected.
- SOW lifecycle: completed and moved to `done/`.
- SOW-status.md: updated.

Specs update:

- Writer reservation contract, storage sources, Go-only fault handling, and the
  error classes of strict verification.

Project skills update:

- Recipe for a real full disk and the corrected live growth note.

End-user/operator docs update:

- See the artifact gate.

End-user/operator skills update:

- None affected.

Lessons:

- See Lessons Extracted.

Follow-up mapping:

- See Followup.

## Outcome

A full disk is an ordinary error for the Go and the Rust writer. The file stays
valid, and the writer works again when there is space. Where a reservation is not
enough (copy-on-write file systems, a failing disk), the Go writer returns
`ErrWriterFailed` and the process goes on.

## Lessons Extracted

- `fallocate` does not protect a mapped write on a copy-on-write file system.
  Test Btrfs separately, also a writer that opens an existing file while the
  volume is full: it fails with a fault, not with ENOSPC.
- A verifier that a consumer runs at its start needs a memory budget, not only a
  time budget.

## Followup

- Not part of this SOW, waiting for a user decision that is requested with the
  pull request: a rename before every deletion (Windows Server 2016 keeps the
  name of a deleted file while it is in use), and long paths on Windows with the
  path in the error.
- Rust has no fault protection and keeps the memory use of its verifier: accepted
  by user decision for this SOW. No Rust consumer verifies large files at start.
- `go vet` for 32-bit targets rejects `header_append_target_test.go`, with and
  without this change. The package itself builds there. Report with the pull
  request.

## Regression Log

None yet.

Append regression entries here only after this SOW was completed or closed and later testing or use found broken behavior. Use a dated `## Regression - YYYY-MM-DD` heading at the end of the file. Never prepend regression content above the original SOW narrative.

## Regression - 2026-12-23

The user requested fixes for all four pre-merge findings on `18f04e9d`,
regression tests, a design review before implementation and a fresh pre-merge
review. The scope remains the paired SDK writers.

- Array growth adds the full entry estimate after writing DATA and ENTRY.
  Four small entries followed by a 20 MiB entry take 48 MiB instead of 24 MiB.
  With a 32 MiB root budget, closing the Go log deletes its only archive.
- When preallocation and hole reporting are unavailable, append-open accepts
  existing sparse files. The portable fallback left only 64 KiB of an 8 MiB
  journal backed on tmpfs.
- If successor creation fails, retention can delete the outgoing file before
  its lifecycle notification. Existing tests separated expiry from rotation.
- Rust reserves space before applying field policy. Large rejected fields can
  grow the file or prevent accepted fields from fitting. The field tests used
  small values and checked only published rows.

Validation will cover entry-array boundaries, retained files, sparse reopen,
creation retries with expiry, rejected and filtered fields, disk exhaustion,
Go/Rust compatibility and the existing writer tests. All fixtures are synthetic.

### Regression design and decision

The requested independent design review checked both publication loops,
fallback I/O, seal handling and lifecycle ownership before implementation.
Use the current aligned offset plus the proposed array and a minimum array
for each remaining normalized link. Keep the whole-entry estimate only for
the initial reservation. Existing-range fallback reads bounded chunks and
writes their exact contents back before mapping. Hole reports cannot prove
storage. This adds linear I/O when native reservation is unsupported.
Rust validates and filters before estimating, reserving or evolving seals.

The user chose A. A failed first successor attempt emits Archived(Rotation)
before retention can delete that file. A successful retry emits
Created(Rotation). Immediate success still emits Rotated. This keeps the
outgoing archive eligible in normal retention order. An unsafe failure still
reports the finalized archive and stops without retention or retry.

### Regression validation and pre-merge review

The four original failure modes reproduced at `18f04e9d`. The previous
growth tests checked small rows or a growth step without simultaneous
index growth. The sparse tests ran on systems with native allocation or
useful hole reporting. The rotation tests had no expired outgoing file.
The Rust validation tests checked small inputs and two tests deliberately
relied on late validation as a way to interrupt publication.

- Both layouts and both writers now keep six rows and one 24 MiB archive
  under the 32 MiB root budget. The fifth row contains a 20 MiB value.
  Both DATA posting lists grow on row six. Exact-fit and one-byte-over
  tests cover zero, one and two remaining links. The full-disk loops use
  two shared fields and verify the resulting index after space returns.
- Both portable existing-range implementations back a sparse file without
  changing bytes. A read-only descriptor and a short range read fail.
  On Linux a Go test build using the generic Unix allocation backend
  opened a sparse journal with 36 MiB of ballast on a 40 MiB tmpfs.
  It returned ENOSPC, preserved all bytes, then reopened successfully after
  releasing the ballast and verified the index after a fourth append.
  Both normal writers also passed their real full-tmpfs tests.
- A failed first creation reports the completed archive while it still
  exists in chain, strict and root modes. One and two refusals cover both
  retry outcomes. An uncertain successor stops further mutation. Review
  caught two related Go cases. Preserve the recovery path if the unfinished
  file could not be removed, and expose no tentative path on cleanup error.
  A directory sync failure after unlink used to suppress the deletion event.
  A failing test confirmed this and the fix reports completed deletions
  before returning the original cleanup error, as Rust already does.
- The Rust direct writer filters before counting fields, including across
  the stack and heap collection paths. Raw framing has one validator shared
  with the log writer. A refused reservation cannot mask malformed input or
  block a valid row with a large dropped field. Late invalid input leaves
  bytes and seals usable. Two tests which previously relied on streamed
  validation now exercise real failure after DATA publication using a
  broken index, including close and drop. The existing four mutation-stage
  poisoning tests still pass.

Validation of the corrected branch:

- Go vet and full Go tests on Linux and macOS, focused Go race tests on
  macOS, and nine focused Go tests on each of Windows Server 2016 and 2022
  passed. The Windows checks exercised the shared writer and lifecycle
  code. Rust runtime tests ran on Linux. No Windows Rust run was made.
- The locked Rust workspace passed 836 tests as an unprivileged user with
  the required UTF-8 test locale. Go formatting, rustfmt for all changed
  files, the duplication check, 16 wiki pages and 39 examples passed.
- `run_byte_identity.py --final-state all` matched all three writers in the
  online, offline and archived states. Two additional 14-row fixtures with
  a 6 MiB value at row five or six and later 3 MiB values produced identical
  32 MiB files in all three writers. Stock verification passed for all six
  files. Reference: systemd/systemd @ c0a5a2516d28601fb3afc1a77d7b42fcfe38fced,
  v260.1, built with the repository dataset ingester.
- The live feature matrix passed 18/18 with systemd 257.13, live growth
  passed 20 observations, locks passed 4/4 and the directory matrix passed.
- Go journal cross-builds passed for FreeBSD amd64 and 386, OpenBSD amd64,
  Linux arm64 and 386, and Windows amd64. An extra NetBSD amd64 check failed
  on the missing syscall.SYS_MSYNC constant in mmap_unix.go on both
  `8b121f5f` and this branch. This is a pre-existing portability issue
  outside the reservation change. The earlier ext4, XFS and Btrfs evidence
  above was not repeated for this correction.

Performance and review disposition:

- On macOS eight warm Go append-opens of a 24 MiB file averaged 3.96 ms
  with the bounded fallback and 0.116 ms with the old hole probe. The
  fallback does one full read and write only when no native existing-range
  reservation is available. The archive-only path still bypasses it.
  The fallback tests require complete I/O even if the file appears dense.
- Alternating Go writer_core_bench runs against the original PR used 32
  mixed-cardinality fields. Initial macOS medians varied by layout from
  -10% to +9%. With publication disabled and a single CPU or Go scheduler
  thread, 12 measured pairs per layout showed opposite directions across
  platforms. Linux regular and compact throughput changed +5.1% and -5.1%,
  macOS -4.8% and +4.4%. These noisy timings establish no consistent change
  or precise performance bound. The loop counts remaining links with one
  decrement per normalized item. Only growth computes the byte allowance.
- Rechecked the PR against `8b121f5f`, including all three array expansion
  paths in each writer, sealed and filtered writes, both mapping and
  archive-only paths, retry safety, retention accounting, verifier error
  classification and lifecycle ordering. No additional blocking finding.
  The existing copy-on-write and Windows follow-ups above remain unchanged.
- Updated the writer guides, API comments, product scope, compatibility
  recipe and status ledger. The workflow, command surface and reader
  contracts did not change. No AGENTS, README, CLI help or reader guide
  change is needed. The new tests use synthetic records. No host identities,
  credentials, private paths or raw logs are included. The open-state SOW
  audit reported SOW initialization complete and clean.

## Regression - 2026-12-23

A query can fault before its caller installs reader cleanup. The earlier test truncates during row exploration,
after FIELD enumeration. A Netdata reproduction with four pre-enumeration truncations left four mapped files.
The user requested correction of this failure and regression coverage. The existing Go-specific fault handling
decision applies. Rust uses scoped ownership and needs no change for a Go panic crossing a Go reader.

### Regression plan

Give one per-file scope ownership of the reader before any mapped FIELD access and retain explicit close error
reporting. Verify an actual truncated reader at this boundary, the original late fault test and other opens
in go/journal/netdata.go. Run Go journal and consumer tests and audit the SOW. No file, format, query or Rust
API changes. Check for additional vulnerable reader lifetimes, keep synthetic data only and retain the prior
interoperability evidence for unchanged I/O. Review locally and commit before integration.

### Regression validation

- A real mapped journal truncated between open and FIELD enumeration left an open descriptor and an 8 MiB mapping
  before the fix. With cleanup registered before enumeration, the new test observes a memory fault, matching map
  and unmap counts, zero mapped bytes and a closed descriptor. The later row-exploration fault test still passes.
- Go on macOS arm64 passed go test -count=1 -race ./... and go vet ./... from go/. After preserving the original
  page stop check on a skipped file, the Netdata and query cleanup tests passed again under the race detector
  and vet passed. The production duplication check found no new duplication.
- Self-review covered progress, file selection, early returns, close errors and other reader opens in netdata.go.
  Each mapped access is now within the reader cleanup scope. No new runtime host interactions or dependencies.
  The change only concerns Go resource lifetime on panic. Existing interoperation evidence for the unchanged
  journal format, writer and reader output still applies. No Rust changes or new follow-ups.
- Updated product scope and SOW status. No workflow, skill, CLI or documented usage change requires edits to
  AGENTS.md, project skills, README, guides or help. Fixtures are synthetic. No private information is recorded.
  The SOW audit reported SOW initialization complete and clean.
