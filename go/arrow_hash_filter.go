// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const arrowFilterRows = 1024
const arrowFilterWindow = 4 * arrowFilterRows
const arrowFilterKeys = 8192
const arrowFilterHandleRows = 256

type arrowHashFilter struct {
	Fields []int     `json:"fields"`
	Op     string    `json:"op"`
	Value  *string   `json:"value,omitempty"`
	Min    *int64    `json:"min,omitempty"`
	Max    *int64    `json:"max,omitempty"`
	Keys   [][]int64 `json:"keys,omitempty"`
	Base   *int64    `json:"base,omitempty"`
	Bits   []byte    `json:"bits,omitempty"`
}

type arrowHashPredicate struct {
	fields []string
	test   arrowHashFilter
}

type arrowFactFilterKey struct{}
type arrowFactFilter struct {
	prefix string
	tests  []arrowHashPredicate
	anti   bool
}

func (e *executor) arrowFilterAvailable(ctx context.Context) bool {
	return ctx.Value(arrowComputeKey{}) != nil && e.arrowHashFilterSupported(ctx)
}

func (e *executor) arrowIndexCandidatesAvailable(ctx context.Context) bool {
	return arrowReadDefaultsAllowed(ctx) && e.arrowHashFilterSupported(ctx)
}

func (e *executor) arrowHashFilterSupported(ctx context.Context) bool {
	if ctx.Value(arrowHashScanKey{}) == nil || e.store == nil || !e.store.arrowFeatureAvailable(arrowFeatureCompute) || e.gpu != nil {
		return false
	}
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.hashFilter
}

func (e *executor) arrowFactFilters(ctx context.Context, shape *starShape, meta *tableMeta) context.Context {
	if !e.arrowFilterAvailable(ctx) || !managedRowIDTable(meta) {
		return ctx
	}
	bitmap := e.store.client.(*directRedisClient).hashFilterBitmap
	var tests []arrowHashPredicate
	for _, dim := range shape.dims {
		if dim.outer || dim.rows == nil || dim.rows.keys() == 0 || len(dim.factCols) == 0 || len(dim.factCols) > 2 {
			continue
		}
		fields := make([]string, 0, len(dim.factCols))
		for _, col := range dim.factCols {
			c, ok := arrowIntegerField(meta, col)
			if !ok {
				break
			}
			fields = append(fields, c.field())
		}
		if len(fields) != len(dim.factCols) {
			continue
		}
		var test arrowHashFilter
		if len(fields) == 1 && len(dim.rows.ints) == dim.rows.keys() && dim.rows.keys() <= arrowBitmapMaxKeys {
			keys := make([]int64, 0, len(dim.rows.ints))
			for key := range dim.rows.ints {
				keys = append(keys, key)
			}
			test = arrowRuntimeIntegerMembership(keys, bitmap)
		} else if len(fields) == 2 && len(dim.rows.pairs) == dim.rows.keys() && dim.rows.keys() <= arrowFilterKeys {
			test.Op = "member"
			test.Keys = make([][]int64, 0, dim.rows.keys())
			for key := range dim.rows.pairs {
				test.Keys = append(test.Keys, []int64{key[0], key[1]})
			}
		}
		if test.Op != "" {
			tests = append(tests, arrowHashPredicate{fields: fields, test: test})
		}
	}
	if len(tests) == 0 {
		return ctx
	}
	return context.WithValue(ctx, arrowFactFilterKey{}, arrowFactFilter{prefix: meta.prefix(), tests: tests})
}

func bindArrowHashPredicate(meta *tableMeta, expr Expr) (arrowHashPredicate, bool) {
	var field Expr
	var test arrowHashFilter
	switch x := expr.(type) {
	case *IsNull:
		if x.field {
			return arrowHashPredicate{}, false
		}
		field = x.X
		test.Op = "null"
		if x.Not {
			test.Op = "not_null"
		}
	case *Binary:
		if x.nested {
			return arrowHashPredicate{}, false
		}
		literal, ok := x.R.(*Literal)
		if !ok || literal.Unknown || literal.V.Null {
			return arrowHashPredicate{}, false
		}
		field = x.L
		col, ok := arrowComputeColumn(field)
		if !ok {
			return arrowHashPredicate{}, false
		}
		c, ok := meta.column(col.Name)
		if !ok {
			return arrowHashPredicate{}, false
		}
		v := literal.V
		switch {
		case x.Op == "=" && c.Type.Kind == KindString && !c.Type.Fixed && c.Type.Collation == "" && v.T.Kind == KindString && !v.T.Fixed && v.T.Collation == "" && utf8.ValidString(v.S):
			test.Op, test.Value = "equal", &v.S
		case c.Type.Kind.isInteger() && v.T.Kind.isInteger():
			test.Op = "range"
			n := v.I
			switch x.Op {
			case "=":
				test.Min, test.Max = &n, &n
			case ">=":
				test.Min = &n
			case "<=":
				test.Max = &n
			case ">":
				if n == math.MaxInt64 {
					return arrowHashPredicate{}, false
				}
				n++
				test.Min = &n
			case "<":
				if n == math.MinInt64 {
					return arrowHashPredicate{}, false
				}
				n--
				test.Max = &n
			default:
				return arrowHashPredicate{}, false
			}
		default:
			return arrowHashPredicate{}, false
		}
	default:
		return arrowHashPredicate{}, false
	}
	ref, ok := arrowComputeColumn(field)
	if !ok {
		return arrowHashPredicate{}, false
	}
	c, ok := meta.column(ref.Name)
	if !ok || c.MissingThrough != 0 || !arrowFixedComparable(c.Type) && c.Type.Kind != KindString && c.Type.Kind != KindBool {
		return arrowHashPredicate{}, false
	}
	return arrowHashPredicate{fields: []string{c.field()}, test: test}, true
}

type arrowHashFilterScan struct {
	kinds      []byte
	conn       *connectionImpl
	fields     []string
	packed     string
	plan       string
	membership bool
	bitmap     bool
	antiBitmap bool
}

func (e *executor) bindArrowHashFilter(ctx context.Context, req scanRequest, fields []string) *arrowHashFilterScan {
	fact, _ := ctx.Value(arrowFactFilterKey{}).(arrowFactFilter)
	regular := e.arrowFilterAvailable(ctx)
	anti := fact.anti && fact.prefix == req.meta.prefix()
	ordered := len(req.sortBy) == 1 && req.sortBy[0].field == rowIDField && !req.sortBy[0].desc && regular && e.store.client.(*directRedisClient).typedFilter
	if !regular && !anti || !managedRowIDTable(req.meta) || len(fields) == 0 ||
		req.where.keys != nil || req.visibility != nil || req.late != nil || req.ties != nil || req.limit != nil ||
		(len(req.sortBy) != 0 && !ordered && (!anti || !arrowAntiHashSortSupported(req.sortBy))) ||
		req.meta.Live || req.meta.Unmanaged || snapshotOwns(ctx, req.meta.prefix()) {
		return nil
	}
	conn := e.store.arrowHashConnection(ctx, nil)
	if conn == nil {
		return nil
	}
	var tests []arrowHashPredicate
	if fact.prefix == req.meta.prefix() {
		tests = append(tests, fact.tests...)
	}
	if demand, ok := ctx.Value(joinedExistsDemandKey{}).(joinedExistsScanFilter); ok && demand.prefix == req.meta.prefix() {
		if _, found := req.meta.column(demand.column); found {
			tests = append(tests, demand.predicate)
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.projectedExistsDemandBindings.Add(1)
			}
		}
	}
	membership := len(tests) != 0
	if regular {
		for _, expr := range conjuncts(arrowWherePredicate(req.where), nil) {
			if pred, ok := bindArrowHashPredicate(req.meta, expr); ok {
				tests = append(tests, pred)
			}
		}
	}
	if len(tests) == 0 || len(tests) > 16 {
		return nil
	}
	physical := []string{rowIDField, snapshotDeletedField}
	plan := make([]arrowHashFilter, 0, len(tests))
	for _, test := range tests {
		next := test.test
		for _, f := range test.fields {
			n := slices.Index(physical, f)
			if n == -1 {
				n = len(physical)
				physical = append(physical, f)
			}
			next.Fields = append(next.Fields, n)
		}
		plan = append(plan, next)
	}
	for _, field := range fields {
		if !slices.Contains(physical, field) {
			physical = append(physical, field)
		}
	}
	packed, err := packArrowHashFields(physical)
	if err != nil {
		return nil
	}
	data, err := json.Marshal(plan)
	if err != nil || len(data)+len(packed) > arrowHashScanRequestBytes/4 {
		return nil
	}
	antiBitmap := slices.ContainsFunc(plan, func(t arrowHashFilter) bool { return t.Op == "anti_member_bitmap" })
	bitmap := antiBitmap || slices.ContainsFunc(plan, func(t arrowHashFilter) bool { return t.Op == "member_bitmap" })
	scan := &arrowHashFilterScan{conn: conn, fields: physical, packed: packed, plan: string(data), membership: membership, bitmap: bitmap, antiBitmap: antiBitmap}
	if e.store.client.(*directRedisClient).typedFilter && arrowProfileOptimization(ctx, "REDIS_ARROW_TYPED_FILTER") {
		scan.kinds = make([]byte, len(physical))
		for _, c := range req.meta.Columns {
			if c.Type.Kind.isInteger() && c.Encoding == "" && bindStoredBinaryDecode(c) != nil {
				if at := slices.Index(physical, c.field()); at >= 2 {
					scan.kinds[at] = 1
				}
			}
		}
	}
	return scan
}

func (s *arrowHashFilterScan) makeRequest(physical []string, positions []int) arrowHashRequest {
	args := make([]string, 3, 3+len(positions))
	args[0], args[1], args[2] = "ARROW.HFILTER", s.packed, s.plan
	if s.kinds != nil {
		args = []string{"ARROW.HFILTER.TYPED", s.packed, string(s.kinds), s.plan}
	}
	for _, at := range positions {
		args = append(args, physical[at])
	}
	return arrowHashRequest{args: args, positions: positions}
}

func (s *arrowHashFilterScan) fetch(ctx context.Context, keys, physical []string, prefix string) ([]string, [][]any, error) {
	out := make([][]any, len(keys))
	pipelinePages := arrowHashPipelinePages
	pageRows := arrowFilterRows
	var planHandle string
	if s.membership && len(s.plan) >= 1024 && os.Getenv("REDIS_ARROW_FILTER_PLAN_HANDLES") == "1" {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err == nil {
			planHandle = "@" + hex.EncodeToString(nonce[:])
			// Let foreground commands run between short filter pages, even
			// when the compact handle would allow a larger write.
			pipelinePages = 1
			pageRows = arrowFilterHandleRows
		}
	}
	requests := make([]arrowHashRequest, 0, pipelinePages)
	batchBytes := 0
	for start := 0; start < len(keys); {
		wirePlan := s.plan
		if planHandle != "" {
			wirePlan = planHandle
			if start == 0 {
				wirePlan += ":" + s.plan
			}
		}
		// Preserve the inline plan's per-page limit so recovery always fits.
		planSize := max(len(s.plan), len(wirePlan))
		end, size := start, len(s.packed)+planSize+len(s.kinds)
		for end < len(keys) && end-start < pageRows && size+len(physical[end]) <= arrowHashScanRequestBytes {
			size += len(physical[end])
			end++
		}
		if start == end {
			return nil, nil, errorf(adbc.StatusInvalidArgument, "Arrow HASH filter request exceeds byte budget")
		}
		// Charge the inline plan to the pipeline budget as well as the page
		// budget. The smaller wire representation preserves the work bound.
		if len(requests) == cap(requests) || len(requests) > 0 && batchBytes+size > arrowHashScanRequestBytes {
			if err := s.fetchBatch(ctx, requests, physical, out); err != nil {
				return nil, nil, err
			}
			clear(requests)
			requests, batchBytes = requests[:0], 0
		}
		positions := make([]int, end-start)
		for i := range positions {
			positions[i] = start + i
		}
		request := s.makeRequest(physical, positions)
		request.args[s.planIndex()] = wirePlan
		requests = append(requests, request)
		batchBytes += size
		start = end
	}
	if err := s.fetchBatch(ctx, requests, physical, out); err != nil {
		return nil, nil, err
	}
	kept, rows := keys[:0], out[:0]
	for i, vals := range out {
		if vals == nil {
			continue
		}
		if id, _ := replyString(vals, 0); id != strings.TrimPrefix(keys[i], prefix) {
			return nil, nil, errorf(adbc.StatusIO, "snapshot directory references an invalid row")
		}
		kept = append(kept, keys[i])
		rows = append(rows, vals)
	}
	return kept, rows, nil
}

func (s *arrowHashFilterScan) fetchBatch(ctx context.Context, requests []arrowHashRequest, physical []string, out [][]any) error {
	records := make([]arrow.RecordBatch, len(requests))
	selections := make([][]int, len(requests))
	defer func() {
		for _, r := range records {
			if r != nil {
				r.Release()
			}
		}
	}()
	replies, err := s.conn.requestArrowHashBatch(ctx, requests, func(i int, payload io.Reader) error {
		var err error
		records[i], err = readArrowHashSelectionTypes(payload, physical, requests[i].positions, len(s.fields), &selections[i], s.kinds)
		return err
	})
	if err != nil {
		return arrowHashReadError(ctx, "ARROW.HFILTER", err)
	}
	for i, reply := range replies {
		positions := requests[i].positions
		if reply.err != nil {
			if s.kinds != nil {
				if native, ok := reply.err.(arrowSearchServerError); ok && (strings.HasPrefix(native.Error(), "NOPERM ") || strings.HasPrefix(native.Error(), "ERR unknown command")) {
					// Every reply has been decoded/drained. Output is still private.
					binary := *s
					binary.kinds = nil
					retry := make([]arrowHashRequest, len(requests))
					for j, req := range requests {
						retry[j] = binary.makeRequest(physical, req.positions)
					}
					return binary.fetchBatch(ctx, retry, physical, out)
				}
			}
			if automaticArrowCompute(ctx) && ctx.Err() == nil && optionalArrowComputeRefusal(reply.err) {
				return errArrowComputeUnavailable
			}
			reason := reply.err.Error()
			if strings.HasPrefix(requests[i].args[s.planIndex()], "@") &&
				(reason == "ERR Arrow filter plan handle missing" || reason == "ERR invalid Arrow HASH filter") {
				// The pipeline is drained. Retry only the refused page with its
				// complete inline plan, preserving other pages' results.
				if err := s.fetchBatch(ctx, []arrowHashRequest{s.makeRequest(physical, positions)}, physical, out); err != nil {
					return err
				}
				continue
			}
			if reason != "ERR Arrow HASH read exceeds reply budget" || len(positions) == 1 {
				return arrowHashReadError(ctx, "ARROW.HFILTER", reply.err)
			}
			// The request was drained. Split only this refused page.
			mid := len(positions) / 2
			for _, half := range [][]int{positions[:mid], positions[mid:]} {
				requests := []arrowHashRequest{s.makeRequest(physical, half)}
				if err := s.fetchBatch(ctx, requests, physical, out); err != nil {
					return err
				}
			}
			continue
		}
		if s.kinds == nil {
			materializeArrowHashRows(records[i], selections[i], out)
		} else {
			materializeTypedFilterRows(records[i], selections[i], s.kinds, out)
		}
		records[i].Release()
		records[i] = nil
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.computePages.Add(1)
			m.computeFilterPages.Add(1)
			m.computeInputs.Add(int64(len(positions)))
			m.computeRows.Add(int64(len(selections[i])))
			m.ipcBytes.Add(int64(reply.bytes))
			m.decodeNanos.Add(int64(reply.decode))
			m.computeHashFilterPages.Add(1)
			if s.kinds != nil {
				m.typedFilterPages.Add(1)
			}
			if s.antiBitmap {
				m.segmentSemiHashFilteredRows.Add(int64(len(positions) - len(selections[i])))
			}
			if s.bitmap {
				m.computeBitmapPages.Add(1)
			}
			if s.membership {
				m.computeSemiJoinPages.Add(1)
			}
		}
	}
	return cancelled(ctx)
}

// Bound an eager inner/left join's right scan by the exact tuple keys observed
// on its left. The full join still determines duplicates and NULL extension.
func (e *executor) arrowJoinDemand(ctx context.Context, view *tableMeta, pairs []equiPair, left []map[string]Value) context.Context {
	if !e.arrowFilterAvailable(ctx) || !managedRowIDTable(view) || view.SnapshotRows == nil ||
		*view.SnapshotRows < 2048 || len(left) > 4*arrowFilterKeys || len(pairs) == 0 || len(pairs) > 4 {
		return ctx
	}
	fields := make([]string, len(pairs))
	names := make([]string, len(pairs))
	for i, pair := range pairs {
		l, lok := arrowComputeColumn(pair.left)
		r, rok := arrowComputeColumn(pair.right)
		if !lok || !rok {
			return ctx
		}
		c, ok := arrowIntegerField(view, r.Name)
		if !ok {
			return ctx
		}
		fields[i], names[i] = c.field(), l.Name
	}
	seen := make(map[[4]int64]bool)
	var keys [][]int64
	for _, row := range left {
		var tuple [4]int64
		valid := true
		for i, name := range names {
			v, ok := row[name]
			if !ok || v.Null {
				valid = false
				break
			}
			if !v.T.Kind.isInteger() {
				return ctx
			}
			tuple[i] = v.I
		}
		if !valid || seen[tuple] {
			continue
		}
		if len(keys) == arrowFilterKeys {
			return ctx
		}
		seen[tuple] = true
		keys = append(keys, slices.Clone(tuple[:len(fields)]))
	}
	if len(keys) == 0 {
		return ctx
	}
	test := arrowHashFilter{Op: "member", Keys: keys}
	if len(fields) == 1 {
		integers := make([]int64, len(keys))
		for i, key := range keys {
			integers[i] = key[0]
		}
		test = arrowRuntimeIntegerMembership(integers, e.store.client.(*directRedisClient).hashFilterBitmap)
	}
	pred := arrowHashPredicate{fields: fields, test: test}
	return context.WithValue(ctx, arrowFactFilterKey{}, arrowFactFilter{prefix: view.prefix(), tests: []arrowHashPredicate{pred}})
}

func (s *arrowHashFilterScan) planIndex() int {
	if s.kinds != nil {
		return 3
	}
	return 2
}

// Only internal typed command consumers create this marker. Legacy row-map
// consumers can still render its exact decimal form; the positional decoder
// consumes it directly under the same canonical-integer metadata proof.
type typedFilterInteger int64

func materializeTypedFilterRows(record arrow.RecordBatch, positions []int, kinds []byte, out [][]any) {
	for row, pos := range positions {
		values := make([]any, len(kinds))
		for i, col := 0, 1; i < len(kinds); i, col = i+1, col+1 {
			raw, _ := record.Column(col).(*array.Binary)
			if raw != nil && !raw.IsNull(row) {
				values[i] = string(raw.Value(row))
			}
			if kinds[i] == 1 {
				col++
				n := record.Column(col).(*array.Int64)
				if !n.IsNull(row) {
					values[i] = typedFilterInteger(n.Value(row))
				}
			}
		}
		out[pos] = values
	}
}
