// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"slices"
)

const arrowSegmentKeyWitnessCommand = "ARROW.SEGMENT.KEYWITNESS"

const (
	arrowSemiWitnessRecordBytes = 25
	arrowSemiWitnessMaxKeys     = 32_768
	arrowSemiWitnessMaxMembers  = 4
	arrowSemiWitnessMaxRows     = 1 << 20
)

type semiWitnessRange struct{ min, max int64 }

type semiWitnessSet struct {
	requested map[int64]struct{}
	ranges    map[int64]semiWitnessRange
}

type semiWitnessFilter struct {
	Left  string `json:"left"`
	Op    string `json:"op"`
	Right string `json:"right"`
}

type semiWitnessPlan struct {
	sq           *Subquery
	key, witness string
	filter       *semiWitnessFilter
}

func (e *executor) bindProjectedSemiWitness(ctx context.Context, sq *Subquery) (semiWitnessPlan, bool) {
	sj := sq.semi
	if sq.Kind != SubqueryExists || sj.joined || len(sj.outer) != 1 || len(sj.resid) != 1 ||
		!sj.types[0].Kind.isInteger() || !sj.resid[0].typ.Kind.isInteger() {
		return semiWitnessPlan{}, false
	}
	switch sj.resid[0].op {
	case "<>", "<", "<=", ">", ">=":
	default:
		return semiWitnessPlan{}, false
	}
	plan, meta := sj.plan, sj.plan.meta
	if meta == nil || !e.sharedSemiBody(ctx, plan) || !e.scalarCohortSource(ctx, meta) || meta.SnapshotOverlay ||
		len(meta.SnapshotSegments) != 0 || *meta.SnapshotRows > arrowSemiWitnessMaxRows || len(plan.items) != 2 {
		return semiWitnessPlan{}, false
	}
	p := meta.SnapshotArrow
	if p == nil || p.Data != snapshotDataID(meta.prefix()) {
		return semiWitnessPlan{}, false
	}
	slot := func(expr Expr) (columnMeta, bool) {
		col, ok := arrowFixedColumn(meta, expr)
		if !ok {
			return columnMeta{}, false
		}
		scale, exists := p.columnScale(col.field())
		return col, exists && scale == 0
	}
	k, keyOK := slot(plan.items[0].expr)
	v, witnessOK := slot(plan.items[1].expr)
	if !keyOK || !witnessOK || !k.Type.Kind.isInteger() || !v.Type.Kind.isInteger() {
		return semiWitnessPlan{}, false
	}
	result := semiWitnessPlan{sq: sq, key: k.field(), witness: v.field()}
	if plan.sel.Where == nil {
		return result, true
	}
	b, ok := plan.sel.Where.(*Binary)
	if !ok || b.nested || !isComparison(b.Op) {
		return semiWitnessPlan{}, false
	}
	l, leftOK := slot(b.L)
	r, rightOK := slot(b.R)
	if !leftOK || !rightOK || !(l.Type.Kind.isInteger() && r.Type.Kind.isInteger() ||
		l.Type.Kind == KindDate && r.Type.Kind == KindDate) {
		return semiWitnessPlan{}, false
	}
	result.filter = &semiWitnessFilter{Left: l.field(), Right: r.field(), Op: b.Op}
	return result, true
}

// Use the outer rows already materialized by the relational join to bound
// the results. Compatible siblings read the projection once per page batch.
func (e *executor) projectedSemiWitnesses(ctx context.Context, probes []*Subquery, rows []map[string]Value) map[*Subquery]bool {
	if len(probes) == 0 || len(rows) < 64 || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEY_WITNESS") || e.store == nil || e.store.flexEnabled() {
		return nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentKeyWitness {
		return nil
	}
	var plans []semiWitnessPlan
	for _, sq := range probes {
		if plan, ok := e.bindProjectedSemiWitness(ctx, sq); ok {
			plans = append(plans, plan)
		}
	}
	done := make(map[*Subquery]bool)
	for i, plan := range plans {
		if _, attempted := done[plan.sq]; attempted {
			continue
		}
		sj := plan.sq.semi
		members := []semiWitnessPlan{plan}
		for _, sibling := range plans[i+1:] {
			sb := sibling.sq.semi
			if len(members) == arrowSemiWitnessMaxMembers {
				break
			}
			if _, attempted := done[sibling.sq]; !attempted && plan.key == sibling.key && plan.witness == sibling.witness &&
				sj.outer[0] == sb.outer[0] && sameSemiTable(sj.plan.meta, sb.plan.meta) {
				members = append(members, sibling)
			}
		}
		for _, member := range members {
			done[member.sq] = false
		}
		if !e.readProjectedSemiWitnesses(ctx, members, rows) {
			continue
		}
		for _, member := range members {
			done[member.sq] = true
		}
	}
	return done
}

func (e *executor) readProjectedSemiWitnesses(ctx context.Context, plans []semiWitnessPlan, rows []map[string]Value) bool {
	first := plans[0]
	sj := first.sq.semi
	m := sj.plan.meta
	p := m.SnapshotArrow
	requested := make(map[int64]struct{})
	for i, row := range rows {
		if i%semiProbePage == 0 && cancelled(ctx) != nil {
			return false
		}
		v := row[sj.outer[0].name]
		if v.Null || !v.T.Kind.isInteger() {
			continue
		}
		requested[v.I] = struct{}{}
		if len(requested) > arrowSemiWitnessMaxKeys {
			return false
		}
	}
	// Avoid a projection scan for a handful of point queries.
	if int64(len(requested)) < 64+(*m.SnapshotRows+4095)/4096 {
		return false
	}
	pages, err := p.allPages(*m.SnapshotRows)
	if err != nil || len(pages) == 0 {
		return false
	}
	keys := make([]int64, 0, len(requested))
	for k := range requested {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	keyBytes := make([]byte, 0, len(keys)*8)
	for _, k := range keys {
		keyBytes = binary.LittleEndian.AppendUint64(keyBytes, uint64(k))
	}
	keyArg := string(keyBytes)
	sets := make([]*semiWitnessSet, len(plans))
	filters := make([]*semiWitnessFilter, len(plans))
	for i, plan := range plans {
		filters[i] = plan.filter
		sets[i] = &semiWitnessSet{requested: requested, ranges: make(map[int64]semiWitnessRange)}
	}
	spec, err := json.Marshal(filters)
	if err != nil {
		return false
	}
	program := string(spec)
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return false
	}
	pin := snapshotOf(ctx).pin
	pagesRead, bytesRead := 0, 0
	// Include space for the physical page keys and RESP framing.
	pipeline := min(4, arrowHashScanRequestBytes/(len(keyArg)+len(program)+8192))
	for start := 0; start < len(pages); {
		if err := pin.valid(ctx); err != nil {
			return false
		}
		var requests []arrowHashRequest
		for len(requests) < pipeline && start < len(pages) {
			end := min(start+arrowSegmentKeysetPages, len(pages))
			args := []string{arrowSegmentKeyWitnessCommand, first.key, first.witness, program, keyArg}
			for _, i := range pages[start:end] {
				args = append(args, arrowSegmentKey(m.prefix(), i))
			}
			requests = append(requests, arrowHashRequest{args: args})
			pagesRead += end - start
			start = end
		}
		replies, err := wire.requestArrowHashBatch(ctx, requests, func(_ int, input io.Reader) error {
			return mergeSemiWitnessReply(input, sets)
		})
		if err != nil || len(replies) != len(requests) {
			return false
		}
		for _, reply := range replies {
			if reply.err != nil {
				return false
			}
			bytesRead += reply.bytes
		}
	}
	if err := pin.valid(ctx); err != nil {
		return false
	}
	for i, plan := range plans {
		e.semiJoinState(ctx, plan.sq).projectedWitness = sets[i]
	}
	if metrics, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		metrics.segmentSemiWitnessPages.Add(int64(pagesRead))
		metrics.segmentSemiWitnessBytes.Add(int64(bytesRead))
		metrics.managedSegmentPages.Add(int64(pagesRead))
	}
	return true
}

func mergeSemiWitnessReply(input io.Reader, sets []*semiWitnessSet) error {
	limit := arrowSemiWitnessRecordBytes * len(sets) * len(sets[0].requested)
	data, err := io.ReadAll(io.LimitReader(input, int64(limit+1)))
	if err != nil {
		return err
	}
	if len(data) > limit || len(data)%arrowSemiWitnessRecordBytes != 0 {
		return errArrowSearchRESP
	}
	lastMember := -1
	var lastKey int64
	for len(data) > 0 {
		member := int(data[0])
		key := int64(binary.LittleEndian.Uint64(data[1:9]))
		lo := int64(binary.LittleEndian.Uint64(data[9:17]))
		hi := int64(binary.LittleEndian.Uint64(data[17:25]))
		data = data[arrowSemiWitnessRecordBytes:]
		if member >= len(sets) || member < lastMember || member == lastMember && key <= lastKey || lo > hi {
			return errArrowSearchRESP
		}
		set := sets[member]
		if _, asked := set.requested[key]; !asked {
			return errArrowSearchRESP
		}
		if before, ok := set.ranges[key]; ok {
			lo, hi = min(lo, before.min), max(hi, before.max)
		}
		set.ranges[key] = semiWitnessRange{min: lo, max: hi}
		lastMember, lastKey = member, key
	}
	return nil
}

func (s *semiWitnessSet) eval(env *evalEnv, sj *semiJoin) (Value, bool, error) {
	ref := sj.outer[0]
	key, err := env.lookupUp(ref.name, ref.up)
	if err != nil {
		return Value{}, false, err
	}
	if key.Null {
		return boolValue(false), true, nil
	}
	if !key.T.Kind.isInteger() {
		return Value{}, false, nil
	}
	if _, ok := s.requested[key.I]; !ok {
		return Value{}, false, nil
	}
	bounds, ok := s.ranges[key.I]
	if !ok {
		return boolValue(false), true, nil
	}
	residual := sj.resid[0]
	value, err := env.lookupUp(residual.outer.name, residual.outer.up)
	if err != nil {
		return Value{}, false, err
	}
	if value.Null {
		return boolValue(false), true, nil
	}
	if !value.T.Kind.isInteger() {
		return Value{}, false, nil
	}
	if residual.op == "<>" {
		return boolValue(bounds.min != value.I || bounds.max != value.I), true, nil
	}
	left, right := bounds.min, value.I
	// The minimum witnesses inner < outer, and the maximum witnesses
	// inner > outer. Reverse both choices for outer op inner.
	if (residual.op == "<" || residual.op == "<=") != residual.innerLeft {
		left = bounds.max
	}
	if !residual.innerLeft {
		left, right = right, left
	}
	v, err := binaryOp(residual.op, intValue(typeInt64, left), intValue(typeInt64, right), env.zone())
	return v, true, err
}
