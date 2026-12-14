// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestReuseGroupedHavingSubtotal(t *testing.T) {
	t.Setenv("REDIS_ARROW_REUSE_GROUPED_HAVING_SUBTOTAL", "1")
	e, ctx, _, facts := cohortFixture(t, 0)
	gate := *facts
	gate.Name = "gate"
	gate.SnapshotAccessID = snapshotID()
	id := snapshotID()
	gate.KeyPrefix = snapshotRows(id, defaultSchema, gate.SnapshotAccessID)
	gate.IndexName = snapshotIndexPrefix(id) + "working"
	gate.Columns = []columnMeta{{Name: "k", Type: typeInt32}}
	e.dmlSnapshots[metaKey(defaultSchema, "gate")] = &gate
	const q = `SELECT qty, SUM(good*qty) FROM facts, gate WHERE qty=k
		GROUP BY qty HAVING SUM(good*qty)>(SELECT SUM(good*qty)*0.500 FROM facts, gate WHERE qty=k)`
	for _, tc := range []struct {
		name, query string
		values      []Value
		want        string
	}{
		{"exact decimal", q, []Value{decimalLiteral(t, "84.62"), decimalLiteral(t, "-14.38"), nullValue(decimalType(38, 2))}, "35.12000"},
		{"all null", q, []Value{nullValue(decimalType(38, 2))}, "NULL"},
		{"scale mismatch", q, []Value{decimalLiteral(t, "84.620")}, ""},
		{"different filter", strings.Replace(q, "qty=k)", "qty<>k)", 1), []Value{decimalLiteral(t, "84.62")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := cohortPlan(t, e, ctx, tc.query)
			cmp := p.having.(*Binary)
			sum, sq := cmp.L.(*Func), cmp.R.(*Subquery)
			groups := make([]aggGroup, len(tc.values))
			for i, v := range tc.values {
				groups[i].results = map[*Func]Value{sum: v}
			}
			e.reuseGroupedHavingSubtotal(ctx, p, groups, nil)
			row, reused := e.cache.sub[sq]
			if tc.want == "" {
				if reused {
					t.Fatal("unexpected subtotal reuse")
				}
				return
			}
			if !reused {
				t.Fatal("subtotal was not reused")
			}
			v := row[0][0]
			if tc.want == "NULL" {
				if !v.Null {
					t.Fatalf("got %v, want NULL", v)
				}
			} else if v.Null || v.Text() != tc.want {
				t.Fatalf("got %v, want %s", v, tc.want)
			}
		})
	}
}

func TestArrowProjectedGroupedHavingSubtotal(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_having_f:k,s,amt,q;public.it_having_s:k,n;public.it_having_n:k,label:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_having_f", "it_having_s", "it_having_n"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_having_f (k BIGINT, s BIGINT, amt DECIMAL(18,2), q INTEGER)")
	h.exec("CREATE TABLE it_having_s (k BIGINT, n BIGINT)")
	h.exec("CREATE TABLE it_having_n (k BIGINT, label VARCHAR)")
	h.exec("INSERT INTO it_having_n VALUES (1,'Germany'),(2,'Japan')")
	h.exec("INSERT INTO it_having_s VALUES (1,1),(2,1),(3,2),(4,NULL)")
	h.exec(`INSERT INTO it_having_f VALUES
		(1,1,20.00,3),(1,2,10.00,1),(2,2,20.00,1),(3,2,NULL,4),
		(4,3,1000.00,1),(5,4,3000.00,1),(6,2,-10.00,1),(7,2,-10.00,1)`)
	const sql = `SELECT f.k,SUM(f.amt*f.q) AS value
		FROM it_having_f f,it_having_s s,it_having_n n
		WHERE f.s=s.k AND s.n=n.k AND n.label='Germany'
		GROUP BY f.k HAVING SUM(f.amt*f.q)>(
			SELECT SUM(f.amt*f.q)*0.500 FROM it_having_f f,it_having_s s,it_having_n n
			WHERE f.s=s.k AND s.n=n.k AND n.label='Germany')
		ORDER BY value DESC`
	t.Setenv("REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING", "1")
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_REUSE_GROUPED_HAVING_SUBTOTAL", mode)
		for _, typed := range []string{"0", "1"} {
			t.Setenv("REDIS_ARROW_NATIVE_TYPED_SUM_MERGE", typed)
			h.expectRows(sql, "1|70.00")
			m := projectedJoinMetrics(t, h, sql)
			if (m["reused_grouped_having_subtotal"] == 1) != (mode == "1") ||
				(m["native_typed_sum_merge_plans"] > 0) != (typed == "1") ||
				(m["native_typed_sum_reductions_shared"] == 1) != (typed == "1") ||
				m["native_group_merge_ns"] <= 0 || m["native_group_having_ns"] <= 0 || m["native_group_output_ns"] <= 0 {
				t.Fatalf("unexpected subtotal/merge with reuse=%s typed=%s: %v", mode, typed, m)
			}
		}
	}
	t.Setenv("REDIS_ARROW_REUSE_GROUPED_HAVING_SUBTOTAL", "1")
	t.Setenv("REDIS_ARROW_NATIVE_TYPED_SUM_MERGE", "1")
	t.Setenv("REDIS_ARROW_NATIVE_TYPED_SUM_FINISH", "0")
	negative := strings.Replace(sql, "*0.500", "*-1.001", 1)
	want, _ := h.query(negative)
	t.Setenv("REDIS_ARROW_NATIVE_TYPED_SUM_FINISH", "1")
	got, _ := h.query(negative)
	if !slices.Equal(got, want) || len(got) != 4 {
		t.Fatalf("compact HAVING order=%v, want %v", got, want)
	}
	m := projectedJoinMetrics(t, h, negative)
	if m["native_typed_sum_finish_plans"] != 1 || m["native_typed_sum_finish_rows"] != 4 ||
		m["reused_grouped_having_subtotal"] != 1 {
		t.Fatalf("expected exact compact HAVING and sort: %v", m)
	}
	distinct := strings.Replace(negative, "SELECT f.k", "SELECT DISTINCT f.k", 1)
	if m := projectedJoinMetrics(t, h, distinct); m["native_typed_sum_finish_plans"] != 0 {
		t.Fatalf("distinct projection used the compact finish: %v", m)
	}
	mismatch := strings.Replace(sql, "n.label='Germany')", "n.label='Japan')", 1)
	h.expectRows(mismatch)
	if m := projectedJoinMetrics(t, h, mismatch); m["reused_grouped_having_subtotal"] != 0 {
		t.Fatalf("mismatched filter reused the outer totals: %v", m)
	}
}
