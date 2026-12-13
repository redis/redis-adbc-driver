// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Prepared snowflake joins count the raw input to each dimension before
// retaining its keys or reducing cross-dimension matches. An unfiltered
// leaf with a proven visible count above the cap cannot finish preparation.
// Avoid starting that attempt. Any leaf which could be narrowed by its own
// predicates, a sideways equality, or a cross-dimension residual retains
// ordinary admission regardless of its physical size.
func (e *executor) preparedSnowflakeOversizedLeaf(ctx context.Context, jp *joinPlan, shape *starShape) (int64, error) {
	residualColumns := map[string]bool{}
	columnRefs(shape.residual, residualColumns)
	for d, dim := range shape.dims {
		if dim.branch != nil || len(shape.filters[dim.item]) != 0 {
			continue
		}
		meta := jp.items[dim.item].view()
		if meta.SnapshotRows == nil || *meta.SnapshotRows <= arrowFilterKeys ||
			meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || !e.scalarCohortSource(ctx, meta) {
			continue
		}
		if preparedSnowflakeLeafCanNarrow(shape, d, meta, residualColumns) {
			continue
		}
		// The same pinned single-generation proof as metadata COUNT(*)
		// excludes superseded versions and tombstones. An unavailable proof
		// leaves the existing path in charge of subsequent errors.
		if err := e.store.validateSnapshotTable(ctx, meta); err != nil {
			return 0, cancelled(ctx)
		}
		return *meta.SnapshotRows, nil
	}
	return 0, nil
}

func preparedSnowflakeLeafCanNarrow(shape *starShape, dimension int, meta *tableMeta, residualColumns map[string]bool) bool {
	for _, edge := range shape.crossKeys {
		if edge.a == dimension || edge.b == dimension {
			return true
		}
	}
	for name := range residualColumns {
		if _, ok := meta.column(name); ok {
			return true
		}
	}
	return false
}
