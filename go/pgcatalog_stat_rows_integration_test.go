// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"fmt"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// pg_stat_user_tables counts a managed table's visible rows from the
// statement's pinned snapshot directories, in both modes. It counted them with
// an FT.AGGREGATE on the table's own index: Flex mode refuses that aggregate,
// and on RAM the index holds only the newest segment's rows.
func TestSQLStatUserTablesVisibleRows(t *testing.T) {
	h := newSQLHarness(t)
	t.Logf("flex mode: %v", h.isFlex())
	h.dropTables("it_stat_rows")
	h.exec("CREATE TABLE it_stat_rows (id INTEGER, note VARCHAR)")
	const stat = "SELECT n_live_tup FROM pg_stat_user_tables WHERE relname = 'it_stat_rows'"
	// live checks the view against count(*) and returns the view's reads.
	live := func(want string) map[string]int64 {
		t.Helper()
		h.expectRows("SELECT count(*) FROM it_stat_rows", want)
		reads := h.rowReads(func() { h.expectRows(stat, want) })
		if reads["ft.aggregate"] != 0 {
			t.Errorf("%s read %v, want no FT.AGGREGATE", stat, reads)
		}
		return reads
	}
	live("0")
	h.exec("INSERT INTO it_stat_rows SELECT i, 'a' FROM generate_series(1, 30) AS g(i)")
	// One published baseline: its validated directory size is the count.
	if reads := live("30"); reads["hmget"] != 0 {
		t.Errorf("counting a baseline read %v, want no HMGET", reads)
	}
	// A second segment: every visible row counts, not just the newest
	// segment's.
	h.exec("INSERT INTO it_stat_rows VALUES (31, 'b'), (32, 'b')")
	if reads := live("32"); reads["hmget"] == 0 {
		t.Errorf("counting an overlay read %v, want the winners' HMGET", reads)
	}
	// Tombstones aren't rows, and they hide the rows they delete in older
	// segments.
	h.exec("DELETE FROM it_stat_rows WHERE id > 25")
	if meta := h.inspectTable(h.rawClient(), defaultSchema, "it_stat_rows"); !meta.SnapshotOverlay || len(meta.SnapshotSegments) != 2 {
		t.Fatalf("fixture: it_stat_rows must be an overlay of three segments, got overlay=%v and %d older segments", meta.SnapshotOverlay, len(meta.SnapshotSegments))
	}
	live("25")
	// Superseded versions count once. This is the fourth segment, so
	// background compaction may merge them: the count doesn't change.
	h.exec("UPDATE it_stat_rows SET note = 'c' WHERE id <= 5")
	live("25")
	h.exec("DELETE FROM it_stat_rows")
	live("0")
}

// In Flex mode a temporary table's n_live_tup is the rows its count(*) reads.
// Flex mode refuses the index aggregate, and the view failed there while the
// catalog listed a temporary table. RAM still counts the documents of the
// table's index, which holds only its newest segment's rows: that undercount
// is a separate follow-up, so this test runs in Flex mode only.
func TestSQLStatUserTablesFlexTempTable(t *testing.T) {
	h := newSQLHarness(t)
	if !h.isFlex() {
		t.Skip("Flex mode only: RAM counts a temporary table's index documents")
	}
	h.exec("CREATE TEMP TABLE it_stat_tmp (n INTEGER)")
	h.exec("INSERT INTO it_stat_tmp VALUES (1), (2), (3)")
	h.exec("INSERT INTO it_stat_tmp VALUES (4)")
	h.exec("DELETE FROM it_stat_tmp WHERE n = 2")
	h.expectRows("SELECT count(*) FROM it_stat_tmp", "3")
	const stat = "SELECT n_live_tup FROM pg_stat_user_tables WHERE relname = 'it_stat_tmp'"
	reads := h.rowReads(func() { h.expectRows(stat, "3") })
	if reads["ft.aggregate"] != 0 {
		t.Errorf("%s read %v, want no FT.AGGREGATE", stat, reads)
	}
}

// An unmanaged registration's rows are the application's HASHes under the
// application's own index, not snapshot directories. On RAM pg_stat_user_tables
// keeps that index's count. Flex mode refuses the index aggregate, and the view
// failed there while the catalog listed an unmanaged table; it now counts the
// rows SELECT count(*) reads: SCAN candidates that the application index's
// singleton INKEYS counts confirm.
func TestSnapshotStatUserTablesUnmanagedIndexCount(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	if err := raw.Do(h.ctx, "FT.CREATE", "it_stat_app_idx", "ON", "HASH", "PREFIX", 1, "it_stat_app:", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if err := raw.HSet(h.ctx, fmt.Sprintf("it_stat_app:%d", i), "n", i).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&store{client: raw}).awaitIndexReady(h.ctx, "it_stat_app_idx"); err != nil {
		t.Fatal(err)
	}
	options := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringDefaultSchema: defaultSchema}
	if _, err := AdoptHashes(h.ctx, options, HashAdoptOptions{Mode: "unmanaged", Prefix: "it_stat_app:", Index: "it_stat_app_idx", Table: "it_stat_app", Apply: true}); err != nil {
		t.Fatal(err)
	}
	h.exec("CREATE TABLE it_stat_managed (n INTEGER)")
	h.exec("INSERT INTO it_stat_managed VALUES (1), (2)")
	h.exec("INSERT INTO it_stat_managed VALUES (3), (4)")
	h.expectRows("SELECT count(*) FROM it_stat_app", "3")
	const stat = "SELECT relname, n_live_tup FROM pg_stat_user_tables WHERE relname IN ('it_stat_app', 'it_stat_managed') ORDER BY relname"
	reads := h.rowReads(func() { h.expectRows(stat, "it_stat_app|3", "it_stat_managed|4") })
	if h.isFlex() {
		// SCAN finds the candidates; one singleton FT.SEARCH INKEYS per HASH
		// decides its membership.
		if reads["ft.aggregate"] != 0 || reads["scan"] == 0 || reads["ft.search"] < 3 {
			t.Errorf("%s read %v, want SCAN and FT.SEARCH membership without FT.AGGREGATE", stat, reads)
		}
		return
	}
	// One FT.AGGREGATE: the unmanaged table's, on the application's index.
	if reads["ft.aggregate"] != 1 {
		t.Errorf("%s read %v, want one FT.AGGREGATE", stat, reads)
	}
}
