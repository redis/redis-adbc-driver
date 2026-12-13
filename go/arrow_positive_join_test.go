// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestMergePositiveJoinPartial(t *testing.T) {
	merged := []byte{0x01, 0}
	partial := make([]byte, 4+len(merged))
	frame := binary.LittleEndian.AppendUint32(nil, 27)
	frame = append(frame, 0x04, 0x01)
	if err := mergePositiveJoinPartial(bytes.NewReader(frame), merged, partial, 9, 27); err != nil ||
		!bytes.Equal(merged, []byte{0x05, 0x01}) {
		t.Fatalf("merge %v, err %v", merged, err)
	}
	for _, bad := range [][]byte{frame[:5], append(frame, 0), {27, 0, 0, 0, 0xff, 0x02}, {28, 0, 0, 0, 0xff, 0x01}} {
		err := mergePositiveJoinPartial(bytes.NewReader(bad), merged, partial, 9, 27)
		if err == nil || !bytes.Equal(merged, []byte{0x05, 0x01}) {
			t.Fatalf("invalid partial %x changed bitmap to %x or was accepted: %v", bad, merged, err)
		}
	}
}

func TestPositiveProbeBoundEstimateKeepsUnknownRanges(t *testing.T) {
	outer := &arrowSegmentProjection{Filter: "date", Pages: []arrowSegmentBounds{
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"k": {Min: 10, Max: 30}}},
	}}
	inner := &arrowSegmentProjection{Filter: "date", Pages: []arrowSegmentBounds{
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"k": {5, 8}, "l": {1, 6}, "r": {3, 4}}},
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"k": {10, 12}, "l": {20, 29}, "r": {0, 10}}},
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"k": {20, 23}, "l": {1, 7}}},
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"l": {1, 7}, "r": {1, 7}}},
	}}
	witness := semiWitnessPlan{key: "k", filter: &semiWitnessFilter{Left: "l", Right: "r"}}
	key, comparison, both := positiveProbeBoundEstimate(outer, []int{0}, "k", inner, []int{0, 1, 2, 3}, witness, "lt")
	if key != 3 || comparison != 3 || both != 2 {
		t.Fatalf("remaining pages after key/compare/both = %d/%d/%d, want 3/3/2", key, comparison, both)
	}
}
