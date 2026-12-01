// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"reflect"
	"testing"
)

// inListChain is the OR chain that `x IN (values…)` parses to (compareExpr):
// left-deep, with one x node shared by every equality.
func inListChain(x Expr, values ...Value) Expr {
	var chain Expr
	for _, v := range values {
		eq := &Binary{Op: "=", L: x, R: &Literal{V: v}}
		if chain == nil {
			chain = eq
		} else {
			chain = &Binary{Op: "OR", L: chain, R: eq}
		}
	}
	return chain
}

// TPC-DS Q48 on Software Flex aborted with "concurrent map read and map write"
// in evalInList: every parallel probing worker's snowflake residual evaluator
// used the statement executor's IN-list cache, which the first rows fill. Run
// it with -race. The residual holds a short list, which the cache records as
// evaluated as written (Q48's ca_state IN ('CO','OH','TX')), and one long
// enough for a hash set, whose per-type checks (inList.safe) are cached too.
// The coordinator meanwhile plans a scope and evaluates the short list on the
// statement executor, as a consumer of the streamed rows can: the workers'
// evaluators must neither share its cache nor copy the executor while it is
// written. (It skips the long list, whose hash-set counter is atomic and would
// order the workers' accesses before the coordinator's for the race detector.)
func TestParallelSnowflakeResidualInListsPerWorker(t *testing.T) {
	const workers, chunks, perChunk = 8, 64, 4
	types := map[string]ColType{"f.id": typeInt64, "f.v": typeInt64, "f.__key": typeString, "d.id": typeInt64, "d.v": typeString}
	short := inListChain(&ColumnRef{Name: "d.v"}, stringValue("first"), stringValue("CO"), stringValue("OH"))
	var evens []Value
	for v := int64(0); v < 2*inListMin; v += 2 {
		evens = append(evens, intValue(typeInt64, v))
	}
	long := inListChain(&ColumnRef{Name: "f.v"}, evens...)
	residual := &Binary{Op: "AND", L: short, R: long}
	if !snowflakePurePredicate(residual, types) {
		t.Fatal("fixture residual is not one a snowflake shape admits")
	}
	var want []int64
	for v := int64(0); v < 2*inListMin; v += 2 {
		want = append(want, v)
	}
	for _, owned := range []bool{false, true} {
		ctx := context.Background()
		e := &executor{cache: newExecCache()}
		shape := parallelStarShape()
		shape.snowflake, shape.residual = true, residual
		shape.newEnv = e.residualEnvs(ctx, types, nil)
		scan := func(ctx context.Context, chunk int, consume func([]map[string]Value) error) error {
			page := make([]map[string]Value, perChunk)
			for i := range page {
				page[i] = parallelFact(int64(chunk*perChunk + i))
			}
			return consume(page)
		}
		coordinator := e.newEnv(ctx, types, nil)
		sets := subqueryStats.inLists.Load()
		var got []int64
		src, consumer := parallelStarJoinChunksMode(ctx, shape, workers, chunks, owned, scan, func(rows []map[string]Value) error {
			for _, row := range rows {
				e.pushScope(nil, "")
				e.popScope()
				if ok, err := starResidualPasses(coordinator, short, row); err != nil || !ok || row["d.v"].S != "first" {
					t.Errorf("owned=%v: residual kept %v (%v %v)", owned, row, ok, err)
				}
				got = append(got, row["f.v"].I)
			}
			return nil
		})
		if src != nil || consumer != nil {
			t.Fatalf("owned=%v: %v %v", owned, src, consumer)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("owned=%v: rows %v, want %v", owned, got, want)
		}
		if subqueryStats.inLists.Load() == sets {
			t.Errorf("owned=%v: the long IN list was not answered by its hash set", owned)
		}
		a, b := shape.newEnv(), shape.newEnv()
		if a.exec.cache == b.exec.cache || a.exec.cache == e.cache {
			t.Errorf("owned=%v: residual evaluators share the statement cache", owned)
		}
	}
}
