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

// Regressions for #828-#831, found running the ordinary REDIS_URI suite on a
// Flex database. They run in either mode: each holds on RAM databases too.

import (
	"maps"
	"strconv"
	"strings"
	"testing"
)

// relationSize reads pg_relation_size and pg_total_relation_size.
func (h *sqlHarness) relationSize(table string) (rel, total int64) {
	h.t.Helper()
	rows, _ := h.query("SELECT pg_relation_size('" + table + "'), pg_total_relation_size('" + table + "')")
	if len(rows) != 1 {
		h.t.Fatalf("relation sizes of %s: %v", table, rows)
	}
	var err error
	cells := strings.Split(rows[0], "|")
	if rel, err = strconv.ParseInt(cells[0], 10, 64); err != nil {
		h.t.Fatalf("pg_relation_size(%s) = %q", table, cells[0])
	}
	if total, err = strconv.ParseInt(cells[1], 10, 64); err != nil {
		h.t.Fatalf("pg_total_relation_size(%s) = %q", table, cells[1])
	}
	if total < rel {
		h.t.Fatalf("pg_total_relation_size(%s) = %d, below pg_relation_size %d", table, total, rel)
	}
	return rel, total
}

// Relation sizes measure the HASHes of a managed table's visible rows, from
// its pinned snapshot directories, in both modes (#828). Flex mode refused
// them, and the table's own index holds only its newest segment's rows.
func TestSQLRelationSizeVisibleRows(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_relsize")
	h.exec("CREATE TABLE it_relsize (id INTEGER, note VARCHAR NOINDEX)")
	h.exec("INSERT INTO it_relsize SELECT i, repeat('x', 200) FROM generate_series(1, 40) AS g(i)")
	base, _ := h.relationSize("it_relsize")
	if base <= 0 {
		t.Fatalf("pg_relation_size of 40 rows = %d", base)
	}
	// A second segment: every visible row counts, not just the newest
	// segment's one.
	h.exec("INSERT INTO it_relsize VALUES (41, 'y')")
	grown, _ := h.relationSize("it_relsize")
	if grown <= base {
		t.Fatalf("pg_relation_size after one more row = %d, want above %d", grown, base)
	}
	// Tombstones aren't rows.
	h.exec("DELETE FROM it_relsize WHERE id > 20")
	half, _ := h.relationSize("it_relsize")
	if half <= 0 || half >= base {
		t.Fatalf("pg_relation_size after deleting half the rows = %d, want between 0 and %d", half, base)
	}
	h.exec("DELETE FROM it_relsize")
	if empty, _ := h.relationSize("it_relsize"); empty != 0 {
		t.Fatalf("pg_relation_size with no rows = %d, want 0", empty)
	}
}

// An uncorrelated IN whose set can't match reads no rows, whether or not
// the table's scans use Search terms (#829): snapshot overlays in Flex mode
// don't, and a NOINDEX column has none in either mode.
func TestSQLEmptyInSetOverlayReadsNothing(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_eis_t", "it_eis_u")
	h.exec("CREATE TABLE it_eis_t (id INTEGER, k2 INTEGER, plain INTEGER NOINDEX)")
	h.exec("INSERT INTO it_eis_t VALUES (1, 10, 100), (2, 20, 200)")
	h.exec("INSERT INTO it_eis_t VALUES (3, 30, 300), (4, 40, 400)") // a second segment: an overlay
	h.exec("CREATE TABLE it_eis_u (id INTEGER, k2 INTEGER)")
	h.exec("INSERT INTO it_eis_u VALUES (1, NULL), (NULL, 20)")
	if meta := h.inspectTable(h.rawClient(), defaultSchema, "it_eis_t"); !meta.SnapshotOverlay {
		t.Fatal("fixture: it_eis_t must be a snapshot overlay")
	}
	// Positive control.
	if got := h.rowReads(func() { h.query("SELECT id FROM it_eis_t WHERE id IN (SELECT id FROM it_eis_u)") }); got["hmget"] == 0 {
		t.Fatalf("a matching IN read %v, want HMGET", got)
	}
	h.expectRows("SELECT id FROM it_eis_t WHERE id IN (SELECT id FROM it_eis_u)", "1")
	for _, q := range []string{
		"SELECT id FROM it_eis_t WHERE id IN (SELECT id FROM it_eis_u WHERE false)",
		"SELECT * FROM it_eis_t WHERE (id, k2) IN (SELECT id, k2 FROM it_eis_u WHERE false)",
		// Each row of the set has a NULL in a compared item. These sets read
		// no table, so every read would be it_eis_t's.
		"SELECT * FROM it_eis_t WHERE (id, k2) IN (SELECT 1, NULL::integer UNION ALL SELECT NULL::integer, 20)",
		"SELECT id FROM it_eis_t WHERE id IN (SELECT NULL::integer)",
		"SELECT id FROM it_eis_t WHERE plain IN (SELECT id FROM it_eis_u WHERE false)",
		"SELECT id FROM it_eis_t WHERE plain + 1 IN (SELECT id FROM it_eis_u WHERE false) AND id > 1",
		"SELECT id FROM it_eis_t WHERE __rowid = 1 AND id IN (SELECT id FROM it_eis_u WHERE false)",
		"SELECT COUNT(*) FROM it_eis_t WHERE id IN (SELECT id FROM it_eis_u WHERE false)",
	} {
		h.expectNoReads(q, func() { h.query(q) })
	}
	h.expectRows("SELECT COUNT(*) FROM it_eis_t WHERE id IN (SELECT id FROM it_eis_u WHERE false)", "0")
	// A set read from a table with only NULL-bearing rows: the scan adds no
	// reads to the subquery's own.
	for _, c := range [][2]string{
		{"SELECT * FROM it_eis_t WHERE (id, k2) IN (SELECT id, k2 FROM it_eis_u)", "SELECT id, k2 FROM it_eis_u"},
		{"SELECT id FROM it_eis_t WHERE id IN (SELECT k2 FROM it_eis_u WHERE id = 1)", "SELECT k2 FROM it_eis_u WHERE id = 1"},
	} {
		sub := h.rowReads(func() { h.query(c[1]) })
		if got := h.rowReads(func() { h.expectRows(c[0]) }); !maps.Equal(got, sub) {
			t.Errorf("%s read %v, want only its subquery's %v", c[0], got, sub)
		}
	}
	// NOT IN of an empty set is true, so it keeps every row.
	h.expectRows("SELECT id FROM it_eis_t WHERE id NOT IN (SELECT id FROM it_eis_u WHERE false) ORDER BY id", "1", "2", "3", "4")
	h.expectRows("SELECT id FROM it_eis_t WHERE plain IN (SELECT id * 100 FROM it_eis_u) ORDER BY id", "1")
}

// GROUPING SETS read the table once when no set is computed in the index
// (#830): in Flex mode every set is the driver's.
func TestSQLGroupingSetsReadOnce(t *testing.T) {
	h := newSQLHarness(t)
	h.setupGroupingSets()
	const rows = 7
	for _, q := range []string{
		"SELECT region, COUNT(*) FROM it_gs_sales WHERE yr = 2024 GROUP BY GROUPING SETS ((region), ())",
		"SELECT region, product, SUM(qty) FROM it_gs_sales GROUP BY ROLLUP (region, product)",
		"SELECT region, product, COUNT(*) FROM it_gs_sales GROUP BY CUBE (region, product)",
	} {
		got := h.rowReads(func() { h.query(q) })
		if got["hmget"] > rows {
			t.Errorf("%s read %v: more than one read of its %d rows", q, got, rows)
		}
	}
}

// A filtered scan of a single published baseline reads its complete Search
// candidates without ORDER BY or LIMIT too (#831). Flex mode turned it into
// an overlay, which dropped its Search terms and read every row.
func TestSQLBaselineFilteredScanReadsCandidates(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_bfs")
	h.exec("CREATE TABLE it_bfs (id INTEGER, x INTEGER)")
	h.exec("INSERT INTO it_bfs SELECT i, i % 100 FROM generate_series(1, 2000) AS g(i)")
	if meta := h.inspectTable(h.rawClient(), defaultSchema, "it_bfs"); meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 {
		t.Fatal("fixture: it_bfs must be a single published baseline")
	}
	if got := h.rowReads(func() { h.query("SELECT id FROM it_bfs") }); got["hmget"] == 0 {
		t.Fatalf("an unfiltered scan read %v, want HMGET", got)
	}
	for _, c := range []struct {
		q       string
		matches int
	}{
		{"SELECT id FROM it_bfs WHERE x = 7", 20},
		{"SELECT id FROM it_bfs WHERE x = 7 LIMIT 100000", 20},
		{"SELECT id FROM it_bfs WHERE x = 7 ORDER BY id", 20},
		{"SELECT id, x FROM it_bfs WHERE x IN (7, 8) AND id > 0", 40},
	} {
		got := h.rowReads(func() {
			if rows, _ := h.query(c.q); len(rows) != c.matches {
				t.Errorf("%s returned %d rows, want %d", c.q, len(rows), c.matches)
			}
		})
		if got["hmget"] > int64(c.matches) {
			t.Errorf("%s read %v, want at most its %d candidates", c.q, got, c.matches)
		}
		if h.isFlex() && got["ft.search"] == 0 {
			t.Errorf("%s read %v in Flex mode, want its Search candidates", c.q, got)
		}
	}
	h.expectRows("SELECT COUNT(*) FROM (SELECT id FROM it_bfs WHERE x = 7) s", "20")
	h.expectRows("SELECT MIN(id), MAX(id) FROM (SELECT id FROM it_bfs WHERE x = 7) s", "7|1907")
}
