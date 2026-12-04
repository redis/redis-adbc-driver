// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

// walkedSnowflakeParallelPredicate is snowflakeParallelPredicate as it was
// before snowflakeParallelCheck: it walks every subtree it recurses into to
// test its constness, which is quadratic in a left-deep chain.
func walkedSnowflakeParallelPredicate(x Expr) bool {
	if x == nil {
		return true
	}
	if isConstant(x) {
		subquery := false
		walkExpr(x, func(n Expr) {
			if _, ok := n.(*Subquery); ok {
				subquery = true
			}
		})
		if !subquery {
			return true
		}
	}
	switch v := x.(type) {
	case *Unary:
		return v.Op == "NOT" && walkedSnowflakeParallelPredicate(v.X)
	case *Binary:
		switch v.Op {
		case "AND", "OR", "=", "!=", "<>", "<", "<=", ">", ">=":
			return walkedSnowflakeParallelPredicate(v.L) && walkedSnowflakeParallelPredicate(v.R)
		}
	case *Func:
		if v.Name == "LIKE" || v.Name == "ILIKE" {
			for _, a := range v.Args {
				if !walkedSnowflakeParallelPredicate(a) {
					return false
				}
			}
			return true
		}
	}
	return parallelPredicate(x)
}

// The bottom-up check gives the walked check's answer for every combination
// of leaves, unary and binary operators, to three levels.
func TestSnowflakeParallelPredicateMatchesWalkedCheck(t *testing.T) {
	col := &ColumnRef{Name: "l.l_shipdate"}
	date := &Cast{X: &Literal{V: stringValue("1995-03-15"), Unknown: true}, T: ColType{Kind: KindDate}}
	leaves := []Expr{
		nil,
		col,
		&ColumnRef{Name: "o.o_orderdate", Outer: 1},
		&Literal{V: Value{T: ColType{Kind: KindInt64}, I: 7}},
		date,
		&Cast{X: col, T: ColType{Kind: KindDate}},
		&Subquery{Kind: SubqueryExists, Select: &SelectStmt{}},
		&Subquery{Kind: SubqueryExists, Select: &SelectStmt{}, correlated: true},
		&Func{Name: "LIKE", Args: []Expr{&ColumnRef{Name: "p.p_name"}, &Literal{V: stringValue("%green%")}}},
		&Func{Name: "LIKE", Args: []Expr{&Literal{V: stringValue("a")}, &Literal{V: stringValue("%")}}},
		&Func{Name: "LIKE", Args: []Expr{col, &Subquery{Kind: SubqueryScalar, Select: &SelectStmt{}}}},
		&Func{Name: "ABS", Args: []Expr{col}},
		&Func{Name: "ABS", Args: []Expr{&Literal{V: Value{T: ColType{Kind: KindInt64}, I: -1}}}},
		&Func{Name: "RANDOM"},
		&IsNull{X: col},
	}
	unary := []string{"NOT", "-"}
	binary := []string{"AND", "OR", "=", "<>", "<", ">=", "+", "||"}
	level := append([]Expr{}, leaves...)
	for _, op := range unary {
		for _, x := range leaves {
			level = append(level, &Unary{Op: op, X: x})
		}
	}
	var all []Expr
	for _, op := range binary {
		for _, l := range level {
			for _, r := range level {
				all = append(all, &Binary{Op: op, L: l, R: r})
			}
		}
	}
	// A third level over a sample of the second.
	for i := 0; i+1 < len(all); i += 97 {
		all = append(all, &Binary{Op: "AND", L: all[i], R: all[i+1]}, &Binary{Op: "OR", L: all[i+1], R: all[i]},
			&Unary{Op: "NOT", X: all[i]}, &Unary{Op: "-", X: all[i]})
	}
	all = append(all, level...)
	trueCount := 0
	for _, x := range all {
		want := walkedSnowflakeParallelPredicate(x)
		if got := snowflakeParallelPredicate(x); got != want {
			t.Fatalf("%s: got %v, want %v", fmt.Sprintf("%#v", x), got, want)
		}
		if want {
			trueCount++
		}
	}
	if trueCount == 0 || trueCount == len(all) {
		t.Fatalf("%d of %d expressions admitted; the corpus must have both answers", trueCount, len(all))
	}
}

// TPC-H Q9's fact predicate holds a key demand on l_partkey: a left-deep OR
// of 10,664 equalities. The walked check took about a second for it (and
// about four for 20,000 terms), on the statement goroutine; the bottom-up
// check walks it once.
func TestSnowflakeParallelPredicateIsLinearInALongKeyDemand(t *testing.T) {
	values := map[string]Value{}
	for i := 0; i < 20_000; i++ {
		values[strconv.Itoa(i*18)] = Value{T: ColType{Kind: KindInt64}, I: int64(i * 18)}
	}
	filter := &Binary{Op: ">", L: &ColumnRef{Name: "l.l_quantity"}, R: &Literal{V: Value{T: ColType{Kind: KindInt64}, I: 0}}}
	predicate := andAll([]Expr{filter, keyDemandExpr("l.l_partkey", values)})
	start := time.Now()
	if !snowflakeParallelPredicate(predicate) {
		t.Fatal("a key demand was refused")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("checking a 20,000-key demand took %v", took)
	}
}
