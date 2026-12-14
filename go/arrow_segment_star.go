// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const (
	arrowSegmentFactReduceCommand = "ARROW.SEGMENT.FACTREDUCE"
	arrowSegmentStarPages         = 4
	arrowSegmentFactPlanBytes     = 8 * 1024
)

type arrowSegmentStarPlan struct {
	Fields        []string              `json:"fields"`
	Lookups       []arrowStarLookup     `json:"lookups"`
	Aggregate     arrowFixedPlan        `json:"aggregate"`
	DateReduction *segmentDateReduction `json:"date_reduction,omitempty"`
	Comparisons   []arrowStarComparison `json:"comparisons,omitempty"`
}

type arrowStarComparison struct {
	Left          int    `json:"left"`
	Right         int    `json:"right"`
	Op            string `json:"op"`
	LeftDateDays  int64  `json:"left_date_days,omitempty"`
	RightDateDays int64  `json:"right_date_days,omitempty"`
}

func segmentStarComparison(x Expr, types map[string]ColType) (left, right *ColumnRef, cmp arrowStarComparison, ok bool) {
	condition, ok := x.(*Binary)
	if !ok || condition.nested {
		return nil, nil, cmp, false
	}
	operand := func(expr Expr) (*ColumnRef, int64, bool) {
		if angle, ok := expr.(*Binary); ok {
			return snowflakeDateOperand(angle, types)
		}
		col, ok := arrowComputeColumn(expr)
		return col, 0, ok
	}
	left, cmp.LeftDateDays, ok = operand(condition.L)
	if !ok {
		return nil, nil, cmp, false
	}
	right, cmp.RightDateDays, ok = operand(condition.R)
	if !ok {
		return nil, nil, cmp, false
	}
	cmp.Op, ok = arrowComputeOperator(condition.Op)
	lt, rt := types[left.Name], types[right.Name]
	if !ok || !arrowFixedComparable(lt) || !arrowFixedComparable(rt) || lt.Scale != rt.Scale ||
		(lt.Kind == KindDate) != (rt.Kind == KindDate) {
		return nil, nil, cmp, false
	}
	return left, right, cmp, true
}

// The module must be able to supply all of the fact columns used by
// the prepared join before spending time reading its dimensions.
func segmentStarCanReadFact(fact *tableMeta, need map[string]bool) bool {
	p := fact.SnapshotArrow
	if p == nil {
		return false
	}
	for name := range need {
		if col, ok := fact.column(name); ok {
			if _, projected := p.columnScale(col.field()); !projected || col.MissingThrough != 0 {
				return false
			}
		}
	}
	return true
}

func supportsSegmentStarComparisons(expr Expr, types map[string]ColType) bool {
	if expr == nil {
		return true
	}
	for _, x := range conjuncts(expr, nil) {
		if _, _, _, ok := segmentStarComparison(x, types); !ok {
			return false
		}
	}
	return true
}

func bindSegmentStarComparisons(expr Expr, binding *arrowFixedBinding, meta *tableMeta,
	types map[string]ColType) ([]arrowStarComparison, bool) {
	if expr == nil {
		return nil, true
	}
	terms := conjuncts(expr, nil)
	if len(terms) > 16 {
		return nil, false
	}
	comparisons := make([]arrowStarComparison, 0, len(terms))
	for _, term := range terms {
		left, right, cmp, ok := segmentStarComparison(term, types)
		if !ok {
			return nil, false
		}
		lc, lok := arrowFixedColumn(meta, left)
		rc, rok := arrowFixedColumn(meta, right)
		if !lok || !rok {
			return nil, false
		}
		// Join meta columns refer to qualified names. Preserve that identity
		// until binding.columns is translated to physical projection names.
		lc.Field, rc.Field = lc.Name, rc.Name
		cmp.Left, cmp.Right = binding.slot(lc), binding.slot(rc)
		comparisons = append(comparisons, cmp)
	}
	return comparisons, true
}

func (e *executor) managedSegmentStarAvailable(ctx context.Context) bool {
	if !managedSegmentReadsAllowed(ctx) || ctx.Value(arrowHashScanKey{}) == nil ||
		e.store == nil || e.store.flexEnabled() || e.gpu != nil {
		return false
	}
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.segmentStar
}

func (e *executor) advancedSegmentStarAvailable() bool {
	if e.store == nil {
		return false
	}
	direct, ok := e.store.client.(*directRedisClient)
	return ok && direct.segmentJoin
}

// Positive IN on either side of an inner integer equality selects the same
// prepared lookup keys. NULL keys and unknown membership cannot pass WHERE.
func segmentStarMembership(sq *Subquery, types map[string]ColType) bool {
	ref, ok := sq.X.(*ColumnRef)
	return ok && ref.Outer == 0 && ref.whole == nil && types[ref.Name].Kind.isInteger() &&
		sq.Kind == SubqueryIn && !sq.Not && !sq.correlated && sq.plan != nil && len(sq.plan.items) == 1 &&
		sq.plan.items[0].typ.Kind.isInteger()
}

func segmentStarConstant(x Expr, env *evalEnv) Expr {
	ref, op, other, ok := comparison(x)
	if !ok || !isConstantTree(other) {
		return x
	}
	if _, literal := other.(*Literal); literal {
		return x
	}
	if v, err := env.eval(other); err == nil {
		return &Binary{Op: op, L: ref, R: &Literal{V: v}}
	}
	return x
}

func (e *executor) filterSegmentStarLookup(ctx context.Context, memberships []*Subquery, used []bool,
	env *evalEnv, factKey, dimKey string, keys map[int64][]*string) error {
	for i, sq := range memberships {
		ref := sq.X.(*ColumnRef)
		if ref.Name != factKey && ref.Name != dimKey {
			continue
		}
		rows, err := e.subqueryRows(ctx, sq, env)
		if err != nil {
			return err
		}
		// The subquery is typed as one integer column. Use the normal IN
		// set so duplicates and NULLs have the same meaning as the evaluator.
		set := e.cachedInSet(sq, rows)
		for key := range keys {
			if found, _ := set.contains(intValue(ColType{Kind: KindInt64}, key)); !found {
				delete(keys, key)
			}
		}
		used[i] = true
	}
	return nil
}

func (e *executor) managedSegmentStar(ctx context.Context, fact *tableMeta, bound arrowFixedBinding,
	lookups []arrowStarLookup, comparisons []arrowStarComparison, aggs []*Func, types map[string]ColType, env *evalEnv, fanout int, phase ...q77PhaseObserver) ([]aggGroup, bool, error) {
	if !e.scalarCohortSource(ctx, fact) || fact.SnapshotOverlay || len(fact.SnapshotSegments) != 0 {
		return nil, false, nil
	}
	p := fact.SnapshotArrow
	if p == nil || p.Data != snapshotDataID(fact.prefix()) {
		return nil, false, nil
	}
	factOnly := !bound.star && len(lookups) == 0
	var observer q77PhaseObserver
	if !factOnly && len(phase) == 1 {
		observer = phase[0]
	}
	expanded := factOnly || len(comparisons) != 0 || slices.ContainsFunc(lookups, func(lookup arrowStarLookup) bool { return lookup.Matches != nil })
	for _, lookup := range lookups {
		if lookup.Matches == nil && len(lookup.Rows) == 0 {
			if len(bound.groups) == 0 {
				return nil, false, nil
			}
			return nil, true, snapshotOf(ctx).pin.valid(ctx)
		}
	}
	cache, _ := ctx.Value(segmentFusionKey{}).(*segmentFusionCache)
	mode, _ := ctx.Value(segmentFusionModeKey{}).(segmentFusionMode)
	var dateKey segmentDateKey
	var dateReduction *segmentDateReduction
	snapshot := snapshotOf(ctx)
	if !expanded && cache != nil && mode != 0 && e.store.client.(*directRedisClient).segmentFused {
		if date := segmentFusionDateLookup(p, bound, lookups); date >= 0 {
			dateKey = newSegmentDateKey(fact.prefix(), lookups[date].Rows)
			if mode == segmentFusionSet && len(lookups) == 2 && cache.pending.Load() > 0 {
				dateReduction = bindSegmentDateReduction(p, &bound, date)
			} else if mode == segmentFusionAverage && segmentDateAverageMatches(p, bound, lookups) {
				if state := cache.load(dateKey); state != nil {
					if err := snapshot.pin.valid(ctx); err != nil {
						return nil, true, err
					}
					t, err := inferType(aggs[0], types, nil)
					if err != nil {
						return nil, true, invalidArg(err)
					}
					sum := nullValue(t)
					if state.count != 0 {
						sum = decimalValue(&state.sum, t.Precision, p.PriceScale)
					}
					if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
						m.managedCTEFusedHits.Add(1)
					}
					return []aggGroup{{rep: map[string]Value{}, results: map[*Func]Value{aggs[0]: sum, aggs[1]: intValue(typeInt64, state.count)}}}, true, nil
				}
			}
		}
	}
	lo, hi, bounded, ok := managedSegmentStarBounds(p, bound, lookups)
	if factOnly && ok {
		lo, hi, bounded = managedSegmentFixedBounds(p, bound)
	}
	if !ok || !bounded && !e.advancedSegmentStarAvailable() {
		return nil, false, nil
	}
	var pages []int
	var err error
	if factOnly && bounded && lo > hi {
		pages, err = p.selectPages(*fact.SnapshotRows, func(arrowSegmentBounds) bool { return false })
	} else if bounded {
		pages, err = p.overlappingPages(*fact.SnapshotRows, lo, hi)
	} else {
		pages, err = p.allPages(*fact.SnapshotRows)
	}
	if err != nil {
		return nil, true, err
	}
	unpruned := len(pages)
	pages = pruneSegmentJoinPages(p, bound.fields, lookups, pages, dateReduction)
	state := &segmentDateState{}
	groups, handled, err := e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if len(pages) == 0 {
			return true, snapshot.pin.valid(ctx)
		}
		wire := e.store.arrowHashConnection(ctx, nil)
		if wire == nil {
			return false, nil
		}
		payload, err := json.Marshal(arrowSegmentStarPlan{
			Fields: bound.fields, Lookups: lookups, Aggregate: bound.spec, DateReduction: dateReduction,
			Comparisons: comparisons,
		})
		if err != nil || len(payload) > 256*1024 {
			return false, nil
		}
		request := func(args []string, pages []int) error {
			inputs := 0
			for _, i := range pages {
				args = append(args, arrowSegmentKey(fact.prefix(), i))
				inputs += p.Pages[i].Rows
			}
			replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, r io.Reader) error {
				batch, err := readArrowComputePage(r)
				if err != nil {
					return err
				}
				defer batch.Release()
				if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
					if !factOnly {
						m.managedStarReturnedGroups.Add(batch.NumRows())
					}
					if workers, ok := batch.Schema().Metadata().GetValue("redis.arrow.segment_workers"); ok && workers == "2" {
						m.managedSegmentParallelBatches.Add(1)
					}
				}
				if dateReduction != nil {
					if err := state.add(batch.Schema().Metadata(), inputs); err != nil {
						return err
					}
				}
				return consume(batch, inputs*fanout)
			})
			if err != nil {
				return err
			}
			return replies[0].err
		}
		requestError := func(command string, err error) (bool, error) {
			if errors.Is(err, errArrowFixedBudget) {
				return true, err
			}
			if automaticSegmentDenied(ctx, err) {
				return false, nil
			}
			switch err.Error() {
			case "ERR Arrow segment star plan unavailable", "ERR Arrow HASH aggregate value exceeds fixed-point budget", "ERR Arrow segment worker queue is full":
				return false, nil
			}
			return true, arrowHashReadError(ctx, command, err)
		}
		if factOnly {
			e.diagnostics.setPhase("managed_arrow_segment_fixed_aggregate")
		} else {
			e.diagnostics.setPhase("managed_arrow_segment_star_aggregate")
		}
		direct := e.store.client.(*directRedisClient)
		if factOnly && direct.segmentFactReduce && len(pages) <= arrowSegmentStarPages &&
			len(payload) <= arrowSegmentFactPlanBytes && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_FACTREDUCE") {
			command := arrowSegmentFactReduceCommand
			err := request([]string{command, string(payload)}, pages)
			if err == nil {
				if err := snapshot.pin.valid(ctx); err != nil {
					return true, err
				}
				if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
					m.managedSegmentPages.Add(int64(len(pages)))
					m.managedSegmentFactReductions.Add(1)
				}
				return true, nil
			}
			// A missing command or grant can occur during a rolling upgrade.
			// Both are complete server replies, before any partial was merged.
			if _, server := err.(arrowSearchServerError); !server ||
				!strings.HasPrefix(err.Error(), "ERR unknown command") && !strings.HasPrefix(err.Error(), "NOPERM ") {
				if err.Error() == "ERR invalid Arrow segment star plan" {
					return false, nil
				}
				return requestError(command, err)
			}
		}
		token := snapshotID()
		first := arrowSegmentKey(fact.prefix(), pages[0])
		command := "ARROW.SEGMENT.STAR.PLAN"
		if expanded {
			command = "ARROW.SEGMENT.STAR.JOINPLAN"
		} else if dateReduction != nil {
			command = "ARROW.SEGMENT.STAR.FUSEDPLAN"
		}
		buildStart := observer.start()
		n, err := e.store.redis(ctx).Do(ctx, command, first, token, payload).Int64()
		var buildNanos int64
		if !buildStart.IsZero() {
			buildNanos = time.Since(buildStart).Nanoseconds()
		}
		if err != nil {
			if err.Error() == "ERR Arrow segment star plan unavailable" ||
				factOnly && err.Error() == "ERR invalid Arrow segment star plan" || automaticSegmentDenied(ctx, err) {
				return false, nil
			}
			return true, arrowHashReadError(ctx, command, err)
		}
		if n != 1 {
			return true, errorf(adbc.StatusInvalidData, "invalid Arrow segment plan acknowledgement")
		}
		probeStart := observer.start()
		for start := 0; start < len(pages); start += arrowSegmentStarPages {
			end := min(start+arrowSegmentStarPages, len(pages))
			last := "0"
			if end == len(pages) {
				last = "1"
			}
			const command = "ARROW.SEGMENT.STAR"
			if err := request([]string{command, token, last}, pages[start:end]); err != nil {
				return requestError(command, err)
			}
		}
		if err := snapshot.pin.valid(ctx); err != nil {
			return true, err
		}
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			if factOnly {
				m.managedSegmentPages.Add(int64(len(pages)))
			} else {
				m.managedStarPlans.Add(1)
				if expanded {
					m.managedStarJoinPlans.Add(1)
				}
				m.managedStarPages.Add(int64(len(pages)))
			}
		}
		if observer.diagnostics != nil {
			observer.emit("q77_star", map[string]any{
				"build_ns": buildNanos, "probe_and_merge_ns": time.Since(probeStart).Nanoseconds(),
				"probe_pages": len(pages),
			})
		}
		return true, nil
	})
	if handled && err == nil {
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedSegmentSkipped.Add(int64(len(p.Pages) - len(pages)))
			m.managedStarJoinPrunedPages.Add(int64(unpruned - len(pages)))
		}
	}
	if handled && err == nil && dateReduction != nil {
		cache.save(dateKey, state)
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedCTEFusedBuilds.Add(1)
		}
	}
	return groups, handled, err
}

func managedSegmentStarBounds(p *arrowSegmentProjection, bound arrowFixedBinding, lookups []arrowStarLookup) (lo, hi int64, bounded, valid bool) {
	lo, hi = math.MinInt64, math.MaxInt64
	synthetic := make([]bool, len(bound.fields))
	for _, lookup := range lookups {
		for _, slot := range lookup.Outputs {
			synthetic[slot] = true
		}
		if lookup.Left {
			continue
		}
		if lookup.Matches == nil {
			if bound.fields[lookup.Key] != p.Filter || len(lookup.Rows) == 0 {
				continue
			}
			a, b := int64(math.MaxInt64), int64(math.MinInt64)
			for key := range lookup.Rows {
				a, b = min(a, key), max(b, key)
			}
			lo, hi = max(lo, a), min(hi, b)
			bounded = true
			continue
		}
		for component, slot := range []*int{&lookup.Key, lookup.SecondKey} {
			if slot == nil || bound.fields[*slot] != p.Filter || len(*lookup.Matches) == 0 {
				continue
			}
			a, b := int64(math.MaxInt64), int64(math.MinInt64)
			for _, entry := range *lookup.Matches {
				key := entry.Key[component]
				a, b = min(a, key), max(b, key)
			}
			lo, hi = max(lo, a), min(hi, b)
			bounded = true
		}
	}
	for _, slot := range bound.spec.Groups {
		if len(lookups) != 0 && !synthetic[slot] {
			return 0, 0, false, false
		}
	}
	for i, name := range bound.fields {
		if synthetic[i] {
			continue
		}
		scale := bound.spec.Scales[i]
		if scale == nil && len(lookups) == 0 && p.Strings[name] {
			continue
		}
		if projected, ok := p.columnScale(name); !ok || scale == nil || projected != *scale {
			return 0, 0, false, false
		}
	}
	return lo, hi, bounded, true
}

// Fact-only fixed-point SQL and its complete WHERE use the same binder as
// the HASH module lane. Projection eligibility includes every referenced field.
func bindManagedSegmentFixed(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv) (arrowFixedBinding, bool) {
	if plan.meta.join != nil || plan.meta.SnapshotArrow == nil {
		return arrowFixedBinding{}, false
	}
	b, ok := bindArrowFixedPlan(plan, wp, aggs, env, false, len(plan.sel.GroupBy) != 0)
	if !ok || len(b.fields) == 0 {
		return b, false
	}
	_, _, _, ok = managedSegmentStarBounds(plan.meta.SnapshotArrow, b, nil)
	return b, ok
}

// Bound only the sorted leading field. Every original SQL comparison,
// including discount and quantity, still executes against each retained row.
func managedSegmentFixedBounds(p *arrowSegmentProjection, bound arrowFixedBinding) (lo, hi int64, bounded bool) {
	return arrowFixedFilterBounds(bound.spec.Filters, func(slot int) bool { return bound.fields[slot] == p.Filter })
}

func arrowFixedFilterBounds(filters []arrowFixedFilter, matchesField func(int) bool) (lo, hi int64, bounded bool) {
	lo, hi = math.MinInt64, math.MaxInt64
	for _, filter := range filters {
		if !matchesField(filter.Field) {
			continue
		}
		if filter.Op == "is_not_null" {
			bounded = true
			continue
		}
		value, err := strconv.ParseInt(filter.Value, 10, 64)
		if err != nil {
			continue
		}
		switch filter.Op {
		case "eq":
			lo, hi = max(lo, value), min(hi, value)
		case "ge":
			lo = max(lo, value)
		case "gt":
			if value == math.MaxInt64 {
				return 1, 0, true
			}
			lo = max(lo, value+1)
		case "le":
			hi = min(hi, value)
		case "lt":
			if value == math.MinInt64 {
				return 1, 0, true
			}
			hi = min(hi, value-1)
		default:
			continue
		}
		bounded = true
	}
	return
}
