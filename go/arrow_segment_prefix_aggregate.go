// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const arrowSegmentPrefixAggregateCommand = "ARROW.SEGMENT.PREFIXAGG"

type arrowSegmentPrefixPlan struct {
	PrefixField string   `json:"prefix_field"`
	Prefixes    []string `json:"prefixes"`
	ValueField  string   `json:"value_field"`
	ValueScale  int32    `json:"value_scale"`
	Minimum     string   `json:"minimum"`
	AntiKey     string   `json:"anti_key,omitempty"`
	AntiBase    *int64   `json:"anti_base,omitempty"`
}

func (e *executor) segmentPrefixSource(ctx context.Context, m *tableMeta) bool {
	if e.store == nil {
		return false
	}
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.segmentPrefixAggregate && managedSegmentReadsAllowed(ctx) &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_AGGREGATE") &&
		e.scalarCohortSource(ctx, m) && !m.SnapshotOverlay && len(m.SnapshotSegments) == 0 &&
		m.SnapshotArrow != nil && m.SnapshotArrow.Data == snapshotDataID(m.prefix())
}

// PREFIXAGG compares an unscaled coefficient to a strict lower bound.
// Floor the threshold to input scale so fractional and negative cutoffs do
// not use SQL cast rounding. Keep the module's signed arithmetic bounded.
func prefixAggregateMinimum(value Value, scale int32) (string, bool) {
	if value.Null || (value.T.Kind == KindDecimal && value.D == nil) ||
		(!value.T.Kind.isInteger() && value.T.Kind != KindDecimal) {
		return "", false
	}
	coefficient, sourceScale, _ := asDecimal(value)
	if sourceScale < 0 || sourceScale > 38 {
		return "", false
	}
	minimum := new(big.Int).Set(coefficient)
	if scale < sourceScale {
		minimum.Div(minimum, pow10(sourceScale-scale))
	} else if scale > sourceScale {
		minimum.Mul(minimum, pow10(scale-sourceScale))
	}
	return minimum.String(), minimum.BitLen() <= 126
}

func bindSegmentPrefixPlan(m *tableMeta, prefix Expr, measure columnMeta, minimum Value) (arrowSegmentPrefixPlan, bool) {
	var out arrowSegmentPrefixPlan
	spec, ok := scanPrefixList(prefix, m.types())
	if !ok || spec.length < 1 || spec.length > 16 || len(spec.values) == 0 {
		return out, false
	}
	field, ok := arrowFixedColumn(m, spec.column)
	if !ok || field.Encoding != "" || !m.SnapshotArrow.Strings[field.field()] {
		return out, false
	}
	scale, exists := m.SnapshotArrow.columnScale(measure.field())
	if !exists || measure.Encoding != "" || measure.Type.Kind != KindDecimal ||
		measure.Type.Precision <= 0 || measure.Type.Precision > 34 ||
		scale != measure.Type.Scale || scale < 0 || scale > 18 {
		return out, false
	}
	lower, ok := prefixAggregateMinimum(minimum, scale)
	if !ok {
		return out, false
	}
	out = arrowSegmentPrefixPlan{PrefixField: field.field(), ValueField: measure.field(), ValueScale: scale, Minimum: lower}
	for text := range spec.values {
		if len(text) != spec.length {
			return arrowSegmentPrefixPlan{}, false
		}
		for _, ch := range []byte(text) {
			if ch > 127 {
				return arrowSegmentPrefixPlan{}, false
			}
		}
		out.Prefixes = append(out.Prefixes, text)
	}
	slices.Sort(out.Prefixes)
	return out, true
}

func (e *executor) segmentPrefixMeanPlan(ctx context.Context, plan *selectPlan, aggs []*Func) (arrowSegmentPrefixPlan, bool) {
	if len(aggs) != 1 || len(plan.sel.GroupBy) != 0 || plan.grouping != nil ||
		len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 || !e.segmentPrefixSource(ctx, plan.meta) {
		return arrowSegmentPrefixPlan{}, false
	}
	call := aggs[0]
	if call.Name != "AVG" || !directScalarAggregateInputs(aggs) || call.Star {
		return arrowSegmentPrefixPlan{}, false
	}
	measure, ok := arrowFixedColumn(plan.meta, call.Args[0])
	if !ok {
		return arrowSegmentPrefixPlan{}, false
	}
	var prefix Expr
	var minimum *Literal
	for _, term := range conjuncts(plan.sel.Where, nil) {
		ref, op, value, compared := comparison(term)
		literal, constant := value.(*Literal)
		if compared && op == ">" && ref.Name == measure.Name && constant && !literal.Unknown && minimum == nil {
			minimum = literal
		} else if prefix == nil {
			prefix = term
		} else {
			return arrowSegmentPrefixPlan{}, false
		}
	}
	if minimum == nil {
		return arrowSegmentPrefixPlan{}, false
	}
	return bindSegmentPrefixPlan(plan.meta, prefix, measure, minimum.V)
}

func (e *executor) managedSegmentPrefixMean(ctx context.Context, plan *selectPlan, aggs []*Func, env *evalEnv) ([]aggGroup, bool, error) {
	spec, ok := e.segmentPrefixMeanPlan(ctx, plan, aggs)
	if !ok || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_MEAN") {
		return nil, false, nil
	}
	call := aggs[0]
	states, used, err := e.readSegmentPrefixAggregate(ctx, plan.meta, spec, nil)
	if err != nil || !used {
		return nil, used, err
	}
	acc := newAccumulator(call)
	acc.sum.exp = -int(spec.ValueScale)
	acc.sum.scale = spec.ValueScale
	for i := range states {
		acc.count += states[i].count
		acc.sum.sum.Add(&acc.sum.sum, &states[i].sum)
	}
	acc.sum.n = acc.count
	resultType, err := inferType(call, plan.meta.types(), e.paramTypes)
	if err != nil {
		return nil, true, err
	}
	value, err := acc.result(env, resultType)
	if err != nil {
		return nil, true, err
	}
	return []aggGroup{{results: map[*Func]Value{call: value}}}, true, nil
}

func (e *executor) readSegmentPrefixAggregate(ctx context.Context, m *tableMeta, spec arrowSegmentPrefixPlan, bitmap []byte) ([]segmentDateState, bool, error) {
	p := m.SnapshotArrow
	pages, err := p.allPages(*m.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	plan, err := json.Marshal(spec)
	if err != nil || len(plan) > 8192 || len(bitmap) > 32768 {
		return nil, false, nil
	}
	states := make([]segmentDateState, len(spec.Prefixes))
	pin := snapshotOf(ctx).pin
	const pageCap = 4
	const pipelineCap = 4
	depth := 1
	if arrowReadOptimizationEnabled("REDIS_ARROW_PREFIX_AGGREGATE_PIPELINE") {
		depth = pipelineCap
	}
	program, mask := string(plan), string(bitmap)
	var waves int64
	for start := 0; start < len(pages); {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		pending := min(depth, (len(pages)-start+pageCap-1)/pageCap)
		var commands [pipelineCap]*goredis.Cmd
		var rowCounts [pipelineCap]int
		var pipeline goredis.Pipeliner
		if pending > 1 {
			pipeline = e.store.client.Pipeline()
		}
		for i := range pending {
			args := []any{arrowSegmentPrefixAggregateCommand, program, mask}
			end := min(start+pageCap, len(pages))
			for _, page := range pages[start:end] {
				args = append(args, arrowSegmentKey(m.prefix(), page))
				rowCounts[i] += p.Pages[page].Rows
			}
			if pipeline == nil {
				commands[i] = e.store.client.Do(ctx, args...)
			} else {
				commands[i] = pipeline.Do(ctx, args...)
			}
			start = end
		}
		var pipelineErr error
		if pipeline != nil {
			_, pipelineErr = pipeline.Exec(ctx)
		}
		waves++
		for i := range pending {
			reply, err := commands[i].Slice()
			if err != nil {
				if automaticSegmentDenied(ctx, err) || err.Error() == "ERR Arrow segment prefix aggregate unavailable" ||
					err.Error() == "ERR Arrow segment worker queue is full" || err.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" ||
					strings.HasPrefix(err.Error(), "ERR unknown command") {
					return nil, false, nil
				}
				return nil, true, arrowHashReadError(ctx, arrowSegmentPrefixAggregateCommand, err)
			}
			if !mergeSegmentPrefixPartial(states, reply, rowCounts[i]) {
				return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow segment prefix aggregate partial")
			}
		}
		if pipelineErr != nil {
			return nil, true, arrowHashReadError(ctx, arrowSegmentPrefixAggregateCommand, pipelineErr)
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	e.diagnostics.setPhase("managed_arrow_segment_prefix_aggregate")
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.segmentPrefixAggregatePages.Add(int64(len(pages)))
		metrics.segmentPrefixAggregateRows.Add(*m.SnapshotRows)
		metrics.segmentPrefixAggregateWaves.Add(waves)
		if spec.AntiBase != nil {
			metrics.segmentPrefixAntiAggregatePages.Add(int64(len(pages)))
		}
	}
	return states, true, nil
}

func mergeSegmentPrefixPartial(states []segmentDateState, reply []any, scanned int) bool {
	if len(reply) != 2 || reply[0] != int64(scanned) {
		return false
	}
	groups, ok := reply[1].([]any)
	if !ok || len(groups) > len(states) {
		return false
	}
	remaining, previous := int64(scanned), int64(-1)
	for _, raw := range groups {
		group, ok := raw.([]any)
		if !ok || len(group) != 3 {
			return false
		}
		index, indexOK := group[0].(int64)
		count, countOK := group[1].(int64)
		text, textOK := group[2].(string)
		if !indexOK || !countOK || !textOK || index <= previous || index >= int64(len(states)) ||
			count < 1 || count > remaining || len(text) < 1 || len(text) > 40 {
			return false
		}
		var sum big.Int
		if _, ok := sum.SetString(text, 10); !ok {
			return false
		}
		previous, remaining = index, remaining-count
		states[index].count += count
		states[index].sum.Add(&states[index].sum, &sum)
	}
	return true
}
