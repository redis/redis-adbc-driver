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
)

const (
	arrowTableJoinPlanCommand        = "ARROW.SEGMENT.TABLEJOIN.PLAN"
	arrowTableJoinExecutionCommand   = "ARROW.SEGMENT.TABLEJOIN.PLAN.V2"
	arrowTableJoinExpandedCommand    = "ARROW.SEGMENT.TABLEJOIN.PLAN.V3"
	arrowTableJoinProjectionCommand  = "ARROW.SEGMENT.TABLEJOIN.PLAN.V4"
	arrowTableJoinExpressionCommand  = "ARROW.SEGMENT.TABLEJOIN.PLAN.V5"
	arrowTableJoinConditionalCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V6"
	arrowTableJoinTextAnyCommand     = "ARROW.SEGMENT.TABLEJOIN.PLAN.V7"
	arrowTableJoinIntegerSetCommand  = "ARROW.SEGMENT.TABLEJOIN.PLAN.V9"
	arrowTableJoinMixedWhereCommand  = "ARROW.SEGMENT.TABLEJOIN.PLAN.V13"
	arrowTableJoinIntegerORCommand   = "ARROW.SEGMENT.TABLEJOIN.PLAN.V12"
	arrowTableJoinIntRangeCommand    = "ARROW.SEGMENT.TABLEJOIN.PLAN.V11"
	arrowTableJoinDateSetCommand     = "ARROW.SEGMENT.TABLEJOIN.PLAN.V10"
	arrowTableJoinAntiPlanCommand    = "ARROW.SEGMENT.TABLEJOIN.PLAN.V8"
	arrowTableJoinCommand            = "ARROW.SEGMENT.TABLEJOIN"
	arrowTableJoinMaxRelations       = 5
	arrowTableJoinV3MaxRelations     = 6
	arrowTableJoinBuildRows          = 512 * 1024
	arrowTableJoinBuildPages         = 256
	arrowTableJoinProbePages         = 4
	arrowTableJoinProbePipeline      = 2
	arrowTableJoinProbeDeepPipeline  = 4
	arrowTableJoinMaxMatches         = 64
	arrowWindowJoinMaxGroups         = 64 * 1024
	arrowWindowJoinMaxAccumulators   = 128 * 1024
)

const arrowTableJoinMixedWherePrefixCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V14"

const arrowTableJoinProbePipelineOption = "REDIS_ARROW_SEGMENT_TABLE_JOIN_PIPELINE"
const arrowTableJoinProbeDeepPipelineOption = "REDIS_ARROW_SEGMENT_TABLE_JOIN_DEEP_PIPELINE"

type arrowTableJoinField struct {
	Build    bool               `json:"build,omitempty"`
	Relation int                `json:"relation,omitempty"`
	Name     string             `json:"name"`
	TextCase *arrowJoinTextCase `json:"text_case,omitempty"`
}

type arrowTableJoinExecution struct {
	IndexedProbe bool `json:"indexed_probe"`
	Memoize      bool `json:"memoize"`
	Parallel     bool `json:"parallel"`
}

type arrowTableJoinProbeBatch struct {
	requests    [arrowTableJoinProbeDeepPipeline]arrowHashRequest
	pages, rows [arrowTableJoinProbeDeepPipeline]int
	size        int
	consumed    int
	ipcBytes    int64
}

func nextArrowTableJoinProbeBatch(table *tableMeta, remaining []int, buildKeys []string, token string, depth int) arrowTableJoinProbeBatch {
	batch := arrowTableJoinProbeBatch{size: 1}
	// Reserve the terminal command. It consumes the prepared handle and
	// must follow the complete replies from all earlier commands.
	if depth == arrowTableJoinProbeDeepPipeline && len(remaining) > depth*arrowTableJoinProbePages {
		batch.size = depth
	} else if depth >= arrowTableJoinProbePipeline && len(remaining) > arrowTableJoinProbePipeline*arrowTableJoinProbePages {
		batch.size = arrowTableJoinProbePipeline
	}
	for i := range batch.size {
		end := min(batch.consumed+arrowTableJoinProbePages, len(remaining))
		last := "0"
		if end == len(remaining) {
			last = "1"
		}
		batch.pages[i] = end - batch.consumed
		args := make([]string, 0, 4+batch.pages[i]+len(buildKeys))
		args = append(args, arrowTableJoinCommand, token, last, strconv.Itoa(batch.pages[i]))
		for _, pageIndex := range remaining[batch.consumed:end] {
			args = append(args, arrowSegmentKey(table.prefix(), pageIndex))
			page := table.SnapshotArrow.Pages[pageIndex]
			batch.rows[i] += page.Rows
			batch.ipcBytes += int64(page.IPCBytes)
		}
		args = append(args, buildKeys...)
		batch.requests[i] = arrowHashRequest{args: args, discardAfterServerError: true, renewReadDeadline: i > 0}
		batch.consumed = end
	}
	return batch
}

type arrowTableJoinProgram struct {
	mixedWherePrefix   bool
	Fields             []arrowTableJoinField        `json:"fields"`
	Keys               [][2]int                     `json:"keys,omitempty"`
	Dimensions         []arrowMultiJoinDimension    `json:"dimensions,omitempty"`
	TextFilters        []arrowMultiJoinTextFilter   `json:"text_filters,omitempty"`
	IntegerSets        []arrowTableJoinIntegerSet   `json:"integer_in,omitempty"`
	DateSets           []arrowTableJoinDateSet      `json:"date_in,omitempty"`
	TextAny            [][]arrowMultiJoinTextFilter `json:"text_any,omitempty"`
	Comparisons        []arrowJoinComparison        `json:"comparisons,omitempty"`
	GroupMembership    *arrowGroupMembershipProgram `json:"group_membership,omitempty"`
	JoinedEqual        []arrowJoinedEqual           `json:"joined_equal,omitempty"`
	GroupYears         []int                        `json:"group_years,omitempty"`
	PreaggregateCounts bool                         `json:"preaggregate_counts,omitempty"`
	SparseProbeKeys    bool                         `json:"sparse_probe_keys,omitempty"`
	Left               bool                         `json:"left"`
	ProbeBounds        bool                         `json:"probe_bounds,omitempty"`
	Aggregate          arrowFixedPlan               `json:"aggregate"`
	Execution          *arrowTableJoinExecution     `json:"execution,omitempty"`
	Witness            *arrowTableJoinWitness       `json:"witness,omitempty"`

	IntegerAny       [][]arrowLocalIntegerPredicate `json:"integer_any,omitempty"`
	WhereArms        [][][]arrowMixedWhereAtom      `json:"where_arms,omitempty"`
	GroupKeyEncoding string                         `json:"group_key_encoding,omitempty"`
	IntegerBitmap    *arrowBuildBitmap              `json:"integer_bitmap,omitempty"`
}

// Each accepted dictionary decision belongs to one predicate leaf on one
// page of that leaf's relation. OR leaves cache decisions just like AND leaves.
// Return the complete build bound and the per-probe-page bound separately.
func (p arrowTableJoinProgram) textDictionaryBounds(legacyBuildPages int) (build, probePerPage int64) {
	add := func(filter arrowMultiJoinTextFilter) {
		if filter.Field < 0 || filter.Field >= len(p.Fields) {
			return
		}
		field := p.Fields[filter.Field]
		relation := field.Relation
		if field.Build {
			relation = 1
		}
		if relation == 0 {
			probePerPage++
		} else if len(p.Dimensions) == 0 && relation == 1 {
			build += int64(legacyBuildPages)
		} else if relation > 0 && relation <= len(p.Dimensions) {
			build += int64(p.Dimensions[relation-1].Pages)
		}
	}
	for _, filter := range p.TextFilters {
		add(filter)
	}
	for _, group := range p.TextAny {
		for _, filter := range group {
			add(filter)
		}
	}
	return build, probePerPage
}

func arrowTextDictionaryReceipt(raw string, maximum, previous int64) (int64, bool) {
	count, err := strconv.ParseInt(raw, 10, 64)
	return count, err == nil && count > 0 && count <= maximum && (previous == 0 || previous == count)
}

// Bind a bounded two-table equijoin from the original SQL predicates. For a
// LEFT join only ON equalities can determine matches. Every WHERE condition
// retains its position after null extension.
func bindArrowTableJoin(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int) (arrowFixedBinding, arrowTableJoinProgram, bool) {
	return bindArrowTableJoinOptions(plan, wp, aggs, env, build, false, false)
}

func bindArrowTableJoinOptions(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int, expressions, conditionalSums bool) (arrowFixedBinding, arrowTableJoinProgram, bool) {
	return bindArrowTableJoinSelectors(plan, wp, aggs, env, build, expressions, conditionalSums, false)
}

func bindArrowTableJoinSelectors(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int, expressions, conditionalSums, integerSets bool) (arrowFixedBinding, arrowTableJoinProgram, bool) {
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
	// Evaluating build-side WHERE predicates before null extension is
	// eligible only for inner joins.
	expressions = expressions && !program.Left
	var filters []Expr
	var textColumns []columnMeta
	var integerColumns []columnMeta
	var comparisons [][2]columnMeta
	if where := arrowWherePredicate(wp); where != nil {
		for _, expr := range conjuncts(where, nil) {
			if pair, ok := key(expr); ok && !program.Left {
				if !slices.Contains(keys, pair) {
					keys = append(keys, pair)
				}
				continue
			}
			if expressions {
				if l, r, op, ok := bindArrowJoinComparison(plan.meta, expr); ok {
					ls, _, lok := side(l.Name)
					rs, _, rok := side(r.Name)
					if !lok || !rok || ls != rs || len(comparisons) == 16 {
						return bound, program, false
					}
					comparisons = append(comparisons, [2]columnMeta{l, r})
					program.Comparisons = append(program.Comparisons, arrowJoinComparison{Op: op})
					continue
				}
				col, predicate, text := bindArrowMultiJoinText(plan.meta, expr, true)
				if integerSets && !text {
					col, predicate, text = bindArrowMultiJoinLike(plan.meta, expr)
				}
				if text {
					if len(textColumns) == 16 {
						return bound, program, false
					}
					textColumns = append(textColumns, col)
					program.TextFilters = append(program.TextFilters, predicate)
					continue
				}
			}
			if integerSets && !program.Left {
				if col, values, ok := bindArrowTableJoinIntegerSet(plan.meta, expr); ok {
					if len(integerColumns) == arrowTableJoinIntegerSetLimit {
						return bound, program, false
					}
					integerColumns = append(integerColumns, col)
					program.IntegerSets = append(program.IntegerSets, arrowTableJoinIntegerSet{Values: values})
					continue
				}
			}
			if !program.Left {
				if lo, hi, ok := arrowContiguousIntegerBounds(plan.meta, expr, env); ok {
					filters = append(filters, lo, hi)
					continue
				}
			}
			filters = append(filters, expr)
		}
	}
	if len(keys) == 0 || len(keys) > 2 {
		return bound, program, false
	}

	bound, ok := bindArrowFixedPlanExpressions(plan, wherePlan{residual: andAll(filters)}, aggs, env, true, false, true, integerSets, expressions, conditionalSums)
	if !ok {
		return bound, program, false
	}
	for _, col := range bound.groups {
		if col.Type.Fixed || col.Type.Collation != "" {
			return bound, program, false
		}
	}
	for i, pair := range comparisons {
		program.Comparisons[i].Left, program.Comparisons[i].Right = bound.slot(pair[0]), bound.slot(pair[1])
	}
	for i, col := range textColumns {
		program.TextFilters[i].Field = bound.slot(col)
	}
	for i, col := range integerColumns {
		program.IntegerSets[i].Field = bound.slot(col)
	}
	for _, pair := range keys {
		program.Keys = append(program.Keys, [2]int{bound.slot(pair[0]), bound.slot(pair[1])})
	}
	if len(bound.fields) > 32 {
		return bound, program, false
	}
	for i, name := range bound.fields {
		input, conditional := bound.joinCases[i]
		if conditional {
			name = input.column.Name
		}
		relation, col, found := side(name)
		if !found || col.MissingThrough != 0 || col.Type.Alias != "" || col.Encoding != "" {
			return bound, program, false
		}
		p := views[relation].SnapshotArrow
		field := col.field()
		if conditional {
			if !p.Strings[field] {
				return bound, program, false
			}
			program.Fields = append(program.Fields, arrowTableJoinField{Build: relation == build, Name: field, TextCase: &input.spec})
			continue
		}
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

// The prepared plan returns bounds after build-side WHERE filters. Its
// optional exact keys may be narrower after build-to-build semi-join
// pruning. The ordered probe key also has a NULL-only page marker.
func tableJoinProbePages(ack any, pruning bool, projection *arrowSegmentProjection, pages []int) (selected []int, retained bool, err error) {
	return tableJoinProbeFieldPages(ack, pruning, projection, projection.Filter, pages)
}

func tableJoinProbeFieldPages(ack any, pruning bool, projection *arrowSegmentProjection, field string, pages []int) (selected []int, retained bool, err error) {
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
	if len(bounds) != 2 && len(bounds) != 3 {
		return nil, false, invalid
	}
	lo, loOK := bounds[0].(int64)
	hi, hiOK := bounds[1].(int64)
	if !loOK || !hiOK || lo > hi {
		return nil, false, invalid
	}
	var exact []int64
	if len(bounds) == 3 {
		values, ok := bounds[2].([]any)
		if !ok || len(values) > 1024 {
			return nil, false, invalid
		}
		if len(values) == 0 {
			// Unlike an empty top-level reply, this acknowledgement
			// has a retained plan that needs its final request.
			return nil, true, nil
		}
		for _, value := range values {
			key, ok := value.(int64)
			if !ok || key < lo || key > hi || (len(exact) != 0 && key <= exact[len(exact)-1]) {
				return nil, false, invalid
			}
			exact = append(exact, key)
		}
	}
	selected = slices.DeleteFunc(pages, func(i int) bool {
		page := projection.Pages[i]
		lower, upper := page.Min, page.Max
		if field == projection.Filter {
			if !page.HasFilter {
				return true
			}
		} else {
			bounds, known := page.IntegerBounds[field]
			if !known {
				return false
			}
			lower, upper = bounds.Min, bounds.Max
		}
		if lower > hi || upper < lo {
			return true
		}
		if len(exact) != 0 {
			at, _ := slices.BinarySearch(exact, lower)
			return at == len(exact) || exact[at] > upper
		}
		return false
	})
	return selected, true, nil
}

// An INNER build page outside a verified field range cannot contribute a
// match. Keep every module predicate on the remaining pages. A LEFT build
// still needs all pages for match discovery before SQL null-extension.
func tableJoinBuildPages(program arrowTableJoinProgram, dim int, projection *arrowSegmentProjection, pages []int) []int {
	multi := len(program.Dimensions) != 0
	if len(pages) < 2 || multi && program.Dimensions[dim].Left || !multi && program.Left {
		return pages
	}
	lo, hi, bounded := arrowFixedFilterBounds(program.Aggregate.Filters, func(slot int) bool {
		field := program.Fields[slot]
		return field.Name == projection.Filter &&
			(multi && field.Relation == dim+1 || !multi && field.Build)
	})
	first := pages[0]
	if bounded {
		pages = slices.DeleteFunc(pages, func(i int) bool {
			page := projection.Pages[i]
			return !page.HasFilter || lo > hi || page.Min > hi || page.Max < lo
		})
	}
	pages = tableJoinRelationPredicatePages(program, projection, pages, func(field arrowTableJoinField) bool {
		return field.Name != projection.Filter && (multi && field.Relation == dim+1 || !multi && field.Build)
	})
	// The plan command requires at least one key per build relation. One
	// disjoint page still lets the ordinary module filter prove emptiness.
	if len(pages) == 0 {
		pages = append(pages, first)
	}
	return pages
}

// Probe predicates can independently rule out a page even when its join key
// overlaps the build keys. Secondary page bounds may be missing, so use only
// positively known metadata for those fields.
func tableJoinPredicatePages(program arrowTableJoinProgram, projection *arrowSegmentProjection, pages []int) []int {
	return tableJoinRelationPredicatePages(program, projection, pages, func(field arrowTableJoinField) bool {
		return !field.Build && field.Relation == 0
	})
}

func tableJoinRelationPredicatePages(program arrowTableJoinProgram, projection *arrowSegmentProjection, pages []int,
	onRelation func(arrowTableJoinField) bool,
) []int {
	type fieldRange struct {
		name   string
		lo, hi int64
	}
	var ranges []fieldRange
	for slot, field := range program.Fields {
		if !onRelation(field) || field.TextCase != nil || slot >= len(program.Aggregate.Scales) || program.Aggregate.Scales[slot] == nil ||
			*program.Aggregate.Scales[slot] != 0 {
			continue
		}
		lo, hi, ok := arrowFixedFilterBounds(program.Aggregate.Filters, func(i int) bool { return i == slot })
		if ok {
			ranges = append(ranges, fieldRange{field.Name, lo, hi})
		}
	}
	var dates []arrowTableJoinDateSet
	for _, selector := range program.DateSets {
		if onRelation(program.Fields[selector.Field]) {
			dates = append(dates, selector)
		}
	}
	if len(ranges) == 0 && len(dates) == 0 {
		return pages
	}
	return slices.DeleteFunc(pages, func(i int) bool {
		page := projection.Pages[i]
		for _, predicate := range ranges {
			bounds, known := page.IntegerBounds[predicate.name]
			if predicate.name == projection.Filter {
				if !page.HasFilter {
					return true
				}
				bounds, known = arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}, true
			}
			if predicate.lo > predicate.hi || known && (bounds.Max < predicate.lo || bounds.Min > predicate.hi) {
				return true
			}
		}
		for _, selector := range dates {
			name := program.Fields[selector.Field].Name
			bounds, known := page.IntegerBounds[name]
			if name == projection.Filter {
				if !page.HasFilter {
					return true
				}
				bounds, known = arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}, true
			}
			if known && !slices.ContainsFunc(selector.Values, func(day int32) bool {
				return bounds.Min <= int64(day) && int64(day) <= bounds.Max
			}) {
				return true
			}
		}
		return false
	})
}

func tableJoinBuildRows(table *tableMeta, program arrowTableJoinProgram) int64 {
	projection := table.SnapshotArrow
	pages, err := projection.allPages(*table.SnapshotRows)
	if err != nil {
		return *table.SnapshotRows
	}
	var rows int64
	for _, i := range tableJoinBuildPages(program, 0, projection, pages) {
		rows += int64(projection.Pages[i].Rows)
	}
	return rows
}

// Compare immutable page bounds for both INNER build orientations. Raw table
// size can favor a larger hash table when the other relation has a selective
// predicate. LEFT joins keep their required direction, and all module limits
// still apply before a candidate can become the build relation.
func bindArrowTableJoinBuild(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int, expressions, conditionalSums, prunePages bool) (arrowFixedBinding, arrowTableJoinProgram, int, bool) {
	return bindArrowTableJoinBuildSelectors(plan, wp, aggs, env, build, expressions, conditionalSums, prunePages, false)
}

func bindArrowTableJoinBuildSelectors(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, build int, expressions, conditionalSums, prunePages, integerSets bool) (arrowFixedBinding, arrowTableJoinProgram, int, bool) {
	jp := plan.meta.join
	m := jp.items[build].base
	if *m.SnapshotRows > arrowTableJoinBuildRows || len(m.SnapshotArrow.Pages) > arrowTableJoinBuildPages {
		return arrowFixedBinding{}, arrowTableJoinProgram{}, build, false
	}
	bound, program, ok := bindArrowTableJoinSelectors(plan, wp, aggs, env, build, expressions, conditionalSums, integerSets)
	other := jp.items[1-build].base
	if ok && prunePages && !program.Left &&
		*other.SnapshotRows <= arrowTableJoinBuildRows && len(other.SnapshotArrow.Pages) <= arrowTableJoinBuildPages {
		otherBound, otherProgram, otherOK := bindArrowTableJoinSelectors(plan, wp, aggs, env, 1-build, expressions, conditionalSums, integerSets)
		if otherOK && tableJoinBuildRows(other, otherProgram) < tableJoinBuildRows(m, program) {
			bound, program, build = otherBound, otherProgram, 1-build
		}
	}
	return bound, program, build, ok
}

func (e *executor) arrowSegmentTableJoin(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	return e.arrowSegmentTableJoinGroups(ctx, plan, wp, aggs, params, nil, nil, nil, nil)
}

func (e *executor) arrowSegmentTableJoinGroups(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value, grouping []arrowJoinProjectionGroup, windowRows *[][]Value, compact *arrowWitnessCountGroups, native *arrowNativeWitnessPair) ([]aggGroup, bool, error) {
	if wp.none || wp.keys != nil || len(plan.outerAggs) != 0 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN") || !e.managedSegmentStarAvailable(ctx) ||
		!e.store.client.(*directRedisClient).segmentTableJoin {
		return nil, false, nil
	}
	jp := plan.meta.join
	if jp == nil || len(jp.items) < 2 || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil, false, nil
	}
	keysOnly := len(aggs) == 0
	if keysOnly {
		if len(jp.items) != 2 || len(plan.sel.GroupBy) == 0 || len(plan.sel.GroupBy) > 2 || len(grouping) != 0 ||
			!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_GROUP_KEYS") {
			return nil, false, nil
		}
		// The wire format requires a reduction. COUNT(*) tracks group
		// presence while the SQL query consumes only the group keys.
		aggs = []*Func{{Name: "COUNT", Star: true}}
	}
	direct := e.store.client.(*directRedisClient)
	relations := len(jp.items)
	expanded := relations > arrowTableJoinMaxRelations
	if relations > arrowTableJoinV3MaxRelations || expanded && !direct.segmentJoinExpanded {
		return nil, false, nil
	}
	multi := relations > 2
	if multi && (!direct.segmentMultiJoin || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_MULTI_JOIN")) {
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
	types := plan.meta.types()
	env := e.newEnv(ctx, types, params)
	var bound arrowFixedBinding
	var program arrowTableJoinProgram
	var choice arrowMultiJoinChoice
	var ok bool
	prunePages := arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN_PRUNING")
	prepare := arrowTableJoinPlanCommand
	bitmap := joinedExistsBuildBitmapFor(ctx, plan)
	if multi {
		var order []int
		if bitmap != nil {
			order = bitmap.order[:]
		}
		bound, program, choice, ok = bindArrowMultiJoinWithOrder(plan, wp, aggs, env, direct.segmentJoinExecution, direct.segmentJoinProjection,
			direct.segmentJoinTextAny && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_TEXT_ANY"),
			direct.segmentJoinExpressions && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_EXPRESSIONS"),
			direct.segmentJoinAnti && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_ANTI"),
			direct.segmentJoinLocalIntegerOR && arrowProfileOptimization(ctx, "REDIS_ARROW_LOCAL_INTEGER_OR"),
			direct.segmentJoinMixedWhere && arrowProfileOptimization(ctx, "REDIS_ARROW_MIXED_WHERE_ARMS"),
			direct.segmentJoinIntRanges && ctx.Value(arrowIntRangeJoinKey{}) != nil,
			direct.segmentJoinDateSets && arrowNativeDateMembershipEnabled(ctx), direct.mixedWherePrefixEnabled(ctx), order)
		prepare = arrowMultiJoinPlanCommand
	} else {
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
		expressions := direct.segmentJoinExpressions && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_EXPRESSIONS")
		conditionalSums := expressions && direct.segmentJoinConditionalSums && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_CONDITIONAL_SUMS")
		projectedDistinct, _ := ctx.Value(projectedDistinctAntiKey{}).(bool)
		integerSets := projectedDistinct && direct.segmentJoinIntegerSets
		bound, program, build, ok = bindArrowTableJoinBuildSelectors(plan, wp, aggs, env, build, expressions, conditionalSums, prunePages, integerSets)
		if integerSets && len(program.IntegerSets) == 0 {
			return nil, false, nil
		}
		choice.order = []int{1 - build, build}
	}
	if !ok {
		return nil, false, nil
	}
	if ctx.Value(arrowRetainedRangeCountKey{}) != nil && len(aggs) == 1 &&
		aggs[0].Name == "COUNT" && aggs[0].Star {
		bound.strictCountBatch = true
	}
	if len(grouping) > 0 {
		if !direct.segmentJoinProjection || len(bound.groups) != len(grouping) {
			return nil, false, nil
		}
		for i, group := range grouping {
			slot := bound.spec.Groups[i]
			if group.year {
				if slices.Index(bound.spec.Groups, slot) != i || slices.Contains(bound.spec.Groups[i+1:], slot) {
					return nil, false, nil
				}
				program.GroupYears = append(program.GroupYears, slot)
			}
			bound.groups[i] = group.output
		}
	}
	fixedGroups := !slices.ContainsFunc(bound.groups, func(col columnMeta) bool {
		return !col.Type.Kind.isInteger() && col.Type.Kind != KindDate
	})
	expandedSingleton := ctx.Value(expandedSingletonGroupsKey{}) != nil && direct.segmentJoinProjection &&
		fixedGroups && len(bound.groups) == 1 && len(aggs) <= 2
	if expandedSingleton {
		// A later HAVING filter may keep only a few groups. Admit bounded
		// native partials for the complete grouped input before that filter.
		bound.groupLimit = max(bound.groupLimit, arrowExtendedJoinGroupLimit)
	}
	if keysOnly && !fixedGroups {
		return nil, false, nil
	}
	rollup, _ := ctx.Value(projectedRollupStatesKey{}).(*projectedRollupStates)
	var typedSumResult ColType
	var typedSum bool
	if multi && !keysOnly && len(grouping) == 0 && plan.grouping == nil && plan.having != nil &&
		!plan.windowed() && native == nil && compact == nil && rollup == nil {
		typedSumResult, typedSum = nativeTypedSumType(ctx, bound, aggs, types)
		if typedSum {
			// SELECT and HAVING can own distinct AST nodes for the same SUM.
			// Reduce the shared fixed-point input once on the native wire.
			bound.types = bound.types[:1]
			bound.spec.Reductions = bound.spec.Reductions[:1]
			program.Aggregate = bound.spec
		}
	}
	compactTextCount := !multi && grouping == nil && compact == nil && native == nil &&
		ctx.Value(projectedRollupStatesKey{}) == nil && arrowProfileOptimization(ctx, compactTextJoinCountsOption) &&
		bindCompactTextJoinCount(plan, bound, program, aggs)
	if compactTextCount {
		// Separate SELECT and HAVING calls both read the same COUNT(*).
		// Return one partial value per group and populate both SQL calls.
		bound.types = bound.types[:1]
		program.Aggregate.Reductions = program.Aggregate.Reductions[:1]
	}
	probeTable := jp.items[choice.order[0]].base
	probePages, err := probeTable.SnapshotArrow.allPages(*probeTable.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	if len(probePages) == 0 {
		return nil, false, nil
	}
	buildKeys := make([]string, 0)
	var buildRows, buildIPCBytes int64
	var buildPrunedPages int64
	var buildRowsByRelation, buildBytesByRelation []int64
	for dim, i := range choice.order[1:] {
		table := jp.items[i].base
		pages, err := table.SnapshotArrow.allPages(*table.SnapshotRows)
		if err != nil {
			return nil, true, err
		}
		if len(pages) == 0 {
			return nil, false, nil
		}
		if prunePages {
			unpruned := len(pages)
			pages = tableJoinBuildPages(program, dim, table.SnapshotArrow, pages)
			buildPrunedPages += int64(unpruned - len(pages))
			if multi {
				program.Dimensions[dim].Pages = len(pages)
			}
		}
		var rows, bytes int64
		for _, page := range pages {
			buildKeys = append(buildKeys, arrowSegmentKey(table.prefix(), page))
			bounds := table.SnapshotArrow.Pages[page]
			rows += int64(bounds.Rows)
			bytes += int64(bounds.IPCBytes)
		}
		buildRows += rows
		buildIPCBytes += bytes
		buildRowsByRelation = append(buildRowsByRelation, rows)
		buildBytesByRelation = append(buildBytesByRelation, bytes)
	}
	if capture, _ := ctx.Value(compactItemHavingKey{}).(*compactItemHavingCapture); direct.segmentCompositeIntermediate &&
		capture != nil && capture.plan == plan {
		if handled, err := e.arrowNativeCompositeIntermediate(ctx, capture, bound, program, probeTable, probePages, buildKeys, buildRows, buildIPCBytes); handled || err != nil {
			return nil, handled, err
		}
	}
	keys, firstLeft := program.Keys, program.Left
	if multi {
		keys, firstLeft = program.Dimensions[0].Keys, program.Dimensions[0].Left
	}
	probeField := program.Fields[keys[0][0]].Name
	program.ProbeBounds = !firstLeft && len(keys) == 1 &&
		(probeField == probeTable.SnapshotArrow.Filter || direct.segmentMultiJoin) &&
		prunePages
	program.SparseProbeKeys = program.ProbeBounds && direct.segmentMultiJoin &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_SPARSE_PROBE")
	program.PreaggregateCounts = len(program.WhereArms) == 0 && direct.segmentMultiJoin &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREAGGREGATE") &&
		slices.IndexFunc(program.Aggregate.Reductions, func(r arrowFixedReduction) bool { return r.Op != "count" }) < 0
	if direct.segmentJoinExecution {
		prepare = arrowTableJoinExecutionCommand
		program.Execution = &arrowTableJoinExecution{
			IndexedProbe: arrowReadOptimizationEnabled("REDIS_ARROW_INDEXED_PROBE"),
			Memoize:      arrowReadOptimizationEnabled("REDIS_ARROW_JOIN_MEMOIZE"),
			Parallel:     arrowReadOptimizationEnabled("REDIS_ARROW_PARALLEL_JOIN"),
		}
	}
	if expanded {
		prepare = arrowTableJoinExpandedCommand
	}
	if expandedSingleton || len(program.GroupYears) > 0 || len(bound.groups) > 4 ||
		slices.ContainsFunc(bound.groups, func(c columnMeta) bool { return c.Type.Kind == KindDecimal }) ||
		slices.ContainsFunc(program.TextFilters, func(f arrowMultiJoinTextFilter) bool { return f.Op == "like" || f.Op == "not_like" }) {
		prepare = arrowTableJoinProjectionCommand
	}
	if len(program.Comparisons) != 0 || !multi && (len(bound.joinCases) != 0 || len(program.TextFilters) != 0) {
		prepare = arrowTableJoinExpressionCommand
	}
	if slices.ContainsFunc(program.Aggregate.Reductions, func(r arrowFixedReduction) bool { return r.When != nil }) {
		prepare = arrowTableJoinConditionalCommand
	}
	if len(program.TextAny) != 0 {
		prepare = arrowTableJoinTextAnyCommand
	}
	if slices.ContainsFunc(program.Dimensions, func(dim arrowMultiJoinDimension) bool { return dim.Anti }) {
		prepare = arrowTableJoinAntiPlanCommand
	}
	if len(program.IntegerSets) != 0 {
		prepare = arrowTableJoinIntegerSetCommand
	}
	// Versioned range and disjunction payloads have independent contracts.
	if (bound.usesIntRanges || len(program.DateSets) != 0) && (len(program.IntegerAny) != 0 || len(program.WhereArms) != 0) {
		return nil, false, nil
	}
	if bound.usesIntRanges {
		// V10 and V11 are separate optional protocols; retain fallback for a
		// plan requiring both until their combined format is supported.
		if len(program.DateSets) != 0 {
			return nil, false, nil
		}
		prepare = arrowTableJoinIntRangeCommand
	}
	if len(program.DateSets) != 0 {
		prepare = arrowTableJoinDateSetCommand
	}
	if len(program.IntegerAny) != 0 {
		prepare = arrowTableJoinIntegerORCommand
	}
	if program.mixedWherePrefix {
		prepare = arrowTableJoinMixedWherePrefixCommand
	} else if len(program.WhereArms) != 0 {
		prepare = arrowTableJoinMixedWhereCommand
	}
	var witnessKeys []string
	if native != nil {
		if len(program.DateSets) != 0 || len(program.WhereArms) != 0 || !direct.segmentJoinWitness || !multi || grouping != nil || prepare == arrowTableJoinAntiPlanCommand {
			return nil, false, nil
		}
		program.Witness, ok = native.tableJoinProgram(jp.items[choice.order[0]], program, bound, probePages)
		if !ok {
			return nil, false, nil
		}
		prepare = arrowTableJoinWitnessCommand
		for _, page := range probePages {
			witnessKeys = append(witnessKeys, arrowSegmentKey(probeTable.prefix(), page))
		}
	}
	checkedThird, _ := ctx.Value(arrowThirdJoinPlanKey{}).(*arrowThirdJoin)
	if checkedThird != nil && checkedThird.plan != plan {
		checkedThird = nil
	}
	if direct.segmentJoinJoinedEqual && !e.store.restrictedReader && native == nil && compact == nil && grouping == nil && !keysOnly {
		if equal, ok := checkedThird.nativeEquality(prepare, bound, program); ok {
			program.JoinedEqual = []arrowJoinedEqual{equal}
			prepare = arrowTableJoinJoinedEqualCommand
		}
	}
	if bitmap != nil {
		if !direct.segmentJoinBuildBitmap || prepare != arrowTableJoinProjectionCommand ||
			native != nil || compact != nil || grouping != nil || keysOnly ||
			!applyJoinedExistsBuildBitmap(&bound, &program, bitmap, choice) {
			return nil, false, nil
		}
		prepare = arrowTableJoinBuildBitmapCommand
	}
	buildPageCount := len(buildKeys)
	var groupMembership *arrowNativeGroupMembership
	if rollup != nil && rollup.plan == plan && rollup.membership != nil {
		groupMembership = rollup.membership
		if prepare != arrowTableJoinExecutionCommand && prepare != arrowTableJoinProjectionCommand ||
			len(program.Aggregate.Groups) != 1 || !fixedGroups || !bound.groups[0].Type.Kind.isInteger() {
			return nil, false, nil
		}
		slot := program.Aggregate.Groups[0]
		groupField := program.Fields[slot]
		if !groupField.Build && groupField.Relation == 0 {
			return nil, false, nil
		}
		membership := groupMembership.program
		membership.Field = slot
		program.GroupMembership = &membership
		prepare = arrowTableJoinGroupMembershipCommand
		// Keep all RHS pages in the handle inventory so prepare, probe,
		// and explicit release authorize the same exact immutable keys.
		buildKeys = append(buildKeys, groupMembership.keys...)
	}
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
	capture := compactFullJoinCaptureFor(ctx, plan)
	var typedPayload []byte
	if capture != nil && keysOnly && prepare == arrowTableJoinExecutionCommand && direct.segmentJoinTypedGroups &&
		arrowProfileOptimization(ctx, compactFullJoinTypedKeysOption) &&
		compactFullJoinTypedProgram(bound, program, jp.items[choice.order[0]].view()) {
		typed := program
		typed.GroupKeyEncoding = arrowInt64GroupKeyEncoding
		typedPayload, err = json.Marshal(typed)
		if err != nil {
			return nil, true, err
		}
		if len(typedPayload) > 32*1024 {
			typedPayload = nil
		}
	}

	windowInput := !keysOnly && len(plan.windows) > 0 && len(bound.groups) > 0
	if (windowInput || keysOnly) && !multi && fixedGroups {
		// The consumer already needs every group. Retain a larger bounded
		// set of fixed-width keys to reduce the join before materializing it.
		bound.groupLimit = min(arrowWindowJoinMaxGroups, arrowWindowJoinMaxAccumulators/len(aggs))
	}
	if checkedThird != nil {
		bound.groupLimit = min(bound.groupLimit, arrowThirdJoinTupleLimit)
		bound.strictCountBatch = true
	}
	if target, _ := ctx.Value(arrowJoinedUnionArmLimitKey{}).(*selectPlan); target == plan {
		bound.groupLimit = min(bound.groupLimit, arrowFixedGroupLimit)
	}
	if compact != nil && !compact.init(bound) {
		return nil, false, nil
	}
	if filtered, _ := ctx.Value(filteredTailCountKey{}).(*filteredTailCount); filtered != nil && filtered.native == plan {
		bound.groupLimit = min(bound.groupLimit, filteredTailCountGroups)
	}
	pin := snapshotOf(ctx).pin
	phaseMetrics := nativeGroupPhaseMetrics(ctx)
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if err := pin.valid(ctx); err != nil {
			return true, err
		}
		token := snapshotID()
		routeKey := arrowSegmentKey(probeTable.prefix(), probePages[0])
		args := []any{prepare, token, string(payload), routeKey}
		for _, key := range buildKeys {
			args = append(args, key)
		}
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); multi && metrics != nil {
			metrics.managedMultiJoinAttempts.Add(1)
		}
		for _, key := range witnessKeys {
			args = append(args, key)
		}
		if prepare == arrowTableJoinJoinedEqualCommand {
			checkedThird.nativeAttempted = true
		}
		command := prepare
		if typedPayload != nil {
			command = arrowTableJoinTypedGroupsCommand
			args[0], args[2] = command, string(typedPayload)
		}
		buildStart := time.Now()
		ack, err := e.store.redis(ctx).Do(ctx, args...).Result()
		if command == arrowTableJoinTypedGroupsCommand && compactTypedGroupPrepareRefused(err) {
			// The server rejected V15 before retaining a handle. Retry
			// only that refusal with the original PLAN.V2 and schema.
			if err := cancelled(ctx); err != nil {
				return true, err
			}
			command = prepare
			token = snapshotID()
			args[0], args[1], args[2] = command, token, string(payload)
			ack, err = e.store.redis(ctx).Do(ctx, args...).Result()
		}
		buildNanos := time.Since(buildStart).Nanoseconds()
		if err != nil {
			if prepare == arrowTableJoinJoinedEqualCommand {
				// Only a definitive pre-retention refusal may continue with
				// the ordinary SQL route. Never retry a native prepare.
				if isDirectServerError(err) && (strings.HasPrefix(err.Error(), "ERR unknown command ") ||
					err.Error() == "ERR invalid Arrow segment table join") {
					checkedThird.nativeRefused = true
					return false, nil
				}
				return true, arrowHashReadError(ctx, prepare, err)
			}
			// These definitive pre-prepare refusals cannot retain a V16 handle.
			// An uncertain reply, malformed ACK or execution error follows the ordinary native path.
			if prepare == arrowTableJoinBuildBitmapCommand && isDirectServerError(err) &&
				(strings.HasPrefix(err.Error(), "ERR unknown command ") || err.Error() == "ERR invalid Arrow segment table join") {
				return false, nil
			}
			if groupMembership != nil && isDirectServerError(err) &&
				(strings.HasPrefix(err.Error(), "ERR unknown command ") ||
					strings.HasPrefix(err.Error(), "NOPERM ") || err.Error() == "ERR invalid Arrow segment table join") {
				// Re-enter the ordinary grouped plan only after a native
				// refusal that cannot have retained a handle.
				return false, nil
			}
			if native != nil && (strings.HasPrefix(err.Error(), "ERR unknown command") ||
				strings.HasPrefix(err.Error(), "NOPERM ") || err.Error() == "ERR invalid Arrow segment table join") {
				return false, nil
			}
			return arrowTableJoinError(ctx, command, err)
		}
		unpruned := len(probePages)
		probePages, retained, err := tableJoinProbeFieldPages(ack, program.ProbeBounds, probeTable.SnapshotArrow, probeField, probePages)
		if err != nil {
			return true, err
		}
		if capture != nil && keysOnly {
			capture.typedKeys = command == arrowTableJoinTypedGroupsCommand
		}
		terminalConfirmed := !retained
		if retained && direct.segmentJoinDrop && arrowTableJoinDropEnabled(ctx) {
			defer func() {
				if !terminalConfirmed {
					wire.releaseAbandonedArrowTableJoin(ctx, token, routeKey, buildKeys)
				}
			}()
		}
		var predicatePruned int64
		if prunePages && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_PROBE_PREDICATES") {
			before := len(probePages)
			probePages = tableJoinPredicatePages(program, probeTable.SnapshotArrow, probePages)
			predicatePruned = int64(before - len(probePages))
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
			terminalConfirmed = true
		}
		var collapsed, actualProbeRows, probeIPCBytes, partialGroups int64
		var weightedRows, weightedProjectedRows int64
		var memoHits, indexedPages, indexedRowsSkipped, parallelBatches, pipelines int64
		var deepPipelines, probeRequests int64
		var earlyProbes, sparseMembershipSkips int64
		var blockPagesSkipped, blockBlocksSkipped, blockRowsSkipped, blockMetadataBytes, blockMetadataBuilds int64
		var groupMemoHits, typedGroupMemoHits, numericSlotReads, bloomChecks, bloomRejections, broadSemijoinRowsPruned int64
		var buildDictionaries, probeDictionaries int64
		var groupMembershipKeys, groupMembershipRowsPruned int64
		var witnessReceipt arrowNativeWitnessReceipt
		buildDictionaryLimit, probeDictionariesPerPage := program.textDictionaryBounds(buildPageCount)
		probeDepth := 1
		if arrowReadOptimizationEnabled(arrowTableJoinProbePipelineOption) {
			probeDepth = arrowTableJoinProbePipeline
			if native == nil && arrowProfileOptimization(ctx, arrowTableJoinProbeDeepPipelineOption) {
				probeDepth = arrowTableJoinProbeDeepPipeline
			}
		}
		probeStart := time.Now()
		var receiveNanos, mergeNanos int64
		for start := 0; start < len(probePages); {
			batch := nextArrowTableJoinProbeBatch(probeTable, probePages[start:], buildKeys, token, probeDepth)
			if batch.size > 1 {
				pipelines++
			}
			if batch.size == arrowTableJoinProbeDeepPipeline {
				deepPipelines++
			}
			start += batch.consumed
			probeRequests += int64(batch.size)
			probeIPCBytes += batch.ipcBytes
			for _, rows := range batch.rows[:batch.size] {
				actualProbeRows += int64(rows)
			}
			pageCounts, rowCounts := &batch.pages, &batch.rows
			_, err := wire.requestArrowHashBatch(ctx, batch.requests[:batch.size], func(i int, r io.Reader) error {
				var started time.Time
				if phaseMetrics != nil {
					started = time.Now()
				}
				batch, err := readArrowComputePage(r)
				if phaseMetrics != nil {
					receiveNanos += time.Since(started).Nanoseconds()
				}
				if err != nil {
					return err
				}
				defer batch.Release()
				if native != nil {
					if err := witnessReceipt.read(batch.Schema(), len(witnessKeys), *probeTable.SnapshotRows, int64(rowCounts[i])); err != nil {
						return err
					}
				}
				if groupMembership != nil {
					if raw, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_group_membership_keys"); ok {
						groupMembershipKeys = arrowOptionalBuildCount(raw, groupMembershipKeys, groupMembership.rows)
					}
					if raw, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_group_membership_rows_pruned"); ok {
						groupMembershipRowsPruned = arrowOptionalBuildCount(raw, groupMembershipRowsPruned, buildRows)
					}
				}
				partialGroups += batch.NumRows()
				limit := rowCounts[i] * arrowTableJoinMaxMatches
				if multi || program.PreaggregateCounts {
					limit = 512 * 1024
				}
				if value, ok := batch.Schema().Metadata().GetValue("redis.arrow.preaggregated_build_rows"); ok {
					rows, parseErr := strconv.ParseInt(value, 10, 64)
					if !program.PreaggregateCounts || parseErr != nil || rows < 1 || rows > arrowTableJoinBuildRows ||
						collapsed != 0 && rows != collapsed {
						return errorf(adbc.StatusInvalidData, "invalid Arrow segment preaggregation receipt")
					}
					collapsed = rows
				}
				// The module may repeat build metadata for each probe batch.
				// Track each optional diagnostic once per prepared join.
				for _, receipt := range []struct {
					key   string
					count *int64
				}{
					{"redis.arrow.weighted_build_rows", &weightedRows},
					{"redis.arrow.weighted_projected_build_rows", &weightedProjectedRows},
				} {
					if value, ok := batch.Schema().Metadata().GetValue(receipt.key); ok {
						n, err := strconv.ParseInt(value, 10, 64)
						if err == nil && n > 0 && n <= arrowTableJoinBuildRows {
							*receipt.count = max(*receipt.count, n)
						}
					}
				}
				if value, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_text_build_dictionaries"); ok {
					n, valid := arrowTextDictionaryReceipt(value, buildDictionaryLimit, buildDictionaries)
					if !valid {
						return errorf(adbc.StatusInvalidData, "invalid Arrow segment join build dictionary receipt")
					}
					buildDictionaries = n
				}
				if value, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_text_probe_dictionaries"); ok {
					n, valid := arrowTextDictionaryReceipt(value, int64(pageCounts[i])*probeDictionariesPerPage, 0)
					if !valid {
						return errorf(adbc.StatusInvalidData, "invalid Arrow segment join probe dictionary receipt")
					}
					probeDictionaries += n
				}
				// Optional diagnostic from modules that reorder independent INNER
				// memberships. Older modules omit it; malformed values never alter execution.
				if raw, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_early_probes"); ok {
					if count, err := strconv.ParseInt(raw, 10, 64); err == nil && count >= 0 && count <= 1<<30 {
						earlyProbes += count
					}
				}
				for _, counter := range []struct {
					name    string
					target  *int64
					maximum int64
				}{
					{"redis.arrow.join_typed_group_memo_hits", &typedGroupMemoHits, 1 << 22},
					{"redis.arrow.join_numeric_slot_reads", &numericSlotReads, 1 << 30},
					{"redis.arrow.join_bloom_checks", &bloomChecks, 1 << 30},
					{"redis.arrow.join_bloom_rejections", &bloomRejections, 1 << 30},
					{"redis.arrow.join_sparse_membership_skips", &sparseMembershipSkips, 1 << 30},
					{"redis.arrow.join_block_pages_skipped", &blockPagesSkipped, 1 << 20},
					{"redis.arrow.join_block_blocks_skipped", &blockBlocksSkipped, 1 << 24},
					{"redis.arrow.join_block_rows_skipped", &blockRowsSkipped, 1 << 30},
					{"redis.arrow.join_block_metadata_bytes", &blockMetadataBytes, 24 << 20},
					{"redis.arrow.join_block_metadata_builds", &blockMetadataBuilds, 1 << 20},
				} {
					if raw, ok := batch.Schema().Metadata().GetValue(counter.name); ok {
						if count, err := strconv.ParseInt(raw, 10, 64); err == nil && count >= 0 && count <= counter.maximum {
							*counter.target += count
						}
					}
				}
				// This optional count describes the prepared build and is repeated
				// on each partial reply. Count it once per handle, not per probe.
				if raw, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_broad_semijoin_rows_pruned"); ok {
					broadSemijoinRowsPruned = arrowOptionalBuildCount(raw, broadSemijoinRowsPruned, 1<<30)
				}
				if raw, ok := batch.Schema().Metadata().GetValue("redis.arrow.join_group_memo_hits"); ok {
					if count, err := strconv.ParseInt(raw, 10, 64); err == nil && count > 0 && count <= 1<<22 {
						groupMemoHits += count
					}
				}
				if execution := program.Execution; execution != nil {
					for _, receipt := range []struct {
						key     string
						count   *int64
						maximum int64
						enabled bool
					}{
						{"redis.arrow.join_memo_hits", &memoHits, 1 << 22, execution.Memoize},
						{"redis.arrow.join_index_pages", &indexedPages, int64(pageCounts[i]), execution.IndexedProbe},
						{"redis.arrow.join_index_skipped", &indexedRowsSkipped, int64(rowCounts[i]), execution.IndexedProbe},
						{"redis.arrow.join_parallel", &parallelBatches, 1, execution.Parallel},
					} {
						if value, ok := batch.Schema().Metadata().GetValue(receipt.key); ok {
							n, parseErr := strconv.ParseInt(value, 10, 64)
							if !receipt.enabled || parseErr != nil || n < 1 || n > receipt.maximum {
								return errorf(adbc.StatusInvalidData, "invalid Arrow segment join execution receipt")
							}
							*receipt.count += n
						}
					}
				}
				if phaseMetrics == nil {
					return consume(batch, limit)
				}
				started = time.Now()
				err = consume(batch, limit)
				mergeNanos += time.Since(started).Nanoseconds()
				return err
			})
			if err != nil {
				return arrowTableJoinError(ctx, arrowTableJoinCommand, err)
			}
		}
		// The final probe is sent alone and consumes the handle. A write
		// attempt or an unvalidated reply is insufficient to confirm it.
		terminalConfirmed = true
		if err := pin.valid(ctx); err != nil {
			return true, err
		}
		if multi {
			order := make([]string, len(choice.order))
			for i, item := range choice.order {
				order[i] = jp.items[item].alias
			}
			e.diagnostics.setPlan(map[string]any{"kind": "managed_arrow_multiway_join", "order": order,
				"estimated_work": choice.cost, "estimated_rows_by_step": choice.estimatedRows,
				"correlated_equality_pairs": choice.equalityPairs,
				"range_cost_filters":        choice.rangeFilters, "or_cost_filters": choice.orFilters, "set_pair_cost_pairs": choice.setPairs,
				"set_cost_stats_enabled":  arrowReadOptimizationEnabled(arrowSetCostStatsOption),
				"text_any_groups":         len(program.TextAny),
				"early_membership_probes": earlyProbes,
				"sparse_membership_skips": sparseMembershipSkips,
				"typed_group_memo_hits":   typedGroupMemoHits, "numeric_slot_reads": numericSlotReads,
				"bloom_checks": bloomChecks, "bloom_rejections": bloomRejections,
				"broad_semijoin_rows_pruned": broadSemijoinRowsPruned,
				"probe_pages":                len(probePages), "probe_rows_scanned": actualProbeRows, "probe_ipc_bytes": probeIPCBytes,
				"build_pages": buildPageCount, "build_pruned_pages": buildPrunedPages, "build_rows_scanned": buildRows, "build_ipc_bytes": buildIPCBytes,
				"build_rows_by_relation": buildRowsByRelation, "build_ipc_bytes_by_relation": buildBytesByRelation,
				"partial_groups": partialGroups, "build_ns": buildNanos,
				"probe_and_merge_ns": time.Since(probeStart).Nanoseconds()})
		}
		if phaseMetrics != nil {
			phaseMetrics.nativeGroupReceiveNanos.Add(receiveNanos)
			phaseMetrics.nativeGroupMergeNanos.Add(mergeNanos)
		}
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedTableJoinPlans.Add(1)
			if choice.rollupFactProbe {
				m.managedRepeatedPrefixFactProbePlans.Add(1)
			}
			if prepare == arrowTableJoinDateSetCommand {
				m.managedV10JoinPlans.Add(1)
				m.managedJoinDateSets.Add(int64(len(program.DateSets)))
			}
			if native != nil {
				m.nativeWitnessJoinPlans.Add(1)
				m.nativeWitnessJoinPages.Add(int64(len(witnessKeys)))
				m.nativeWitnessJoinPartialGroups.Add(partialGroups)
				m.nativeWitnessJoinPrunedRows.Add(witnessReceipt.pruned)
				m.nativeWitnessJoinStateBytes.Add(witnessReceipt.stateBytes)
				m.nativeWitnessJoinBuildNanos.Add(witnessReceipt.buildNanos)
				m.nativeWitnessJoinDenseCells.Add(witnessReceipt.denseCells)
			}
			m.managedTableJoinPipelines.Add(pipelines)
			m.managedTableJoinDeepPipelines.Add(deepPipelines)
			m.managedTableJoinProbeRequests.Add(probeRequests)
			m.managedJoinMemoHits.Add(memoHits)
			m.managedJoinGroupMemoHits.Add(groupMemoHits)
			m.managedJoinTypedGroupMemoHits.Add(typedGroupMemoHits)
			m.managedJoinNumericSlotReads.Add(numericSlotReads)
			m.managedJoinBloomChecks.Add(bloomChecks)
			m.managedJoinBloomRejections.Add(bloomRejections)
			m.managedJoinBroadSemijoinRowsPruned.Add(broadSemijoinRowsPruned)
			m.managedJoinBlockPagesSkipped.Add(blockPagesSkipped)
			m.managedJoinBlockBlocksSkipped.Add(blockBlocksSkipped)
			m.managedJoinBlockRowsSkipped.Add(blockRowsSkipped)
			m.managedJoinBlockMetadataBytes.Add(blockMetadataBytes)
			m.managedJoinBlockMetadataBuilds.Add(blockMetadataBuilds)
			m.managedJoinEarlyProbes.Add(earlyProbes)
			m.managedJoinSparseMembershipSkips.Add(sparseMembershipSkips)
			m.managedJoinIndexPages.Add(indexedPages)
			m.managedJoinIndexSkipped.Add(indexedRowsSkipped)
			m.managedJoinParallelBatches.Add(parallelBatches)
			m.managedJoinTextBuild.Add(buildDictionaries)
			m.managedJoinTextProbe.Add(probeDictionaries)
			m.managedPreaggregatedJoinRows.Add(collapsed)
			m.managedWeightedJoinRows.Add(weightedRows)
			m.managedWeightedProjectedJoinRows.Add(weightedProjectedRows)
			if multi {
				m.managedMultiJoinPlans.Add(1)
				m.managedJoinRangeCostFilters.Add(int64(choice.rangeFilters))
				m.managedJoinOrCostFilters.Add(int64(choice.orFilters))
				m.managedJoinSetPairCostPairs.Add(int64(choice.setPairs))
			}
			if expanded {
				m.managedExpandedJoinPlans.Add(1)
			}
			if prepare == arrowTableJoinMixedWherePrefixCommand {
				m.managedMixedWherePrefixPlans.Add(1)
			}
			if len(program.WhereArms) > 0 {
				m.managedMixedWherePlans.Add(1)
				m.managedMixedWhereGroups.Add(int64(len(program.WhereArms)))
				for _, group := range program.WhereArms {
					for _, arm := range group {
						m.managedMixedWhereLeaves.Add(int64(len(arm)))
					}
				}
			}
			if len(program.IntegerAny) > 0 {
				m.managedLocalIntegerORPlans.Add(1)
				m.managedLocalIntegerORGroups.Add(int64(len(program.IntegerAny)))
			}
			if len(program.TextAny) > 0 {
				m.managedJoinTextAnyPlans.Add(1)
			}
			if prepare == arrowTableJoinAntiPlanCommand {
				m.managedJoinAntiPlans.Add(1)
			}
			if prepare == arrowTableJoinExpressionCommand || prepare == arrowTableJoinConditionalCommand || prepare == arrowTableJoinTextAnyCommand {
				m.managedJoinExpressionPlans.Add(1)
				m.managedJoinColumnComparisons.Add(int64(len(program.Comparisons)))
				m.managedJoinConditionalSums.Add(int64(len(bound.joinCases)))
			}
			if prepare == arrowTableJoinProjectionCommand {
				m.managedV4JoinPlans.Add(1)
			}
			if groupMembership != nil {
				m.managedNativeGroupMembershipPlans.Add(1)
				m.managedNativeGroupMembershipRHSPages.Add(int64(len(groupMembership.keys)))
				m.managedNativeGroupMembershipKeys.Add(groupMembershipKeys)
				m.managedNativeGroupMembershipPrunedRows.Add(groupMembershipRowsPruned)
			}
			m.managedTableJoinBuildPages.Add(int64(buildPageCount))
			m.managedTableJoinBuildPrunedPages.Add(buildPrunedPages)
			m.managedTableJoinProbePages.Add(int64(len(probePages)))
			m.managedTableJoinPrunedPages.Add(int64(unpruned - len(probePages)))
			m.managedJoinPredicatePrunedPages.Add(predicatePruned)
		}
		return true, nil
	}
	if compact != nil {
		used, err := read(compact.read)
		if errors.Is(err, errArrowFixedBudget) {
			return nil, false, nil
		}
		return nil, used, err
	}
	if capture, _ := ctx.Value(compactDistinctAntiContextKey{}).(*compactDistinctAntiCapture); capture != nil {
		return capture.run(ctx, plan, bound, aggs, read)
	}
	if capture != nil && keysOnly {
		used, err := capture.read(ctx, bound, read)
		return nil, used, err
	}
	if capture, _ := ctx.Value(compactItemHavingKey{}).(*compactItemHavingCapture); capture != nil && capture.plan == plan {
		if len(bound.groups) != 2 || bound.groups[0].Type != capture.keyType ||
			bound.groups[1].Type != capture.dateType || len(bound.types) != 1 {
			return nil, false, nil
		}
		used, err := read(func(batch arrow.RecordBatch, rows int) error {
			return capture.read(ctx, bound, batch, rows)
		})
		if errors.Is(err, errArrowFixedBudget) {
			return nil, false, nil
		}
		return nil, used, err
	}
	var groups []aggGroup
	var used bool
	if compactTextCount {
		groups, used, err = mergeCompactTextJoinCounts(ctx, bound, aggs, read)
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); used && err == nil && m != nil {
			m.managedCompactTextJoinCountPlans.Add(1)
			m.managedCompactTextJoinCountGroups.Add(int64(len(groups)))
		}
		return groups, used, err
	}
	if prepare == arrowTableJoinAntiPlanCommand && len(grouping) == 0 && windowRows != nil &&
		arrowReadOptimizationEnabled("REDIS_ARROW_COMPACT_ANTI_GROUPS") {
		if layout, ok := bindCompactGroupedJoin(plan, bound, aggs); ok {
			// The caller can consume completed rows directly, just as for
			// the compact fixed-width window path below.
			*windowRows, used, err = layout.run(ctx, bound, read)
			if used && err == nil {
				if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
					metrics.managedCompactAntiGroupPlans.Add(1)
				}
			}
			return nil, used, err
		}
	}
	if windowInput && !multi && len(grouping) == 0 && windowRows != nil &&
		arrowReadOptimizationEnabled("REDIS_COMPACT_FIXED_WINDOW_SUM") {
		if layout, ok := bindCompactFixedWindow(plan, bound, aggs); ok {
			capture := compactCapture(ctx, plan)
			*windowRows, used, err = layout.run(ctx, bound, read, capture)
			if used && err == nil {
				if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
					metrics.managedWindowJoinPlans.Add(1)
					count := len(*windowRows)
					if capture != nil && capture.result != nil {
						count = len(capture.result.groups)
					}
					metrics.managedWindowJoinGroups.Add(int64(count))
				}
			}
			return nil, used, err
		}
	}
	bound.memoPartialGroups = multi && arrowProfileOptimization(ctx, "REDIS_ARROW_FIXED_PARTIAL_GROUP_MEMO")
	if capture, _ := ctx.Value(projectedRollupStatesKey{}).(*projectedRollupStates); capture != nil && capture.plan == plan {
		if capture.groupLimit > 0 {
			bound.groupLimit = min(max(arrowFixedGroupLimit, bound.groupLimit), capture.groupLimit)
		}
		capture.groups, used, err = mergeArrowFixedGroupStates(ctx, bound, aggs, read)
		return nil, used, err
	}
	if typedSum {
		states, used, err := readNativeTypedSum(ctx, bound, read)
		if err != nil || !used {
			return nil, used, err
		}
		m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
		if m != nil {
			m.nativeTypedSumMergePlans.Add(1)
			m.nativeTypedSumMergeGroups.Add(int64(len(states)))
			m.nativeTypedSumReductionsShared.Add(int64(len(aggs) - 1))
		}
		if windowRows != nil {
			if finish, eligible := e.bindNativeTypedSumFinish(ctx, plan, bound.groups[0], typedSumResult, aggs); eligible {
				rows, finished, err := finish.rows(ctx, e, states, params)
				if err != nil {
					return nil, true, err
				}
				if finished {
					*windowRows = rows
					if m != nil {
						m.nativeTypedSumFinishPlans.Add(1)
						m.nativeTypedSumFinishRows.Add(int64(len(rows)))
					}
					return nil, true, nil
				}
			}
		}
		groups, err := finishNativeTypedSumGroups(ctx, bound.groups[0], aggs, typedSumResult, states)
		return groups, true, err
	}
	if len(grouping) == 0 && windowRows != nil {
		if layout, ok := bindCompactSharedDecimalGroups(ctx, plan, bound, program, aggs); ok {
			// The prepared handle, reply validation, fallback and DROP
			// cleanup all stay in the normal native read.
			bound.groupLimit = compactSharedDecimalGroupLimit
			*windowRows, used, err = layout.run(ctx, bound, read)
			if used && err == nil {
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.compactSharedDecimalPlans.Add(1)
					m.compactSharedDecimalGroups.Add(int64(len(*windowRows)))
				}
			}
			return nil, used, err
		}
	}
	if multi && !keysOnly && len(grouping) == 0 && plan.grouping == nil && !plan.windowed() &&
		native == nil && compact == nil && arrowProfileOptimization(ctx, nativeGroupedDecimalSumOption) {
		if result, eligible := nativeGroupedDecimalSumType(bound, aggs, types); eligible {
			var finish *nativeGroupedDecimalTopK
			if windowRows != nil && e.retained == nil && ctx.Value(retainedAllocationKey{}) == nil &&
				compactCapture(ctx, plan) == nil {
				finish = bindNativeGroupedDecimalTopK(ctx, plan, bound.groups, aggs[0], result)
			}
			groups, used, err := mergeNativeGroupedDecimalSum(ctx, bound, aggs[0], result, read, finish)
			if used && err == nil && finish != nil {
				*windowRows = finish.rows
			}
			return groups, used, err
		}
	}
	groups, used, err = e.mergeArrowFixedGroups(ctx, bound, aggs, types, env, read)
	if keysOnly {
		for i := range groups {
			groups[i].results = nil
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); windowInput && used && err == nil && metrics != nil {
		metrics.managedWindowJoinPlans.Add(1)
		metrics.managedWindowJoinGroups.Add(int64(len(groups)))
	}
	return groups, used, err
}

func arrowTableJoinError(ctx context.Context, command string, err error) (bool, error) {
	if errors.Is(err, errArrowFixedBudget) {
		return true, err
	}
	if automaticSegmentDenied(ctx, err) {
		return false, nil
	}
	if (command == arrowTableJoinDateSetCommand || command == arrowTableJoinIntRangeCommand || command == arrowTableJoinIntegerSetCommand || command == arrowTableJoinIntegerORCommand || command == arrowTableJoinMixedWhereCommand || command == arrowTableJoinMixedWherePrefixCommand) &&
		strings.HasPrefix(err.Error(), "ERR unknown command") {
		return false, nil
	}
	if (command == arrowTableJoinIntegerORCommand || command == arrowTableJoinMixedWhereCommand || command == arrowTableJoinMixedWherePrefixCommand) &&
		err.Error() == "ERR invalid Arrow segment table join" {
		return false, nil
	}
	if command == arrowTableJoinProjectionCommand && ctx.Value(arrowRetainedRangeCountKey{}) != nil &&
		strings.HasPrefix(err.Error(), "ERR unknown command") {
		return false, nil
	}
	switch err.Error() {
	case "ERR Arrow segment table join unavailable", "ERR Arrow HASH aggregate value exceeds fixed-point budget", "ERR Arrow segment worker queue is full":
		return false, nil
	}
	return true, arrowHashReadError(ctx, command, err)
}

// Repeated optional build diagnostics describe logical rows in a prepared
// handle, including cache hits. They do not measure repeated physical work.
func arrowOptionalBuildCount(raw string, previous, maximum int64) int64 {
	count, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || count < 0 || count > maximum {
		return previous
	}
	return max(previous, count)
}
