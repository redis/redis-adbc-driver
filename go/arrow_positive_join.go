// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const (
	arrowPositiveJoinPlanCommand       = "ARROW.SEGMENT.TABLEJOIN.POSITIVEPLAN.V1"
	arrowPositiveJoinBitmapPlanCommand = "ARROW.SEGMENT.TABLEJOIN.POSITIVEPLAN.V2"
	arrowPositiveJoinCommand           = "ARROW.SEGMENT.TABLEJOIN.POSITIVE.V1"
	arrowPositiveBuildRows             = 64 * 1024
	arrowPositiveBuildBytes            = 16 * 1024 * 1024
	arrowPositiveMatchSlots            = 32 * 1024
	arrowPositiveProbePages            = 8
	arrowPositiveBitmapMaxBytes        = 128 * 1024
)

func (e *executor) arrowNativePositiveExists(ctx context.Context, plan *selectPlan, witness semiWitnessPlan,
	outerFilter Expr, outerKey string, aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS") != "1" || plan.having != nil || plan.windowed() ||
		witness.filter == nil || witness.key != witness.witness ||
		slices.ContainsFunc(plan.items, func(item planItem) bool { return containsSubquery(item.expr) }) ||
		slices.ContainsFunc(plan.order, func(item planOrder) bool { return containsSubquery(item.expr) }) {
		return nil, false, nil
	}
	direct := e.store.client.(*directRedisClient)
	if !direct.segmentPositiveJoin {
		return nil, false, nil
	}
	outer, inner := plan.meta, witness.sq.semi.plan.meta
	if outer.SnapshotArrow == nil || outer.SnapshotArrow.Data != snapshotDataID(outer.prefix()) {
		return nil, false, nil
	}
	key, ok := arrowFixedColumn(outer, &ColumnRef{Name: outerKey})
	if !ok || !key.Type.Kind.isInteger() || key.Encoding != "" {
		return nil, false, nil
	}
	types := outer.types()
	env := e.newEnv(ctx, types, params)
	grouped := *plan
	grouped.extraNeed = nil // WHERE's correlation is consumed by the native key.
	bound, ok := bindArrowFixedPlan(&grouped, wherePlan{residual: outerFilter}, aggs, env, false, true)
	if !ok {
		return nil, false, nil
	}
	keySlot := bound.slot(key)
	program := arrowTableJoinProgram{Aggregate: bound.spec}
	for i, field := range bound.fields {
		if scale := bound.spec.Scales[i]; scale == nil {
			if !outer.SnapshotArrow.Strings[field] {
				return nil, false, nil
			}
		} else if actual, ok := outer.SnapshotArrow.columnScale(field); !ok || actual != *scale {
			return nil, false, nil
		}
		program.Fields = append(program.Fields, arrowTableJoinField{Build: true, Name: field})
	}
	var probeSlots [3]int
	for i, field := range [3]string{witness.key, witness.filter.Left, witness.filter.Right} {
		// Probe names are scoped independently of outer fields.
		probeSlots[i] = len(program.Fields)
		program.Fields = append(program.Fields, arrowTableJoinField{Name: field})
		program.Aggregate.Scales = append(program.Aggregate.Scales, new(int32))
	}
	op, ok := arrowComputeOperator(witness.filter.Op)
	if !ok {
		return nil, false, nil
	}
	program.Keys = [][2]int{{probeSlots[0], keySlot}}
	program.Comparisons = []arrowJoinComparison{{Left: probeSlots[1], Right: probeSlots[2], Op: op}}
	buildPages, err := outer.SnapshotArrow.allPages(*outer.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	if len(buildPages) == 0 {
		return nil, true, nil
	}
	buildPages = tableJoinBuildPages(program, 0, outer.SnapshotArrow, buildPages)
	var rows, size int64
	buildKeys := make([]string, len(buildPages))
	for i, page := range buildPages {
		buildKeys[i] = arrowSegmentKey(outer.prefix(), page)
		bounds := outer.SnapshotArrow.Pages[page]
		rows += int64(bounds.Rows)
		size += int64(bounds.IPCBytes)
	}
	if rows > arrowPositiveBuildRows || size > arrowPositiveBuildBytes {
		return nil, false, nil
	}
	probePages, err := inner.SnapshotArrow.allPages(*inner.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	if len(probePages) == 0 {
		return nil, true, nil
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, false, nil
	}
	payload, err := json.Marshal(program)
	if err != nil {
		return nil, true, err
	}
	prepareCommand := arrowPositiveJoinPlanCommand
	if direct.segmentPositiveJoinBitmap && os.Getenv("REDIS_ARROW_POSITIVE_SPARSE_PROBE") == "1" {
		prepareCommand = arrowPositiveJoinBitmapPlanCommand
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	phase := nativePositivePlanningPhase(ctx, plan, witness.sq)
	if phase == nil {
		phase = observeNativePositiveJoin(metrics)
	}
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return e.readNativePositiveExists(ctx, wire, inner, probePages, buildKeys, rows, payload, prepareCommand, consume, phase)
	}
	groups, used, err := e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, read)
	if used && err == nil {
		e.diagnostics.setPhase("managed_arrow_native_positive_exists")
		if metrics != nil {
			metrics.segmentNativePositiveJoins.Add(1)
			if phase != nil {
				metrics.segmentNativePositivePhase.CompareAndSwap(nil, phase)
			}
		}
	}
	return groups, used, err
}

func (e *executor) readNativePositiveExists(ctx context.Context, wire *connectionImpl, inner *tableMeta,
	pages []int, buildKeys []string, buildRows int64, payload []byte, prepareCommand string,
	consume func(arrow.RecordBatch, int) error, phase *nativePositiveJoinPhase,
) (bool, error) {
	pin := snapshotOf(ctx).pin
	if err := phase.valid(ctx, pin); err != nil {
		return true, err
	}
	handle, route := snapshotID(), arrowSegmentKey(inner.prefix(), pages[0])
	prepare := []any{prepareCommand, handle, string(payload), route}
	for _, key := range buildKeys {
		prepare = append(prepare, key)
	}
	prepareStart := phase.start()
	ack, err := e.store.redis(ctx).Do(ctx, prepare...).Slice()
	if phase != nil {
		phase.prepare = time.Since(prepareStart)
	}
	if err != nil {
		return arrowPositiveJoinError(ctx, prepareCommand, err)
	}
	retained := true
	defer func() {
		if retained && ctx.Err() == nil {
			drop := []any{arrowPositiveJoinCommand, handle, "drop", "", route}
			for _, key := range buildKeys {
				drop = append(drop, key)
			}
			_ = e.store.redis(ctx).Do(ctx, drop...).Err()
		}
	}()
	expectedFields := 1
	if prepareCommand == arrowPositiveJoinBitmapPlanCommand {
		expectedFields = 2
	}
	if len(ack) != expectedFields {
		return true, errorf(adbc.StatusInvalidData, "invalid positive semijoin plan receipt")
	}
	slots, ok := ack[0].(int64)
	if !ok || slots < 0 || slots > buildRows || slots > arrowPositiveMatchSlots {
		return true, errorf(adbc.StatusInvalidData, "invalid positive semijoin slot count")
	}
	var bitmapBytes int64
	if expectedFields == 2 {
		bitmapBytes, ok = ack[1].(int64)
		if !ok || bitmapBytes < 0 || bitmapBytes > arrowPositiveBitmapMaxBytes || bitmapBytes%8 != 0 ||
			slots == 0 && bitmapBytes != 0 {
			return true, errorf(adbc.StatusInvalidData, "invalid positive semijoin bitmap allocation")
		}
	}
	if slots == 0 {
		return true, phase.valid(ctx, pin)
	}
	merged := make([]byte, (slots+7)/8)
	partial := make([]byte, 4+len(merged))
	for start := 0; start < len(pages); {
		if err := phase.valid(ctx, pin); err != nil {
			return true, err
		}
		firstPage := start
		var requests [4]arrowHashRequest
		var inputRows [4]int
		n := 0
		for n < len(requests) && start < len(pages) {
			batch := pages[start:min(start+arrowPositiveProbePages, len(pages))]
			args := []string{arrowPositiveJoinCommand, handle, "probe", strconv.Itoa(len(batch))}
			for _, page := range batch {
				args = append(args, arrowSegmentKey(inner.prefix(), page))
				inputRows[n] += inner.SnapshotArrow.Pages[page].Rows
			}
			args = append(args, buildKeys...)
			requests[n] = arrowHashRequest{args: args, discardAfterServerError: true}
			n++
			start += len(batch)
		}
		probeStart := phase.start()
		replies, err := wire.requestArrowHashBatch(ctx, requests[:n], func(i int, r io.Reader) error {
			return mergePositiveJoinPartial(r, merged, partial, int(slots), inputRows[i])
		})
		if err != nil {
			return arrowPositiveJoinError(ctx, arrowPositiveJoinCommand, err)
		}
		for _, reply := range replies {
			if reply.err != nil {
				return arrowPositiveJoinError(ctx, arrowPositiveJoinCommand, reply.err)
			}
		}
		if phase != nil {
			phase.recordProbe(time.Since(probeStart), start-firstPage, replies)
		}
	}
	if err := phase.valid(ctx, pin); err != nil {
		return true, err
	}
	group := []string{arrowPositiveJoinCommand, handle, "group", string(merged), route}
	group = append(group, buildKeys...)
	groupStart := phase.start()
	replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: group}}, func(_ int, r io.Reader) error {
		batch, err := readArrowComputePage(r)
		if err != nil {
			return err
		}
		defer batch.Release()
		return consume(batch, int(slots))
	})
	if err != nil {
		return arrowPositiveJoinError(ctx, arrowPositiveJoinCommand, err)
	}
	if len(replies) != 1 {
		return true, errorf(adbc.StatusInvalidData, "invalid positive semijoin final receipt")
	}
	if replies[0].err != nil {
		return arrowPositiveJoinError(ctx, arrowPositiveJoinCommand, replies[0].err)
	}
	if phase != nil {
		phase.groupBody = replies[0].decode
		phase.groupRequest = time.Since(groupStart) - phase.groupBody
	}
	retained = false
	if err := phase.valid(ctx, pin); err != nil {
		return true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil && bitmapBytes != 0 {
		metrics.segmentNativePositiveBitmapBytes.Add(bitmapBytes)
	}
	return true, nil
}

func mergePositiveJoinPartial(r io.Reader, merged, partial []byte, slots, rows int) error {
	if _, err := io.ReadFull(r, partial); err != nil || binary.LittleEndian.Uint32(partial) != uint32(rows) {
		return errArrowSearchRESP
	}
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
		return errArrowSearchRESP
	}
	bitmap := partial[4:]
	if tail := slots % 8; tail != 0 && bitmap[len(bitmap)-1]>>tail != 0 {
		return errArrowSearchRESP
	}
	for i, bits := range bitmap {
		merged[i] |= bits
	}
	return nil
}

func arrowPositiveJoinError(ctx context.Context, command string, err error) (bool, error) {
	if strings.HasPrefix(err.Error(), "ERR unknown command") {
		return false, nil
	}
	return arrowTableJoinError(ctx, command, err)
}
