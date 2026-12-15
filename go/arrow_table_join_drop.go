// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowTableJoinDropCommand = "ARROW.SEGMENT.TABLEJOIN.DROP.V1"
const arrowTableJoinDropTimeout = 250 * time.Millisecond

func arrowTableJoinDropEnabled(ctx context.Context) bool {
	return arrowProfileOptimization(ctx, "REDIS_ARROW_RELEASE_FAILED_TABLE_JOIN")
}

// Try only once after an acknowledged plan whose terminal reply was never
// confirmed. The same probe pool supplies routing, authenticated principal,
// and database. Failure must never replace the original read's result.
func (c *connectionImpl) releaseAbandonedArrowTableJoin(ctx context.Context, token, routeKey string, buildKeys []string) {
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics != nil {
		metrics.managedJoinDropAttempts.Add(1)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), arrowTableJoinDropTimeout)
	defer cancel()
	dropped, err := c.dropArrowTableJoin(cleanup, token, routeKey, buildKeys)
	if metrics != nil {
		switch {
		case err != nil:
			metrics.managedJoinDropErrors.Add(1)
		case dropped:
			metrics.managedJoinDropReleased.Add(1)
		default:
			metrics.managedJoinDropAbsent.Add(1)
		}
	}
}

func (c *connectionImpl) dropArrowTableJoin(ctx context.Context, token, routeKey string, buildKeys []string) (bool, error) {
	wire, err := c.leaseArrowSearch(ctx)
	if err != nil {
		return false, err
	}
	reusable := false
	defer func() { c.arrowSearchPool.release(wire, reusable) }()
	args := make([]string, 0, 3+len(buildKeys))
	args = append(args, arrowTableJoinDropCommand, token, routeKey)
	args = append(args, buildKeys...)
	if err := wire.sendDirect(ctx, [][]string{args}); err != nil {
		return false, err
	}
	reply, _, err := wire.readDirect(false)
	if err != nil {
		return false, err
	}
	reusable = true
	n, ok := reply.(int64)
	if !ok || n != 0 && n != 1 {
		return false, errorf(adbc.StatusInvalidData, "invalid Arrow table join drop acknowledgement")
	}
	return n == 1, nil
}
