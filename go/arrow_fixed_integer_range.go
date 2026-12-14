// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

type arrowIntRangeJoinKey struct{}

// Lower only an integer CASE that returns one inside the range and zero
// otherwise. The original integer expression carries its own overflow width.
func (b *arrowFixedBinding) joinIntRange(meta *tableMeta, expr *Case) arrowFixedShape {
	if expr.Operand != nil || len(expr.Whens) != 1 {
		return arrowFixedShape{}
	}
	when := expr.Whens[0]
	one, oneOK := arrowRangeIntegerLiteral(when.Then)
	zero, zeroOK := arrowRangeIntegerLiteral(expr.Else)
	if !oneOK || !zeroOK || one != 1 || zero != 0 {
		return arrowFixedShape{}
	}
	var input Expr
	var lower, upper *int64
	for _, term := range conjuncts(when.When, nil) {
		test, ok := term.(*Binary)
		if !ok || test.nested {
			return arrowFixedShape{}
		}
		value, literal := arrowRangeIntegerLiteral(test.R)
		if !literal || input != nil && !exprEqual(input, test.L) {
			return arrowFixedShape{}
		}
		input = test.L
		switch {
		case test.Op == ">" && lower == nil:
			lower = &value
		case test.Op == "<=" && upper == nil:
			upper = &value
		default:
			return arrowFixedShape{}
		}
	}
	if input == nil || lower != nil && upper != nil && *lower >= *upper {
		return arrowFixedShape{}
	}
	shape := b.expression(meta, input, 1)
	if shape.expr == nil || !shape.kind.isInteger() {
		return arrowFixedShape{}
	}
	result, err := inferType(expr, meta.types(), nil)
	if err != nil || !result.Kind.isInteger() {
		return arrowFixedShape{}
	}
	b.usesIntRanges = true
	width, scale := numericShape(result)
	return arrowFixedShape{
		expr: &arrowFixedExpr{Op: "int_range", Input: shape.expr, LowerExclusive: lower, UpperInclusive: upper},
		kind: result.Kind, width: width, scale: scale,
	}
}

func arrowRangeIntegerLiteral(expr Expr) (int64, bool) {
	value, ok := expr.(*Literal)
	if !ok || value.Unknown || value.V.Null || !value.V.T.Kind.isInteger() {
		return 0, false
	}
	return value.V.I, true
}
