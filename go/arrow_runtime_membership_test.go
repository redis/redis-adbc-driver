// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestArrowRuntimeIntegerMembershipChoosesExactEncoding(t *testing.T) {
	dense := arrowRuntimeIntegerMembership([]int64{math.MinInt64 + 1, math.MinInt64, math.MinInt64 + 2}, false)
	if dense.Op != "range" || *dense.Min != math.MinInt64 || *dense.Max != math.MinInt64+2 {
		t.Fatalf("dense membership should be represented by exact integer bounds: %+v", dense)
	}

	sparse := make([]int64, 1024)
	for i := range sparse {
		sparse[i] = int64(i*3) - 500
	}
	bitmap := arrowRuntimeIntegerMembership(sparse, true)
	plain := arrowRuntimeIntegerMembership(sparse, false)
	if bitmap.Op != "member_bitmap" || plain.Op != "member" || *bitmap.Base != -500 {
		t.Fatalf("unexpected filter representation: bitmap %q, fallback %q", bitmap.Op, plain.Op)
	}
	for i := range len(bitmap.Bits) * 8 {
		want := i%3 == 0 && i/3 < len(sparse)
		if got := bitmap.Bits[i/8]&(1<<(i%8)) != 0; got != want {
			t.Fatalf("bit %d set = %t, want %t", i, got, want)
		}
	}
	wire, _ := json.Marshal(bitmap)
	legacy, _ := json.Marshal(plain)
	if len(wire)*4 >= len(legacy) {
		t.Fatalf("compact representation is %d bytes, list is %d bytes", len(wire), len(legacy))
	}

	verySparse := arrowRuntimeIntegerMembership([]int64{math.MinInt64, math.MaxInt64}, true)
	if verySparse.Op != "member" || len(verySparse.Keys) != 2 {
		t.Fatalf("sparse distant keys should stay a list: %+v", verySparse)
	}
}

func TestArrowRuntimeIntegerMembershipPreservesCompactLargeSets(t *testing.T) {
	keys := make([]int64, arrowFilterKeys+1)
	for i := range keys {
		keys[i] = int64(i * 2)
	}
	if filter := arrowRuntimeIntegerMembership(keys, true); filter.Op != "member_bitmap" {
		t.Fatalf("oversized list with small domain was not encoded as a bitmap: %q", filter.Op)
	}
	if filter := arrowRuntimeIntegerMembership(keys, false); filter.Op != "" {
		t.Fatalf("legacy module must not receive an oversized list: %q", filter.Op)
	}
	for i := range keys {
		keys[i] = int64(i) * arrowBitmapMaxBits
	}
	if filter := arrowRuntimeIntegerMembership(keys, true); filter.Op != "" {
		t.Fatalf("wide domain must not allocate an oversized bitmap: %q", filter.Op)
	}
}

func TestSegmentJoinPruningHonorsOuterAndFusedAggregates(t *testing.T) {
	bound := arrowSegmentProjection{Filter: "date", Pages: []arrowSegmentBounds{
		{HasFilter: true, Min: 1, Max: 2, IntegerBounds: map[string]arrowSegmentIntegerBounds{"item": {Min: 1, Max: 7}}},
		{HasFilter: true, Min: 5, Max: 8},
		{HasFilter: true, Min: 10, Max: 14},
		{HasFilter: true, Min: 10, Max: 14, IntegerBounds: map[string]arrowSegmentIntegerBounds{"item": {Min: 90, Max: 101}}},
		{HasFilter: false},
	}}
	fields := []string{"date", "item"}
	lookups := []arrowStarLookup{
		{Key: 0, Rows: map[int64][]*string{2: nil, 12: nil}},
		{Key: 1, Rows: map[int64][]*string{7: nil}},
	}
	all := []int{0, 1, 2, 3, 4}
	{
		got := pruneSegmentJoinPages(&bound, fields, lookups, slices.Clone(all), nil)
		if !slices.Equal(got, []int{0, 2}) {
			t.Fatalf("expected non-overlap to prune pages and legacy missing bounds to retain a page: %v", got)
		}
	}
	{
		got := pruneSegmentJoinPages(&bound, fields, lookups, slices.Clone(all), &segmentDateReduction{Lookup: 0})
		if !slices.Equal(got, []int{0, 2, 3}) {
			t.Fatalf("unmatched item rows must contribute to the fused date reduction: %v", got)
		}
	}
	lookups[0].Left = true
	got := pruneSegmentJoinPages(&bound, fields, lookups, slices.Clone(all), nil)
	if !slices.Equal(got, []int{0, 1, 2, 4}) {
		t.Fatalf("outer date lookup must preserve null-extended rows: %v", got)
	}
}

func TestSegmentJoinPruningUsesBothCompositeKeyComponents(t *testing.T) {
	p := arrowSegmentProjection{Filter: "date", Pages: []arrowSegmentBounds{
		{HasFilter: true, Min: 1, Max: 10, IntegerBounds: map[string]arrowSegmentIntegerBounds{"item": {Min: 7, Max: 8}}},
		{HasFilter: true, Min: 1, Max: 10, IntegerBounds: map[string]arrowSegmentIntegerBounds{"item": {Min: 90, Max: 101}}},
	}}
	matches := []arrowStarMatches{{Key: [2]int64{6, 8}}}
	second := 1
	got := pruneSegmentJoinPages(&p, []string{"date", "item"},
		[]arrowStarLookup{{Key: 0, SecondKey: &second, Matches: &matches}}, []int{0, 1}, nil)
	if !slices.Equal(got, []int{0}) {
		t.Fatalf("second exact key component should remove a disjoint page: %v", got)
	}
}
