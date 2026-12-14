// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math"
	"os"
	"strings"
	"testing"
)

const arrowCandidateKeyCountTestQuery = `
	SELECT c.id,concat(coalesce(c.name,''),':',c.id)
	FROM it_key_count_c c,it_key_count_a a,it_key_count_m m,
	     it_key_count_b b,it_key_count_i i,it_key_count_r r
	WHERE a.city='town' AND c.addr=a.k AND c.demo=m.k AND m.k=r.demo
	  AND c.house=b.k AND b.band=i.k AND i.lo>=11 AND i.hi<=11+5
	ORDER BY c.id NULLS FIRST LIMIT 100`

func TestBindArrowCandidateKeyCountJoin(t *testing.T) {
	const fixtures = `WITH
		it_key_count_c(id,name,addr,house,demo) AS (VALUES (1,'name',1,1,1)),
		it_key_count_a(k,city) AS (VALUES (1,'town')),
		it_key_count_m(k,other) AS (VALUES (1,1)),
		it_key_count_b(k,band) AS (VALUES (1,1)),
		it_key_count_i(k,lo,hi) AS (VALUES (1,11,16)),
		it_key_count_r(demo,other) AS (VALUES (1,1)) `
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{"shared intermediate key", "", "", true},
		{"different intermediate key", "m.k=r.demo", "m.other=r.demo", false},
		{"additional edge", "c.demo=m.k", "c.demo=m.k AND c.demo=r.demo", false},
		{"filtered return", "c.demo=m.k", "c.demo=m.k AND r.other=1", false},
		{"missing bound", "AND i.hi<=11+5", "", false},
		{"root predicate", "a.city='town'", "a.city='town' AND c.id>0", false},
		{"discarded value required", "c.id,concat", "r.other,concat", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := strings.Replace(arrowCandidateKeyCountTestQuery, tc.old, tc.replacement, 1)
			e, plan := deferredTestPlan(t, fixtures+query)
			bound, ok := bindArrowCandidateKeyCountJoin(plan, e.newEnv(t.Context(), plan.meta.types(), nil))
			if ok != tc.want {
				t.Fatalf("shape admitted = %v, want %v", ok, tc.want)
			}
			if !ok {
				return
			}
			if bound.key != "c.demo" || bound.fields[0].field() != "k" || bound.fields[1].field() != "demo" ||
				len(bound.candidate.sel.GroupBy) != 3 {
				t.Fatalf("incorrect candidate key or output footprint: %+v", bound)
			}
			for _, item := range bound.candidate.meta.join.items {
				var rows int64 = 3
				projection := &arrowSegmentProjection{
					Scales:  map[string]int32{},
					Strings: map[string]bool{},
					Pages:   []arrowSegmentBounds{{Rows: 3, IPCBytes: 96}},
				}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, projection
			}
			aggs := []*Func{{Name: "COUNT", Star: true}}
			env := e.newEnv(t.Context(), bound.candidate.meta.types(), nil)
			_, program, _, ok := bindArrowMultiJoinCapabilities(bound.candidate, bound.where, aggs, env, true, true, false, false, false)
			if !ok || len(program.Dimensions) != 3 || len(program.TextFilters) != 1 || len(program.Aggregate.Filters) != 2 {
				t.Fatalf("candidate prefix cannot run on the existing native protocol: %+v", program)
			}
		})
	}
}

func TestExpandArrowCandidateKeyCountGroups(t *testing.T) {
	count := &Func{Name: "COUNT", Star: true}
	group := func(key Value, n int64) aggGroup {
		return aggGroup{rep: map[string]Value{"c.demo": key}, results: map[*Func]Value{count: intValue(typeInt64, n)}}
	}
	groups := []aggGroup{
		group(intValue(typeInt64, -2), 2),
		group(nullValue(typeInt64), 10),
		group(intValue(typeInt64, 3), 10),
		group(intValue(typeInt64, 5), 3),
	}
	counts := [2]map[int64]int64{{-2: 2, 0: 1, 3: 1, 5: 2}, {-2: 3, 0: 1, 5: 1}}
	rows, ok := expandArrowCandidateKeyCountGroups(groups, count, "c.demo", counts)
	if !ok || len(rows) != 18 || rows[11]["c.demo"].I != -2 || rows[12]["c.demo"].I != 5 {
		t.Fatalf("rows=%v, accepted=%v", rows, ok)
	}
	counts[1][5] = math.MaxInt64
	rows, ok = expandArrowCandidateKeyCountGroups(groups, count, "c.demo", counts)
	if ok || rows != nil {
		t.Fatalf("oversized tail exposed partial results: rows=%v, accepted=%v", rows, ok)
	}
}

func TestArrowCandidateKeyCountJoinLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_CANDIDATE_KEY_COUNT_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with RANGECOUNT and native multiway joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", strings.Join([]string{
		"public.it_key_count_c:addr,house,demo,id,name", "public.it_key_count_a:k,city",
		"public.it_key_count_m:k,other", "public.it_key_count_b:k,band",
		"public.it_key_count_i:lo,hi,k", "public.it_key_count_r:demo,other",
	}, ";"))
	for _, table := range []string{"it_key_count_c", "it_key_count_a", "it_key_count_m", "it_key_count_b", "it_key_count_i", "it_key_count_r"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_key_count_c AS SELECT * FROM (VALUES
		(2,'beta',1,1,-2),(1,NULL,2,2,5),(3,'null key',1,1,NULL),(4,'missing',1,1,7),
		(5,'wrong city',3,1,-2),(6,'wrong band',1,3,-2)) v(id,name,addr,house,demo)`)
	h.exec(`CREATE TABLE it_key_count_a AS SELECT * FROM (VALUES (1,'town'),(1,'town'),(2,'town'),(3,'elsewhere')) v(k,city)`)
	h.exec(`CREATE TABLE it_key_count_m AS SELECT * FROM (VALUES (-2,1),(-2,2),(5,3),(7,4),(NULL,5)) v(k,other)`)
	h.exec(`CREATE TABLE it_key_count_b AS SELECT * FROM (VALUES (1,1),(2,2),(3,3)) v(k,band)`)
	h.exec(`CREATE TABLE it_key_count_i AS SELECT * FROM (VALUES (1,11,16),(2,12,15),(3,11,17)) v(k,lo,hi)`)
	h.exec(`CREATE TABLE it_key_count_r AS SELECT * FROM (VALUES (-2,1),(-2,2),(-2,3),(5,4),(NULL,5)) v(demo,other)`)
	query := strings.Replace(arrowCandidateKeyCountTestQuery, "LIMIT 100", "LIMIT 4 OFFSET 1", 1)
	for _, mode := range []struct{ join, pipeline string }{{"0", "0"}, {"1", "0"}, {"1", "1"}} {
		t.Setenv("REDIS_ARROW_CANDIDATE_KEY_COUNT_JOIN", mode.join)
		t.Setenv("REDIS_ARROW_CANDIDATE_KEY_COUNT_PIPELINE", mode.pipeline)
		h.expectRows(arrowCandidateKeyCountTestQuery,
			"1|:1", "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2",
			"2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2")
		h.expectRows(query, "2|beta:2", "2|beta:2", "2|beta:2", "2|beta:2")
		m := projectedJoinMetrics(t, h, query)
		if mode.join == "1" && (m["managed_candidate_key_count_joins"] != 1 || m["managed_candidate_key_count_keys"] != 3) ||
			mode.join == "0" && m["managed_candidate_key_count_joins"] != 0 {
			t.Fatalf("mode %+v: unexpected candidate join receipt: %v", mode, m)
		}
		if mode.join == "1" {
			exchanges := int64(2)
			if mode.pipeline == "1" {
				exchanges = 1
			}
			if m["managed_candidate_key_count_range_commands"] != 2 || m["managed_candidate_key_count_range_exchanges"] != exchanges {
				t.Fatalf("mode %+v: incorrect native exchanges: %v", mode, m)
			}
		}
	}
}
