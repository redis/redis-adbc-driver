// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"testing"
)

func TestIntegerWindowPartitionIDs(t *testing.T) {
	keys := []Value{
		intValue(typeInt16, 1), nullValue(typeInt32), intValue(typeInt64, 1),
		intValue(typeInt64, math.MinInt64), intValue(typeInt64, math.MaxInt64),
		intValue(typeInt32, -1), nullValue(typeString), intValue(typeInt64, 1),
	}
	ids := make([]int, len(keys))
	n, err := integerWindowPartitionIDs(context.Background(), keys, ids)
	want := []int{0, 1, 0, 2, 3, 4, 1, 0}
	if err != nil || n != 5 || !slices.Equal(ids, want) {
		t.Fatalf("got %v in %d groups with %v, want %v", ids, n, err, want)
	}
	keys[len(keys)-1] = stringValue("1")
	if n, err := integerWindowPartitionIDs(context.Background(), keys, ids); err != nil || n != 0 {
		t.Fatalf("mixed types got %d groups and %v", n, err)
	}
}
