# SOW-0195 - Netdata scalar anchor boundaries

## Status

Status: open

Sub-state: follow-up from SOW-0194. No change to display rules approved.

## Requirements

Keep every entry reachable when paging a fixed set of journals in Go and
Rust. Preserve existing ordering, metadata and strict anchor comparisons.

## Analysis

1. A same-file display adjustment can land on the next distinct time.
   Use microsecond offsets from a recent epoch. With commit times
   10, 20, 25, 26, 40 and effective times 10, 20, 20, 21, 40, a forward
   page of two returns 21, 20, 10. Its first row is the second 20 adjusted
   for display. A strict anchor of 21 excludes the real 21. In reverse,
   use commits 10, 19, 20, 25, 40 and effective times 10, 19, 20, 20, 40.
   A page of two returns 40, 20, 19 and loses the real 19 on continuation.
   Both Function wrappers reproduced this with synthetic data.
2. A backward follow-up anchored exactly at the lower bound is empty.
   The parent f3a3f6d7 and both updated wrappers can put an inverted range
   error in `_journal_files.errors` for a file with no source field. The
   anchor becomes an upper bound one microsecond before the lower bound.
   The response still has status 200 and zero rows. Treat the empty
   interval separately from arbitrary invalid Explorer input.

## Pre-Implementation Gate

Status: needs-user-decision

The display change needs a separate compatibility decision. Recheck
`systemd-journal-plugin-facets.md`, the default Netdata queries in
`go/journal/netdata.go` and `rust/src/journal/src/netdata.rs`, client anchors
and the existing duplicate tests before implementation.

## Implications And Decisions

On 2026-12-25 the user chose to keep direction-specific duplicate
adjustments in SOW-0194 and track the synthetic collision separately.
A fallback to equal displayed times at unsafe boundaries could preserve
the next anchor but would change same-file display semantics. Evaluate
the cost of detecting such boundaries before choosing a rule.

## Plan

Test page walks through adjacent groups in both directions, including
cross-file ties, ordinary gaps, and anchors equal to the lower bound.
Check the returned identities, order, counts and file errors through both
public Functions. Keep observed-time cursors separate.

## Implementation And Review Plan

Validate compatibility and scan cost in both languages and review the
complete change before closing.

## Execution Log

- 2026-12-25. Recorded both reproductions. No implementation authorized.

## Validation

Synthetic examples above. The seven systemd no-RTC fixtures in the SDK
had 326 same-file tie groups and none with a different timestamp inside
the shift range. This sample cannot establish production frequency.

## Outcome

Pending.

## Lessons Extracted

An adjusted display timestamp is observable as a page anchor.

## Followup

Resolve the two scalar boundary cases when this work is activated.
