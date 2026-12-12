// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

type segmentFusionKey struct{}
type segmentFusionModeKey struct{}

type segmentFusionMode int

const (
	segmentFusionSet segmentFusionMode = iota + 1
	segmentFusionAverage
)

type segmentDateReduction struct {
	Lookup   int `json:"lookup"`
	Quantity int `json:"quantity"`
	Price    int `json:"price"`
}

type segmentDateKey struct{ generation, dates string }

type segmentDateState struct {
	count int64
	sum   big.Int
}

type segmentFusionCache struct {
	mu      sync.Mutex
	state   map[segmentDateKey]*segmentDateState
	pending atomic.Int32
}

func withSegmentFusion(ctx context.Context) context.Context {
	if !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_CTE_FUSION") {
		return ctx
	}
	return context.WithValue(ctx, segmentFusionKey{}, &segmentFusionCache{})
}

// A distinct scan collects a second partial only while a deferred segment
// average can use it. An independent set query needs only its grouped result.
func (f *segmentFusionCache) registerAverage() func() {
	f.pending.Add(1)
	return sync.OnceFunc(func() { f.pending.Add(-1) })
}

func (f *segmentFusionCache) load(key segmentDateKey) *segmentDateState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state[key]
}

func (f *segmentFusionCache) save(key segmentDateKey, state *segmentDateState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.state) < 8 {
		if f.state == nil {
			f.state = make(map[segmentDateKey]*segmentDateState)
		}
		f.state[key] = state
	}
}

// Match the exact selected date-key set, not merely the min/max used for
// segment pruning. The physical generation also fixes the projected fields.
func newSegmentDateKey(generation string, rows map[int64][]*string) segmentDateKey {
	dates := make([]int64, 0, len(rows))
	for date := range rows {
		dates = append(dates, date)
	}
	slices.Sort(dates)
	packed := make([]byte, 0, len(dates)*8)
	for _, date := range dates {
		packed = binary.LittleEndian.AppendUint64(packed, uint64(date))
	}
	return segmentDateKey{generation: generation, dates: string(packed)}
}

func (s *segmentDateState) add(meta arrow.Metadata, rows int) error {
	nText, foundCount := meta.GetValue("redis.arrow.date_count")
	sumText, foundSum := meta.GetValue("redis.arrow.date_sum")
	n, countErr := strconv.ParseInt(nText, 10, 64)
	var v big.Int
	_, parsed := v.SetString(sumText, 10)
	if !foundCount || !foundSum || countErr != nil || n < 0 || n > int64(rows) ||
		len(sumText) > 40 || !parsed || n == 0 && v.Sign() != 0 {
		return errorf(adbc.StatusInvalidData, "invalid Arrow segment date reduction")
	}
	s.count += n
	s.sum.Add(&s.sum, &v)
	return nil
}

func segmentFusionDateLookup(p *arrowSegmentProjection, b arrowFixedBinding, lookups []arrowStarLookup) int {
	if p.Price == "" || p.Group == "" || len(b.spec.Filters) != 0 {
		return -1
	}
	for i, lookup := range lookups {
		if b.fields[lookup.Key] == p.Filter && len(lookup.Outputs) == 0 {
			if len(lookups) == 1 || len(lookups) == 2 && b.fields[lookups[1-i].Key] == p.Group {
				return i
			}
		}
	}
	return -1
}

func bindSegmentDateReduction(p *arrowSegmentProjection, b *arrowFixedBinding, date int) *segmentDateReduction {
	if len(b.groups) == 0 || len(b.spec.Reductions) != 1 ||
		b.spec.Reductions[0].Op != "count" || b.spec.Reductions[0].Input != nil {
		return nil
	}
	slot := func(field string, scale int32) int {
		if i := slices.Index(b.fields, field); i >= 0 {
			return i
		}
		b.fields = append(b.fields, field)
		b.spec.Scales = append(b.spec.Scales, &scale)
		return len(b.fields) - 1
	}
	return &segmentDateReduction{Lookup: date, Quantity: slot(p.Value, 0), Price: slot(p.Price, p.PriceScale)}
}

func segmentDateAverageMatches(p *arrowSegmentProjection, b arrowFixedBinding, lookups []arrowStarLookup) bool {
	r := b.spec.Reductions
	if len(lookups) != 1 || len(b.groups) != 0 || len(r) != 2 || r[0].Op != "sum" || r[1].Op != "count" {
		return false
	}
	for _, red := range r {
		x := red.Input
		if x == nil || x.Op != "mul" || x.Left == nil || x.Right == nil ||
			x.Left.Op != "field" || x.Right.Op != "field" || x.Left.Field == nil || x.Right.Field == nil {
			return false
		}
		l, r := b.fields[*x.Left.Field], b.fields[*x.Right.Field]
		if !((l == p.Value && r == p.Price) || (l == p.Price && r == p.Value)) {
			return false
		}
	}
	return true
}
