// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const decimalCohortDistinctLimit = 4096

type decimalCohortState struct {
	count  int64
	sum    big.Int
	values map[int64]struct{}
}

func (e *executor) derivedDecimalCohort(ctx context.Context, sel *SelectStmt, plan *selectPlan) ([][]Value, bool, error) {
	cohort, _ := ctx.Value(decimalCohortKey{}).(*decimalCohort)
	if cohort == nil || cohort.skipped {
		return nil, false, nil
	}
	index := slices.Index(cohort.members, sel)
	if index < 0 {
		return nil, false, nil
	}
	meta := plan.meta
	if len(plan.items) != 3 || !plan.aggregate || !e.scalarCohortSource(ctx, meta) ||
		meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || meta.SnapshotArrow == nil ||
		meta.SnapshotArrow.Data != snapshotDataID(meta.prefix()) || *meta.SnapshotRows > 1024*1024 {
		cohort.skipped = true
		return nil, false, nil
	}
	descriptor, err := json.Marshal(meta)
	if err != nil {
		cohort.skipped = true
		return nil, false, nil
	}
	env := e.newEnv(ctx, meta.types(), nil)
	if cohort.states == nil {
		program, ok := bindDecimalCohort(cohort.members, meta, env)
		if !ok || index != 0 {
			cohort.skipped = true
			return nil, false, nil
		}
		states, used, err := e.readDecimalCohort(ctx, meta, program)
		if !used || err != nil {
			cohort.skipped = true
			return nil, used, err
		}
		cohort.descriptor, cohort.states = string(descriptor), states
	}
	if string(descriptor) != cohort.descriptor {
		cohort.skipped = true
		return nil, false, nil
	}
	measure, ok := decimalCohortMeasure(plan.sel, meta)
	if !ok || plan.items[1].typ != typeInt64 || plan.items[2].typ != typeInt64 {
		cohort.skipped = true
		return nil, false, nil
	}
	state := &cohort.states[index]
	fn, ok := plan.items[0].expr.(*Func)
	if !ok {
		cohort.skipped = true
		return nil, false, nil
	}
	avg := newAccumulator(fn)
	avg.count, avg.sum.n = state.count, state.count
	avg.sum.scale, avg.sum.exp = measure.Type.Scale, -int(measure.Type.Scale)
	avg.sum.sum.Set(&state.sum)
	value, err := avg.result(env, plan.items[0].typ)
	if err != nil {
		return nil, true, invalidArg(err)
	}
	return [][]Value{{value, intValue(typeInt64, state.count), intValue(typeInt64, int64(len(state.values)))}}, true, nil
}

func (e *executor) readDecimalCohort(ctx context.Context, meta *tableMeta, p decimalCohortProgram) ([]decimalCohortState, bool, error) {
	projection := meta.SnapshotArrow
	if scale, ok := projection.columnScale(p.Band); !ok || scale != 0 {
		return nil, false, nil
	}
	for _, column := range p.Decimals {
		if scale, ok := projection.columnScale(column.Name); !ok || scale != column.Scale {
			return nil, false, nil
		}
	}
	pages, err := projection.selectPages(*meta.SnapshotRows, func(page arrowSegmentBounds) bool {
		var bounds arrowSegmentIntegerBounds
		if p.Band == projection.Filter {
			if !page.HasFilter {
				return false
			}
			bounds.Min, bounds.Max = page.Min, page.Max
		} else {
			var ok bool
			bounds, ok = page.IntegerBounds[p.Band]
			if !ok {
				return true
			}
		}
		for _, lane := range p.Lanes {
			if bounds.Min <= lane.High && bounds.Max >= lane.Low {
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, true, err
	}
	body, err := json.Marshal(p)
	if err != nil || len(body) > 4096 {
		return nil, false, nil
	}
	states := make([]decimalCohortState, len(p.Lanes))
	limit := pow10(p.Decimals[p.Measure].Precision).Int64() - 1
	for start := 0; start < len(pages); start += 4 {
		var expected int
		args := []any{arrowDecimalCohortCommand, string(body)}
		for _, page := range pages[start:min(start+4, len(pages))] {
			args = append(args, arrowSegmentKey(meta.prefix(), page))
			expected += projection.Pages[page].Rows
		}
		reply, err := e.store.redis(ctx).Do(ctx, args...).Slice()
		if err != nil {
			if automaticSegmentDenied(ctx, err) || strings.HasPrefix(err.Error(), "ERR unknown command") ||
				err.Error() == "ERR Arrow segment decimal cohort distinct limit" ||
				err.Error() == "ERR Arrow segment worker queue is full" ||
				err.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" {
				return nil, false, nil
			}
			return nil, true, arrowHashReadError(ctx, arrowDecimalCohortCommand, err)
		}
		if len(reply) != 2 || reply[0] != int64(expected) {
			return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow decimal cohort page")
		}
		partials, ok := reply[1].([]any)
		if !ok || len(partials) != len(states) {
			return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow decimal cohort lanes")
		}
		for i, partial := range partials {
			ok, withinLimit := mergeDecimalCohortPartial(&states[i], partial, expected, limit)
			if !ok {
				return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow decimal cohort partial")
			}
			if !withinLimit {
				return nil, false, nil
			}
		}
	}
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedDecimalCohortScans.Add(1)
		metrics.managedDecimalCohortPages.Add(int64(len(pages)))
		metrics.managedDecimalCohortLanes.Add(int64(len(p.Lanes)))
	}
	return states, true, nil
}

func mergeDecimalCohortPartial(state *decimalCohortState, raw any, expected int, limit int64) (valid, withinLimit bool) {
	cells, ok := raw.([]any)
	if !ok || len(cells) != 3 {
		return false, false
	}
	count, countOK := cells[0].(int64)
	text, textOK := cells[1].(string)
	keys, keysOK := cells[2].(string)
	if !countOK || !textOK || !keysOK || count < 0 || count > int64(expected) || len(text) > 40 ||
		len(keys)%8 != 0 || int64(len(keys)/8) > count || len(keys)/8 > decimalCohortDistinctLimit ||
		(count == 0) != (len(keys) == 0) {
		return false, false
	}
	var sum, ceiling big.Int
	if _, ok := sum.SetString(text, 10); !ok {
		return false, false
	}
	ceiling.Mul(big.NewInt(count), big.NewInt(limit))
	if sum.CmpAbs(&ceiling) > 0 {
		return false, false
	}
	if state.values == nil {
		state.values = make(map[int64]struct{})
	}
	var previous int64
	for i := 0; i < len(keys); i += 8 {
		value := int64(binary.BigEndian.Uint64([]byte(keys[i : i+8])))
		if value < -limit || value > limit || i > 0 && value <= previous {
			return false, false
		}
		previous = value
		if _, exists := state.values[value]; !exists && len(state.values) == decimalCohortDistinctLimit {
			return true, false
		}
		state.values[value] = struct{}{}
	}
	state.count += count
	state.sum.Add(&state.sum, &sum)
	return true, true
}
