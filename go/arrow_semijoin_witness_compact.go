// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// The first key is signed. Subsequent keys are strictly increasing in signed
// order, so unsigned subtraction gives the exact delta even across zero.
func encodeCompactSemiWitnessKeys(keys []int64) string {
	if len(keys) == 0 {
		return ""
	}
	buf := make([]byte, 0, len(keys)+binary.MaxVarintLen64)
	first := keys[0]
	buf = binary.AppendUvarint(buf, uint64(first<<1)^uint64(first>>63))
	prev := first
	for _, key := range keys[1:] {
		buf = binary.AppendUvarint(buf, uint64(key)-uint64(prev))
		prev = key
	}
	return string(buf)
}

func compactWitnessVarint(data []byte) (uint64, int) {
	value, n := binary.Uvarint(data)
	if n <= 0 || n > 1 && data[n-1] == 0 {
		return 0, 0
	}
	return value, n
}

// Each record is one member byte followed by the request ordinal, signed
// lower bound, and unsigned span. The ordinal is absolute within this batch.
// Records are in ascending member and ordinal order.
func mergeCompactSemiWitnessReply(input io.Reader, sets []*semiWitnessSet, keys []int64) error {
	const maxRecordBytes = 24 // member, three ordinal bytes, and two uint64s
	limit := int64(maxRecordBytes * len(sets) * len(keys))
	bounded := &io.LimitedReader{R: input, N: limit + 1}
	reader := bufio.NewReader(bounded)
	lastMember, lastOrdinal := -1, uint64(0)
	for {
		data, err := reader.Peek(maxRecordBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(data) == 0 {
			if bounded.N == 0 {
				return errArrowSearchRESP
			}
			return nil
		}
		member := int(data[0])
		ordinal, ordinalBytes := compactWitnessVarint(data[1:])
		if ordinalBytes == 0 || ordinal >= uint64(len(keys)) || member >= len(sets) ||
			member < lastMember || member == lastMember && ordinal <= lastOrdinal {
			return errArrowSearchRESP
		}
		afterOrdinal := 1 + ordinalBytes
		encodedLow, lowBytes := compactWitnessVarint(data[afterOrdinal:])
		if lowBytes == 0 {
			return errArrowSearchRESP
		}
		afterLow := afterOrdinal + lowBytes
		span, spanBytes := compactWitnessVarint(data[afterLow:])
		lo := int64(encodedLow>>1) ^ -int64(encodedLow&1)
		if spanBytes == 0 || span > uint64(math.MaxInt64)-uint64(lo) {
			return errArrowSearchRESP
		}
		hi := int64(uint64(lo) + span)
		if !sets[member].addRange(keys[ordinal], lo, hi) {
			return errArrowSearchRESP
		}
		_, _ = reader.Discard(afterLow + spanBytes) // Peek already buffered the record.
		lastMember, lastOrdinal = member, ordinal
	}
}
