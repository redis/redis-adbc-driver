// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Exact snapshot candidates and directories emit ascending row IDs. HASHFILTER
// removes rows by input position, so it preserves this order across pages.
func arrowAntiHashSortSupported(order []sortKey) bool {
	return len(order) == 0 || len(order) == 1 &&
		order[0].field == rowIDField && !order[0].desc &&
		arrowReadOptimizationEnabled("REDIS_ARROW_ORDERED_ANTI_HASHFILTER")
}

// Bind only a top-level NOT EXISTS reached after non-failing predicates.
// An unstarted or failed optional keyset leaves the regular probe in place.
func (e *executor) arrowAntiHashFilter(ctx context.Context, req scanRequest) context.Context {
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || scope.write || scope.maintenance ||
		req.meta == nil || req.meta.SnapshotOverlay || req.meta.SnapshotRows == nil ||
		*req.meta.SnapshotRows < 2048 || len(req.meta.SnapshotSegments) != 0 ||
		len(req.meta.PendingCleanup) != 0 || req.meta.Live || req.meta.Unmanaged ||
		req.where.none || req.where.keys != nil || req.visibility != nil ||
		req.late != nil || req.ties != nil || req.limit != nil || !arrowAntiHashSortSupported(req.sortBy) ||
		req.aggregateProjection != nil || req.ranges != nil || req.streamJoin ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_ANTI_HASHFILTER") ||
		!managedSegmentReadsAllowed(ctx) || !e.arrowHashFilterSupported(ctx) || !managedRowIDTable(req.meta) ||
		snapshotOwns(ctx, req.meta.prefix()) {
		return ctx
	}
	if !e.store.client.(*directRedisClient).hashFilterAntiBitmap {
		return ctx
	}
	if _, exists := ctx.Value(arrowFactFilterKey{}).(arrowFactFilter); exists {
		return ctx
	}

	types := req.meta.types()
	for _, term := range conjuncts(arrowWherePredicate(req.where), nil) {
		if not, ok := term.(*Unary); ok && not.Op == "NOT" {
			if sq, ok := not.X.(*Subquery); ok && sq.semi != nil {
				return e.prepareAntiHashFilter(ctx, req.meta, sq)
			}
		}
		if !e.safeAntiHashPrefix(term, types) {
			break
		}
	}
	return ctx
}

func (e *executor) safeAntiHashPrefix(term Expr, types map[string]ColType) bool {
	if snowflakePurePredicate(term, types) {
		return true
	}
	if _, ok := scanPrefixList(term, types); ok {
		return true
	}
	// Index planning may already have evaluated a scalar bound. Reusing its
	// result is safe only for an ordinary, non-failing comparison. Never
	// evaluate another SQL expression just to admit a filter.
	col, _, other, ok := comparison(term)
	sq, scalar := other.(*Subquery)
	if !ok || !scalar || sq.Kind != SubqueryScalar || sq.correlated || e.cache == nil {
		return false
	}
	rows, cached := e.cache.sub[sq]
	return cached && len(rows) <= 1 && (len(rows) == 0 ||
		len(rows[0]) == 1 && (rows[0][0].Null || compareNeverFails(types[col.Name], rows[0][0].T)))
}

func (e *executor) prepareAntiHashFilter(ctx context.Context, meta *tableMeta, sq *Subquery) context.Context {
	if _, ok := e.projectedSemiKeyColumn(ctx, sq); !ok {
		return ctx
	}
	ref := sq.semi.outer[0]
	col, ok := meta.column(ref.name)
	if !ok || ref.up != 0 || !col.Type.Kind.isInteger() || col.MissingThrough != 0 {
		return ctx
	}
	e.ensureCache()
	r := e.cache.semi[sq]
	if r == nil {
		var prepared semiResult
		if !e.buildProjectedSemiKeys(ctx, sq, &prepared) || prepared.projectedKeys == nil {
			return ctx
		}
		r = &prepared
		e.cache.semi[sq] = r
	}
	set := r.projectedKeys
	if set == nil || !r.built || r.projectedErr != nil || r.rows == 0 {
		return ctx
	}
	filter := arrowHashPredicate{fields: []string{col.field()}, test: arrowHashFilter{
		Op: "anti_member_bitmap", Base: &set.lo, Bits: set.bits,
	}}
	return context.WithValue(ctx, arrowFactFilterKey{}, arrowFactFilter{
		prefix: meta.prefix(), tests: []arrowHashPredicate{filter}, anti: true,
	})
}
