// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"slices"
	"strings"
	"testing"
)

func TestFlexUnmanagedExplicitKeyPredicate(t *testing.T) {
	keys := strings.TrimSuffix(strings.Repeat("'app:a',", flexUnmanagedKeyTerms), ",")
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	for _, tt := range []struct {
		name, where string
		keys        []string
		ok          bool
	}{
		{"composed array", "__key = ANY(ARRAY['app:a', NULL]::TEXT[]) OR 'app:b' IS NOT DISTINCT FROM __key", []string{"app:a", "app:b"}, true},
		{"grouped guard", "((__key = 'app:a' OR __key IS NOT DISTINCT FROM NULL) AND n > 0) OR __key = 'other:b'", []string{"app:a"}, true},
		{"nullable array guard", "(__key = ANY(ARRAY['app:a', NULL]) AND 10/n > 0) OR __key = 'app:b'", nil, false},
		{"nullable equality guard", "((__key = 'app:a' OR __key = NULL) AND 10/n > 0) OR __key = 'app:b'", nil, false},
		{"unguarded residual", "(10/n > 0 AND __key = 'app:a') OR __key = 'app:b'", nil, false},
		{"unbounded arm", "__key = 'app:a' OR n > 0", nil, false},
		{"long guard", "(__key = 'app:a'" + strings.Repeat(" AND n > 0", 3*flexUnmanagedBatchRows) + ") OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"padded key", "__key = 'app:a'::CHAR(10) OR __key = 'app:b'", nil, false},
		{"array all", "__key = ALL(ARRAY['app:a'])", []string{"app:a"}, true},
		{"array all with null", "__key = ALL(ARRAY[NULL, 'app:a']::TEXT[])", []string{"app:a"}, true},
		{"array all null only", "__key = ALL(ARRAY[NULL]::TEXT[])", nil, true},
		{"array all empty", "__key = ALL(ARRAY[]::TEXT[])", nil, false},
		{"array all padded", "__key = ALL(ARRAY['app:a'::CHAR(10)])", nil, false},
		{"array all term limit", "__key = ALL(ARRAY[" + keys + ",'app:b'])", nil, false},
		{"concatenated array any", "('id:' || __key || '#') = ANY(ARRAY['id:app:a#', 'bad', 'id:app:b#', NULL]::TEXT[])", []string{"app:a", "app:b"}, true},
		{"concatenated array all", "('id:' || __key) = ALL(ARRAY['id:app:a','id:app:a'])", []string{"app:a"}, true},
		{"concatenated array all has impossible value", "('id:' || __key) = ALL(ARRAY['id:app:a','bad',NULL]::TEXT[])", nil, true},
		{"concatenated array all empty", "('id:' || __key) = ALL(ARRAY[]::TEXT[])", nil, false},
		{"concatenated nullable array guard", "(('id:' || __key) = ANY(ARRAY['bad', NULL]::TEXT[]) AND 10/n > 0) OR __key = 'app:a'", nil, false},
		{"negated array any", "NOT (__key <> ANY(ARRAY['app:a']))", []string{"app:a"}, true},
		{"negated array all", "NOT (__key != ALL(ARRAY['app:a', 'app:b']))", []string{"app:a", "app:b"}, true},
		{"negated array any empty", "NOT (__key <> ANY(ARRAY[]::TEXT[]))", nil, false},
		{"negated equality any", "NOT (__key = ANY(ARRAY['app:a']))", nil, false},
		{"array is false null guard", "((__key <> ALL(ARRAY['app:a', NULL]::TEXT[])) IS FALSE AND 10/n > 0) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"negated nullable array guard", "(NOT (__key <> ALL(ARRAY['app:a', NULL]::TEXT[])) AND 10/n > 0) OR __key = 'app:b'", nil, false},
		{"at limit", "__key = ANY(ARRAY[" + keys + "])", []string{"app:a"}, true},
		{"over combined limit", "__key = ANY(ARRAY[" + keys + "]) OR __key = 'app:b'", nil, false},
		{"unbounded key cast", "__key::VARCHAR::TEXT = 'app:a'", []string{"app:a"}, true},
		{"key text prefix", "('urn:' || __key) = 'urn:app:a'", []string{"app:a"}, true},
		{"key text suffix", "'app:a.json' = (__key || '.json')", []string{"app:a"}, true},
		{"cast and nested key text", "(('[' || ('urn:' || __key::TEXT) || ']')::VARCHAR) IS NOT DISTINCT FROM '[urn:app:a]'", []string{"app:a"}, true},
		{"key text nonmatching prefix", "('urn:' || __key) = 'other:app:a'", nil, true},
		{"key text overlapping affixes", "('ab' || __key || 'bc') = 'abc'", nil, true},
		{"key text nullable equality guard", "(('pre:' || __key) = NULL::TEXT) AND 10/n > 0", nil, false},
		{"key text dynamic affix", "(__key || n::TEXT) = 'app:a1'", nil, false},
		{"key text nullable affix", "(__key || NULL::TEXT) = 'app:a'", nil, false},
		{"key text repeating the key", "(__key || __key) = 'app:aapp:a'", nil, false},
		{"key text padded target", "('urn:' || __key) = 'urn:app:a'::CHAR(24)", nil, false},
		{"key text truncating cast", "(('urn:' || __key)::VARCHAR(8)) = 'urn:app:'", nil, false},
		{"truncating key cast", "__key::VARCHAR(5)::TEXT = 'app:a'", nil, false},
		{"padded key cast", "__key::CHAR(5)::TEXT = 'app:a'", nil, false},
		{"literal like", "__key LIKE 'app:é'", []string{"app:é"}, true},
		{"concatenated literal like", "('id:' || __key || '#') LIKE 'id:app:a!_b#' ESCAPE '!'", []string{"app:a_b"}, true},
		{"concatenated wildcard like", "('id:' || __key) LIKE 'id:app:%'", nil, false},
		{"escaped like", "__key LIKE 'app:a!_!%!!' ESCAPE '!'", []string{"app:a_%!"}, true},
		{"wildcard like", "__key LIKE 'app:%'", nil, false},
		{"folded like", "__key ILIKE 'app:a'", nil, false},
		{"ambiguous rune like", "__key LIKE 'app:�'", nil, false},
		{"dangling escape like", "__key LIKE 'app:!' ESCAPE '!'", nil, false},
		{"invalid escape like", "__key LIKE 'app:a' ESCAPE '!!'", nil, false},
		{"truth guard makes null false", "((__key = 'app:a'::TEXT OR __key = NULL) IS TRUE AND 10/n > 0) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"negated inequality", "NOT (__key <> 'app:a') OR NOT ('app:b' IS DISTINCT FROM __key)", []string{"app:a", "app:b"}, true},
		{"negated equality stays open", "NOT (__key = 'app:a')", nil, false},
		{"scalar is false", "(__key <> 'app:a') IS FALSE", []string{"app:a"}, true},
		{"is not true", "(__key IS DISTINCT FROM 'app:a') IS NOT TRUE", []string{"app:a"}, true},
		{"is not false", "(__key = 'app:a') IS NOT FALSE", []string{"app:a"}, true},
		{"unknown is not false", "(__key IN ('app:a', NULL)) IS NOT FALSE", nil, false},
		{"unknown is not true", "(__key <> NULL::TEXT) IS NOT TRUE", nil, false},
		{"boolean equality", "FALSE = (__key <> 'app:a')", []string{"app:a"}, true},
		{"boolean null-safe equality", "(__key IN ('app:a', NULL)) IS NOT DISTINCT FROM TRUE", []string{"app:a"}, true},
		{"boolean distinct", "TRUE IS DISTINCT FROM (__key <> 'app:a')", []string{"app:a"}, true},
		{"boolean distinct admits unknown", "FALSE IS DISTINCT FROM (__key IN ('app:a', NULL))", nil, false},
		{"double negation", "NOT NOT (__key IN ('app:a', 'app:b'))", []string{"app:a", "app:b"}, true},
		{"negation is false", "(NOT (__key = 'app:a')) IS FALSE", []string{"app:a"}, true},
		{"searched case", "CASE WHEN __key IN ('app:a', NULL) THEN n > 0 WHEN __key = 'app:b' THEN TRUE ELSE FALSE END", []string{"app:a", "app:b"}, true},
		{"simple key case", "CASE __key::TEXT WHEN 'app:a' THEN n > 0 WHEN NULL THEN TRUE ELSE FALSE END", []string{"app:a"}, true},
		{"case null fallback under or", "(CASE WHEN __key = 'app:a' THEN n > 0 END) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"case null fallback under and", "(CASE WHEN __key = 'app:a' THEN TRUE END) AND 10/n > 0", nil, false},
		{"case default admits other keys", "CASE WHEN __key = 'app:a' THEN n > 0 ELSE TRUE END", nil, false},
		{"case unbounded condition", "CASE WHEN 10/n > 0 THEN FALSE WHEN __key = 'app:a' THEN TRUE ELSE FALSE END", nil, false},
		{"case padded comparison", "CASE __key WHEN 'app:a'::CHAR(10) THEN TRUE ELSE FALSE END", nil, false},
		{"coalesce bounded guards", "COALESCE(__key IN ('app:a', NULL), __key = 'app:b', FALSE) AND n > 0", []string{"app:a", "app:b"}, true},
		{"coalesce nullable guard under and", "COALESCE(__key IN ('app:a', NULL), NULL) AND 10/n > 0", nil, false},
		{"coalesce unbounded fallback", "COALESCE(__key IN ('app:a', NULL), n > 0)", nil, false},
		{"coalesce true fallback", "COALESCE(__key IN ('app:a', NULL), TRUE)", nil, false},
		{"singleton between", "__key BETWEEN 'app:a' AND 'app:a'", []string{"app:a"}, true},
		{"singleton symmetric", "__key BETWEEN SYMMETRIC 'app:a' AND 'app:a'", []string{"app:a"}, true},
		{"mirrored bound with key cast", "'app:a' >= __key::TEXT AND 'app:a' <= __key::TEXT", []string{"app:a"}, true},
		{"left nested range guard", "((__key BETWEEN 'app:a' AND 'app:a') AND 10/n > 0) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"right nested range guard", "(__key >= 'app:a' AND (__key <= 'app:a' AND 10/n > 0)) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"intervening residual", "(__key >= 'app:a' AND 10/n > 0 AND __key <= 'app:a') OR __key = 'app:b'", nil, false},
		{"non-singleton between", "__key BETWEEN 'app:a' AND 'app:b'", nil, false},
		{"two lower bounds", "__key >= 'app:a' AND __key >= 'app:a'", nil, false},
		{"exclusive key range", "__key > 'app:a' AND __key <= 'app:a'", nil, false},
		{"null key range", "__key BETWEEN NULL::TEXT AND 'app:a'", nil, false},
		{"padded range", "__key BETWEEN 'app:a'::CHAR(10) AND 'app:a'::CHAR(10)", nil, false},
		{"out-of-scope range", "__key BETWEEN 'other:a' AND 'other:a'", nil, true},
		{"ordered row range", "ROW(__key, n) BETWEEN ROW('app:a', 1) AND ROW('app:a', 2)", []string{"app:a"}, true},
		{"mirrored strict row range", "ROW('app:a', 1) < ROW(__key::TEXT, n) AND ROW('app:a', 3) > ROW(__key::TEXT, n)", []string{"app:a"}, true},
		{"mixed row and key bounds", "__key >= 'app:a' AND ROW(__key, n) <= ROW('app:a', 2)", []string{"app:a"}, true},
		{"row range under or", "(ROW(__key, n) BETWEEN ROW('app:a', 1) AND ROW('app:a', 2) AND 10/n > 0) OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"open row range", "ROW(__key, n) < ROW('app:a', 2)", nil, false},
		{"different row range prefixes", "ROW(__key, n) BETWEEN ROW('app:a', 1) AND ROW('app:b', 2)", nil, false},
		{"ordered row without leading key", "ROW(n, __key) BETWEEN ROW(1, 'app:a') AND ROW(2, 'app:a')", nil, false},
		{"padded row range", "ROW(__key, n) BETWEEN ROW('app:a'::CHAR(10), 1) AND ROW('app:a'::CHAR(10), 2)", nil, false},
		{"unknown row key range", "ROW(__key, n) BETWEEN ROW(NULL::TEXT, 1) AND ROW('app:a', 2)", nil, false},
		{"unguarded row range", "(10/n > 0 AND ROW(__key, n) BETWEEN ROW('app:a', 1) AND ROW('app:a', 2)) OR __key = 'app:b'", nil, false},
		{"literal row IN", "(__key, n) IN (('app:a', 1), ('app:b', NULL))", []string{"app:a", "app:b"}, true},
		{"literal row union", "((__key, n) = ('app:a', 1) AND n > 0) OR ('app:b', 2) = (__key, n)", []string{"app:a", "app:b"}, true},
		{"literal row null-safe equality", "(__key, n) IS NOT DISTINCT FROM ('app:a', NULL) OR (__key, n) IS NOT DISTINCT FROM (NULL, 2)", []string{"app:a"}, true},
		{"nullable literal row key", "(__key, n) IN ((NULL, 1), ('app:a', 1))", nil, false},
		{"padded literal row key", "(__key, n) IN (('app:a'::CHAR(10), 1), ('app:b', 2))", nil, false},
		{"earlier literal row expression", "(10/n, __key) = (10, 'app:a') OR __key = 'app:b'", nil, false},
		{"non-equality literal row comparison", "(__key, n) >= ('app:a', 1)", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := ParseScript("SELECT n FROM app WHERE " + tt.where)
			if err != nil {
				t.Fatal(err)
			}
			env := &evalEnv{ctx: t.Context()}
			got, ok := flexExplicitUnmanagedKeys(meta, env, parsed[0].Stmt.(*SelectStmt).Where)
			if ok != tt.ok || !slices.Equal(got, tt.keys) {
				t.Fatalf("explicit plan = (%v, %t), want (%v, %t)", got, ok, tt.keys, tt.ok)
			}
		})
	}
}

func TestFlexUnmanagedFlattenedSingletonRange(t *testing.T) {
	parsed, err := ParseScript("SELECT n FROM app WHERE __key >= $1 AND (__key <= $2 AND n > 0)")
	if err != nil {
		t.Fatal(err)
	}
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	env := &evalEnv{ctx: t.Context(), params: []Value{stringValue("app:a"), stringValue("app:a")}}
	keys, ok := flexPlanUnmanagedKeys(meta, env, conjuncts(parsed[0].Stmt.(*SelectStmt).Where, nil))
	if !ok || !slices.Equal(keys, []string{"app:a"}) {
		t.Fatalf("explicit plan = (%v, %t), want (app:a, true)", keys, ok)
	}
}

func TestFlexUnmanagedCachedMembershipKeys(t *testing.T) {
	parsed, err := ParseScript("SELECT n FROM app WHERE __key IN (SELECT k FROM wanted)")
	if err != nil {
		t.Fatal(err)
	}
	sq := parsed[0].Stmt.(*SelectStmt).Where.(*Subquery)
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	e := &executor{}
	e.ensureCache()
	env := &evalEnv{ctx: t.Context(), exec: e}
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("an unevaluated subquery supplied keys")
	}
	e.cache.sub[sq] = [][]Value{{stringValue("app:a")}, {stringValue("app:a")},
		{stringValue("other:b")}, {nullValue(typeString)}}
	if keys, ok := flexExplicitUnmanagedKeys(meta, env, sq); !ok || !slices.Equal(keys, []string{"app:a"}) {
		t.Fatalf("explicit plan = (%v, %t), want (app:a, true)", keys, ok)
	}
	sq.Not = true
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("NOT IN supplied a positive key set")
	}
	sq.Not = false
	e.cache.sub[sq] = [][]Value{{intValue(typeInt64, 1)}}
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("a non-string subquery supplied exact keys")
	}
	e.cache.sub[sq] = slices.Repeat([][]Value{{stringValue("app:a")}}, flexUnmanagedBatchRows+1)
	if keys, ok := flexExplicitUnmanagedKeys(meta, env, sq); !ok || !slices.Equal(keys, []string{"app:a"}) {
		t.Fatalf("multi-batch cached subquery returned (%v, %t)", keys, ok)
	}
	e.cache.sub[sq] = slices.Repeat([][]Value{{stringValue("app:a")}}, flexUnmanagedKeyTerms+1)
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("an oversized subquery supplied exact keys")
	}
}

func TestFlexUnmanagedQuantifiedSubqueryKeys(t *testing.T) {
	a, b, null := stringValue("app:a"), stringValue("app:b"), nullValue(typeString)
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	for _, tt := range []struct {
		name, where string
		rows        [][]Value
		keys        []string
		ok          bool
	}{
		{"negated NOT IN", "NOT (__key NOT IN (SELECT k FROM wanted))", [][]Value{{a}, {null}, {b}}, []string{"app:a", "app:b"}, true},
		{"NOT IN is false", "(__key NOT IN (SELECT k FROM wanted)) IS FALSE", [][]Value{{a}, {null}, {b}}, []string{"app:a", "app:b"}, true},
		{"negated inequality ANY", "NOT (__key <> ANY (SELECT k FROM wanted))", [][]Value{{a}, {a}, {null}}, []string{"app:a"}, true},
		{"equality ALL", "__key = ALL (SELECT k FROM wanted)", [][]Value{{a}, {b}}, []string{"app:a"}, true},
		{"equality ALL null only", "__key = ALL (SELECT k FROM wanted)", [][]Value{{null}}, nil, true},
		{"equality ALL empty", "__key = ALL (SELECT k FROM wanted)", nil, nil, false},
		{"equality ALL non-string", "__key = ALL (SELECT k FROM wanted)", [][]Value{{a}, {intValue(typeInt32, 1)}}, nil, false},
		{"negated equality ANY is open", "NOT (__key = ANY (SELECT k FROM wanted))", [][]Value{{a}}, nil, false},
		{"row ALL stays on the ordinary path", "(n, __key) = ALL (SELECT n, k FROM wanted)", [][]Value{{intValue(typeInt32, 1), a}}, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := ParseScript("SELECT n FROM app WHERE " + tt.where)
			if err != nil {
				t.Fatal(err)
			}
			predicate := parsed[0].Stmt.(*SelectStmt).Where
			var sq *Subquery
			walkExpr(predicate, func(expr Expr) {
				if s, ok := expr.(*Subquery); ok {
					sq = s
				}
			})
			if sq == nil {
				t.Fatal("missing subquery in predicate")
			}
			e := &executor{}
			e.ensureCache()
			e.cache.sub[sq] = tt.rows
			env := &evalEnv{ctx: t.Context(), exec: e}
			keys, ok := flexExplicitUnmanagedKeys(meta, env, predicate)
			if ok != tt.ok || !slices.Equal(keys, tt.keys) {
				t.Fatalf("explicit plan = (%v, %t), want (%v, %t)", keys, ok, tt.keys, tt.ok)
			}
		})
	}
}

func TestFlexUnmanagedScalarSubqueryKeys(t *testing.T) {
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	a, b := stringValue("app:a"), stringValue("app:b")
	for _, tt := range []struct {
		name      string
		rows      [][]Value
		keys      []string
		ok        bool
		projected bool
	}{
		{"singleton", [][]Value{{a}}, []string{"app:a"}, true, false},
		{"empty scalar", nil, nil, true, false},
		{"null scalar", [][]Value{{nullValue(typeString)}}, nil, true, false},
		{"duplicate rows still violate scalar cardinality", [][]Value{{a}, {a}}, nil, false, false},
		{"malformed scalar result", [][]Value{{a, b}}, nil, false, false},
		{"selected row column", [][]Value{{intValue(typeInt32, 5), b}}, []string{"app:b"}, true, true},
		{"row cardinality", [][]Value{{intValue(typeInt32, 5), a}, {intValue(typeInt32, 6), b}}, nil, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sq := &Subquery{Kind: SubqueryScalar, plan: &selectPlan{items: []planItem{{typ: typeString}}}}
			var operand Expr = sq
			if tt.projected {
				sq.rowCompare, sq.Width = true, 2
				sq.plan.items = []planItem{{typ: typeInt32}, {typ: typeString}}
				operand = &RowColumn{Sub: sq, Index: 1}
			}
			e := &executor{}
			e.ensureCache()
			e.cache.sub[sq] = tt.rows
			env := &evalEnv{ctx: t.Context(), exec: e}
			predicate := &Binary{Op: "=", L: &ColumnRef{Name: keyField}, R: operand}
			keys, ok := flexExplicitUnmanagedKeys(meta, env, predicate)
			if ok != tt.ok || !slices.Equal(keys, tt.keys) {
				t.Fatalf("explicit plan = (%v, %t), want (%v, %t)", keys, ok, tt.keys, tt.ok)
			}
		})
	}
}

func TestFlexUnmanagedScalarRangeKeys(t *testing.T) {
	a, b := stringValue("app:a"), stringValue("app:b")
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	for _, tt := range []struct {
		name  string
		lower [][]Value
		upper [][]Value
		ok    bool
	}{
		{"same key", [][]Value{{a}}, [][]Value{{a}}, true},
		{"different endpoints", [][]Value{{a}}, [][]Value{{b}}, false},
		{"empty endpoint", [][]Value{{a}}, nil, false},
		{"null endpoint", [][]Value{{nullValue(typeString)}}, [][]Value{{a}}, false},
		{"multiple rows", [][]Value{{a}}, [][]Value{{a}, {a}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan := &selectPlan{items: []planItem{{typ: typeString}}}
			lower := &Subquery{Kind: SubqueryScalar, plan: plan}
			upper := &Subquery{Kind: SubqueryScalar, plan: plan}
			key := &ColumnRef{Name: keyField}
			e := &executor{}
			e.ensureCache()
			e.cache.sub[lower], e.cache.sub[upper] = tt.lower, tt.upper
			env := &evalEnv{ctx: t.Context(), exec: e}
			parts := []Expr{&Binary{Op: ">=", L: key, R: lower}, &Binary{Op: "<=", L: key, R: upper}}
			keys, ok := flexPlanUnmanagedKeys(meta, env, parts)
			if ok != tt.ok || ok && !slices.Equal(keys, []string{"app:a"}) {
				t.Fatalf("range proof = (%v, %t), want eligible %t", keys, ok, tt.ok)
			}
		})
	}
}

func TestFlexUnmanagedCachedRowMembershipKeys(t *testing.T) {
	parsed, err := ParseScript("SELECT n FROM app WHERE (n, __key::TEXT) IN (SELECT expected, k FROM wanted)")
	if err != nil {
		t.Fatal(err)
	}
	sq := parsed[0].Stmt.(*SelectStmt).Where.(*Subquery)
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	e := &executor{}
	e.ensureCache()
	env := &evalEnv{ctx: t.Context(), exec: e}
	rows := [][]Value{{intValue(typeInt32, 1), stringValue("app:a")}, {nullValue(typeInt32), stringValue("app:b")}, {intValue(typeInt32, 1), stringValue("other:c")}}
	e.cache.sub[sq] = rows
	if keys, ok := flexExplicitUnmanagedKeys(meta, env, sq); !ok || !slices.Equal(keys, []string{"app:a", "app:b"}) {
		t.Fatalf("row membership plan = (%v, %t), want (app:a, app:b, true)", keys, ok)
	}
	e.cache.sub[sq] = append(rows, []Value{intValue(typeInt32, 2), nullValue(typeString)})
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("row membership with a NULL key supplied exact keys")
	}
	e.cache.sub[sq] = rows
	sq.X.(*RowExpr).Items[0] = &Func{Name: "NEXTVAL", Args: []Expr{&Literal{V: stringValue("seq")}}}
	if _, ok := flexExplicitUnmanagedKeys(meta, env, sq); ok {
		t.Fatal("row membership with a computed left item supplied exact keys")
	}
}

func TestFlexUnmanagedUncachedKeyBodyBudget(t *testing.T) {
	col := &ColumnRef{Name: "k"}
	body := &selectPlan{
		sel:   &SelectStmt{Where: &IsNull{X: col, Not: true}},
		meta:  &tableMeta{isMem: true, mem: make([]map[string]Value, flexUnmanagedKeyTerms/2)},
		items: []planItem{{expr: col, typ: typeString}},
	}
	var keys flexUnmanagedKeySet
	if !keys.allowSubquery(t.Context(), body, 0) || !keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("small read-only projections should fit the combined budget")
	}
	if keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("a further body would exceed the combined probe budget")
	}
	keys = flexUnmanagedKeySet{}
	body.sel.LimitExpr = &Func{Name: "NEXTVAL", Args: []Expr{&Literal{V: stringValue("seq")}}}
	if keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("a sequence read in LIMIT cannot be evaluated to discover keys")
	}
	body.sel.OffsetExpr, body.sel.LimitExpr = body.sel.LimitExpr, nil
	if keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("a sequence read in OFFSET cannot be evaluated to discover keys")
	}
	body.sel.OffsetExpr = nil
	body.sel.Where = &Binary{Op: "=", L: col, R: &Literal{V: stringValue("app:a")}}
	if !keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("read-only equality on a local column should fit the probe budget")
	}
	keys = flexUnmanagedKeySet{}
	body.items[0].expr = &Cast{X: &Func{Name: "NEXTVAL", Args: []Expr{&Literal{V: stringValue("seq")}}}, T: typeString}
	if keys.allowSubquery(t.Context(), body, 0) {
		t.Fatal("a sequence read cannot be evaluated to discover a candidate set")
	}
}
