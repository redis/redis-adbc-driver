// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// A bound column's depth identifies the first partial selection that
// contains it. Depth zero is the fact page; depth d+1 is dimension d.
type columnarJoinOperand struct {
	col   *storedCol
	depth int
}

type columnarIntegerCheck struct {
	left, right columnarJoinOperand
	op          string
}

// Only the guarded snowflake planner admits this path. Its residual
// conjuncts are pure, and any date arithmetic was checked before
// probing. An integer conjunct can reject a partial selection without
// affecting the evaluation of any expression that can still fail.
func bindColumnarIntegerChecks(shape *starShape, page *colStore) [][]columnarIntegerCheck {
	if !shape.snowflake || shape.residual == nil ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_EARLY_INTEGER_RESIDUAL") {
		return nil
	}
	find := func(expr Expr) (columnarJoinOperand, bool) {
		ref, ok := arrowComputeColumn(expr)
		if !ok {
			return columnarJoinOperand{}, false
		}
		found := columnarJoinOperand{col: page.column(ref.Name)}
		for i := range shape.dims {
			store := dimStore(&shape.dims[i])
			if store == nil {
				return columnarJoinOperand{}, false
			}
			if col := store.column(ref.Name); col != nil {
				if found.col != nil {
					// The full row has overwrite semantics. Keep its
					// evaluator whenever ownership is ambiguous.
					return columnarJoinOperand{}, false
				}
				found = columnarJoinOperand{col: col, depth: i + 1}
			}
		}
		return found, found.col != nil && found.col.kind == colInts &&
			found.col.t.Kind.isInteger() && found.col.t.Alias == ""
	}
	var byDepth [][]columnarIntegerCheck
	for _, term := range conjuncts(shape.residual, nil) {
		cmp, ok := term.(*Binary)
		if !ok || cmp.nested {
			continue
		}
		switch cmp.Op {
		case "=", "<", "<=", ">", ">=", "!=", "<>":
		default:
			continue
		}
		left, lok := find(cmp.L)
		right, rok := find(cmp.R)
		if !lok || !rok {
			continue
		}
		if byDepth == nil {
			byDepth = make([][]columnarIntegerCheck, len(shape.dims)+1)
		}
		depth := max(left.depth, right.depth)
		byDepth[depth] = append(byDepth[depth], columnarIntegerCheck{left, right, cmp.Op})
	}
	return byDepth
}

func (o columnarJoinOperand) integer(row int, selected []int32) (int64, bool) {
	if o.depth != 0 {
		row = int(selected[o.depth-1])
	}
	if row < 0 || rowBit(o.col.absent, row) || rowBit(o.col.null, row) {
		return 0, false
	}
	return o.col.ints[row], true
}

func (c columnarIntegerCheck) matches(row int, selected []int32) bool {
	l, lok := c.left.integer(row, selected)
	r, rok := c.right.integer(row, selected)
	if !lok || !rok {
		// A strict comparison involving NULL cannot make WHERE true.
		return false
	}
	switch c.op {
	case "=":
		return l == r
	case "<":
		return l < r
	case "<=":
		return l <= r
	case ">":
		return l > r
	case ">=":
		return l >= r
	default: // <> or !=
		return l != r
	}
}
