// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const compactDistinctAntiWidth = 3
const compactDistinctAntiTextBytes = 2 << 20

type compactDistinctAntiContextKey struct{}

type compactDistinctAntiCapture struct {
	plan    *selectPlan
	columns []columnMeta
	key     columnMeta
	blocked map[int64]bool
	count   *Func
	finish  *compactDistinctAntiFinish
}

func bindCompactDistinctAnti(ctx context.Context, plan *selectPlan, columns []columnMeta, key columnMeta, blocked map[int64]bool, count *Func) *compactDistinctAntiCapture {
	if plan == nil || !arrowProfileOptimization(ctx, "REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI") ||
		len(columns) == 0 || len(columns) > compactDistinctAntiWidth {
		return nil
	}
	for _, col := range columns {
		if !col.Type.Kind.isInteger() && col.Type.Kind != KindDate &&
			!(col.Type.Kind == KindString && !col.Type.Fixed && col.Type.Collation == "") {
			return nil
		}
	}
	return &compactDistinctAntiCapture{plan: plan, columns: columns, key: key, blocked: blocked, count: count}
}

type compactDistinctAntiGroupKey struct {
	values [compactDistinctAntiWidth]int64
	nulls  uint8
}

type compactDistinctAntiTuple struct {
	group        int
	supplier     int64
	nullSupplier bool
}

type compactDistinctAntiGroup struct {
	key          compactDistinctAntiGroupKey
	supplier     int64
	count        int64
	nullSupplier bool
	emitted      bool
}

type compactDistinctAntiState struct {
	groups    []compactDistinctAntiGroup
	groupIDs  map[compactDistinctAntiGroupKey]int
	rawTuples map[compactDistinctAntiTuple]struct{}
	ordered   []int
	strings   []string
	stringIDs map[string]int64
	textBytes int
	distinct  int64
}

func (c *compactDistinctAntiCapture) run(ctx context.Context, plan *selectPlan, bound arrowFixedBinding, aggs []*Func,
	read func(func(arrow.RecordBatch, int) error) (bool, error),
) ([]aggGroup, bool, error) {
	if c.plan != plan || len(aggs) != 1 || aggs[0].Name != "COUNT" || !aggs[0].Star ||
		len(bound.types) != 1 || len(bound.groups) != len(c.columns)+1 {
		return nil, false, nil
	}
	for i, group := range bound.groups {
		expected := c.key
		if i < len(c.columns) {
			expected = c.columns[i]
		}
		if group.Name != expected.Name || group.Type != expected.Type {
			return nil, false, nil
		}
	}
	state := compactDistinctAntiState{
		groupIDs:  make(map[compactDistinctAntiGroupKey]int),
		rawTuples: make(map[compactDistinctAntiTuple]struct{}),
		stringIDs: make(map[string]int64),
	}
	used, err := read(func(batch arrow.RecordBatch, rows int) error {
		return state.read(ctx, c.blocked, bound, batch, rows)
	})
	if errors.Is(err, errArrowFixedBudget) {
		return nil, false, nil
	}
	if !used || err != nil {
		return nil, used, err
	}
	var started time.Time
	if c.finish != nil && c.finish.metrics != nil {
		started = time.Now()
	}
	if c.finish != nil && c.finish.enabled {
		rows, err := c.finish.buildRows(ctx, &state, c.columns)
		if err != nil {
			return nil, true, err
		}
		c.finish.rows = rows
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.compactDistinctAntiFinishPlans.Add(1)
			m.compactDistinctAntiFinishRows.Add(int64(len(rows)))
		}
		if c.finish.metrics != nil {
			c.finish.metrics.compactDistinctAntiOutputNanos.Add(time.Since(started).Nanoseconds())
		}
		c.record(ctx, &state)
		return nil, true, nil
	}
	result := make([]aggGroup, 0, len(state.ordered))
	for i, id := range state.ordered {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		g := state.groups[id]
		rep := make(map[string]Value, len(c.columns)+1)
		for j, col := range c.columns {
			rep[col.Name] = state.groupValue(&g, j, col)
		}
		rep[c.key.Name] = nullValue(c.key.Type)
		if !g.nullSupplier {
			rep[c.key.Name] = intValue(c.key.Type, g.supplier)
		}
		result = append(result, aggGroup{
			rep: rep, results: map[*Func]Value{c.count: intValue(typeInt64, g.count)},
		})
	}
	if c.finish != nil && c.finish.metrics != nil {
		c.finish.legacyUsed = true
		c.finish.legacyMaterialized = time.Since(started)
	}
	c.record(ctx, &state)
	return result, true, nil
}

func (c *compactDistinctAntiCapture) record(ctx context.Context, state *compactDistinctAntiState) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.projectedDistinctAntiGroups.Add(int64(len(state.rawTuples)))
		m.compactProjectedDistinctAntiPlans.Add(1)
		m.streamedDistinctKeys.Add(state.distinct)
	}
}

func (s *compactDistinctAntiState) groupValue(group *compactDistinctAntiGroup, slot int, col columnMeta) Value {
	if group.key.nulls&(1<<slot) != 0 {
		return nullValue(col.Type)
	}
	value := group.key.values[slot]
	if col.Type.Kind == KindString {
		return Value{T: col.Type, S: s.strings[value]}
	}
	return intValue(col.Type, value)
}

func (s *compactDistinctAntiState) read(ctx context.Context, blocked map[int64]bool, bound arrowFixedBinding, batch arrow.RecordBatch, rows int) error {
	columns, err := bound.partialColumns(batch, rows)
	if err != nil {
		return err
	}
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	last := len(bound.groups) - 1
	supplier := columns.keys[last]
	counts, values := columns.counts[0], columns.values[0]
	limit := max(arrowFixedGroupLimit, bound.groupLimit)
	for row := range int(batch.NumRows()) {
		if err := fixedJoinCheckpoint(ctx, row); err != nil {
			return err
		}
		if n := counts.Value(row); counts.IsNull(row) || n < 0 || n > int64(rows) || !values.IsNull(row) {
			return invalid
		}
		var key compactDistinctAntiGroupKey
		for i, column := range columns.keys[:last] {
			if column.IsNull(row) {
				key.nulls |= 1 << i
				continue
			}
			raw, typ := column.Value(row), bound.groups[i].Type
			if typ.Kind == KindString {
				id, found := s.stringIDs[string(raw)]
				if !found {
					if len(raw) > compactDistinctAntiTextBytes-s.textBytes {
						return errArrowFixedBudget
					}
					text := string(raw)
					id = int64(len(s.strings))
					s.stringIDs[text] = id
					s.strings = append(s.strings, text)
					s.textBytes += len(text)
				}
				key.values[i] = id
			} else {
				v, err := decodeStored(string(raw), typ)
				if err != nil {
					return invalid
				}
				key.values[i] = v.I
			}
		}
		tuple := compactDistinctAntiTuple{nullSupplier: supplier.IsNull(row)}
		if !tuple.nullSupplier {
			v, err := decodeStored(string(supplier.Value(row)), bound.groups[last].Type)
			if err != nil {
				return invalid
			}
			tuple.supplier = v.I
		}
		id, present := s.groupIDs[key]
		if !present {
			id = len(s.groups)
		}
		tuple.group = id
		if _, duplicate := s.rawTuples[tuple]; duplicate {
			continue
		}
		// Count raw tuples before applying NOT IN and keep the original
		// native group budget, even when a tuple cannot reach the result.
		if len(s.rawTuples) == limit {
			return errArrowFixedBudget
		}
		s.rawTuples[tuple] = struct{}{}
		if !present {
			s.groupIDs[key] = id
			s.groups = append(s.groups, compactDistinctAntiGroup{key: key})
		}
		if len(blocked) != 0 && (tuple.nullSupplier || blocked[tuple.supplier]) {
			continue
		}
		g := &s.groups[id]
		if !g.emitted {
			g.emitted = true
			g.supplier, g.nullSupplier = tuple.supplier, tuple.nullSupplier
			s.ordered = append(s.ordered, id)
		}
		if !tuple.nullSupplier {
			g.count++
			s.distinct++
		}
	}
	return nil
}
