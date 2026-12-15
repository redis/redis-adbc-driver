// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
)

const windowPartitionDecimalAverageOption = "REDIS_WINDOW_PARTITION_DECIMAL_AVERAGE"

func (ws *windowSet) wholePartitionDecimalAverage(ctx context.Context, c windowCall, args [][]Value, keep []bool) bool {
	f := c.fn.Func
	return f.Name == "AVG" && c.typ.Kind == KindDecimal && c.typ.Alias == "" &&
		ws.no == 0 && len(c.fn.Over.OrderBy) == 0 && c.fn.Over.Frame == nil &&
		len(args) == 1 && keep == nil && !f.Star && !f.Distinct && f.Filter == nil &&
		!f.WithinGroup && len(f.OrderBy) == 0 && f.Nulls == NullsUnspecified &&
		arrowProfileOptimization(ctx, windowPartitionDecimalAverageOption)
}

// With no ORDER BY, all rows are peers and the default frame covers the
// partition. Add rows in their ordinary order, then reuse the exact
// Decimal result. meanValue owns its coefficient across accumulator resets.
func (ws *windowSet) partitionDecimalAverage(ctx context.Context, agg *frameAgg, vals []Value) error {
	for p := 0; p+1 < len(ws.parts); p++ {
		start, end := ws.parts[p], ws.parts[p+1]
		agg.reset()
		for i := start; i < end; i++ {
			if err := fixedJoinCheckpoint(ctx, i-start); err != nil {
				return err
			}
			agg.add(ws.perm[i], i)
		}
		value, err := agg.result()
		if err != nil {
			return err
		}
		for i := start; i < end; i++ {
			if err := fixedJoinCheckpoint(ctx, i-start); err != nil {
				return err
			}
			vals[ws.perm[i]] = value
		}
	}
	ws.partitionDecimalAverageRows += int64(len(vals))
	ws.partitionDecimalAverageResults += int64(len(ws.parts) - 1)
	return nil
}
