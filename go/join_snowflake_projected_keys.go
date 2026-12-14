// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"strings"
)

type projectedSnowflakeKeyFilter struct {
	column    columnMeta
	text      string
	low, high int64
}

func bindProjectedSnowflakeKeys(view *tableMeta, key columnMeta, filters []Expr) (projectedSnowflakeKeyFilter, bool) {
	spec := projectedSnowflakeKeyFilter{low: math.MinInt64, high: math.MaxInt64}
	for _, filter := range filters {
		b, binary := filter.(*Binary)
		if !binary || b.nested {
			return spec, false
		}
		ref, op, expr, simple := comparison(b)
		if !simple {
			return spec, false
		}
		col, column := arrowFixedColumn(view, ref)
		lit, literal := expr.(*Literal)
		if !column || !literal || lit.V.Null {
			return spec, false
		}
		if col.Name == key.Name && lit.V.T.Kind.isInteger() {
			switch op {
			case ">=":
				spec.low = max(spec.low, lit.V.I)
			case "<=":
				spec.high = min(spec.high, lit.V.I)
			default:
				return spec, false
			}
			continue
		}
		if op != "=" || col.Type.Kind != KindString || col.Type.Fixed ||
			col.Type.Collation != "" || lit.V.T.Kind != KindString || lit.V.T.Fixed || lit.V.T.Collation != "" {
			return spec, false
		}
		text := lit.V.S
		if len(text) > 128 || strings.ContainsAny(text, "%_\\") {
			return spec, false
		}
		for i := range len(text) {
			if text[i] > 127 {
				return spec, false
			}
		}
		if spec.column.Name != "" && (spec.column.Name != col.Name || spec.text != text) {
			return spec, false
		}
		spec.column, spec.text = col, text
	}
	return spec, spec.column.Name != ""
}

// A single-key inner leaf can build from qualifying keys and duplicate
// counts when its only other retained column is a proved literal. Expand
// those keys and the known text into the existing build.
func (e *executor) scanProjectedSnowflakeKeyCounts(ctx context.Context, shape *starShape, item *joinItem,
	dim *starDimension, keep func(*colStore) error,
) (bool, error) {
	if !shape.snowflake || dim.outer || len(dim.dimCols) != 1 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_KEY_COUNTS") || !managedSegmentReadsAllowed(ctx) {
		return false, nil
	}
	keyName := dim.dimCols[0]
	view := item.view()
	key, ok := arrowFixedColumn(view, &ColumnRef{Name: keyName})
	if !ok || !key.Type.Kind.isInteger() || view.SnapshotArrow == nil ||
		!e.scalarCohortSource(ctx, view) || *view.SnapshotRows < 1024 || *view.SnapshotRows > arrowSegmentKeysetRows {
		return false, nil
	}
	spec, ok := bindProjectedSnowflakeKeys(view, key, shape.filters[dim.item])
	if !ok {
		return false, nil
	}
	for col := range shape.outNeed {
		if col != keyName && col != spec.column.Name && strings.HasPrefix(col, item.prefix) {
			return false, nil
		}
	}
	// LIKE without wildcards has byte-for-byte equality on this SQL type.
	counts, used, err := e.readArrowProjectedGroupCounts(ctx, view, key, key, spec.column.field(), "like", spec.text, false)
	if !used || err != nil {
		return used, err
	}
	keys := make([]int64, 0, len(counts))
	for k := range counts {
		if k >= spec.low && k <= spec.high {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	page := &colStore{hint: starOutputPage, ix: map[string]int{keyName: 0}, cols: []storedCol{newStoredCol(keyName, key.Type)}}
	page.cols[0].reserve(starOutputPage)
	keepText := shape.outNeed[spec.column.Name]
	if keepText {
		page.ix[spec.column.Name] = 1
		page.cols = append(page.cols, newStoredCol(spec.column.Name, spec.column.Type))
		page.cols[1].reserve(starOutputPage)
	}
	text := Value{T: spec.column.Type, S: spec.text}
	var total int64
	flush := func() error {
		if page.n == 0 {
			return nil
		}
		if err := keep(page); err != nil {
			return err
		}
		total += int64(page.n)
		page.truncate()
		return nil
	}
	for _, k := range keys {
		for range counts[k] {
			page.cols[0].put(page.n, intValue(key.Type, k))
			if keepText {
				page.cols[1].put(page.n, text)
			}
			page.n++
			if page.n == starOutputPage {
				if err := flush(); err != nil {
					return true, err
				}
			}
		}
	}
	if err := flush(); err != nil {
		return true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.projectedSnowflakeKeyRows.Add(total)
	}
	return true, nil
}
