package journal

import (
	"path/filepath"
	"reflect"
	"testing"
)

func orderedPageRequest(last int) map[string]any {
	return map[string]any{
		"after": 1_700_000_000, "before": 1_700_000_300,
		"direction": "forward", "data_only": true, "last": last,
	}
}

func TestNetdataOrderedForwardPages(t *testing.T) {
	const second = uint64(1_000_000)
	dir := t.TempDir()
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a1.journal"), second, 2*second, 3*second)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a2.journal"), 100*second, 101*second, 102*second)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a3.journal"), 200*second, 201*second)
	// b sorts last by end time, but has two rows on the second page.
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "b.journal"), 4*second, 50*second, 250*second)

	query := SystemdJournalPluginCompatibleNetdataFunction().WithOrderedJournalPaging()
	req := orderedPageRequest(3)
	for i, want := range [][]string{
		{"a1-3000000", "a1-2000000", "a1-1000000"},
		{"a2-100000000", "b-50000000", "b-4000000"},
		{"a3-200000000", "a2-102000000", "a2-101000000"},
		{"b-250000000", "a3-201000000"},
	} {
		page, err := query.RunDirectoryRequestJSON(dir, req)
		if err != nil {
			t.Fatal(err)
		}
		assertStringSlice(t, responseColumnStrings(t, page, "MESSAGE"), want)
		if i == 0 && numericUint64(anyMap(t, page["_journal_files"])["matched"]) != 1 {
			t.Errorf("first page should scan only a1")
		}
		req["anchor"] = responseColumnUint64s(t, page, "timestamp")[0]
	}
}

func TestNetdataOrderedForwardBoundary(t *testing.T) {
	dir := t.TempDir()
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a.journal"), 10, 20)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "b.journal"), 30_000_000)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "c.journal"), 20, 21, 60_000_000)
	query := SystemdJournalPluginCompatibleNetdataFunction().WithOrderedJournalPaging()
	req := orderedPageRequest(2)
	req["selections"] = map[string]any{"MESSAGE": []any{"a-10", "a-20", "c-20", "c-21"}}
	page, err := query.RunDirectoryRequestJSON(dir, req)
	if err != nil {
		t.Fatal(err)
	}
	assertStringSlice(t, responseColumnStrings(t, page, "MESSAGE"), []string{"c-20", "a-20", "a-10"})
	at := rowPayloadsTestTime + 20
	assertUint64Slice(t, responseColumnUint64s(t, page, "timestamp"), []uint64{at, at, at - 10})
	req["anchor"] = at
	next, err := query.RunDirectoryRequestJSON(dir, req)
	if err != nil {
		t.Fatal(err)
	}
	assertStringSlice(t, responseColumnStrings(t, next, "MESSAGE"), []string{"c-21"})
}

func TestNetdataOrderedForwardBatchStop(t *testing.T) {
	dir := t.TempDir()
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a.journal"), 100, 101, 102)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "b.journal"), 115)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "c.journal"), 10, 11, 12, 20, 21, 22, 200)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "d.journal"), 12, 13, 250)

	req := orderedPageRequest(2)
	req["anchor"] = rowPayloadsTestTime + 10
	query := SystemdJournalPluginCompatibleNetdataFunction().WithOrderedJournalPaging()
	for _, filter := range []string{"", "-1"} {
		req["query"] = filter // "-1" matches the anchor and both batches, but misses 20..22.
		page, err := query.RunDirectoryRequestJSON(dir, req)
		if err != nil {
			t.Fatal(err)
		}
		assertStringSlice(t, responseColumnStrings(t, page, "MESSAGE"), []string{"d-12", "c-12", "c-11"})
		// Two rows in a, the anchor and two retained rows in c, then the tie in d.
		stats := page["_stats"].(map[string]any)["sdk_explorer"].(ExplorerStats)
		if stats.RowsExamined != 6 || page["partial"] != false {
			t.Errorf("filter %q: examined %d rows, partial %v, want 6 and false", filter, stats.RowsExamined, page["partial"])
		}
	}
}

func TestNetdataOrderedOtherQueries(t *testing.T) {
	dir := t.TempDir()
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "a.journal"), 10, 20)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "b.journal"), 30_000_000)
	writeRowPayloadsTestJournal(t, filepath.Join(dir, "c.journal"), 15, 60_000_000)
	base := SystemdJournalPluginCompatibleNetdataFunction()
	ordered := base.WithOrderedJournalPaging()
	for _, changes := range []map[string]any{
		{"data_only": false}, {"delta": true}, {"direction": "backward"},
		{"tail": true, "anchor": rowPayloadsTestTime + 10, "if_modified_since": uint64(1)},
	} {
		req := orderedPageRequest(2)
		for k, v := range changes {
			req[k] = v
		}
		want, err := base.RunDirectoryRequestJSON(dir, req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ordered.RunDirectoryRequestJSON(dir, req)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"status", "data", "_journal_files", "items", "items_delta", "pagination"} {
			if !reflect.DeepEqual(got[key], want[key]) {
				t.Errorf("%v changed %s: got %v, want %v", changes, key, got[key], want[key])
			}
		}
	}
}
