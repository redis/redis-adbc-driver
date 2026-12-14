// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"reflect"
	"testing"
)

func TestRollupInternedKeysExactEqualityAndBounds(t *testing.T) {
	text := ColType{Kind: KindString, Fixed: true, Length: 12}
	p := newRollupKeyInterner([]ColType{typeInt64, text})
	if p == nil {
		t.Fatal("eligible keys rejected")
	}
	a := []Value{intValue(typeInt64, math.MinInt64), {T: text, S: string([]byte{'a', 0, ':', ' '})}}
	b := []Value{a[0], {T: text, S: string([]byte{'a', 0, ':'})}}
	x, ok := p.key(a)
	if !ok {
		t.Fatal("first key rejected")
	}
	y, ok := p.key(b)
	if !ok || x != y || rowKey(a) != rowKey(b) {
		t.Fatal("CHAR equality changed")
	}
	b[0] = nullValue(typeInt64)
	y, ok = p.key(b)
	if !ok || x == y {
		t.Fatal("NULL aliases integer")
	}
	if x.prefix(1) == y.prefix(1) || x.prefix(0) != (rollupInternKey{}) {
		t.Fatal("bad prefix")
	}
	p.limit = len(p.values[0])
	if _, ok := p.key([]Value{intValue(typeInt64, 1), a[1]}); ok {
		t.Fatal("dictionary cap ignored")
	}
	for _, typ := range []ColType{{Kind: KindDecimal}, {Kind: KindString, Collation: "C"}, {Kind: KindInt64, Alias: "domain"}} {
		if newRollupKeyInterner([]ColType{typ}) != nil {
			t.Fatalf("unsafe type admitted %v", typ)
		}
	}
	if newRollupKeyInterner(make([]ColType, 9)) != nil {
		t.Fatal("wide key admitted")
	}
}

func TestRollupInternedKeysMatchesLegacyAndFallback(t *testing.T) {
	const query = `SELECT a,b,c,GROUPING(a,b,c),SUM(v),AVG(v),COUNT(v),COUNT(*)
 FROM (VALUES ('x',1,7,1.25),('x',1,7,-0.005),('x',NULL,8,NULL),
 ('z',2,7,10.2),(NULL,1,NULL,-1.25),('x',1,9,2.0)) t(a,b,c,v)
 GROUP BY ROLLUP(a,b,c)`
	parsed, err := ParseScript(query)
	if err != nil {
		t.Fatal(err)
	}
	e := &executor{cache: newExecCache()}
	plan, err := e.planSelect(context.Background(), parsed[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	gp := plan.grouping
	wp, err := e.planWhere(context.Background(), gp.base.sel.Where, gp.base.meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, err := e.groupingInput(context.Background(), gp, wp, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDIS_ROLLUP_PREPARED_INPUTS", "0")
	t.Setenv("REDIS_ROLLUP_INTERNED_KEYS", "0")
	want, err := e.reducePrefixRollup(context.Background(), gp, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fallback := range []bool{false, true} {
		t.Setenv("REDIS_ROLLUP_INTERNED_KEYS", "1")
		if fallback {
			// An unexpected physical type forces an exact migration after
			// earlier groups have already accumulated their states.
			for name, value := range input.mem[1] {
				if value.T.Kind.isInteger() {
					if value.T == typeInt32 {
						value.T = typeInt64
					} else {
						value.T = typeInt32
					}
					input.mem[1][name] = value
					break
				}
			}
		}
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		got, err := e.reducePrefixRollup(ctx, gp, input, nil)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("fallback %v changed rows: %v", fallback, err)
		}
		if metrics.rollupInternedRows.Load() == 0 || (metrics.rollupKeyFallbacks.Load() > 0) != fallback {
			t.Fatalf("bad receipts %+v", metrics)
		}
	}
}

func TestNativeRollupPartialsDoNotUseUninitializedInternedKeys(t *testing.T) {
	parsed, err := ParseScript(`SELECT a,b,GROUPING(a,b),SUM(v) FROM
 (VALUES ('east',1,5),('east',2,0),('west',3,8),(NULL,4,-2),(NULL,5,NULL)) t(a,b,v) GROUP BY ROLLUP(a,b)`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e := &executor{cache: newExecCache()}
	plan, err := e.planSelect(ctx, parsed[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	gp := plan.grouping
	wp, err := e.planWhere(ctx, gp.base.sel.Where, gp.base.meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, err := e.groupingInput(ctx, gp, wp, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDIS_ROLLUP_INTERNED_KEYS", "1")
	want, err := e.reducePrefixRollup(ctx, gp, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := e.newEnv(ctx, input.types(), nil)
	var partials []*rollupGroup
	for _, row := range input.mem {
		env.row = row
		keys := make([]Value, len(gp.slots))
		for i, slot := range gp.slots {
			keys[i], err = env.eval(slot.expr)
			if err != nil {
				t.Fatal(err)
			}
		}
		group := newRollupGroup(keys, gp.aggs)
		if err = group.accs[0].addRow(env); err != nil {
			t.Fatal(err)
		}
		partials = append(partials, group) // Native partials have no dictionary IDs.
	}
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_INTERN_NATIVE_ROLLUP_KEYS", mode)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
		got, err := finishPrefixRollup(ctx, gp, env, partials)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("native partial groups collapsed under mode %s: %v", mode, err)
		}
		interned := metrics.rollupNativeInternedGroups.Load()
		if mode == "1" && interned != int64(len(partials)) || mode == "0" && interned != 0 {
			t.Fatalf("unexpected count of native interned groups under mode %s: %d", mode, interned)
		}
	}

	// Invalid physical typing rejects the dictionary pass. IDs assigned to
	// earlier groups, including IDs from a previous run, must be ignored.
	value := &partials[len(partials)-1].keys[1]
	value.T.Alias = "unexpected"
	t.Setenv("REDIS_ARROW_INTERN_NATIVE_ROLLUP_KEYS", "0")
	want, err = finishPrefixRollup(ctx, gp, env, partials)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDIS_ARROW_INTERN_NATIVE_ROLLUP_KEYS", "1")
	metrics := &arrowHashScanMetrics{}
	ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
	got, err := finishPrefixRollup(ctx, gp, env, partials)
	if err != nil || !reflect.DeepEqual(got, want) || metrics.rollupNativeInternedGroups.Load() != 0 {
		t.Fatalf("dictionary refusal changed native partials: %v", err)
	}
}
