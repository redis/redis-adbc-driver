// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const arrowFilterRows = 1024
const arrowFilterKeys = 8192

type arrowHashFilter struct {
	Fields []int     `json:"fields"`
	Op     string    `json:"op"`
	Value  *string   `json:"value,omitempty"`
	Min    *int64    `json:"min,omitempty"`
	Max    *int64    `json:"max,omitempty"`
	Keys   [][]int64 `json:"keys,omitempty"`
}

type arrowHashPredicate struct {
	fields []string
	test   arrowHashFilter
}

type arrowFactFilterKey struct{}
type arrowFactFilter struct {
	prefix string
	tests  []arrowHashPredicate
}

func (e *executor) arrowFilterAvailable(ctx context.Context) bool {
	if ctx.Value(arrowHashScanKey{}) == nil || ctx.Value(arrowComputeKey{}) == nil || e.store == nil || e.store.flexEnabled() || e.gpu != nil {
		return false
	}
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.hashFilter
}

func (e *executor) arrowFactFilters(ctx context.Context, shape *starShape, meta *tableMeta) context.Context {
	if !e.arrowFilterAvailable(ctx) || !managedRowIDTable(meta) {
		return ctx
	}
	var tests []arrowHashPredicate
	for _, dim := range shape.dims {
		if dim.outer || dim.rows == nil || dim.rows.keys() == 0 || dim.rows.keys() > arrowFilterKeys || len(dim.factCols) > 2 {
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
		keys := make([][]int64, 0, dim.rows.keys())
		for k := range dim.rows.ints {
			keys = append(keys, []int64{k})
		}
		for k := range dim.rows.pairs {
			keys = append(keys, []int64{k[0], k[1]})
		}
		if len(keys) != dim.rows.keys() {
			continue
		}
		tests = append(tests, arrowHashPredicate{fields: fields, test: arrowHashFilter{Op: "member", Keys: keys}})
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
	conn       *connectionImpl
	fields     []string
	packed     string
	plan       string
	membership bool
}

func (e *executor) bindArrowHashFilter(ctx context.Context, req scanRequest, fields []string) *arrowHashFilterScan {
	if !e.arrowFilterAvailable(ctx) || !managedRowIDTable(req.meta) || len(fields) == 0 ||
		req.where.keys != nil || req.visibility != nil || req.late != nil || req.ties != nil || req.limit != nil || len(req.sortBy) != 0 ||
		req.meta.Live || req.meta.Unmanaged || snapshotOwns(ctx, req.meta.prefix()) {
		return nil
	}
	conn := e.store.arrowHashConnection(ctx, nil)
	if conn == nil {
		return nil
	}
	var tests []arrowHashPredicate
	if fact, ok := ctx.Value(arrowFactFilterKey{}).(arrowFactFilter); ok && fact.prefix == req.meta.prefix() {
		tests = append(tests, fact.tests...)
	}
	for _, expr := range conjuncts(arrowWherePredicate(req.where), nil) {
		if pred, ok := bindArrowHashPredicate(req.meta, expr); ok {
			tests = append(tests, pred)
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
	membership := slices.ContainsFunc(plan, func(t arrowHashFilter) bool { return t.Op == "member" })
	return &arrowHashFilterScan{conn: conn, fields: physical, packed: packed, plan: string(data), membership: membership}
}

func (s *arrowHashFilterScan) fetch(ctx context.Context, keys, physical []string, prefix string) ([]string, [][]any, error) {
	out := make([][]any, len(keys))
	pageLimit := arrowFilterRows
	for start := 0; start < len(keys); {
		end, size := start, len(s.packed)+len(s.plan)
		for end < len(keys) && end-start < pageLimit && size+len(physical[end]) <= arrowHashScanRequestBytes {
			size += len(physical[end])
			end++
		}
		if start == end {
			return nil, nil, errorf(adbc.StatusInvalidArgument, "Arrow HASH filter request exceeds byte budget")
		}
		positions := make([]int, end-start)
		for i := range positions {
			positions[i] = start + i
		}
		args := append([]string{"ARROW.HASHFILTER", s.packed, s.plan}, physical[start:end]...)
		var record arrow.RecordBatch
		var selected []int
		replies, err := s.conn.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, payload io.Reader) error {
			var err error
			record, err = readArrowHashSelection(payload, physical, positions, len(s.fields), &selected)
			return err
		})
		if err != nil {
			if record != nil {
				record.Release()
			}
			return nil, nil, arrowHashReadError(ctx, args[0], err)
		}
		if replies[0].err != nil {
			if replies[0].err.Error() == "ERR Arrow HASH read exceeds reply budget" && end-start > 1 {
				pageLimit = (end - start) / 2
				continue
			}
			return nil, nil, arrowHashReadError(ctx, args[0], replies[0].err)
		}
		materializeArrowHashRows(record, selected, out)
		record.Release()
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.computePages.Add(1)
			m.computeFilterPages.Add(1)
			m.computeInputs.Add(int64(len(positions)))
			m.computeRows.Add(int64(len(selected)))
			m.ipcBytes.Add(int64(replies[0].bytes))
			m.decodeNanos.Add(int64(replies[0].decode))
			m.computeHashFilterPages.Add(1)
			if s.membership {
				m.computeSemiJoinPages.Add(1)
			}
		}
		start = end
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
	pred := arrowHashPredicate{fields: fields, test: arrowHashFilter{Op: "member", Keys: keys}}
	return context.WithValue(ctx, arrowFactFilterKey{}, arrowFactFilter{prefix: view.prefix(), tests: []arrowHashPredicate{pred}})
}
