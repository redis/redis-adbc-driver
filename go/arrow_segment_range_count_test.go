// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestArrowRangeCountsMerge(t *testing.T) {
	record := func(index uint32, group, n int64) string {
		out := binary.LittleEndian.AppendUint32(nil, index)
		out = binary.LittleEndian.AppendUint64(out, uint64(group))
		out = binary.LittleEndian.AppendUint64(out, uint64(n))
		return string(out)
	}
	out := make(map[arrowRangeMatch]int64)
	replies := []any{int64(5), int64(4), record(0, math.MinInt64, 2) + record(0, 0, 2) + record(1, 3, 1)}
	retained, size, ok := mergeArrowRangeCounts(out, replies, 5, []int{2, 4})
	if !ok || retained != 4 || size != 60 || out[arrowRangeMatch{2, math.MinInt64}] != 2 ||
		out[arrowRangeMatch{2, 0}] != 2 || out[arrowRangeMatch{4, 3}] != 1 {
		t.Fatalf("unexpected exact range partial %v, retained %d, bytes %d, valid %v", out, retained, size, ok)
	}
	for _, bad := range []string{
		"",
		record(2, 0, 1), record(0, 3, 2) + record(0, 3, 1), record(0, 3, 2) + record(0, 4, 3),
		record(0, 3, 0), record(0, 3, -1),
	} {
		if _, _, ok := mergeArrowRangeCounts(make(map[arrowRangeMatch]int64), []any{int64(5), int64(4), bad}, 5, []int{2, 4}); ok {
			t.Fatal("accepted invalid range partial")
		}
	}
}

func TestArrowRangeCountExactPagePredicates(t *testing.T) {
	spec := arrowRangeCountPlan{Key: "key", Quantity: "quantity"}
	page := arrowSegmentBounds{HasFilter: true, Min: 10, Max: 20,
		IntegerBounds: map[string]arrowSegmentIntegerBounds{"key": {Min: -5, Max: 5}}}
	if arrowRangePageMayMatch(page, "quantity", spec, arrowRangeProbe{key: 2, threshold: 10}) ||
		arrowRangePageMayMatch(page, "quantity", spec, arrowRangeProbe{key: 6, threshold: 12}) ||
		!arrowRangePageMayMatch(page, "quantity", spec, arrowRangeProbe{key: 2, threshold: 11}) {
		t.Fatal("strict range-count page predicate changed")
	}
}

func TestSQLProjectedRangeCount(t *testing.T) {
	if os.Getenv("REDIS_ARROW_RANGE_COUNT_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_RANGE_COUNT_EXTERNAL_TEST=1 on Redis Software with RANGECOUNT")
	}
	minimum := snowflakeMinFactRows
	snowflakeMinFactRows = 8192
	t.Cleanup(func() { snowflakeMinFactRows = minimum })
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_rng_stock:qty,sku,day,warehouse;public.it_rng_date:k,week,day,yr;public.it_rng_returns:id,sku;public.it_rng_unsafe_returns:id,sku;public.it_rng_sales:sold,sku,ship,qty,promo,id,cd,hd;public.it_rng_cd:k,status;public.it_rng_hd:k,buy")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	tables := []string{"it_rng_sales", "it_rng_stock", "it_rng_date", "it_rng_wh", "it_rng_item", "it_rng_promo", "it_rng_returns", "it_rng_unsafe_returns", "it_rng_cd", "it_rng_hd", "it_rng_dup_item"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_rng_sales (id BIGINT, sku BIGINT, sold BIGINT, ship BIGINT, qty BIGINT, promo BIGINT, cd BIGINT, hd BIGINT)`)
	h.exec(`INSERT INTO it_rng_sales SELECT CASE WHEN i=78 THEN CAST('-9223372036854775808' AS BIGINT)
		WHEN i=91 THEN 9223372036854775807 WHEN i=104 THEN NULL ELSE i END,
		i%32,14+i%28,14+i%28+i%12,i%9,
		CASE WHEN i%5=0 THEN NULL WHEN i%7=0 THEN 2 ELSE 1 END,
		CASE WHEN i%17=0 THEN NULL ELSE i%4 END,
		CASE WHEN i%19=0 THEN NULL ELSE i%3 END FROM generate_series(0,8191) g(i)`)
	h.exec(`CREATE TABLE it_rng_stock (qty BIGINT, sku BIGINT, day BIGINT, warehouse BIGINT)`)
	h.exec(`INSERT INTO it_rng_stock SELECT (i*7+i/32)%12,i%32,14+(i/32)%28,(i/32)%3
		FROM generate_series(0,2047) g(i) UNION ALL SELECT 1,0,14,0 UNION ALL SELECT 1,0,14,0
		UNION ALL SELECT 0,0,14,NULL`)
	h.exec(`CREATE TABLE it_rng_date (k BIGINT, week BIGINT, day DATE, yr BIGINT)`)
	h.exec(`INSERT INTO it_rng_date SELECT i,i/7,CASE WHEN i IN (18,50) THEN NULL ELSE DATE '2000-01-01'+CAST(i AS INTEGER) END,
		CASE WHEN i BETWEEN 14 AND 41 THEN 1999 ELSE 2000 END FROM generate_series(0,127) g(i)`)
	h.exec(`CREATE TABLE it_rng_wh (k BIGINT, label VARCHAR(16))`)
	h.exec(`INSERT INTO it_rng_wh VALUES (0,'w0'),(1,'w1'),(2,'w2')`)
	h.exec(`CREATE TABLE it_rng_item (k BIGINT, label VARCHAR(16))`)
	h.exec(`INSERT INTO it_rng_item SELECT i, 'i'||CAST(i%4 AS VARCHAR) FROM generate_series(0,31) g(i)`)
	h.exec(`CREATE TABLE it_rng_promo (k BIGINT)`)
	h.exec(`INSERT INTO it_rng_promo VALUES (1),(1),(NULL)`)
	h.exec(`CREATE TABLE it_rng_cd (k BIGINT, status VARCHAR(8))`)
	h.exec(`INSERT INTO it_rng_cd VALUES (0,'D'),(1,'S'),(2,'D'),(2,'D'),(3,NULL),(NULL,'D')`)
	h.exec(`CREATE TABLE it_rng_hd (k BIGINT, buy VARCHAR(8))`)
	h.exec(`INSERT INTO it_rng_hd VALUES (0,'>10000'),(1,'1200'),(2,'>10000'),(NULL,'>10000')`)
	h.exec(`CREATE TABLE it_rng_dup_item (k BIGINT, label VARCHAR(16))`)
	h.exec(`INSERT INTO it_rng_dup_item SELECT * FROM it_rng_item UNION ALL SELECT 2,'other'`)
	h.exec(`CREATE TABLE it_rng_returns (id BIGINT, sku BIGINT)`)
	// Keep a large nonmatching leaf and exactly two copies of each
	// matching pair, including the signed extrema and NULL rows.
	returns := `SELECT CASE WHEN i=78 THEN CAST('-9223372036854775808' AS BIGINT)
		WHEN i=91 THEN 9223372036854775807 WHEN i=104 THEN NULL ELSE i END,i%32
		FROM generate_series(0,1023) g(i) WHERE i%13=0`
	noise := ` SELECT i, i%32 FROM generate_series(10000,24415) g(i) UNION ALL SELECT 78,NULL
		UNION ALL SELECT 9223372036854775807,30`
	leafRows := returns + " UNION ALL " + returns + " UNION ALL " + noise
	h.exec(`INSERT INTO it_rng_returns ` + leafRows)
	h.exec(`CREATE TABLE it_rng_unsafe_returns (id BIGINT, sku BIGINT)`)
	h.exec(`INSERT INTO it_rng_unsafe_returns ` + leafRows + " UNION ALL SELECT 78,9223372036854775807")
	const query = `SELECT i.label,w.label,s.week,
		SUM(CASE WHEN p.k IS NULL THEN 1 ELSE 0 END) no_promo,
		SUM(CASE WHEN p.k IS NOT NULL THEN 1 ELSE 0 END) promo, COUNT(*) total
		FROM it_rng_sales f
		JOIN it_rng_stock v ON f.sku=v.sku
		JOIN it_rng_wh w ON w.k=v.warehouse
		JOIN it_rng_item i ON i.k=f.sku
		JOIN it_rng_cd cd ON cd.k=f.cd
		JOIN it_rng_hd hd ON hd.k=f.hd
		JOIN it_rng_date s ON f.sold=s.k
		JOIN it_rng_date b ON v.day=b.k
		JOIN it_rng_date d ON f.ship=d.k
		LEFT JOIN it_rng_promo p ON f.promo=p.k
		LEFT JOIN it_rng_returns r ON r.id=f.id AND r.sku=f.sku
		WHERE s.week=b.week AND v.qty<f.qty AND d.day>s.day+5 AND s.yr=1999 AND cd.status='D' AND hd.buy='>10000'
		GROUP BY i.label,w.label,s.week
		ORDER BY total DESC NULLS FIRST,i.label NULLS FIRST,w.label NULLS FIRST,s.week NULLS FIRST LIMIT 100`
	type stock struct{ sku, week, qty, warehouse int }
	var stockRows []stock
	for i := 0; i < 2048; i++ {
		stockRows = append(stockRows, stock{i % 32, (14 + (i/32)%28) / 7, (i*7 + i/32) % 12, (i / 32) % 3})
	}
	stockRows = append(stockRows, stock{0, 2, 1, 0}, stock{0, 2, 1, 0})
	type key struct{ item, warehouse, week int }
	type count struct{ no, promo, total int }
	groups := make(map[key]count)
	for i := 0; i < 8192; i++ {
		if i%12 <= 5 || (14+i%28) == 18 || (14+i%28+i%12) == 50 ||
			i%17 == 0 || i%19 == 0 || i%4 == 1 || i%4 == 3 || i%3 == 1 {
			continue
		}
		week := (14 + i%28) / 7
		dup := 1
		if i < 1024 && i%13 == 0 && i != 104 {
			dup = 2
		}
		if i%4 == 2 {
			dup *= 2
		}
		promoted := i%5 != 0 && i%7 != 0
		if promoted {
			dup *= 2
		}
		for _, v := range stockRows {
			if v.sku != i%32 || v.week != week || v.qty >= i%9 {
				continue
			}
			k := key{i % 4, v.warehouse, week}
			c := groups[k]
			c.total += dup
			if !promoted {
				c.no += dup
			} else {
				c.promo += dup
			}
			groups[k] = c
		}
	}
	order := make([]key, 0, len(groups))
	for k := range groups {
		order = append(order, k)
	}
	slices.SortFunc(order, func(a, b key) int {
		if c := cmp.Compare(groups[b].total, groups[a].total); c != 0 {
			return c
		}
		if c := cmp.Compare(a.item, b.item); c != 0 {
			return c
		}
		if c := cmp.Compare(a.warehouse, b.warehouse); c != 0 {
			return c
		}
		return cmp.Compare(a.week, b.week)
	})
	var want []string
	for _, k := range order[:min(len(order), 100)] {
		c := groups[k]
		want = append(want, fmt.Sprintf("i%d|w%d|%d|%d|%d|%d", k.item, k.warehouse, k.week, c.no, c.promo, c.total))
	}
	t.Setenv("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS", "0")
	var before, intended int64
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_RANGE_COUNT", mode)
		t.Setenv("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT", "0")
		h.expectRows(query, want...)
		m := projectedJoinMetrics(t, h, query)
		rows := m["segment_range_count_rows"]
		if mode == "0" {
			before = m["rows"]
			if rows != 0 {
				t.Fatalf("disabled range count read %d rows", rows)
			}
		} else {
			intended = m["rows"]
			if rows == 0 {
				t.Fatalf("eligible range count did not run: %v", m)
			}
		}
	}
	t.Logf("range-count join decoded %d -> %d rows", before, intended)

	t.Setenv("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT", "1")
	h.expectRows(query, want...)
	pair := projectedJoinMetrics(t, h, query)
	if pair["segment_left_pair_count_probes"] == 0 || pair["rows"] >= intended {
		t.Fatalf("projected LEFT join did not replace decoded rows: %v", pair)
	}
	t.Logf("LEFT pair count decoded %d -> %d rows with %d probes", intended, pair["rows"], pair["segment_left_pair_count_probes"])

	for _, unsafe := range []string{
		strings.Replace(query, "it_rng_returns", "it_rng_unsafe_returns", 1),
		strings.Replace(query, "WHEN p.k IS NULL", "WHEN r.id IS NULL", 1),
		strings.Replace(query, "r.sku=f.sku", "r.sku=f.sku AND r.id < 512", 1),
	} {
		t.Setenv("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT", "0")
		reference, _ := h.query(unsafe)
		t.Setenv("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT", "1")
		h.expectRows(unsafe, reference...)
		m := projectedJoinMetrics(t, h, unsafe)
		if m["segment_left_pair_count_probes"] != 0 || m["segment_range_count_rows"] == 0 {
			t.Fatalf("unsafe LEFT join did not fall back to the original range path: %v", m)
		}
	}

	t.Setenv("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS", "1")
	h.expectRows(query, want...)
	grouped := projectedJoinMetrics(t, h, query)
	if grouped["segment_range_retained_groups"] == 0 || grouped["segment_left_pair_count_probes"] != 0 {
		t.Fatalf("V4 grouped retained inputs were declined: %v", grouped)
	}
	t.Logf("V4 retained groups %d, raw rows %d, previous range inputs %d", grouped["segment_range_retained_groups"],
		grouped["rows"], pair["segment_range_count_inputs"])

	duplicateItem := strings.Replace(query, "it_rng_item i", "it_rng_dup_item i", 1)
	t.Setenv("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS", "0")
	reference, _ := h.query(duplicateItem)
	t.Setenv("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS", "1")
	h.expectRows(duplicateItem, reference...)
	m := projectedJoinMetrics(t, h, duplicateItem)
	if m["segment_range_retained_groups"] != 0 {
		t.Fatalf("duplicate item keys must keep the original join: %v", m)
	}
	dateError := strings.Replace(query, "d.day>s.day+5", "d.day>s.day+2147483647", 1)
	h.expectError(dateError, "date out of range")

	for _, timing := range []struct{ env, gate string }{
		{"REDIS_ARROW_LEFT_PAIR_COUNT_TIMING", "REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT"},
		{"REDIS_ARROW_RANGE_RETAINED_GROUPS_TIMING", "REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS"},
	} {
		if os.Getenv(timing.env) != "1" {
			continue
		}
		t.Setenv("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT", "1")
		t.Setenv("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS", "0")
		var timings [2][]time.Duration
		for i := range 8 {
			for _, n := range []int{i % 2, 1 - i%2} {
				t.Setenv(timing.gate, []string{"0", "1"}[n])
				start := time.Now()
				h.expectRows(query, want...)
				timings[n] = append(timings[n], time.Since(start))
			}
		}
		for _, samples := range timings {
			slices.Sort(samples)
		}
		median := func(samples []time.Duration) time.Duration {
			return (samples[len(samples)/2-1] + samples[len(samples)/2]) / 2
		}
		t.Logf("%s paired exact SQL latency %v -> %v, samples %v -> %v", timing.gate,
			median(timings[0]), median(timings[1]), timings[0], timings[1])
	}
}
