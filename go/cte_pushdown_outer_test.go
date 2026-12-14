// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"reflect"
	"testing"
)

// TPC-DS Q78's shape: grouped WITH queries LEFT JOINed on their grouping
// columns, filtered on the preserved side only, with unqualified column
// names. The preserved side's conjunct is pushed into it, and its constant
// into the NULL-supplying side through the ON equality: no row that WHERE
// keeps can join any other of that side's rows. Every case returns the same
// rows as without the pushdown.
const cteOuterFixture = `WITH f(k, m, v) AS (VALUES (1,1,10),(1,1,11),(1,2,20),(2,1,30),(2,2,40),(2,3,41),(3,1,NULL),(3,2,5),(NULL,1,7)),
	a AS (SELECT k AS ak, m AS am, SUM(v) asum FROM f GROUP BY k, m),
	b AS (SELECT k AS bk, m AS bm, SUM(v) bsum FROM f GROUP BY k, m) `

func TestCTEPushdownLeftJoin(t *testing.T) {
	for _, c := range []struct {
		name    string
		query   string
		perItem []int // rows of each FROM item's relation: 8 groups unpushed
	}{
		{"Q78", `SELECT ak, am, asum, bsum FROM a LEFT JOIN b ON (bm = am AND bk = ak) WHERE am = 2`, []int{3, 3}},
		{"qualified", `SELECT x.ak, y.bsum FROM a x LEFT JOIN b y ON y.bm = x.am WHERE x.am = 1`, []int{4, 4}},
		// Both references to b share one evaluation: bm = 1 OR bk = 2.
		{"two NULL-supplying sides", `SELECT ak, b.bsum, c.bsum FROM a LEFT JOIN b ON b.bm = am LEFT JOIN b c ON c.bk = ak WHERE am = 1 AND ak = 2`, []int{1, 6, 6}},
		{"no constant", `SELECT ak, bsum FROM a LEFT JOIN b ON bm = am WHERE am > 1`, []int{4, 8}},
		{"WHERE on the NULL-supplying side", `SELECT ak, bsum FROM a LEFT JOIN b ON bm = am WHERE bsum > 30 AND am = 1`, []int{4, 4}},
		{"not through a non-equality", `SELECT ak, bsum FROM a LEFT JOIN b ON bm > am WHERE am = 1`, []int{4, 8}},
		{"right join", `SELECT ak, bsum FROM a RIGHT JOIN b ON bm = am WHERE am = 1`, []int{8, 8}},
		{"one WITH query on both sides", `SELECT a.ak, a2.asum FROM a LEFT JOIN a a2 ON a2.am = a.am WHERE a.am = 1`, []int{4, 4}},
		{"unknown FROM item", `SELECT ak FROM a LEFT JOIN (SELECT k FROM f) d ON d.k = ak WHERE am = 1`, []int{8, 9}},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := cteOuterFixture + c.query
			if off, on := ctePushdownRowsRaw(t, q, false), ctePushdownRowsRaw(t, q, true); !reflect.DeepEqual(on, off) {
				t.Fatalf("rows with pushdown differ:\ngot  %v\nwant %v", on, off)
			}
			_, p := deferredTestPlanWith(t, q, true)
			var got []int
			for _, it := range p.meta.join.items {
				got = append(got, len(it.base.memRows()))
			}
			if !reflect.DeepEqual(got, c.perItem) {
				t.Fatalf("rows per FROM item %v, want %v", got, c.perItem)
			}
		})
	}
}
