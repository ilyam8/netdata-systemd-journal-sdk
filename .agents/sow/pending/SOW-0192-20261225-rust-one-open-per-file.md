# SOW-0192 - Rust Query Rows With One Open Per File

## Status

Status: open

Sub-state: tracked from SOW-0191; not activated.

## Requirements

### Purpose

A page of a Rust Netdata query costs what its rows cost, and holds every row that
the scan selected. This closes the gap to Go that SOW-0191 left.

### User Request

Decision D1 of SOW-0191, by the user on 2026-12-25: Go ships first, Rust follows
later.

### Assistant Understanding

Facts:

- `expand_located_row_payloads` in `rust/src/journal/src/netdata.rs` opens the
  file for each row and calls `seek_cursor`, which searches by time.
- Measured with the release build on files of 109 MB: about 0.8 ms for each row
  of an uncompressed file. A `.journal.zst` file is decompressed again for each
  row, about 0.45 s.
- In an intact file whose clock was set back, rows are left out with
  `no entry at current position`: 3 of 7 rows in the test file.
- Rust leaves out a row that it cannot read. Go keeps it without fields.

Unknowns:

- Whether Rust should keep an unreadable row as Go does. This changes the
  response and needs a decision at activation.

### Acceptance Criteria

- A page opens each of its files once, one at a time.
- Rows of a file whose clock was set back are complete.
- A row never shows the fields of another entry after a rotation.
- Go and Rust give the same answers for the test files of SOW-0191.

## Analysis

Pending activation. SOW-0191 has the Go design: the row records the file ID and
the entry offset, and the entry is read there.

## Pre-Implementation Gate

Not started.

## Implications And Decisions

None yet.

## Plan

Pending activation.

## Execution Log

Not started.

## Validation

Pending.

## Outcome

Pending.

## Lessons Extracted

Pending.

## Followup

None yet.
