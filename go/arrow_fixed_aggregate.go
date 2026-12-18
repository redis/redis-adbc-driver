// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// The module cannot represent every SQL NUMERIC intermediate in 38
// digits. A budget refusal is read-only and discards the entire partial plan.
var errArrowFixedBudget = errors.New("Arrow fixed-point aggregate exceeds its budget")

// Keep low-cardinality grouping in memory. Larger shapes fall back to the
// bounded partition and spill planner under the same statement snapshot.
const arrowFixedGroupLimit = 1024
const arrowSegmentFactGroupLimit = 4096
const arrowExtendedJoinGroupLimit = 16 * 1024

type arrowFixedPlan struct {
	Scales     []*int32              `json:"scales"`
	Groups     []int                 `json:"groups"`
	Filters    []arrowFixedFilter    `json:"filters"`
	Reductions []arrowFixedReduction `json:"reductions"`
}

type arrowFixedFilter struct {
	Field int    `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

type arrowFixedReduction struct {
	Op    string          `json:"op"`
	Input *arrowFixedExpr `json:"input,omitempty"`
	When  *int            `json:"when,omitempty"`
}

type arrowFixedExpr struct {
	Op             string          `json:"op"`
	Field          *int            `json:"field,omitempty"`
	Value          string          `json:"value,omitempty"`
	Scale          *int32          `json:"scale,omitempty"`
	Left           *arrowFixedExpr `json:"left,omitempty"`
	Right          *arrowFixedExpr `json:"right,omitempty"`
	Bits           uint8           `json:"bits,omitempty"`
	Input          *arrowFixedExpr `json:"input,omitempty"`
	LowerExclusive *int64          `json:"lower_exclusive,omitempty"`
	UpperInclusive *int64          `json:"upper_inclusive,omitempty"`
}

type arrowFixedShape struct {
	expr  *arrowFixedExpr
	kind  Kind
	width int32
	scale int32
}

type arrowFixedBinding struct {
	distinctContext context.Context
	distinctBudget  *int
	fields          []string
	groups          []columnMeta
	types           []arrowFixedShape
	spec            arrowFixedPlan
	star            bool
	allowCase       bool
	tableJoin       bool
	usesCase        bool
	joinExpressions bool
	conditionalSums bool
	intRanges       bool
	usesIntRanges   bool
	joinCases       map[int]arrowJoinCaseInput
	groupLimit      int

	strictCountBatch  bool
	memoPartialGroups bool
}

func (b *arrowFixedBinding) slot(col columnMeta) int {
	field := col.field()
	if i := slices.Index(b.fields, field); i >= 0 {
		return i
	}
	b.fields = append(b.fields, field)
	var scale *int32
	if col.Type.Kind != KindString {
		s := col.Type.Scale
		scale = &s
	}
	b.spec.Scales = append(b.spec.Scales, scale)
	return len(b.fields) - 1
}

func arrowFixedColumn(meta *tableMeta, expr Expr) (columnMeta, bool) {
	ref, ok := arrowComputeColumn(expr)
	if !ok {
		return columnMeta{}, false
	}
	col, ok := meta.column(ref.Name)
	return col, ok && col.MissingThrough == 0 && col.Type.Alias == ""
}

func (b *arrowFixedBinding) expression(meta *tableMeta, expr Expr, depth int) arrowFixedShape {
	if depth == 8 {
		return arrowFixedShape{}
	}
	if col, ok := arrowFixedColumn(meta, expr); ok && (col.Type.Kind.isInteger() ||
		col.Type.Kind == KindDecimal && col.Type.Precision > 0 && col.Type.Precision <= 34 && col.Type.Scale >= 0 && col.Type.Scale <= 18) {
		slot := b.slot(col)
		precision, scale := numericShape(col.Type)
		return arrowFixedShape{&arrowFixedExpr{Op: "field", Field: &slot}, col.Type.Kind, precision, scale}
	}
	switch x := expr.(type) {
	case *Literal:
		if x.Unknown || x.V.Null || !(x.V.T.Kind.isInteger() || x.V.T.Kind == KindDecimal) {
			break
		}
		n, scale, _ := asDecimal(x.V)
		if scale >= 0 && scale <= 18 && decimalDigits(n) <= 34 {
			return arrowFixedShape{&arrowFixedExpr{Op: "literal", Value: n.String(), Scale: &scale}, x.V.T.Kind, decimalDigits(n), scale}
		}
	case *Case:
		if conditional := b.joinTextCase(meta, x); conditional.expr != nil {
			return conditional
		}
		if !b.allowCase || x.Operand != nil || len(x.Whens) != 1 {
			break
		}
		when := x.Whens[0]
		test, tok := when.When.(*IsNull)
		yes, yok := when.Then.(*Literal)
		no, nok := x.Else.(*Literal)
		if !tok || test.field || !yok || !nok || yes.Unknown || no.Unknown ||
			yes.V.Null || no.V.Null || !yes.V.T.Kind.isInteger() || !no.V.T.Kind.isInteger() {
			break
		}
		col, ok := arrowFixedColumn(meta, test.X)
		if !ok || !arrowFixedComparable(col.Type) {
			break
		}
		t, err := inferType(x, meta.types(), nil)
		if err != nil || !t.Kind.isInteger() {
			break
		}
		onNull, onValue := b.expression(meta, yes, depth+1), b.expression(meta, no, depth+1)
		if onNull.expr == nil || onValue.expr == nil {
			break
		}
		if test.Not {
			onNull, onValue = onValue, onNull
		}
		field := b.slot(col)
		width, scale := numericShape(t)
		b.usesCase = true
		return arrowFixedShape{
			&arrowFixedExpr{Op: "if_null", Field: &field, Left: onNull.expr, Right: onValue.expr},
			t.Kind, width, scale,
		}
	case *Binary:
		if x.nested || x.Op != "+" && x.Op != "-" && x.Op != "*" {
			break
		}
		l, r := b.expression(meta, x.L, depth+1), b.expression(meta, x.R, depth+1)
		// SQL integer arithmetic checks each node's declared width. This
		// expression protocol carries an explicit width for supported nodes.
		if l.expr == nil || r.expr == nil {
			break
		}
		if l.kind != KindDecimal && r.kind != KindDecimal {
			if !b.star || (x.Op != "-" && !(x.Op == "*" && b.tableJoin)) {
				break
			}
			t, err := inferType(x, meta.types(), nil)
			if err != nil {
				break
			}
			bits := map[Kind]uint8{KindInt16: 16, KindInt32: 32, KindInt64: 64}[t.Kind]
			if bits == 0 {
				break
			}
			width, scale := numericShape(t)
			op := "sub"
			if x.Op == "*" {
				op = "mul"
			}
			return arrowFixedShape{&arrowFixedExpr{Op: op, Left: l.expr, Right: r.expr, Bits: bits}, t.Kind, width, scale}
		}
		if !l.kind.isInteger() && l.kind != KindDecimal || !r.kind.isInteger() && r.kind != KindDecimal {
			break
		}
		scale := max(l.scale, r.scale)
		width := max(l.width-l.scale, r.width-r.scale) + scale + 1
		op := "add"
		if x.Op == "-" {
			op = "sub"
		}
		if x.Op == "*" {
			op, scale, width = "mul", l.scale+r.scale, l.width+r.width
		}
		// Actual values can be smaller than their declared widths. The
		// module checks each operation and partial sum before returning it.
		if scale <= 18 && width <= 76 {
			return arrowFixedShape{&arrowFixedExpr{Op: op, Left: l.expr, Right: r.expr}, KindDecimal, width, scale}
		}
	}
	return arrowFixedShape{}
}

func (b *arrowFixedBinding) filter(expr Expr, meta *tableMeta, env *evalEnv) bool {
	if expr == nil {
		return true
	}
	if len(b.spec.Filters) >= 32 {
		return false
	}
	if x, ok := expr.(*Binary); ok && x.Op == "AND" && !x.nested {
		return b.filter(x.L, meta, env) && b.filter(x.R, meta, env)
	}
	if x, ok := expr.(*IsNull); ok && !x.field {
		col, ok := arrowFixedColumn(meta, x.X)
		if !ok || !arrowFixedComparable(col.Type) {
			return false
		}
		op := "is_null"
		if x.Not {
			op = "is_not_null"
		}
		b.spec.Filters = append(b.spec.Filters, arrowFixedFilter{Field: b.slot(col), Op: op})
		return true
	}
	ref, op, other, ok := comparison(expr)
	if !ok || !isConstantTree(other) {
		return false
	}
	op, ok = arrowComputeOperator(op)
	col, found := arrowFixedColumn(meta, ref)
	if !ok || !found || !arrowFixedComparable(col.Type) {
		return false
	}
	v, err := env.eval(other)
	if err != nil || v.Null {
		return false
	}
	var raw string
	if col.Type.Kind == KindDate {
		if v.T.Kind != KindDate {
			return false
		}
		raw = strconv.FormatInt(v.I, 10)
	} else {
		if !(v.T.Kind.isInteger() || v.T.Kind == KindDecimal) {
			return false
		}
		n, scale, _ := asDecimal(v)
		aligned := rescaleDecimal(n, scale, col.Type.Scale)
		if rescaleDecimal(aligned, col.Type.Scale, scale).Cmp(n) != 0 || decimalDigits(aligned) > 38 {
			return false
		}
		raw = aligned.String()
	}
	b.spec.Filters = append(b.spec.Filters, arrowFixedFilter{Field: b.slot(col), Op: op, Value: raw})
	return true
}

func arrowFixedComparable(t ColType) bool {
	return t.Kind == KindDate || t.Kind.isInteger() ||
		t.Kind == KindDecimal && t.Precision > 0 && t.Precision <= 34 && t.Scale >= 0 && t.Scale <= 18
}

func bindArrowFixed(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv) (arrowFixedBinding, bool) {
	return bindArrowFixedPlan(plan, wp, aggs, env, false, false)
}

func bindArrowFixedPlan(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, allowCase, factGroups bool) (arrowFixedBinding, bool) {
	return bindArrowFixedPlanMode(plan, wp, aggs, env, allowCase, factGroups, false)
}

func bindArrowFixedPlanMode(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, allowCase, factGroups, tableJoin bool) (arrowFixedBinding, bool) {
	return bindArrowFixedPlanOptions(plan, wp, aggs, env, allowCase, factGroups, tableJoin, false)
}

func bindArrowFixedPlanOptions(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, allowCase, factGroups, tableJoin, extendedGrouping bool) (arrowFixedBinding, bool) {
	return bindArrowFixedPlanExpressions(plan, wp, aggs, env, allowCase, factGroups, tableJoin, extendedGrouping, false, false)
}

func bindArrowFixedPlanExpressions(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, allowCase, factGroups, tableJoin, extendedGrouping, joinExpressions, conditionalSums bool) (arrowFixedBinding, bool) {
	return bindArrowFixedPlanRanges(plan, wp, aggs, env, allowCase, factGroups, tableJoin, extendedGrouping, joinExpressions, conditionalSums, false)
}

func bindArrowFixedPlanRanges(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, allowCase, factGroups, tableJoin, extendedGrouping, joinExpressions, conditionalSums, intRanges bool) (arrowFixedBinding, bool) {
	meta := plan.meta
	b := arrowFixedBinding{star: meta.join != nil, allowCase: allowCase, tableJoin: tableJoin, joinExpressions: joinExpressions, conditionalSums: conditionalSums, intRanges: intRanges, spec: arrowFixedPlan{Scales: []*int32{}, Groups: []int{}, Filters: []arrowFixedFilter{}}}
	maxGroupColumns := 4
	if factGroups {
		b.groupLimit = arrowSegmentFactGroupLimit
	}
	if extendedGrouping && tableJoin {
		maxGroupColumns = 8
		b.groupLimit = arrowExtendedJoinGroupLimit
	}
	if len(aggs) == 0 || len(aggs) > 32 || len(plan.sel.GroupBy) > maxGroupColumns || plan.grouping != nil ||
		wp.none || wp.keys != nil || !b.filter(arrowWherePredicate(wp), meta, env) {
		return b, false
	}
	repNeed := aggregateRepresentativeNeed(plan, aggs)
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(meta, expr)
		exactDecimal := extendedGrouping && tableJoin && col.Type.Kind == KindDecimal && arrowFixedComparable(col.Type)
		if !ok || !col.Type.Kind.isInteger() && col.Type.Kind != KindString && col.Type.Kind != KindDate && !exactDecimal ||
			factGroups && col.Type.Kind == KindString && (col.Type.Fixed || col.Type.Collation != "") {
			return b, false
		}
		delete(repNeed, col.Name)
		b.groups = append(b.groups, col)
		b.spec.Groups = append(b.spec.Groups, b.slot(col))
	}
	if len(repNeed) != 0 {
		return b, false
	}
	decimal, exactDistinct := false, false
	for _, f := range aggs {
		var shape arrowFixedShape
		var when *int
		if f.Filter != nil || len(f.OrderBy) != 0 || f.WithinGroup {
			return b, false
		}
		if f.Distinct {
			var ok bool
			shape, ok = b.exactDistinctShape(meta, f, env)
			if !ok {
				return b, false
			}
			exactDistinct = true
			b.types = append(b.types, shape)
			b.spec.Reductions = append(b.spec.Reductions, arrowFixedReduction{Op: "count_distinct", Input: shape.expr})
			continue
		}
		op := strings.ToLower(f.Name)
		switch op {
		case "count", "sum", "min", "max":
		case "avg":
			op = "sum"
		default:
			return b, false
		}
		if !f.Star {
			if len(f.Args) != 1 {
				return b, false
			}
			if conditional, ok := f.Args[0].(*Case); ok && f.Name == "SUM" {
				shape, when = b.joinConditionalSum(meta, conditional)
				if shape.expr == nil && b.intRanges {
					shape = b.joinIntRange(meta, conditional)
				}
			}
			if shape.expr == nil {
				shape = b.expression(meta, f.Args[0], 0)
			}
			if shape.expr == nil {
				return b, false
			}
		} else if op != "count" {
			return b, false
		}
		decimal = decimal || shape.kind == KindDecimal
		b.types = append(b.types, shape)
		b.spec.Reductions = append(b.spec.Reductions, arrowFixedReduction{Op: op, Input: shape.expr, When: when})
	}
	return b, (decimal || exactDistinct || b.star || factGroups && len(b.groups) != 0) && len(b.fields)+2 <= arrowHashScanFields
}

func (e *executor) arrowFixedAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if ctx.Value(arrowComputeKey{}) == nil || ctx.Value(arrowHashScanKey{}) == nil || e.store == nil {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	meta := plan.meta
	pin := snapshotOf(ctx)
	if !ok || !direct.hashAggregate ||
		e.gpu != nil || e.retained != nil || !managedRowIDTable(meta) || pin == nil || pin.pin == nil || pin.write || pin.maintenance ||
		meta.SnapshotRows == nil || len(meta.PendingCleanup) != 0 {
		return nil, false, nil
	}
	types := meta.types()
	env := e.newEnv(ctx, types, params)
	bound, ok := bindArrowFixed(plan, wp, aggs, env)
	if !ok {
		return nil, false, nil
	}
	// A single published generation has the same exact directory as an
	// overlay. Use a request-local view, with the existing pin held.
	if !meta.SnapshotOverlay && !e.store.flexSnapshotTable(meta) {
		if len(meta.SnapshotSegments) != 0 || snapshotDataID(meta.prefix()) == "" || snapshotOwns(ctx, meta.prefix()) {
			return nil, false, nil
		}
		view := *meta
		view.SnapshotOverlay = true
		meta = &view
	}
	bulk := direct.hashAggregateBulk && len(bound.groups) != 0
	// On a single immutable generation, a broad index query is more
	// expensive than the exact directory. The same bound predicate is
	// still evaluated by the module against every winning row.
	if bulk && e.store.arrowFeatureAvailable(arrowFeatureCompute) && len(meta.SnapshotSegments) == 0 &&
		meta.SnapshotRows != nil && *meta.SnapshotRows >= aggregatePartitionRows && wp.query != "" && wp.query != "*" {
		if n, err := e.store.countMatches(ctx, meta.index(), wp.query); err == nil && n >= *meta.SnapshotRows-*meta.SnapshotRows/8 {
			wp.query = "*"
		}
	}
	wp.original, wp.residual = nil, nil
	it, err := e.openScan(ctx, scanRequest{meta: meta, where: wp}, params)
	if err != nil {
		return nil, true, err
	}
	defer it.close(ctx)
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok && it.delta != nil {
		m.computeDirectoryScans.Add(1)
	}

	return e.computeArrowFixedGroups(ctx, it, bound, aggs, types, env, arrowComputePlan{Aggregate: &bound.spec, bulk: bulk})
}

func (e *executor) computeArrowFixedGroups(ctx context.Context, it *scanIter, bound arrowFixedBinding, aggs []*Func,
	types map[string]ColType, env *evalEnv, spec arrowComputePlan) ([]aggGroup, bool, error) {
	return e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return it.computeVisibleArrowPages(ctx, bound.fields, spec, func(batch arrow.RecordBatch, keys []string) error {
			return consume(batch, len(keys))
		})
	})
}

type arrowFixedGroupState struct {
	rep  map[string]Value
	accs []*accumulator
}

func mergeArrowFixedGroupStates(ctx context.Context, bound arrowFixedBinding, aggs []*Func,
	read func(func(arrow.RecordBatch, int) error) (bool, error)) ([]*arrowFixedGroupState, bool, error) {
	distinctEntries := 0
	bound.distinctBudget = &distinctEntries
	bound.distinctContext = ctx
	groups := map[string]*arrowFixedGroupState{}
	var order []*arrowFixedGroupState
	memo := bound.partialGroupMemo()
	get := func(values []Value) *arrowFixedGroupState {
		key := rowKey(values)
		if g := groups[key]; g != nil {
			return g
		}
		g := &arrowFixedGroupState{rep: map[string]Value{}, accs: make([]*accumulator, len(aggs))}
		for i, col := range bound.groups {
			g.rep[col.Name] = values[i]
		}
		for i, f := range aggs {
			g.accs[i] = newAccumulator(f)
		}
		groups[key] = g
		order = append(order, g)
		return g
	}
	if len(bound.groups) == 0 {
		get(nil)
	}
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		if err := bound.read(batch, rows, memo, func(values []Value) []*accumulator { return get(values).accs }); err != nil {
			return err
		}
		if len(groups) > max(arrowFixedGroupLimit, bound.groupLimit) {
			return errArrowFixedBudget
		}
		return nil
	})
	if errors.Is(err, errArrowFixedBudget) || errors.Is(err, errArrowComputeUnavailable) {
		return nil, false, nil
	}
	if err != nil || !handled {
		return nil, handled, err
	}
	if memo != nil && memo.hits > 0 {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.managedFixedPartialGroupMemoHits.Add(memo.hits)
		}
	}
	return order, true, nil
}

func (e *executor) mergeArrowFixedGroups(ctx context.Context, bound arrowFixedBinding, aggs []*Func,
	types map[string]ColType, env *evalEnv, read func(func(arrow.RecordBatch, int) error) (bool, error)) ([]aggGroup, bool, error) {
	aggTypes := make([]ColType, len(aggs))
	for i, f := range aggs {
		t, err := inferType(f, types, nil)
		if err != nil {
			return nil, true, invalidArg(err)
		}
		aggTypes[i] = t
	}
	order, handled, err := mergeArrowFixedGroupStates(ctx, bound, aggs, read)
	if err != nil || !handled {
		return nil, handled, err
	}
	result := make([]aggGroup, 0, len(order))
	for _, g := range order {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		env.row = g.rep
		results := make(map[*Func]Value, len(aggs))
		for i, f := range aggs {
			value, err := g.accs[i].result(env, aggTypes[i])
			if err != nil {
				return nil, true, invalidArg(err)
			}
			results[f] = value
		}
		result = append(result, aggGroup{rep: g.rep, results: results})
	}
	return result, true, nil
}

type arrowFixedPartialColumns struct {
	keys     []*array.Binary
	counts   []*array.Int64
	values   []*array.Decimal128
	distinct []*array.Binary
}

func (b arrowFixedBinding) partialColumns(batch arrow.RecordBatch, rows int) (arrowFixedPartialColumns, error) {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	if batch.NumCols() != int64(len(b.groups)+2*len(b.types)) ||
		batch.NumRows() > int64(rows) || len(b.groups) == 0 && batch.NumRows() != 1 {
		return arrowFixedPartialColumns{}, invalid
	}
	keys := make([]*array.Binary, len(b.groups))
	counts, values := make([]*array.Int64, len(b.types)), make([]*array.Decimal128, len(b.types))
	for i := range keys {
		var ok bool
		keys[i], ok = batch.Column(i).(*array.Binary)
		if !ok || batch.Schema().Field(i).Name != "group_"+strconv.Itoa(i) {
			return arrowFixedPartialColumns{}, invalid
		}
	}
	distinct := make([]*array.Binary, len(b.types))
	for i := range b.types {
		var okCount, okValue bool
		j := len(keys) + 2*i
		counts[i], okCount = batch.Column(j).(*array.Int64)
		if i < len(b.spec.Reductions) && b.spec.Reductions[i].Op == "count_distinct" {
			distinct[i], okValue = batch.Column(j + 1).(*array.Binary)
			if !okCount || !okValue || batch.Schema().Field(j).Name != "count_"+strconv.Itoa(i) || batch.Schema().Field(j+1).Name != "value_"+strconv.Itoa(i) {
				return arrowFixedPartialColumns{}, invalid
			}
			continue
		}
		values[i], okValue = batch.Column(j + 1).(*array.Decimal128)
		if !okCount || !okValue || batch.Schema().Field(j).Name != "count_"+strconv.Itoa(i) ||
			batch.Schema().Field(j+1).Name != "value_"+strconv.Itoa(i) ||
			!arrow.TypeEqual(values[i].DataType(), &arrow.Decimal128Type{Precision: 38}) {
			return arrowFixedPartialColumns{}, invalid
		}
	}
	return arrowFixedPartialColumns{keys: keys, counts: counts, values: values, distinct: distinct}, nil
}

func (b arrowFixedBinding) read(batch arrow.RecordBatch, rows int, memo *arrowFixedPartialGroupMemo[[]*accumulator], accumulators func([]Value) []*accumulator) error {
	ctx := b.distinctContext
	if ctx == nil {
		ctx = context.Background()
	}
	columns, err := b.partialColumns(batch, rows)
	if err != nil {
		return err
	}
	keys, counts, values := columns.keys, columns.counts, columns.values
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	groupValues := make([]Value, len(keys))
	remaining := int64(rows)
	for row := 0; row < int(batch.NumRows()); row++ {
		var accs []*accumulator
		if memo != nil {
			accs, _ = memo.lookup(keys, row)
		}
		if accs == nil {
			if !b.decodePartialGroup(keys, row, groupValues) {
				return invalid
			}
			accs = accumulators(groupValues)
			if memo != nil {
				memo.remember(keys, row, accs)
			}
		}
		for i, t := range b.types {
			acc := accs[i]
			n := counts[i].Value(row)
			if columns.distinct[i] != nil {
				if err := cancelled(ctx); err != nil {
					return err
				}
				binary := columns.distinct[i]
				raw := binary.Value(row)
				if counts[i].IsNull(row) || binary.IsNull(row) || n < 0 || n > 65536 || int64(len(raw)) != n*16 {
					return invalid
				}
				if acc.distinct == nil {
					acc.distinct = map[string]bool{}
				}
				var previous big.Int
				havePrevious := false
				limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(38), nil)
				if b.types[i].kind == KindDecimal && b.types[i].width > 0 {
					limit.Exp(big.NewInt(10), big.NewInt(int64(min(38, b.types[i].width))), nil)
				}
				var value, absolute big.Int
				var reversed [16]byte
				modulus := new(big.Int).Lsh(big.NewInt(1), 128)
				for offset := 0; offset < len(raw); offset += 16 {
					if offset%16384 == 0 {
						if err := cancelled(ctx); err != nil {
							return err
						}
					}
					cell := raw[offset : offset+16]
					for j := range reversed {
						reversed[15-j] = cell[j]
					}
					value.SetBytes(reversed[:])
					if cell[15]&128 != 0 {
						value.Sub(&value, modulus)
					}
					if absolute.Abs(&value).Cmp(limit) >= 0 || havePrevious && previous.Cmp(&value) >= 0 {
						return invalid
					}
					if b.types[i].kind != KindDecimal && !value.IsInt64() {
						return invalid
					}
					previous.Set(&value)
					havePrevious = true
					key := string(cell)
					if !acc.distinct[key] {
						if b.distinctBudget != nil {
							if *b.distinctBudget >= 65536 {
								return errArrowFixedBudget
							}
							*b.distinctBudget++
						}
						if len(acc.distinct) >= 65536 {
							return errArrowFixedBudget
						}
						if err := retainedAllocate(ctx, 1, 96); err != nil {
							return err
						}
						acc.distinct[key] = true
						acc.count++
						if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
							m.exactDistinctValuesRetained.Add(1)
						}
					}
				}
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.exactDistinctPartials.Add(1)
					m.exactDistinctValuesReceived.Add(n)
				}
				continue
			}
			if counts[i].IsNull(row) || n < 0 || n > int64(rows) || values[i].IsNull(row) != (n == 0 || acc.fn.Name == "COUNT") {
				return invalid
			}
			if b.strictCountBatch && acc.fn.Name == "COUNT" && acc.fn.Star {
				if n > remaining {
					return invalid
				}
				remaining -= n
			}
			if acc.fn.Name == "COUNT" || n == 0 {
				acc.count += n
				continue
			}
			v := values[i].Value(row).BigInt()
			if acc.sum != nil {
				part := exactSum{n: n, scale: t.scale, exp: -int(t.scale)}
				part.sum.Set(v)
				mergeExactSum(acc.sum, &part)
				acc.count += n
				continue
			}
			if t.kind == KindDecimal {
				acc.add(decimalValue(v, max(38, t.width), t.scale))
			} else if v.IsInt64() {
				acc.add(intValue(ColType{Kind: t.kind}, v.Int64()))
			} else {
				return invalid
			}
			acc.count += n - 1
		}
	}
	return nil
}

// Decode groups with the same SQL types on both native merge paths. A memo
// hit can skip this only after verifying the complete typed tuple's bytes.
func (b arrowFixedBinding) decodePartialGroup(keys []*array.Binary, row int, out []Value) bool {
	for i, key := range keys {
		t := b.groups[i].Type
		out[i] = nullValue(t)
		if !key.IsNull(row) {
			value, err := decodeStored(string(key.Value(row)), t)
			if err != nil {
				return false
			}
			out[i] = value
		}
	}
	return true
}
