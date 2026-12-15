// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strconv"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestArrowNativeCompositeIntermediate(t *testing.T) {
	capture := compactItemHavingCapture{
		keyType: typeInt64, dateType: typeDate, minimum: 4,
		labels: map[int64][]compactHavingLabel{
			-5: {{value: stringValue("A"), multiplicity: 3}, {value: stringValue("B"), multiplicity: 2}},
			6:  {{value: nullValue(typeString), multiplicity: 2}},
		},
	}
	cutoff, ok := capture.nativeCutoff()
	if !ok || cutoff != 1 {
		t.Fatalf("cutoff = %d, eligible = %t", cutoff, ok)
	}
	pairs := []compactHavingCount{
		{key: compactHavingPair{item: -5}, count: 2},
		{key: compactHavingPair{item: -5, nullDay: true}, count: 2},
		{key: compactHavingPair{item: 6, day: -365}, count: 3},
		{key: compactHavingPair{item: 9001, day: 1}, count: 5},
	}
	read := func(pairs []compactHavingCount, groups, limit int64) ([]compactHavingCount, int64, error) {
		meta := arrow.NewMetadata([]string{"redis.arrow.pair_count_groups"}, []string{strconv.FormatInt(groups, 10)})
		schema := arrow.NewSchema([]arrow.Field{
			{Name: "item", Type: arrow.PrimitiveTypes.Int64},
			{Name: "day", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
			{Name: "count", Type: arrow.PrimitiveTypes.Int64},
		}, &meta)
		builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		defer builder.Release()
		for _, pair := range pairs {
			builder.Field(0).(*array.Int64Builder).Append(pair.key.item)
			if pair.key.nullDay {
				builder.Field(1).(*array.Int64Builder).AppendNull()
			} else {
				builder.Field(1).(*array.Int64Builder).Append(pair.key.day)
			}
			builder.Field(2).(*array.Int64Builder).Append(pair.count)
		}
		batch := builder.NewRecordBatch()
		defer batch.Release()
		return readArrowCompositeIntermediate(t.Context(), batch, cutoff, limit)
	}
	counts, groups, err := read(pairs, 6, 20)
	if err != nil || groups != 6 || len(counts) != len(pairs) {
		t.Fatalf("failed to read native composite counts: rows=%v, groups=%d, error=%v", counts, groups, err)
	}
	capture.counts = counts
	rows, err := capture.rows(t.Context())
	if err != nil || len(rows) != 3 ||
		rows[0][0].S != "A" || rows[0][1].I != -5 || rows[0][2].Null || rows[0][3].I != 6 ||
		rows[1][0].S != "A" || !rows[1][2].Null || rows[1][3].I != 6 ||
		!rows[2][0].Null || rows[2][2].I != -365 || rows[2][3].I != 6 {
		t.Fatalf("failed exact SQL HAVING: rows=%v, error=%v", rows, err)
	}
	if _, _, err := read([]compactHavingCount{pairs[0], pairs[0]}, 2, 4); err == nil {
		t.Fatal("accepted duplicate native pair")
	}
	if _, _, err := read(pairs, 3, 20); err == nil {
		t.Fatal("accepted pair metadata below returned count")
	}
	if _, _, err := read(pairs, 6, 11); err == nil {
		t.Fatal("accepted native pair counts that exceed join budget")
	}
	if _, _, err := read([]compactHavingCount{{key: pairs[0].key, count: 1}}, 5, 10); err == nil {
		t.Fatal("accepted pair below the native cutoff")
	}
	if rows, groups, err := read(nil, 3, 5); err != nil || len(rows) != 0 || groups != 3 {
		t.Fatalf("failed empty qualifying set: rows=%v, groups=%d, error=%v", rows, groups, err)
	}
}

func TestArrowNativeCompositeIntermediatesLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_NATIVE_COMPOSITE_INTERMEDIATES_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("requires disposable Redis Software with Arrow composite pair counts")
	}
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	t.Setenv("REDIS_ARROW_COMPACT_ITEM_HAVING", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_native_pair_fact:sku,ds;public.it_native_pair_date:k,day,y")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	tables := []string{"it_native_pair_fact", "it_native_pair_date"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_native_pair_fact AS SELECT * FROM (VALUES (5,1),(5,2),(6,3),(6,3),(6,3),(99,4),(5,5),(NULL,3)) AS s(sku,ds)`)
	h.exec(`CREATE TABLE it_native_pair_date AS SELECT * FROM (VALUES (1,DATE '1970-01-01',2000),(2,DATE '1970-01-01',2001),(3,NULL,2002),(4,DATE '1970-01-02',2002),(5,DATE '1970-01-03',1999),(5,NULL,1998)) AS d(k,day,y)`)
	const grouped = `WITH i(k,name) AS (VALUES (5,'Alpha'),(5,'Alpine'),(5,'Another'),(5,'Beta'),(5,'Boston'),(6,NULL),(6,NULL)),
	pairs AS (
		SELECT sq.label,sq.k,d.day,COUNT(*) n
		FROM it_native_pair_fact f,it_native_pair_date d,(SELECT SUBSTRING(name,1,1) label,* FROM i) sq
		WHERE f.ds=d.k AND f.sku=sq.k AND d.y IN (2000,2000+1,2000+2,2000+3)
		GROUP BY sq.label,sq.k,d.day HAVING COUNT(*)>4
	)`
	const full = grouped + ` SELECT * FROM pairs ORDER BY k,day NULLS LAST,label NULLS LAST`
	const repeated = grouped + `
	SELECT k FROM (VALUES (5),(6),(99)) c(k) WHERE k IN (SELECT k FROM pairs)
	UNION ALL SELECT k FROM (VALUES (5),(6),(99)) w(k) WHERE k IN (SELECT k FROM pairs) ORDER BY k`
	for _, flag := range []string{"0", "1"} {
		t.Setenv(arrowCompositeIntermediateOption, flag)
		h.expectRows(full, "A|5|1970-01-01|6", "NULL|6|NULL|6")
		h.expectRows(repeated, "5", "5", "6", "6")
		metrics := projectedJoinMetrics(t, h, repeated)
		if flag == "1" && (metrics["native_composite_intermediate_plans"] != 1 ||
			metrics["native_composite_intermediate_pairs"] != 3 || metrics["native_composite_intermediate_rows"] != 2) ||
			flag == "0" && (metrics["native_composite_intermediate_plans"] != 0 || metrics["compact_item_having_plans"] != 1) {
			t.Fatalf("unexpected reuse or native execution for option %s: %v", flag, metrics)
		}
	}
}
