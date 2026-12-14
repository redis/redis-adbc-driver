// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"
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

func TestNativePositiveJoinPhaseObserver(t *testing.T) {
	var metrics arrowHashScanMetrics
	t.Setenv(nativePositiveJoinPhaseOption, "0")
	if disabled := observeNativePositiveJoin(&metrics); disabled != nil || !disabled.start().IsZero() {
		t.Fatal("disabled observer allocated a phase or started a clock")
	}
	const prepare = "segment_native_positive_prepare_ns"
	counters := readNativePositivePhaseCounters(t, &metrics)
	if _, present := counters[prepare]; present {
		t.Fatal("unobserved statement exported native positive phases")
	}

	t.Setenv(nativePositiveJoinPhaseOption, "1")
	phase := observeNativePositiveJoin(&metrics)
	if phase == nil {
		t.Fatal("enabled observer did not start")
	}
	phase.prepare = 5 * time.Nanosecond
	phase.pin, phase.pinCalls = 12*time.Nanosecond, 2
	phase.recordProbe(23*time.Nanosecond, 11, []arrowHashReply{{decode: 4 * time.Nanosecond}, {decode: 8 * time.Nanosecond}})
	phase.recordProbe(20*time.Nanosecond, 3, []arrowHashReply{{decode: 7 * time.Nanosecond}})
	metrics.segmentNativePositivePhase.Store(phase)
	counters = readNativePositivePhaseCounters(t, &metrics)
	for key, want := range map[string]int64{
		prepare: 5, "segment_native_positive_pin_valid_ns": 12, "segment_native_positive_pin_valid_calls": 2,
		"segment_native_positive_probe_request_ns": 24, "segment_native_positive_probe_body_ns": 19,
		"segment_native_positive_probe_waves": 2, "segment_native_positive_probe_commands": 3,
		"segment_native_positive_probe_pages": 14,
	} {
		if got := counters[key]; got != want {
			t.Errorf("%s = %d, want %d", key, got, want)
		}
	}
}

func TestNativePositiveAdvisoryCountScope(t *testing.T) {
	t.Setenv(nativePositiveJoinPhaseOption, "1")
	sq := &Subquery{Kind: SubqueryExists, semi: &semiJoin{}}
	plan := &selectPlan{meta: &tableMeta{}, sel: &SelectStmt{
		GroupBy: []Expr{&ColumnRef{Name: "priority"}},
		Where:   sq,
	}}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	if gotCtx, obs := observeNativePositivePlanWhere(ctx, plan); gotCtx != ctx || obs != nil {
		t.Fatal("startup observer is required for early phase clocks")
	}
	metrics.startup = &queryStartupMetrics{}
	scoped, obs := observeNativePositivePlanWhere(ctx, plan)
	if obs == nil || nativePositiveSizingPhase(scoped, sq) != obs.phase {
		t.Fatal("expected the exact EXISTS to own the sizing phase")
	}
	other := *sq
	otherPlan := *plan
	if nativePositiveSizingPhase(scoped, &other) != nil ||
		nativePositivePlanningPhase(scoped, &otherPlan, sq) != nil {
		t.Fatal("planning phase escaped the original query and witness")
	}
	obs.counting = false
	if nativePositiveSizingPhase(scoped, sq) != nil ||
		nativePositivePlanningPhase(scoped, plan, sq) != obs.phase {
		t.Fatal("sizing must stop before the native read")
	}
	obs.phase.planWhere = 37 * time.Nanosecond
	obs.phase.sizingCount = 29 * time.Nanosecond
	obs.phase.sizingCountCalls = 1
	metrics.segmentNativePositivePhase.Store(obs.phase)
	out := readNativePositivePhaseCounters(t, metrics)
	if out["segment_native_positive_plan_where_ns"] != 37 ||
		out["segment_native_positive_sizing_count_ns"] != 29 ||
		out["segment_native_positive_sizing_count_calls"] != 1 {
		t.Fatal("expected numeric advisory count nested in initial planWhere")
	}
}

func readNativePositivePhaseCounters(t *testing.T, metrics *arrowHashScanMetrics) map[string]int64 {
	t.Helper()
	var counters map[string]int64
	if err := json.Unmarshal([]byte(metrics.json()), &counters); err != nil {
		t.Fatal(err)
	}
	return counters
}
