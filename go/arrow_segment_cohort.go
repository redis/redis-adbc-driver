// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"math/big"

	"github.com/apache/arrow-adbc/go/adbc"
)

type segmentCohortLane struct {
	Filter string `json:"filter"`
	Low    int64  `json:"low"`
	High   int64  `json:"high"`
	Value  string `json:"value,omitempty"`
	Sum    bool   `json:"sum"`
	scale  int32
}

func (e *executor) scanSegmentCohort(ctx context.Context, c *scalarCohort) (bool, error) {
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentCohort || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_COHORT") ||
		c.meta.SnapshotOverlay || len(c.meta.SnapshotSegments) != 0 {
		return false, nil
	}
	p := c.meta.SnapshotArrow
	if p == nil || p.Data != snapshotDataID(c.meta.prefix()) {
		return false, nil
	}
	lanes := make([]segmentCohortLane, len(c.lanes))
	for i, lane := range c.lanes {
		if lane.predicate == nil || len(lane.predicate.fields) != 1 {
			return false, nil
		}
		filter, ok := c.meta.column(lane.predicate.fields[0])
		if !ok {
			return false, nil
		}
		if scale, present := p.columnScale(filter.field()); !present || scale != 0 {
			return false, nil
		}
		lo, hi, ok := bindManagedArrowRange(c.meta, filter.field(), lane.sq.plan.sel.Where, e.params)
		if !ok {
			return false, nil
		}
		spec := segmentCohortLane{Filter: filter.field(), Low: lo, High: hi, Sum: lane.acc.sum != nil}
		if !lane.fn.Star {
			input, ok := c.meta.column(lane.input)
			if !ok || input.Encoding != "" || input.MissingThrough != 0 {
				return false, nil
			}
			scale, present := p.columnScale(input.field())
			if !present || scale != input.Type.Scale {
				return false, nil
			}
			spec.Value, spec.scale = input.field(), scale
		}
		lanes[i] = spec
	}
	pages, err := p.selectPages(*c.meta.SnapshotRows, func(page arrowSegmentBounds) bool {
		for _, lane := range lanes {
			if lane.Filter == p.Filter {
				if page.HasFilter && page.Min <= lane.High && page.Max >= lane.Low {
					return true
				}
			} else if bounds, ok := page.IntegerBounds[lane.Filter]; !ok || bounds.Min <= lane.High && bounds.Max >= lane.Low {
				return true
			}
		}
		return false
	})
	if err != nil {
		return true, err
	}
	encoded, err := json.Marshal(lanes)
	if err != nil || len(encoded) > 8192 {
		return false, nil
	}
	states := make([]segmentDateState, len(lanes))
	for start := 0; start < len(pages); start += 4 {
		end := min(start+4, len(pages))
		args := []any{"ARROW.SEGMENT.COHORT", string(encoded)}
		var scanned int
		for _, index := range pages[start:end] {
			args = append(args, arrowSegmentKey(c.meta.prefix(), index))
			scanned += p.Pages[index].Rows
		}
		reply, err := e.store.client.Do(ctx, args...).Slice()
		if err != nil {
			if automaticSegmentDenied(ctx, err) ||
				err.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" ||
				err.Error() == "ERR Arrow segment worker queue is full" {
				return false, nil
			}
			return true, arrowHashReadError(ctx, "ARROW.SEGMENT.COHORT", err)
		}
		if len(reply) != 2 || reply[0] != int64(scanned) {
			return true, errorf(adbc.StatusInvalidData, "invalid Arrow cohort page")
		}
		partials, ok := reply[1].([]any)
		if !ok || len(partials) != len(lanes) {
			return true, errorf(adbc.StatusInvalidData, "invalid Arrow cohort lanes")
		}
		for i, raw := range partials {
			if !mergeSegmentCohortPartial(&states[i], raw, scanned, !lanes[i].Sum) {
				return true, errorf(adbc.StatusInvalidData, "invalid Arrow cohort partial state")
			}
		}
	}
	if err := c.scope.pin.valid(ctx); err != nil {
		return true, err
	}
	for i, lane := range c.lanes {
		state := &states[i]
		lane.acc.count = state.count
		if lane.acc.sum != nil {
			lane.acc.sum.n = state.count
			lane.acc.sum.scale = lanes[i].scale
			lane.acc.sum.exp = -int(lanes[i].scale)
			lane.acc.sum.sum.Set(&state.sum)
		}
	}
	e.diagnostics.setPhase("managed_arrow_segment_cohort")
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedCohortPages.Add(int64(len(pages)))
		metrics.managedSegmentSkipped.Add(int64(len(p.Pages) - len(pages)))
	}
	return true, nil
}

func mergeSegmentCohortPartial(state *segmentDateState, raw any, scanned int, countOnly bool) bool {
	pair, ok := raw.([]any)
	if !ok || len(pair) != 2 {
		return false
	}
	count, countOK := pair[0].(int64)
	text, textOK := pair[1].(string)
	if !countOK || !textOK || count < 0 || count > int64(scanned) || len(text) > 40 {
		return false
	}
	var sum big.Int
	if _, ok := sum.SetString(text, 10); !ok || (countOnly || count == 0) && sum.Sign() != 0 {
		return false
	}
	state.count += count
	state.sum.Add(&state.sum, &sum)
	return true
}
