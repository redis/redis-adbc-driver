// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestJoinedExistsSizingObserverSeparatesWitnessAndStage(t *testing.T) {
	leaves := [3]*Subquery{{Kind: SubqueryExists}, {Kind: SubqueryExists}, {Kind: SubqueryExists}}
	profile := &joinedExistsSizingObserver{leaves: leaves}
	ctx := context.Background()
	plan := context.WithValue(ctx, joinedExistsSizingKey{}, joinedExistsSizingContext{profile: profile})
	native := context.WithValue(ctx, joinedExistsSizingKey{}, joinedExistsSizingContext{profile: profile, native: true})
	if c := joinedExistsSizingCounter(ctx, leaves[0]); c != nil || !c.start().IsZero() {
		t.Fatal("observer measured an unscoped count")
	}
	if c := joinedExistsSizingCounter(native, &Subquery{Kind: SubqueryExists}); c != nil {
		t.Fatal("observer measured an unrelated candidate")
	}
	for _, c := range []*joinedExistsSizingCount{
		joinedExistsSizingCounter(plan, leaves[0]),
		joinedExistsSizingCounter(native, leaves[1]),
	} {
		c.record(c.start())
	}
	raw := map[string]int64{}
	profile.export(raw)
	if raw["joined_exists_sizing_leaf_1_plan_where_calls"] != 1 ||
		raw["joined_exists_sizing_leaf_1_native_calls"] != 0 ||
		raw["joined_exists_sizing_leaf_2_plan_where_calls"] != 0 ||
		raw["joined_exists_sizing_leaf_2_native_calls"] != 1 ||
		raw["joined_exists_sizing_leaf_3_native_calls"] != 0 {
		t.Fatalf("unexpected count buckets: %v", raw)
	}
}
