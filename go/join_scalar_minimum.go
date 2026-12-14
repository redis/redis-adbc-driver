// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"strings"
)

const reuseJoinedScalarMinimumOption = "REDIS_ARROW_REUSE_JOINED_SCALAR_MINIMUM"
const reuseJoinedScalarMinimumRows = 8192
const reuseJoinedScalarMinimumKeys = 1024

type joinedScalarMinimum struct {
	sq        *Subquery
	minimum   *Func
	result    ColType
	key       string
	keyType   ColType
	input     string
	inputType ColType
	filter    Expr
}

func plainJoinedMinimumItem(item *joinItem) bool {
	return item.on == nil && !item.nullable && !item.isolated && item.lateral == nil && !item.natural &&
		item.tag == item.prefix+"\x00presence" && len(item.using) == 0 && len(item.scopeRels) == 0 &&
		(item.kind == "" || item.kind == "INNER" || item.kind == "CROSS")
}

func (e *executor) joinedMinimumSources(ctx context.Context, jp *joinPlan) (map[string]*tableMeta, bool) {
	if jp == nil || len(jp.items) < 2 || len(jp.items) > 5 || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil, false
	}
	sources := make(map[string]*tableMeta, len(jp.items))
	physical := make(map[string]bool, len(jp.items))
	for _, item := range jp.items {
		m := item.base
		if !e.publishedJoinSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
			!plainJoinedMinimumItem(item) || physical[m.prefix()] {
			return nil, false
		}
		sources[item.prefix], physical[m.prefix()] = m, true
	}
	return sources, true
}

func (e *executor) bindJoinedScalarMinimum(ctx context.Context, jp *joinPlan, residual Expr, types map[string]ColType) *joinedScalarMinimum {
	scope := snapshotOf(ctx)
	if scope == nil || scope.partition || e.planOnly || e.outer != nil || e.gpu != nil || e.dmlSnapshots != nil ||
		e.store == nil || e.store.restrictedReader || e.store.flexEnabled() {
		return nil
	}
	outer, ok := e.joinedMinimumSources(ctx, jp)
	if !ok || len(outer) < 3 {
		return nil
	}
	terms := conjuncts(residual, nil)
	if len(terms) < 3 || len(terms) > 16 {
		return nil
	}
	var comparison *Binary
	var sq *Subquery
	for _, term := range terms {
		if b, ok := term.(*Binary); ok && b.Op == "=" && !b.nested {
			if sub, ok := b.R.(*Subquery); ok {
				if sq != nil {
					return nil
				}
				sq, comparison = sub, b
			}
		}
	}
	if sq == nil || sq.Kind != SubqueryScalar || !sq.correlated || sq.outerUses != 1 || len(sq.outerRefs) != 1 ||
		sq.outerRefs[0].up != 0 || sq.plan == nil {
		return nil
	}
	p := sq.plan
	sel := p.sel
	if sel == nil || p.meta == nil || p.setop != nil || !p.aggregate || p.noRows || p.distinct || p.windowed() ||
		p.recursive != nil || p.grouping != nil || p.having != nil || len(p.order) != 0 || len(p.outerAggs) != 0 ||
		len(p.items) != 1 || len(sel.GroupBy) != 0 || len(sel.With) != 0 || sel.Limit != nil || sel.Offset != nil ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return nil
	}
	inner, ok := e.joinedMinimumSources(ctx, p.meta.join)
	if !ok || len(outer) != len(inner)+1 {
		return nil
	}
	for prefix, in := range inner {
		m := outer[prefix]
		if m == nil || m.Schema != in.Schema || m.Name != in.Name || m.SnapshotAccessID != in.SnapshotAccessID ||
			m.prefix() != in.prefix() || m.index() != in.index() || *m.SnapshotRows != *in.SnapshotRows {
			return nil
		}
	}
	var extra string
	for prefix := range outer {
		if inner[prefix] == nil {
			extra = prefix
			break
		}
	}
	fn, ok := p.items[0].expr.(*Func)
	if !ok || fn.Name != "MIN" || fn.Star || fn.Distinct || fn.Filter != nil || fn.WithinGroup ||
		len(fn.Args) != 1 || len(fn.OrderBy) != 0 {
		return nil
	}
	input, innerDirect := arrowComputeColumn(fn.Args[0])
	outerInput, outerDirect := arrowComputeColumn(comparison.L)
	if !innerDirect || !outerDirect || outerInput.Name != input.Name {
		return nil
	}
	inputType, ok := types[input.Name]
	resultType := p.items[0].typ
	if !ok || inputType.Alias != "" || !(inputType.Kind.isInteger() || inputType.Kind == KindDecimal) ||
		resultType.Alias != "" || resultType.Kind != inputType.Kind {
		return nil
	}
	innerTypes := p.meta.types()
	if innerTypes[input.Name] != inputType {
		return nil
	}
	innerTerms := conjuncts(sel.Where, nil)
	if len(innerTerms) < 2 || len(innerTerms) >= len(terms) {
		return nil
	}
	var correlation scalarProbePair
	var shared []Expr
	for _, term := range innerTerms {
		if pair, ok := scalarProbeEquality(term, p.meta); ok {
			b := term.(*Binary)
			if correlation.inner != nil || b.nested || pair.outer != sq.outerRefs[0].name ||
				!strings.HasPrefix(pair.outer, extra) || !pair.typ.Kind.isInteger() || pair.typ.Alias != "" || pair.typ != pair.col.Type {
				return nil
			}
			correlation = pair
			continue
		}
		if !snowflakePurePredicate(term, innerTypes) {
			return nil
		}
		shared = append(shared, term)
	}
	if correlation.inner == nil {
		return nil
	}
	outerKey := &ColumnRef{Name: correlation.outer}
	keyType := types[outerKey.Name]
	if keyType != correlation.typ || types[correlation.inner.Name] != keyType {
		return nil
	}
	correlatedEquality := &Binary{Op: "=", L: outerKey, R: correlation.inner}
	matched := make([]bool, len(shared))
	var filter []Expr
	joinedKey := false
	for _, term := range terms {
		switch {
		case term == comparison:
			continue
		case joinedMinimumEqualPredicate(term, correlatedEquality) && snowflakePurePredicate(term, types):
			if joinedKey {
				return nil
			}
			joinedKey = true
			filter = append(filter, term)
			continue
		}
		owners, movable := jp.itemsOf(term)
		if movable && len(owners) == 1 && jp.items[owners[0]].prefix == extra && joinedMinimumOuterPredicate(term, types) {
			continue
		}
		i := slices.IndexFunc(shared, func(other Expr) bool { return joinedMinimumEqualPredicate(term, other) })
		if i < 0 || matched[i] || !snowflakePurePredicate(term, types) {
			return nil
		}
		matched[i] = true
		filter = append(filter, term)
	}
	if !joinedKey || slices.Contains(matched, false) {
		return nil
	}
	return &joinedScalarMinimum{sq: sq, minimum: fn, result: resultType, key: outerKey.Name, keyType: keyType,
		input: input.Name, inputType: inputType, filter: andAll(filter)}
}

func joinedMinimumEqualPredicate(a, b Expr) bool {
	if exprEqual(a, b) {
		return true
	}
	x, xOK := a.(*Binary)
	y, yOK := b.(*Binary)
	return xOK && yOK && x.Op == "=" && y.Op == "=" && exprEqual(x.L, y.R) && exprEqual(x.R, y.L)
}

func joinedMinimumOuterPredicate(term Expr, types map[string]ColType) bool {
	if snowflakePurePredicate(term, types) {
		return true
	}
	f, ok := term.(*Func)
	if !ok || f.Name != "LIKE" || len(f.Args) != 2 || f.Star || f.Filter != nil || f.Distinct || len(f.OrderBy) != 0 {
		return false
	}
	c, direct := arrowComputeColumn(f.Args[0])
	pattern, literal := f.Args[1].(*Literal)
	if !direct || !literal || pattern.V.Null || pattern.V.T.Kind != KindString {
		return false
	}
	t := types[c.Name]
	return t.Kind == KindString && t.Collation == ""
}

// For each retained outer key, the completed join contains every inner row
// of the original correlated query. Filters on the additional outer table
// can duplicate a key's matches or remove the whole key, but cannot remove a
// subset of its inner rows. MIN is unchanged by that duplication.
func (e *executor) reuseJoinedScalarMinimum(ctx context.Context, jp *joinPlan, residual Expr, rows []map[string]Value, env *evalEnv) *Subquery {
	if os.Getenv(reuseJoinedScalarMinimumOption) != "1" || jp == nil || len(rows) == 0 || len(rows) > reuseJoinedScalarMinimumRows {
		return nil
	}
	b := e.bindJoinedScalarMinimum(ctx, jp, residual, env.types)
	if b == nil || len(e.cache.memo[b.sq]) != 0 {
		return nil
	}
	type group struct {
		key string
		min *accumulator
	}
	groups := make(map[int64]group)
	check := *env
	for _, row := range rows {
		if cancelled(ctx) != nil {
			return nil
		}
		check.row = row
		keep, err := check.eval(b.filter)
		if err != nil {
			return nil
		}
		if yes, valid := truthy(keep); !valid || !yes {
			continue
		}
		key, keyOK := row[b.key]
		input, inputOK := row[b.input]
		if !keyOK || key.Null || key.T != b.keyType || !inputOK || input.T != b.inputType ||
			!input.Null && input.T.Kind == KindDecimal && input.D == nil {
			return nil
		}
		g, found := groups[key.I]
		if !found {
			if len(groups) >= reuseJoinedScalarMinimumKeys {
				return nil
			}
			memoKey, err := subqueryMemoKey(b.sq, func(outerRef) (Value, error) { return key, nil })
			if err != nil {
				return nil
			}
			g = group{key: memoKey, min: newAccumulator(b.minimum)}
			groups[key.I] = g
		}
		g.min.add(input)
	}
	memo := make(map[string][][]Value, len(groups))
	for _, g := range groups {
		if cancelled(ctx) != nil {
			return nil
		}
		value, err := g.min.result(env, b.result)
		if err != nil {
			return nil
		}
		memo[g.key] = [][]Value{{value}}
	}
	e.cache.memo[b.sq] = memo
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.joinedScalarMinimumRows.Add(int64(len(rows)))
		m.joinedScalarMinimumKeys.Add(int64(len(groups)))
	}
	return b.sq
}
