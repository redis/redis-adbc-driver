// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"slices"
	"testing"
)

func TestProjectedSemiKeyBounds(t *testing.T) {
	p := &arrowSegmentProjection{Filter: "k", Pages: []arrowSegmentBounds{
		{Min: -30, Max: -1, HasFilter: true}, {Min: 0, Max: 20, HasFilter: true},
	}}
	if lo, hi, ok := projectedSemiKeyBounds(p, []int{0, 1}, "k"); !ok || lo != -30 || hi != 20 {
		t.Fatalf("unexpected bounds %d %d %v", lo, hi, ok)
	}
	p.Pages[0].Min, p.Pages[1].Max = math.MinInt64, math.MaxInt64
	if _, _, ok := projectedSemiKeyBounds(p, []int{0, 1}, "k"); ok {
		t.Fatal("overflowing domain must decline")
	}
	if _, _, ok := projectedSemiKeyBounds(p, []int{0, 1}, "missing"); ok {
		t.Fatal("missing page bounds must decline")
	}
	s := segmentSemiKeys{lo: math.MinInt64, hi: math.MinInt64 + 3, bits: []byte{0b1001}}
	if !s.contains(math.MinInt64) || !s.contains(math.MinInt64+3) ||
		s.contains(math.MinInt64+1) || s.contains(math.MaxInt64) {
		t.Fatal("incorrect membership at signed integer limits")
	}
	if segmentSemiKeysetWorthwhile(150000, 8) || !segmentSemiKeysetWorthwhile(150000, 256) {
		t.Fatal("expected small probes to stay indexed and larger probes to use the keyset")
	}
}

func TestCompleteProjectedSemiKeysetPositionalReplies(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "k", Type: typeInt64}}}
	sq := &Subquery{Kind: SubqueryExists, semi: &semiJoin{outer: []outerRef{{name: "k"}}}}
	for _, mode := range []string{"0", "1"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("REDIS_ARROW_SEGMENT_KEYSET_REUSE", mode)
			metrics := &arrowHashScanMetrics{}
			ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
			e := &executor{}
			e.ensureCache()
			it := &scanIter{meta: meta, residual: &Unary{Op: "NOT", X: sq}, env: e.newEnv(ctx, meta.types(), nil)}
			if !it.pageProbes() {
				t.Fatal("the unbuilt bitmap cannot skip preparation")
			}
			e.cache.semi[sq] = &semiResult{built: true, projectedKeys: &segmentSemiKeys{lo: -5, hi: -5, bits: []byte{1}}}
			fields := snapshotReplyFields([]string{"k"})
			keys, _, err := it.keepReplies([]string{"match", "absent", "null"}, fields,
				[][]any{{"1", "-5", nil}, {"2", "9", nil}, {"3", nil, nil}})
			if err != nil || !slices.Equal(keys, []string{"absent", "null"}) {
				t.Fatalf("got %v, %v", keys, err)
			}
			if got := metrics.segmentSemiPositionalPages.Load(); got != metrics.segmentSemiReusedPages.Load() || (got == 1) != (mode == "1") {
				t.Fatalf("positional pages %d with setting %s", got, mode)
			}
			it.semiProbes = append(it.semiProbes, &Subquery{})
			if !it.pageProbes() {
				t.Fatal("an unresolved sibling still needs preparation")
			}
		})
	}
}

func TestArrowProjectedSemiKeyset(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEYSET_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEYSET_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYSET")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_arrow_keyset_inner:k,v")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_arrow_keyset_outer", "it_arrow_keyset_inner"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_arrow_keyset_outer AS SELECT x AS k FROM generate_series(-100,300) s(x) UNION ALL SELECT NULL")
	h.exec("CREATE TABLE it_arrow_keyset_inner AS SELECT x % 101 - 50 AS k, x AS v FROM generate_series(1,2500) s(x) UNION ALL SELECT NULL,0")
	const q = "SELECT COUNT(*) FROM it_arrow_keyset_outer o WHERE NOT EXISTS (SELECT 1 FROM it_arrow_keyset_inner i WHERE i.k = o.k)"
	t.Setenv("REDIS_ARROW_SEGMENT_KEYSET", "0")
	h.expectRows(q, "301")
	t.Setenv("REDIS_ARROW_SEGMENT_KEYSET", "1")
	h.expectRows(q, "301")
	if m := projectedJoinMetrics(t, h, q); m["segment_semijoin_keyset_pages"] != 1 || m["segment_semijoin_keyset_bytes"] != 13 {
		t.Fatalf("expected one 101-bit projected membership page: %v", m)
	}
	h.expectRows("SELECT COUNT(*) FROM it_arrow_keyset_outer o WHERE EXISTS (SELECT 1 FROM it_arrow_keyset_inner i WHERE i.k = o.k)", "101")
}

func TestArrowProjectedSemiKeysetReuse(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEYSET_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEYSET_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYSET")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_KEYSET", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_keyset_reuse_inner:k,v")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_keyset_reuse_outer", "it_keyset_reuse_inner"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_keyset_reuse_outer AS SELECT x AS k, x % 11 AS score FROM generate_series(1,32768) s(x) UNION ALL SELECT NULL,0")
	h.exec("CREATE TABLE it_keyset_reuse_inner AS SELECT (x % 12000)*2 AS k, x AS v FROM generate_series(1,48000) s(x) UNION ALL SELECT NULL,0")
	const q = `SELECT COUNT(*), SUM(o.k), SUM(o.score) FROM it_keyset_reuse_outer o
		WHERE o.k > 0 AND NOT EXISTS (SELECT 1 FROM it_keyset_reuse_inner i WHERE i.k = o.k)`
	var baselinePages, baselineBytes int64
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_KEYSET_REUSE", mode)
		h.expectRows(q, "20769|392899296|103849")
		m := projectedJoinMetrics(t, h, q)
		pages, bytes, reused := m["segment_semijoin_keyset_pages"], m["segment_semijoin_keyset_bytes"], m["segment_semijoin_reused_pages"]
		if mode == "0" {
			baselinePages, baselineBytes = pages, bytes
		}
		if pages == 0 || pages != baselinePages || bytes == 0 || bytes != baselineBytes || (reused > 0) != (mode == "1") {
			t.Fatalf("setting %s did not preserve keyset work or select the expected scan: %v", mode, m)
		}
		t.Logf("setting %s read %d bitmap pages and %d bytes, reused %d outer pages", mode, pages, bytes, reused)
	}
}

func TestArrowProjectedSemiKeysetHashFilter(t *testing.T) {
	if os.Getenv("REDIS_ARROW_ANTI_HASHFILTER_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_ANTI_HASHFILTER_EXTERNAL_TEST=1 on Redis Software with ARROW.HASHFILTER.ANTIBITMAP")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_KEYSET", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_hash_anti_inner:k,v")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_hash_anti_outer", "it_hash_anti_inner"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_hash_anti_outer AS SELECT x AS k, x % 11 AS score FROM generate_series(1,32768) s(x) UNION ALL SELECT NULL,0")
	h.exec("CREATE TABLE it_hash_anti_inner AS SELECT (x % 12000)*2 AS k, x AS v FROM generate_series(1,48000) s(x) UNION ALL SELECT NULL,0")
	const query = `SELECT COUNT(*), SUM(o.k), SUM(o.score) FROM it_hash_anti_outer o
		WHERE NOT EXISTS (SELECT 1 FROM it_hash_anti_inner i WHERE i.k = o.k)`
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_ANTI_HASHFILTER", mode)
		h.expectRows(query, "20770|392899296|103849")
		metrics := projectedJoinMetrics(t, h, query)
		if got := metrics["segment_semijoin_hash_filtered_rows"]; mode == "1" && got != 11999 || mode == "0" && got != 0 {
			t.Fatalf("unexpected projected anti bitmap receipt with gate %s: %v", mode, metrics)
		}
		t.Logf("gate %s sent %d Arrow IPC bytes", mode, metrics["ipc_bytes"])
	}
	// A failing predicate to the left must still see a row that the
	// optional anti bitmap would reject.
	h.expectError(`SELECT COUNT(*) FROM it_hash_anti_outer o WHERE 1 / (o.k - 2) > 0
		AND NOT EXISTS (SELECT 1 FROM it_hash_anti_inner i WHERE i.k = o.k)`, "division by zero")
}
