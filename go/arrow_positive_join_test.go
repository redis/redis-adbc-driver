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
