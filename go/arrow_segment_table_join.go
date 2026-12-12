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

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const (
	arrowTableJoinPlanCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN"
	arrowTableJoinCommand     = "ARROW.SEGMENT.TABLEJOIN"
	arrowTableJoinBuildRows   = 512 * 1024
	arrowTableJoinBuildPages  = 256
	arrowTableJoinProbePages  = 4
	arrowTableJoinMaxMatches  = 64
)

type arrowTableJoinField struct {
	Build bool   `json:"build"`
	Name  string `json:"name"`
}

type arrowTableJoinProgram struct {
	Fields      []arrowTableJoinField `json:"fields"`
	Keys        [][2]int              `json:"keys"`
	Left        bool                  `json:"left"`
	ProbeBounds bool                  `json:"probe_bounds,omitempty"`
	Aggregate   arrowFixedPlan        `json:"aggregate"`
}

// Bind a bounded two-table equijoin from the original SQL predicates. For a
// LEFT join only ON equalities can determine matches. Every WHERE condition
// retains its position after null extension.
func bindArrowTableJoin(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int) (arrowFixedBinding, arrowTableJoinProgram, bool) {
	var bound arrowFixedBinding
	var program arrowTableJoinProgram
	jp := plan.meta.join
	views := [2]*tableMeta{jp.items[0].view(), jp.items[1].view()}
	side := func(name string) (int, columnMeta, bool) {
		for i, v := range views {
			if col, ok := v.column(name); ok {
				return i, col, true
			}
		}
		return 0, columnMeta{}, false
	}
	key := func(expr Expr) (pair [2]columnMeta, ok bool) {
		b, ok := expr.(*Binary)
		if !ok || b.Op != "=" || b.nested {
			return pair, false
		}
		l, lok := arrowFixedColumn(plan.meta, b.L)
		r, rok := arrowFixedColumn(plan.meta, b.R)
		if !lok || !rok || l.Type != r.Type || !l.Type.Kind.isInteger() {
			return pair, false
		}
		ls, _, lok := side(l.Name)
		rs, _, rok := side(r.Name)
		if !lok || !rok || ls == rs {
			return pair, false
		}
		if ls == build {
			l, r = r, l
		}
		return [2]columnMeta{l, r}, true
	}

	program.Left = jp.items[1].kind == "LEFT"
	var keys [][2]columnMeta
	if on := jp.items[1].on; on != nil {
		for _, expr := range conjuncts(on, nil) {
			pair, ok := key(expr)
			if !ok {
				return bound, program, false
			}
			if !slices.Contains(keys, pair) {
				keys = append(keys, pair)
			}
		}
	}
	var filters []Expr
	if where := arrowWherePredicate(wp); where != nil {
		for _, expr := range conjuncts(where, nil) {
			if pair, ok := key(expr); ok && !program.Left {
				if !slices.Contains(keys, pair) {
					keys = append(keys, pair)
				}
				continue
			}
			filters = append(filters, expr)
		}
	}
	if len(keys) == 0 || len(keys) > 2 {
		return bound, program, false
	}

	bound, ok := bindArrowFixedPlanMode(plan, wherePlan{residual: andAll(filters)}, aggs, env, true, false, true)
	if !ok {
		return bound, program, false
	}
	for _, col := range bound.groups {
		if col.Type.Fixed || col.Type.Collation != "" {
			return bound, program, false
		}
	}
	for _, pair := range keys {
		program.Keys = append(program.Keys, [2]int{bound.slot(pair[0]), bound.slot(pair[1])})
	}
	if len(bound.fields) > 32 {
		return bound, program, false
	}
	for i, name := range bound.fields {
		relation, col, found := side(name)
		if !found || col.MissingThrough != 0 || col.Type.Alias != "" || col.Encoding != "" {
			return bound, program, false
		}
		p := views[relation].SnapshotArrow
		field := col.field()
		if scale := bound.spec.Scales[i]; scale != nil {
			got, present := p.columnScale(field)
			if !present || got != *scale {
				return bound, program, false
			}
		} else if !p.Strings[field] {
			return bound, program, false
		}
		program.Fields = append(program.Fields, arrowTableJoinField{Build: relation == build, Name: field})
	}
	program.Aggregate = bound.spec
	return bound, program, true
}

// The prepared plan returns the extrema of the keys that survived all
// build-side WHERE filters. Only the ordered probe key has authoritative
// bounds for every page, including an explicit NULL-only page marker.
func tableJoinProbePages(ack any, pruning bool, projection *arrowSegmentProjection, pages []int) (selected []int, retained bool, err error) {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow segment table join acknowledgement")
	if !pruning {
		if value, ok := ack.(int64); ok && value == 1 {
			return pages, true, nil
		}
		return nil, false, invalid
	}
	bounds, ok := ack.([]any)
	if !ok {
		return nil, false, invalid
	}
	if len(bounds) == 0 {
		return nil, false, nil
	}
	if len(bounds) != 2 {
		return nil, false, invalid
	}
	lo, loOK := bounds[0].(int64)
	hi, hiOK := bounds[1].(int64)
	if !loOK || !hiOK || lo > hi {
		return nil, false, invalid
	}
	selected = slices.DeleteFunc(pages, func(i int) bool {
		page := projection.Pages[i]
		return !page.HasFilter || page.Min > hi || page.Max < lo
	})
	return selected, true, nil
}

func (e *executor) arrowSegmentTableJoin(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if wp.none || wp.keys != nil || len(plan.outerAggs) != 0 || len(aggs) == 0 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN") || !e.managedSegmentStarAvailable(ctx) ||
		!e.store.client.(*directRedisClient).segmentTableJoin {
		return nil, false, nil
	}
	jp := plan.meta.join
	if jp == nil || len(jp.items) != 2 || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil, false, nil
	}
	for _, it := range jp.items {
		m := it.base
		if it.natural || len(it.using) != 0 || it.lateral != nil || len(it.scopeRels) != 0 || it.isolated ||
			!e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
			m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) {
			return nil, false, nil
		}
	}
	build := 1
	switch jp.items[1].kind {
	case "LEFT":
	case "INNER", "CROSS", "":
		if *jp.items[0].base.SnapshotRows < *jp.items[1].base.SnapshotRows {
			build = 0
		}
	default:
		return nil, false, nil
	}
	buildTable, probeTable := jp.items[build].base, jp.items[1-build].base
	if *buildTable.SnapshotRows > arrowTableJoinBuildRows || len(buildTable.SnapshotArrow.Pages) > arrowTableJoinBuildPages {
		return nil, false, nil
	}
	types := plan.meta.types()
	env := e.newEnv(ctx, types, params)
	bound, program, ok := bindArrowTableJoin(plan, wp, aggs, env, build)
	if !ok {
		return nil, false, nil
	}
	buildPages, err := buildTable.SnapshotArrow.allPages(*buildTable.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	probePages, err := probeTable.SnapshotArrow.allPages(*probeTable.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	program.ProbeBounds = !program.Left && len(program.Keys) == 1 &&
		program.Fields[program.Keys[0][0]].Name == probeTable.SnapshotArrow.Filter &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN_PRUNING")
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, false, nil
	}
	payload, err := json.Marshal(program)
	if err != nil {
		return nil, true, err
	}
	if len(payload) > 32*1024 {
		return nil, false, nil
	}

	pin := snapshotOf(ctx).pin
	return e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if err := pin.valid(ctx); err != nil {
			return true, err
		}
		token := snapshotID()
		routeKey := arrowSegmentKey(probeTable.prefix(), probePages[0])
		args := []any{arrowTableJoinPlanCommand, token, string(payload), routeKey}
		buildKeys := make([]string, 0, len(buildPages))
		for _, i := range buildPages {
			key := arrowSegmentKey(buildTable.prefix(), i)
			buildKeys = append(buildKeys, key)
			args = append(args, key)
		}
		ack, err := e.store.redis(ctx).Do(ctx, args...).Result()
		if err != nil {
			return arrowTableJoinError(ctx, arrowTableJoinPlanCommand, err)
		}
		unpruned := len(probePages)
		probePages, retained, err := tableJoinProbePages(ack, program.ProbeBounds, probeTable.SnapshotArrow, probePages)
		if err != nil {
			return true, err
		}
		e.diagnostics.setPhase("managed_arrow_segment_table_join")
		if retained && len(probePages) == 0 {
			args := []any{arrowTableJoinCommand, token, "1", "0", routeKey}
			for _, key := range buildKeys {
				args = append(args, key)
			}
			n, err := e.store.redis(ctx).Do(ctx, args...).Int64()
			if err != nil {
				return arrowTableJoinError(ctx, arrowTableJoinCommand, err)
			}
			if n != 1 {
				return true, errorf(adbc.StatusInvalidData, "invalid Arrow segment table join final acknowledgement")
			}
		}
		for start := 0; start < len(probePages); start += arrowTableJoinProbePages {
			end := min(start+arrowTableJoinProbePages, len(probePages))
			last := "0"
			if end == len(probePages) {
				last = "1"
			}
			args := []string{arrowTableJoinCommand, token, last, strconv.Itoa(end - start)}
			inputs := 0
			for _, i := range probePages[start:end] {
				args = append(args, arrowSegmentKey(probeTable.prefix(), i))
				inputs += probeTable.SnapshotArrow.Pages[i].Rows
			}
			args = append(args, buildKeys...)
			replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, r io.Reader) error {
				batch, err := readArrowComputePage(r)
				if err != nil {
					return err
				}
				defer batch.Release()
				return consume(batch, inputs*arrowTableJoinMaxMatches)
			})
			if err == nil {
				err = replies[0].err
			}
			if err != nil {
				return arrowTableJoinError(ctx, arrowTableJoinCommand, err)
			}
		}
		if err := pin.valid(ctx); err != nil {
			return true, err
		}
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedTableJoinPlans.Add(1)
			m.managedTableJoinBuildPages.Add(int64(len(buildPages)))
			m.managedTableJoinProbePages.Add(int64(len(probePages)))
			m.managedTableJoinPrunedPages.Add(int64(unpruned - len(probePages)))
		}
		return true, nil
	})
}

func arrowTableJoinError(ctx context.Context, command string, err error) (bool, error) {
	if errors.Is(err, errArrowFixedBudget) {
		return true, err
	}
	if automaticSegmentDenied(ctx, err) {
		return false, nil
	}
	switch err.Error() {
	case "ERR Arrow segment table join unavailable", "ERR Arrow HASH aggregate value exceeds fixed-point budget", "ERR Arrow segment worker queue is full":
		return false, nil
	}
	return true, arrowHashReadError(ctx, command, err)
}
