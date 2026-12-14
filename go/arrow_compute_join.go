// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"slices"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const arrowJoinBuildRows = 256

type arrowComputeJoin struct {
	Field       int                   `json:"field"`
	ValueFields int                   `json:"value_fields"`
	Rows        []arrowComputeJoinRow `json:"rows"`
}

type arrowComputeJoinRow struct {
	Key    int64    `json:"key"`
	Values []*int64 `json:"values"`
}

// Use the managed, pinned inner-equality subset. The driver scans the small
// dimension under the same statement snapshot and supplies its typed values.
// The module joins the already-resolved winning fact HASHes before IPC.
func (e *executor) tryArrowComputeJoin(ctx context.Context, jp *joinPlan, views []*tableMeta, wps []wherePlan, need map[string]bool, params []Value) ([]map[string]Value, bool, error) {
	if ctx.Value(arrowComputeKey{}) == nil || ctx.Value(arrowHashScanKey{}) == nil || len(jp.items) != 2 ||
		len(jp.merged) != 0 || e.gpu != nil || e.retained != nil {
		return nil, false, nil
	}
	for i, item := range jp.items {
		if !managedRowIDTable(views[i]) || i == 0 && !views[i].SnapshotOverlay || len(views[i].PendingCleanup) != 0 ||
			need[item.tag] || item.natural || item.lateral != nil || len(item.extra) != 0 || len(item.using) != 0 || item.comma {
			return nil, false, nil
		}
	}
	buildItem := jp.items[1]
	if buildItem.kind != "" && buildItem.kind != "INNER" || wps[0].keys != nil {
		return nil, false, nil
	}
	on, ok := buildItem.on.(*Binary)
	if !ok || on.Op != "=" || on.nested {
		return nil, false, nil
	}
	left, leftOK := arrowComputeColumn(on.L)
	right, rightOK := arrowComputeColumn(on.R)
	if !leftOK || !rightOK {
		return nil, false, nil
	}
	if _, ok := arrowIntegerField(views[0], left.Name); !ok {
		left, right = right, left
	}
	leftKey, leftOK := arrowIntegerField(views[0], left.Name)
	rightKey, rightOK := arrowIntegerField(views[1], right.Name)
	if !leftOK || !rightOK {
		return nil, false, nil
	}

	var fields []string
	addField := func(field string) int {
		i := slices.Index(fields, field)
		if i < 0 {
			i = len(fields)
			fields = append(fields, field)
		}
		return i
	}
	join := &arrowComputeJoin{Field: addField(leftKey.field())}
	filters, ok := bindArrowComputeFilter(arrowWherePredicate(wps[0]), params, func(name string) (int, bool) {
		col, ok := arrowIntegerField(views[0], name)
		if !ok {
			return 0, false
		}
		return addField(col.field()), true
	})
	if !ok {
		return nil, false, nil
	}
	plan := arrowComputePlan{Filters: filters, Join: join}
	var output, dimension []columnMeta
	for i, meta := range views {
		for _, col := range meta.scanColumns() {
			if !need[col.Name] {
				continue
			}
			if !col.Type.Kind.isInteger() || col.MissingThrough != 0 {
				return nil, false, nil
			}
			output = append(output, col)
			if i == 0 {
				plan.Projection = append(plan.Projection, addField(col.field()))
			} else {
				dimension = append(dimension, col)
			}
		}
	}
	if len(output) == 0 || len(output) != len(need) || len(output) > arrowHashScanFields ||
		len(fields)+2 > arrowHashScanFields || len(dimension) > 32 {
		return nil, false, nil
	}
	for i := range dimension {
		plan.Projection = append(plan.Projection, len(fields)+i)
	}
	join.ValueFields = len(dimension)

	dimensionNeed := map[string]bool{rightKey.Name: true}
	for _, col := range dimension {
		dimensionNeed[col.Name] = true
	}
	_, build, err := e.scanJoinItem(ctx, buildItem, scanRequest{
		meta: views[1], where: wps[1], need: dimensionNeed, limit: &[2]int64{0, arrowJoinBuildRows + 1},
	}, params)
	if err != nil {
		return nil, true, err
	}
	if len(build) > arrowJoinBuildRows {
		return nil, false, nil
	}
	seen := make(map[int64]bool, len(build))
	join.Rows = make([]arrowComputeJoinRow, 0, len(build))
	for _, row := range build {
		key, present := row[rightKey.Name]
		if !present {
			return nil, false, nil
		}
		if key.Null {
			continue
		}
		if seen[key.I] {
			// More than one dimension match requires the general SQL join.
			return nil, false, nil
		}
		seen[key.I] = true
		values := make([]*int64, len(dimension))
		for i, col := range dimension {
			v, present := row[col.Name]
			if !present {
				return nil, false, nil
			}
			if !v.Null {
				values[i] = &v.I
			}
		}
		join.Rows = append(join.Rows, arrowComputeJoinRow{Key: key.I, Values: values})
	}
	if len(join.Rows) == 0 {
		return nil, true, nil
	}
	wp := wps[0]
	wp.original, wp.residual = nil, nil
	it, err := e.openScan(ctx, scanRequest{meta: views[0], where: wp}, params)
	if err != nil {
		return nil, true, err
	}
	defer it.close(ctx)
	var joined []map[string]Value
	handled, err := it.computeVisibleArrowPages(ctx, fields, plan, func(record arrow.RecordBatch, keys []string) error {
		return arrowComputeRows(record, keys, len(output), func(_ int, columns []*array.Int64, row int) error {
			values := make(map[string]Value, len(output))
			for i, col := range output {
				v := nullValue(col.Type)
				if !columns[i].IsNull(row) {
					v = intValue(col.Type, columns[i].Value(row))
				}
				values[col.Name] = v
			}
			joined = append(joined, values)
			return nil
		})
	})
	if errors.Is(err, errArrowComputeUnavailable) {
		return nil, false, nil
	}
	return joined, handled, err
}
