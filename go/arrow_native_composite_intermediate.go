// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const (
	arrowCompositeIntermediateCommand = "ARROW.SEGMENT.TABLEJOIN.PAIRCOUNT.V1"
	arrowCompositeIntermediateOption  = "REDIS_ARROW_NATIVE_COMPOSITE_INTERMEDIATES"
	arrowCompositeIntermediatePages   = 256
	arrowCompositeIntermediateRows    = 512 * 1024
	arrowCompositeIntermediateBytes   = 128 << 20
)

// Keep all pairs that could pass HAVING after multiplying by a label's
// multiplicity. The exact per-label check still runs on the final pairs.
func (c *compactItemHavingCapture) nativeCutoff() (int64, bool) {
	var maximum int64
	for _, labels := range c.labels {
		for _, label := range labels {
			maximum = max(maximum, label.multiplicity)
		}
	}
	if maximum == 0 {
		return 0, false
	}
	return c.minimum / maximum, true
}

func (e *executor) arrowNativeCompositeIntermediate(ctx context.Context, capture *compactItemHavingCapture,
	bound arrowFixedBinding, program arrowTableJoinProgram, probe *tableMeta, probePages []int,
	buildKeys []string, buildRows, buildBytes int64,
) (bool, error) {
	if e.store.restrictedReader || !arrowProfileOptimization(ctx, arrowCompositeIntermediateOption) ||
		program.Left || len(program.Dimensions) != 0 || len(program.Keys) != 1 ||
		len(bound.groups) != 2 || bound.groups[0].Type != capture.keyType || bound.groups[1].Type != capture.dateType ||
		len(bound.types) != 1 || bound.usesIntRanges ||
		len(program.TextFilters) != 0 || len(program.Comparisons) != 0 || len(program.IntegerSets) != 0 ||
		len(probePages) > arrowCompositeIntermediatePages || len(buildKeys) > arrowCompositeIntermediatePages ||
		buildRows > arrowCompositeIntermediateRows || buildBytes > arrowCompositeIntermediateBytes {
		return false, nil
	}
	cutoff, eligible := capture.nativeCutoff()
	if !eligible {
		return false, nil
	}
	payload, err := json.Marshal(program)
	if err != nil {
		return true, err
	}
	if len(payload) > 32*1024 {
		return false, nil
	}
	args := make([]string, 0, 4+len(probePages)+len(buildKeys))
	args = append(args, arrowCompositeIntermediateCommand, string(payload), strconv.FormatInt(cutoff, 10), strconv.Itoa(len(probePages)))
	var probeRows int64
	totalBytes := buildBytes
	for _, page := range probePages {
		p := probe.SnapshotArrow.Pages[page]
		if p.IPCBytes <= 0 {
			return false, nil
		}
		probeRows += int64(p.Rows)
		totalBytes += int64(p.IPCBytes)
		args = append(args, arrowSegmentKey(probe.prefix(), page))
	}
	if probeRows > arrowCompositeIntermediateRows || totalBytes > arrowCompositeIntermediateBytes {
		return false, nil
	}
	args = append(args, buildKeys...)
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return false, nil
	}
	pin := snapshotOf(ctx).pin
	if err := pin.valid(ctx); err != nil {
		return true, err
	}
	var counts []compactHavingCount
	var groups int64
	replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, body io.Reader) error {
		batch, err := readArrowComputePage(body)
		if err != nil {
			return err
		}
		defer batch.Release()
		counts, groups, err = readArrowCompositeIntermediate(ctx, batch, cutoff, probeRows*arrowTableJoinMaxMatches)
		return err
	})
	if err != nil {
		return true, arrowHashReadError(ctx, arrowCompositeIntermediateCommand, err)
	}
	reply := replies[0]
	if reply.err != nil {
		message := reply.err.Error()
		if automaticSegmentDenied(ctx, reply.err) || strings.HasPrefix(message, "ERR unknown command") ||
			message == "ERR invalid Arrow segment table join" || message == "ERR Arrow segment table join unavailable" ||
			message == "ERR Arrow HASH aggregate value exceeds fixed-point budget" || message == "ERR Arrow segment worker queue is full" {
			return false, nil
		}
		return true, arrowHashReadError(ctx, arrowCompositeIntermediateCommand, reply.err)
	}
	if err := pin.valid(ctx); err != nil {
		return true, err
	}
	capture.counts = counts
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.nativeCompositeIntermediatePlans.Add(1)
		m.nativeCompositeIntermediatePairs.Add(groups)
		m.nativeCompositeIntermediateRows.Add(int64(len(counts)))
		m.ipcBytes.Add(int64(reply.bytes))
		m.decodeNanos.Add(reply.decode.Nanoseconds())
	}
	return true, nil
}

func readArrowCompositeIntermediate(ctx context.Context, batch arrow.RecordBatch, cutoff, maxCount int64) ([]compactHavingCount, int64, error) {
	bad := errorf(adbc.StatusInvalidData, "invalid Arrow composite count intermediate")
	if batch.NumCols() != 3 || batch.NumRows() > compactItemHavingMaxOutput ||
		batch.Schema().Field(0).Name != "item" || batch.Schema().Field(1).Name != "day" ||
		batch.Schema().Field(2).Name != "count" {
		return nil, 0, bad
	}
	item, itemOK := batch.Column(0).(*array.Int64)
	day, dayOK := batch.Column(1).(*array.Int64)
	count, countOK := batch.Column(2).(*array.Int64)
	if !itemOK || !dayOK || !countOK || item.NullN() != 0 || count.NullN() != 0 {
		return nil, 0, bad
	}
	raw, _ := batch.Schema().Metadata().GetValue("redis.arrow.pair_count_groups")
	groups, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || groups < batch.NumRows() || groups > min(compactItemHavingMaxPairs, maxCount) {
		return nil, 0, bad
	}
	rows := make([]compactHavingCount, item.Len())
	seen := make(map[compactHavingPair]struct{}, item.Len())
	for i := range rows {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, 0, err
		}
		n := count.Value(i)
		key := compactHavingPair{item: item.Value(i), nullDay: day.IsNull(i)}
		if !key.nullDay {
			key.day = day.Value(i)
		}
		if _, duplicate := seen[key]; duplicate || n <= cutoff || n > maxCount {
			return nil, 0, bad
		}
		maxCount -= n
		seen[key] = struct{}{}
		rows[i] = compactHavingCount{key: key, count: n}
	}
	return rows, groups, nil
}
