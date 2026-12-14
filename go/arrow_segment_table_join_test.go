// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowSegmentTableJoinSSBShape(t *testing.T) {
	e, p := deferredTestPlan(t, `WITH
		lineorder(lo_orderdate,lo_extendedprice,lo_discount,lo_quantity) AS (VALUES (1,100,3,4)),
		date_(d_datekey,d_year) AS (VALUES (1,1993))
		SELECT SUM(lo_extendedprice*lo_discount)
		FROM lineorder,date_
		WHERE lo_orderdate=d_datekey AND d_year=1993 AND lo_discount BETWEEN 1 AND 3 AND lo_quantity < 25`)
	for _, it := range p.meta.join.items {
		scales := make(map[string]int32)
		for _, c := range it.base.Columns {
			scales[c.field()] = 0
		}
		it.base.SnapshotArrow = &arrowSegmentProjection{Scales: scales}
	}
	ctx := context.Background()
	wp, err := e.planWhere(ctx, p.sel.Where, p.meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := e.newEnv(ctx, p.meta.types(), nil)
	for _, build := range []int{0, 1} {
		bound, program, ok := bindArrowTableJoin(p, wp, p.aggregateCalls(), env, build)
		if !ok || len(program.Keys) != 1 || len(program.Aggregate.Filters) != 4 {
			t.Fatalf("expected SSB Q1 binder with build %d, got %+v", build, program)
		}
		if product := bound.spec.Reductions[0].Input; product.Op != "mul" || product.Bits != 32 {
			t.Fatalf("expected checked integer revenue expression, got %+v", product)
		}
		key := program.Keys[0]
		if program.Fields[key[0]].Build || !program.Fields[key[1]].Build {
			t.Fatalf("expected probe key then build key, got %+v", program.Fields)
		}
	}
	delete(p.meta.join.items[0].base.SnapshotArrow.Scales, "lo_quantity")
	if _, _, ok := bindArrowTableJoin(p, wp, p.aggregateCalls(), env, 1); ok {
		t.Fatal("admitted an unprojected filter")
	}
}

func TestArrowSegmentTableJoinProbeBounds(t *testing.T) {
	p := &arrowSegmentProjection{Pages: []arrowSegmentBounds{
		{Rows: 6}, {Rows: 3, HasFilter: true, Min: math.MinInt64, Max: -2},
		{Rows: 1, HasFilter: true, Min: 3, Max: 3}, {Rows: 2, HasFilter: true, Min: 4, Max: 8},
		{Rows: 3, HasFilter: true, Min: 11, Max: math.MaxInt64},
	}}
	all, err := p.allPages(15)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		ack      any
		pruning  bool
		want     []int
		retained bool
		invalid  bool
	}{
		{"inclusive endpoints", []any{int64(-2), int64(4)}, true, []int{1, 2, 3}, true, false},
		{"key gaps", []any{int64(-1), int64(2)}, true, nil, true, false},
		{"sparse interior gap", []any{int64(-2), int64(4), []any{int64(-2), int64(4)}}, true, []int{1, 3}, true, false},
		{"sparse pruned endpoints", []any{int64(-2), int64(8), []any{int64(3), int64(4)}}, true, []int{2, 3}, true, false},
		{"sparse pruned empty plan", []any{int64(-2), int64(8), []any{}}, true, nil, true, false},
		{"sparse below bounds", []any{int64(-2), int64(8), []any{int64(-3), int64(3)}}, true, nil, false, true},
		{"sparse above bounds", []any{int64(-2), int64(8), []any{int64(3), int64(9)}}, true, nil, false, true},
		{"sparse duplicate", []any{int64(-2), int64(8), []any{int64(3), int64(3)}}, true, nil, false, true},
		{"sparse unsorted", []any{int64(-2), int64(8), []any{int64(4), int64(3)}}, true, nil, false, true},
		{"maximum signed key", []any{int64(math.MaxInt64), int64(math.MaxInt64)}, true, []int{4}, true, false},
		{"empty build", []any{}, true, nil, false, false},
		{"legacy acknowledgement", int64(1), false, all, true, false},
		{"bad acknowledgement", []any{int64(1)}, true, nil, false, true},
		{"inverted bounds", []any{int64(10), int64(9)}, true, nil, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, retained, err := tableJoinProbePages(test.ack, test.pruning, p, slices.Clone(all))
			if (err != nil) != test.invalid || retained != test.retained || !slices.Equal(got, test.want) {
				t.Fatalf("pages %v, retained %v, error %v", got, retained, err)
			}
		})
	}
}

func TestArrowSegmentTableJoinBuildBounds(t *testing.T) {
	projection := &arrowSegmentProjection{Filter: "day", Pages: []arrowSegmentBounds{
		{Rows: 1}, {Rows: 1, HasFilter: true, Min: 1, Max: 3},
		{Rows: 2, HasFilter: true, Min: 4, Max: 9}, {Rows: 1, HasFilter: true, Min: 10, Max: 10},
	}}
	all, err := projection.allPages(5)
	if err != nil {
		t.Fatal(err)
	}
	program := arrowTableJoinProgram{
		Fields:     []arrowTableJoinField{{Name: "day"}, {Name: "day", Relation: 1}, {Name: "day", Relation: 2}},
		Dimensions: []arrowMultiJoinDimension{{Pages: 4}, {Pages: 4}},
		Aggregate: arrowFixedPlan{Filters: []arrowFixedFilter{
			{Field: 0, Op: "lt", Value: "1"}, {Field: 1, Op: "ge", Value: "4"},
			{Field: 1, Op: "lt", Value: "10"}, {Field: 2, Op: "eq", Value: "11"},
		}},
	}
	if got := tableJoinBuildPages(program, 0, projection, slices.Clone(all)); !slices.Equal(got, []int{2}) {
		t.Fatalf("first build retained pages %v, want [2]", got)
	}
	if got := tableJoinBuildPages(program, 1, projection, slices.Clone(all)); !slices.Equal(got, []int{0}) {
		t.Fatalf("empty build retained pages %v, want one disjoint page", got)
	}
	program.Dimensions[0].Left = true
	if got := tableJoinBuildPages(program, 0, projection, slices.Clone(all)); !slices.Equal(got, all) {
		t.Fatalf("LEFT build retained pages %v, want all pages", got)
	}
	program.Dimensions = nil
	program.Fields[1].Build = true
	if got := tableJoinBuildPages(program, 0, projection, slices.Clone(all)); !slices.Equal(got, []int{2}) {
		t.Fatalf("two-relation INNER build retained pages %v, want [2]", got)
	}
}

func TestArrowSegmentTableJoinChoosesFilteredBuild(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		pruning     bool
		build       int
	}{
		{"scalar", `SELECT SUM(f.price) FROM f JOIN d ON f.k=d.k WHERE d.yr=1993`, true, 1},
		{"grouped", `SELECT f.k,SUM(f.price) FROM f JOIN d ON f.k=d.k WHERE d.yr=1993 GROUP BY f.k`, true, 1},
		{"disabled", `SELECT SUM(f.price) FROM f JOIN d ON f.k=d.k WHERE d.yr=1993`, false, 0},
		{"unfiltered", `SELECT SUM(f.price) FROM f JOIN d ON f.k=d.k`, true, 0},
		{"left", `SELECT SUM(f.price) FROM f LEFT JOIN d ON f.k=d.k`, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, `WITH f(k,price) AS (VALUES (1,10)),
				d(k,yr) AS (VALUES (1,1993)) `+tc.query)
			for i, item := range plan.meta.join.items {
				p := &arrowSegmentProjection{Scales: map[string]int32{}}
				for _, col := range item.base.Columns {
					p.Scales[col.field()] = 0
				}
				var rows int64
				if i == 0 {
					rows = 300
					p.Filter = "k"
					p.Pages = []arrowSegmentBounds{{Rows: 300, HasFilter: true, Min: 1, Max: 3}}
				} else {
					rows = 1000
					p.Filter = "yr"
					p.Pages = []arrowSegmentBounds{
						{Rows: 100, HasFilter: true, Min: 1993, Max: 1993},
						{Rows: 900, HasFilter: true, Min: 1994, Max: 1994},
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, p
			}
			ctx := context.Background()
			wp, err := e.planWhere(ctx, plan.sel.Where, plan.meta, nil)
			if err != nil {
				t.Fatal(err)
			}
			initial := 0
			if plan.meta.join.items[1].kind == "LEFT" {
				initial = 1
			}
			_, program, build, ok := bindArrowTableJoinBuild(plan, wp, plan.aggregateCalls(),
				e.newEnv(ctx, plan.meta.types(), nil), initial, false, false, tc.pruning)
			if !ok || build != tc.build {
				t.Fatalf("build %d, admitted %v, want build %d", build, ok, tc.build)
			}
			key := program.Keys[0]
			if program.Fields[key[0]].Build || !program.Fields[key[1]].Build {
				t.Fatalf("build switch lost key orientation: %+v", program.Fields)
			}
		})
	}
}

func TestArrowSegmentTableJoinResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_tablejoin_sales:day,line,price,discount,units;public.it_tablejoin_days:day,line,yr")
	for _, table := range []string{"it_tablejoin_sales", "it_tablejoin_days"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_tablejoin_sales AS
		SELECT day,line,price,discount,units FROM (VALUES
		(1,7,100,2,8),(2,8,55,3,2),(2,NULL,200,1,8),
		(3,7,400,2,39),(4,7,50,4,1),(NULL,7,30,1,8),(1,7,NULL,0,1000)
		) t(day,line,price,discount,units)`)
	h.exec(`CREATE TABLE it_tablejoin_days AS
		SELECT day,line,yr FROM (VALUES
		(1,7,1993),(1,7,1993),(2,8,1994),(2,NULL,1993),(3,7,1993),(5,7,NULL),(-4,7,1995)
		) t(day,line,yr)`)
	for _, tc := range []struct {
		name, sql string
		want      []string
		pruned    int64
	}{
		{"inner", `SELECT SUM(s.price*s.discount) FROM it_tablejoin_sales s,it_tablejoin_days d
			WHERE s.day=d.day AND d.yr=1993 AND s.discount BETWEEN 1 AND 3 AND s.units < 25`, []string{"765"}, 0},
		{"empty build", `SELECT COUNT(*),SUM(s.price) FROM it_tablejoin_sales s,it_tablejoin_days d
			WHERE s.day=d.day AND d.yr=1999`, []string{"0|NULL"}, 1},
		{"disjoint keys", `SELECT COUNT(*),SUM(s.price) FROM it_tablejoin_sales s,it_tablejoin_days d
			WHERE s.day=d.day AND d.yr=1995`, []string{"0|NULL"}, 1},
		{"group keys", `SELECT s.day,s.line FROM it_tablejoin_sales s,it_tablejoin_days d
			WHERE s.day=d.day AND d.yr=1993
			GROUP BY s.day,s.line ORDER BY s.day,s.line NULLS LAST`, []string{"1|7", "2|8", "2|NULL", "3|7"}, 0},
		{"left", `SELECT s.line,COUNT(*),SUM(s.price) FROM it_tablejoin_sales s
			LEFT JOIN it_tablejoin_days d ON s.day=d.day AND s.line=d.line WHERE d.yr IS NULL
			GROUP BY s.line ORDER BY s.line NULLS LAST`, []string{"7|2|80", "NULL|1|200"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
			h.expectRows(tc.sql, tc.want...)
			t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
			h.expectRows(tc.sql, tc.want...)
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			if err := stmt.SetSqlQuery(h.ctx, tc.sql); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for reader.Next() {
			}
			err = reader.Err()
			reader.Release()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(raw), &metrics); err != nil || metrics["managed_table_join_plans"] != 1 ||
				metrics["managed_table_join_build_pages"] != 1 || metrics["managed_table_join_probe_pages"] != 1-tc.pruned ||
				metrics["managed_table_join_pruned_pages"] != tc.pruned {
				t.Fatalf("expected one module table join: %s (%v)", raw, err)
			}
		})
	}
}

func TestArrowSegmentTableJoinProbeBatchBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		pages     int
		depth     int
		exchanges []int
	}{
		{"disabled", 17, 1, []int{1, 1, 1, 1, 1}},
		{"default", 17, 2, []int{2, 2, 1}},
		{"final at two commands", 8, 4, []int{1, 1}},
		{"final at four commands", 16, 4, []int{2, 1, 1}},
		{"partial final after four", 17, 4, []int{4, 1}},
		{"depth two tail after four", 25, 4, []int{4, 2, 1}},
		{"canonical full fact", 180, 4, []int{4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 1}},
		{"terminal at eight commands", 32, 8, []int{4, 2, 1, 1}},
		{"wide then partial terminal", 33, 8, []int{8, 1}},
		{"small pruned fact", 30, 8, []int{4, 2, 1, 1}},
		{"canonical wide fact", 180, 8, []int{8, 8, 8, 8, 8, 4, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := &tableMeta{KeyPrefix: "probe:", SnapshotArrow: &arrowSegmentProjection{
				Pages: make([]arrowSegmentBounds, tc.pages),
			}}
			pages := make([]int, tc.pages)
			for i := range pages {
				pages[i] = tc.pages - 1 - i
				table.SnapshotArrow.Pages[i] = arrowSegmentBounds{Rows: 7, IPCBytes: 23}
			}
			build := []string{"dimension:page-2", "dimension:page-5"}
			var exchanges []int
			var terminal int
			for start := 0; start < len(pages); {
				batch := nextArrowTableJoinProbeBatch(table, pages[start:], build, "handle", tc.depth)
				exchanges = append(exchanges, batch.size)
				p := start
				for i, req := range batch.requests[:batch.size] {
					n := min(arrowTableJoinProbePages, len(pages)-p)
					last := "0"
					if p+n == len(pages) {
						last = "1"
						terminal++
						if batch.size != 1 {
							t.Fatal("terminal request was sent with other commands")
						}
					}
					want := []string{arrowTableJoinCommand, "handle", last, strconv.Itoa(n)}
					for _, page := range pages[p : p+n] {
						want = append(want, arrowSegmentKey("probe:", page))
					}
					want = append(want, build...)
					if !slices.Equal(req.args, want) || !req.discardAfterServerError || req.renewReadDeadline != (i > 0) ||
						batch.pages[i] != n || batch.rows[i] != n*7 {
						t.Fatalf("probe args or accounting = %v pages=%d rows=%d, want %v", req, batch.pages[i], batch.rows[i], want)
					}
					p += n
				}
				if batch.consumed != p-start || batch.ipcBytes != int64((p-start)*23) {
					t.Fatalf("unexpected batch receipt: %+v", batch)
				}
				start = p
			}
			if terminal != 1 || !slices.Equal(exchanges, tc.exchanges) {
				t.Fatalf("probe exchanges %v, terminal count %d, want %v and one", exchanges, terminal, tc.exchanges)
			}
		})
	}
}

func TestArrowSegmentTableJoinWideProbeRefusal(t *testing.T) {
	const size = 33
	pages := make([]int, size)
	table := &tableMeta{KeyPrefix: "probe:", SnapshotArrow: &arrowSegmentProjection{
		Pages: make([]arrowSegmentBounds, size),
	}}
	for _, tc := range []struct {
		name        string
		bytes, rows int
		changed     arrowSegmentBounds
		want        int
	}{
		{"at byte and row caps", arrowTableJoinWideProbeBytes / 32, arrowTableJoinWideProbeRows / 32,
			arrowSegmentBounds{IPCBytes: arrowTableJoinWideProbeBytes / 32, Rows: arrowTableJoinWideProbeRows / 32}, 8},
		{"over byte cap", arrowTableJoinWideProbeBytes / 32, 7,
			arrowSegmentBounds{IPCBytes: arrowTableJoinWideProbeBytes/32 + 1, Rows: 7}, 4},
		{"over row cap", 128, arrowTableJoinWideProbeRows / 32,
			arrowSegmentBounds{IPCBytes: 128, Rows: arrowTableJoinWideProbeRows/32 + 1}, 4},
		{"legacy missing bytes", 128, 7, arrowSegmentBounds{Rows: 7}, 4},
		{"implausibly large page", 128, 7, arrowSegmentBounds{IPCBytes: arrowManagedSegmentBytes + 1, Rows: 7}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range pages {
				pages[i] = size - 1 - i
				table.SnapshotArrow.Pages[i] = arrowSegmentBounds{Rows: tc.rows, IPCBytes: tc.bytes}
			}
			table.SnapshotArrow.Pages[pages[31]] = tc.changed
			// The remaining terminal page is not part of the wide budget.
			table.SnapshotArrow.Pages[pages[32]].IPCBytes = 0
			batch := nextArrowTableJoinProbeBatch(table, pages, []string{"build:key"}, "handle", 8)
			if batch.size != tc.want || batch.consumed != tc.want*arrowTableJoinProbePages {
				t.Fatalf("wave=%d pages=%d, want %d full commands", batch.size, batch.consumed, tc.want)
			}
			for _, req := range batch.requests[:batch.size] {
				if req.args[0] != arrowTableJoinCommand || req.args[2] != "0" || req.args[3] != "4" {
					t.Fatalf("altered a nonterminal command: %v", req.args)
				}
			}
		})
	}
}

func TestArrowSegmentTableJoinWideProbeGate(t *testing.T) {
	for _, tc := range []struct {
		pipeline, deep, wide string
		witness              bool
		want                 int
	}{
		{"0", "1", "1", false, 1},
		{"1", "0", "1", false, 2},
		{"1", "1", "1", true, 2},
		{"1", "1", "0", false, 4},
		{"1", "1", "1", false, 8},
	} {
		t.Setenv(arrowTableJoinProbePipelineOption, tc.pipeline)
		t.Setenv(arrowTableJoinProbeDeepPipelineOption, tc.deep)
		t.Setenv(arrowTableJoinProbeWidePipelineOption, tc.wide)
		if got := arrowTableJoinProbeDepth(tc.witness); got != tc.want {
			t.Fatalf("probe depth=%d with %+v", got, tc)
		}
	}
}

func TestArrowSegmentTableJoinProbePipeline(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_join_pipeline_fact:k,qty;public.it_join_pipeline_dim:k,weight")
	for _, table := range []string{"it_join_pipeline_fact", "it_join_pipeline_dim"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	// Seventeen pages give four four-page non-final requests and a separate final one.
	h.exec(`CREATE TABLE it_join_pipeline_fact AS SELECT
		CAST(g % 4 AS INTEGER) AS k, CAST(2 AS INTEGER) AS qty
		FROM generate_series(1,131073) AS s(g)`)
	h.exec(`CREATE TABLE it_join_pipeline_dim AS
		SELECT k,weight FROM (VALUES (0,2),(1,3),(3,4)) AS d(k,weight)`)
	const query = `SELECT s.k,COUNT(*),SUM(s.qty*d.weight)
		FROM it_join_pipeline_fact s LEFT JOIN it_join_pipeline_dim d ON s.k=d.k
		GROUP BY s.k ORDER BY s.k`
	want := []string{"0|32768|131072", "1|32769|196614", "2|32768|NULL", "3|32768|262144"}
	for _, tc := range []struct {
		name      string
		gate      string
		deep      string
		pipelines int64
		deepWaves int64
		exchanges int64
	}{
		{"disabled", "0", "1", 0, 0, 5},
		{"default", "1", "0", 2, 0, 3},
		{"deep", "1", "1", 1, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(arrowTableJoinProbePipelineOption, tc.gate)
			t.Setenv(arrowTableJoinProbeDeepPipelineOption, tc.deep)
			h.expectRows(query, want...)
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for reader.Next() {
			}
			err = reader.Err()
			reader.Release()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(raw), &metrics); err != nil ||
				metrics["managed_table_join_plans"] != 1 || metrics["managed_table_join_probe_pages"] != 17 ||
				metrics["managed_table_join_probe_requests"] != 5 || metrics["managed_table_join_deep_pipelines"] != tc.deepWaves ||
				metrics["managed_table_join_pipelines"] != tc.pipelines || metrics["wire_batches"] != tc.exchanges {
				t.Fatalf("unexpected table join pipeline metrics: %s (%v)", raw, err)
			}
		})
	}
}
