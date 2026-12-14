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

func TestParsePositiveJoinReceipt(t *testing.T) {
	v1 := arrowPositiveJoinPlanCommand
	v2 := arrowPositiveJoinBitmapPlanCommand
	one, zero := int64(1), int64(0)

	for _, tc := range []struct {
		name         string
		command      string
		receipt      []any
		slots, bytes int64
		invalid      bool
	}{
		{"legacy slots", v1, []any{one}, one, 0, false},
		{"legacy rejects V2 fields", v1, []any{one, zero}, 0, 0, true},
		{"bitmap truncated", v2, []any{one}, 0, 0, true},
		{"bitmap bytes nil", v2, []any{one, nil}, 0, 0, true},
		{"bitmap empty", v2, []any{zero, zero}, 0, 0, false},
		{"bitmap empty with storage", v2, []any{zero, int64(8)}, 0, 0, true},
		{"bitmap positive slots without storage", v2, []any{one, zero}, one, 0, false},
		{"bitmap byte cap", v2, []any{one, int64(arrowPositiveBitmapMaxBytes)}, one, arrowPositiveBitmapMaxBytes, false},
		{"bitmap exceeds cap", v2, []any{one, int64(arrowPositiveBitmapMaxBytes + 8)}, 0, 0, true},
		{"bitmap negative bytes", v2, []any{one, int64(-8)}, 0, 0, true},
		{"bitmap partial word", v2, []any{one, int64(7)}, 0, 0, true},
		{"bitmap exceeds build rows", v2, []any{int64(2), zero}, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slots, bytes, err := parsePositiveJoinReceipt(tc.receipt, tc.command, 1)
			if slots != tc.slots || bytes != tc.bytes || (err != nil) != tc.invalid {
				t.Fatalf("slots=%d bytes=%d err=%v, want slots=%d bytes=%d invalid=%v", slots, bytes, err, tc.slots, tc.bytes, tc.invalid)
			}
		})
	}
}
