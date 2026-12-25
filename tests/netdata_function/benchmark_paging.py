#!/usr/bin/env python3
"""Measure a Netdata page against identical Go-written journals for each peer."""

from __future__ import annotations

import argparse
import json
import statistics
import tempfile
from pathlib import Path

from run_anchor_regression import parse_peer, response_rows, run_command, write_journal_file

START = 1_700_000_000
STEP = 100_000
LIMIT = 64


def fixture(directory: Path, case: str, count: int) -> list[tuple[int, str]]:
    directory.mkdir()
    entries = []
    expected = []
    for i in range(1, count + 1):
        commit = START * 1_000_000 + i * STEP
        if case == "rollback":
            # The first entry belongs near the end of the window.
            # A seek or stop based on later commits can miss it.
            commit = START * 1_000_000 + (count if i == 1 else i - 1) * STEP
        effective = commit
        message = f"row-{i}"
        if case == "compressed":
            message += "-" + "x" * 700
        fields = [("MESSAGE", message), ("SERVICE", "test")]
        if case == "rollback" and i == 1:
            effective -= 1
        elif case == "sparse" and i == count:
            effective = START * 1_000_000 + STEP + 1
        elif case in ("ordered", "compressed"):
            effective -= 250
        elif case == "ties" and LIMIT < i <= LIMIT + 3:
            # Two extra boundary rows followed by one better candidate.
            effective = START * 1_000_000 + LIMIT * STEP
            if i == LIMIT + 3:
                effective -= STEP // 2
        elif case == "dense":
            # Reverse source order and force repeated changes to the first page.
            effective = START * 1_000_000 + count - i + 1
        if effective < commit:
            fields.append(("_SOURCE_REALTIME_TIMESTAMP", str(effective)))
        entries.append(dict(realtime_usec=commit, monotonic_usec=i, fields=fields))
        expected.append((effective, message))
    write_journal_file(
        directory / f"paging-{case}.journal",
        machine_id="01" * 16,
        boot_id="02" * 16,
        seqnum_id="03" * 16,
        file_id="04" * 16,
        entries=entries,
        compression="zstd" if case == "compressed" else "none",
    )
    return sorted(expected)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--peer", type=parse_peer, action="append", required=True)
    parser.add_argument("--entries", type=int, default=8192)
    parser.add_argument("--runs", type=int, default=7)
    args = parser.parse_args()
    if not 128 < args.entries < STEP or args.runs < 1:
        parser.error("use 129..99999 entries and at least one measured run")
    if len(dict(args.peer)) != len(args.peer):
        parser.error("peer names must be distinct")
    failed = False
    with tempfile.TemporaryDirectory() as work:
        for case in ("plain", "sparse", "dense", "rollback", "ordered", "compressed", "ties"):
            directory = Path(work) / case
            ordered = fixture(directory, case, args.entries)
            pages = [("forward", False), ("backward", False)]
            if case == "ties":
                pages = [("forward", False)]
            if case == "compressed":
                pages.append(("forward", True))
            for direction, empty in pages:
                after = START + (args.entries * STEP // 1_000_000 - 1 if case == "rollback" else 0)
                before = START + args.entries * STEP // 1_000_000 + 1
                if empty:
                    after, before = START - 100, START - 10
                matches = [row for row in ordered if after * 1_000_000 <= row[0] < (before + 1) * 1_000_000]
                expected = matches[:LIMIT] if direction == "forward" else matches[-LIMIT:]
                payload = json.dumps(dict(
                    after=after, before=before,
                    direction=direction, data_only=case != "ties", last=LIMIT, sampling=0,
                )).encode()
                times = {name: [] for name, _ in args.peer}
                correct = {name: True for name, _ in args.peer}
                stats = {}
                for run in range(args.runs + 1):
                    peers = args.peer if run % 2 == 0 else reversed(args.peer)
                    for name, binary in peers:
                        result = run_command(binary, "systemd-journal", directory, payload, 0, 60)
                        doc = result["json"]
                        if result["exit_code"] or not doc or doc.get("status") != 200 or doc["partial"]:
                            raise RuntimeError(f"{name} failed on {case} {direction}")
                        rows = [(r["timestamp"], r["message"]) for r in response_rows(doc)]
                        correct[name] &= rows == expected[::-1]
                        if case == "ties":
                            items = doc["items"]
                            correct[name] &= (
                                items["matched"] == len(matches)
                                and items["returned"] == LIMIT
                                and items["before"] == len(matches) - LIMIT - 3
                                and items["after"] == 3
                            )
                        stats[name] = doc["_stats"]["sdk_explorer"]
                        if run:
                            times[name].append(result["wall_seconds"] * 1000)
                for name, samples in times.items():
                    failed |= not correct[name]
                    print(json.dumps(dict(
                        peer=name, case="compressed-empty" if empty else case,
                        direction=direction, correct=correct[name],
                        median_ms=round(statistics.median(samples), 3),
                        examined=stats[name]["rows_examined"],
                        loaded=stats[name]["data_payloads_loaded"],
                        decompressed=stats[name]["payloads_decompressed"],
                        expanded=stats[name]["returned_row_expansions"],
                    )))
    return int(failed)


if __name__ == "__main__":
    raise SystemExit(main())
