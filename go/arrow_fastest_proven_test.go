// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

// Exercise the real helpers, including their schema and capability prerequisites,
// rather than only the common flag reader. An empty override is not an opt-in.
func TestFastestProvenNativeHelpers(t *testing.T) {
	plan, bound, sum, typ := nativeGroupedDecimalTopKFixture(t)
	options := []string{nativeGroupedDecimalAnchorOption, nativeGroupedDecimalTopKOption,
		arrowMixedWherePrefixOption, "REDIS_ARROW_RELEASE_FAILED_TABLE_JOIN", boundedJoinSearchCostOption}
	for _, tc := range []struct {
		name, override string
		fastest, want  bool
	}{
		{"standard", "", false, false},
		{"fastest", "", true, true},
		{"disabled", "0", true, false},
		{"explicit", "1", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, option := range options {
				t.Setenv(option, tc.override)
			}
			ctx := t.Context()
			if tc.fastest {
				ctx = context.WithValue(ctx, fastestArrowOptimizationsKey{}, true)
			}
			index := newNativeGroupedDecimalGroupIndex(ctx, bound)
			if (index.direct != nil) != tc.want ||
				(bindNativeGroupedDecimalTopK(ctx, plan, bound.groups, sum, typ) != nil) != tc.want ||
				(&directRedisClient{segmentJoinMixedWherePrefix: true}).mixedWherePrefixEnabled(ctx) != tc.want ||
				arrowTableJoinDropEnabled(ctx) != tc.want || boundedJoinSearchCostEnabled(ctx) != tc.want {
				t.Fatal("native helpers did not honor automatic profile selection and overrides")
			}
			if (&directRedisClient{}).mixedWherePrefixEnabled(ctx) {
				t.Fatal("fastest enabled an unadvertised module capability")
			}
			unsupported := bound
			unsupported.memoPartialGroups = false
			if index := newNativeGroupedDecimalGroupIndex(ctx, unsupported); index.direct != nil {
				t.Fatal("fastest bypassed grouped anchor eligibility")
			}
			ineligible := *plan
			ineligible.having = &Literal{V: boolValue(true)}
			if bindNativeGroupedDecimalTopK(ctx, &ineligible, bound.groups, sum, typ) != nil {
				t.Fatal("fastest bypassed top-K eligibility")
			}
		})
	}
}

func TestFastestSharedRankNeighborsWithoutOptIn(t *testing.T) {
	t.Setenv(sharedCTERankNeighborsOption, "")
	exec, plan := deferredTestPlan(t, sharedCTERankNeighborSQL)
	req := scanRequest{meta: plan.meta, where: wherePlan{residual: plan.sel.Where}}
	if _, used, err := exec.selectSharedCTERankNeighbors(t.Context(), plan, req, nil); used || err != nil {
		t.Fatalf("standard activated shared neighbors: used=%v err=%v", used, err)
	}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), fastestArrowOptimizationsKey{}, true)
	ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
	got, used, err := exec.selectSharedCTERankNeighbors(ctx, plan, req, nil)
	if !used || err != nil || len(got) != 4 || metrics.sharedCTERankNeighborPlans.Load() != 1 {
		t.Fatalf("automatic shared neighbors: rows=%v used=%v err=%v", got, used, err)
	}
}
