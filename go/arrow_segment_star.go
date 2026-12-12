// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"os"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

type arrowSegmentStarPlan struct {
	Fields    []string          `json:"fields"`
	Lookups   []arrowStarLookup `json:"lookups"`
	Aggregate arrowFixedPlan    `json:"aggregate"`
}

func (e *executor) managedSegmentStarEnabled() bool {
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.segmentStar && os.Getenv("REDIS_ARROW_MANAGED_SEGMENTS") == "1" &&
		os.Getenv("REDIS_ARROW_SEGMENT_STAR_JOIN") == "1"
}

// Positive IN on either side of an inner integer equality selects the same
// prepared lookup keys. NULL keys and unknown membership cannot pass WHERE.
func segmentStarMembership(sq *Subquery, types map[string]ColType) bool {
	ref, ok := sq.X.(*ColumnRef)
	return ok && ref.Outer == 0 && ref.whole == nil && types[ref.Name].Kind.isInteger() &&
		sq.Kind == SubqueryIn && !sq.Not && !sq.correlated && sq.plan != nil && len(sq.plan.items) == 1 &&
		sq.plan.items[0].typ.Kind.isInteger()
}

func segmentStarConstant(x Expr, env *evalEnv) Expr {
	ref, op, other, ok := comparison(x)
	if !ok || !isConstantTree(other) {
		return x
	}
	if _, literal := other.(*Literal); literal {
		return x
	}
	if v, err := env.eval(other); err == nil {
		return &Binary{Op: op, L: ref, R: &Literal{V: v}}
	}
	return x
}

func (e *executor) filterSegmentStarLookup(ctx context.Context, memberships []*Subquery, used []bool,
	env *evalEnv, factKey, dimKey string, keys map[int64][]*string) error {
	for i, sq := range memberships {
		ref := sq.X.(*ColumnRef)
		if ref.Name != factKey && ref.Name != dimKey {
			continue
		}
		rows, err := e.subqueryRows(ctx, sq, env)
		if err != nil {
			return err
		}
		// The subquery is typed as one integer column. Use the normal IN
		// set so duplicates and NULLs have the same meaning as the evaluator.
		set := e.cachedInSet(sq, rows)
		for key := range keys {
			if found, _ := set.contains(intValue(ColType{Kind: KindInt64}, key)); !found {
				delete(keys, key)
			}
		}
		used[i] = true
	}
	return nil
}

func (e *executor) managedSegmentStar(ctx context.Context, fact *tableMeta, bound arrowFixedBinding,
	lookups []arrowStarLookup, aggs []*Func, types map[string]ColType, env *evalEnv) ([]aggGroup, bool, error) {
	if !e.managedSegmentStarEnabled() ||
		!e.scalarCohortSource(ctx, fact) || fact.SnapshotOverlay || len(fact.SnapshotSegments) != 0 {
		return nil, false, nil
	}
	p := fact.SnapshotArrow
	if p == nil || p.Data != snapshotDataID(fact.prefix()) {
		return nil, false, nil
	}
	for _, lookup := range lookups {
		if len(lookup.Rows) == 0 {
			if len(bound.groups) == 0 {
				return nil, false, nil
			}
			return nil, true, snapshotOf(ctx).pin.valid(ctx)
		}
	}
	lo, hi, ok := managedSegmentStarBounds(p, bound, lookups)
	if !ok {
		return nil, false, nil
	}
	pages, err := p.overlappingPages(*fact.SnapshotRows, lo, hi)
	if err != nil {
		return nil, true, err
	}
	snapshot := snapshotOf(ctx)
	return e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if len(pages) == 0 {
			return true, snapshot.pin.valid(ctx)
		}
		wire := e.store.arrowHashConnection(ctx, nil)
		if wire == nil {
			return false, nil
		}
		payload, err := json.Marshal(arrowSegmentStarPlan{Fields: bound.fields, Lookups: lookups, Aggregate: bound.spec})
		if err != nil || len(payload) > 256*1024 {
			return false, nil
		}
		token := snapshotID()
		first := arrowSegmentKey(fact.prefix(), pages[0])
		n, err := e.store.redis(ctx).Do(ctx, "ARROW.SEGMENT.STAR.PLAN", first, token, payload).Int64()
		if err != nil {
			if err.Error() == "ERR Arrow segment star plan unavailable" {
				return false, nil
			}
			return true, arrowHashReadError(ctx, "ARROW.SEGMENT.STAR.PLAN", err)
		}
		if n != 1 {
			return true, errorf(adbc.StatusInvalidData, "invalid Arrow segment plan acknowledgement")
		}
		e.diagnostics.setPhase("managed_arrow_segment_star_aggregate")
		for start := 0; start < len(pages); start += 4 {
			end := min(start+4, len(pages))
			last := "0"
			if end == len(pages) {
				last = "1"
			}
			args := []string{"ARROW.SEGMENT.STAR", token, last}
			inputs := 0
			for _, i := range pages[start:end] {
				args = append(args, arrowSegmentKey(fact.prefix(), i))
				inputs += p.Pages[i].Rows
			}
			replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, r io.Reader) error {
				batch, err := readArrowComputePage(r)
				if err != nil {
					return err
				}
				defer batch.Release()
				if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
					m.managedStarReturnedGroups.Add(batch.NumRows())
				}
				return consume(batch, inputs)
			})
			if err == nil {
				err = replies[0].err
			}
			if err != nil {
				switch err.Error() {
				case "ERR Arrow segment star plan unavailable", "ERR Arrow HASH aggregate value exceeds fixed-point budget", "ERR Arrow segment worker queue is full":
					return false, nil
				}
				return true, arrowHashReadError(ctx, "ARROW.SEGMENT.STAR", err)
			}
		}
		if err := snapshot.pin.valid(ctx); err != nil {
			return true, err
		}
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedStarPlans.Add(1)
			m.managedStarPages.Add(int64(len(pages)))
			m.managedSegmentSkipped.Add(int64(len(p.Pages) - len(pages)))
		}
		return true, nil
	})
}

func managedSegmentStarBounds(p *arrowSegmentProjection, bound arrowFixedBinding, lookups []arrowStarLookup) (int64, int64, bool) {
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	synthetic := make([]bool, len(bound.fields))
	bounded := false
	for _, lookup := range lookups {
		for _, slot := range lookup.Outputs {
			synthetic[slot] = true
		}
		if bound.fields[lookup.Key] != p.Filter || len(lookup.Rows) == 0 {
			continue
		}
		a, b := int64(math.MaxInt64), int64(math.MinInt64)
		for day := range lookup.Rows {
			a, b = min(a, day), max(b, day)
		}
		lo, hi = max(lo, a), min(hi, b)
		bounded = true
	}
	for _, slot := range bound.spec.Groups {
		if !synthetic[slot] {
			return 0, 0, false
		}
	}
	for i, name := range bound.fields {
		if synthetic[i] {
			continue
		}
		scale := bound.spec.Scales[i]
		if scale == nil {
			return 0, 0, false
		}
		switch {
		case name == p.Filter || name == p.Value || p.Group != "" && name == p.Group:
			if *scale != 0 {
				return 0, 0, false
			}
		case p.Price != "" && name == p.Price:
			if *scale != p.PriceScale {
				return 0, 0, false
			}
		default:
			return 0, 0, false
		}
	}
	return lo, hi, bounded
}
