// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "math"

type arrowPositiveProfile struct {
	buildSlots, probeRows                int64
	prepareNanos, probeNanos, groupNanos int64
}

// Estimate which pages either proof could omit. Unknown ranges retain the
// page. The diagnostic itself never changes the actual read plan.
func positiveProbeBoundEstimate(outer *arrowSegmentProjection, buildPages []int, key string,
	inner *arrowSegmentProjection, probePages []int, witness semiWitnessPlan, op string,
) (afterKey, afterComparison, afterBoth int) {
	build := arrowSegmentIntegerBounds{Min: math.MaxInt64, Max: math.MinInt64}
	knownBuild := true
	for _, page := range buildPages {
		bounds, ok := segmentJoinFieldBounds(outer, key, outer.Pages[page])
		if !ok {
			knownBuild = false
			break
		}
		if bounds.Min <= bounds.Max {
			build.Min, build.Max = min(build.Min, bounds.Min), max(build.Max, bounds.Max)
		}
	}
	for _, index := range probePages {
		page := inner.Pages[index]
		keys, knownKeys := segmentJoinFieldBounds(inner, witness.key, page)
		keyPossible := !knownKeys || keys.Min <= keys.Max && (!knownBuild ||
			build.Min <= build.Max && keys.Min <= build.Max && keys.Max >= build.Min)
		left, knownLeft := segmentJoinFieldBounds(inner, witness.filter.Left, page)
		right, knownRight := segmentJoinFieldBounds(inner, witness.filter.Right, page)
		comparisonPossible := !knownLeft || !knownRight || positiveComparisonPossible(left, right, op)
		if keyPossible {
			afterKey++
		}
		if comparisonPossible {
			afterComparison++
		}
		if keyPossible && comparisonPossible {
			afterBoth++
		}
	}
	return
}

func positiveComparisonPossible(a, b arrowSegmentIntegerBounds, op string) bool {
	if a.Min > a.Max || b.Min > b.Max {
		return false
	}
	switch op {
	case "lt":
		return a.Min < b.Max
	case "le":
		return a.Min <= b.Max
	case "gt":
		return a.Max > b.Min
	case "ge":
		return a.Max >= b.Min
	case "eq":
		return a.Min <= b.Max && a.Max >= b.Min
	case "ne":
		return a.Min != a.Max || b.Min != b.Max || a.Min != b.Min
	}
	return true
}
