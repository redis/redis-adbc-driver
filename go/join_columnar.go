// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Feed the build-side column store from positional scan values, retaining
// the ordinary key, NULL, row limit, and spill semantics in keep.
func (e *executor) scanArrowJoinDimension(ctx context.Context, shape *starShape, item *joinItem, index int, params []Value, keep func(*colStore) error) (bool, error) {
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
			metrics.columnarJoinRows.Add(int64(size))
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
