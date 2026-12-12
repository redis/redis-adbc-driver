// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestArrowManagedSegmentBounds(t *testing.T) {
	source := arrowSegmentProjection{Pages: []arrowSegmentBounds{
		{Rows: 2},
		{Rows: 10, Min: -12, Max: 9, HasFilter: true},
		{Rows: 4, Min: math.MaxInt64 - 1, Max: math.MaxInt64, HasFilter: true},
	}}
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	var projection arrowSegmentProjection
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	got, err := projection.overlappingPages(16, math.MaxInt64, math.MaxInt64)
	if err != nil || !slices.Equal(got, []int{2}) {
		t.Fatalf("exact bound at max int64 returned %v, %v", got, err)
	}
	got, err = projection.overlappingPages(16, 9, 10)
	if err != nil || !slices.Equal(got, []int{1}) {
		t.Fatalf("inclusive overlap returned %v, %v", got, err)
	}
	if _, err = projection.overlappingPages(17, 9, 10); err == nil {
		t.Fatal("partial projection was accepted")
	}
}
