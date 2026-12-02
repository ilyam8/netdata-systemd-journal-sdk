# SOW-0179 - Release Go journal writer resources on failed directory open

## Status

Status: completed

Sub-state: Validated SDK backport from `go/v0.10.0` for Netdata PR #25137.

## Requirements

### Purpose

Make failed Go directory-writer construction release resources before returning to callers that retry journal activation.

### User Request

The user approved the SDK constructor fix, the Netdata pin update, and validation of SNMP and DEM under Netdata Step 07 decision D07-5.

### Assistant Understanding

The legacy eager or recovered path may already own a file and arena when initial retention fails. The nil result leaves the caller without a cleanup handle. Rust retains ownership of its scoped `Log` across the equivalent early return.

### Acceptance Criteria

- Return the original retention failure and synchronously release the acquired file and mapping on every failed Go construction.
- Preserve archive contents, layout, and successful construction and retention behavior. Removal of the injected failure allows a subsequent open and append.
- Keep the backport limited to the constructor ownership fix and its acceptance evidence. The consuming Go module revision is managed by Netdata Step 07.

## Analysis

`go/journal/log.go` opens or creates a writer before `enforceRetentionOnOpen`. A repeated Netdata probe left three active-file mappings resident after three failed retries and garbage collection. `go/journal/writer.go` already provides `release` for closing an arena and descriptor without a header write or sync. Root retention has a separate fatal-error cleanup that should follow the same ownership rule.

## Pre-Implementation Gate

Status: ready

Problem / root-cause model: `NewLog` acquires resources before all fallible startup work completes, but only gives the caller an owner when startup succeeds.

Evidence reviewed: `go/journal/log.go`, `writer.go`, `log_retention.go`, `log_retention_policy_test.go`, Rust `journal-log-writer/src/log/mod.rs`, and Netdata Step 07's repeated failed-open probe.

Affected contracts and surfaces: Go high-level directory writer construction, legacy retention, root retention fatal startup errors, and consumers that retry opening a directory.

Existing patterns to reuse: `Writer.release`, the existing legacy retention artifact hook, and synthetic append and journal-loopback fixtures.

Risk and blast radius: Cleanup executes only after failed construction. Published `Log` lifecycle and on-disk retention policy are unchanged.

Sensitive data handling plan:

- Use synthetic events and transient directories. Record no real payloads, machine IDs, credentials, or workstation paths.

Implementation plan: Establish a failing Linux resource regression, consolidate cleanup at the Go constructor boundary, then validate and pin the resulting revision from Netdata.

Validation plan: Check file descriptors and memory maps during and after a synthetic failed open, retry and append, run Go SDK and systemd reader tests, audit the Rust ownership path, and self-review the complete backport.

Artifact impact plan: Record the ownership guarantee beside the Go directory writer API and in the product spec. Project and operator skills stay applicable. Update `.agents/sow/SOW-status.md` when work changes state.

Open-source reference evidence: `netdata/systemd-journal-sdk @ 288efe015c450b0639292ea6e0677764a391337d`, `go/journal` and `rust/src/crates/journal-log-writer`. `netdata/netdata`, PR #25137 and local commits `41f0f6c24d` and `48ec8ed70b`, `src/go/plugin/go.d/pkg/eventjournal` and `collector/snmp_traps`.

Open decisions: The user approved the fix and pin under D07-5.

## Implications And Decisions

1. Fix cleanup in the SDK. A caller cannot clean up the private writer via a nil `Log`.
2. Backport to the current pinned baseline to exclude unrelated changes after the SDK release.

## Plan

1. Reproduce the failure on the baseline and ensure the test exercises the acquired writer.
2. Fix constructor ownership, document it, and verify compatibility and retry.
3. Provide the fixed revision for the Netdata pin and record downstream evidence in Step 07.

## Implementation And Review Plan

Implementation: Go journal writer, targeted Linux regression, and an ownership contract update.

Reviewers: Whole-deliverable self-review per SDK instructions.

Failure handling: Inspect the original retention error and cleanup result. Stop publication on any unresolved validation failure.

## Execution Log

### 2026-12-02

- Recorded explicit approval, compared Go and Rust ownership paths and opened a topic branch from the pinned SDK tag.

## Validation

Acceptance criteria evidence:

- The pre-fix Linux regression returned the retention error with one descriptor and one mapping still live. The patched test proves both resources are released after a fresh eager open and after a lazy open attaches an interrupted active writer with committed entries. It checks the archive bytes and retries the same active path successfully.

Tests or equivalent validation:

- Linux ARM64 Go SDK `go test ./...`, focused `go test -race` for the failed constructor and retention, `go vet ./...`, and macOS Go retention tests passed.
- Stock systemd 261.3 passed eight runs of the failed-open and retry regression with file verification, and the complete unsealed compatibility suite. The seven stock sealed-file checks reject the fixtures with `Operation not supported` on this systemd build. An overlay restoring the exact tagged `log.go` reproduced the same seven failures. The tests use low-level sealing APIs outside the repaired constructor path.
- The four Rust log-writer test binaries passed unprivileged on Linux (106 tests total). The permission-denial fixture requires an unprivileged run. Rust retains the scoped writer in `Log` on error and releases its owned resources through drop.

Real-use evidence:

- Go `NewLog` opens actual mmap-backed journal files; the test uses Linux process metadata only to count the live resources and stock `journalctl --verify --file` to verify emitted files. Netdata SNMP and DEM integration verification is tracked by Step 07.

Reviewer findings:

- Whole-deliverable self-review checked archive failures, errors during chain discovery, eager creation, recovery of active files, and lower-level cleanup. Successful construction bypasses cleanup. Only the writer still held by the failed constructor is released.
- Checked upstream GitHub scanning for `go/journal/log.go`; there are no open alerts for that path. The v0.10.0 source and the upstream default-branch head had successful Go and Codacy analysis. The topic branch carries no new hosted analysis result at local validation time.

Same-failure scan:

- Traced `OpenWithOptions`, `Create`, root retired-active handling and `archiveActive` for partial failure ownership. Lower-level open/create and retired-active helpers close their local resources on error; `archiveActive` clears already released writers. Rust scoped ownership handles its constructor exits.

Sensitive data gate:

- Fixtures use generated identities and synthetic events. Durable artifacts contain no customer data or credentials.

Artifact maintenance gate:

- AGENTS.md and runtime and operator skills stay applicable. The product spec and Go API reference record the failed-open guarantee. Both SOW indexes reflect completion.

Specs update: `product-scope.md` records that a failed Go constructor releases the acquired writer without the live close lifecycle.

Project skills update: Existing compatibility and release guidance applies.

End-user/operator docs update: `go/API.md` documents the guarantee.

End-user/operator skills update: Existing usage applies.

Lessons: The resource owner must release its private writer if startup fails before handoff. Test the failure after acquisition and prove the directory can be reopened.

Follow-up mapping: Dependency integration and SNMP/DEM validation are tracked by Netdata Step 07. The stock sealed-file failures reproduce on the dependency baseline and are outside the constructor change.

## Outcome

Go closes the file descriptor and unmaps the active writer on failed construction, preserving the original startup error and appending cleanup errors when present.

## Lessons Extracted

The Go API reference and product spec retain the ownership guarantee.

## Followup

Netdata dependency integration is tracked by Step 07.

## Regression Log

Original constructor failure found during Netdata integration review.
