// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// rollupPreparedInput binds the row lookup and the pure input shape once. It
// deliberately shares scalar arithmetic/coercion rather than reimplementing
// decimal multiplication, numeric promotion or overflow checks.
type rollupPreparedInput struct {
	expr                Expr
	left, right         string
	leftType, rightType ColType
	coalesce            bool
	resultType          ColType
	zero                Value
}

func compileRollupInputs(aggs []groupingAgg, types map[string]ColType) []*rollupPreparedInput {
	inputs := make([]*rollupPreparedInput, len(aggs))
	for i, agg := range aggs {
		f := agg.fn
		if f == nil || f.Filter != nil || f.Distinct || f.Star || len(f.OrderBy) != 0 || f.WithinGroup || len(f.Args) != 1 {
			continue
		}
		if f.Name != "SUM" && f.Name != "AVG" && f.Name != "COUNT" {
			continue
		}
		inputs[i] = compileRollupInput(f.Args[0], types)
	}
	return inputs
}

func compileRollupInput(expr Expr, types map[string]ColType) *rollupPreparedInput {
	p := &rollupPreparedInput{expr: expr}
	product := expr
	if call, ok := expr.(*Func); ok {
		if call.Name != "COALESCE" && call.Name != "IFNULL" && call.Name != "NVL" {
			return nil
		}
		if len(call.Args) != 2 || call.Filter != nil || call.Distinct || call.Star || len(call.OrderBy) != 0 || call.WithinGroup {
			return nil
		}
		fallback, ok := call.Args[1].(*Literal)
		if !ok || fallback.Unknown || fallback.V.Null || !fallback.V.T.Kind.isInteger() || fallback.V.T.Alias != "" || fallback.V.I != 0 {
			return nil
		}
		typ, err := inferType(call, types, nil)
		if err != nil || typ.Alias != "" || !rollupPreparedNumeric(typ) {
			return nil
		}
		// A supported, representable literal can be prepared without evaluating
		// either branch. An unexpected coercion refusal retains lazy scalar eval.
		zero, err := coerceIn(fallback.V, typ, tzZone{})
		if err != nil {
			return nil
		}
		p.coalesce, p.resultType, p.zero = true, typ, zero
		product = call.Args[0]
	}
	x, ok := product.(*Binary)
	if !ok || x.Op != "*" || x.nested {
		return nil
	}
	column := func(expr Expr) (string, ColType, bool) {
		ref, ok := expr.(*ColumnRef)
		if !ok || ref.Outer != 0 || ref.whole != nil || ref.outerAgg != nil || ref.item != "" {
			return "", ColType{}, false
		}
		typ, ok := types[ref.Name]
		return ref.Name, typ, ok && typ.Alias == "" && rollupPreparedNumeric(typ)
	}
	var leftOK, rightOK bool
	p.left, p.leftType, leftOK = column(x.L)
	p.right, p.rightType, rightOK = column(x.R)
	if !leftOK || !rightOK || !p.leftType.Kind.isInteger() && !p.rightType.Kind.isInteger() {
		return nil
	}
	// Binding must accept the operation; unsupported scales still use the
	// original path and its original evaluation/error position.
	if _, err := arithmeticType("*", p.leftType, p.rightType); err != nil {
		return nil
	}
	return p
}

func rollupPreparedNumeric(typ ColType) bool {
	return typ.Kind.isInteger() || typ.Kind == KindDecimal
}

func (p *rollupPreparedInput) value(env *evalEnv) (Value, error) {
	// Retained execution accounts for every scalar expression and its result.
	// Do not bypass that accounting or its cancellation/error order.
	if env.exec != nil && env.exec.retained != nil {
		return env.eval(p.expr)
	}
	left, ok := env.row[p.left]
	if !ok {
		left = nullValue(p.leftType)
	}
	right, ok := env.row[p.right]
	if !ok {
		right = nullValue(p.rightType)
	}
	v, err := binaryOp("*", left, right, env.zone())
	if err != nil || !p.coalesce {
		return v, err
	}
	if v.Null {
		return p.zero, nil
	}
	return coerceIn(v, p.resultType, env.zone())
}
