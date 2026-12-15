// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

const arrowHashAggregateDistinctCommand = "ARROW.HASHAGGREGATE.DISTINCT"

// The capability advertises exact unionable states, not summable page counts.
// Each admitted aggregate has one fixed input type and scale across all pages.
func (b *arrowFixedBinding) exactDistinctShape(meta *tableMeta, f *Func, env *evalEnv) (arrowFixedShape, bool) {
	if f.Name != "COUNT" || f.Star || len(f.Args) != 1 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_EXACT_COUNT_DISTINCT") ||
		env == nil || env.exec == nil || env.exec.store == nil || env.exec.retained != nil {
		return arrowFixedShape{}, false
	}
	direct, ok := env.exec.store.client.(*directRedisClient)
	if !ok || !direct.hashAggregateDistinct {
		return arrowFixedShape{}, false
	}
	col, ok := arrowFixedColumn(meta, f.Args[0])
	if !ok || col.Encoding != "" {
		return arrowFixedShape{}, false
	}
	if col.Type.Kind == KindDate {
		slot := b.slot(col)
		return arrowFixedShape{expr: &arrowFixedExpr{Op: "field", Field: &slot}, kind: KindDate}, true
	}
	if !col.Type.Kind.isInteger() && !(col.Type.Kind == KindDecimal &&
		col.Type.Precision > 0 && col.Type.Precision <= 34 && col.Type.Scale >= 0 && col.Type.Scale <= 18) {
		return arrowFixedShape{}, false
	}
	shape := b.expression(meta, f.Args[0], 0)
	return shape, shape.expr != nil
}
