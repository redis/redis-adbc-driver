// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strconv"
	"sync/atomic"
	"time"
)

const projectedUnionPhaseObserverOption = "REDIS_ARROW_PROJECTED_UNION_PHASE_OBSERVER"

type projectedUnionOperandPhaseKey struct{}

// The three measured intervals are disjoint. Decode/merge covers processing
// native reply bodies and materializing fixed groups. Finish covers evaluation
// of the original SELECT items for those groups. Visit covers coercion, key
// construction and insertion in the shared set, including ordinary operands.
type projectedUnionOperandPhase struct {
	plan                *selectPlan
	decodeMerge, finish time.Duration
	replyRows, groups   int64
	complete            bool
}

func (p *projectedUnionOperandPhase) finishDecodeMerge(start time.Time) {
	p.decodeMerge += time.Since(start)
}

type projectedUnionObserver struct {
	arms  [maxSharedUnionDistinctLeaves]projectedUnionOperandPhase
	visit time.Duration
}

type projectedUnionArmMetrics struct {
	replyRows, groups atomic.Int64
	complete          atomic.Bool
}

type projectedUnionPhaseMetrics struct {
	arms                       [maxSharedUnionDistinctLeaves]projectedUnionArmMetrics
	decodeMerge, finish, visit atomic.Int64
}

func (m *arrowHashScanMetrics) recordProjectedUnionPhases(observer *projectedUnionObserver) {
	metrics := m.projectedUnionPhases.Load()
	if metrics == nil {
		metrics = &projectedUnionPhaseMetrics{}
		if !m.projectedUnionPhases.CompareAndSwap(nil, metrics) {
			metrics = m.projectedUnionPhases.Load()
		}
	}
	metrics.visit.Add(observer.visit.Nanoseconds())
	for i, phase := range observer.arms {
		if !phase.complete {
			continue
		}
		metrics.decodeMerge.Add(phase.decodeMerge.Nanoseconds())
		metrics.finish.Add(phase.finish.Nanoseconds())
		arm := &metrics.arms[i]
		arm.replyRows.Add(phase.replyRows)
		arm.groups.Add(phase.groups)
		arm.complete.Store(true)
	}
}

func (p *projectedUnionPhaseMetrics) appendCounters(counters map[string]int64) {
	counters["projected_union_operand_decode_merge_ns"] = p.decodeMerge.Load()
	counters["projected_union_operand_finish_ns"] = p.finish.Load()
	counters["shared_union_distinct_visit_ns"] = p.visit.Load()
	for i := range p.arms {
		arm := &p.arms[i]
		if arm.complete.Load() {
			prefix := "projected_union_operand_arm_" + strconv.Itoa(i+1)
			counters[prefix+"_reply_rows"] = arm.replyRows.Load()
			counters[prefix+"_groups"] = arm.groups.Load()
		}
	}
}
