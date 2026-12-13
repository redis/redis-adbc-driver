// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

type arrowJoinTextCase struct {
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

type arrowJoinCaseInput struct {
	column columnMeta
	spec   arrowJoinTextCase
}

type arrowJoinComparison struct {
	Left  int    `json:"left"`
	Right int    `json:"right"`
	Op    string `json:"op"`
}

func bindArrowJoinComparison(meta *tableMeta, expr Expr) (columnMeta, columnMeta, string, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.nested {
		return columnMeta{}, columnMeta{}, "", false
	}
	op, comparable := arrowComputeOperator(b.Op)
	l, lok := arrowFixedColumn(meta, b.L)
	r, rok := arrowFixedColumn(meta, b.R)
	exact := l.Type.Kind == KindDate && r.Type.Kind == KindDate ||
		l.Type.Kind.isInteger() && r.Type.Kind.isInteger()
	return l, r, op, comparable && lok && rok && exact
}

// Bind CASE WHEN a string matches, or differs from, every value in an
// exact dictionary test. SQL's UNKNOWN condition selects ELSE (zero).
func (b *arrowFixedBinding) joinTextCase(meta *tableMeta, expr *Case) arrowFixedShape {
	if !b.joinExpressions || expr.Operand != nil || len(expr.Whens) != 1 {
		return arrowFixedShape{}
	}
	when := expr.Whens[0]
	yes, yok := when.Then.(*Literal)
	no, nok := expr.Else.(*Literal)
	if !yok || !nok || yes.Unknown || no.Unknown || yes.V.Null || no.V.Null ||
		!yes.V.T.Kind.isInteger() || !no.V.T.Kind.isInteger() || yes.V.I != 1 || no.V.I != 0 {
		return arrowFixedShape{}
	}
	var col columnMeta
	spec := arrowJoinTextCase{Op: "in"}
	stack := []Expr{when.When}
	separator := "OR"
	if root, ok := when.When.(*Binary); ok && !root.nested && root.Op == "AND" {
		spec.Op, separator = "not_in", "AND"
	}
	for len(stack) > 0 {
		test := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if t, ok := test.(*Binary); ok && !t.nested && t.Op == separator {
			if len(stack)+len(spec.Values)+2 > arrowMultiJoinTextSetLimit {
				return arrowFixedShape{}
			}
			stack = append(stack, t.R, t.L)
			continue
		}
		field, op, value, ok := arrowMultiJoinTextComparison(meta, test)
		if !ok || spec.Op == "in" && op != "eq" || spec.Op == "not_in" && op != "ne" ||
			len(spec.Values) > 0 && field != col {
			return arrowFixedShape{}
		}
		col = field
		spec.Values = append(spec.Values, value)
	}
	t, err := inferType(expr, meta.types(), nil)
	if err != nil || !t.Kind.isInteger() {
		return arrowFixedShape{}
	}
	if b.joinCases == nil {
		b.joinCases = make(map[int]arrowJoinCaseInput)
	}
	slot := len(b.fields)
	b.joinCases[slot] = arrowJoinCaseInput{column: col, spec: spec}
	// This slot can share a physical field with another slot while producing
	// a different type. Normal field lookup never deduplicates to this slot.
	b.fields = append(b.fields, "")
	width, scale := numericShape(t)
	b.spec.Scales = append(b.spec.Scales, &scale)
	return arrowFixedShape{&arrowFixedExpr{Op: "field", Field: &slot}, t.Kind, width, scale}
}
