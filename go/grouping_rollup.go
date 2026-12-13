// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"slices"
)

func (gp *groupingPlan) canReducePrefixRollup(types map[string]ColType, paramTypes []ColType) bool {
	if len(gp.slots) < 2 || len(gp.sets) != len(gp.slots)+1 || len(gp.aggs) == 0 {
		return false
	}
	for i, set := range gp.sets {
		if len(set) != len(gp.slots)-i {
			return false
		}
		for j, slot := range set {
			if slot != j {
				return false
			}
		}
	}
	for _, slot := range gp.slots {
		if col, ok := slot.expr.(*ColumnRef); !ok || col.Outer != 0 || col.whole != nil || col.outerAgg != nil || col.item != "" {
			return false
		}
	}
	for _, a := range gp.aggs {
		f := a.fn
		if f.Filter != nil || f.Distinct || len(f.OrderBy) != 0 {
			return false
		}
		if f.Name == "COUNT" && f.Star {
			continue
		}
		if len(f.Args) != 1 || !rowLocalExpr(f.Args[0]) {
			return false
		}
		switch f.Name {
		case "COUNT":
		case "SUM", "AVG":
			t, err := inferType(f.Args[0], types, paramTypes)
			if err != nil || !(t.Kind.isInteger() || t.Kind == KindDecimal) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type rollupGroup struct {
	interned rollupInternKey
	keys     []Value
	accs     []accumulator
}

func newRollupGroup(keys []Value, aggs []groupingAgg) *rollupGroup {
	g := &rollupGroup{keys: slices.Clone(keys), accs: make([]accumulator, len(aggs))}
	for i, a := range aggs {
		g.accs[i] = *newAccumulator(a.fn)
	}
	return g
}

func (e *executor) reducePrefixRollup(ctx context.Context, gp *groupingPlan, input *tableMeta, params []Value) ([]map[string]Value, error) {
	env := e.newEnv(ctx, input.types(), params)
	refs := make([]*ColumnRef, len(gp.slots))
	for i, s := range gp.slots {
		refs[i] = s.expr.(*ColumnRef)
	}
	types := make([]ColType, len(refs))
	for i, ref := range refs {
		types[i] = input.types()[ref.Name]
	}
	var interner *rollupKeyInterner
	if e.retained == nil {
		interner = newRollupKeyInterner(types)
	}
	byInterned := map[rollupInternKey]*rollupGroup{}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	var prepared []*rollupPreparedInput
	if e.retained == nil && arrowReadOptimizationEnabled("REDIS_ROLLUP_PREPARED_INPUTS") {
		prepared = compileRollupInputs(gp.aggs, input.types())
	}
	keys := make([]Value, len(refs))
	var groups []*rollupGroup
	byKey := map[string]*rollupGroup{}
	for _, row := range input.mem {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		env.row = row
		for i, ref := range refs {
			v, err := env.eval(ref)
			if err != nil {
				return nil, invalidArg(err)
			}
			keys[i] = v
		}
		var g *rollupGroup
		if interner != nil {
			key, ok := interner.key(keys)
			if ok {
				g = byInterned[key]
				if g == nil {
					g = newRollupGroup(keys, gp.aggs)
					g.interned = key
					byInterned[key] = g
					groups = append(groups, g)
				}
				if metrics != nil {
					metrics.rollupInternedRows.Add(1)
				}
			} else {
				// Preserve states and first representatives; do not replay inputs.
				for _, existing := range groups {
					byKey[rowKey(existing.keys)] = existing
				}
				interner, byInterned = nil, nil
				if metrics != nil {
					metrics.rollupKeyFallbacks.Add(1)
				}
			}
		}
		if interner == nil {
			key := rowKey(keys)
			g = byKey[key]
			if g == nil {
				g = newRollupGroup(keys, gp.aggs)
				byKey[key] = g
				groups = append(groups, g)
			}
		}
		for i := range g.accs {
			if i < len(prepared) && prepared[i] != nil {
				v, err := prepared[i].value(env)
				if err != nil {
					return nil, invalidArg(err)
				}
				g.accs[i].add(v)
				if metrics != nil {
					metrics.rollupPreparedInputRows.Add(1)
				}
			} else if err := g.accs[i].addRow(env); err != nil {
				return nil, invalidArg(err)
			}
		}
	}

	var rows []map[string]Value
	for i, set := range gp.sets {
		if i > 0 {
			var err error
			groups, err = mergeRollupGroupsMode(ctx, groups, len(set), gp.aggs, interner != nil)
			if err != nil {
				return nil, err
			}
		}
		level := make([][]Value, 0, len(groups))
		for _, g := range groups {
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
			values := make([]Value, len(set)+len(gp.aggs))
			copy(values, g.keys)
			for j, a := range gp.aggs {
				v, err := g.accs[j].result(env, a.typ)
				if err != nil {
					return nil, invalidArg(err)
				}
				values[len(set)+j] = v
			}
			level = append(level, values)
		}
		rows = append(rows, gp.combine(set, level)...)
	}
	return rows, nil
}

func mergeRollupGroups(ctx context.Context, children []*rollupGroup, prefix int, aggs []groupingAgg) ([]*rollupGroup, error) {
	return mergeRollupGroupsMode(ctx, children, prefix, aggs, false)
}

func mergeRollupGroupsMode(ctx context.Context, children []*rollupGroup, prefix int, aggs []groupingAgg, interned bool) ([]*rollupGroup, error) {
	byInterned := map[rollupInternKey]*rollupGroup{}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	var parents []*rollupGroup
	byKey := map[string]*rollupGroup{}
	if prefix == 0 {
		// The empty grouping set always has a group, even for empty input.
		total := newRollupGroup(nil, aggs)
		parents = append(parents, total)
		byKey[""] = total
		byInterned[rollupInternKey{}] = total
	}
	// Walking children in insertion order also preserves the first input
	// representative and group order for their prefixes.
	for _, child := range children {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		keys := child.keys[:prefix]
		var parent *rollupGroup
		if interned {
			key := child.interned.prefix(prefix)
			parent = byInterned[key]
			if parent == nil {
				parent = newRollupGroup(keys, aggs)
				parent.interned = key
				byInterned[key] = parent
				parents = append(parents, parent)
			}
			if metrics != nil {
				metrics.rollupInternedMerges.Add(1)
			}
		} else {
			key := rowKey(keys)
			parent = byKey[key]
			if parent == nil {
				parent = newRollupGroup(keys, aggs)
				byKey[key] = parent
				parents = append(parents, parent)
			}
		}
		for i := range child.accs {
			mergeAccumulator(&parent.accs[i], &child.accs[i])
		}
	}
	return parents, nil
}
