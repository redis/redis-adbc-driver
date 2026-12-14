// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"sort"
)

const completeStreamFactCandidateOption = "REDIS_ARROW_COMPLETE_STREAM_FACT_CANDIDATES"

func (e *executor) completeStreamFactCandidates(ctx context.Context, shape *starShape, item *joinItem, fact *tableMeta, demand Expr) bool {
	if !arrowProfileOptimization(ctx, completeStreamFactCandidateOption) || !e.publishedJoinSource(ctx, item.base) ||
		e.store.restrictedReader || !e.arrowFilterAvailable(ctx) || item.base.SnapshotOverlay ||
		len(item.base.SnapshotSegments) != 0 {
		return false
	}
	scope := snapshotOf(ctx)
	return !scope.partition && !scope.pin.reader && scope.pin.root == scope.id &&
		smallStreamFactKeyDemand(shape, fact, demand)
}

// Called only on the demand emitted from the prepared dimension, never on
// a user predicate. Restrict the read strategy to a single generated integer
// union where both numeric Search and the original HASH test are exact.
func smallStreamFactKeyDemand(shape *starShape, fact *tableMeta, demand Expr) bool {
	terms, ok := demand.(*Binary)
	if !ok || terms.Op != "OR" || !terms.keyDemand || !shape.snowflake ||
		shape.residual != nil || len(shape.dateGuards) != 0 || len(shape.dims) != 1 {
		return false
	}
	dim := &shape.dims[0]
	if dim.outer || dim.branch != nil || dim.unfiltered || len(dim.factCols) != 1 ||
		len(dim.dimCols) != 1 || dim.rows == nil {
		return false
	}
	n := len(dim.rows.ints)
	if n < 2 || n > smallJoinCompleteLookupKeys || n != dim.rows.keys() {
		return false
	}
	col, ok := arrowIntegerField(fact, dim.factCols[0])
	if !ok || !col.Indexed || col.Type.Alias != "" || col.Encoding != "" || !simpleName(col.field()) {
		return false
	}
	for key := range dim.rows.ints {
		if key <= 0 || key >= exactDoubleLimit {
			return false
		}
	}
	return true
}

// Each prepared dimension supplies necessary independent key sets, not a join
// result. Cross-combinations may pass these filters; the original compound
// bucket probes still enforce correlation and duplicate multiplicity.
//
// limit caps each key set, or a dimension's larger demandLimit (a large
// fact's with Flex), or its keyTagLimits for a fact column with a TAG key
// mirror. A dimension proven unfiltered keeps maxUnionTerms:
// its keys exclude only fact rows the inner join drops anyway, yet with Flex
// each key costs a Search term (SSB Q2.x would push all 2,556 dates).
func starFactDimensionDemand(ctx context.Context, fact *tableMeta, dims []starDimension, limit int) (Expr, error) {
	var combined Expr
	for _, dim := range dims {
		if dim.rows == nil || dim.outer {
			// No proof of emptiness before preparation; an outer dimension
			// keeps every fact row, matched or not, so it demands nothing.
			continue
		}
		if dim.rows.keys() == 0 {
			return &Literal{V: boolValue(false)}, nil
		}
		dimLimit := max(limit, dim.demandLimit)
		if dim.unfiltered {
			dimLimit = min(limit, maxUnionTerms)
		}
		for pair, factName := range dim.factCols {
			if pair >= len(dim.dimCols) {
				continue
			}
			cm, ok := fact.column(factName)
			if !ok || !(cm.Type.Kind.isInteger() || cm.Type.Kind == KindDate) {
				continue
			}
			if dim.ramRangeDemand && cm.Indexed && cm.Type.Kind.isInteger() &&
				cm.Encoding == "" && cm.MissingThrough == 0 && len(dim.factCols) == 1 && len(dim.dimCols) == 1 {
				if demand := exactStarIntegerRange(dim, factName, cm.Type); demand != nil {
					combined = andAll([]Expr{combined, demand})
					if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
						m.starRangeDemands.Add(1)
					}
					continue
				}
			}
			pairLimit := dimLimit
			if !dim.unfiltered && pair < len(dim.keyTagLimits) {
				pairLimit = max(pairLimit, dim.keyTagLimits[pair])
			}
			values := map[string]Value{}
			safe := true
			var err error
			col := dim.rows.column(dim.dimCols[pair])
			dim.rows.each(func(r int) bool {
				if err = cancelled(ctx); err != nil {
					return false
				}
				var v Value
				present := false
				if col != nil {
					v, present = col.value(r)
				}
				if !present || v.T != cm.Type {
					safe = false
					return false
				}
				if v.Null {
					return true
				}
				key, ok := joinKey(v)
				if !ok {
					safe = false
					return false
				}
				values[key] = v
				if len(values) > pairLimit {
					safe = false
					return false
				}
				return true
			})
			if err != nil {
				return nil, err
			}
			if !safe {
				continue
			}
			if len(values) == 0 {
				return &Literal{V: boolValue(false)}, nil
			}
			demand := keyDemandExpr(factName, values)
			if or, ok := demand.(*Binary); ok && or.keyDemand && dim.ramFactDemand && len(values) > maxUnionTerms {
				or.ramFactDemand = true
			}
			combined = andAll([]Expr{combined, demand})
		}
	}
	return combined, nil
}

// keyDemandExpr is col's membership in values, keyed by joinKey: an OR of
// equalities marked keyDemand, or FALSE for no values.
func keyDemandExpr(col string, values map[string]Value) Expr {
	if len(values) == 0 {
		return &Literal{V: boolValue(false)}
	}
	// Stable native query construction despite randomized bucket-map order.
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var demand Expr
	// literalInList identifies the shared left operand by pointer.
	// Keep one node so residual evaluation can build/reuse its set.
	ref := &ColumnRef{Name: col}
	for _, key := range keys {
		term := &Binary{Op: "=", L: ref, R: &Literal{V: values[key]}}
		if demand == nil {
			demand = term
		} else {
			demand = &Binary{Op: "OR", L: demand, R: term}
		}
	}
	if or, ok := demand.(*Binary); ok && or.Op == "OR" {
		or.keyDemand = true
	}
	return demand
}

// Bound expanded RAM membership searches to large, pinned managed facts.
// Correlated subqueries would pay the cost of the union on each invocation.
const ramDemandTerms = 4096

func (e *executor) ramFactDemand(meta *tableMeta) bool {
	if e.store == nil || e.store.flexEnabled() || e.outer != nil || !managedRowIDTable(meta) {
		return false
	}
	rows, ok := starRows(meta)
	return ok && rows >= 128*1024
}

// Only compact a complete, gap-free set. Duplicate dimension rows remain in
// the join buckets, so the bounds preserve the original join multiplicity.
func exactStarIntegerRange(dim starDimension, factName string, typ ColType) Expr {
	col := dim.rows.column(dim.dimCols[0])
	keys := dim.rows.ints
	if col == nil || col.t != typ || len(keys) < 2 || len(keys) != dim.rows.keys() {
		return nil
	}
	lo, hi := int64(exactDoubleLimit), -int64(exactDoubleLimit)
	for key := range keys {
		lo, hi = min(lo, key), max(hi, key)
	}
	if lo <= -exactDoubleLimit || hi >= exactDoubleLimit || hi-lo+1 != int64(len(keys)) {
		return nil
	}
	ref := &ColumnRef{Name: factName}
	return andAll([]Expr{
		&Binary{Op: ">=", L: ref, R: &Literal{V: Value{T: typ, I: lo}}, starRangeDemand: true},
		&Binary{Op: "<=", L: ref, R: &Literal{V: Value{T: typ, I: hi}}, starRangeDemand: true},
	})
}

func (e *executor) enableStarRangeDemand(ctx context.Context, fact *tableMeta, dims []starDimension) {
	if !arrowReadOptimizationEnabled("REDIS_ARROW_STAR_RANGE_DEMAND") || !e.arrowIndexCandidatesAvailable(ctx) ||
		!ramKeyTagMirrored(fact) || fact.SnapshotRows == nil || len(fact.SnapshotSegments) != 0 ||
		len(fact.PendingCleanup) != 0 || snapshotDataID(fact.prefix()) == "" || snapshotOwns(ctx, fact.prefix()) {
		return
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil {
		return
	}
	for i := range dims {
		dims[i].ramRangeDemand = dims[i].constrained
	}
}
