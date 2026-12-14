// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

const webUnionPhaseObserverOption = "REDIS_ARROW_WEB_UNION_PHASE_OBSERVER"

type webUnionObserverKey struct{}

type webUnionMetrics struct {
	cteCalls, cteNs, cteRows                 atomic.Int64
	aggregateCalls, aggregateInputNs, groups atomic.Int64
	finalizeNs, aggregateOutputRows          atomic.Int64
	leaves                                   [2]webUnionLeafMetrics
}

type webUnionLeafMetrics struct {
	eager, streamed, ns, rows, batches, bytes           atomic.Int64
	outerLeafDemands, outerLeafFact, outerLeafCandidate atomic.Int64
}

type webUnionLeafMeasurement struct {
	m                                                      *arrowHashScanMetrics
	slot                                                   int
	start                                                  time.Time
	batches, bytes, outerDemand, outerFact, outerCandidate int64
}

func webUnionShape(sel *SelectStmt) bool {
	if sel == nil || sel.FromSelect == nil || len(sel.Joins) != 2 || len(sel.Items) != 5 || len(sel.GroupBy) != 1 {
		return false
	}
	for _, j := range sel.Joins {
		if !j.Comma || j.Table == nil {
			return false
		}
	}
	u := sel.FromSelect.SetOp
	return u != nil && u.Op == "UNION" && u.All && u.Left != nil && u.Right != nil &&
		u.Left.From != nil && u.Right.From != nil && len(u.Left.Items) == 6 && len(u.Right.Items) == 6 &&
		len(u.Left.Joins) == 0 && len(u.Right.Joins) == 1 && u.Right.Joins[0].Kind == "LEFT" &&
		u.Right.Joins[0].Table != nil && u.Right.Joins[0].On != nil
}

func (e *executor) webUnionCTEMetrics(ctx context.Context, def *CTE) *arrowHashScanMetrics {
	if len(e.ctes) == 0 || len(e.ctes[len(e.ctes)-1]) != 3 || e.planOnly || e.outer != nil ||
		os.Getenv(webUnionPhaseObserverOption) != "1" || !webUnionShape(def.Select) {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != e.store || scope.pin == nil || scope.write || scope.operation || scope.maintenance ||
		scope.pin.shared != nil || scope.partition || ctx.Value(webUnionObserverKey{}) != nil {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return m
}

func webUnionAggregateMetrics(ctx context.Context, plan *selectPlan) *webUnionMetrics {
	if m, _ := ctx.Value(webUnionObserverKey{}).(*arrowHashScanMetrics); m != nil && webUnionShape(plan.sel) {
		return &m.webUnion
	}
	return nil
}

func beginWebUnionLeaf(ctx context.Context, p *selectPlan, i int) webUnionLeafMeasurement {
	m, _ := ctx.Value(webUnionObserverKey{}).(*arrowHashScanMetrics)
	if m == nil || p == nil || p.setop == nil || len(p.items) != 6 ||
		p.setop.left == nil || p.setop.right == nil || p.setop.left.meta == nil || p.setop.right.meta == nil ||
		p.setop.left.meta.join != nil || p.setop.right.meta.join == nil {
		return webUnionLeafMeasurement{}
	}
	return webUnionLeafMeasurement{m: m, slot: i, start: time.Now(), batches: m.wireBatches.Load(), bytes: m.ipcBytes.Load(),
		outerDemand: m.outerLeafDemands.Load(), outerFact: m.outerLeafFactRows.Load(), outerCandidate: m.outerLeafCandidateRows.Load()}
}

func (p webUnionLeafMeasurement) finish(rows int, streamed bool) {
	if p.m == nil {
		return
	}
	m := p.m
	leaf := &m.webUnion.leaves[p.slot]
	if streamed {
		leaf.streamed.Add(1)
	} else {
		leaf.eager.Add(1)
	}
	leaf.ns.Add(time.Since(p.start).Nanoseconds())
	leaf.rows.Add(int64(rows))
	leaf.batches.Add(m.wireBatches.Load() - p.batches)
	leaf.bytes.Add(m.ipcBytes.Load() - p.bytes)
	leaf.outerLeafDemands.Add(m.outerLeafDemands.Load() - p.outerDemand)
	leaf.outerLeafFact.Add(m.outerLeafFactRows.Load() - p.outerFact)
	leaf.outerLeafCandidate.Add(m.outerLeafCandidateRows.Load() - p.outerCandidate)
}

func (m *webUnionMetrics) export(out map[string]int64) {
	if m.cteCalls.Load() == 0 {
		return
	}
	out["web_union_cte_calls"] = m.cteCalls.Load()
	out["web_union_cte_ns"] = m.cteNs.Load()
	out["web_union_cte_rows"] = m.cteRows.Load()
	out["web_union_aggregate_calls"] = m.aggregateCalls.Load()
	out["web_union_aggregate_input_ns"] = m.aggregateInputNs.Load()
	out["web_union_groups"] = m.groups.Load()
	out["web_union_finalize_ns"] = m.finalizeNs.Load()
	out["web_union_aggregate_output_rows"] = m.aggregateOutputRows.Load()
	for i := range m.leaves {
		b := &m.leaves[i]
		prefix := "web_union_leaf_" + strconv.Itoa(i) + "_"
		out[prefix+"eager"] = b.eager.Load()
		out[prefix+"streamed"] = b.streamed.Load()
		out[prefix+"ns"] = b.ns.Load()
		out[prefix+"rows"] = b.rows.Load()
		out[prefix+"wire_batches"] = b.batches.Load()
		out[prefix+"ipc_bytes"] = b.bytes.Load()
		out[prefix+"outer_leaf_demands"] = b.outerLeafDemands.Load()
		out[prefix+"outer_leaf_fact_rows"] = b.outerLeafFact.Load()
		out[prefix+"outer_leaf_candidate_rows"] = b.outerLeafCandidate.Load()
	}
}
