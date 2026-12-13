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
	where := andAll(shape.filters[index])
	wp, err := e.planWhere(ctx, where, view, params)
	if err != nil || wp.none {
		return true, err
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	var read *arrowDimensionRead
	if !probe {
		read = e.arrowDimensionRead(ctx, item.base, view, where, wp, len(items), params)
		if read != nil {
			previous, canCapture := e.cache.arrowDimensions.find(read, page)
			if previous != nil {
				err := previous.replay(ctx, keep)
				if err == nil && metrics != nil {
					metrics.reusedJoinDimensionScans.Add(1)
					metrics.reusedJoinDimensionRows.Add(int64(previous.rows))
				}
				return true, err
			}
			if !canCapture {
				read = nil
			}
		}
	}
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
		if read != nil {
			if read.capture(page) {
				next := &colStore{hint: page.hint, ix: page.ix, cols: make([]storedCol, 0, len(page.cols))}
				for _, previous := range page.cols {
					col := newStoredCol(previous.name, previous.t)
					col.reserve(starOutputPage)
					next.cols = append(next.cols, col)
				}
				page = next
				return nil
			}
			read = nil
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
		if err == nil && read != nil {
			e.cache.arrowDimensions.save(read)
		}
	}
	return handled, err
}

// Only kinds whose canonicalJoinKey uses the raw integer can bypass Value
// reconstruction. Temporal columns also use colInts but have distinct keys.
func columnarRawIntegerKey(col *storedCol) bool {
	return col != nil && col.kind == colInts && (col.t.Kind.isInteger() || col.t.Kind == KindBool)
}

func columnarRawJoinKey(columns []*storedCol, count int8, row int) (starKey, bool) {
	first := columns[0]
	if rowBit(first.null, row) || rowBit(first.absent, row) {
		return starKey{}, false
	}
	key := starKey{ints: count, a: first.ints[row]}
	if count == 2 {
		second := columns[1]
		if rowBit(second.null, row) || rowBit(second.absent, row) {
			return starKey{}, false
		}
		key.b = second.ints[row]
	}
	return key, true
}

// Probe compact selection vectors and materialize a transient row only after
// all joins matched. The evaluator receives the same scratch row as other
// serial and parallel star consumers.
func probeArrowJoinColumns(ctx context.Context, shape *starShape, page *colStore, selected []int32,
	emit func(*colStore, int) error, stopped func() bool) error {
	type keyColumns struct {
		columns []*storedCol
		rawInts int8
	}
	keys := make([]keyColumns, len(shape.dims))
	typed := arrowReadOptimizationEnabled("REDIS_ARROW_COLUMNAR_TYPED_JOIN_KEYS")
	for i, dim := range shape.dims {
		columns := make([]*storedCol, 0, len(dim.factCols))
		for _, name := range dim.factCols {
			columns = append(columns, page.column(name))
		}
		keys[i].columns = columns
		if typed && (len(columns) == 1 || len(columns) == 2) &&
			columnarRawIntegerKey(columns[0]) && (len(columns) == 1 || columnarRawIntegerKey(columns[1])) {
			keys[i].rawInts = int8(len(columns))
		}
	}
	heads := make([]int32, len(shape.dims))
	buffer := make([]Value, 0, 4)
	checks := bindColumnarIntegerChecks(shape, page)
	cross := shape.columnarCrossProbe
	if cross != nil && !columnarRawIntegerKey(keys[cross.target].columns[0]) {
		cross = nil
	}
	var crossNarrowed bool
	var pruned, typedLookups, crossLookups int64
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		defer func() {
			if pruned != 0 {
				metrics.snowflakePrunedJoinSelections.Add(pruned)
			}
			if typedLookups != 0 {
				metrics.columnarTypedJoinKeyLookups.Add(typedLookups)
			}
			if crossLookups != 0 {
				metrics.snowflakeCrossKeyLookups.Add(crossLookups)
			}
		}()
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
		chain := dim.rows.next
		if crossNarrowed && d == cross.target {
			chain = cross.next
		}
		for next := heads[d]; next >= 0 && !stopped(); next = chain[next] {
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
			key := keys[d]
			if dim.rows != nil {
				if key.rawInts != 0 {
					if packed, ok := columnarRawJoinKey(key.columns, key.rawInts, row); ok {
						heads[d] = dim.rows.find(packed)
						typedLookups++
					}
				} else {
					buffer = buffer[:0]
					for _, col := range key.columns {
						if col == nil {
							break
						}
						value, present := col.value(row)
						if !present || value.Null {
							break
						}
						buffer = append(buffer, value)
					}
					if len(buffer) == len(key.columns) {
						if packed, ok := starKeyOfValues(buffer); ok {
							heads[d] = dim.rows.find(packed)
						}
					}
				}
			}
			if heads[d] < 0 && !dim.outer {
				continue probe
			}
		}
		crossNarrowed = false
		if cross != nil && shape.dims[cross.target].rows.next[heads[cross.target]] >= 0 {
			source := heads[cross.source]
			if shape.dims[cross.source].rows.next[source] < 0 {
				crossLookups++
				if rowBit(cross.sourceKey.absent, int(source)) || rowBit(cross.sourceKey.null, int(source)) {
					continue probe
				}
				key := keys[cross.target].columns[0].ints[row]
				chain, ok := cross.chains[[2]int64{key, cross.sourceKey.ints[source]}]
				if !ok {
					continue probe
				}
				heads[cross.target], crossNarrowed = chain.head, true
			}
		}
		if err := visit(row, 0); err != nil {
			return err
		}
	}
	return nil
}
