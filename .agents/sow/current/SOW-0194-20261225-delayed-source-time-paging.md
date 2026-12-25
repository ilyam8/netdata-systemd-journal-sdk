# SOW-0194 - Page by effective time when journal entries are delayed

## Status

Status: in-progress

Sub-state: PR 41 review fixes in Go and Rust.

## Requirements

### Purpose

Preserve stored events when a Netdata Logs page contains delayed entries.

### User Request

Implement the recommended fix in Go and Rust with the same API and order,
add regression tests and benchmarks, commit, push and open a separate PR.

### Assistant Understanding

The default cursor is the effective timestamp. A positive source timestamp
earlier than the journal time wins. A row selected later in commit order
can precede a retained row in effective order. A maximum delay learned from
previous scans cannot bound unread entries.

### Acceptance Criteria

- Match pages computed by effective time in both directions across single
  and overlapping journals, including narrow windows, large delays, ties,
  full queries, data-only and delta pages.
- Preserve the wire format, ordering, observed-time mode, deferred expansion
  and the fast path for files without the field.
- Compare representative workloads with the parent using the same fixtures.

## Analysis

At f3a3f6d7 a two-microsecond delay loses one of four entries even with
two minutes of configured slack. A separate delayed file can be excluded
before opening, and commit-time pruning can stop before the event. The
ordinary user-facing query in both SDKs uses Explorer traversal. SOW-0193
fixed overlapping files in commit order and recorded this independent issue.

## Pre-Implementation Gate

Status: ready

Problem and evidence

- The Netdata file selection, Explorer range checks and periodic stops
  assume bounded delays. The first matching rows are retained in scan
  order. The query-wide merge cannot recover discarded rows.
- Reviewed the Go and Rust Netdata and Explorer implementations, SOW-0124,
  SOW-0185, SOW-0193, the paging spec and query guide. Both public wrappers
  reproduced the losses on synthetic journals. No external sources needed for the initial diagnosis.

Affected contracts and plan

1. Exercise both public Functions before changing the implementation.
   Benchmark ordinary, sparse and dense source timestamps using shared data.
2. Use the FIELD index to identify files that can contain source times.
   Keep the safe lower commit bound. For uncertain files, filter using the
   effective window and avoid early stops or sampling that can hide winners.
3. Keep the best cursor positions plus boundary ties before the existing
   cross-file merge. Preserve file IDs, cursor checks and payload deferral.
   Do not change public Explorer or observed-time semantics.
4. Check paging, filters, aggregates, learned state, cost, docs and parity.
   Record trade-offs in the query guide and paging spec. Update both SOW
   ledgers. No workflow, skill, format or cache change is planned.

Sensitive data handling plan:

- Use synthetic cases and public SDK fixtures. Record only aggregate
  results. Keep raw records and workstation paths out of the evidence.

Risks and validation

- Source-bearing files may require a longer scan. Measure the additional
  work and protect journal-only queries. Check bounded candidate storage,
  deadline handling and both directions with the real wrappers.
- Use synthetic records, public fixtures and aggregate evidence. Run SDK tests, race
  checks, duplication, formatting, docs, anchor regression and the SOW audit.

## Implications And Decisions

D1. The user approved effective-time selection in the default API and
preserving the existing order. The opt-in journal-time cursor remains
separate. Events written after the cursor passed their source time cannot
be delivered retroactively by a scalar source-time cursor.

D2. On 2026-12-25 the user chose to preserve the same-file duplicate
display adjustment. Track a synthetic collision with the next real
microsecond separately in SOW-0195.

## Plan

Follow the four steps in the gate. The branch starts at f3a3f6d7 to keep
the file loop and final timestamp adjustment from PR #40.

## Implementation And Review Plan

Run the tests and review the complete change locally, tracing all ways
a candidate can be excluded. Resolve findings and repeat affected checks.

## Execution Log

### 2026-12-25

- Opened the follow-up for delayed entries in both SDKs.
- Reproduced all four synthetic failures with both SDKs on f3a3f6d7.
  Confirmed page loss with the original compressed systemd journal in
  `fixtures/systemd/test-data/no-rtc/system.journal.zst`.
- Both implementations use the FIELD hash lookup and keep a per-file
  heap of positions plus boundary ties. Cursors use the keys captured at
  selection time. The existing final merge and offset validation remain
  responsible for ordering and reading returned rows.
- The first benchmark showed that sparse forward pages examined all
  8,192 rows. A bounded walk of native DATA postings reduced that to 65.
  Both readers still visit ENTRY headers. Backward pages can exclude an
  entry whose commit precedes the retained boundary. Both optimizations
  are limited to ordinary data pages. Dense scans originally formatted a
  cursor on every replacement. Delaying formatting until selection ends
  removed that cost. Page counters update heap bounds without rescanning
  the heap on replacement.
- Reused the Rust journal test writer after duplication checks caught a
  repeated setup block. Gave the benchmark fixtures distinct names because
  the shared Go fixture writer keys temporary input by basename.
- The first SOW audit reported missing sensitive data headings. Added the
  explicit handling plan and validation gate.

## Validation

Acceptance criteria evidence:

- Go and Rust have on-disk tests for forward and backward walks, boundary
  ties, a separate file with 155 seconds of drift, a narrow histogram
  window, and a delayed entry after the periodic 128-row stop. Full and
  delta queries with a low sampling budget count all 129 matches. The
  sparse data page checks three candidates and expands two rows.
- On the single systemd fixture, each original wrapper returned 1,881 of
  1,922 entries forward and 1,600 backward with pages of 200. With pages
  of 64 the counts were 1,836 and 1,472. After the fix both returned all
  1,922 entries in both directions at both sizes. Each SDK now tests
  against the one-page identities at 200 rows per page.

Real-use evidence:

- Both Function wrappers passed all four shared anchor scenarios. A
  separate reference sort over 720 synthetic entries in four journals
  matched 162 pages per language, including both directions, filters,
  full, data-only and delta queries. Tail delta and a text search on a
  file delayed past the cap passed in both wrappers.
- Across all seven bundled systemd no-RTC journals, 7,515 of 10,757
  entries had earlier source times. There were 743 adjacent decreases
  in effective time. These counts describe the fixtures only.

Benchmark evidence:

`tests/netdata_function/benchmark_paging.py` compared release wrappers
on macOS arm64, 8,192 entries, 64 rows, one warmup and nine timed runs.
Times are medians in milliseconds including process startup. Arrows run
from f3a3f6d7 to this change. Both parents failed every delayed case.
Both updated wrappers passed every case, also in a separate clean run.

| Case | Go forward | Rust forward | Go backward | Rust backward | Rows examined after |
| --- | ---: | ---: | ---: | ---: | ---: |
| Plain | 3.54 → 3.66 | 4.16 → 3.89 | 3.49 → 3.48 | 3.99 → 4.01 | 128 |
| One delayed | 3.53 → 3.99 | 4.23 → 5.09 | 4.84 → 3.77 | 5.95 → 4.98 | 65 |
| Reverse source order | 8.02 → 7.48 | 7.78 → 7.62 | 7.85 → 7.44 | 7.73 → 7.69 | 8,192 |

Plain files keep the same scan length. No speedup claim follows from
these short runs. The sparse forward case needs more header work than
the incorrect early stop. Dense source times and analysis can require
a full candidate scan subject to cancellation and deadlines. A learned
maximum cannot prove that a later entry will lose.

Reviewer findings:

- Self-review traced both file-level exclusions, scan bounds, filters,
  sampling, stops, heap replacement with ties, cursor identity and final
  display adjustment. Public signatures and standalone Explorer behavior
  are unchanged. The SDK gained no dependency, host access or process launch.
- Same-failure scan covered main, combined and facet passes, unfiltered
  vocabulary, learned drift updates, the observed-time cursor and delta
  stop callbacks. SOW-0195 tracks the two independent anchor edge cases.

Sensitive data gate:

- Only synthetic examples, public fixture aggregates and source references
  appear here. No raw journal contents, private paths or identifiers.

Artifact maintenance gate:

- Updated the Netdata paging spec, query guide, benchmark README and both
  SOW ledgers. Existing API names, CLI help, project rules and workflows
  are unchanged. No change to AGENTS.md, project skills, other end-user
  docs or operator skills is needed.

Tests or equivalent validation:

- Go passed `go test -count=1 ./...`, `go vet ./journal`, a CGO-disabled
  paging test run and the race suite for Netdata, Explorer and query
  reader lifetime tests.
- On Linux arm64, `cargo test --locked --offline -p systemd-journal-sdk`
  passed all 276 SDK tests. The five delayed-entry tests also passed on
  macOS. Checked formatting, whitespace and pinned duplication checks.
- The wiki checker validated 16 pages. All 39 documentation examples
  passed. The SOW audit reported `SOW initialization complete and clean`.

## Outcome

The default Netdata queries select stored delayed entries by effective
timestamp with the existing API, presentation order and observed-time
option. The evidence covers fixed journals. Concurrent changes can
still require a fresh query.

## Lessons Extracted

An observed delay is a useful diagnostic. Only a proven bound is safe for
eliminating unread rows. A single-page baseline on a real journal also
finds gaps that synthetic commit-ordered fixtures miss.

## Followup

SOW-0195 tracks both independent scalar anchor edge cases. No remaining
implementation work in the approved scope.

## Regression Log

None.

## Regression - 2026-12-25

The user requested three separate fixes, tests, benchmarks and publication
on PR 41. The original cases missed commit clock steps, ordered short lags
with compressed messages, and the counts when a tie group moves. The
display rule and SOW-0195 remain unchanged.

Pre-implementation gate ready. The public wrappers on ea288b4a showed

1. A forward seek or backward stop skips the only in-window source event
   after a clock step. File head and tail times are unsafe bounds too.
   For default source files scan from the edge and reject early commits
   per entry. Test both directions, data, full and delta.
2. Searching for source time expanded 16,384 compressed messages for 200
   rows. Use the source FIELD index for selection, keep recovery safe and
   measure ordered, sparse and compressed pages including empty windows.
3. The counter heap counts one shift even if the displaced row stays tied,
   or several ties leave together. Account for retained ties when advancing
   the boundary. Test both directions and the 1,922-row systemd fixture.

Validate across both languages with focused regressions, shared wrapper
comparisons, the query suites and the project checks. Protect cancellation,
filtering, aggregates, stable ordering, observed paging and plain files.
No new decision, dependency or wire change. Record only synthetic examples
and public fixture aggregates.

### Clock rollback

The new rollback and file-tail tests failed in both languages on the
reviewed head. Now all focused Go Netdata and Explorer tests and 37 Rust
Netdata tests pass. Both wrappers returned the reference pages in both
directions in four benchmark cases, including a narrow window over a
clock step. With 8,192 entries the rollback case examined 13 candidates.
Plain files and observed paging keep their previous seek and file rules.

### Source-time selection cost

A 256-row regression with the message first reproduced needless inflates
in Go and Rust. Full and delta now decompress the requested shared service
once, row-only and empty queries decompress no messages in selection,
and text search still searches messages. The Rust fixture uses LZ4 because
its Zstandard writer stored the test message verbatim. Go and the shared
wrapper benchmark use Zstandard.

The first candidate indexed every selected offset. It increased backward
latency on 100,000 ordered short delays from 21 to 38 ms in Go and 25 to
41 ms in Rust. Rejected it. Only compressed DATA offsets for requested
fields are retained now, with cancellation checks, fallback on failed
walks and a cutoff for newly appended DATA. Uncompressed files avoid the
walk. Single-use timestamps bypass label storage. No persistent index or
cache version changes.

Five measured runs after warmup on macOS arm64, including wrapper startup.
At 16,384 unique compressed messages, 250 microseconds of lag and 200 rows,
forward selection went from 16,384 message inflates to zero. Medians were
60.2 to 9.6 ms in Go and 18.5 to 10.7 ms in Rust. On 100,000 ordered rows
forward went from 43.3 to 28.1 ms and 45.4 to 31.4 ms. Backward was 17.7
to 18.1 ms and 24.5 to 23.7 ms. The earlier bounded scan on f3a3f6d7
was faster on ordered input but misses eligible entries on other inputs.
Header work remains proportional to candidates when time order is unknown.

Focused Go Explorer and Netdata and 67 Rust tests passed. The shared
benchmark checked ordered identities, both directions, compressed and
empty windows. No new duplication. Checked fallback and search separately
in code review. No wire or ordinary Explorer change.
