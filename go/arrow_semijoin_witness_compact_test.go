// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"
	"testing/iotest"
)

func TestEncodeCompactSemiWitnessKeys(t *testing.T) {
	for _, keys := range [][]int64{{-2, -1, 0, 1, 130}, {math.MinInt64, math.MaxInt64}, {math.MaxInt64}} {
		data := []byte(encodeCompactSemiWitnessKeys(keys))
		value, n := binary.Uvarint(data)
		got := []int64{int64(value>>1) ^ -int64(value&1)}
		for data = data[n:]; len(data) > 0; data = data[n:] {
			value, n = binary.Uvarint(data)
			if n <= 0 || value == 0 {
				t.Fatalf("invalid delta for keys %v", keys)
			}
			got = append(got, int64(uint64(got[len(got)-1])+value))
		}
		if !slices.Equal(got, keys) {
			t.Fatalf("decoded %v, want %v", got, keys)
		}
	}
	if got := encodeCompactSemiWitnessKeys([]int64{-2, -1, 0, 1, 130}); got != "\x03\x01\x01\x01\x81\x01" {
		t.Fatalf("unexpected request encoding %x", got)
	}
}

func TestMergeCompactSemiWitnessReply(t *testing.T) {
	requested := []int64{math.MinInt64, -17, 0, math.MaxInt64}
	record := func(member byte, ordinal uint64, lo int64, span uint64) []byte {
		buf := binary.AppendUvarint([]byte{member}, ordinal)
		buf = binary.AppendUvarint(buf, uint64(lo<<1)^uint64(lo>>63))
		return binary.AppendUvarint(buf, span)
	}
	newSets := func() []*semiWitnessSet {
		return []*semiWitnessSet{{ranges: map[int64]semiWitnessRange{}}, {ranges: map[int64]semiWitnessRange{}}}
	}
	sets := newSets()
	frames := [][]byte{
		nil,
		append(record(0, 0, math.MinInt64, math.MaxUint64), record(0, 1, -3, 4)...),
		append(record(0, 1, -8, 3), record(1, 3, math.MaxInt64, 0)...),
	}
	for _, frame := range frames {
		if err := mergeCompactSemiWitnessReply(iotest.OneByteReader(bytes.NewReader(frame)), sets, requested); err != nil {
			t.Fatal(err)
		}
	}
	if got := sets[0].ranges[math.MinInt64]; got != (semiWitnessRange{min: math.MinInt64, max: math.MaxInt64}) {
		t.Fatalf("full-range witness = %+v", got)
	}
	if got := sets[0].ranges[-17]; got != (semiWitnessRange{min: -8, max: 1}) {
		t.Fatalf("merged witness = %+v", got)
	}
	if got := sets[1].ranges[math.MaxInt64]; got != (semiWitnessRange{min: math.MaxInt64, max: math.MaxInt64}) {
		t.Fatalf("second member witness = %+v", got)
	}
	for _, invalid := range [][]byte{
		record(2, 0, 1, 1), record(0, 4, 1, 1), record(0, 0, math.MaxInt64, 1),
		{0, 0x80, 0, 0, 0}, {0, 0, 0, 0x80}, {0, 1, 0},
		append(record(0, 1, 1, 1), record(0, 1, 1, 1)...),
		append(record(1, 1, 1, 1), record(0, 2, 1, 1)...),
	} {
		if err := mergeCompactSemiWitnessReply(iotest.OneByteReader(bytes.NewReader(invalid)), newSets(), requested); err == nil {
			t.Fatalf("accepted invalid witness %x", invalid)
		}
	}
	self := []*semiWitnessSet{{ranges: make(map[int64]semiWitnessRange), self: true}}
	if err := mergeCompactSemiWitnessReply(bytes.NewReader(record(0, 1, -17, 0)), self, requested); err != nil {
		t.Fatalf("rejected an exact self witness: %v", err)
	}
	if err := mergeCompactSemiWitnessReply(bytes.NewReader(record(0, 1, -17, 1)), self, requested); err == nil {
		t.Fatal("accepted a different witness for a self key")
	}
}
