// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// orTestMeta has TPC-DS store_sales-like columns: indexed integers q and d,
// indexed decimals p and c, and an unindexed double n.
func orTestMeta() *tableMeta {
	dec := ColType{Kind: KindDecimal, Precision: 7, Scale: 2}
	return &tableMeta{Schema: defaultSchema, Name: "t", Columns: []columnMeta{
		{Name: "q", Type: typeInt32, Indexed: true},
		{Name: "p", Type: dec, Indexed: true},
		{Name: "c", Type: dec, Indexed: true},
		{Name: "d", Type: typeInt32, Indexed: true},
		{Name: "n", Type: typeFloat64},
	}}
}

func orPlan(t *testing.T, where string) wherePlan {
	t.Helper()
	parsed, err := ParseScript("SELECT 1 FROM t WHERE " + where)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
	e := &executor{}
	wp, err := e.planWhere(context.Background(), parsed[0].Stmt.(*SelectStmt).Where, orTestMeta(), nil)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
	return wp
}

// TestOrPushdownUnion: an OR whose every disjunct is a conjunction of
// indexable comparisons, over different columns, is a Search union of
// their intersections (decimal bounds keep the column's scale, as every
// decimal term does) (TPC-DS Q28: 1.3% of store_sales, against 4.8% for
// its quantity range alone). The whole OR is re-checked on the rows.
func TestOrPushdownUnion(t *testing.T) {
	for _, c := range []struct {
		where string
		want  []string // substrings of the query, in order
	}{
		{"q BETWEEN 0 AND 5 AND (p BETWEEN 8 AND 8+10 OR c BETWEEN 459 AND 459+1000 OR d BETWEEN 57 AND 57+20)",
			[]string{"@q:[0 5] ((@p:[8.00 18.00]) | (@c:[459.00 1459.00]) | (@d:[57 77]))"}},
		{"(q = 1 AND p > 2) OR d = 3", []string{"((@q:[1 1] @p:[(2.00 +inf]) | (@d:[3 3]))"}},
		{"p = 1 OR c < 4", []string{"((@p:[1.00 1.00]) | (@c:[-inf (4.00]))"}},
	} {
		wp := orPlan(t, c.where)
		at := 0
		for _, s := range c.want {
			i := strings.Index(wp.query[at:], s)
			if i < 0 {
				t.Fatalf("%s: query %q lacks %q", c.where, wp.query, s)
			}
			at += i + len(s)
		}
		if wp.residual == nil {
			t.Fatalf("%s: the OR is not re-checked on the rows", c.where)
		}
	}
}

// An OR with any disjunct the index cannot answer stays a residual, and a
// same-column OR keeps its existing union (unionTerm).
func TestOrPushdownKeepsUnsafeDisjunctions(t *testing.T) {
	for _, c := range []struct{ where, query string }{
		{"p = 1 OR n = 2", "*"},
		{"p = 1 OR q + 1 > 3", "*"},
		{"p = 1 OR NOT (c = 2)", "*"},
		{"q = 1 AND (p = 1 OR n = 2)", "@q:[1 1]"},
		{"q = 1 OR q = 2", "(@q:[1 1] | @q:[2 2])"},
		// A row comparison is written as such an OR; keyset pagination
		// keeps its one range on the first item (keysetBound).
		{"(q, d) > (1, 3)", "@q:[1 +inf]"},
		{"(q, d) <= (1, 3)", "@q:[-inf 1]"},
	} {
		wp := orPlan(t, c.where)
		if wp.query != c.query {
			t.Errorf("%s: query %q, want %q", c.where, wp.query, c.query)
		}
		if wp.residual == nil && c.query == "*" {
			t.Errorf("%s: no residual", c.where)
		}
	}
	// Like unionTerm, at most maxUnionTerms disjuncts: a longer literal row
	// IN list is read whole and probes its hash set (TestSQLRowValueScale).
	var rows []string
	for i := 0; i <= maxUnionTerms; i++ {
		rows = append(rows, fmt.Sprintf("(%d, %d)", i, i))
	}
	where := "(q, d) IN (" + strings.Join(rows, ", ") + ")"
	if wp := orPlan(t, where); wp.query != "*" || wp.residual == nil {
		t.Errorf("row IN list of %d rows: query %.80q…, residual %v; want \"*\" and a residual", len(rows), wp.query, wp.residual != nil)
	}
}

// A BETWEEN is two half-open ranges of one field; on a Flex disk index each
// walks most of the field's entries before they are intersected (TPC-DS
// Q28's union: 12 s of Search per subquery, against 1.5 s merged).
// mergeRangeTerms intersects a conjunction's ranges of the same field.
func TestMergeRangeTerms(t *testing.T) {
	for _, c := range []struct{ in, out []string }{
		{[]string{"@q:[0 +inf]", "@q:[-inf 5]"}, []string{"@q:[0 5]"}},
		{[]string{"@p:[(8.00 +inf]", "@x:{a}", "@p:[-inf (18.00]"}, []string{"@p:[(8.00 (18.00]", "@x:{a}"}},
		{[]string{"@q:[1 +inf]", "@q:[(1 +inf]"}, []string{"@q:[(1 +inf]"}},
		{[]string{"@q:[-inf 5]", "@q:[-inf (5]", "@q:[2 9]"}, []string{"@q:[2 (5]"}},
		{[]string{"@q:[0.10 +inf]", "@q:[-inf 0.100000000000000000001]"}, []string{"@q:[0.10 0.100000000000000000001]"}},
		// An empty intersection keeps its terms: Search answers it as they are.
		{[]string{"@q:[6 +inf]", "@q:[-inf 5]"}, []string{"@q:[6 +inf]", "@q:[-inf 5]"}},
		{[]string{"@q:[5 5]", "@q:[(5 +inf]"}, []string{"@q:[5 5]", "@q:[(5 +inf]"}},
		// Anything but a plain range passes through.
		{[]string{"(@q:[1 1] | @q:[2 2])", "@q:[0 +inf]", "-@q:[3 3]"}, []string{"(@q:[1 1] | @q:[2 2])", "@q:[0 +inf]", "-@q:[3 3]"}},
	} {
		if got := mergeRangeTerms(c.in); !reflect.DeepEqual(got, c.out) {
			t.Errorf("%q: got %q, want %q", c.in, got, c.out)
		}
	}
}
