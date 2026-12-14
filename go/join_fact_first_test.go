// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"testing"
)

func factFirstFixture() *joinPlan {
	orders := &tableMeta{Name: "orders", Columns: []columnMeta{
		{Name: "id", Type: typeInt64, Indexed: true}, {Name: "cust", Type: typeInt64, Indexed: true},
		{Name: "note", Type: typeString}, {Name: "region", Type: typeString, Indexed: true}}}
	customers := &tableMeta{Name: "customers", Columns: []columnMeta{
		{Name: "cid", Type: typeInt64, Indexed: true}, {Name: "plain", Type: typeInt64}, {Name: "region", Type: typeString, Indexed: true}}}
	return &joinPlan{items: []*joinItem{{alias: "o", base: orders, prefix: "o."}, {alias: "c", base: customers, prefix: "c."}}}
}

func eqInt(col string, v int64) Expr {
	return &Binary{Op: "=", L: &ColumnRef{Name: col}, R: &Literal{V: intValue(typeInt64, v)}}
}

func orAll(xs ...Expr) Expr {
	out := xs[0]
	for _, x := range xs[1:] {
		out = &Binary{Op: "OR", L: out, R: x}
	}
	return out
}

// Only a key set on an indexed fact column admits the candidate count: one
// equality, or an equality on one column in every operand of an OR (IN lists
// and row IN lists), of at most keyTagUnionTermsMax keys, the longest union a
// literal IN list may push on RAM (longKeyUnionQuery).
func TestFactKeySetShapes(t *testing.T) {
	view := factFirstFixture().items[0].view()
	and := func(l, r Expr) Expr { return &Binary{Op: "AND", L: l, R: r} }
	lt := &Binary{Op: "<", L: &ColumnRef{Name: "o.id"}, R: &Literal{V: intValue(typeInt64, 5)}}
	long := make([]Expr, keyTagUnionTermsMax+1)
	for i := range long {
		long[i] = eqInt("o.id", int64(i))
	}
	for name, tt := range map[string]struct {
		filter Expr
		want   bool
	}{
		"equality":          {eqInt("o.id", 5), true},
		"flipped equality":  {&Binary{Op: "=", L: &Literal{V: intValue(typeInt64, 5)}, R: &ColumnRef{Name: "o.id"}}, true},
		"in list":           {orAll(eqInt("o.id", 1), eqInt("o.id", 2), eqInt("o.id", 3)), true},
		"row in list":       {orAll(and(eqInt("o.id", 1), eqInt("o.cust", 2)), and(eqInt("o.cust", 4), eqInt("o.id", 3))), true},
		"conjunct":          {and(lt, eqInt("o.cust", 3)), true},
		"maxUnionTerms":     {orAll(long[:maxUnionTerms]...), true},
		"over maxUnionTerm": {orAll(long[:maxUnionTerms+1]...), true},
		"keyTagUnionTerms":  {orAll(long[:keyTagUnionTermsMax]...), true},
		"over keyTagUnion":  {orAll(long...), false},
		"range":             {lt, false},
		"two columns":       {orAll(eqInt("o.id", 1), eqInt("o.cust", 2)), false},
		"unindexed":         {&Binary{Op: "=", L: &ColumnRef{Name: "o.note"}, R: &Literal{V: stringValue("x")}}, false},
		"column equality":   {&Binary{Op: "=", L: &ColumnRef{Name: "o.id"}, R: &ColumnRef{Name: "o.cust"}}, false},
		"not equal":         {&Binary{Op: "<>", L: &ColumnRef{Name: "o.id"}, R: &Literal{V: intValue(typeInt64, 5)}}, false},
	} {
		if got := factKeySet([]Expr{tt.filter}, view); got != tt.want {
			t.Errorf("%s: factKeySet %v, want %v", name, got, tt.want)
		}
	}
	if factKeySet(nil, view) {
		t.Error("no filters: a key set")
	}
}

// factKeyDemand filters a dimension by the fact rows' distinct non-NULL keys:
// a row of another key does not pass, no keys is FALSE, and an over-limit,
// mistyped, unindexed or non-integer column leaves the dimension unfiltered.
// A snowflake branch's root gets the filter.
func TestFactKeyDemandFiltersDimensions(t *testing.T) {
	ctx := context.Background()
	e := &executor{}
	row := func(cust Value) map[string]Value {
		return map[string]Value{"o.cust": cust, "o.region": stringValue("r")}
	}
	null := Value{T: typeInt64, Null: true}
	demand := func(dim starDimension, facts []map[string]Value) (*starShape, *joinPlan) {
		t.Helper()
		jp := factFirstFixture()
		shape := &starShape{fact: 0, filters: map[int][]Expr{}, dims: []starDimension{dim}}
		// Without a store no column has a TAG key mirror: every column
		// admits demandTermLimit keys (factKeyColumnLimit).
		limit, err := e.factKeyLimit(ctx, shape, jp)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{true: maxUnionTerms, false: 0}[dim.dimCols[0] == "c.cid"]; limit != want {
			t.Fatalf("%v: factKeyLimit %d, want %d", dim.dimCols, limit, want)
		}
		if _, err := e.factKeyDemand(ctx, shape, jp, facts); err != nil {
			t.Fatal(err)
		}
		return shape, jp
	}
	cid := starDimension{item: 1, factCols: []string{"o.cust"}, dimCols: []string{"c.cid"}, unfiltered: true}
	facts := []map[string]Value{row(intValue(typeInt64, 7)), row(null), row(intValue(typeInt64, 9)), row(intValue(typeInt64, 7))}
	shape, _ := demand(cid, facts)
	if len(shape.filters[1]) != 1 || !shape.dims[0].factKeyed || shape.dims[0].unfiltered {
		t.Fatalf("filters %v, dimension %+v", shape.filters[1], shape.dims[0])
	}
	or, ok := shape.filters[1][0].(*Binary)
	if !ok || or.Op != "OR" || !or.keyDemand {
		t.Fatalf("demand %v is not a key demand union", shape.filters[1][0])
	}
	env := e.newEnv(ctx, factFirstFixture().items[1].view().types(), nil)
	for k, want := range map[int64]bool{7: true, 9: true, 8: false} {
		env.row = map[string]Value{"c.cid": intValue(typeInt64, k)}
		v, err := env.eval(shape.filters[1][0])
		if err != nil || v.Null || (v.I != 0) != want {
			t.Fatalf("cid %d: %v %v, want %v", k, v, err, want)
		}
	}

	shape, _ = demand(cid, []map[string]Value{row(null)})
	if f := shape.filters[1]; len(f) != 1 {
		t.Fatalf("NULL keys only: %v", f)
	} else if l, ok := f[0].(*Literal); !ok || l.V.I != 0 {
		t.Fatalf("NULL keys only: %v, want FALSE", f[0])
	}

	var many []map[string]Value
	for i := range maxUnionTerms + 1 {
		many = append(many, row(intValue(typeInt64, int64(i))))
	}
	for name, tt := range map[string]struct {
		dim   starDimension
		facts []map[string]Value
	}{
		"over limit": {cid, many},
		"mistyped":   {cid, []map[string]Value{row(intValue(typeInt32, 7))}},
		"missing":    {cid, []map[string]Value{{}}},
		"unindexed":  {starDimension{item: 1, factCols: []string{"o.cust"}, dimCols: []string{"c.plain"}}, facts},
		"string key": {starDimension{item: 1, factCols: []string{"o.region"}, dimCols: []string{"c.region"}}, facts},
	} {
		shape, _ := demand(tt.dim, tt.facts)
		if len(shape.filters[1]) != 0 || shape.dims[0].factKeyed {
			t.Errorf("%s: filters %v", name, shape.filters[1])
		}
	}

	root := &joinItem{alias: "c", base: factFirstFixture().items[1].base, prefix: "c."}
	branch := cid
	branch.branch = &joinPlan{items: []*joinItem{root, {alias: "n", base: &tableMeta{Name: "nation"}, prefix: "n."}}}
	branch.branchItems = []int{1, 2}
	shape, _ = demand(branch, facts)
	if len(shape.filters[1]) != 0 || len(root.pushed) != 1 || !shape.dims[0].factKeyed {
		t.Fatalf("branch root pushed %v, filters %v", root.pushed, shape.filters[1])
	}
}

// The candidates a keyed fact may have to be read first grow with the keys
// its dimensions admit: factFirstRows per maxUnionTerms keys.
func TestFactFirstLimitScalesWithKeys(t *testing.T) {
	if got := factFirstLimit(maxUnionTerms); got != factFirstRows {
		t.Errorf("maxUnionTerms keys: %d, want factFirstRows %d", got, factFirstRows)
	}
	if got, want := factFirstLimit(keyTagUnionTermsMax), factFirstRows*keyTagUnionTermsMax/maxUnionTerms; got != want || got < 65536 {
		t.Errorf("keyTagUnionTermsMax keys: %d, want %d (at least 65,536)", got, want)
	}
	old := factFirstRows
	defer func() { factFirstRows = old }()
	factFirstRows = 64
	if got := factFirstLimit(maxUnionTerms); got != 64 {
		t.Errorf("lowered limit: %d, want 64", got)
	}
}

// Up to the short limit the fact's keys are a key demand, which unionTerm
// limits to demandTermLimit. More are the OR of a literal IN list: unionTerm
// may push it on a TAG key mirror (longKeyUnionQuery), and a residual probes
// its hash set (literalInList). Either way it keeps exactly the keys' rows.
func TestFactKeysExprLongIsLiteralList(t *testing.T) {
	ctx := context.Background()
	e := &executor{}
	values := func(n int) map[string]Value {
		out := map[string]Value{}
		for i := range n {
			v := intValue(typeInt64, int64(2*i))
			k, _ := joinKey(v)
			out[k] = v
		}
		return out
	}
	env := e.newEnv(ctx, factFirstFixture().items[1].view().types(), nil)
	for _, n := range []int{3, maxUnionTerms, maxUnionTerms + 1, 3 * maxUnionTerms} {
		x := factKeysExpr("c.cid", values(n), maxUnionTerms)
		or, ok := x.(*Binary)
		if !ok || or.Op != "OR" || or.keyDemand != (n <= maxUnionTerms) {
			t.Fatalf("%d keys: %T keyDemand %v, want %v", n, x, ok && or.keyDemand, n <= maxUnionTerms)
		}
		if col, list := literalDisjunctionColumn(x); !list || col != "c.cid" {
			t.Fatalf("%d keys: literal list %v on %q", n, list, col)
		}
		if n > maxUnionTerms {
			if _, _, ok := literalInList(or); !ok {
				t.Fatalf("%d keys: not a literal IN list", n)
			}
		}
		for k, want := range map[int64]bool{0: true, int64(2*n - 2): true, 1: false, int64(2 * n): false} {
			env.row = map[string]Value{"c.cid": intValue(typeInt64, k)}
			v, err := env.eval(x)
			if err != nil || v.Null || (v.I != 0) != want {
				t.Fatalf("%d keys, cid %d: %v %v, want %v", n, k, v, err, want)
			}
		}
	}
}
