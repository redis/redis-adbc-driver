// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
	"testing"
)

func TestWeightedRollupCastBounds(t *testing.T) {
	var rows int64 = 2
	m := &tableMeta{SnapshotRows: &rows, SnapshotArrow: &arrowSegmentProjection{
		Filter: "lead",
		Scales: map[string]int32{"qty": 0, "price": 2},
		Pages: []arrowSegmentBounds{{Rows: 1, IntegerBounds: map[string]arrowSegmentIntegerBounds{
			"qty": {Min: -9999999999, Max: 9999999999},
		}}, {Rows: 1, IntegerBounds: map[string]arrowSegmentIntegerBounds{"qty": {Min: 0, Max: 1}}}},
	}}
	qty, price := columnMeta{Name: "qty", Type: typeInt64}, columnMeta{Name: "price", Type: decimalType(7, 2)}
	target := decimalType(12, 2)
	if !weightedRollupCastFits(m, qty, target) || !weightedRollupCastFits(m, price, target) {
		t.Fatal("lossless integer and decimal casts declined")
	}
	for _, rangeBounds := range []arrowSegmentIntegerBounds{
		{Min: -10000000000, Max: 0}, {Min: 0, Max: 10000000000},
	} {
		m.SnapshotArrow.Pages[1].IntegerBounds["qty"] = rangeBounds
		if weightedRollupCastFits(m, qty, target) {
			t.Fatalf("out-of-range page admitted: %v", rangeBounds)
		}
	}
	delete(m.SnapshotArrow.Pages[1].IntegerBounds, "qty")
	if weightedRollupCastFits(m, qty, target) || weightedRollupCastFits(m, price, decimalType(12, 1)) {
		t.Fatal("missing stats or scale reduction admitted")
	}
	m.SnapshotArrow.Filter = "qty"
	m.SnapshotArrow.Pages = []arrowSegmentBounds{{Rows: 2, HasFilter: true, Min: -9, Max: 9}}
	if !weightedRollupCastFits(m, qty, target) {
		t.Fatal("leading-key bounds did not prove the cast")
	}
}

func TestWeightedRollupTailRequiresSoleEquality(t *testing.T) {
	base := &tableMeta{Columns: []columnMeta{{Name: "k", Type: typeInt64}},
		SnapshotArrow: &arrowSegmentProjection{Scales: map[string]int32{"k": 0}}}
	tail := &joinItem{prefix: "tail.", base: base}
	meta := &tableMeta{Columns: []columnMeta{
		{Name: "tail.k", Type: typeInt64}, {Name: "other.k", Type: typeInt64},
	}}
	left, right := &ColumnRef{Name: "other.k"}, &ColumnRef{Name: "tail.k"}
	eq := &Binary{Op: "=", L: left, R: right}
	at, key, field, ok := weightedRollupTailEdge(meta, tail, []Expr{eq})
	if !ok || at != 0 || key.Name != left.Name || field != "k" {
		t.Fatalf("exact equality declined: %d %v %s", at, key, field)
	}
	for _, predicates := range [][]Expr{{eq, eq}, {&Binary{Op: ">", L: left, R: right}}} {
		if _, _, _, ok := weightedRollupTailEdge(meta, tail, predicates); ok {
			t.Fatalf("unexpected terminal edge admitted: %v", predicates)
		}
	}
}

func TestWeightedRollupStatesPreserveExactAverageAndNulls(t *testing.T) {
	avg := &Func{Name: "AVG"}
	output := decimalType(38, 2)
	gp := &groupingPlan{slots: []groupingSlot{{name: "x"}}, aggs: []groupingAgg{{fn: avg, typ: output}}}
	part := func(key, id Value, val Value) *arrowFixedGroupState {
		acc := newAccumulator(avg)
		acc.add(val)
		return &arrowFixedGroupState{rep: map[string]Value{"x": key, "population": id}, accs: []*accumulator{acc}}
	}
	id := func(n int64) Value { return intValue(typeInt64, n) }
	partials := []*arrowFixedGroupState{
		part(id(1), id(10), id(2)),
		part(id(1), id(11), decimalLiteral(t, "8.00")),
		part(id(1), id(99), id(100)),
		part(id(1), nullValue(typeInt64), id(100)),
		part(id(2), id(10), nullValue(typeInt64)),
	}
	got, used, err := weightedRollupStates(t.Context(), gp, "population", partials, map[int64]int64{10: 2, 11: 1})
	if err != nil || !used || len(got) != 3 {
		t.Fatalf("states=%v used=%t err=%v", got, used, err)
	}
	merged, err := mergeRollupGroups(t.Context(), got, 1, gp.aggs)
	if err != nil || len(merged) != 2 {
		t.Fatalf("merged=%v err=%v", merged, err)
	}
	v, err := merged[0].accs[0].result(nil, output)
	null, nullErr := merged[1].accs[0].result(nil, output)
	if err != nil || nullErr != nil || v.Text() != "4.00" || !null.Null || partials[0].accs[0].count != 1 {
		t.Fatalf("weighted result=%v null group=%v original count=%d errs=%v/%v",
			v, null, partials[0].accs[0].count, err, nullErr)
	}
}

func TestWeightedRollupRangePlanPreservesWaveKeysAndReplyBounds(t *testing.T) {
	rows := int64(9)
	meta := &tableMeta{SnapshotRows: &rows, SnapshotArrow: &arrowSegmentProjection{Filter: "k"}}
	for i := int64(0); i < rows; i++ {
		meta.SnapshotArrow.Pages = append(meta.SnapshotArrow.Pages,
			arrowSegmentBounds{Rows: 1, HasFilter: true, Min: i * 10, Max: i*10 + 9})
	}
	p := []arrowRangeProbe{{key: 1, bucket: 1, threshold: 2}, {key: 85, bucket: 85, threshold: 86}}
	read, used, err := prepareArrowRangeCount(meta,
		arrowRangeCountPlan{Key: "k", Bucket: "k", Quantity: "k", Group: "k"}, p, nil)
	if err != nil || !used {
		t.Fatalf("prepare: used=%t err=%v", used, err)
	}
	first, middle, last := read.request(0), read.request(4), read.request(8)
	if first.scanned != 1 || last.scanned != 1 || len(first.args) != 5 || len(last.args) != 5 ||
		middle.args != nil || !slices.Equal(first.indices, []int{0}) || !slices.Equal(last.indices, []int{1}) {
		t.Fatalf("unexpected waves: first=%+v middle=%+v last=%+v", first, middle, last)
	}
	var work arrowRangeCountWork
	out := make(map[arrowRangeMatch]int64)
	if used, err := work.merge(t.Context(), out, first, []any{int64(1), int64(0), ""}, nil); err != nil || !used {
		t.Fatalf("valid first reply: used=%t err=%v", used, err)
	}
	if used, err := work.merge(t.Context(), out, last, []any{int64(2), int64(0), ""}, nil); err == nil || !used {
		t.Fatalf("invalid last reply: used=%t err=%v", used, err)
	}
	if work.commands != 1 || work.pages != 1 {
		t.Fatalf("invalid receipt altered prior work: %+v", work)
	}
}

func TestArrowWeightedAverageRollupLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_WEIGHTED_AVERAGE_ROLLUP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with V12 projected joins and RANGECOUNT")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.it_wroll_sales:d,i,b,c,q,p;public.it_wroll_cd:k,g,edu;"+
			"public.it_wroll_customer:k,cd,a,m;public.it_wroll_addr:k,country,state,county:text;"+
			"public.it_wroll_date:k,y;public.it_wroll_item:k,label")
	t.Setenv("REDIS_ARROW_LOCAL_INTEGER_OR", "1")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	tables := []string{"it_wroll_sales", "it_wroll_cd", "it_wroll_customer", "it_wroll_addr", "it_wroll_date", "it_wroll_item"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec("CREATE TABLE it_wroll_sales(d BIGINT,i BIGINT,b BIGINT,c BIGINT,q BIGINT,p DECIMAL(7,2))")
	h.exec("CREATE TABLE it_wroll_cd(k BIGINT,g VARCHAR,edu VARCHAR)")
	h.exec("CREATE TABLE it_wroll_customer(k BIGINT,cd BIGINT,a BIGINT,m BIGINT)")
	h.exec("CREATE TABLE it_wroll_addr(k BIGINT,country VARCHAR,state VARCHAR,county VARCHAR)")
	h.exec("CREATE TABLE it_wroll_date(k BIGINT,y BIGINT)")
	h.exec("CREATE TABLE it_wroll_item(k BIGINT,label VARCHAR)")
	// The first and last keys live in different four-page requests.
	h.exec(`INSERT INTO it_wroll_cd
		SELECT * FROM (VALUES (1,'F','Unknown'),(2,'M','X'),(2,'M','Y'),(40003,'M','X'),(NULL,'M','X')) v(k,g,edu)
		UNION ALL SELECT k,'M','unused' FROM generate_series(100,40000) g(k)`)
	h.exec("INSERT INTO it_wroll_customer VALUES (10,2,1,1),(11,40003,1,6),(12,99,1,1),(13,NULL,1,6),(14,2,2,1)")
	h.exec("INSERT INTO it_wroll_addr VALUES (1,'US','NY','Albany'),(2,'US','NY',NULL)")
	h.exec("INSERT INTO it_wroll_date VALUES (1,1998),(2,1999)")
	h.exec("INSERT INTO it_wroll_item VALUES (1,'widget'),(2,'nullavg')")
	h.exec(`INSERT INTO it_wroll_sales VALUES
		(1,1,1,10,2,NULL),(1,1,1,11,8,9.00),(1,1,1,12,100,500.00),(1,1,1,13,100,500.00),
		(1,2,1,14,NULL,NULL),(2,1,1,10,100,500.00)`)
	const sql = `SELECT i.label,a.country,a.state,a.county,GROUPING(i.label,a.country,a.state,a.county),
		AVG(CAST(s.q AS DECIMAL(12,2))),AVG(CAST(s.p AS DECIMAL(12,2)))
		FROM it_wroll_sales s,it_wroll_cd d1,it_wroll_cd d2,it_wroll_customer c,
			it_wroll_addr a,it_wroll_date d,it_wroll_item i
		WHERE s.d=d.k AND s.i=i.k AND s.b=d1.k AND s.c=c.k AND c.cd=d2.k AND c.a=a.k
			AND d1.g='F' AND d1.edu='Unknown' AND c.m IN (1,6,8,9,12,2)
			AND d.y=1998 AND a.state IN ('NY','MI')
		GROUP BY ROLLUP(i.label,a.country,a.state,a.county)
		ORDER BY 5,i.label NULLS FIRST,a.country NULLS FIRST,a.state NULLS FIRST,a.county NULLS FIRST`
	t.Setenv("REDIS_ARROW_WEIGHTED_AVERAGE_ROLLUP", "0")
	want, _ := h.query(sql)
	if len(want) != 9 {
		t.Fatalf("unexpected baseline rollup: %v", want)
	}
	t.Setenv("REDIS_ARROW_WEIGHTED_AVERAGE_ROLLUP", "1")
	for _, mode := range []struct {
		flag      string
		exchanges int64
	}{{"0", 2}, {"1", 1}} {
		t.Setenv("REDIS_ARROW_WEIGHTED_ROLLUP_RANGE_PIPELINE", mode.flag)
		got, _ := h.query(sql)
		if !slices.Equal(got, want) {
			t.Fatalf("weighted rollup = %v, want %v", got, want)
		}
		m := projectedJoinMetrics(t, h, sql)
		if m["weighted_average_rollup_plans"] != 1 || m["weighted_average_rollup_keys"] != 3 ||
			m["weighted_average_rollup_groups"] != 2 || m["segment_range_count_pages"] != 2 ||
			m["weighted_rollup_range_commands"] != 2 || m["weighted_rollup_range_exchanges"] != mode.exchanges {
			t.Fatalf("pipeline=%s: unexpected exact range work: %v", mode.flag, m)
		}
	}

	// This surviving source integer cannot fit the original cast. Both paths
	// must report the normal checked SQL error.
	h.exec("INSERT INTO it_wroll_sales VALUES (1,1,1,10,10000000000,1.00)")
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_WEIGHTED_AVERAGE_ROLLUP", mode)
		h.expectError(sql, "numeric field overflow")
	}
}
