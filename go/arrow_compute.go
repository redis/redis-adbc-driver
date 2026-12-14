// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// OptionStringArrowCompute enables bounded compute on managed Arrow scans.
const OptionStringArrowCompute = "adbc.redis.arrow_compute"

type arrowComputeKey struct{}

var errArrowComputeUnavailable = errors.New("optional Arrow compute command unavailable")

const arrowGroupedComputeRows = 1024

type arrowComputePlan struct {
	bulk       bool                    `json:"-"`
	RowIDs     []string                `json:"row_ids"`
	Projection []int                   `json:"projection,omitempty"`
	Filters    []arrowComputeFilter    `json:"filters,omitempty"`
	Reductions []arrowComputeReduction `json:"reductions,omitempty"`
	Aggregate  *arrowFixedPlan         `json:"aggregate,omitempty"`
	Join       *arrowComputeJoin       `json:"join,omitempty"`
	Lookups    []arrowStarLookup       `json:"lookups,omitempty"`
}

type arrowComputeFilter struct {
	Field int    `json:"field"`
	Op    string `json:"op"`
	Value *int64 `json:"value,omitempty"`
}

type arrowComputeReduction struct {
	Op    string `json:"op"`
	Field *int   `json:"field,omitempty"`
}

func (p arrowComputePlan) command() string {
	if p.bulk {
		return "ARROW.HASHAGGREGATE.BULK"
	}
	if p.Aggregate != nil {
		return "ARROW.HASHAGGREGATE"
	}
	return "ARROW.HASHCOMPUTE"
}

func readArrowComputePage(payload io.Reader) (arrow.RecordBatch, error) {
	stream, reader, err := readHashScanIPC(payload)
	if err != nil {
		return nil, err
	}
	defer reader.Release()
	invalid := errorf(adbc.StatusInvalidData, "invalid ARROW.HASHCOMPUTE IPC page")
	if !reader.Next() {
		return nil, invalid
	}
	record := reader.RecordBatch()
	record.Retain()
	if reader.Next() || reader.Err() != nil || !stream.complete() {
		record.Release()
		return nil, invalid
	}
	return record, nil
}

func (c *connectionImpl) computeArrowHashes(ctx context.Context, prefix string, logical, physical, fields []string, plan arrowComputePlan, visit func(arrow.RecordBatch, []string) error) error {
	if len(logical) != len(physical) {
		return errorf(adbc.StatusInternal, "incomplete Arrow compute key mapping")
	}
	packed, err := packArrowHashFields(append([]string{rowIDField, snapshotDeletedField}, fields...))
	if err != nil {
		return err
	}
	pageRows := arrowHashScanRows
	if plan.bulk {
		pageRows = arrowGroupedComputeRows
	}
	for start := 0; start < len(logical); {
		end, bytes := start, 0
		requests := make([]arrowHashRequest, 0, arrowHashPipelinePages)
		var sizes []int
		for end < len(logical) && len(requests) < cap(requests) {
			stop := min(end+pageRows, len(logical))
			var spec []byte
			var size int
			for {
				plan.RowIDs = make([]string, stop-end)
				for i, key := range logical[end:stop] {
					plan.RowIDs[i] = strings.TrimPrefix(key, prefix)
				}
				spec, err = json.Marshal(plan)
				if err != nil {
					return err
				}
				size = len(spec) + len(packed)
				for _, key := range physical[end:stop] {
					size += len(key)
				}
				if size <= arrowHashScanRequestBytes {
					break
				}
				if stop-end <= arrowHashScanRows {
					return errorf(adbc.StatusInvalidArgument, "Arrow HASH compute exceeds request budget")
				}
				// A bulk page with long keys keeps the legacy request
				// bound by shrinking before any bytes go to Redis.
				stop = end + arrowHashScanRows
			}
			if len(requests) > 0 && size+bytes > arrowHashScanRequestBytes {
				break
			}
			args := []string{plan.command(), string(spec), packed}
			requests = append(requests, arrowHashRequest{args: append(args, physical[end:stop]...)})
			sizes = append(sizes, stop-end)
			bytes += size
			end = stop
		}
		if err := c.computeArrowHashBatch(ctx, requests, sizes, logical[start:end], plan, visit); err != nil {
			return err
		}
		start = end
	}
	return cancelled(ctx)
}

func (c *connectionImpl) computeArrowHashBatch(ctx context.Context, requests []arrowHashRequest, sizes []int, logical []string, plan arrowComputePlan, visit func(arrow.RecordBatch, []string) error) error {
	records := make([]arrow.RecordBatch, len(requests))
	defer func() {
		for _, record := range records {
			if record != nil {
				record.Release()
			}
		}
	}()
	replies, err := c.requestArrowHashBatch(ctx, requests, func(i int, payload io.Reader) error {
		var err error
		records[i], err = readArrowComputePage(payload)
		return err
	})
	if err != nil {
		return arrowHashReadError(ctx, plan.command(), err)
	}
	for _, reply := range replies {
		if reply.err != nil {
			if automaticArrowCompute(ctx) && ctx.Err() == nil && optionalArrowComputeRefusal(reply.err) {
				return errArrowComputeUnavailable
			}
			if plan.Aggregate != nil {
				if native, ok := reply.err.(arrowSearchServerError); ok &&
					native.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" {
					return errArrowFixedBudget
				}
			}
			return arrowHashReadError(ctx, plan.command(), reply.err)
		}
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	start := 0
	for i, reply := range replies {
		end := start + sizes[i]
		started := time.Now()
		if err := visit(records[i], logical[start:end]); err != nil {
			return err
		}
		if metrics != nil {
			metrics.computePages.Add(1)
			metrics.computeMergeNanos.Add(int64(time.Since(started)))
			if plan.bulk {
				metrics.computeBulkPages.Add(1)
			}
			if len(plan.Projection) != 0 {
				metrics.computeProjectionPages.Add(1)
			}
			if len(plan.Filters) != 0 || plan.Aggregate != nil && len(plan.Aggregate.Filters) != 0 {
				metrics.computeFilterPages.Add(1)
			}
			if len(plan.Reductions) != 0 || plan.Aggregate != nil {
				metrics.computeReductionPages.Add(1)
			}
			if plan.Aggregate != nil {
				metrics.computeFixedPages.Add(1)
				if len(plan.Aggregate.Groups) != 0 {
					metrics.computeGroupedPages.Add(1)
				}
			}
			if plan.Join != nil || len(plan.Lookups) != 0 {
				metrics.computeJoinPages.Add(1)
			}
			metrics.computeInputs.Add(int64(sizes[i]))
			metrics.computeRows.Add(records[i].NumRows())
			metrics.ipcBytes.Add(int64(reply.bytes))
			metrics.decodeNanos.Add(int64(reply.decode))
		}
		start = end
	}
	return nil
}

func arrowIntegerField(m *tableMeta, name string) (columnMeta, bool) {
	for _, col := range m.scanColumns() {
		if col.Name == name && col.Type.Kind.isInteger() && col.MissingThrough == 0 {
			return col, true
		}
	}
	return columnMeta{}, false
}

// Only ANDs of ordinary comparisons or IS [NOT] NULL are removed from the
// driver's residual predicate. SQL three-valued logic is preserved in the module.
func bindArrowComputeFilter(expr Expr, params []Value, field func(string) (int, bool)) ([]arrowComputeFilter, bool) {
	var filters []arrowComputeFilter
	var bind func(Expr) bool
	bind = func(expr Expr) bool {
		if len(filters) >= 32 {
			return false
		}
		switch x := expr.(type) {
		case nil:
			return true
		case *IsNull:
			col, ok := arrowComputeColumn(x.X)
			if !ok {
				return false
			}
			slot, ok := field(col.Name)
			if !ok {
				return false
			}
			op := "is_null"
			if x.Not {
				op = "is_not_null"
			}
			filters = append(filters, arrowComputeFilter{Field: slot, Op: op})
			return true
		case *Binary:
			if x.nested {
				return false
			}
			if x.Op == "AND" {
				return bind(x.L) && bind(x.R)
			}
			col, ok := arrowComputeColumn(x.L)
			valueExpr, op := x.R, x.Op
			if !ok {
				col, ok = arrowComputeColumn(x.R)
				valueExpr = x.L
				switch op {
				case "<":
					op = ">"
				case "<=":
					op = ">="
				case ">":
					op = "<"
				case ">=":
					op = "<="
				}
			}
			if !ok {
				return false
			}
			op, ok = arrowComputeOperator(op)
			if !ok {
				return false
			}
			var value Value
			switch v := valueExpr.(type) {
			case *Literal:
				if v.Unknown {
					return false
				}
				value = v.V
			case *Param:
				if v.Index < 0 || v.Index >= len(params) {
					return false
				}
				value = params[v.Index]
			default:
				return false
			}
			if value.Null || !value.T.Kind.isInteger() {
				return false
			}
			slot, ok := field(col.Name)
			if !ok {
				return false
			}
			filters = append(filters, arrowComputeFilter{Field: slot, Op: op, Value: &value.I})
			return true
		default:
			return false
		}
	}
	ok := bind(expr)
	return filters, ok
}

func arrowComputeColumn(expr Expr) (*ColumnRef, bool) {
	col, ok := expr.(*ColumnRef)
	return col, ok && col.Outer == 0 && col.item == "" && col.outerAgg == nil && col.whole == nil
}

func arrowComputeOperator(op string) (string, bool) {
	switch op {
	case "=":
		return "eq", true
	case "<>", "!=":
		return "ne", true
	case "<":
		return "lt", true
	case "<=":
		return "le", true
	case ">":
		return "gt", true
	case ">=":
		return "ge", true
	default:
		return "", false
	}
}

// Merge signed wide partial sums before the existing SQL result conversion.
func (e *executor) arrowScalarAggregate(ctx context.Context, req scanRequest, params []Value, aggs []*Func, accs []*accumulator) (bool, error) {
	if ctx.Value(arrowComputeKey{}) == nil || ctx.Value(arrowHashScanKey{}) == nil || req.streamJoin {
		return false, nil
	}
	bound, ok := bindArrowScalarPlan(req.meta, req.where, params, aggs)
	if !ok {
		return false, nil
	}
	req.where.original, req.where.residual = nil, nil
	if !snapshotHashFetch(req) {
		return false, nil
	}
	it, err := e.openScan(ctx, req, params)
	if err != nil {
		return true, err
	}
	defer it.close(ctx)
	target := accs
	if automaticArrowCompute(ctx) {
		// A later module refusal must not leave partial state in the
		// accumulators used by the ordinary aggregate.
		target = make([]*accumulator, len(aggs))
		for i, aggregate := range aggs {
			target[i] = newAccumulator(aggregate)
		}
	}
	handled, err := it.computeVisibleArrowPages(ctx, bound.fields, bound.spec, func(record arrow.RecordBatch, keys []string) error {
		return mergeArrowReductions(record, len(keys), bound.types, bound.offsets, target, len(bound.spec.Reductions))
	})
	if errors.Is(err, errArrowComputeUnavailable) {
		return false, nil
	}
	if handled && err == nil && automaticArrowCompute(ctx) {
		copy(accs, target)
	}
	return handled, err
}

type arrowScalarPlan struct {
	fields  []string
	spec    arrowComputePlan
	types   []ColType
	offsets []int
}

func bindArrowScalarPlan(meta *tableMeta, where wherePlan, params []Value, aggs []*Func) (arrowScalarPlan, bool) {
	if meta == nil || !managedRowIDTable(meta) || !meta.SnapshotOverlay || len(meta.PendingCleanup) != 0 ||
		where.none || where.keys != nil || !directScalarAggregateInputs(aggs) {
		return arrowScalarPlan{}, false
	}
	var fields []string
	field := func(name string) (int, bool) {
		col, ok := arrowIntegerField(meta, name)
		if !ok {
			return 0, false
		}
		field := col.field()
		index := slices.Index(fields, field)
		if index == -1 {
			index = len(fields)
			fields = append(fields, field)
		}
		return index, true
	}
	filters, ok := bindArrowComputeFilter(arrowWherePredicate(where), params, field)
	if !ok {
		return arrowScalarPlan{}, false
	}
	plan := arrowComputePlan{Filters: filters}
	types := make([]ColType, len(aggs))
	offsets := make([]int, len(aggs))
	for i, f := range aggs {
		op := strings.ToLower(f.Name)
		offsets[i] = len(plan.Reductions)
		var at *int
		if !f.Star {
			name := f.Args[0].(*ColumnRef).Name
			pos, ok := field(name)
			if !ok {
				return arrowScalarPlan{}, false
			}
			at = &pos
			col, _ := arrowIntegerField(meta, name)
			types[i] = col.Type
		}
		switch op {
		case "sum", "avg":
			plan.Reductions = append(plan.Reductions, arrowComputeReduction{Op: "sum", Field: at},
				arrowComputeReduction{Op: "count", Field: at})
		case "count", "min", "max":
			plan.Reductions = append(plan.Reductions, arrowComputeReduction{Op: op, Field: at})
		default:
			return arrowScalarPlan{}, false
		}
	}
	if len(plan.Reductions) > arrowHashScanFields || len(fields)+2 > arrowHashScanFields {
		return arrowScalarPlan{}, false
	}
	return arrowScalarPlan{fields: fields, spec: plan, types: types, offsets: offsets}, true
}

// Fill the wire window across independent visibility pages. A single
// cursor advances in order and the query keeps the same snapshot pin.
func (it *scanIter) computeVisibleArrowPages(ctx context.Context, fields []string, plan arrowComputePlan, visit func(arrow.RecordBatch, []string) error) (bool, error) {
	if it.hashCursor != nil && plan.Aggregate != nil {
		used, err := it.hashCursor.aggregate(ctx, it, fields, plan, visit)
		if used || err != nil {
			return used, err
		}
		it.hashCursor = nil
	}
	var next func(context.Context) ([]string, []string, error)
	switch {
	case it.candidates != nil:
		next = it.candidates.nextKeys
	case it.delta != nil:
		next = it.delta.nextKeys
	default:
		return false, nil
	}
	limit := arrowHashPipelinePages * arrowHashScanRows
	if plan.bulk && it.delta != nil {
		it.delta.directoryPageRows = limit
		it.delta.pageRows = limit
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	logical, physical := make([]string, 0, limit), make([]string, 0, limit)
	for {
		started := time.Now()
		nextLogical, nextPhysical, err := next(ctx)
		if metrics != nil {
			metrics.computeDirectoryNanos.Add(int64(time.Since(started)))
		}
		done := errors.Is(err, io.EOF)
		if err != nil && !done {
			return true, err
		}
		if len(nextLogical) != len(nextPhysical) {
			return true, errorf(adbc.StatusInternal, "incomplete Arrow compute key mapping")
		}
		logical = append(logical, nextLogical...)
		physical = append(physical, nextPhysical...)
		for len(physical) >= limit || done && len(physical) != 0 {
			end := min(limit, len(physical))
			conn := it.store.arrowHashConnection(ctx, physical[:end])
			if conn == nil {
				return true, errorf(adbc.StatusInvalidState, "Arrow compute requires pinned managed row keys")
			}
			if err := conn.computeArrowHashes(ctx, it.meta.prefix(), logical[:end], physical[:end], fields, plan, visit); err != nil {
				return true, err
			}
			if end == len(physical) {
				clear(logical)
				clear(physical)
				logical, physical = logical[:0], physical[:0]
			} else {
				n := copy(logical, logical[end:])
				copy(physical, physical[end:])
				clear(logical[n:])
				clear(physical[n:])
				logical, physical = logical[:n], physical[:n]
			}
		}
		if done {
			return true, nil
		}
	}
}

func mergeArrowReductions(record arrow.RecordBatch, rows int, types []ColType, offsets []int, accs []*accumulator, width int) error {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow partial aggregate")
	if record.NumRows() != 1 || record.NumCols() != int64(width) {
		return invalid
	}
	columns := make([]*array.Decimal128, width)
	for i, column := range record.Columns() {
		var ok bool
		columns[i], ok = column.(*array.Decimal128)
		if !ok || record.Schema().Field(i).Name != strconv.Itoa(i) || !arrow.TypeEqual(column.DataType(), &arrow.Decimal128Type{Precision: 38}) {
			return invalid
		}
	}
	count := func(col *array.Decimal128) (int64, bool) {
		if col.IsNull(0) {
			return 0, false
		}
		n := col.Value(0).BigInt()
		return n.Int64(), n.IsInt64() && n.Sign() >= 0 && n.Int64() <= int64(rows)
	}
	for i, acc := range accs {
		col := columns[offsets[i]]
		switch acc.fn.Name {
		case "COUNT":
			n, ok := count(col)
			if !ok {
				return invalid
			}
			acc.count += n
		case "SUM", "AVG":
			n, ok := count(columns[offsets[i]+1])
			if !ok || col.IsNull(0) != (n == 0) {
				return invalid
			}
			if n != 0 {
				acc.count += n
				acc.sum.n += n
				acc.sum.sum.Add(&acc.sum.sum, col.Value(0).BigInt())
			}
		case "MIN", "MAX":
			if !col.IsNull(0) {
				n := col.Value(0).BigInt()
				if !n.IsInt64() {
					return invalid
				}
				acc.add(intValue(types[i], n.Int64()))
			}
		}
	}
	return nil
}

func arrowComputeRows(record arrow.RecordBatch, keys []string, width int, visit func(int, []*array.Int64, int) error) error {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow HASH compute projection")
	if record.NumCols() != int64(width+1) || record.Schema().Field(0).Name != "position" {
		return invalid
	}
	position, ok := record.Column(0).(*array.Int64)
	if !ok {
		return invalid
	}
	columns := make([]*array.Int64, width)
	for i := range columns {
		columns[i], ok = record.Column(i + 1).(*array.Int64)
		if !ok || record.Schema().Field(i+1).Name != strconv.Itoa(i) {
			return invalid
		}
	}
	previous := int64(-1)
	for i := range position.Len() {
		pos := position.Value(i)
		if position.IsNull(i) || pos <= previous || pos >= int64(len(keys)) {
			return invalid
		}
		previous = pos
		if err := visit(int(pos), columns, i); err != nil {
			return err
		}
	}
	return nil
}

func (it *scanIter) arrowTypedProjection(ctx context.Context, conn *connectionImpl, logical, physical []string) ([]string, bool, error) {
	p := it.projection
	// A streaming projection may already have emitted values when an
	// optional command is refused. Keep this optimization explicit.
	if ctx.Value(arrowComputeKey{}) == nil || automaticArrowCompute(ctx) || p.predicate != nil || len(p.hashFields) == 0 {
		return nil, false, nil
	}
	// Extra HASH inputs can affect legacy decode and validation. Only send
	// fields the bound projection can consume directly as managed integers.
	plan := arrowComputePlan{Projection: make([]int, len(p.hashFields))}
	for i, field := range p.hashFields {
		at := slices.IndexFunc(p.columns, func(col projectionColumn) bool { return col.field == field })
		if at < 0 || !p.columns[at].column.Type.Kind.isInteger() || p.columns[at].column.MissingThrough != 0 {
			return nil, false, nil
		}
		plan.Projection[i] = i
	}
	kept := make([]string, 0, len(logical))
	err := conn.computeArrowHashes(ctx, it.meta.prefix(), logical, physical, p.hashFields, plan, func(record arrow.RecordBatch, keys []string) error {
		return arrowComputeRows(record, keys, len(p.hashFields), func(pos int, columns []*array.Int64, row int) error {
			id, err := strconv.ParseInt(strings.TrimPrefix(keys[pos], it.meta.prefix()), 10, 64)
			if err != nil {
				return err
			}
			if err := p.consumeArrowHash(hashProjectionRow{typed: columns, rowID: id, index: row}); err != nil {
				return err
			}
			kept = append(kept, keys[pos])
			return nil
		})
	})
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(logical)))
		it.diagnostics.matched.Add(int64(len(kept)))
	}
	return kept, true, err
}

func arrowWherePredicate(where wherePlan) Expr {
	if where.original != nil {
		return where.original
	}
	return where.residual
}

// The row-returning SELECT path can fuse integer filtering with projection
// when the result needs no order, limit, computed expression or auxiliary field.
func (e *executor) tryArrowFilteredSelect(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) ([][]Value, bool, error) {
	req := sc.req
	if ctx.Value(arrowComputeKey{}) == nil || ctx.Value(arrowHashScanKey{}) == nil || req.where.none ||
		req.where.keys != nil || req.meta == nil || !req.meta.SnapshotOverlay || !managedRowIDTable(req.meta) ||
		len(req.meta.PendingCleanup) != 0 || !plan.streamable() || plan.qualify != nil || len(plan.order) != 0 ||
		plan.sel.Limit != nil || plan.sel.Offset != nil || plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil ||
		arrowWherePredicate(req.where) == nil {
		return nil, false, nil
	}
	var fields []string
	field := func(name string) (int, bool) {
		col, ok := arrowIntegerField(req.meta, name)
		if !ok {
			return 0, false
		}
		at := slices.Index(fields, col.field())
		if at < 0 {
			at = len(fields)
			fields = append(fields, col.field())
		}
		return at, true
	}
	filters, ok := bindArrowComputeFilter(arrowWherePredicate(req.where), params, field)
	if !ok {
		return nil, false, nil
	}
	compute := arrowComputePlan{Filters: filters}
	types := make([]ColType, len(plan.items))
	for i, item := range plan.items {
		ref, ok := arrowComputeColumn(item.expr)
		if !ok {
			return nil, false, nil
		}
		col, ok := arrowIntegerField(req.meta, ref.Name)
		if !ok {
			return nil, false, nil
		}
		at, _ := field(ref.Name)
		compute.Projection = append(compute.Projection, at)
		types[i] = col.Type
	}
	req.where.original, req.where.residual = nil, nil
	if len(fields)+2 > arrowHashScanFields || len(compute.Projection) > arrowHashScanFields || !snapshotHashFetch(req) {
		return nil, false, nil
	}
	it, err := e.openScan(ctx, req, params)
	if err != nil {
		return nil, true, err
	}
	defer it.close(ctx)
	var rows [][]Value
	handled, err := it.computeVisibleArrowPages(ctx, fields, compute, func(record arrow.RecordBatch, keys []string) error {
		return arrowComputeRows(record, keys, len(types), func(_ int, columns []*array.Int64, index int) error {
			row := make([]Value, len(types))
			for i, col := range columns {
				row[i] = nullValue(types[i])
				if !col.IsNull(index) {
					row[i] = intValue(types[i], col.Value(index))
				}
			}
			rows = append(rows, row)
			return nil
		})
	})
	if errors.Is(err, errArrowComputeUnavailable) {
		return nil, false, nil
	}
	return rows, handled, err
}
