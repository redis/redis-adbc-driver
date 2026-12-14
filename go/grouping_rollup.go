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
	"os"
	"slices"
)

// These bits are emitted only for the untimed repeated-prefix admission observer.
const (
	repeatedPrefixGroupingEntry = 1 << iota
	repeatedPrefixOrdinaryEligible
	repeatedPrefixProjectedEligible
	repeatedPrefixCountEligible
	repeatedPrefixProof
	repeatedPrefixNativeEntry
	repeatedPrefixNativeSources
	repeatedPrefixNativeBound
	repeatedPrefixNativeCapture
	repeatedPrefixTypedGroups
	repeatedPrefixNumericRefusal
	repeatedPrefixFinalRows
)

type repeatedPrefixAdmissionKey struct{}

func repeatedPrefixAdmission(ctx context.Context) *arrowHashScanMetrics {
	if os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_ADMISSION_TRACE") != "1" {
		return nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return metrics
}

func recordRepeatedPrefixAdmission(metrics *arrowHashScanMetrics, stage int64) {
	if metrics != nil {
		metrics.repeatedPrefixAdmission.Or(stage)
	}
}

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

// Return SUM's exact numeric result for each deepest group. An empty SUM
// remains NULL. A COALESCE with an exact zero changes only a nonempty
// all-NULL group's result and is applied when seeding the driver state.
func projectedRollupSum(a groupingAgg, types map[string]ColType, paramTypes []ColType) (*Func, bool) {
	fn := a.fn
	if fn.Name != "SUM" || len(fn.Args) != 1 {
		return nil, false
	}
	coalesce, ok := fn.Args[0].(*Func)
	if !ok || coalesce.Name != "COALESCE" || len(coalesce.Args) != 2 {
		return fn, false
	}
	zero, ok := coalesce.Args[1].(*Literal)
	if !ok || zero.Unknown || zero.V.Null || !zero.V.T.Kind.isInteger() || zero.V.I != 0 {
		return nil, false
	}
	from, fromErr := inferType(coalesce.Args[0], types, paramTypes)
	to, toErr := inferType(coalesce, types, paramTypes)
	if fromErr != nil || toErr != nil || from != to {
		return nil, false
	}
	copy := *fn
	copy.Args = []Expr{coalesce.Args[0]}
	return &copy, true
}

func (e *executor) reduceProjectedPrefixRollup(ctx context.Context, gp *groupingPlan, wp wherePlan, params []Value) ([]map[string]Value, bool, error) {
	if gp.base.meta.join == nil || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP") {
		return nil, false, nil
	}
	trace := repeatedPrefixAdmission(ctx)
	recordRepeatedPrefixAdmission(trace, repeatedPrefixProjectedEligible)
	if os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_EXCLUDE_NULL_KEY") == "1" {
		if rows, used, err := e.reduceProjectedPrefixRollupNonNull(ctx, gp, wp, params); used || err != nil {
			return rows, used, err
		}
	}
	if len(gp.aggs) != 1 {
		if len(gp.aggs) > 1 && len(gp.aggs) <= 4 && os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_SHARE_REPEATED_SUM") == "1" {
			recordRepeatedPrefixAdmission(trace, repeatedPrefixCountEligible)
			if canShareProjectedRollupSum(gp, wp) {
				recordRepeatedPrefixAdmission(trace, repeatedPrefixProof)
				if trace != nil {
					ctx = context.WithValue(ctx, repeatedPrefixAdmissionKey{}, trace)
				}
				return e.reduceProjectedPrefixRollupSharedSum(ctx, gp, wp, -1, params)
			}
		}
		return nil, false, nil
	}
	if gp.aggs[0].fn.Name == "AVG" && os.Getenv("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP_AVG") == "1" {
		return e.reduceProjectedPrefixRollupAverage(ctx, gp, wp, params)
	}
	types := gp.base.meta.types()
	sum, zeroIfNull := projectedRollupSum(gp.aggs[0], types, e.paramTypes)
	if sum == nil {
		return nil, false, nil
	}
	plan := gp.setPlan(gp.sets[0], nil)
	plan.items[len(gp.slots)].expr = sum
	partials, used, err := e.arrowSegmentTableJoin(ctx, plan, wp, []*Func{sum}, params)
	if !used || err != nil {
		return nil, used, err
	}
	groups := make([]*rollupGroup, 0, len(partials))
	keys := make([]Value, len(gp.slots))
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		for i, slot := range gp.slots {
			keys[i] = partial.rep[slot.name]
		}
		group := newRollupGroup(keys, gp.aggs)
		value := partial.results[sum]
		if value.Null && zeroIfNull {
			value = intValue(typeInt64, 0)
		}
		group.accs[0].add(value)
		groups = append(groups, group)
	}
	rows, err := finishPrefixRollup(ctx, gp, e.newEnv(ctx, types, params), groups)
	return rows, true, err
}

type projectedRollupStatesKey struct{}

type projectedRollupStates struct {
	plan      *selectPlan
	groups    []*arrowFixedGroupState
	factProbe bool
}

func (e *executor) readProjectedRollupStates(ctx context.Context, plan *selectPlan, wp wherePlan,
	agg *Func, params []Value, factProbe bool,
) ([]*arrowFixedGroupState, bool, error) {
	capture := projectedRollupStates{plan: plan, factProbe: factProbe}
	_, used, err := e.arrowSegmentTableJoin(context.WithValue(ctx, projectedRollupStatesKey{}, &capture),
		plan, wp, []*Func{agg}, params)
	return capture.groups, used, err
}

func (e *executor) reduceProjectedPrefixRollupAverage(ctx context.Context, gp *groupingPlan, wp wherePlan,
	params []Value) ([]map[string]Value, bool, error) {
	// The ordinary native AVG result is already rounded. Merge the exact
	// coefficient and its non-NULL count at every prefix before rounding.
	plan := gp.setPlan(gp.sets[0], nil)
	partials, used, err := e.readProjectedRollupStates(ctx, plan, wp, gp.aggs[0].fn, params, false)
	if !used || err != nil {
		return nil, used, err
	}
	groups := make([]*rollupGroup, 0, len(partials))
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		keys := make([]Value, len(gp.slots))
		for i, slot := range gp.slots {
			keys[i] = partial.rep[slot.name]
		}
		groups = append(groups, &rollupGroup{keys: keys, accs: []accumulator{*partial.accs[0]}})
	}
	rows, err := finishPrefixRollup(ctx, gp, e.newEnv(ctx, gp.base.meta.types(), params), groups)
	return rows, true, err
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

	return finishPrefixRollupMode(ctx, gp, env, groups, interner != nil)
}

func finishPrefixRollup(ctx context.Context, gp *groupingPlan, env *evalEnv, groups []*rollupGroup) ([]map[string]Value, error) {
	// Native deepest-group partials do not carry raw-row dictionary IDs.
	return finishPrefixRollupMode(ctx, gp, env, groups, false)
}

func finishPrefixRollupMode(ctx context.Context, gp *groupingPlan, env *evalEnv, groups []*rollupGroup, interned bool) ([]map[string]Value, error) {
	var rows []map[string]Value
	for i, set := range gp.sets {
		if i > 0 {
			var err error
			groups, err = mergeRollupGroupsMode(ctx, groups, len(set), gp.aggs, interned)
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
