// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"maps"
	"math"
	"testing"
)

func TestMergeSemiWitnessLanes(t *testing.T) {
	left := []*semiWitnessSet{{ranges: map[int64]semiWitnessRange{-1: {-1, 3}, 0: {0, 0}}}}
	right := []*semiWitnessSet{{ranges: map[int64]semiWitnessRange{-1: {math.MinInt64, math.MaxInt64}, 2: {2, 2}}}}
	before := maps.Clone(right[0].ranges)
	mergeSemiWitnessLanes(left, right)
	want := map[int64]semiWitnessRange{-1: {math.MinInt64, math.MaxInt64}, 0: {0, 0}, 2: {2, 2}}
	if !maps.Equal(left[0].ranges, want) || !maps.Equal(right[0].ranges, before) {
		t.Fatalf("witness merge returned %v and source %v", left[0].ranges, right[0].ranges)
	}
}
