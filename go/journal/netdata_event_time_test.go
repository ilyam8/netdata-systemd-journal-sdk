package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNetdataObservedTimePaging(t *testing.T) {
	const second uint64 = 1_755_000_000
	const end = (second+1)*1_000_000 - 1
	dir := t.TempDir()
	// The last matching record is committed minutes later in a separate file.
	// Only its source time tells us that the file overlaps the incident.
	files := [][]struct {
		name              string
		observed, journal uint64
	}{
		{{"previous", end - 1, end - 1}, {"a", end, end}},
		{{"b", end, end + 1}, {"outside", end + 1, end + 2}},
		{{"c", end, end + 240_000_000}},
	}
	for i, rows := range files {
		var entries []explorerTestEntry
		for _, row := range rows {
			entries = append(entries, explorerTestEntry{row.journal, [][]byte{[]byte("MESSAGE=" + row.name), []byte("SERVICE=resolver"), []byte(fmt.Sprintf("_SOURCE_REALTIME_TIMESTAMP=%d", row.observed))}})
		}
		if err := os.Rename(createExplorerRawJournal(t, entries), filepath.Join(dir, fmt.Sprintf("part%d.journal", i))); err != nil {
			t.Fatal(err)
		}
	}
	base := SystemdJournalPluginCompatibleNetdataFunction()
	info, err := base.RunDirectoryRequestJSON(dir, map[string]any{"info": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := responsePaginationColumn(info); got != "timestamp" {
		t.Fatalf("default pagination = %q", got)
	}
	fn := base.WithObservedTimePaging()
	query := func(params map[string]any) map[string]any {
		t.Helper()
		response, err := fn.RunDirectoryRequestJSON(dir, params)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	key := responsePaginationColumn(query(map[string]any{"info": true}))
	if key == "timestamp" {
		t.Fatal("observed times can tie and cannot serve as row keys")
	}
	point := query(map[string]any{"after": end, "before": end})
	assertStringSlice(t, responseColumnStrings(t, point, "MESSAGE"), []string{"c", "b", "a"})
	tail := query(map[string]any{"after": second, "before": second, "data_only": true, "tail": true, "anchor": end + 1, "if_modified_since": end + 1})
	assertStringSlice(t, responseColumnStrings(t, tail, "MESSAGE"), []string{"c"})
	for _, direction := range []string{"backward", "forward"} {
		assertObservedTimePageWalk(t, query, direction, key, second, end)
	}
}

func responsePaginationColumn(resp map[string]any) string {
	return resp["pagination"].(map[string]any)["column"].(string)
}

func assertObservedTimePageWalk(t *testing.T, query func(map[string]any) map[string]any, direction, key string, second, end uint64) {
	t.Helper()
	params := map[string]any{"after": second - 1, "before": second, "last": 2, "direction": direction, "histogram": "SERVICE", "facets": []any{"SERVICE"}}
	seen := map[string]int{}
	for page := 0; page < 4; page++ {
		resp := query(params)
		if page == 0 {
			if n := responseHistogramTotal(t, resp, "histogram", "resolver"); n != 4 {
				t.Fatalf("histogram = %d, want 4", n)
			}
			if n := responseFacetCount(t, resp, "facets", "SERVICE", "resolver"); n != 4 {
				t.Fatalf("facet = %d, want 4", n)
			}
		}
		if responsePaginationColumn(resp) != key {
			t.Fatal("query and info disagree on pagination")
		}
		names := responseColumnStrings(t, resp, "MESSAGE")
		if len(names) == 0 {
			break
		}
		times := responseColumnUint64s(t, resp, "timestamp")
		anchors := responseColumnUint64s(t, resp, key)
		for i, name := range names {
			seen[name]++
			want := end
			if name == "previous" {
				want--
			}
			if times[i] != want {
				t.Errorf("%s source time = %d, want %d", name, times[i], want)
			}
		}
		params["data_only"] = true
		if direction == "forward" {
			params["anchor"] = anchors[0]
		} else {
			params["anchor"] = anchors[len(anchors)-1]
		}
	}
	if len(seen) != 4 || seen["previous"] != 1 || seen["a"] != 1 || seen["b"] != 1 || seen["c"] != 1 {
		t.Errorf("%s pages returned %v", direction, seen)
	}
}

func TestNetdataObservedTimeCursorBelowBoundThreshold(t *testing.T) {
	const end = uint64(1_000_000_000_000)
	var entries []explorerTestEntry
	for stamp := end - 3; stamp <= end; stamp++ {
		entries = append(entries, explorerTestEntry{stamp, [][]byte{[]byte("MESSAGE=test")}})
	}
	dir := filepath.Dir(createExplorerRawJournal(t, entries))
	fn := SystemdJournalPluginCompatibleNetdataFunction().WithObservedTimePaging()
	older, newer := []uint64{end - 2, end - 3}, []uint64{end, end - 1}
	for _, tc := range []struct {
		direction   string
		anchorIndex int
		pages       [][]uint64
	}{
		{"backward", 1, [][]uint64{newer, older, nil}},
		{"forward", 0, [][]uint64{older, newer, nil}},
	} {
		t.Run(tc.direction, func(t *testing.T) {
			request := map[string]any{"before": end, "last": 2, "direction": tc.direction}
			for i, want := range tc.pages {
				response, err := fn.RunDirectoryRequestJSON(dir, request)
				if err != nil {
					t.Fatal(err)
				}
				cursors := responseColumnUint64s(t, response, responsePaginationColumn(response))
				if !slices.Equal(cursors, want) {
					t.Fatalf("page %d: cursors = %v, want %v", i+1, cursors, want)
				}
				if len(cursors) != 0 {
					request["anchor"] = cursors[tc.anchorIndex]
					request["data_only"] = true
				}
			}
		})
	}
}

func writeDelayedJournal(t *testing.T, dir, file string, rows [][2]uint64) {
	t.Helper()
	var entries []explorerTestEntry
	for _, row := range rows {
		fields := [][]byte{fmt.Appendf(nil, "MESSAGE=row-%d", row[0]), []byte("SERVICE=test")}
		if row[1] != 0 {
			fields = append(fields, fmt.Appendf(nil, "_SOURCE_REALTIME_TIMESTAMP=%d", rowPayloadsTestTime+row[1]))
		}
		entries = append(entries, explorerTestEntry{rowPayloadsTestTime + row[0], fields})
	}
	if err := os.Rename(createExplorerRawJournal(t, entries), filepath.Join(dir, file)); err != nil {
		t.Fatal(err)
	}
}

func TestNetdataDelayedSystemdJournal(t *testing.T) {
	dir := t.TempDir()
	const file = "system.journal.zst"
	copyBoundaryFile(t, filepath.Join("..", "..", "fixtures", "systemd", "test-data", "no-rtc", file), filepath.Join(dir, file))
	response := runNetdataContractRequest(t, dir, map[string]any{
		"after": 1_666_569_599, "before": 1_666_584_439, "last": 512, "direction": "backward", "sampling": 0,
	})
	items := anyMap(t, response["items"])
	if numericUint64(items["returned"]) != 512 || numericUint64(items["after"]) != 1410 {
		t.Fatalf("items = %v, want 512 returned and 1410 remaining", items)
	}
	for _, direction := range []string{"forward", "backward"} {
		// A single large page is the reference for a walk at the default page size.
		all := collectNetdataPages(t, dir, direction, 2000)
		pages := collectNetdataPages(t, dir, direction, 200)
		if len(all.timestamps) != 1922 || len(pages.timestamps) != len(all.timestamps) {
			t.Fatalf("%s: %d rows in one request, %d across pages, want 1922", direction, len(all.timestamps), len(pages.timestamps))
		}
		// Every displayed timestamp in this single-file fixture is distinct.
		want := make(map[uint64]string)
		for i, ts := range all.timestamps {
			want[ts] = all.messages[i]
		}
		for i, ts := range pages.timestamps {
			if message, ok := want[ts]; !ok || message != pages.messages[i] {
				t.Fatalf("%s: missing, repeated or mismatched entry at row %d", direction, i)
			}
			delete(want, ts)
		}
	}
}

func TestNetdataDelayedPages(t *testing.T) {
	dir := t.TempDir()
	writeDelayedJournal(t, dir, "a.journal", [][2]uint64{{10, 0}, {20, 0}, {21, 19}, {40, 0}})
	assertStringSlice(t, collectNetdataPages(t, dir, "forward", 2).messages, []string{"row-21", "row-10", "row-40", "row-20"})
	assertStringSlice(t, collectNetdataPages(t, dir, "backward", 2).messages, []string{"row-40", "row-20", "row-21", "row-10"})
}

func TestNetdataDelayedFileAndWindow(t *testing.T) {
	dir := t.TempDir()
	writeDelayedJournal(t, dir, "a.journal", [][2]uint64{{10_000_000, 0}, {20_000_000, 0}})
	writeDelayedJournal(t, dir, "b.journal", [][2]uint64{{170_000_000, 15_000_000}})
	assertStringSlice(t, collectNetdataPages(t, dir, "forward", 2).messages, []string{"row-170000000", "row-10000000", "row-20000000"})
	for _, direction := range []string{"forward", "backward"} {
		response := runNetdataContractRequest(t, dir, map[string]any{
			"after": 1_700_000_011, "before": 1_700_000_016, "direction": direction,
			"facets": []any{"SERVICE"}, "histogram": "SERVICE",
		})
		assertStringSlice(t, responseColumnStrings(t, response, "MESSAGE"), []string{"row-170000000"})
		if got := responseHistogramTotal(t, response, "histogram", "test"); got != 1 {
			t.Fatalf("%s histogram total = %d, want 1", direction, got)
		}
	}
}

func TestNetdataDelayedClockRollback(t *testing.T) {
	for _, times := range [][]uint64{{1, 6, 3, 4, 7, 8, 9}, {1, 6, 13, 14, 4, 15, 16}, {1, 6, 2}} {
		dir := t.TempDir()
		var rows [][2]uint64
		for _, sec := range times {
			rows = append(rows, [2]uint64{sec * 1_000_000, 0})
		}
		rows[1][1] = 5_500_000
		writeDelayedJournal(t, dir, "a.journal", rows)
		for _, direction := range []string{"forward", "backward"} {
			for _, mode := range []string{"data", "delta", "full"} {
				t.Run(fmt.Sprintf("%v/%s/%s", times, direction, mode), func(t *testing.T) {
					response := runNetdataContractRequest(t, dir, map[string]any{
						"after": 1_700_000_005, "before": 1_700_000_006, "last": 2, "direction": direction,
						"data_only": mode != "full", "delta": mode == "delta", "sampling": 0,
					})
					assertStringSlice(t, responseColumnStrings(t, response, "MESSAGE"), []string{"row-6000000"})
				})
			}
		}
	}
}

func TestNetdataDelayedRolledBackFileTail(t *testing.T) {
	dir := t.TempDir()
	writeDelayedJournal(t, dir, "a.journal", [][2]uint64{{200_000_000, 190_000_000}, {1_000_000, 0}})
	writeDelayedJournal(t, dir, "b.journal", [][2]uint64{{180_000_000, 0}, {181_000_000, 0}})
	for _, after := range []int{1_700_000_000, 1_700_000_175} {
		response := runNetdataContractRequest(t, dir, map[string]any{
			"after": after, "before": 1_700_000_195, "last": 2, "direction": "backward", "data_only": true,
		})
		assertStringSlice(t, responseColumnStrings(t, response, "MESSAGE"), []string{"row-200000000", "row-181000000"})
	}
}

func TestNetdataDelayedBoundaryCounts(t *testing.T) {
	for _, direction := range []string{"forward", "backward"} {
		for _, times := range [][]uint64{{20, 20, 10}, {20, 20, 20, 10, 15}} {
			dir := t.TempDir()
			rows := make([][2]uint64, len(times))
			for i, stamp := range times {
				// Mirror both the file order and the ranking for a backward scan.
				if direction == "backward" {
					stamp = 50 - times[len(times)-1-i]
				}
				rows[i] = [2]uint64{100 + uint64(i), stamp}
			}
			writeDelayedJournal(t, dir, "a.journal", rows)
			for _, delta := range []bool{false, true} {
				key := "items"
				if delta {
					key = "items_delta"
				}
				t.Run(fmt.Sprintf("%s/%v/%s", direction, times, key), func(t *testing.T) {
					response := runNetdataContractRequest(t, dir, map[string]any{
						"after": 1_700_000_000, "before": 1_700_000_001, "last": 2, "direction": direction,
						"data_only": delta, "delta": delta, "sampling": 0,
					})
					items := anyMap(t, response[key])
					returned, remaining := uint64(3), uint64(0)
					if len(times) == 5 {
						returned, remaining = 2, 3
					}
					if numericUint64(items["matched"]) != uint64(len(times)) || numericUint64(items["returned"]) != returned ||
						numericUint64(items["before"]) != 0 || numericUint64(items["after"]) != remaining {
						t.Fatalf("%s = %v, want %d returned and %d remaining", key, items, returned, remaining)
					}
				})
			}
		}
	}
}

func TestNetdataDelayedBoundaryTies(t *testing.T) {
	dir := t.TempDir()
	// A better row displaces one of the tied winners, then moves the boundary again.
	writeDelayedJournal(t, dir, "a.journal", [][2]uint64{{30, 0}, {31, 30}, {32, 30}, {33, 20}, {34, 10}, {35, 20}})
	pages := collectNetdataPages(t, dir, "forward", 2)
	assertUint64Slice(t, pages.timestamps, []uint64{
		rowPayloadsTestTime + 21, rowPayloadsTestTime + 20, rowPayloadsTestTime + 10,
		rowPayloadsTestTime + 32, rowPayloadsTestTime + 31, rowPayloadsTestTime + 30,
	})
}

func TestNetdataDelayedCompressedMessages(t *testing.T) {
	service := strings.Repeat("service", 32)
	var rows []explorerTestEntry
	for i := uint64(1); i <= 256; i++ {
		commit := rowPayloadsTestTime + i*1000
		rows = append(rows, explorerTestEntry{commit, [][]byte{
			fmt.Appendf(nil, "MESSAGE=%d-%s", i, strings.Repeat("x", 700)),
			[]byte("SERVICE=" + service), fmt.Appendf(nil, "_SOURCE_REALTIME_TIMESTAMP=%d", commit-250),
		}})
	}
	dir := filepath.Dir(createExplorerRawJournalWithOptions(t, rows, func(opts *Options) {
		opts.Compression = CompressionZSTD
		opts.CompressThresholdBytes = 128
	}))
	for _, direction := range []string{"forward", "backward"} {
		for _, mode := range []string{"data", "delta", "full", "empty", "search"} {
			t.Run(direction+"/"+mode, func(t *testing.T) {
				request := map[string]any{
					"after": 1_700_000_000, "before": 1_700_000_001, "last": 2, "direction": direction,
					"data_only": mode != "full", "delta": mode == "delta", "facets": []any{"SERVICE"}, "histogram": "SERVICE",
				}
				expected := []uint64{1750, 750}
				if direction == "backward" {
					expected = []uint64{255750, 254750}
				}
				switch mode {
				case "empty":
					request["after"], request["before"] = 1_699_999_900, 1_699_999_990
					expected = nil
				case "search":
					request["query"] = "256-xxx"
					expected = []uint64{255750}
				}
				response := runNetdataContractRequest(t, dir, request)
				for i := range expected {
					expected[i] += rowPayloadsTestTime
				}
				assertUint64Slice(t, responseColumnUint64s(t, response, "timestamp"), expected)
				stats := anyMap(t, response["_stats"])["sdk_explorer"].(ExplorerStats)
				// Full and delta read the one shared compressed service.
				// Only search needs to decompress the messages.
				want := uint64(0)
				if mode == "delta" || mode == "full" {
					want = 1
				}
				if mode == "search" {
					if stats.PayloadsDecompressed <= 1 {
						t.Fatal("search skipped compressed messages")
					}
				} else if stats.PayloadsDecompressed != want {
					t.Fatalf("decompressed %d during selection, want %d", stats.PayloadsDecompressed, want)
				}
				if stats.ReturnedRowExpansions != uint64(len(expected)) {
					t.Fatalf("expanded %d rows, want %d", stats.ReturnedRowExpansions, len(expected))
				}
				if mode == "full" && responseFacetCount(t, response, "facets", "SERVICE", service) != 256 {
					t.Fatal("missing service values")
				}
			})
		}
	}
}

func TestNetdataDelayedAfterStopCheck(t *testing.T) {
	dir := t.TempDir()
	var rows [][2]uint64
	for i := uint64(1); i <= 128; i++ {
		rows = append(rows, [2]uint64{i * 100_000, 0})
	}
	writeDelayedJournal(t, dir, "a.journal", append(rows, [2]uint64{12_900_000, 150_000}))
	for _, mode := range []string{"data", "delta", "full"} {
		t.Run(mode, func(t *testing.T) {
			response := runNetdataContractRequest(t, dir, map[string]any{
				"after": 1_700_000_000, "before": 1_700_000_020, "last": 2, "direction": "forward",
				"data_only": mode != "full", "delta": mode == "delta", "sampling": 4, "facets": []any{"SERVICE"},
			})
			assertStringSlice(t, responseColumnStrings(t, response, "MESSAGE"), []string{"row-12900000", "row-100000"})
			if mode == "data" {
				stats := anyMap(t, response["_stats"])["sdk_explorer"].(ExplorerStats)
				if stats.RowsExamined != 3 || stats.ReturnedRowExpansions != 2 {
					t.Fatalf("examined %d rows, expanded %d, want 3 and 2", stats.RowsExamined, stats.ReturnedRowExpansions)
				}
			} else {
				field := "facets"
				if mode == "delta" {
					field = "facets_delta"
				}
				if n := responseFacetCount(t, response, field, "SERVICE", "test"); n != 129 {
					t.Fatalf("facet count = %d, want 129", n)
				}
			}
		})
	}
}
