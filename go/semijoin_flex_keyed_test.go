// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"math/rand"
	"testing"
)

// A Flex keyed build's workers each group the rows they read; their builders
// are merged (semiBuilder.merge). The merge must answer every outer value as
// one builder that read all the rows: the same keys for EXISTS, kept residual
// entries that decide like all of a group's rows, and IN groups that give the
// same three-valued result.
func TestSemiBuilderMergeLikeOneBuild(t *testing.T) {
	vals := []Value{intValue(typeInt64, -1), intValue(typeInt64, 0), intValue(typeInt64, 2), intValue(typeInt64, 5), nullValue(typeInt64)}
	type shape struct {
		name  string
		kind  SubqueryKind
		resid []semiResidual
	}
	shapes := []shape{
		{"exists", SubqueryExists, nil},
		{"exists <>", SubqueryExists, []semiResidual{{op: "<>", col: 1, typ: typeInt64, innerLeft: true}}},
		{"exists <", SubqueryExists, []semiResidual{{op: "<", col: 1, typ: typeInt64, innerLeft: true}}},
		{"exists >=", SubqueryExists, []semiResidual{{op: ">=", col: 1, typ: typeInt64, innerLeft: false}}},
		{"exists <> and >", SubqueryExists, []semiResidual{{op: "<>", col: 1, typ: typeInt64, innerLeft: true}, {op: ">", col: 2, typ: typeInt64, innerLeft: true}}},
		{"in", SubqueryIn, nil},
	}
	rng := rand.New(rand.NewSource(21))
	e := &executor{}
	for _, sh := range shapes {
		sq := &Subquery{Kind: sh.kind, semi: &semiJoin{outer: []outerRef{{name: "k"}}, types: []ColType{typeInt64}, resid: sh.resid}}
		width := 1 + max(len(sh.resid), 1)
		for trial := 0; trial < 100; trial++ {
			whole := newSemiBuilder(e, sq, &semiResult{})
			parts := []*semiBuilder{newSemiBuilder(e, sq, &semiResult{}), newSemiBuilder(e, sq, &semiResult{}), newSemiBuilder(e, sq, &semiResult{})}
			for n := rng.Intn(40); n > 0; n-- {
				row := []Value{intValue(typeInt64, int64(rng.Intn(6)))}
				if rng.Intn(9) == 0 {
					row[0] = nullValue(typeInt64)
				}
				for len(row) < width {
					row = append(row, vals[rng.Intn(len(vals))])
				}
				// Each builder keeps the row it is given (add does not copy).
				if err := whole.add(append([]Value(nil), row...)); err != nil {
					t.Fatalf("%s: add: %v", sh.name, err)
				}
				if err := parts[rng.Intn(len(parts))].add(append([]Value(nil), row...)); err != nil {
					t.Fatalf("%s: add: %v", sh.name, err)
				}
			}
			merged := parts[0]
			for _, p := range parts[1:] {
				if err := merged.merge(p); err != nil {
					t.Fatalf("%s: merge: %v", sh.name, err)
				}
			}
			if merged.rows != whole.rows || len(merged.groups) != len(whole.groups) || len(merged.distinct[0]) != len(whole.distinct[0]) {
				t.Fatalf("%s: merged %d rows, %d groups, %d distinct; one build %d, %d, %d", sh.name,
					merged.rows, len(merged.groups), len(merged.distinct[0]), whole.rows, len(whole.groups), len(whole.distinct[0]))
			}
			for key, wg := range whole.groups {
				mg, ok := merged.groups[key]
				if !ok {
					t.Fatalf("%s: merged groups lack key %q", sh.name, key)
				}
				switch {
				case len(sh.resid) > 0:
					var outers [][]Value
					var gen func(prefix []Value)
					gen = func(prefix []Value) {
						if len(prefix) == len(sh.resid) {
							outers = append(outers, append([]Value(nil), prefix...))
							return
						}
						for _, v := range vals {
							gen(append(prefix, v))
						}
					}
					gen(nil)
					exists := func(g *inSet, outer []Value) bool {
						found := false
						for _, r := range g.rows {
							hold, ok := sq.semi.residualsHold(r, outer, utcZone)
							if !ok {
								t.Fatalf("%s: comparison failed", sh.name)
							}
							found = found || hold
						}
						return found
					}
					for _, outer := range outers {
						if got, want := exists(mg, outer), exists(wg, outer); got != want {
							t.Fatalf("%s: key %q outer %v: merged %v (%v), one build %v (%v)", sh.name, key, outer, got, mg.rows, want, wg.rows)
						}
					}
				case sh.kind == SubqueryIn:
					for _, x := range vals {
						for _, not := range []bool{false, true} {
							if got, want := mg.eval(x, not), wg.eval(x, not); fmt.Sprint(got) != fmt.Sprint(want) {
								t.Fatalf("%s: key %q, %v (not %v): merged %v, one build %v", sh.name, key, x, not, got, want)
							}
						}
					}
				}
			}
		}
	}
}

// A keyed build reads its keys in batches of flexUnionBatchTerms point
// terms: 256, the batch its costs were measured with, not the smaller
// batches a complete candidate read of a range union may use
// (flexUnionMinBatchTerms, flexUnionBatchSize).
func TestFlexKeyedChunkKeysIsTheMeasuredBatch(t *testing.T) {
	if flexKeyedChunkKeys != 256 || flexUnionBatchTerms != 256 {
		t.Fatalf("keyed builds read %d keys per batch and range unions at most %d per batch, want 256", flexKeyedChunkKeys, flexUnionBatchTerms)
	}
}
