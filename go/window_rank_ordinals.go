// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "os"

const boundedRankOrdinalsOption = "REDIS_ARROW_BOUNDED_RANK_ORDINALS"

type boundedRankOrdinals struct {
	rows                    [][]Value
	width, partition, order int
}

type boundedRankPartition struct {
	integer int64
	text    string
	null    bool
}

// The ordinary scratch map resolves columns by their bound names. Use the
// same values directly only when both slots are unambiguous and partition
// equality reduces to one exact integer or unpadded binary string (or NULL).
func (p *boundedRankPlan) bindOrdinals(held positionalRelation) *boundedRankOrdinals {
	if os.Getenv(boundedRankOrdinalsOption) != "1" || p.partitionType.Fixed || p.partitionType.Collation != "" {
		return nil
	}
	part, order := -1, -1
	for i, name := range held.names {
		if name == p.partition.Name {
			if part >= 0 {
				return nil
			}
			part = i
		}
		if name == p.order.Name {
			if order >= 0 {
				return nil
			}
			order = i
		}
	}
	if part < 0 || order < 0 {
		return nil
	}
	return &boundedRankOrdinals{rows: held.rows, width: len(held.names), partition: part, order: order}
}
