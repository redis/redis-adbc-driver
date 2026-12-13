// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const (
	compactItemHavingMaxDimensionRows = 16 * 1024
	compactItemHavingMaxTextBytes     = 4 << 20
	compactItemHavingMaxPairs         = 256 * 1024
	compactItemHavingMaxOutput        = 16 * 1024
)

type compactItemHavingKey struct{}

type compactHavingPair struct {
	item, day int64
	nullDay   bool
}

type compactHavingCount struct {
	key   compactHavingPair
	count int64
}

type compactHavingLabel struct {
	value        Value
	multiplicity int64
}

type compactItemHavingCapture struct {
	plan     *selectPlan
	labels   map[int64][]compactHavingLabel
	index    map[compactHavingPair]int
	counts   []compactHavingCount
	keyType  ColType
	dateType ColType
	minimum  int64
}

func (e *executor) arrowCompactItemHaving(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	if plan.having == nil || len(plan.items) != 4 || len(plan.sel.GroupBy) != 3 ||
		os.Getenv("REDIS_ARROW_COMPACT_ITEM_HAVING") != "1" || !e.managedSegmentStarAvailable(ctx) {
		return nil, false, nil
	}
	lower, capture := bindCompactItemHaving(ctx, plan)
	if err := cancelled(ctx); err != nil {
		return nil, true, err
	}
	if lower == nil {
		traceArrowJoin(ctx, "compact-having", "binding", "declined")
		return nil, false, nil
	}
	traceArrowJoin(ctx, "compact-having", "binding", "accepted")
	w, err := e.planWhere(ctx, lower.sel.Where, lower.meta, params)
	if err != nil || w.none {
		traceArrowJoin(ctx, "compact-having", "where", "empty-or-error")
		return nil, w.none, err
	}
	_, used, err := e.arrowSegmentTableJoinGroups(context.WithValue(ctx, compactItemHavingKey{}, capture),
		lower, w, []*Func{{Name: "COUNT", Star: true}}, params, nil, nil, nil, nil)
	if err != nil || !used {
		traceArrowJoin(ctx, "compact-having", "result", "unavailable")
		return nil, used, err
	}
	rows, err := capture.rows(ctx)
	if errors.Is(err, errArrowFixedBudget) {
		traceArrowJoin(ctx, "compact-having", "result", "output-budget")
		return nil, false, nil
	}
	if err == nil {
		traceArrowJoin(ctx, "compact-having", "result", "accepted")
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.compactItemHavingPlans.Add(1)
			m.compactItemHavingPairs.Add(int64(len(capture.counts)))
		}
	}
	return rows, true, err
}

func isCompactHavingCount(expr Expr) bool {
	f, ok := expr.(*Func)
	return ok && f.Name == "COUNT" && f.Star && len(f.Args) == 0 && !f.Distinct &&
		f.Filter == nil && len(f.OrderBy) == 0 && !f.WithinGroup
}

// Keep the exact materialized description values and their multiplicities.
// Once the fact/date join is counted, each description multiplies that count
// independently. This preserves duplicate item rows and same-day date keys.
func bindCompactItemHaving(ctx context.Context, plan *selectPlan) (*selectPlan, *compactItemHavingCapture) {
	sel, jp := plan.sel, plan.meta.join
	if jp == nil || len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 ||
		len(sel.Joins) != 2 || !sel.Joins[0].Comma || !sel.Joins[1].Comma ||
		sel.From == nil || sel.Joins[0].Table == nil || sel.Joins[1].Select == nil ||
		len(plan.items) != 4 || len(sel.GroupBy) != 3 || plan.grouping != nil ||
		plan.windowed() || plan.hasCorrelated() || plan.qualify != nil || len(plan.order) != 0 ||
		len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 || sel.Limit != nil || sel.Offset != nil ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil || !isCompactHavingCount(plan.items[3].expr) ||
		plan.items[3].typ != typeInt64 {
		return nil, nil
	}
	having, ok := plan.having.(*Binary)
	if !ok || having.Op != ">" || having.nested || !isCompactHavingCount(having.L) {
		return nil, nil
	}
	minimum, ok := having.R.(*Literal)
	if !ok || minimum.V.Null || !minimum.V.T.Kind.isInteger() || minimum.V.I < 0 {
		return nil, nil
	}
	for i, item := range jp.items {
		if item.on != nil || item.nullable || item.natural || len(item.using) != 0 || item.lateral != nil || len(item.scopeRels) != 0 {
			return nil, nil
		}
		for _, earlier := range jp.items[:i] {
			if strings.HasPrefix(item.prefix, earlier.prefix) || strings.HasPrefix(earlier.prefix, item.prefix) {
				return nil, nil
			}
		}
	}
	fact, calendar, dimension := jp.items[0], jp.items[1], jp.items[2]
	dim := dimension.base
	if !dim.isMem || dim.view != nil || dim.lazy != nil || dim.join != nil || dim.retainedSource ||
		dim.memLen() > compactItemHavingMaxDimensionRows {
		return nil, nil
	}
	var cols [3]columnMeta
	for i, expr := range sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		out, outOK := arrowFixedColumn(plan.meta, plan.items[i].expr)
		if !ok || !outOK || col.Name != out.Name || col.Type != plan.items[i].typ {
			return nil, nil
		}
		cols[i] = col
	}
	if cols[0].Type.Kind != KindString || cols[0].Type.Collation != "" || !cols[1].Type.Kind.isInteger() ||
		cols[2].Type.Kind != KindDate || !strings.HasPrefix(cols[0].Name, dimension.prefix) ||
		!strings.HasPrefix(cols[1].Name, dimension.prefix) || !strings.HasPrefix(cols[2].Name, calendar.prefix) {
		return nil, nil
	}

	var key *ColumnRef
	var where []Expr
	for _, term := range conjuncts(sel.Where, nil) {
		refs, movable := jp.itemsOf(term)
		if !movable || containsSubquery(term) {
			return nil, nil
		}
		if !slices.Contains(refs, 2) {
			where = append(where, term)
			continue
		}
		b, ok := term.(*Binary)
		if !ok || b.Op != "=" || b.nested || key != nil || !slices.Equal(refs, []int{0, 2}) {
			return nil, nil
		}
		left, lok := arrowFixedColumn(plan.meta, b.L)
		right, rok := arrowFixedColumn(plan.meta, b.R)
		if !lok || !rok || left.Type != cols[1].Type || right.Type != cols[1].Type {
			return nil, nil
		}
		if left.Name == cols[1].Name && strings.HasPrefix(right.Name, fact.prefix) {
			key = b.R.(*ColumnRef)
		} else if right.Name == cols[1].Name && strings.HasPrefix(left.Name, fact.prefix) {
			key = b.L.(*ColumnRef)
		} else {
			return nil, nil
		}
	}
	if key == nil || len(where) == 0 {
		return nil, nil
	}
	labels := readCompactHavingLabels(ctx, dim, strings.TrimPrefix(cols[1].Name, dimension.prefix),
		strings.TrimPrefix(cols[0].Name, dimension.prefix), cols[0].Type)
	if labels == nil {
		return nil, nil
	}
	date := plan.items[2].expr.(*ColumnRef)
	f, d := *fact, *calendar
	narrowJoin := &joinPlan{items: []*joinItem{&f, &d}}
	meta := *plan.meta
	meta.join = narrowJoin
	meta.Columns = slices.DeleteFunc(slices.Clone(meta.Columns), func(c columnMeta) bool {
		return strings.HasPrefix(c.Name, dimension.prefix)
	})
	s := *sel
	s.Where, s.GroupBy, s.Joins, s.Having = andAll(where), []Expr{key, date}, sel.Joins[:1], nil
	s.Items = []SelectItem{{Expr: key}, {Expr: date}}
	narrowJoin.planPushdown(s.Where)
	lower := *plan
	lower.meta, lower.sel, lower.having = &meta, &s, nil
	lower.items = []planItem{{name: key.Name, expr: key, typ: cols[1].Type}, {name: date.Name, expr: date, typ: cols[2].Type}}
	return &lower, &compactItemHavingCapture{plan: &lower, labels: labels, keyType: cols[1].Type, dateType: cols[2].Type, minimum: minimum.V.I}
}

func readCompactHavingLabels(ctx context.Context, dim *tableMeta, key, text string, textType ColType) map[int64][]compactHavingLabel {
	labels := make(map[int64][]compactHavingLabel)
	type lookup struct {
		item int64
		name string
	}
	index := make(map[lookup]int)
	keyFor := setKeyEncoder()
	bytes := 0
	for i, row := range dim.memRows() {
		if fixedJoinCheckpoint(ctx, i) != nil {
			return nil
		}
		value, hasKey := row[key]
		label, hasText := row[text]
		if !hasKey || !hasText || !value.Null && !value.T.Kind.isInteger() || !label.Null && label.T != textType {
			return nil
		}
		if value.Null {
			continue
		}
		if label.Null {
			label = nullValue(textType)
		}
		canonical := keyFor([]Value{label})
		k := lookup{value.I, canonical}
		group := labels[value.I]
		if j, exists := index[k]; exists {
			group[j].multiplicity++
		} else {
			bytes += len(canonical) + len(label.S)
			if bytes > compactItemHavingMaxTextBytes {
				return nil
			}
			index[k] = len(group)
			labels[value.I] = append(group, compactHavingLabel{label, 1})
		}
	}
	return labels
}

func (c *compactItemHavingCapture) read(ctx context.Context, bound arrowFixedBinding, batch arrow.RecordBatch, limit int) error {
	columns, err := bound.partialColumns(batch, limit)
	if err != nil {
		return err
	}
	if c.index == nil {
		c.index = make(map[compactHavingPair]int)
	}
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow item/date count partial")
	for row := range int(batch.NumRows()) {
		if err := fixedJoinCheckpoint(ctx, row); err != nil {
			return err
		}
		n := columns.counts[0].Value(row)
		if columns.counts[0].IsNull(row) || n < 1 || n > int64(limit) || !columns.values[0].IsNull(row) {
			return invalid
		}
		if columns.keys[0].IsNull(row) {
			continue
		}
		item, err := decodeStored(string(columns.keys[0].Value(row)), c.keyType)
		if err != nil {
			return invalid
		}
		if len(c.labels[item.I]) == 0 {
			continue
		}
		key := compactHavingPair{item: item.I, nullDay: columns.keys[1].IsNull(row)}
		if !key.nullDay {
			day, err := decodeStored(string(columns.keys[1].Value(row)), c.dateType)
			if err != nil {
				return invalid
			}
			key.day = day.I
		}
		j, ok := c.index[key]
		if !ok {
			j = len(c.counts)
			if j == compactItemHavingMaxPairs {
				return errArrowFixedBudget
			}
			c.index[key] = j
			c.counts = append(c.counts, compactHavingCount{key: key})
		}
		if c.counts[j].count > math.MaxInt64-n {
			return errArrowFixedBudget
		}
		c.counts[j].count += n
	}
	return nil
}

func (c *compactItemHavingCapture) rows(ctx context.Context) ([][]Value, error) {
	var rows [][]Value
	for i, group := range c.counts {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, err
		}
		for _, label := range c.labels[group.key.item] {
			if group.count > math.MaxInt64/label.multiplicity {
				return nil, errArrowFixedBudget
			}
			count := group.count * label.multiplicity
			if count <= c.minimum {
				continue
			}
			if len(rows) == compactItemHavingMaxOutput {
				return nil, errArrowFixedBudget
			}
			date := nullValue(c.dateType)
			if !group.key.nullDay {
				date = intValue(c.dateType, group.key.day)
			}
			rows = append(rows, []Value{label.value, intValue(c.keyType, group.key.item), date, intValue(typeInt64, count)})
		}
	}
	return rows, nil
}
