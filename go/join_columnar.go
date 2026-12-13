// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Feed the build-side column store from positional scan values, retaining
// the ordinary key, NULL, row limit, and spill semantics in keep.
func (e *executor) scanArrowJoinDimension(ctx context.Context, shape *starShape, item *joinItem, index int, params []Value, keep func(*colStore) error) (bool, error) {
	return e.scanArrowJoinColumns(ctx, shape, item, index, params, false, keep)
}

func (e *executor) scanArrowJoinColumns(ctx context.Context, shape *starShape, item *joinItem, index int, params []Value, probe bool, keep func(*colStore) error) (bool, error) {
	if ctx.Value(arrowHashScanKey{}) == nil || !managedRowIDTable(item.base) {
		return false, nil
	}
	view := item.view()
	need := make(map[string]bool)
	items := make([]planItem, 0, len(view.Columns))
	page := &colStore{hint: starOutputPage, ix: make(map[string]int)}
	for _, column := range view.scanColumns() {
		if !shape.need[column.Name] {
			continue
		}
		need[column.Name] = true
		items = append(items, planItem{expr: &ColumnRef{Name: column.Name}})
		page.ix[column.Name] = len(page.cols)
		col := newStoredCol(column.Name, column.Type)
		col.reserve(starOutputPage)
		page.cols = append(page.cols, col)
	}
	if len(items) == 0 {
		return false, nil
	}
	wp, err := e.planWhere(ctx, andAll(shape.filters[index]), view, params)
	if err != nil || wp.none {
		return true, err
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	flush := func() error {
		size := page.n
		if size == 0 {
			return nil
		}
		if err := keep(page); err != nil {
			return err
		}
		if metrics != nil {
			if probe {
				metrics.columnarJoinProbeRows.Add(int64(size))
			} else {
				metrics.columnarJoinRows.Add(int64(size))
			}
		}
		page.truncate()
		return nil
	}
	req := scanRequest{meta: view, where: wp, need: need, aggregateInputs: true}
	handled, err := e.scanAggregateProjection(ctx, req, params, items, func(values []Value) error {
		for col, value := range values {
			page.cols[col].put(page.n, value)
		}
		page.n++
		if page.n == starOutputPage {
			return flush()
		}
		return nil
	})
	if handled && err == nil {
		err = flush()
	}
	return handled, err
}

// Probe compact selection vectors and materialize a transient row only after
// all joins matched. The evaluator receives the same scratch row as other
// serial and parallel star consumers.
func probeArrowJoinColumns(ctx context.Context, shape *starShape, page *colStore, selected []int32,
	emit func(*colStore, int) error, stopped func() bool) error {
	columns := make([][]*storedCol, len(shape.dims))
	for i, dim := range shape.dims {
		for _, name := range dim.factCols {
			columns[i] = append(columns[i], page.column(name))
		}
	}
	heads := make([]int32, len(shape.dims))
	buffer := make([]Value, 0, 4)
	checks := bindColumnarIntegerChecks(shape, page)
	var pruned int64
	if len(checks) != 0 {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			defer func() { metrics.snowflakePrunedJoinSelections.Add(pruned) }()
		}
	}
	var visit func(int, int) error
	visit = func(row, d int) error {
		if stopped() {
			return nil
		}
		if err := cancelled(ctx); err != nil {
			return err
		}
		if len(checks) != 0 {
			for _, check := range checks[d] {
				if !check.matches(row, selected) {
					pruned++
					return nil
				}
			}
		}
		if d == len(shape.dims) {
			return emit(page, row)
		}
		dim := &shape.dims[d]
		if heads[d] < 0 && dim.outer {
			selected[d] = outerMiss
			return visit(row, d+1)
		}
		for next := heads[d]; next >= 0 && !stopped(); next = dim.rows.next[next] {
			selected[d] = next
			if err := visit(row, d+1); err != nil {
				return err
			}
		}
		return nil
	}
probe:
	for row := 0; row < page.n && !stopped(); row++ {
		if err := cancelled(ctx); err != nil {
			return err
		}
		for d, dim := range shape.dims {
			heads[d] = -1
			buffer = buffer[:0]
			for _, col := range columns[d] {
				if col == nil {
					break
				}
				value, present := col.value(row)
				if !present || value.Null {
					break
				}
				buffer = append(buffer, value)
			}
			if dim.rows != nil && len(buffer) == len(columns[d]) {
				if key, ok := starKeyOfValues(buffer); ok {
					heads[d] = dim.rows.find(key)
				}
			}
			if heads[d] < 0 && !dim.outer {
				continue probe
			}
		}
		if err := visit(row, 0); err != nil {
			return err
		}
	}
	return nil
}
