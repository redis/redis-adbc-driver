// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestJoinedExistsBuildBitmapEncoding(t *testing.T) {
	mask, ok := buildArrowBitmap(map[int64]struct{}{-3: {}, -2: {}, 4: {}, 5: {}})
	if !ok || mask.Base != -3 || !reflect.DeepEqual(mask.Bits, []byte{0x83, 1}) {
		t.Fatalf("unexpected low-bit-first signed bitmap %+v", mask)
	}
	mask.Field = 3
	raw, err := json.Marshal(mask)
	if err != nil || string(raw) != `{"field":3,"base":-3,"bits":"gwE="}` {
		t.Fatalf("unexpected standard padded JSON %s, err=%v", raw, err)
	}
	if got, ok := buildArrowBitmap(map[int64]struct{}{math.MaxInt64 - 16383: {}, math.MaxInt64: {}}); !ok ||
		len(got.Bits) != 2048 || got.Bits[len(got.Bits)-1] != 0x80 {
		t.Fatalf("refused maximum signed bitmap %v", ok)
	}
	for _, keys := range []map[int64]struct{}{nil,
		{math.MinInt64: {}, math.MaxInt64: {}}, {-1: {}, 16383: {}},
	} {
		if _, ok := buildArrowBitmap(keys); ok {
			t.Fatalf("admitted unbounded or empty keys %v", keys)
		}
	}
}

func TestJoinedExistsBuildBitmapFormula(t *testing.T) {
	newLeaf := func() *Subquery {
		return &Subquery{Kind: SubqueryExists, correlated: true,
			semi: &semiJoin{joined: true, outer: []outerRef{{name: "c.key"}}, types: []ColType{typeInt64}}}
	}
	store, web, catalog := newLeaf(), newLeaf(), newLeaf()
	edges := []Expr{
		&Binary{Op: "=", L: &ColumnRef{Name: "cd.k"}, R: &ColumnRef{Name: "c.cd"}},
		&Binary{Op: "=", L: &ColumnRef{Name: "a.k"}, R: &ColumnRef{Name: "c.a"}},
	}
	expr := func(union Expr) Expr { return andAll([]Expr{edges[0], edges[1], store, union}) }
	union := &Binary{Op: "OR", L: web, R: catalog}
	got, remaining, ok := joinedExistsBitmapTerms(expr(union))
	if !ok || got != [3]*Subquery{store, web, catalog} || !reflect.DeepEqual(remaining, edges) {
		t.Fatalf("lost complete positive Boolean expression")
	}
	for _, invalid := range []Expr{
		&Binary{Op: "AND", L: web, R: catalog},
		&Binary{Op: "OR", L: web, R: store},
		&Binary{Op: "OR", L: web, R: &Unary{Op: "NOT", X: catalog}},
	} {
		if _, _, ok := joinedExistsBitmapTerms(expr(invalid)); ok {
			t.Fatalf("accepted non-equivalent Boolean expression %T", invalid)
		}
	}
}

func TestJoinedExistsBuildBitmapBuildSlot(t *testing.T) {
	makeCandidate := func() *joinedExistsBuildBitmap {
		return &joinedExistsBuildBitmap{
			order: [3]int{2, 0, 1}, key: columnMeta{Name: "c.key", Type: typeInt64}, field: "customer_key",
			bitmap: arrowBuildBitmap{Base: -5, Bits: []byte{1}},
		}
	}
	choice := arrowMultiJoinChoice{order: []int{2, 0, 1}}
	zero := int32(0)
	program := arrowTableJoinProgram{
		Dimensions: []arrowMultiJoinDimension{{}, {}},
		Fields:     []arrowTableJoinField{{Name: "demographic_key"}, {Name: "customer_demo", Relation: 1}},
		Aggregate:  arrowFixedPlan{Scales: []*int32{&zero, &zero}},
	}
	bound := arrowFixedBinding{fields: []string{"cd.k", "c.demo"}, spec: arrowFixedPlan{Scales: []*int32{&zero, &zero}}}
	if !applyJoinedExistsBuildBitmap(&bound, &program, makeCandidate(), choice) ||
		program.IntegerBitmap.Field != 2 || program.Fields[2] != (arrowTableJoinField{Name: "customer_key", Relation: 1}) ||
		len(program.Aggregate.Scales) != 3 || *program.Aggregate.Scales[2] != 0 {
		t.Fatalf("bitmap slot not bound to exact first physical build field")
	}
	program.Dimensions[1].Left = true
	if applyJoinedExistsBuildBitmap(&bound, &program, makeCandidate(), choice) {
		t.Fatalf("accepted a nullable dimension")
	}
	program.Dimensions[1].Left = false
	program.Fields[2].Relation = 2
	if applyJoinedExistsBuildBitmap(&bound, &program, makeCandidate(), choice) {
		t.Fatalf("accepted bitmap on a different build relation")
	}
}

func TestJoinedExistsBuildBitmapBoundShape(t *testing.T) {
	makeItem := func(name string, integers, texts []string) *joinItem {
		meta := &tableMeta{Name: name, SnapshotArrow: &arrowSegmentProjection{
			Scales: make(map[string]int32), Strings: make(map[string]bool),
		}}
		for _, field := range integers {
			meta.Columns = append(meta.Columns, columnMeta{Name: field, Type: typeInt64})
			meta.SnapshotArrow.Scales[field] = 0
		}
		for _, field := range texts {
			meta.Columns = append(meta.Columns, columnMeta{Name: field, Type: typeString})
			meta.SnapshotArrow.Strings[field] = true
		}
		return &joinItem{base: meta, alias: name, prefix: name + "."}
	}
	customer := makeItem("c", []string{"key", "demo", "address"}, nil)
	address := makeItem("a", []string{"key"}, []string{"state"})
	demo := makeItem("d", []string{"key", "deps", "employed", "college"}, []string{"gender", "status"})
	jp := &joinPlan{items: []*joinItem{customer, address, demo}}
	for _, item := range jp.items {
		rows := int64(32)
		item.base.SnapshotRows = &rows
	}
	meta := &tableMeta{join: jp}
	for _, item := range jp.items {
		for _, col := range item.view().Columns {
			meta.Columns = append(meta.Columns, columnMeta{Name: col.Name, Type: col.Type})
		}
	}
	leaf := func() *Subquery {
		return &Subquery{Kind: SubqueryExists, correlated: true,
			semi: &semiJoin{joined: true, outer: []outerRef{{name: "c.key"}}, types: []ColType{typeInt64}}}
	}
	store, web, catalog := leaf(), leaf(), leaf()
	ref := func(name string) *ColumnRef { return &ColumnRef{Name: name} }
	where := andAll([]Expr{
		&Binary{Op: "=", L: ref("c.demo"), R: ref("d.key")},
		&Binary{Op: "=", L: ref("c.address"), R: ref("a.key")},
		store, &Binary{Op: "OR", L: web, R: catalog},
	})
	groupBy := []Expr{ref("a.state"), ref("d.gender"), ref("d.status"), ref("d.deps"), ref("d.employed"), ref("d.college")}
	plan := &selectPlan{meta: meta, sel: &SelectStmt{Where: where, GroupBy: groupBy}}
	aggs := []*Func{{Name: "COUNT", Star: true}, {Name: "MIN", Args: []Expr{ref("d.deps")}},
		{Name: "MAX", Args: []Expr{ref("d.employed")}}, {Name: "AVG", Args: []Expr{ref("d.college")}}}
	candidate, _, ok := bindJoinedExistsBuildBitmap(plan, aggs, false)
	if !ok || candidate.order != [3]int{2, 0, 1} || candidate.key.Name != "c.key" || candidate.field != "key" ||
		containsSubquery(candidate.native.sel.Where) || !containsSubquery(plan.sel.Where) {
		t.Fatal("failed to build a private exact order with original fallback intact")
	}
	bind := func(order []int) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
		return bindArrowMultiJoinWithOrder(candidate.native, wherePlan{residual: candidate.native.sel.Where},
			aggs, &evalEnv{}, true, true, false, false, false, false, false, false, false, order)
	}
	bound, program, choice, ok := bind(candidate.order[:])
	candidate.bitmap = arrowBuildBitmap{Base: -1, Bits: []byte{1}}
	if !ok || len(bound.groups) != 6 || !applyJoinedExistsBuildBitmap(&bound, &program, candidate, choice) {
		t.Fatalf("failed V4 binding for demographic probe, customer build, address build: order=%v", choice.order)
	}
	if _, _, _, ok := bind([]int{2, 1, 0}); ok {
		t.Fatal("bound address before the customer edge was available")
	}
	if !containsSubquery(plan.sel.Where) || len(plan.sel.GroupBy) != 6 {
		t.Fatal("native route changed the ordinary fallback")
	}
	delete(demo.base.SnapshotArrow.Scales, "college")
	if _, _, ok := bindJoinedExistsBuildBitmap(plan, aggs, false); ok {
		t.Fatal("accepted a missing projected measure")
	}
	demo.base.SnapshotArrow.Scales["college"] = 0
	web.semi.outer[0].name = "c.address"
	if _, _, ok := bindJoinedExistsBuildBitmap(plan, aggs, false); ok {
		t.Fatal("accepted a leaf with a different correlation key")
	}
}

func TestJoinedExistsBuildBitmapConsumesBoundDependency(t *testing.T) {
	const from = `
		FROM c, a, d
		WHERE c.a = a.k AND c.d = d.k
		  AND EXISTS (SELECT * FROM s, date_dim dt WHERE s.ck = c.k AND s.dt = dt.k)
		  AND (EXISTS (SELECT * FROM w, date_dim dt WHERE w.ck = c.k AND w.dt = dt.k)
		    OR EXISTS (SELECT * FROM x, date_dim dt WHERE x.ck = c.k AND x.dt = dt.k))
		GROUP BY a.state, d.gender, d.status, d.deps, d.employed, d.college`
	const sources = `
		WITH c(k,a,d) AS (VALUES (1,1,1)),
		     a(k,state) AS (VALUES (1,'AA')),
		     d(k,gender,status,deps,employed,college) AS (VALUES (1,'F','M',1,1,1)),
		     s(ck,dt) AS (VALUES (1,1)), w(ck,dt) AS (VALUES (1,1)),
		     x(ck,dt) AS (VALUES (1,1)), date_dim(k) AS (VALUES (1)) `
	for _, tc := range []struct {
		selectList, order string
		unrelatedNeed     bool
		want              bool
	}{
		{"a.state, COUNT(*)", " ORDER BY a.state", false, true},
		{"a.state, COUNT(*), (SELECT a.state)", " ORDER BY a.state", true, false},
		{"a.state, COUNT(*)", " ORDER BY (SELECT 1)", false, false},
	} {
		// Use the ordinary SQL binder to establish which outer values survive
		// into the grouping plan. The binder-only test does not create or claim
		// access to any Redis table or projection.
		_, plan := deferredTestPlan(t, sources+"SELECT "+tc.selectList+from+tc.order)
		where := plan.sel.Where
		leaves, terms, ok := joinedExistsBitmapTerms(where)
		if !ok {
			t.Fatal("ordinary binder did not produce the three joined EXISTS")
		}
		key := leaves[0].semi.outer[0].name
		extra := plan.extraNeed
		if key != "c.k" || !extra[key] || extra["a.state"] != tc.unrelatedNeed {
			t.Fatalf("unexpected real binding dependencies %v for %s", extra, tc.selectList)
		}
		groups := make(map[string]bool, len(plan.sel.GroupBy))
		for _, expr := range plan.sel.GroupBy {
			ref, ok := expr.(*ColumnRef)
			if !ok {
				t.Fatal("test expected direct grouping columns")
			}
			groups[ref.Name] = true
		}
		native := joinedExistsBitmapNativePlan(plan, key, terms, groups, plan.aggregateCalls())
		if (native != nil) != tc.want {
			t.Fatalf("private plan admitted=%t, want %t for %s%s", native != nil, tc.want, tc.selectList, tc.order)
		}
		if native != nil && (len(native.extraNeed) != 0 || containsSubquery(native.sel.Where)) {
			t.Fatal("consumed dependency or EXISTS leaked to the private native plan")
		}
		if plan.sel.Where != where || !plan.extraNeed[key] || plan.extraNeed["a.state"] != tc.unrelatedNeed {
			t.Fatal("modified original SQL plan or dependencies")
		}
	}
}

func TestJoinedExistsBuildBitmapCountShapes(t *testing.T) {
	const sources = `
		WITH c(k,a,d) AS (VALUES (1,1,1)),
		     a(k,state) AS (VALUES (1,'AA')),
		     d(k,gender,status,education,credit,purchase,deps,employed,college) AS (VALUES (1,'F','M','college','low',1,1,1,1)),
		     s(ck,dt) AS (VALUES (1,1)), w(ck,dt) AS (VALUES (1,1)),
		     x(ck,dt) AS (VALUES (1,1)), date_dim(k) AS (VALUES (1))
		SELECT d.gender, COUNT(*) FROM c, a, d
		WHERE c.a = a.k AND c.d = d.k
		  AND EXISTS (SELECT * FROM s, date_dim dt WHERE s.ck = c.k AND s.dt = dt.k)
		  AND `
	const web = "EXISTS (SELECT * FROM w, date_dim dt WHERE w.ck = c.k AND w.dt = dt.k)"
	const catalog = "EXISTS (SELECT * FROM x, date_dim dt WHERE x.ck = c.k AND x.dt = dt.k)"
	const groups = " GROUP BY d.gender, d.status, d.education, d.credit, d.purchase"
	const dependents = ", d.deps, d.employed, d.college"
	const fiveValues = " IN ('AA','BB','CC','DD','EE')"
	const threeValues = " IN ('AA','BB','CC')"
	for _, tc := range []struct {
		name, tail    string
		exclude, want bool
	}{
		{"matching alternatives", "(" + web + " OR " + catalog + ") AND a.state" + fiveValues + groups + dependents, false, true},
		{"exclude alternatives", "(NOT " + web + " AND NOT " + catalog + ") AND a.state" + threeValues + groups, true, true},
		{"exclude disjunction", "(NOT " + web + " OR NOT " + catalog + ") AND a.state" + threeValues + groups, true, false},
		{"only one negation", "(NOT " + web + " AND " + catalog + ") AND a.state" + threeValues + groups, true, false},
		{"different owner", "(" + web + " OR " + catalog + ") AND d.status" + fiveValues + groups + dependents, false, false},
		{"null list value", "(" + web + " OR " + catalog + ") AND a.state IN ('AA','BB','CC','DD',NULL)" + groups + dependents, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, sources+tc.tail)
			where := plan.sel.Where
			if !plan.extraNeed["c.k"] {
				t.Fatal("ordinary binder did not retain the correlation key")
			}
			// Feed typed projection metadata to the private shape binder only.
			// Its production caller still requires real published tables and leases.
			for _, item := range plan.meta.join.items {
				item.base.SnapshotArrow = &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{}}
				rows := int64(32)
				item.base.SnapshotRows = &rows
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						item.base.SnapshotArrow.Strings[col.field()] = true
					} else {
						item.base.SnapshotArrow.Scales[col.field()] = 0
					}
				}
			}
			aggs := plan.aggregateCalls()
			if _, _, ok := bindJoinedExistsBuildBitmap(plan, aggs, false); ok {
				t.Fatal("COUNT shape passed while its gate was off")
			}
			candidate, _, ok := bindJoinedExistsBuildBitmap(plan, aggs, true)
			if ok != tc.want {
				t.Fatalf("COUNT shape admitted=%t, want %t", ok, tc.want)
			}
			if ok {
				bound, program, choice, used := bindArrowMultiJoinWithOrder(candidate.native,
					wherePlan{residual: candidate.native.sel.Where}, aggs, &evalEnv{},
					true, true, false, false, false, false, false, false, false, candidate.order[:])
				candidate.bitmap = arrowBuildBitmap{Base: 1, Bits: []byte{1}}
				if candidate.excludeAlternatives != tc.exclude || candidate.order != [3]int{2, 0, 1} ||
					!used || len(bound.groups) != len(plan.sel.GroupBy) || len(program.TextFilters) != 1 ||
					program.TextFilters[0].Op != "in" ||
					program.Fields[program.TextFilters[0].Field].Relation != 2 ||
					!applyJoinedExistsBuildBitmap(&bound, &program, candidate, choice) {
					t.Fatal("native COUNT binding lost the exact address filter or selected a wrong build")
				}
				if _, _, ok := bindJoinedExistsBuildBitmap(plan, []*Func{{Name: "AVG", Args: []Expr{plan.sel.GroupBy[4]}}}, true); ok {
					t.Fatal("accepted an additional non-COUNT reduction")
				}
			}
			if plan.sel.Where != where || !containsSubquery(plan.sel.Where) || !plan.extraNeed["c.k"] {
				t.Fatal("changed ordinary WHERE or bound correlation")
			}
		})
	}
}

func TestJoinedExistsBuildBitmapWitnessSets(t *testing.T) {
	sets := [3]map[int64]struct{}{
		{1: {}, 2: {}, 3: {}, 4: {}},
		{2: {}, 3: {}, 5: {}},
		{2: {}, 4: {}, 6: {}},
	}
	if keys := selectJoinedExistsBitmapKeys(sets, false); !reflect.DeepEqual(keys, map[int64]struct{}{2: {}, 3: {}, 4: {}}) {
		t.Fatalf("incorrect positive combination: %v", keys)
	}
	if keys := selectJoinedExistsBitmapKeys(sets, true); !reflect.DeepEqual(keys, map[int64]struct{}{1: {}}) {
		t.Fatalf("incorrect negative combination: %v", keys)
	}
	sets[0] = map[int64]struct{}{}
	if _, ok := buildArrowBitmap(selectJoinedExistsBitmapKeys(sets, true)); ok {
		t.Fatal("empty positive witness admitted a negative-only plan")
	}

	pin, stale := &snapshotPin{}, &snapshotPin{}
	scope := &snapshotScope{pin: pin}
	state := &semiResult{built: true, joinedKeys: map[int64]struct{}{}, joinedKeysScope: scope, joinedKeysPin: pin}
	if exactJoinedExistsBitmapSet(state, scope, pin) == nil ||
		exactJoinedExistsBitmapSet(state, &snapshotScope{pin: pin}, pin) != nil ||
		exactJoinedExistsBitmapSet(state, scope, stale) != nil {
		t.Fatal("expected a complete same-statement witness, even when empty")
	}
	state.built = false
	if exactJoinedExistsBitmapSet(state, scope, pin) != nil {
		t.Fatal("accepted unfinished witness")
	}
	state.built, state.failed = true, true
	if exactJoinedExistsBitmapSet(state, scope, pin) != nil {
		t.Fatal("accepted failed witness")
	}
	state.failed = false
	state.joinedKeys = nil
	if exactJoinedExistsBitmapSet(state, scope, pin) != nil {
		t.Fatal("accepted unavailable witness")
	}
}

func TestJoinedExistsNativeFirstFallbackAndCache(t *testing.T) {
	t.Setenv(joinedExistsNativeFirstOption, "1")
	ctx := context.Background()
	pin := &snapshotPin{}
	scope := &snapshotScope{pin: pin}
	e := &executor{cache: newExecCache()}
	leaf := &Subquery{Kind: SubqueryExists, semi: &semiJoin{
		plan: &selectPlan{meta: &tableMeta{isMem: true}},
	}}

	// A non-projected body must still make the ordinary eager decision.
	r := e.joinedExistsBitmapWitness(ctx, leaf, scope, pin)
	if !r.eager || r.built || r.projectedAttempted || e.cache.semi[leaf] != r {
		t.Fatalf("ordinary witness fallback changed: %+v", r)
	}

	// Existing complete states remain authoritative if the ordinary executor
	// populated the cache or an earlier native branch already built the leaf.
	r.built, r.joinedKeys = true, map[int64]struct{}{7: {}}
	r.joinedKeysScope, r.joinedKeysPin = scope, pin
	got := e.joinedExistsBitmapWitness(ctx, leaf, scope, pin)
	if got != r || !reflect.DeepEqual(exactJoinedExistsBitmapSet(got, scope, pin), r.joinedKeys) {
		t.Fatalf("existing witness was replaced: %+v versus %+v", got, r)
	}
}
