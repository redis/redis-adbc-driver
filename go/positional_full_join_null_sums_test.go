// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestPositionalFullJoinNullSums(t *testing.T) {
	const query = `WITH l AS (
		SELECT i AS k,1 AS h FROM generate_series(1,700) g(i)
		UNION ALL VALUES (450,1),(NULL,1),(500,2)),
		r AS (SELECT i AS k,1 AS h FROM generate_series(301,1000) g(i)
		UNION ALL VALUES (450,1),(NULL,1))
		SELECT
			SUM(CASE WHEN l.k IS NOT NULL AND r.k IS NULL THEN 1 ELSE 0 END),
			SUM(CASE WHEN l.k IS NULL AND r.k IS NOT NULL THEN 1 ELSE 0 END),
			SUM(CASE WHEN l.k IS NOT NULL AND r.k IS NOT NULL THEN 1 ELSE 0 END),
			SUM(CASE WHEN l.k IS NULL AND r.k IS NULL THEN 1 ELSE 0 END)
		FROM l FULL JOIN r ON l.k=r.k AND l.h=r.h`
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_POSITIONAL_FULL_JOIN_NULL_SUMS", mode)
		e, plan := deferredTestPlan(t, query)
		rows, err := e.runSelect(ctx, plan, nil)
		if err != nil || len(rows) != 1 || len(rows[0]) != 4 {
			t.Fatalf("mode %s: got %v, error %v", mode, rows, err)
		}
		for i, want := range []int64{301, 300, 403, 2} {
			if rows[0][i].Null || rows[0][i].I != want {
				t.Fatalf("mode %s column %d: got %v, want %d", mode, i, rows[0][i], want)
			}
		}
	}
	if got := metrics.positionalFullJoinNullSumRows.Load(); got != 1006 {
		t.Fatalf("read %d ordinal pairs, want 1006", got)
	}
}
