// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/apache/arrow-adbc/go/adbc"
)

const compactSetDimensionRows = 16 * 1024
const compactSetDimensionBytes = 4 << 20

type compactJoinedSetKey struct{}

type compactJoinedSetCache struct {
	mu        sync.Mutex
	dict      *compactJoinedSetDictionary
	attempted bool
}

type compactJoinedSetDictionary struct {
	source *tableMeta
	fields [3]string
	types  [3]ColType
	ids    map[int64]int
	names  [][2]Value
}

// Separate the string dimension from an exact INNER grouped set arm. The
// fact/date native join groups only the key and date. The dimension lookup
// then restores the requested tuple and collapses equivalent name pairs.
func (e *executor) compactJoinedSet(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	cache, _ := ctx.Value(compactJoinedSetKey{}).(*compactJoinedSetCache)
	if cache == nil || !e.managedSegmentStarAvailable(ctx) || plan.meta == nil {
		return nil, false, nil
	}
	lower, dimension, cols, ok := bindCompactJoinedSet(ctx, plan)
	if !ok || !e.scalarCohortSource(ctx, dimension) || dimension.SnapshotOverlay || len(dimension.SnapshotSegments) != 0 ||
		*dimension.SnapshotRows > compactSetDimensionRows || dimension.SnapshotArrow == nil ||
		dimension.SnapshotArrow.Data != snapshotDataID(dimension.prefix()) {
		return nil, false, nil
	}
	w, err := e.planWhere(ctx, lower.sel.Where, lower.meta, params)
	if err != nil || w.none {
		return nil, w.none, err
	}
	groups, used, err := e.arrowSegmentTableJoinGroups(ctx, lower, w, nil, params, nil, nil, nil, nil)
	if err != nil || !used {
		return nil, used, err
	}
	if len(groups) == 0 {
		return nil, true, nil
	}
	dict, err := cache.load(ctx, e, dimension, cols)
	if err != nil || dict == nil {
		return nil, err != nil, err
	}
	type tuple struct {
		id       int
		date     int64
		nullDate bool
	}
	seen := make(map[tuple]struct{}, len(groups))
	rows := make([][]Value, 0, len(groups))
	for _, group := range groups {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		key, date := group.rep[lower.items[0].name], group.rep[lower.items[1].name]
		id, found := dict.ids[key.I]
		if key.Null || !found {
			continue // The removed INNER join has no matching dimension row.
		}
		k := tuple{id, date.I, date.Null}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		names := dict.names[id]
		rows = append(rows, []Value{names[0], names[1], date})
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.compactJoinedSetArms.Add(1)
	}
	return rows, true, nil
}

func (c *compactJoinedSetCache) load(ctx context.Context, e *executor, source *tableMeta, cols [3]columnMeta) (*compactJoinedSetDictionary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.attempted {
		dict, err := e.readCompactJoinedSetDimension(ctx, source, cols)
		c.dict, c.attempted = dict, err == nil
		return dict, err
	}
	if c.dict == nil {
		return nil, nil
	}
	fields := [3]string{cols[0].field(), cols[1].field(), cols[2].field()}
	types := [3]ColType{cols[0].Type, cols[1].Type, cols[2].Type}
	if !sameSemiTable(c.dict.source, source) || c.dict.fields != fields || c.dict.types != types {
		return nil, nil
	}
	return c.dict, nil
}

func bindCompactJoinedSet(ctx context.Context, plan *selectPlan) (*selectPlan, *tableMeta, [3]columnMeta, bool) {
	var dictionary [3]columnMeta
	sel, jp := plan.sel, plan.meta.join
	if jp == nil || len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 ||
		len(sel.Joins) != 2 || !sel.Joins[0].Comma || !sel.Joins[1].Comma || sel.From == nil ||
		sel.Joins[0].Table == nil || sel.Joins[1].Table == nil || len(plan.items) != 3 ||
		len(sel.GroupBy) != 3 || plan.grouping != nil || len(plan.outerAggs) != 0 ||
		len(plan.order) != 0 || len(sel.OrderBy) != 0 || sel.Having != nil || sel.Qualify != nil ||
		sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil ||
		plan.windowed() || plan.hasCorrelated() || len(plan.extraNeed) != 0 {
		return nil, nil, dictionary, false
	}
	for i, item := range jp.items {
		if item.on != nil || item.nullable || item.natural || len(item.using) != 0 || item.lateral != nil || len(item.scopeRels) != 0 {
			return nil, nil, dictionary, false
		}
		for _, earlier := range jp.items[:i] {
			if strings.HasPrefix(item.prefix, earlier.prefix) || strings.HasPrefix(earlier.prefix, item.prefix) {
				return nil, nil, dictionary, false
			}
		}
	}
	fact, date, customer := jp.items[0], jp.items[1], jp.items[2]
	customerView := customer.view()
	for i, item := range plan.items {
		col, ok := arrowFixedColumn(plan.meta, item.expr)
		group, groupOK := arrowFixedColumn(plan.meta, sel.GroupBy[i])
		if !ok || !groupOK || col.Name != group.Name || item.typ != col.Type {
			return nil, nil, dictionary, false
		}
		if i == 2 {
			if col.Type.Kind != KindDate || !strings.HasPrefix(col.Name, date.prefix) {
				return nil, nil, dictionary, false
			}
		} else {
			if col.Type.Kind != KindString || col.Type.Collation != "" || !strings.HasPrefix(col.Name, customer.prefix) {
				return nil, nil, dictionary, false
			}
			dictionary[i+1], ok = customerView.column(col.Name)
			if !ok || dictionary[i+1].MissingThrough != 0 {
				return nil, nil, dictionary, false
			}
		}
	}

	var factKey *ColumnRef
	var factKeyType ColType
	var where []Expr
	for _, term := range conjuncts(sel.Where, nil) {
		refs, movable := jp.itemsOf(term)
		if !movable || containsSubquery(term) {
			return nil, nil, dictionary, false
		}
		if !slices.Contains(refs, 2) {
			where = append(where, term)
			continue
		}
		b, ok := term.(*Binary)
		if !ok || b.Op != "=" || b.nested || factKey != nil || !slices.Equal(refs, []int{0, 2}) {
			return nil, nil, dictionary, false
		}
		left, lok := arrowFixedColumn(plan.meta, b.L)
		right, rok := arrowFixedColumn(plan.meta, b.R)
		if !lok || !rok || left.Type != right.Type || !left.Type.Kind.isInteger() {
			return nil, nil, dictionary, false
		}
		var customerKey string
		if strings.HasPrefix(left.Name, fact.prefix) && strings.HasPrefix(right.Name, customer.prefix) {
			factKey, customerKey = b.L.(*ColumnRef), right.Name
		} else if strings.HasPrefix(right.Name, fact.prefix) && strings.HasPrefix(left.Name, customer.prefix) {
			factKey, customerKey = b.R.(*ColumnRef), left.Name
		} else {
			return nil, nil, dictionary, false
		}
		dictionary[0], ok = customerView.column(customerKey)
		if !ok || dictionary[0].MissingThrough != 0 {
			return nil, nil, dictionary, false
		}
		factKeyType = left.Type
	}
	if factKey == nil || len(where) == 0 {
		return nil, nil, dictionary, false
	}
	if dictionary[1].field() == dictionary[2].field() {
		return nil, nil, dictionary, false
	}
	dateRef := plan.items[2].expr.(*ColumnRef)
	factCopy, dateCopy := *fact, *date
	narrowJoin := &joinPlan{items: []*joinItem{&factCopy, &dateCopy}}
	narrowMeta := *plan.meta
	narrowMeta.join = narrowJoin
	narrowMeta.Columns = slices.DeleteFunc(slices.Clone(plan.meta.Columns), func(col columnMeta) bool {
		return strings.HasPrefix(col.Name, customer.prefix)
	})
	s := *sel
	s.Where, s.GroupBy, s.Joins = andAll(where), []Expr{factKey, dateRef}, sel.Joins[:1]
	s.Items = []SelectItem{{Expr: factKey}, {Expr: dateRef}}
	narrowJoin.planPushdown(ctx, s.Where)
	lower := *plan
	lower.meta, lower.sel = &narrowMeta, &s
	lower.items = []planItem{{name: factKey.Name, expr: factKey, typ: factKeyType}, {name: dateRef.Name, expr: dateRef, typ: plan.items[2].typ}}
	return &lower, customer.base, dictionary, true
}

func (e *executor) readCompactJoinedSetDimension(ctx context.Context, source *tableMeta, cols [3]columnMeta) (*compactJoinedSetDictionary, error) {
	projection := source.SnapshotArrow
	scale, haveKey := projection.columnScale(cols[0].field())
	if !haveKey || scale != 0 || !projection.Strings[cols[1].field()] || !projection.Strings[cols[2].field()] ||
		!e.store.client.(*directRedisClient).segmentFactReduce {
		return nil, nil
	}
	pages, err := projection.allPages(*source.SnapshotRows)
	if err != nil {
		return nil, err
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, nil
	}
	fields := [3]string{cols[0].field(), cols[1].field(), cols[2].field()}
	types := [3]ColType{cols[0].Type, cols[1].Type, cols[2].Type}
	program := arrowSegmentStarPlan{Fields: fields[:], Lookups: []arrowStarLookup{},
		Aggregate: arrowFixedPlan{
			Scales: []*int32{&scale, nil, nil}, Groups: []int{0, 1, 2},
			Filters: []arrowFixedFilter{}, Reductions: []arrowFixedReduction{{Op: "count"}},
		},
	}
	payload, err := json.Marshal(program)
	if err != nil {
		return nil, err
	}
	bound := arrowFixedBinding{groups: cols[:], types: []arrowFixedShape{{kind: KindInt64}}}
	dict := &compactJoinedSetDictionary{source: source, fields: fields, types: types, ids: make(map[int64]int)}
	nameIDs := make(map[string]int)
	keyFor := setKeyEncoder()
	var retainedBytes int
	pin := snapshotOf(ctx).pin
	for start := 0; start < len(pages); start += arrowSegmentStarPages {
		if err := pin.valid(ctx); err != nil {
			return nil, err
		}
		args := []string{arrowSegmentFactReduceCommand, string(payload)}
		inputRows := 0
		for _, page := range pages[start:min(start+arrowSegmentStarPages, len(pages))] {
			args = append(args, arrowSegmentKey(source.prefix(), page))
			inputRows += projection.Pages[page].Rows
		}
		replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, reader io.Reader) error {
			batch, err := readArrowComputePage(reader)
			if err != nil {
				return err
			}
			defer batch.Release()
			part, err := bound.partialColumns(batch, inputRows)
			if err != nil {
				return err
			}
			if batch.NumRows() != int64(inputRows) {
				return errArrowFixedBudget // A repeated dimension key may change the join.
			}
			for row := range inputRows {
				if err := cancelled(ctx); err != nil {
					return err
				}
				if part.keys[0].IsNull(row) || part.counts[0].IsNull(row) || part.counts[0].Value(row) != 1 || !part.values[0].IsNull(row) {
					return errArrowFixedBudget
				}
				key, err := decodeStored(string(part.keys[0].Value(row)), types[0])
				if err != nil {
					return err
				}
				if _, duplicate := dict.ids[key.I]; duplicate {
					return errArrowFixedBudget
				}
				var names [2]Value
				for i := range names {
					group := part.keys[i+1]
					names[i] = nullValue(types[i+1])
					if !group.IsNull(row) {
						if names[i], err = decodeStored(string(group.Value(row)), types[i+1]); err != nil {
							return err
						}
					}
				}
				canonical := keyFor(names[:])
				id, found := nameIDs[canonical]
				if !found {
					retainedBytes += len(canonical) + len(names[0].S) + len(names[1].S)
					if retainedBytes > compactSetDimensionBytes {
						return errArrowFixedBudget
					}
					id = len(dict.names)
					nameIDs[canonical] = id
					dict.names = append(dict.names, names)
				}
				dict.ids[key.I] = id
			}
			return nil
		})
		if err == nil {
			err = replies[0].err
		}
		if err != nil {
			if errors.Is(err, errArrowFixedBudget) || automaticSegmentDenied(ctx, err) ||
				strings.HasPrefix(err.Error(), "ERR unknown command") ||
				err.Error() == "ERR invalid Arrow segment star plan" ||
				err.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" ||
				err.Error() == "ERR Arrow segment worker queue is full" {
				return nil, nil
			}
			return nil, arrowHashReadError(ctx, arrowSegmentFactReduceCommand, err)
		}
	}
	if int64(len(dict.ids)) != *source.SnapshotRows {
		return nil, errorf(adbc.StatusInvalidData, "incomplete Arrow joined set dimension")
	}
	return dict, pin.valid(ctx)
}
