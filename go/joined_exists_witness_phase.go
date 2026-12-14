// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"
	"time"
)

const joinedExistsWitnessPhaseOption = "REDIS_ARROW_JOINED_EXISTS_WITNESS_PHASES"

type joinedExistsWitnessTraceKey struct{}

type joinedExistsWitnessTrace struct {
	candidate *semiResult
	plan      *selectPlan
	phase     *joinedExistsWitnessPhase
}

type joinedExistsWitnessPhase struct {
	complete                          bool
	totalNS, prepareCalls, buildRows  int64
	nativeNS, prepareNS, probeMergeNS int64
	partialMergeNS, finishNS, pinNS   int64
	pinCalls, probeWaves, probeCalls  int64
	buildPages, probePages, keys      int64
}

type joinedExistsWitnessBreakdown [3]joinedExistsWitnessPhase

func observeJoinedExistsWitnesses(m *arrowHashScanMetrics) *joinedExistsWitnessBreakdown {
	if m == nil || os.Getenv(joinedExistsWitnessPhaseOption) != "1" ||
		os.Getenv(joinedExistsNativeFirstOption) != "1" {
		return nil
	}
	return new(joinedExistsWitnessBreakdown)
}

func (p *joinedExistsWitnessBreakdown) publish(m *arrowHashScanMetrics) {
	if p == nil || m == nil {
		return
	}
	for _, leaf := range p {
		if !leaf.complete {
			return
		}
	}
	m.joinedExistsWitnessPhases.CompareAndSwap(nil, p)
}

func (p *joinedExistsWitnessBreakdown) export(counters map[string]int64) {
	for i, leaf := range p {
		prefix := "joined_exists_witness_" + strconv.Itoa(i+1) + "_"
		counters[prefix+"total_ns"] = leaf.totalNS
		counters[prefix+"native_ns"] = leaf.nativeNS
		counters[prefix+"prepare_ns"] = leaf.prepareNS
		counters[prefix+"prepare_calls"] = leaf.prepareCalls
		counters[prefix+"probe_merge_ns"] = leaf.probeMergeNS
		counters[prefix+"partial_merge_ns"] = leaf.partialMergeNS
		counters[prefix+"finish_ns"] = leaf.finishNS
		counters[prefix+"pin_ns"] = leaf.pinNS
		counters[prefix+"pin_calls"] = leaf.pinCalls
		counters[prefix+"probe_waves"] = leaf.probeWaves
		counters[prefix+"probe_calls"] = leaf.probeCalls
		counters[prefix+"build_pages"] = leaf.buildPages
		counters[prefix+"build_rows"] = leaf.buildRows
		counters[prefix+"probe_pages"] = leaf.probePages
		counters[prefix+"keys"] = leaf.keys
	}
}

func (p *joinedExistsWitnessPhase) validatePin(ctx context.Context, pin *snapshotPin) error {
	if p == nil {
		return pin.valid(ctx)
	}
	start := time.Now()
	err := pin.valid(ctx)
	p.pinCalls++
	p.pinNS += time.Since(start).Nanoseconds()
	return err
}
