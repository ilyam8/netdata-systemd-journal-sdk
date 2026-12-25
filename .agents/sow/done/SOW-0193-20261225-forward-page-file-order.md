# SOW-0193 - Forward Pages Over Overlapping Files

## Status

Status: completed

Sub-state: validated overlapping files and tied page boundaries in Go and Rust.

## Requirements

### Purpose

A user who pages through Netdata logs sees every stored entry, in both
directions, whatever the files of the queried sources look like.

### User Request

On 2026-12-25 the user asked to fix the skipped rows in Go and Rust. They were
found while checking SNMP trap logs of several trap jobs in Netdata.

### Assistant Understanding

Facts:

- Forward `data_only` pages without `delta` and `tail` can leave out rows of a
  file that starts earlier than another file and ends later. The next page
  starts after them, so paging never returns them.
- It happens with a correct clock. It needs files that overlap in time, such as
  those of two Log chains, one with a rotation or a restart.
- Backward pages, full answers, `delta` and `tail` are not affected.

Unknowns:

- None.

### Acceptance Criteria

- Forward and backward pages return the rows that the stored entries require.
- A page does not read a file whose entries are all beyond a full page.
- Go and Rust give the same pages.

## Analysis

Sources checked:

- `go/journal/netdata.go`, `rust/src/journal/src/netdata.rs`, both Explorer
  row selections, `systemd-journal-plugin-facets.md` and `product-scope.md`.
- `netdata/netdata @ cebcf39e57`,
  `src/collectors/systemd-journal.plugin/systemd-journal-execute.h:490-500`:
  the C plugin uses the first entry time only to select files for the window.
  It has no such early stop.

Risks:

- Reading more files than needed would slow down forward pages.

## Pre-Implementation Gate

Status: ready

For the duplicate timestamp regression, follow the dated plan below.

Problem / root-cause model:

- The files of a query are in the order of their last entries. After each file,
  a full page ended the loop when the next file could not add rows to it.
- For backward pages this is right: later files end even earlier. For forward
  pages the decision uses the first entry, and the order says nothing about it.
  A long file that starts early can follow a short one that starts late.
- Present since the Netdata function wrapper was added (2a23b41f in Go).

Affected contracts and surfaces:

- Rows of `data_only` pages, and `_journal_files.matched` for them. No change to
  request or response fields, public types, file format or caches.

Existing patterns to reuse:

- The header times and the slack of each file, already collected for the order.

Risk and blast radius:

- The Netdata Logs queries of both SDKs. A wrong decision would lose rows, so
  pages are compared with answers computed without the SDK.

Sensitive data handling plan:

- Synthetic journals only.

Implementation plan:

1. Decide before each file whether it can add rows to a full page, and leave
   out only this file. This removes the decision about the files after it.
2. Test paging over overlapping files, and the number of files read, in both
   languages.

Validation plan:

- The failing tests first, both suites, and random histories compared with
  computed pages and between the languages.

Artifact impact plan:

- Specs: the paging rules of the plugin spec. Both status ledgers.
- No change to `AGENTS.md`, project skills or the guide: they do not describe
  the file loop, and the documented paging contract now holds.

Open-source reference evidence:

- See Analysis.

Open decisions:

- None. Go and Rust change together.

## Implications And Decisions

No user decision was needed. Sorting forward files by their first entries would
also have allowed the early stop, but not with a different slack for each file.

## Plan

Follow the two steps in the gate.

## Execution Log

### 2026-12-25

- Added the tests. Both failed: the rows of the long file at 4 and 50 seconds
  were never returned.
- Replaced the check of the next file with a check before each file. The last
  row of a full page is its boundary, because merged rows are in page order.

## Validation

Acceptance criteria evidence:

- `TestNetdataForwardPagesReadALongFileAmongShortOnes` and
  `netdata_forward_pages_read_a_long_file_among_short_ones` return all rows.
  The first page reads two of four files.
- Random histories of one to four Log chains with rotations, 240 histories and
  2,168 files, against pages computed from the written entries. Go: 0 of 1,456
  pages by timestamp and 0 of 1,920 by observed time differ. Before: 78 and 114.
- Rust on 120 of these histories: 0 of 744 pages differ, before 38. All 960
  pages equal those of Go.

Tests or equivalent validation:

- `go vet ./journal`, `go test -count=1 ./...`, and
  `go test -race -run 'Test(Netdata|QueryCloses|Explorer)' ./journal` passed.
- `cargo test --locked -p systemd-journal-sdk` on Linux x86_64 with Rust 1.91:
  270 passed. Formatting passed. Clippy reports the same number of warnings for
  `netdata.rs` as before.
- `tests/netdata_function/run_anchor_regression.py` passed its four scenarios
  for both wrappers.

Real-use evidence:

- Netdata's SNMP trap writer and Logs Function, two jobs for 20 hours, one of
  them restarted: pages of newer rows left out 59 to 69 of 120 rows of the quiet
  job. With this change they left out none. PostgreSQL Plan Changes showed 9 of
  11 rows, now 11.

Performance:

- A skipped file costs two comparisons and is not opened. A page reads more
  files than before only where another file can hold rows of the page.

Reviewer findings:

- Self-review covered deadlines and cancellation: a file that is left out does
  not mark a full page as partial, as before. An unreadable file has no first
  entry time, so a forward page still tries it.

Same-failure scan:

- No other loop decides about later files. The stop inside one file and the one
  of `delta` queries look only at entries of that file.
- In the default mode, rows with a delayed `_SOURCE_REALTIME_TIMESTAMP` are
  taken from one file in journal order. This is the known limit of that mode.
  Observed-time paging does not have it. Not changed.

Sensitive data gate:

- Synthetic data only. No private paths or identifiers.

Artifact maintenance gate:

- Updated `systemd-journal-plugin-facets.md` and both status ledgers. Reasons
  for the other artifacts are in the gate above.

## Outcome

Forward pages return every row of files that overlap in time.

## Lessons Extracted

An early stop is only valid for the key that orders the list. Test paging with
several chains and rotations: one chain never shows this.

## Followup

None in this repository. Netdata gets the fix when it updates its dependency.

## Regression - 2026-12-25

The user requested a separate fix commit on PR #40 for both SDKs, with
regression tests. At 2516dc61, forward `data_only` paging with `last=2`
returns six of seven rows from four journals. The base returned all seven.
The new loop can skip a distant file and merge another overlapping one.
Every merge adjusts duplicate timestamps for display. In the next merge
the adjusted row falls outside its original boundary group and the
exclusive anchor then prevents it from returning on the next page.

The original test used distinct timestamps. The existing tie tests did
not exercise a subsequent merge after adjusting a same-file duplicate.

Plan and risk

- Reproduce the loss through real queries in both SDKs. Include forward
  and backward pages and check the existing display adjustment.
- Keep the original timestamps for sorting, retaining the entire boundary
  group and deciding which files to scan. Apply the existing adjustment
  once after the last merge. Preserve file filtering, cursor semantics,
  the response shape and the public API.
- Validate the Go suite, query race tests, Rust SDK, cross-language page
  walks, anchor scenarios, formatting, duplication and audit. Use synthetic
  data only. Review the paging spec and ledgers. Delayed source timestamps
  beyond the learned slack are independent of this regression.

Fix and validation

- Go and Rust now adjust same-file display timestamps once when the file
  loop ends. The merge and file eligibility checks use the original row
  times. This removes a pass over retained rows at each intermediate
  merge without changing reader lifetime or adding storage.
- The new on-disk tests in both SDKs use four files with three rows tied
  at 10 seconds, two in the same file. Before the fix each test returned
  six of seven rows. Both now pass, including the one-microsecond
  display adjustment in each direction.
- The two Function wrappers returned all seven distinct messages exactly
  once for forward pages of two and backward pages of three in full,
  `data_only` and delta queries. Across eight page walks the SDKs agreed
  on all 23 pages, including the original long-file case. Both passed
  all four scenarios in `tests/netdata_function/run_anchor_regression.py`.
- From `go/`, `go test -count=1 ./...`, `go vet ./journal` and
  `go test -race -count=1 -run 'Test(Netdata|QueryCloses|Explorer)' ./journal`
  passed. On Linux arm64, `cargo test --locked --offline -p systemd-journal-sdk`
  passed all 271 tests. Formatting, whitespace and duplication checks passed.
- Self-review found one production adjustment call per language after all
  merges. File eligibility, anchor comparisons and payload reads keep
  their existing owners. No process or host access was added. The tests
  use synthetic entries and the evidence contains no private data.
- Clarified the final adjustment in `systemd-journal-plugin-facets.md`
  and updated both ledgers. The existing public paging contract and
  workflow are unchanged, so the README, guide, help, project skills and
  `AGENTS.md` need no change. The SOW audit reported
  `SOW initialization complete and clean`. No open findings remain for
  this regression.
