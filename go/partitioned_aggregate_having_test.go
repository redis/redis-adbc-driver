// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "testing"

// The partitioned aggregate filters merged groups by HAVING once each, as the
// serial aggregate does: aggregates, constants, comparisons, logic and
// arithmetic, and uncorrelated scalar subqueries, which a statement evaluates
// once (TPC-DS Q44). Other expressions keep the serial aggregate.
func TestTupleHavingExprAdmits(t *testing.T) {
	avg := &Func{Name: "AVG", Args: []Expr{&ColumnRef{Name: "v"}}}
	aggs := []*Func{avg}
	scalar := &Subquery{Kind: SubqueryScalar, Select: &SelectStmt{}}
	lit := &Literal{V: intValue(typeInt64, 1)}
	for _, c := range []struct {
		name string
		x    Expr
		ok   bool
	}{
		{"none", nil, true},
		{"comparison", &Binary{Op: ">", L: avg, R: lit}, true},
		{"Q44", &Binary{Op: ">", L: avg, R: &Binary{Op: "*", L: lit, R: scalar}}, true},
		{"negated", &Unary{Op: "NOT", X: &Binary{Op: "<", L: &Unary{Op: "-", X: avg}, R: lit}}, true},
		{"correlated", &Binary{Op: ">", L: avg, R: &Subquery{Kind: SubqueryScalar, Select: &SelectStmt{}, correlated: true}}, false},
		{"exists", &Subquery{Kind: SubqueryExists, Select: &SelectStmt{}}, false},
		{"column", &Binary{Op: ">", L: &ColumnRef{Name: "v"}, R: lit}, false},
		{"function", &Binary{Op: ">", L: &Func{Name: "RANDOM"}, R: lit}, false},
		{"other aggregate", &Binary{Op: ">", L: &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "v"}}}, R: lit}, false},
	} {
		if got := tupleHavingExpr(c.x, aggs); got != c.ok {
			t.Errorf("%s: tupleHavingExpr = %v, want %v", c.name, got, c.ok)
		}
	}
}
