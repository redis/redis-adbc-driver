// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

const checkedThirdJoinQuery = `SELECT s.label,s.note,
	SUM(CASE WHEN r.rday-f.sday <= 30 THEN 1 ELSE 0 END) short,
	SUM(CASE WHEN r.rday-f.sday > 30 AND r.rday-f.sday <= 60 THEN 1 ELSE 0 END) mid
	FROM it_third_f f,it_third_r r,it_third_s s,it_third_d d1,it_third_d d2
	WHERE d2.yr=2001 AND d2.mon=8 AND f.t=r.t AND f.item=r.item
	AND f.sday=d1.k AND r.rday=d2.k AND f.c=r.c AND f.store=s.k
	GROUP BY s.label,s.note ORDER BY s.label,s.note NULLS FIRST`

const checkedThirdJoinSources = `WITH
	it_third_f(t,item,c,sday,store) AS (VALUES (1,1,10,100,1)),
	it_third_r(t,item,c,rday) AS (VALUES (1,1,10,130)),
	it_third_s(k,label,note) AS (VALUES (1,'Shop','A')),
	it_third_d(k,yr,mon) AS (VALUES (100,2001,8),(130,2001,8)) `

func TestBindArrowCheckedThirdJoinKey(t *testing.T) {
	for _, tt := range []struct {
		name, from, to string
		want           bool
	}{
		{name: "exact range shape", want: true},
		{name: "missing third equality", from: " AND f.c=r.c", to: ""},
		{name: "non-equality", from: "f.c=r.c", to: "f.c>=r.c"},
		{name: "other range operand", from: "r.rday-f.sday > 30", to: "f.sday-r.rday > 30"},
		{name: "global descriptor mixed with fact", from: "GROUP BY s.label,s.note", to: "GROUP BY s.label,s.note,f.t"},
		{name: "computed CASE result", from: "THEN 1 ELSE 0", to: "THEN 2 ELSE 0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, checkedThirdJoinSources+strings.Replace(checkedThirdJoinQuery, tt.from, tt.to, 1))
			original := plan.sel.Where
			c, ok := bindArrowThirdJoin(plan, wherePlan{residual: original}, plan.aggregateCalls())
			if ok != tt.want {
				t.Fatalf("admitted=%v want=%v", ok, tt.want)
			}
			if ok && (len(c.plan.sel.GroupBy) != 5 || len(c.descriptors) != 2 ||
				c.descriptorKey.Name != "s.k" || c.deferredKey[0].Name != "f.c" || c.deferredKey[1].Name != "r.c" ||
				plan.sel.Where != original || c.plan.sel.Where == original) {
				t.Fatalf("wrong tuple/descriptor scope: %+v", c)
			}
			if !ok {
				return
			}
			for _, item := range plan.meta.join.items {
				var rows int64 = 2
				projection := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{},
					Pages: []arrowSegmentBounds{{Rows: 2, IPCBytes: 96}}}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, projection
			}
			env := e.newEnv(t.Context(), c.plan.meta.types(), nil)
			bound, program, _, native := bindArrowMultiJoinCapabilities(c.plan, c.where, []*Func{{Name: "COUNT", Star: true}},
				env, true, true, false, false, false)
			if !native || len(program.Dimensions) != 4 || len(program.Aggregate.Groups) != 5 {
				t.Fatalf("private tuple plan doesn't fit the existing native protocol: %+v", program)
			}
			t.Setenv(arrowThirdJoinNativeEqualityOption, "")
			if _, ok := c.nativeEquality(arrowTableJoinProjectionCommand, bound, program); ok {
				t.Fatal("V17 must be disabled by default")
			}
			t.Setenv(arrowThirdJoinNativeEqualityOption, "1")
			pair, ok := c.nativeEquality(arrowTableJoinProjectionCommand, bound, program)
			if !ok || pair.Left >= pair.Right {
				t.Fatal("deferred exact equality did not select canonical slots")
			}
			left, right := program.Fields[pair.Left], program.Fields[pair.Right]
			if left.Relation == right.Relation || left.Name != "c" || right.Name != "c" {
				t.Fatalf("changed original deferred customer equality: %+v, %+v", left, right)
			}
			legacy, err := json.Marshal(program)
			if err != nil || strings.Contains(string(legacy), "joined_equal") {
				t.Fatal("legacy payload changed")
			}
			program.JoinedEqual = []arrowJoinedEqual{pair}
			wire, err := json.Marshal(program)
			if err != nil || !strings.Contains(string(wire), `"joined_equal":[{"left":`) {
				t.Fatal("missing V17 wire pair")
			}
			program.JoinedEqual = nil
			program.PreaggregateCounts = true
			if _, ok := c.nativeEquality(arrowTableJoinProjectionCommand, bound, program); ok {
				t.Fatal("preaggregation must keep original V4")
			}
			program.PreaggregateCounts = false
			program.Fields[pair.Right].Relation = left.Relation
			if _, ok := c.nativeEquality(arrowTableJoinProjectionCommand, bound, program); ok {
				t.Fatal("same-relation equality is outside V17")
			}
		})
	}
}

func TestArrowCheckedThirdJoinExactTuples(t *testing.T) {
	e, plan := deferredTestPlan(t, checkedThirdJoinSources+checkedThirdJoinQuery)
	aggs := plan.aggregateCalls()
	c, ok := bindArrowThirdJoin(plan, wherePlan{residual: plan.sel.Where}, aggs)
	if !ok {
		t.Fatal("expected valid tuple plan")
	}
	descriptors := map[int64]arrowThirdJoinDescriptor{}
	store := intValue(c.descriptorKey.Type, 1)
	store2 := intValue(c.descriptorKey.Type, 2)
	label := stringValue("Shop")
	label.T = c.descriptors[0].Type
	note := nullValue(c.descriptors[1].Type)
	for _, id := range []Value{store, store, store2} {
		if err := addArrowThirdJoinDescriptor(descriptors, c, []Value{id, label, note}); err != nil {
			t.Fatal(err)
		}
	}
	conflict := label
	conflict.S = "Different descriptor"
	if err := addArrowThirdJoinDescriptor(descriptors, c, []Value{store, conflict, note}); err != errArrowFixedBudget {
		t.Fatalf("conflicting key proof accepted: %v", err)
	}
	count := &Func{Name: "COUNT", Star: true}
	typ := plan.meta.types()
	customer := intValue(c.deferredKey[0].Type, 10)
	other := intValue(c.deferredKey[1].Type, 11)
	makeTuple := func(id, left, right Value, weight, sale, ret int64) aggGroup {
		return aggGroup{rep: map[string]Value{
			c.descriptorKey.Name: id, c.deferredKey[0].Name: left, c.deferredKey[1].Name: right,
			"r.rday": intValue(typ["r.rday"], ret), "f.sday": intValue(typ["f.sday"], sale),
		}, results: map[*Func]Value{count: intValue(typeInt64, weight)}}
	}
	outside := makeTuple(store, customer, other, 1, -1, math.MaxInt32)
	raw := []aggGroup{makeTuple(store, customer, customer, 2, 100, 130), makeTuple(store2, customer, customer, 3, 100, 131),
		makeTuple(store, customer, nullValue(c.deferredKey[1].Type), 1, 100, 130), outside}
	env := e.newEnv(t.Context(), typ, nil)
	groups, matched, used := finishArrowThirdJoin(t.Context(), env, c, aggs, count, raw, descriptors)
	if !used || matched != 5 || len(groups) != 1 || groups[0].results[aggs[0]].I != 2 ||
		groups[0].results[aggs[1]].I != 3 || !groups[0].rep[c.descriptors[1].Name].Null {
		t.Fatalf("incorrect exact range results: %v (%d) %v", groups, matched, used)
	}
	outside.rep[c.deferredKey[1].Name] = customer
	if got, _, ok := finishArrowThirdJoin(t.Context(), env, c, aggs, count, raw, descriptors); got != nil || ok {
		t.Fatalf("surviving overflow must fall back: %v %v", got, ok)
	}
}

func TestArrowCheckedThirdJoinLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_CHECKED_THIRD_JOIN_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native multiway joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_third_f:sday,t,item,c,store;public.it_third_r:rday,t,item,c;"+
		"public.it_third_s:k,label,note;public.it_third_conflict:k,label,note;public.it_third_d:yr,k,mon")
	tables := []string{"it_third_f", "it_third_r", "it_third_s", "it_third_conflict", "it_third_d"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_third_f AS SELECT * FROM (VALUES
		(1,1,10,100,1),(2,1,NULL,100,1),(3,1,12,100,2),(4,1,14,100,3),(5,1,15,100,2)) v(t,item,c,sday,store)`)
	h.exec(`CREATE TABLE it_third_r AS SELECT * FROM (VALUES
		(1,1,10,130),(1,1,10,130),(1,1,11,130),(1,1,NULL,130),(2,1,NULL,130),
		(3,1,12,131),(4,1,14,190),(5,1,15,199)) v(t,item,c,rday)`)
	h.exec(`CREATE TABLE it_third_s AS SELECT * FROM (VALUES
		(1,'Shop','A'),(1,'Shop','A'),(2,'Shop','A'),(3,'Other',NULL)) v(k,label,note)`)
	h.exec(`CREATE TABLE it_third_conflict AS SELECT * FROM (VALUES
		(1,'Shop','A'),(1,'Different','A'),(2,'Shop','A'),(3,'Other',NULL)) v(k,label,note)`)
	h.exec(`CREATE TABLE it_third_d AS SELECT * FROM (VALUES
		(100,2000,7),(130,2001,8),(131,2001,8),(190,2001,8),(199,2001,9)) v(k,yr,mon)`)
	t.Setenv(arrowThirdJoinNativeEqualityOption, "0")
	conflict := strings.Replace(checkedThirdJoinQuery, "it_third_s s", "it_third_conflict s", 1)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_CHECKED_THIRD_JOIN_KEY", mode)
		h.expectRows(checkedThirdJoinQuery, "Other|NULL|0|0", "Shop|A|4|1")
		h.expectRows(conflict, "Different|A|2|0", "Other|NULL|0|0", "Shop|A|2|1")
		m := projectedJoinMetrics(t, h, checkedThirdJoinQuery)
		if mode == "1" && (m["managed_third_key_join_plans"] != 1 || m["managed_third_key_join_matched_rows"] != 6) ||
			mode == "0" && m["managed_third_key_join_plans"] != 0 {
			t.Fatalf("mode %s: unexpected native third-key receipt: %v", mode, m)
		}
		if m := projectedJoinMetrics(t, h, conflict); m["managed_third_key_join_plans"] != 0 {
			t.Fatalf("conflicting descriptor must fall back: %v", m)
		}
	}
	if os.Getenv("REDIS_ARROW_CHECKED_THIRD_JOIN_V17_EXTERNAL_TEST") != "1" {
		return
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PREAGGREGATE", "0")
	t.Setenv("REDIS_ARROW_CHECKED_THIRD_JOIN_KEY", "1")
	var tuples int64
	for _, mode := range []string{"0", "1"} {
		t.Setenv(arrowThirdJoinNativeEqualityOption, mode)
		h.expectRows(checkedThirdJoinQuery, "Other|NULL|0|0", "Shop|A|4|1")
		h.expectRows(conflict, "Different|A|2|0", "Other|NULL|0|0", "Shop|A|2|1")
		m := projectedJoinMetrics(t, h, checkedThirdJoinQuery)
		if m["managed_third_key_join_plans"] != 1 || m["managed_third_key_join_matched_rows"] != 6 {
			t.Fatalf("mode %s changed the checked-third shape: %v", mode, m)
		}
		if mode == "0" {
			if m["managed_third_key_native_equality_plans"] != 0 {
				t.Fatal("V17 consumed under OFF")
			}
			tuples = m["managed_third_key_join_tuples"]
		} else if m["managed_third_key_native_equality_plans"] != 1 ||
			m["managed_third_key_join_tuples"] >= tuples {
			t.Fatalf("V17 did not eliminate rejected tuples: %v", m)
		}
	}
}
