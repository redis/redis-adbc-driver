// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestLocalJoinQ19PartDisjunction(t *testing.T) {
	t.Setenv(localJoinDisjunctionOption, "1")
	where := parseTestExpr(t, `(l_partkey=p_partkey AND p_brand='small' AND p_container IN ('box','case') AND p_size BETWEEN 1 AND 5)
		OR (l_partkey=p_partkey AND p_brand='large' AND p_container IN ('bag','crate') AND p_size BETWEEN 1 AND 10)`)
	bindCommonFixture(where)
	jp := commonJoinFixture()
	for i := range jp.items[1].base.Columns {
		c := &jp.items[1].base.Columns[i]
		c.Indexed, c.TagsChecked = true, true
	}
	jp.planPushdown(where)
	if jp.items[1].extra[0] != where {
		t.Fatal("original OR must remain a joined-row residual")
	}
	var predicate Expr
	for _, expr := range jp.items[1].pushed {
		if b, ok := expr.(*Binary); ok && b.localJoinDisjunction {
			predicate = b
			break
		}
	}
	if predicate == nil {
		t.Fatal("no bounded part-side disjunction was pushed")
	}
	part := jp.items[1].view()
	env := &evalEnv{types: part.types()}
	accepts := func(brand, container string, size int64) bool {
		t.Helper()
		env.row = map[string]Value{"p.p_brand": stringValue(brand), "p.p_container": stringValue(container), "p.p_size": intValue(typeInt32, size)}
		v, err := env.eval(predicate)
		if err != nil {
			t.Fatalf("part %q %q size %d: %v", brand, container, size, err)
		}
		got, _ := truthy(v)
		return got
	}
	for _, tc := range []struct {
		brand, container string
		size             int64
		want             bool
	}{{"small", "box", 3, true}, {"small", "bag", 3, false}, {"small", "box", 8, false}, {"large", "crate", 8, true}} {
		if accepted := accepts(tc.brand, tc.container, tc.size); accepted != tc.want {
			t.Fatalf("part %q %q size %d accepted %v, want %v", tc.brand, tc.container, tc.size, accepted, tc.want)
		}
	}
	e := &executor{}
	wp, err := e.planWhere(context.Background(), predicate, part, nil)
	if err != nil || strings.Count(wp.query, "@p_size:") != 2 || strings.Count(wp.query, "@p_container:") != 2 || wp.residual == nil {
		t.Fatalf("part-side disjunction did not reach the Search candidates with a recheck: %+v, %v", wp, err)
	}
	// Without an index for every arm term, preserve the safe equality union
	// and the complete predicate recheck rather than emitting a partial OR.
	for i := range part.Columns {
		if part.Columns[i].field() == "p_size" {
			part.Columns[i].Indexed = false
		}
	}
	wp, err = e.planWhere(context.Background(), predicate, part, nil)
	if err != nil || wp.query != "@p_brand:{small | large}" || wp.residual != predicate {
		t.Fatalf("unindexed range lost the safe union or full recheck: %+v, %v", wp, err)
	}
	missing := parseTestExpr(t, "(p_brand='b' AND p_size=1) OR l_shipmode='AIR'")
	bindCommonFixture(missing)
	if got := jp.localJoinDisjunctions(missing); len(got) != 0 {
		t.Fatal("relation was restricted despite an arm with no predicate on it")
	}
}

func TestQ19LocalJoinSearchRangeUnion(t *testing.T) {
	t.Setenv(localJoinDisjunctionOption, "1")
	sql, err := os.ReadFile("testdata/olap/tpch-q19.sql")
	if err != nil {
		t.Fatal(err)
	}
	stmts, err := ParseScript(string(sql))
	if err != nil {
		t.Fatal(err)
	}
	where := stmts[0].Stmt.(*SelectStmt).Where
	jp := commonJoinFixture()
	for i, name := range []string{"lineitem", "part"} {
		jp.items[i].alias, jp.items[i].prefix = name, name+"."
		for j := range jp.items[i].base.Columns {
			col := &jp.items[i].base.Columns[j]
			col.Indexed, col.TagsChecked = true, true
		}
	}
	e := &executor{cache: newExecCache()}
	e.pushScope([]relation{jp.items[0].rel(), jp.items[1].rel()}, "WHERE")
	err = e.bind(t.Context(), where)
	e.popScope()
	if err != nil {
		t.Fatal(err)
	}
	jp.planPushdown(where)
	if len(jp.items[1].extra) == 0 || jp.items[1].extra[0] != where {
		t.Fatal("the joined-row SQL residual was lost")
	}
	var baseline [2]wherePlan
	for _, gate := range []string{"0", "1"} {
		t.Setenv(localJoinSearchRangeUnionOption, gate)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
		for i, item := range jp.items {
			wp, err := e.planWhere(ctx, andAll(item.pushed), item.view(), nil)
			if err != nil || wp.none || wp.residual == nil {
				t.Fatalf("gate %s relation %s: invalid Search plan %+v, %v", gate, item.alias, wp, err)
			}
			if gate == "0" {
				baseline[i] = wp
				continue
			}
			if !reflect.DeepEqual(wp.residual, baseline[i].residual) {
				t.Fatalf("gate changed the SQL residual for %s", item.alias)
			}
			if i == 1 {
				if wp.query != baseline[i].query {
					t.Fatalf("different part filters were merged: %s", wp.query)
				}
				continue
			}
			const quantity = "@l_quantity:["
			if strings.Count(baseline[i].query, quantity) != 3 || strings.Count(wp.query, quantity) != 1 ||
				strings.Count(baseline[i].query, "@l_shipmode:")-strings.Count(wp.query, "@l_shipmode:") != 2 ||
				strings.Count(baseline[i].query, "@l_shipinstruct:")-strings.Count(wp.query, "@l_shipinstruct:") != 2 {
				t.Fatalf("old and new LINEITEM query shapes differ unexpectedly: %s / %s", baseline[i].query, wp.query)
			}
			term := wp.query[strings.Index(wp.query, quantity):]
			match := rangeTermPattern.FindStringSubmatch(term[:strings.IndexByte(term, ']')+1])
			if match == nil {
				t.Fatal("missing merged closed quantity interval")
			}
			lo, loOK := parseRangeBound(match[3], match[2] != "")
			hi, hiOK := parseRangeBound(match[5], match[4] != "")
			one, _ := parseRangeBound("1", false)
			thirty, _ := parseRangeBound("30", false)
			if !loOK || !hiOK || lo.excl || hi.excl || lo.cmp(one) != 0 || hi.cmp(thirty) != 0 {
				t.Fatalf("wrong bounds on merged quantity interval: %s", match[0])
			}
		}
		wantMerges, wantArms := int64(0), int64(0)
		if gate == "1" {
			wantMerges, wantArms = 1, 3
		}
		if metrics.localJoinSearchRangeMerges.Load() != wantMerges || metrics.localJoinSearchRangeInputArms.Load() != wantArms {
			t.Fatalf("incorrect emitted range metrics with gate %s", gate)
		}
	}
}

func TestMergeLocalJoinSearchRanges(t *testing.T) {
	tests := []struct {
		arms [][]string
		want []string
	}{
		{[][]string{{"@q:[10.0 20]", "@ship:{AIR}"}, {"@q:[1.0 11]", "@ship:{AIR}"},
			{"@q:[20.00 30]", "@ship:{AIR}"}}, []string{"@q:[1.0 30]", "@ship:{AIR}"}},
		{[][]string{{"@q:[1 11]", "@ship:{AIR}"}, {"@q:[10 20]", "@ship:{SHIP}"}}, nil},
		{[][]string{{"@q:[1 10]", "@ship:{AIR}"}, {"@q:[10.0001 20]", "@ship:{AIR}"}}, nil},
		{[][]string{{"@q:[1 10]", "@ship:{AIR}"}, {"@q:[(10 20]", "@ship:{AIR}"}}, nil},
		{[][]string{{"@q:[1 +inf]", "@ship:{AIR}"}, {"@q:[10 20]", "@ship:{AIR}"}}, nil},
		{[][]string{{"@q:[11 1]", "@ship:{AIR}"}, {"@q:[10 20]", "@ship:{AIR}"}}, nil},
		{[][]string{{"@q:[1 11]", "@ship:{AIR}"}, {"@other:[10 20]", "@ship:{AIR}"}}, nil},
		{[][]string{{"@q:[1 11]", "@y:[3 4]"}, {"@q:[10 20]", "@y:[3 4]"}}, nil},
	}
	for _, tc := range tests {
		got, ok := mergeLocalJoinSearchRanges(tc.arms)
		if ok != (tc.want != nil) || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("mergeLocalJoinSearchRanges(%v) = %v, %v; want %v", tc.arms, got, ok, tc.want)
		}
	}
}

func commonJoinFixture() *joinPlan {
	return &joinPlan{items: []*joinItem{
		{prefix: "l.", base: &tableMeta{Columns: []columnMeta{
			{Name: "l_partkey", Type: typeInt64}, {Name: "l_quantity", Type: decimalType(15, 2)},
			{Name: "l_shipmode", Type: typeString}, {Name: "l_shipinstruct", Type: typeString},
		}}},
		{prefix: "p.", kind: "CROSS", base: &tableMeta{Columns: []columnMeta{
			{Name: "p_partkey", Type: typeInt64}, {Name: "p_brand", Type: typeString},
			{Name: "p_container", Type: typeString}, {Name: "p_size", Type: typeInt32},
		}}},
	}}
}

func bindCommonFixture(expr Expr) {
	walkExpr(expr, func(e Expr) {
		if c, ok := e.(*ColumnRef); ok {
			if strings.HasPrefix(c.Name, "l_") {
				c.Name = "l." + c.Name
			} else if strings.HasPrefix(c.Name, "p_") {
				c.Name = "p." + c.Name
			}
		}
	})
}

func TestJoinCommonQ19Plan(t *testing.T) {
	sql, err := os.ReadFile("testdata/olap/tpch-q19.sql")
	if err != nil {
		t.Fatal(err)
	}
	stmts, err := ParseScript(string(sql))
	if err != nil {
		t.Fatal(err)
	}
	where := stmts[0].Stmt.(*SelectStmt).Where
	bindCommonFixture(where)
	jp := commonJoinFixture()
	jp.planPushdown(where)
	var equality bool
	for _, e := range jp.items[1].extra {
		b, ok := e.(*Binary)
		equality = equality || (ok && b.Op == "=" && exprEqual(b.L, &ColumnRef{Name: "p.p_partkey"}) && exprEqual(b.R, &ColumnRef{Name: "l.l_partkey"}))
	}
	if !equality {
		t.Fatal("Q19's common equality must be exposed to hash-join key discovery")
	}
	if len(jp.items[0].pushed) != 2 {
		t.Fatalf("ship-mode and ship-instruction filters: got %d pushed conditions", len(jp.items[0].pushed))
	}
	if jp.items[1].extra[0] != where {
		t.Fatal("original OR must remain an exact residual")
	}
	jp.items[0].nullable = true
	jp.planPushdown(where)
	if len(jp.items[0].pushed) != 0 || len(jp.items[1].extra) != 0 {
		t.Fatal("common WHERE conditions crossed a null-supplying join boundary")
	}
}

func TestJoinCommonSafety(t *testing.T) {
	for _, tail := range []string{
		"random() > 0.5", "1 / 0 = 1", "CAST(p_brand AS INTEGER) = 1",
		"EXISTS(SELECT 1)", "l_quantity = 'invalid'", "l_quantity = $1",
	} {
		expr := parseTestExpr(t, "(p_partkey=l_partkey AND p_size=1) OR (p_partkey=l_partkey AND "+tail+")")
		bindCommonFixture(expr)
		if got := commonJoinFixture().pushdownConjuncts(expr); len(got) != 1 || got[0] != expr {
			t.Errorf("unsafe OR extracted conditions for %s", tail)
		}
	}
	expr := parseTestExpr(t, "(p_partkey=l_partkey AND p_size=1) OR p_size=2")
	bindCommonFixture(expr)
	// The join equality is absent from one branch and must not be extracted.
	// Both branches do restrict p_size to literals, which implies exactly the
	// disjunction p_size=1 OR p_size=2 (and nothing else).
	got := commonJoinFixture().pushdownConjuncts(expr)
	if len(got) != 2 || got[0] != expr {
		t.Fatalf("extracted %d conditions, want the OR and one implied list", len(got))
	}
	implied, ok := got[1].(*Binary)
	if col, isList := literalDisjunctionColumn(implied); !ok || !isList || implied.Op != "OR" || !strings.HasSuffix(col, "p_size") {
		t.Fatal("equality absent from one OR branch was extracted")
	}
}

func TestJoinCommonResults(t *testing.T) {
	// Duplicate keys, NULL join keys, NULL filter values and unmatched outer rows.
	const with = "WITH a(k,v) AS (VALUES (1,1),(1,1),(2,2),(3,NULL),(NULL,1)), " +
		"b(k,v) AS (VALUES (1,1),(2,2),(4,4),(NULL,1)) "
	for _, tc := range []struct{ query, want string }{
		{"SELECT a.k,b.k FROM a,b WHERE (a.k=b.k AND a.v=1) OR (a.k=b.k AND b.v=2) ORDER BY a.k", "1|1\n1|1\n2|2"},
		{"SELECT a.k,b.k FROM a LEFT JOIN b ON a.k=b.k WHERE (a.v=1 AND b.v=1) OR (a.v=1 AND b.v=2) ORDER BY a.k", "1|1\n1|1"},
		{"SELECT a.k,b.k FROM a FULL JOIN b ON a.k=b.k WHERE (a.v=1 AND b.v=1) OR (a.v=1 AND b.v=2) ORDER BY a.k", "1|1\n1|1"},
	} {
		if got := memQuery(with + tc.query); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.query, got, tc.want)
		}
	}
}

// An IN list implies only itself. Before, each level of its OR chain added
// one more copy of the list, so a 1,000-value list in a join returned about
// 1,000 conjuncts and planned in time cubic in its length (about 2 s). A
// list inside another OR still implies its column's values (Q7, Q19).
func TestImpliedJoinConjunctsInListIsItself(t *testing.T) {
	ref := &ColumnRef{Name: "l.l_partkey"}
	var list Expr
	for i := range 2000 {
		eq := &Binary{Op: "=", L: ref, R: &Literal{V: intValue(typeInt64, int64(i))}}
		if list == nil {
			list = eq
		} else {
			list = &Binary{Op: "OR", L: list, R: eq}
		}
	}
	if got := impliedJoinConjuncts(list); len(got) != 1 || got[0] != list {
		t.Fatalf("IN list implied %d conjuncts, want only itself", len(got))
	}
	if got := commonJoinFixture().pushdownConjuncts(list); len(got) != 1 || got[0] != list {
		t.Fatalf("IN list pushed %d conjuncts, want only itself", len(got))
	}
	expr := parseTestExpr(t, "(p_partkey=l_partkey AND p_size IN (1, 2)) OR (p_partkey=l_partkey AND p_size IN (3, 4))")
	bindCommonFixture(expr)
	var join, sizes bool
	for _, c := range commonJoinFixture().pushdownConjuncts(expr)[1:] {
		b, _ := c.(*Binary)
		join = join || b != nil && b.Op == "=" && exprEqual(b.L, &ColumnRef{Name: "p.p_partkey"})
		col, ok := literalDisjunctionColumn(c)
		sizes = sizes || ok && col == "p.p_size"
	}
	if !join || !sizes {
		t.Fatalf("common equality %v, implied p_size list %v", join, sizes)
	}
}
