// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"maps"
	"testing"
	"testing/iotest"
)

func TestSemiWitnessStreamAndOrderedValidation(t *testing.T) {
	requested := make([]int64, 512)
	for i := range requested {
		requested[i] = int64(i - 256)
	}
	var data []byte
	for member := range 2 {
		for i, key := range requested {
			if i%23 == 0 {
				continue
			}
			data = append(data, byte(member))
			for _, field := range []int64{key, key - int64(member), key + 1} {
				data = binary.LittleEndian.AppendUint64(data, uint64(field))
			}
		}
	}
	sets := func() []*semiWitnessSet {
		return []*semiWitnessSet{{ranges: map[int64]semiWitnessRange{}}, {ranges: map[int64]semiWitnessRange{}}}
	}
	want := sets()
	if _, err := mergeSemiWitnessReply(bytes.NewReader(data), want, requested, false, false); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []bool{false, true} {
		for _, ordered := range []bool{false, true} {
			got := sets()
			hits, err := mergeSemiWitnessReply(iotest.HalfReader(bytes.NewReader(data)), got, requested, stream, ordered)
			if err != nil || (hits > 0) != ordered || !maps.Equal(got[0].ranges, want[0].ranges) ||
				!maps.Equal(got[1].ranges, want[1].ranges) {
				t.Fatalf("stream=%v ordered=%v got %d hits and %v", stream, ordered, hits, err)
			}
			for _, invalid := range [][]byte{data[:len(data)-1], append(append([]byte(nil), data...), 0)} {
				if _, err := mergeSemiWitnessReply(iotest.HalfReader(bytes.NewReader(invalid)), sets(), requested, stream, ordered); err == nil {
					t.Fatalf("stream=%v ordered=%v accepted an incomplete record", stream, ordered)
				}
			}
		}
	}
}

func TestNarrowWitnessRequestsFitFourPipelineSlots(t *testing.T) {
	const fullKeys = arrowSemiWitnessMaxKeys * 8
	cmd := []string{arrowSegmentKeyWitnessCommand, "key", "witness", "[null]", string(make([]byte, fullKeys/2))}
	for page := range arrowSegmentKeysetPages {
		cmd = append(cmd, arrowSegmentKey("adbc:{fixture}:rows:", page))
	}
	cost := semiWitnessRequestBytes(cmd)
	legacySlots := arrowHashScanRequestBytes / (fullKeys + len(cmd[3]) + 8192)
	if legacySlots != 3 || 4*cost > arrowHashScanRequestBytes {
		t.Fatalf("legacy=%d narrowed=%d bytes per request", legacySlots, cost)
	}
}
