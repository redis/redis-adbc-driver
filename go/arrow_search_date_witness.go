// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
)

const searchDateWitnessMaxKeys = 8192
const searchDateWitnessKeyLimit = 1_000_000_000_000

// A published single-generation Search index can narrow a pure EXISTS by
// exact integer keys before comparing the two numeric DATE attributes.
// Return nil for any unsupported or incomplete probe so the caller can use
// the projected witness path. No partial key set escapes.
func (e *executor) readSearchDateWitnesses(ctx context.Context, witness semiWitnessPlan,
	rows []map[string]Value, outerKey string,
) map[int64]semiWitnessRange {
	if os.Getenv("REDIS_ARROW_SEARCH_DATE_WITNESS") != "1" || witness.key != witness.witness ||
		witness.filter == nil || len(rows) > searchDateWitnessMaxKeys {
		return nil
	}
	m := witness.sq.semi.plan.meta
	if !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 {
		return nil
	}
	var key, left, right columnMeta
	for _, c := range m.Columns {
		field := c.field()
		if !c.Indexed || !simpleName(field) || c.MissingThrough != 0 || c.Encoding != "" || !c.inPipeline() {
			continue
		}
		if field == witness.key && c.Type.Kind.isInteger() {
			key = c
		}
		if c.Type.Kind == KindDate && loadsExactly(c) {
			if field == witness.filter.Left {
				left = c
			}
			if field == witness.filter.Right {
				right = c
			}
		}
	}
	if key.Name == "" || left.Name == "" || right.Name == "" {
		return nil
	}
	op := witness.filter.Op
	switch op {
	case "=":
		op = "=="
	case "<>":
		op = "!="
	case "<", "<=", ">", ">=":
	default:
		return nil
	}

	wanted := make(map[int64]struct{})
	keys := make([]int64, 0, len(rows))
	lo, hi := intRange(key.Type.Kind)
	for _, row := range rows {
		v := row[outerKey]
		if v.Null {
			continue
		}
		if !v.T.Kind.isInteger() || v.I <= -searchDateWitnessKeyLimit || v.I >= searchDateWitnessKeyLimit ||
			v.I < lo || v.I > hi {
			return nil
		}
		if _, ok := wanted[v.I]; !ok {
			wanted[v.I] = struct{}{}
			keys = append(keys, v.I)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// This validates the index and its row directory against the same
	// immutable snapshot used for the authoritative Arrow projection.
	if err := e.store.validateSnapshotTable(ctx, m); err != nil {
		return nil
	}
	slices.Sort(keys)
	maxKeys, err := e.keyUnionLimit(ctx, m, key)
	if err != nil {
		return nil
	}
	caps, err := e.store.snapshotSortCap(ctx, m.index(), e.store.paginationCaps(ctx, m.index()))
	if err != nil || caps[1] < 2 {
		return nil
	}
	maxKeys = int(min(int64(maxKeys), caps[1]-1))
	predicate := fmt.Sprintf("exists(@%s) && exists(@%s) && (@%s %s @%s)",
		left.field(), right.field(), left.field(), op, right.field())
	countField := "__witness_count"
	if key.field() == countField {
		countField += "_"
	}
	result := make(map[int64]semiWitnessRange)
	var batches int64
	for batch := range slices.Chunk(keys, maxKeys) {
		values := make([]Value, len(batch))
		for i, id := range batch {
			values[i] = intValue(key.Type, id)
		}
		query, ok, mirrored, err := e.keyUnionQuery(ctx, m, key, values)
		if err != nil || !ok || query == "" || (len(batch) > maxUnionTerms && !mirrored) {
			return nil
		}
		hits, err := e.store.aggregate(ctx, &aggRequest{
			index: m.index(), query: query, width: 2,
			groupBy: []any{"FILTER", predicate, "GROUPBY", 1, "@" + key.field(), "REDUCE", "COUNT", 0, "AS", countField},
			limit:   &[2]int64{0, int64(len(batch) + 1)},
		})
		if err != nil || len(hits) > len(batch) {
			return nil
		}
		for _, hit := range hits {
			id, err := strconv.ParseInt(hit[key.field()], 10, 64)
			count, countErr := strconv.ParseInt(hit[countField], 10, 64)
			_, requested := slices.BinarySearch(batch, id)
			_, repeated := result[id]
			if err != nil || countErr != nil || count <= 0 || count > *m.SnapshotRows || !requested || repeated {
				return nil
			}
			result[id] = semiWitnessRange{min: id, max: id}
		}
		batches++
	}
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.segmentSearchWitnessBatches.Add(batches)
		m.segmentSearchWitnessKeys.Add(int64(len(keys)))
	}
	return result
}
