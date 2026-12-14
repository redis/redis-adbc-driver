// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// A single integer key already has the equality semantics of rowKey.
// Number groups by first occurrence, including the shared NULL group.
func integerWindowPartitionIDs(ctx context.Context, keys []Value, ids []int) (int, error) {
	for i, key := range keys {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return 0, err
			}
		}
		if !key.Null && !key.T.Kind.isInteger() {
			return 0, nil
		}
	}
	groups := make(map[int64]int)
	count, nullID := 0, -1
	for i, key := range keys {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return 0, err
			}
		}
		if key.Null {
			if nullID < 0 {
				nullID = count
				count++
			}
			ids[i] = nullID
			continue
		}
		id, found := groups[key.I]
		if !found {
			id = count
			groups[key.I] = id
			count++
		}
		ids[i] = id
	}
	return count, nil
}
