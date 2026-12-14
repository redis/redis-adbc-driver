// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func heldTestRelation() ([]resultColumn, [][]Value) {
	cols := []resultColumn{{Name: "k", Type: typeInt64}, {Name: "s", Type: typeString}, {Name: "k", Type: ColType{Kind: KindDecimal, Precision: 10, Scale: 2}}}
	rows := [][]Value{
		{intValue(typeInt64, 1), stringValue("a"), decimalValue(big.NewInt(1250), 10, 2)},
		{nullValue(typeInt64), stringValue(string([]byte{'x', 0, 'y'})), nullValue(cols[2].Type)},
		{intValue(typeInt64, 3), nullValue(typeString)}, // a row without its last value
		{},
	}
	return cols, rows
}

// A held relation's maps are memTable's, built once and shared; until then
// its rows stay positional, and memLen does not build them.
func TestHeldMemTableMatchesMemTable(t *testing.T) {
	cols, rows := heldTestRelation()
	want, err := memTable("t", cols, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	held, err := heldMemTable("t", cols, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	if held.mem != nil || held.memLen() != len(rows) {
		t.Fatalf("held relation: mem %v, memLen %d", held.mem, held.memLen())
	}
	if _, _, ok := held.memPos.positional(); !ok {
		t.Fatal("memLen built the maps")
	}
	if !reflect.DeepEqual(held.Columns, want.Columns) || !reflect.DeepEqual(held.memRows(), want.memRows()) {
		t.Fatalf("held rows %v\nwant %v", held.memRows(), want.memRows())
	}
	if _, ok := held.memRows()[1]["s"]; !ok || !strings.Contains(held.memRows()[1]["s"].S, "\x00") {
		t.Fatal("fixture lost its NUL byte")
	}
	if _, _, ok := held.memPos.positional(); ok {
		t.Fatal("rows still positional after memRows")
	}
	if a, b := held.memRows(), held.memRows(); &a[0] != &b[0] {
		t.Fatal("maps built twice")
	}
	// setMem replaces held rows.
	copy := *held
	copy.setMem(nil)
	if copy.memRows() != nil || copy.memLen() != 0 || held.memLen() != len(rows) {
		t.Fatal("setMem did not replace the held rows of its copy alone")
	}

	// Concurrent readers share one build.
	held, _ = heldMemTable("t", cols, rows, nil)
	var wg sync.WaitGroup
	got := make([][]map[string]Value, 8)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				held.memPos.positional()
			}
			got[i] = held.memRows()
		}(i)
	}
	wg.Wait()
	for _, g := range got {
		if &g[0] != &got[0][0] || !reflect.DeepEqual(g, want.memRows()) {
			t.Fatal("concurrent readers did not share one build")
		}
	}
}

// Column aliases rename held rows by their names alone; once built, the
// maps are renamed as before.
func TestHeldMemTableRename(t *testing.T) {
	cols, rows := heldTestRelation()
	for _, built := range []bool{false, true} {
		eager, _ := memTable("t", cols, rows, nil)
		want, err := renameColumns(eager, "x", []string{"a", "a"})
		if err != nil {
			t.Fatal(err)
		}
		held, _ := heldMemTable("t", cols, rows, nil)
		if built {
			held.memRows()
		}
		got, err := renameColumns(held, "x", []string{"a", "a"})
		if err != nil {
			t.Fatal(err)
		}
		if (got.memPos != nil) == built {
			t.Fatalf("built %v: renamed relation positional %v", built, got.memPos != nil)
		}
		if !reflect.DeepEqual(got.Columns, want.Columns) || !reflect.DeepEqual(got.memRows(), want.memRows()) {
			t.Fatalf("built %v: renamed %v\nwant %v", built, got.memRows(), want.memRows())
		}
	}
}

// transientMemRows writes every row into one scratch map: past the first
// row, a row costs no allocation.
func TestTransientMemRowsAllocations(t *testing.T) {
	cols := []resultColumn{{Name: "n", Type: typeString}, {Name: "y", Type: typeInt64}, {Name: "v", Type: ColType{Kind: KindDecimal, Precision: 12, Scale: 2}}}
	allocs := func(n int) float64 {
		rows := make([][]Value, n)
		for i := range rows {
			rows[i] = []Value{stringValue("n"), intValue(typeInt64, int64(i)), decimalValue(big.NewInt(int64(i)), 12, 2)}
		}
		meta, err := heldMemTable("t", cols, rows, nil)
		if err != nil {
			t.Fatal(err)
		}
		e := &executor{cache: newExecCache()}
		req := scanRequest{meta: meta}
		seen := 0
		a := testing.AllocsPerRun(5, func() {
			if handled, err := e.transientMemRows(context.Background(), req, nil, func(row map[string]Value) error {
				if len(row) == 3 {
					seen++
				}
				return nil
			}); !handled || err != nil {
				t.Fatal(handled, err)
			}
		})
		if seen != 6*n {
			t.Fatalf("saw %d full rows, want %d", seen, 6*n)
		}
		return a
	}
	if small, large := allocs(64), allocs(4096); large != small {
		t.Fatalf("allocations grow with rows: %v for 64 rows, %v for 4096", small, large)
	}
}

// transientAggregateRun runs q over the snowflake fixture with transient
// aggregate rows on or off. It returns the rows, the plan's diagnostics
// marker and the plan.
func transientAggregateRun(t *testing.T, q string, transient bool) ([]string, map[string]any, *selectPlan, error) {
	t.Helper()
	old := testNoTransientAggregate
	testNoTransientAggregate = !transient
	defer func() { testNoTransientAggregate = old }()
	ps, err := ParseScript(snowflakeFixture() + q)
	if err != nil {
		t.Fatal(err)
	}
	e := &executor{cache: newExecCache(), diagnostics: &executionDiagnostics{}}
	p, err := e.planSelect(context.Background(), ps[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.runSelect(context.Background(), p, nil)
	var marker map[string]any
	if raw := e.diagnostics.plan.Load(); raw != nil {
		if err := json.Unmarshal(*raw, &marker); err != nil {
			t.Fatal(err)
		}
	}
	var out []string
	for _, r := range rows {
		var fields []string
		for _, v := range r {
			fields = append(fields, partitionValueString(v)+"/"+v.T.Kind.String())
		}
		out = append(out, strings.Join(fields, "|"))
	}
	return out, marker, p, err
}

const transientQ9Derived = `(SELECT n_name AS nation, l_price - ps_cost * l_qty AS amount, EXTRACT(MONTH FROM o_orderdate) AS m
	FROM part, supplier, lineitem, partsupp, orders, nation
	WHERE s_suppkey = l_suppkey AND ps_suppkey = l_suppkey AND ps_partkey = l_partkey AND p_partkey = l_partkey
	AND o_orderkey = l_orderkey AND s_nationkey = n_nationkey AND p_name LIKE '%green%') p`

// Aggregates read a streamed join's rows, and a derived table's held rows,
// as transient rows, with the map pages' results: values, types, NULLs,
// group order and representatives.
func TestTransientAggregateMatchesMapPages(t *testing.T) {
	joins := map[string]string{
		"q3": snowflakeQueries["q3"],
		"q5": snowflakeQueries["q5"],
		"outer join": `SELECT s_nationkey, SUM(l_price), SUM(o_custkey), COUNT(o_orderkey), COUNT(*)
			FROM lineitem LEFT JOIN orders ON l_orderkey = o_orderkey, supplier WHERE l_suppkey = s_suppkey GROUP BY s_nationkey ORDER BY s_nationkey`,
		"star":            `SELECT s_nationkey, COUNT(*), SUM(l_price), MIN(l_price), MAX(l_qty), AVG(l_price) FROM lineitem, supplier WHERE l_suppkey = s_suppkey GROUP BY s_nationkey`,
		"unordered":       `SELECT o_orderdate, COUNT(*), SUM(l_price) FROM lineitem, orders, customer WHERE l_orderkey = o_orderkey AND o_custkey = c_custkey GROUP BY o_orderdate`,
		"having and case": `SELECT c_nationkey, SUM(CASE WHEN l_qty > 2 THEN l_price ELSE 0 END), COUNT(l_qty) FROM lineitem, orders, customer WHERE l_orderkey = o_orderkey AND o_custkey = c_custkey GROUP BY c_nationkey HAVING COUNT(*) > 1 ORDER BY 2 DESC`,
	}
	held := map[string]string{
		"q7":        snowflakeQueries["q7"],
		"q9":        snowflakeQueries["q9"],
		"q9 months": `SELECT nation, m, SUM(amount) AS profit FROM ` + transientQ9Derived + ` GROUP BY nation, m ORDER BY nation, m DESC`,
		"unordered": `SELECT nation, COUNT(*), SUM(amount), MIN(amount), MAX(m) FROM ` + transientQ9Derived + ` GROUP BY nation`,
		"residual":  `SELECT nation, COUNT(*), SUM(amount) FROM ` + transientQ9Derived + ` WHERE amount > 0 OR m = 3 GROUP BY nation ORDER BY nation`,
		"scalar":    `SELECT COUNT(*), SUM(amount), AVG(amount), MIN(nation), MAX(m), COUNT(DISTINCT nation) FROM ` + transientQ9Derived,
		"expressions": `SELECT m % 3, COUNT(DISTINCT nation), STRING_AGG(nation, ',' ORDER BY nation, amount), SUM(amount * 2) FROM ` + transientQ9Derived +
			` GROUP BY m % 3 HAVING COUNT(*) > 1 ORDER BY 1`,
		"nulls":       `SELECT k, COUNT(*), SUM(v), MIN(d) FROM (SELECT o_custkey AS k, o_orderkey AS v, o_orderdate AS d FROM orders) x GROUP BY k ORDER BY k NULLS FIRST`,
		"shared name": `SELECT COUNT(*), SUM(b) FROM (SELECT o_orderkey, o_orderkey, o_custkey AS b FROM orders) x`,
		"cte":         `, d AS (SELECT o_custkey AS k, o_orderkey AS v FROM orders) SELECT k, SUM(v) FROM d GROUP BY k ORDER BY k`,
	}
	// Results alone: map pages (an aggregate outside streamingStarAggregate,
	// a one-item join of column aliases) or a CTE that another reader reads
	// as maps.
	others := map[string]string{
		"coalesce":  outerStreamQueries["aggregates"],
		"aliases":   `SELECT a, COUNT(*), SUM(b) FROM (SELECT o_custkey, o_orderkey FROM orders) AS x(a, b) GROUP BY a ORDER BY a`,
		"cte twice": `, d AS (SELECT o_custkey AS k, o_orderkey AS v FROM orders) SELECT k, SUM(v), (SELECT COUNT(*) FROM d) FROM d GROUP BY k ORDER BY k`,
		"cte joined": `, d AS (SELECT o_custkey AS k, o_orderkey AS v FROM orders)
			SELECT d.k, SUM(d.v), COUNT(e.v) FROM d LEFT JOIN d e ON e.k = d.k AND e.v < d.v GROUP BY d.k ORDER BY d.k`,
	}
	withSnowflake(t, 1)
	check := func(t *testing.T, q string) (map[string]any, map[string]any, *selectPlan) {
		t.Helper()
		want, wantMarker, _, err := transientAggregateRun(t, q, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 {
			t.Fatal("fixture query returned no rows")
		}
		got, marker, p, err := transientAggregateRun(t, q, true)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v\nwant %v", got, want)
		}
		return wantMarker, marker, p
	}
	for name, q := range joins {
		t.Run("join "+name, func(t *testing.T) {
			wantMarker, marker, _ := check(t, q)
			if wantMarker["transient_rows"] != nil || marker["transient_rows"] != true {
				t.Fatalf("map pages' plan %v, transient plan %v", wantMarker, marker)
			}
		})
	}
	for name, q := range others {
		t.Run(name, func(t *testing.T) { check(t, q) })
	}
	for name, q := range held {
		t.Run("held "+name, func(t *testing.T) {
			_, _, p := check(t, q)
			if p.meta.memPos == nil {
				t.Fatal("derived table rows not held")
			}
			if _, _, ok := p.meta.memPos.positional(); !ok {
				t.Fatal("the aggregate built the derived table's maps")
			}
		})
	}
}

// Over held rows, the WHERE residual's first error comes before an
// aggregate's, as when scanMem filters every row before the aggregate.
func TestTransientMemAggregateErrorPrecedence(t *testing.T) {
	derived := `(SELECT o_orderkey % 3 AS g, o_orderkey AS v FROM orders) x`
	queries := map[string]string{
		// The aggregate fails on the second row (v = 2), the residual on
		// the fourth (v = 4).
		"residual after aggregate": `SELECT g, SUM(10 / (v - 2)) FROM ` + derived + ` WHERE CAST(CASE WHEN v = 4 THEN 'x' ELSE '1' END AS INTEGER) > 0 GROUP BY g`,
		"aggregate only":           `SELECT g, SUM(10 / (v - 2)) FROM ` + derived + ` GROUP BY g`,
		"aggregate with residual":  `SELECT g, SUM(10 / (v - 2)) FROM ` + derived + ` WHERE v > 0 GROUP BY g`,
		"residual only":            `SELECT g, SUM(v) FROM ` + derived + ` WHERE 10 / (v - 3) > 0 GROUP BY g`,
		"group key":                `SELECT 10 / (v - 5), COUNT(*) FROM ` + derived + ` WHERE CAST(CASE WHEN v = 7 THEN 'x' ELSE '1' END AS INTEGER) > 0 GROUP BY 1`,
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			_, _, p, want := transientAggregateRun(t, q, false)
			_, _, _, got := transientAggregateRun(t, q, true)
			if want == nil || got == nil || got.Error() != want.Error() || sqlState(got) != sqlState(want) {
				t.Fatalf("got %v (%s), want %v (%s)", got, sqlState(got), want, sqlState(want))
			}
			if p.meta.memPos == nil {
				t.Fatal("derived table rows not held")
			}
			if strings.Contains(q, "WHERE") {
				e := &executor{cache: newExecCache()}
				wp, err := e.planWhere(context.Background(), p.sel.Where, p.meta, nil)
				if err != nil || wp.residual == nil {
					t.Fatalf("WHERE is not a residual on the derived table: %v", err)
				}
			}
		})
	}
	if _, _, _, err := transientAggregateRun(t, queries["residual after aggregate"], true); err == nil || !strings.Contains(err.Error(), "invalid input syntax") {
		t.Fatalf("residual's error expected, got %v", err)
	}
}

// Held rows are not handed out transiently when a group key or an
// aggregate holds a subquery, nor when the residual reads anything but the
// row.
func TestTransientMemAggregateRefusals(t *testing.T) {
	derived := ` FROM (SELECT o_orderkey % 3 AS g, o_orderkey AS v FROM orders) x`
	for name, q := range map[string]string{
		"aggregate subquery": `SELECT g, SUM((SELECT COUNT(*) FROM customer WHERE c_custkey = v))` + derived + ` GROUP BY g`,
		"group subquery":     `SELECT (SELECT COUNT(*) FROM customer WHERE c_custkey = v) AS c, COUNT(*)` + derived + ` GROUP BY c`,
		"residual subquery":  `SELECT g, COUNT(*)` + derived + ` WHERE EXISTS (SELECT 1 FROM customer WHERE c_custkey = v) GROUP BY g`,
		"volatile residual":  `SELECT g, COUNT(*) > 0` + derived + ` WHERE random() >= 0 GROUP BY g`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, p, err := transientAggregateRun(t, q, true)
			if err != nil {
				t.Fatal(err)
			}
			if p.meta.memPos != nil {
				if _, _, ok := p.meta.memPos.positional(); ok {
					t.Fatal("held rows handed out transiently")
				}
			}
		})
	}
}

// A sink's error stops a serial streamed join where visit's would, at the
// end of the page of rows it falls in. Here every row fits in one page, so
// the spilled join still loads its later partitions, and a failing load is
// the join's own error, which comes first, as when visit sees the page at
// the join's end. Without that failure, the sink's error is returned.
func TestStreamJoinSinkErrorAtPageEnd(t *testing.T) {
	var dir string
	testHookJoinSpillDir = func(d string) { dir = d }
	oldCap, oldParts := snowflakeBranchRows, joinSpillPartitions
	t.Cleanup(func() { testHookJoinSpillDir, snowflakeBranchRows, joinSpillPartitions = nil, oldCap, oldParts })
	snowflakeBranchRows, joinSpillPartitions = 16, 16
	e, p, jp := snowflakeTestShape(t, snowflakeQueries["q5"])
	need := map[string]bool{"nation.n_name": true}
	rows := 0
	handled, err := e.streamJoinPages(context.Background(), jp, need, p.sel.Where, nil, true, func(page []map[string]Value) error {
		rows += len(page)
		return nil
	})
	if !handled || err != nil || rows == 0 || rows >= starOutputPage {
		t.Fatalf("fixture: handled %v, %d rows, %v", handled, rows, err)
	}
	errSink := errors.New("sink failed")
	for _, removeLater := range []bool{false, true} {
		before := joinSpillStats.joined.Load()
		calls := 0
		_, err := e.streamJoin(context.Background(), jp, need, p.sel.Where, nil, true, nil, func(map[string]Value) error {
			calls++
			if calls == 1 && removeLater {
				// The partition being joined stays readable; later ones fail.
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
			return errSink
		})
		if joinSpillStats.joined.Load() == before {
			t.Fatal("the join did not spill")
		}
		if calls != 1 {
			t.Fatalf("sink called %d times after its error", calls)
		}
		if removeLater == errors.Is(err, errSink) || err == nil {
			t.Fatalf("later partitions removed %v: %v", removeLater, err)
		}
	}
}
