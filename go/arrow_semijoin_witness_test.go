// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"slices"
	"testing"
)

func TestMergeProjectedSemiWitnessReply(t *testing.T) {
	encode := func(member byte, vals ...int64) []byte {
		buf := []byte{member}
		for _, v := range vals {
			buf = binary.LittleEndian.AppendUint64(buf, uint64(v))
		}
		return buf
	}
	set := &semiWitnessSet{requested: map[int64]struct{}{-17: {}, 33: {}}, ranges: map[int64]semiWitnessRange{}}
	for _, input := range [][]byte{
		append(encode(0, -17, -3, 4), encode(0, 33, 12, 12)...),
		encode(0, -17, -1, math.MaxInt64),
	} {
		if _, err := mergeSemiWitnessReply(bytes.NewReader(input), []*semiWitnessSet{set}, []int64{-17, 33}, true, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := set.ranges[-17]; got != (semiWitnessRange{min: -3, max: math.MaxInt64}) {
		t.Fatalf("merged witness = %+v", got)
	}
	for _, invalid := range [][]byte{
		encode(1, -17, 7, 7), encode(0, -18, 7, 7), encode(0, -17, 8, 7),
		encode(0, -17, 8), append(encode(0, 33, 7, 7), encode(0, 33, 7, 8)...),
	} {
		if _, err := mergeSemiWitnessReply(bytes.NewReader(invalid), []*semiWitnessSet{set}, []int64{-17, 33}, true, true); err == nil {
			t.Fatalf("accepted invalid witness %x", invalid)
		}
	}
	self := []*semiWitnessSet{{ranges: make(map[int64]semiWitnessRange), self: true}}
	for _, streamed := range []bool{false, true} {
		if _, err := mergeSemiWitnessReply(bytes.NewReader(encode(0, 33, 33, 33)), self, []int64{33}, streamed, true); err != nil {
			t.Fatalf("rejected positive self witness: %v", err)
		}
		if _, err := mergeSemiWitnessReply(bytes.NewReader(encode(0, 33, 33, 34)), self, []int64{33}, streamed, true); err == nil {
			t.Fatal("accepted a different witness for a self key")
		}
	}
}

func TestUnresolvedSemiWitnessPages(t *testing.T) {
	original := []int64{math.MinInt64, -10, 1, 5, 11, math.MaxInt64}
	remaining := []int64{-10, 11, math.MaxInt64}
	pages := []semiWitnessPage{{0, 0, 3}, {1, 2, 4}, {2, 3, 6}, {3, 5, 6}}
	got := unresolvedSemiWitnessPages(nil, pages, original, remaining)
	want := []semiWitnessPage{{0, 0, 1}, {2, 1, 3}, {3, 2, 3}}
	if !slices.Equal(got, want) {
		t.Fatalf("unresolved pages %v, want %v", got, want)
	}
	if keys := semiWitnessBatchKeys(remaining, got[1:]); !slices.Equal(keys, remaining[1:]) {
		t.Fatalf("unresolved ordered key union %v", keys)
	}
	if empty := unresolvedSemiWitnessPages(nil, pages, original, nil); len(empty) != 0 {
		t.Fatalf("resolved keys left some pages: %v", empty)
	}
}

func TestArrowProjectedSemiWitness(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYWITNESS")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_arrow_witness_line:k,v,l,r")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_arrow_witness_outer", "it_arrow_witness_line", "it_arrow_witness_label"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_arrow_witness_outer AS
		SELECT x-100 AS k, CAST(1 AS BIGINT) AS v, 1 AS id FROM generate_series(0,350) s(x)
		UNION ALL SELECT NULL,1,1 UNION ALL SELECT 17,NULL,1`)
	h.exec(`CREATE TABLE it_arrow_witness_line AS
		SELECT x AS k, CAST(1 AS BIGINT) AS v, CAST('1995-01-03' AS DATE) AS l, CAST('1995-01-02' AS DATE) AS r
			FROM generate_series(-50,199) s(x)
		UNION ALL SELECT x, 2, CASE WHEN x % 2 = 0 THEN CAST('1995-01-03' AS DATE) ELSE CAST('1995-01-01' AS DATE) END,
			CAST('1995-01-02' AS DATE) FROM generate_series(-50,199) s(x)
		UNION ALL SELECT x, NULL, CAST('1995-01-03' AS DATE), CAST('1995-01-02' AS DATE) FROM generate_series(-50,199) s(x)
		UNION ALL SELECT NULL,2,CAST('1995-01-03' AS DATE),CAST('1995-01-02' AS DATE)`)
	h.exec("CREATE TABLE it_arrow_witness_label AS SELECT 1 AS id, 'label' AS label")
	const query = `SELECT l.label, COUNT(*) FROM it_arrow_witness_outer o
	JOIN it_arrow_witness_label l ON o.id=l.id
	WHERE EXISTS (SELECT 1 FROM it_arrow_witness_line a WHERE a.k=o.k AND a.v<>o.v)
		AND NOT EXISTS (SELECT 1 FROM it_arrow_witness_line b WHERE b.k=o.k AND o.v<>b.v AND b.l>b.r)
	GROUP BY l.label`
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS", "0")
	h.expectRows(query, "label|125")
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS", "1")
	t.Setenv("REDIS_ARROW_COMPACT_KEY_WITNESS", "0")
	h.expectRows(query, "label|125")
	legacy := projectedJoinMetrics(t, h, query)
	if legacy["segment_semijoin_witness_pages"] != 1 || legacy["segment_semijoin_witness_bytes"] != 25*500 {
		t.Fatalf("expected both witnesses from one projected page: %v", legacy)
	}

	t.Setenv("REDIS_ARROW_COMPACT_KEY_WITNESS", "1")
	h.expectRows(query, "label|125")
	if os.Getenv("REDIS_ARROW_COMPACT_KEY_WITNESS_EXTERNAL_TEST") == "1" {
		compact := projectedJoinMetrics(t, h, query)
		if compact["segment_semijoin_witness_compact_replies"] != 1 ||
			compact["segment_semijoin_witness_pages"] != legacy["segment_semijoin_witness_pages"] ||
			compact["segment_semijoin_witness_bytes"] >= legacy["segment_semijoin_witness_bytes"] ||
			compact["segment_semijoin_witness_request_key_bytes"] >= legacy["segment_semijoin_witness_request_key_bytes"] {
			t.Fatalf("expected smaller requests and replies for identical witnesses: v1=%v v2=%v", legacy, compact)
		}
		t.Logf("request key bytes %d -> %d, reply bytes %d -> %d",
			legacy["segment_semijoin_witness_request_key_bytes"], compact["segment_semijoin_witness_request_key_bytes"],
			legacy["segment_semijoin_witness_bytes"], compact["segment_semijoin_witness_bytes"])
	}
}

func TestSelectSemiWitnessPages(t *testing.T) {
	p := &arrowSegmentProjection{Filter: "k", Scales: map[string]int32{"k": 0, "v": 0}, Pages: []arrowSegmentBounds{
		{Rows: 1, HasFilter: true, Min: 10, Max: 20, IntegerBounds: map[string]arrowSegmentIntegerBounds{"v": {Min: math.MinInt64, Max: math.MinInt64}}},
		{Rows: 1, HasFilter: true, Min: math.MinInt64, Max: -10},
		{Rows: 1, HasFilter: true, Min: math.MaxInt64, Max: math.MaxInt64},
		{Rows: 1},
		{Rows: 1, HasFilter: true, Min: -9, Max: -3},
	}}
	pages, err := p.allPages(5)
	if err != nil {
		t.Fatal(err)
	}
	keys := []int64{math.MinInt64, -10, 0, 10, 20, math.MaxInt64}
	want := []semiWitnessPage{{0, 3, 5}, {1, 0, 2}, {2, 5, 6}}
	got := selectSemiWitnessPages(p, pages, "k", keys, true)
	if !slices.Equal(got, want) {
		t.Fatalf("primary page selection: %v, want %v", got, want)
	}
	if batch := semiWitnessBatchKeys(keys, got); !slices.Equal(batch, []int64{math.MinInt64, -10, 10, 20, math.MaxInt64}) {
		t.Fatalf("disjoint ordered key union: %v", batch)
	}
	if batch := semiWitnessBatchKeys(keys, []semiWitnessPage{{0, 2, 5}, {1, 1, 4}, {2, 3, 4}}); !slices.Equal(batch, keys[1:5]) {
		t.Fatalf("overlapping key union: %v", batch)
	}
	if got := selectSemiWitnessPages(p, pages, "k", keys, false); len(got) != 5 || !slices.Equal(semiWitnessBatchKeys(keys, got), keys) {
		t.Fatalf("disabled pruning: %v", got)
	}
	if got := selectSemiWitnessPages(p, pages, "v", keys, true); len(got) != 5 || got[0] != (semiWitnessPage{0, 0, 1}) || !slices.Equal(semiWitnessBatchKeys(keys, got), keys) {
		t.Fatalf("legacy or NULL secondary bounds must preserve uncovered keys: %v", got)
	}
	if _, err := p.allPages(6); err == nil {
		t.Fatal("partial manifest must decline")
	}
}

func TestArrowProjectedSemiWitnessSparse(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYWITNESS")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_arrow_sparse_witness_inner:k,v,l,r")
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS", "1")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_arrow_sparse_witness_outer", "it_arrow_sparse_witness_inner", "it_arrow_sparse_witness_label"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_arrow_sparse_witness_outer AS
		SELECT x AS k, CAST(1 AS BIGINT) AS v, 1 AS id FROM generate_series(-39000,-38901) s(x)
		UNION ALL SELECT x,1,1 FROM generate_series(39000,39099) s(x)
		UNION ALL SELECT NULL,1,1 UNION ALL SELECT -38999,NULL,1 UNION ALL SELECT 50000,1,1`)
	h.exec(`CREATE TABLE it_arrow_sparse_witness_inner AS
		SELECT x AS k, CAST(1 + ABS(x % 2) AS BIGINT) AS v,
			CASE WHEN ABS(x % 4) = 1 THEN CAST('1995-01-03' AS DATE) ELSE CAST('1995-01-01' AS DATE) END AS l,
			CAST('1995-01-02' AS DATE) AS r FROM generate_series(-40000,39999) s(x)`)
	h.exec("CREATE TABLE it_arrow_sparse_witness_label AS SELECT 1 AS id, 'label' AS label")
	const query = `SELECT l.label, COUNT(*) FROM it_arrow_sparse_witness_outer o
	JOIN it_arrow_sparse_witness_label l ON o.id=l.id
	WHERE EXISTS (SELECT 1 FROM it_arrow_sparse_witness_inner a WHERE a.k=o.k AND a.v<>o.v)
		AND NOT EXISTS (SELECT 1 FROM it_arrow_sparse_witness_inner b WHERE b.k=o.k AND o.v<>b.v AND b.l>b.r)
	GROUP BY l.label`
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS_PRUNING", "0")
	h.expectRows(query, "label|50")
	before := projectedJoinMetrics(t, h, query)
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS_PRUNING", "1")
	h.expectRows(query, "label|50")
	after := projectedJoinMetrics(t, h, query)
	pages := after["segment_semijoin_witness_pages"]
	pruned := after["segment_semijoin_witness_pages_pruned"]
	if pages == 0 || pruned == 0 || pages+pruned != before["segment_semijoin_witness_pages"] ||
		after["segment_semijoin_witness_request_key_bytes"] >= before["segment_semijoin_witness_request_key_bytes"] ||
		after["segment_semijoin_witness_bytes"] != before["segment_semijoin_witness_bytes"] {
		t.Fatalf("witness pruning must save pages and request bytes with identical replies: off=%v on=%v", before, after)
	}
	t.Logf("witness pages %d -> %d, request key bytes %d -> %d", pages+pruned, pages,
		before["segment_semijoin_witness_request_key_bytes"], after["segment_semijoin_witness_request_key_bytes"])
}
