// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

const maxSnowflakeCrossProbeRows = 1 << 19

type snowflakeCrossProbe struct {
	source, target int
	sourceKey      *storedCol
	chains         map[[2]int64]starChain
	next           []int32
}

// A fact's singleton match in one dimension fixes its cross-equality key,
// even if the other dimension is visited first. Split a fanout-heavy
// target's original integer key by that additional key. The new chains keep
// the original insertion order and the full residual still checks the join.
func (s *starShape) bindSnowflakeCrossProbe(ctx context.Context) error {
	if !s.snowflake || !arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_CROSS_KEY_PROBE") {
		return nil
	}
	var best *snowflakeCrossProbe
	var targetKey, targetCross *storedCol
	for _, edge := range s.crossKeys {
		for _, k := range [][2]int{{edge.a, edge.b}, {edge.b, edge.a}} {
			source, target := &s.dims[k[0]], &s.dims[k[1]]
			if source.outer || target.outer || source.rows == nil || target.rows == nil ||
				len(target.factCols) != 1 || len(target.dimCols) != 1 || target.rows.n > maxSnowflakeCrossProbeRows ||
				target.rows.live < 512 || target.rows.live < 2*target.rows.keys() ||
				best != nil && target.rows.live <= s.dims[best.target].rows.live {
				continue
			}
			from, to := edge.aCol, edge.bCol
			if k[0] == edge.b {
				from, to = to, from
			}
			fromCol, toCol := source.rows.column(from), target.rows.column(to)
			key := target.rows.column(target.dimCols[0])
			if !columnarSnowflakeInteger(fromCol) || !columnarSnowflakeInteger(toCol) || !columnarSnowflakeInteger(key) {
				continue
			}
			best = &snowflakeCrossProbe{source: k[0], target: k[1], sourceKey: fromCol}
			targetKey, targetCross = key, toCol
		}
	}
	if best == nil {
		return nil
	}
	rows := s.dims[best.target].rows
	best.next = make([]int32, rows.n)
	best.chains = make(map[[2]int64]starChain, rows.keys())
	var err error
	rows.each(func(row int) bool {
		if err = cancelled(ctx); err != nil {
			return false
		}
		if rowBit(targetCross.absent, row) || rowBit(targetCross.null, row) || rowBit(targetKey.absent, row) || rowBit(targetKey.null, row) {
			return true
		}
		key := [2]int64{targetKey.ints[row], targetCross.ints[row]}
		chain, ok := best.chains[key]
		i := int32(row)
		best.next[i] = -1
		if ok {
			best.next[chain.tail] = i
			chain.tail = i
		} else {
			chain = starChain{head: i, tail: i}
		}
		best.chains[key] = chain
		return true
	})
	if err != nil {
		return err
	}
	s.columnarCrossProbe = best
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.snowflakeCrossKeyBuildRows.Add(int64(rows.live))
	}
	return nil
}

func columnarSnowflakeInteger(col *storedCol) bool {
	return col != nil && col.kind == colInts && col.t.Kind.isInteger() && col.t.Alias == ""
}
