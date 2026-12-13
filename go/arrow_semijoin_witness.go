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
)

const (
	arrowSegmentKeyWitnessCommand        = "ARROW.SEGMENT.KEYWITNESS"
	arrowSegmentCompactKeyWitnessCommand = "ARROW.SEGMENT.KEYWITNESS.V2"
)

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
	self      bool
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
	membership   bool
}

func (e *executor) bindProjectedSemiWitness(ctx context.Context, sq *Subquery, membership bool) (semiWitnessPlan, bool) {
	sj := sq.semi
	if sq.Kind != SubqueryExists || sj.joined || len(sj.outer) != 1 || !sj.types[0].Kind.isInteger() {
		return semiWitnessPlan{}, false
	}
	if membership {
		if len(sj.resid) != 0 || sj.plan.sel.Where == nil {
			return semiWitnessPlan{}, false
		}
	} else {
		if len(sj.resid) != 1 || !sj.resid[0].typ.Kind.isInteger() {
			return semiWitnessPlan{}, false
		}
		switch sj.resid[0].op {
		case "<>", "<", "<=", ">", ">=":
		default:
			return semiWitnessPlan{}, false
		}
	}
	plan, meta := sj.plan, sj.plan.meta
	if meta == nil || !e.sharedSemiBody(ctx, plan) || !e.scalarCohortSource(ctx, meta) || meta.SnapshotOverlay ||
		len(meta.SnapshotSegments) != 0 || *meta.SnapshotRows > arrowSemiWitnessMaxRows || len(plan.items) != len(sj.resid)+1 {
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
	if !keyOK || !k.Type.Kind.isInteger() {
		return semiWitnessPlan{}, false
	}
	v := k
	if !membership {
		var ok bool
		v, ok = slot(plan.items[1].expr)
		if !ok || !v.Type.Kind.isInteger() {
			return semiWitnessPlan{}, false
		}
	}
	result := semiWitnessPlan{sq: sq, key: k.field(), witness: v.field(), membership: membership && !sq.Not}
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
	return e.projectedSemiWitnessValues(ctx, probes, len(rows), func(row int, column string) Value {
		return rows[row][column]
	})
}

func (e *executor) projectedSemiWitnessValues(ctx context.Context, probes []*Subquery, count int,
	value func(int, string) Value,
) map[*Subquery]bool {
	if len(probes) == 0 || count < 64 || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEY_WITNESS") || e.store == nil || e.store.flexEnabled() {
		return nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentKeyWitness && !direct.segmentCompactKeyWitness {
		return nil
	}
	compact := direct.segmentCompactKeyWitness && arrowReadOptimizationEnabled("REDIS_ARROW_COMPACT_KEY_WITNESS")
	if !compact && !direct.segmentKeyWitness {
		return nil
	}
	var plans []semiWitnessPlan
	for _, sq := range probes {
		if plan, ok := e.bindProjectedSemiWitness(ctx, sq, false); ok {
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
		if !e.readProjectedSemiWitnesses(ctx, members, count, value, compact, direct.segmentKeyWitness) {
			continue
		}
		for _, member := range members {
			done[member.sq] = true
		}
	}
	return done
}

type semiWitnessPage struct {
	index, first, end int
}

// Only use bounds after validating the entire manifest. Legacy pages may
// lack secondary integer bounds, in which case every requested key is possible.
func selectSemiWitnessPages(p *arrowSegmentProjection, pages []int, field string, keys []int64, pruning bool) []semiWitnessPage {
	selected := make([]semiWitnessPage, 0, len(pages))
	for _, i := range pages {
		first, end := 0, len(keys)
		if pruning {
			if bounds, known := segmentJoinFieldBounds(p, field, p.Pages[i]); known {
				if bounds.Min > bounds.Max {
					continue // The primary projection field is entirely NULL.
				}
				first, _ = slices.BinarySearch(keys, bounds.Min)
				var inclusive bool
				end, inclusive = slices.BinarySearch(keys, bounds.Max)
				if inclusive {
					end++
				}
			}
		}
		if first < end {
			selected = append(selected, semiWitnessPage{index: i, first: first, end: end})
		}
	}
	return selected
}

// Each span is a slice of the same sorted requested keys. Send their union
// once per command, retaining signed order and removing overlaps.
func semiWitnessBatchKeys(keys []int64, pages []semiWitnessPage) []int64 {
	var spans [arrowSegmentKeysetPages]semiWitnessPage
	n := copy(spans[:], pages)
	for _, span := range spans[:n] {
		if span.first == 0 && span.end == len(keys) {
			return keys
		}
	}
	slices.SortFunc(spans[:n], func(a, b semiWitnessPage) int { return a.first - b.first })
	if n == 1 {
		return keys[spans[0].first:spans[0].end]
	}
	var result []int64
	end := 0
	for _, span := range spans[:n] {
		if span.end > end {
			result = append(result, keys[max(end, span.first):span.end]...)
			end = span.end
		}
	}
	return result
}

func encodeSemiWitnessKeys(keys []int64) string {
	buf := make([]byte, 0, len(keys)*8)
	for _, k := range keys {
		buf = binary.LittleEndian.AppendUint64(buf, uint64(k))
	}
	return string(buf)
}

func (e *executor) readProjectedSemiWitnesses(ctx context.Context, plans []semiWitnessPlan, count int,
	value func(int, string) Value, compact, legacy bool,
) bool {
	first := plans[0]
	sj := first.sq.semi
	m := sj.plan.meta
	p := m.SnapshotArrow
	requested := make(map[int64]struct{})
	for i := range count {
		if i%semiProbePage == 0 && cancelled(ctx) != nil {
			return false
		}
		v := value(i, sj.outer[0].name)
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
	selected := selectSemiWitnessPages(p, pages, first.key, keys, arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEY_WITNESS_PRUNING"))
	if len(selected) == 0 {
		// Keep the existing command/ACL path when the entire request would
		// otherwise be answered from the descriptor alone.
		selected = selectSemiWitnessPages(p, pages, first.key, keys, false)
	}
	filters := make([]*semiWitnessFilter, len(plans))
	for i, plan := range plans {
		filters[i] = plan.filter
	}
	spec, err := json.Marshal(filters)
	if err != nil {
		return false
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return false
	}
	input := semiWitnessRead{wire: wire, prefix: m.prefix(), key: first.key, witness: first.witness,
		program: string(spec), keys: keys, pages: selected, requested: requested, members: len(plans),
		pruneResolved: len(plans) == 1 && first.membership && first.key == first.witness &&
			os.Getenv("REDIS_ARROW_PRUNE_RESOLVED_WITNESS") == "1"}
	sets, receipt, ok := input.run(ctx, compact)
	if compact && !ok && legacy && cancelled(ctx) == nil {
		sets, receipt, ok = input.run(ctx, false)
	}
	if !ok {
		return false
	}
	for i, plan := range plans {
		e.semiJoinState(ctx, plan.sq).projectedWitness = sets[i]
	}
	if metrics, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		pruned := int64(len(pages)) - receipt.pages
		metrics.segmentSemiWitnessPages.Add(receipt.pages)
		metrics.segmentSemiWitnessBytes.Add(receipt.replyBytes)
		metrics.segmentSemiWitnessPruned.Add(pruned)
		metrics.segmentSemiWitnessKeyBytes.Add(receipt.requestKeyBytes)
		metrics.segmentSemiWitnessWaves.Add(receipt.waves)
		metrics.segmentSemiWitnessStreamed.Add(receipt.streamed)
		metrics.segmentSemiWitnessCursorHits.Add(receipt.cursorHits)
		metrics.segmentSemiWitnessCompact.Add(receipt.compactReplies)
		metrics.managedSegmentPages.Add(receipt.pages)
		metrics.managedSegmentSkipped.Add(pruned)
	}
	return true
}

type semiWitnessRead struct {
	wire                          *connectionImpl
	prefix, key, witness, program string
	keys                          []int64
	pages                         []semiWitnessPage
	requested                     map[int64]struct{}
	members                       int
	pruneResolved                 bool
}

type semiWitnessReceipt struct {
	replyBytes, requestKeyBytes                 int64
	waves, streamed, cursorHits, compactReplies int64
	pages                                       int64
}

// Translate original page ranges to the sorted unresolved keys. The upper
// endpoint is inclusive, including when it is the largest signed key.
func unresolvedSemiWitnessPages(out []semiWitnessPage, pages []semiWitnessPage, original, remaining []int64) []semiWitnessPage {
	for _, page := range pages {
		first, _ := slices.BinarySearch(remaining, original[page.first])
		end, inclusive := slices.BinarySearch(remaining, original[page.end-1])
		if inclusive {
			end++
		}
		if first < end {
			out = append(out, semiWitnessPage{index: page.index, first: first, end: end})
		}
	}
	return out
}

func (r semiWitnessRead) run(ctx context.Context, compact bool) ([]*semiWitnessSet, semiWitnessReceipt, bool) {
	var receipt semiWitnessReceipt
	command, encode := arrowSegmentKeyWitnessCommand, encodeSemiWitnessKeys
	if compact {
		command, encode = arrowSegmentCompactKeyWitnessCommand, encodeCompactSemiWitnessKeys
	}
	fullKeyArg := encode(r.keys)
	sets := make([]*semiWitnessSet, r.members)
	for i := range sets {
		sets[i] = &semiWitnessSet{requested: r.requested, ranges: make(map[int64]semiWitnessRange), self: r.pruneResolved}
	}
	remaining := r.keys
	pin := snapshotOf(ctx).pin
	streamReplies := compact || arrowReadOptimizationEnabled("REDIS_ARROW_WITNESS_STREAM_REPLY")
	orderedKeys := arrowReadOptimizationEnabled("REDIS_ARROW_WITNESS_ORDERED_VALIDATION")
	adaptive := arrowReadOptimizationEnabled("REDIS_ARROW_WITNESS_ADAPTIVE_PIPELINE")
	// The legacy budget uses the full list in every slot. The narrowed
	// budget can pack more requests without exceeding the same byte cap.
	pipeline := 4
	if !adaptive {
		pipeline = min(pipeline, arrowHashScanRequestBytes/(len(fullKeyArg)+len(r.program)+8192))
		if pipeline == 0 {
			return nil, semiWitnessReceipt{}, false
		}
	}
	for start := 0; start < len(r.pages); {
		if err := pin.valid(ctx); err != nil {
			return nil, semiWitnessReceipt{}, false
		}
		var requestSlots [4]arrowHashRequest
		var batchKeys [4][]int64
		count, requestBytes := 0, 0
		for count < pipeline && start < len(r.pages) {
			end := min(start+arrowSegmentKeysetPages, len(r.pages))
			batch := r.pages[start:end]
			if len(remaining) < len(r.keys) {
				var scratch [arrowSegmentKeysetPages]semiWitnessPage
				batch = unresolvedSemiWitnessPages(scratch[:0], batch, r.keys, remaining)
				if len(batch) == 0 {
					start = end
					continue
				}
			}
			wanted := semiWitnessBatchKeys(remaining, batch)
			keyArg := fullKeyArg
			if len(wanted) < len(r.keys) {
				keyArg = encode(wanted)
			}
			args := make([]string, 0, 5+len(batch))
			args = append(args, command, r.key, r.witness, r.program, keyArg)
			for _, page := range batch {
				args = append(args, arrowSegmentKey(r.prefix, page.index))
			}
			if adaptive {
				size := semiWitnessRequestBytes(args)
				if size > arrowHashScanRequestBytes {
					return nil, semiWitnessReceipt{}, false
				}
				if requestBytes+size > arrowHashScanRequestBytes {
					break
				}
				requestBytes += size
			}
			requestSlots[count] = arrowHashRequest{args: args, discardAfterServerError: compact}
			batchKeys[count] = wanted
			count++
			receipt.requestKeyBytes += int64(len(keyArg))
			receipt.pages += int64(len(batch))
			start = end
		}
		if count == 0 {
			break
		}
		requests := requestSlots[:count]
		receipt.waves++
		replies, err := r.wire.requestArrowHashBatch(ctx, requests, func(i int, input io.Reader) error {
			if compact {
				if err := mergeCompactSemiWitnessReply(input, sets, batchKeys[i]); err != nil {
					return err
				}
				receipt.compactReplies++
				receipt.streamed++
				return nil
			}
			hits, err := mergeSemiWitnessReply(input, sets, batchKeys[i], streamReplies, orderedKeys)
			if err == nil {
				receipt.cursorHits += hits
				if streamReplies {
					receipt.streamed++
				}
			}
			return err
		})
		if err != nil || len(replies) != len(requests) {
			return nil, semiWitnessReceipt{}, false
		}
		for _, reply := range replies {
			if reply.err != nil {
				return nil, semiWitnessReceipt{}, false
			}
			receipt.replyBytes += int64(reply.bytes)
		}
		if r.pruneResolved && start < len(r.pages) && len(sets[0].ranges) > len(r.keys)-len(remaining) {
			if len(remaining) == len(r.keys) {
				remaining = slices.Clone(r.keys)
			}
			remaining = slices.DeleteFunc(remaining, func(key int64) bool {
				_, proved := sets[0].ranges[key]
				return proved
			})
			if len(remaining) == 0 {
				break
			}
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, semiWitnessReceipt{}, false
	}
	return sets, receipt, true
}

// RESP array and bulk headers need less than this allowance for a
// request bounded by arrowHashScanRequestBytes.
func semiWitnessRequestBytes(args []string) int {
	size := 16
	for _, arg := range args {
		size += len(arg) + 20
	}
	return size
}

type semiWitnessDecoder struct {
	member  int
	lastKey int64
	next    int
	hits    int64
	ordered bool
}

func mergeSemiWitnessReply(input io.Reader, sets []*semiWitnessSet, requested []int64, stream, ordered bool) (int64, error) {
	limit := arrowSemiWitnessRecordBytes * len(sets) * len(requested)
	reader := &io.LimitedReader{R: input, N: int64(limit + 1)}
	state := semiWitnessDecoder{member: -1, ordered: ordered}
	if !stream {
		data, err := io.ReadAll(reader)
		if err != nil {
			return 0, err
		}
		if len(data) > limit || len(data)%arrowSemiWitnessRecordBytes != 0 {
			return 0, errArrowSearchRESP
		}
		err = state.records(data, sets, requested)
		return state.hits, err
	}
	var scratch [arrowSemiWitnessRecordBytes * 256]byte
	var pending, received, emptyReads int
	for {
		n, err := reader.Read(scratch[pending:])
		received += n
		if received > limit {
			return 0, errArrowSearchRESP
		}
		if n == 0 && err == nil {
			emptyReads++
			if emptyReads >= 100 {
				return 0, io.ErrNoProgress
			}
			continue
		}
		emptyReads = 0
		total := pending + n
		complete := total - total%arrowSemiWitnessRecordBytes
		if decodeErr := state.records(scratch[:complete], sets, requested); decodeErr != nil {
			return 0, decodeErr
		}
		pending = copy(scratch[:], scratch[complete:total])
		if err == io.EOF {
			if pending != 0 {
				return 0, errArrowSearchRESP
			}
			return state.hits, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

func (d *semiWitnessDecoder) records(data []byte, sets []*semiWitnessSet, requested []int64) error {
	for len(data) > 0 {
		member := int(data[0])
		key := int64(binary.LittleEndian.Uint64(data[1:9]))
		lo := int64(binary.LittleEndian.Uint64(data[9:17]))
		hi := int64(binary.LittleEndian.Uint64(data[17:25]))
		data = data[arrowSemiWitnessRecordBytes:]
		if member >= len(sets) || member < d.member || member == d.member && key <= d.lastKey || lo > hi {
			return errArrowSearchRESP
		}
		if member != d.member {
			d.next = 0
		}
		if d.ordered && d.next < len(requested) && requested[d.next] == key {
			d.next++
			d.hits++
		} else {
			at, asked := slices.BinarySearch(requested[d.next:], key)
			if !asked {
				return errArrowSearchRESP
			}
			if d.ordered {
				d.next += at + 1
			}
		}
		if !sets[member].addRange(key, lo, hi) {
			return errArrowSearchRESP
		}
		d.member, d.lastKey = member, key
	}
	return nil
}

func (s *semiWitnessSet) addRange(key, lo, hi int64) bool {
	if s.self && (lo != key || hi != key) {
		return false
	}
	if before, ok := s.ranges[key]; ok {
		lo, hi = min(lo, before.min), max(hi, before.max)
	}
	s.ranges[key] = semiWitnessRange{min: lo, max: hi}
	return true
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
