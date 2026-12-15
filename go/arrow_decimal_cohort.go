// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
)

const arrowDecimalCohortCommand = "ARROW.SEGMENT.COHORT.V2"

type decimalCohortColumn struct {
	Name      string `json:"name"`
	Precision int32  `json:"precision"`
	Scale     int32  `json:"scale"`
}

type decimalCohortRange struct {
	Field int   `json:"field"`
	Low   int64 `json:"low"`
	High  int64 `json:"high"`
}

type decimalCohortLane struct {
	Low  int64                `json:"low"`
	High int64                `json:"high"`
	Any  []decimalCohortRange `json:"any"`
}

type decimalCohortProgram struct {
	Band     string                `json:"band"`
	Decimals []decimalCohortColumn `json:"decimals"`
	Measure  int                   `json:"measure"`
	Lanes    []decimalCohortLane   `json:"lanes"`
}

type decimalCohortKey struct{}

type decimalCohort struct {
	members    []*SelectStmt
	descriptor string
	states     []decimalCohortState
	skipped    bool
}

func (e *executor) decimalCohortContext(ctx context.Context, items []JoinClause) context.Context {
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_DERIVED_DECIMAL_COHORT") || e.planOnly || e.store == nil ||
		len(e.params) != 0 || len(e.paramTypes) != 0 || len(items) < 3 || len(items) > 8 ||
		!managedSegmentReadsAllowed(ctx) {
		return ctx
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentDecimalCohort {
		return ctx
	}
	cohort := &decimalCohort{}
	for i, item := range items {
		sel := item.Select
		if item.Table != nil || item.Func != nil || item.Lateral || item.Natural || item.On != nil ||
			len(item.Columns) != 0 || len(item.Using) != 0 || len(item.Group) != 0 ||
			i > 0 && !item.Comma && item.Kind != "CROSS" || !decimalCohortSelect(sel) {
			return ctx
		}
		if i > 0 && *sel.From != *cohort.members[0].From {
			return ctx
		}
		cohort.members = append(cohort.members, sel)
	}
	return context.WithValue(ctx, decimalCohortKey{}, cohort)
}

func decimalCohortSelect(sel *SelectStmt) bool {
	return sel != nil && sel.From != nil && sel.FromSelect == nil && sel.FromFunc == nil && !sel.FromLateral &&
		len(sel.FromGroup) == 0 && len(sel.FromColumns) == 0 && len(sel.Items) == 3 &&
		len(sel.Joins) == 0 && sel.Where != nil && len(sel.With) == 0 && sel.SetOp == nil &&
		len(sel.GroupBy) == 0 && sel.GroupingSets == nil && sel.Having == nil && sel.Qualify == nil &&
		len(sel.Windows) == 0 && !sel.Distinct && len(sel.DistinctOn) == 0 && len(sel.OrderBy) == 0 &&
		sel.Limit == nil && sel.Offset == nil && sel.LimitExpr == nil && sel.OffsetExpr == nil
}

func decimalCohortRef(sel *SelectStmt, meta *tableMeta, expr Expr) (columnMeta, bool) {
	ref, ok := arrowComputeColumn(expr)
	if !ok {
		return columnMeta{}, false
	}
	qualifier := sel.FromAlias
	if qualifier == "" {
		qualifier = sel.From.Name
	}
	if ref.Qualifier != "" && ref.Qualifier != qualifier {
		return columnMeta{}, false
	}
	column, ok := meta.column(ref.Name)
	return column, ok && column.MissingThrough == 0 && column.Encoding == "" && column.Type.Alias == ""
}

func decimalCohortMeasure(sel *SelectStmt, meta *tableMeta) (columnMeta, bool) {
	var measure columnMeta
	for i, name := range []string{"AVG", "COUNT", "COUNT"} {
		fn, ok := sel.Items[i].Expr.(*Func)
		if !ok || fn.Name != name || fn.Star || fn.Distinct != (i == 2) || len(fn.Args) != 1 ||
			fn.Filter != nil || len(fn.OrderBy) != 0 || fn.WithinGroup || fn.Nulls != NullsUnspecified || fn.JSON != nil {
			return columnMeta{}, false
		}
		column, ok := decimalCohortRef(sel, meta, fn.Args[0])
		if !ok || !decimalCohortDecimal(column.Type) || i > 0 && column != measure {
			return columnMeta{}, false
		}
		measure = column
	}
	return measure, true
}

func decimalCohortDecimal(typ ColType) bool {
	return typ.Kind == KindDecimal && typ.Precision >= 1 && typ.Precision <= 18 && typ.Scale >= 0 && typ.Scale <= 18
}

func decimalCohortBounds(sel *SelectStmt, meta *tableMeta, env *evalEnv, terms []Expr) (columnMeta, int64, int64, bool) {
	var column columnMeta
	var ends [2]int64
	var seen [2]bool
	if len(terms) != 2 {
		return column, 0, 0, false
	}
	for i, term := range terms {
		ref, op, bound, ok := comparison(term)
		if !ok || op != ">=" && op != "<=" || !isConstantTree(bound) {
			return column, 0, 0, false
		}
		field, ok := decimalCohortRef(sel, meta, ref)
		if !ok || i > 0 && field != column || !field.Type.Kind.isInteger() && !decimalCohortDecimal(field.Type) {
			return column, 0, 0, false
		}
		column = field
		value, err := env.eval(bound)
		if err != nil || value.Null || !(value.T.Kind.isInteger() || value.T.Kind == KindDecimal) {
			return column, 0, 0, false
		}
		raw, scale, _ := asDecimal(value)
		fixed := rescaleDecimal(raw, scale, column.Type.Scale)
		if !fixed.IsInt64() || rescaleDecimal(fixed, column.Type.Scale, scale).Cmp(raw) != 0 {
			return column, 0, 0, false
		}
		part := 0
		if op == "<=" {
			part = 1
		}
		if seen[part] {
			return column, 0, 0, false
		}
		seen[part], ends[part] = true, fixed.Int64()
	}
	return column, ends[0], ends[1], ends[0] <= ends[1]
}

func bindDecimalCohort(members []*SelectStmt, meta *tableMeta, env *evalEnv) (decimalCohortProgram, bool) {
	var p decimalCohortProgram
	for i, sel := range members {
		measure, ok := decimalCohortMeasure(sel, meta)
		if !ok || i > 0 && p.Decimals[0].Name != measure.field() {
			return p, false
		}
		if i == 0 {
			p.Decimals = append(p.Decimals, decimalCohortColumn{measure.field(), measure.Type.Precision, measure.Type.Scale})
		}
		var bandTerms []Expr
		var disjunction []Expr
		for _, term := range conjuncts(sel.Where, nil) {
			if b, ok := term.(*Binary); ok && b.Op == "OR" && !b.nested && disjunction == nil {
				disjunction = append(disjunction, b)
				continue
			}
			bandTerms = append(bandTerms, term)
		}
		band, low, high, ok := decimalCohortBounds(sel, meta, env, bandTerms)
		if !ok || !band.Type.Kind.isInteger() || i > 0 && p.Band != band.field() || disjunction == nil {
			return p, false
		}
		p.Band = band.field()
		lane := decimalCohortLane{Low: low, High: high}
		for len(disjunction) > 0 {
			term := disjunction[len(disjunction)-1]
			disjunction = disjunction[:len(disjunction)-1]
			if node, ok := term.(*Binary); ok && node.Op == "OR" && !node.nested {
				if len(disjunction)+len(lane.Any)+2 > 4 {
					return p, false
				}
				disjunction = append(disjunction, node.R, node.L)
				continue
			}
			field, lo, hi, ok := decimalCohortBounds(sel, meta, env, conjuncts(term, nil))
			if !ok || !decimalCohortDecimal(field.Type) {
				return p, false
			}
			slot := slices.IndexFunc(p.Decimals, func(c decimalCohortColumn) bool { return c.Name == field.field() })
			if slot < 0 {
				if len(p.Decimals) == 4 {
					return p, false
				}
				slot = len(p.Decimals)
				p.Decimals = append(p.Decimals, decimalCohortColumn{field.field(), field.Type.Precision, field.Type.Scale})
			}
			lane.Any = append(lane.Any, decimalCohortRange{Field: slot, Low: lo, High: hi})
		}
		p.Lanes = append(p.Lanes, lane)
	}
	return p, len(p.Lanes) > 0
}
